package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// DaemonURL returns the configured loopback daemon URL.
func (s *Server) DaemonURL() string {
	s.daemonMu.RLock()
	defer s.daemonMu.RUnlock()
	return s.daemonURL
}

// HomeDir returns the studio home used by the direct store.
func (s *Server) HomeDir() string { return s.homeDir }

func (s *Server) daemonReachable(ctx context.Context) bool {
	return s.daemonURLReachable(ctx, s.DaemonURL())
}

func (s *Server) daemonURLReachable(ctx context.Context, daemonURL string) bool {
	requestCtx, cancel := context.WithTimeout(ctx, 700*time.Millisecond)
	defer cancel()
	request, err := http.NewRequestWithContext(requestCtx, http.MethodGet, daemonURL+"/api/health", nil)
	if err != nil {
		return false
	}
	response, err := s.client.Do(request)
	if err != nil {
		return false
	}
	defer response.Body.Close()
	return response.StatusCode >= 200 && response.StatusCode < 300
}

func (s *Server) ensureDaemon(ctx context.Context) error {
	s.refreshDaemonURL()
	if s.daemonReachable(ctx) {
		return nil
	}
	configuredURL := s.DaemonURL()
	start := s.daemonStarter
	if start == nil {
		start = s.startDaemonProcess
	}
	if err := start(ctx, StartConfig{HomeDir: s.homeDir, Addr: s.addr, URL: configuredURL}); err != nil {
		return fmt.Errorf("daemon at %s is unavailable and could not be started: %w", configuredURL, err)
	}
	deadline := time.NewTimer(8 * time.Second)
	defer deadline.Stop()
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-deadline.C:
			return fmt.Errorf("daemon at %s did not become ready", configuredURL)
		case <-ticker.C:
			s.refreshDaemonURL()
			if s.daemonReachable(ctx) {
				return nil
			}
		}
	}
}

func (s *Server) startDaemonProcess(_ context.Context, cfg StartConfig) error {
	executable, err := os.Executable()
	if err != nil {
		return err
	}
	arguments := []string{"serve", "--home", cfg.HomeDir, "--addr", cfg.Addr, "--json"}
	command := exec.Command(executable, arguments...)
	logPath := filepath.Join(cfg.HomeDir, "mcp-daemon.log")
	logFile, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return err
	}
	command.Stdout = logFile
	command.Stderr = logFile
	if err := command.Start(); err != nil {
		_ = logFile.Close()
		return err
	}
	_ = logFile.Close()
	go func() { _ = command.Wait() }()
	return nil
}

func (s *Server) openSystemBrowser(ctx context.Context, target string) error {
	opener := s.opener
	if opener == nil {
		opener = defaultOpener
	}
	type result struct{ err error }
	done := make(chan result, 1)
	go func() { done <- result{err: opener(target)} }()
	select {
	case value := <-done:
		return value.err
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (s *Server) doDaemonJSON(ctx context.Context, method, path string, body, output any) error {
	var reader io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return err
		}
		reader = bytes.NewReader(data)
	}
	request, err := http.NewRequestWithContext(ctx, method, s.DaemonURL()+path, reader)
	if err != nil {
		return err
	}
	if body != nil {
		request.Header.Set("Content-Type", "application/json")
	}
	response, err := s.client.Do(request)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	data, err := io.ReadAll(io.LimitReader(response.Body, 64<<20))
	if err != nil {
		return err
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		var payload struct {
			Error string `json:"error"`
		}
		if json.Unmarshal(data, &payload) == nil && payload.Error != "" {
			return fmt.Errorf("daemon %s %s: %s", method, path, payload.Error)
		}
		return fmt.Errorf("daemon %s %s: HTTP %d: %s", method, path, response.StatusCode, strings.TrimSpace(string(data)))
	}
	if output == nil || len(bytes.TrimSpace(data)) == 0 {
		return nil
	}
	if err := json.Unmarshal(data, output); err != nil {
		return fmt.Errorf("decode daemon response: %w", err)
	}
	return nil
}

func (s *Server) refreshDaemonURL() {
	current := s.DaemonURL()
	if !strings.HasSuffix(current, ":0") && s.daemonURLReachable(context.Background(), current) {
		return
	}
	data, err := os.ReadFile(filepath.Join(s.homeDir, "daemon.json"))
	if err != nil {
		return
	}
	var metadata struct {
		URL  string `json:"url"`
		Addr string `json:"addr"`
	}
	if json.Unmarshal(data, &metadata) != nil {
		return
	}
	resolved := strings.TrimRight(strings.TrimSpace(metadata.URL), "/")
	if resolved == "" && metadata.Addr != "" {
		resolved = "http://" + normalizeHost(metadata.Addr)
	}
	if resolved == "" || resolved == current || !s.daemonURLReachable(context.Background(), resolved) {
		return
	}
	s.daemonMu.Lock()
	s.daemonURL = resolved
	s.daemonMu.Unlock()
}

func (s *Server) notifyDaemon(ctx context.Context, artifactID, eventType string, payload any) {
	if artifactID == "" || !s.daemonReachable(ctx) {
		return
	}
	_ = s.doDaemonJSON(ctx, http.MethodPost, "/api/artifacts/"+artifactID+"/notify", map[string]any{"type": eventType, "payload": payload}, nil)
}
