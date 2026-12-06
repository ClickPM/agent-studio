package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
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

// HomeDir returns the studio home directory.
func (s *Server) HomeDir() string { return s.homeDir }

func (s *Server) daemonReachable(ctx context.Context) bool {
	return s.daemonURLReachable(ctx, s.DaemonURL())
}

func (s *Server) daemonURLReachable(ctx context.Context, daemonURL string) bool {
	requestCtx, cancel := context.WithTimeout(ctx, 700*time.Millisecond)
	defer cancel()
	endpoint := strings.TrimRight(strings.TrimSpace(daemonURL), "/") + "/api/health"
	request, err := http.NewRequestWithContext(requestCtx, http.MethodGet, endpoint, nil)
	if err != nil {
		return false
	}
	response, err := s.client.Do(request)
	if err != nil {
		return false
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return false
	}
	var health struct {
		OK   bool   `json:"ok"`
		Home string `json:"home"`
	}
	if err := json.NewDecoder(response.Body).Decode(&health); err != nil {
		return false
	}
	return health.OK && sameCanonicalPath(health.Home, s.homeDir)
}

func sameCanonicalPath(a, b string) bool {
	a = strings.TrimSpace(a)
	b = strings.TrimSpace(b)
	if a == "" || b == "" {
		return false
	}
	return canonicalPath(a) == canonicalPath(b)
}

func canonicalPath(path string) string {
	absolute, err := filepath.Abs(filepath.Clean(path))
	if err != nil {
		return filepath.Clean(path)
	}
	if resolved, err := filepath.EvalSymlinks(absolute); err == nil {
		return filepath.Clean(resolved)
	}

	// Resolve the nearest existing parent so paths below a symlinked directory
	// compare correctly even when the final directory does not exist yet.
	for parent := filepath.Dir(absolute); ; parent = filepath.Dir(parent) {
		resolved, err := filepath.EvalSymlinks(parent)
		if err == nil {
			if relative, relErr := filepath.Rel(parent, absolute); relErr == nil {
				return filepath.Clean(filepath.Join(resolved, relative))
			}
			return absolute
		}
		if filepath.Dir(parent) == parent {
			return absolute
		}
	}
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
	startAddr := s.addr
	if !isEphemeralAddr(startAddr) && addrInUse(startAddr) {
		startAddr = "127.0.0.1:0"
	}
	if isEphemeralAddr(startAddr) {
		if err := os.Remove(filepath.Join(s.homeDir, "daemon.json")); err != nil && !os.IsNotExist(err) {
			return fmt.Errorf("remove stale daemon metadata: %w", err)
		}
	}
	startURL := configuredURL
	if isEphemeralAddr(startAddr) {
		startURL = "http://" + normalizeHost(startAddr)
	}
	s.setLastStarterExit(nil)
	if err := start(ctx, StartConfig{HomeDir: s.homeDir, Addr: startAddr, URL: startURL}); err != nil {
		return fmt.Errorf("daemon at %s is unavailable and could not be started: %w", startURL, err)
	}
	exitCh := s.getLastStarterExit()
	deadline := time.NewTimer(8 * time.Second)
	defer deadline.Stop()
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case exitErr := <-exitCh:
			s.refreshDaemonURL()
			if s.daemonReachable(ctx) {
				return nil
			}
			if exitErr != nil {
				return fmt.Errorf("daemon at %s exited before becoming ready: %w", startURL, exitErr)
			}
			return fmt.Errorf("daemon at %s exited before becoming ready", startURL)
		case <-deadline.C:
			return fmt.Errorf("daemon at %s did not become ready", startURL)
		case <-ticker.C:
			s.refreshDaemonURL()
			if s.daemonReachable(ctx) {
				return nil
			}
		}
	}
}

func (s *Server) setLastStarterExit(ch <-chan error) {
	s.starterMu.Lock()
	s.lastStarterExit = ch
	s.starterMu.Unlock()
}

func (s *Server) getLastStarterExit() <-chan error {
	s.starterMu.Lock()
	defer s.starterMu.Unlock()
	return s.lastStarterExit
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
	exitCh := make(chan error, 1)
	s.setLastStarterExit(exitCh)
	go func() {
		exitCh <- command.Wait()
	}()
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
	return s.doDaemonJSONWithHeaders(ctx, method, path, nil, body, output)
}

func (s *Server) doDaemonJSONWithHeaders(ctx context.Context, method, path string, headers map[string]string, body, output any) error {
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
	for k, v := range headers {
		if v != "" {
			request.Header.Set(k, v)
		}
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
	if s.daemonURLReachable(context.Background(), current) {
		return
	}
	s.discoverDaemonFromMetadata(context.Background(), current)
}

func (s *Server) discoverDaemonFromMetadata(ctx context.Context, current string) bool {
	data, err := os.ReadFile(filepath.Join(s.homeDir, "daemon.json"))
	if err != nil {
		return false
	}
	var metadata struct {
		URL  string `json:"url"`
		Addr string `json:"addr"`
	}
	if json.Unmarshal(data, &metadata) != nil {
		return false
	}
	resolved := strings.TrimRight(strings.TrimSpace(metadata.URL), "/")
	addr := strings.TrimSpace(metadata.Addr)
	if resolved == "" && addr != "" {
		resolved = "http://" + normalizeHost(addr)
	}
	if resolved == "" || resolved == current || !s.daemonURLReachable(ctx, resolved) {
		return false
	}
	s.daemonMu.Lock()
	s.daemonURL = resolved
	s.daemonMu.Unlock()
	return true
}

func addrInUse(addr string) bool {
	connection, err := net.DialTimeout("tcp", normalizeHost(strings.TrimSpace(addr)), 200*time.Millisecond)
	if err != nil {
		return false
	}
	_ = connection.Close()
	return true
}

func isEphemeralAddr(addr string) bool {
	_, port, err := net.SplitHostPort(strings.TrimSpace(addr))
	return err == nil && port == "0"
}
