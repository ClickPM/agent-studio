// Package client implements Agent Studio's HTTP-only client used by the CLI
// and the stdio MCP thin client. It never opens studio.db or imports server-side
// persistence/daemon packages.
package client

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/agent-studio/studio/internal/opener"
)

const DefaultAutoStartIdleTimeout = "30m"

// StartConfig describes the local daemon launch requested by EnsureDaemon.
type StartConfig struct {
	HomeDir     string
	Addr        string
	IdleTimeout string
}

// Config configures an HTTP Client.
type Config struct {
	HomeDir        string
	Addr           string
	ServerURL      string
	Token          string
	TokenFile      string
	AgentLabel     string
	PreferEmbedded bool
	HTTPClient     *http.Client
	DaemonStarter  func(context.Context, StartConfig) (<-chan error, error)
	Opener         func(string) error
}

// APIError is a structured HTTP API error returned by the daemon.
type APIError struct {
	Status  int
	Method  string
	Path    string
	Code    string
	Message string
	Details map[string]any
}

func (e *APIError) Error() string {
	if e.Message != "" {
		return fmt.Sprintf("daemon %s %s: %s", e.Method, e.Path, e.Message)
	}
	return fmt.Sprintf("daemon %s %s: HTTP %d", e.Method, e.Path, e.Status)
}

// Client talks to an Agent Studio daemon purely over HTTP.
type Client struct {
	homeDir        string
	addr           string
	explicitServer bool
	token          string
	tokenFile      string
	agentLabel     string
	preferEmbedded bool
	httpClient     *http.Client
	daemonStarter  func(context.Context, StartConfig) (<-chan error, error)
	opener         func(string) error

	mu      sync.RWMutex
	baseURL string
}

// New constructs a new HTTP Client without opening any database or starting a daemon.
func New(cfg Config) (*Client, error) {
	homeDir := strings.TrimSpace(cfg.HomeDir)
	if homeDir == "" {
		homeDir = strings.TrimSpace(os.Getenv("STUDIO_HOME"))
	}
	if homeDir == "" {
		if h, err := os.UserHomeDir(); err == nil {
			homeDir = filepath.Join(h, ".agent-studio")
		}
	}
	if homeDir != "" {
		if abs, err := filepath.Abs(homeDir); err == nil {
			homeDir = filepath.Clean(abs)
		}
	}

	addr := strings.TrimSpace(cfg.Addr)
	if addr == "" {
		addr = "127.0.0.1:4810"
	}

	serverURL := strings.TrimRight(strings.TrimSpace(cfg.ServerURL), "/")
	explicitServer := serverURL != ""
	if !explicitServer {
		serverURL = "http://" + normalizeHost(addr)
	}

	hc := cfg.HTTPClient
	if hc == nil {
		hc = &http.Client{Timeout: 90 * time.Second}
	}

	return &Client{
		homeDir:        homeDir,
		addr:           addr,
		explicitServer: explicitServer,
		token:          strings.TrimSpace(cfg.Token),
		tokenFile:      strings.TrimSpace(cfg.TokenFile),
		agentLabel:     strings.TrimSpace(cfg.AgentLabel),
		preferEmbedded: cfg.PreferEmbedded,
		httpClient:     hc,
		daemonStarter:  cfg.DaemonStarter,
		opener:         cfg.Opener,
		baseURL:        serverURL,
	}, nil
}

// HomeDir returns the configured local studio home directory.
func (c *Client) HomeDir() string { return c.homeDir }

// BaseURL returns the resolved daemon base URL (without trailing slash).
func (c *Client) BaseURL() string {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.baseURL
}

func (c *Client) setBaseURL(u string) {
	c.mu.Lock()
	c.baseURL = strings.TrimRight(strings.TrimSpace(u), "/")
	c.mu.Unlock()
}

// ResolveToken resolves a bearer token per platform-v2 §4.1 priority:
//
//	--token > STUDIO_TOKEN > --token-file > <home>/token (local mode only)
func (c *Client) ResolveToken() (string, error) {
	if c.token != "" {
		return c.token, nil
	}
	if env := strings.TrimSpace(os.Getenv("STUDIO_TOKEN")); env != "" {
		return env, nil
	}
	if c.tokenFile != "" {
		data, err := os.ReadFile(c.tokenFile)
		if err != nil {
			return "", fmt.Errorf("read token file %q: %w", c.tokenFile, err)
		}
		tok := strings.TrimSpace(string(data))
		if tok == "" {
			return "", fmt.Errorf("token file %q is empty", c.tokenFile)
		}
		return tok, nil
	}
	if c.explicitServer {
		return "", errors.New("no bearer token configured for remote server; pass --token, --token-file, or set STUDIO_TOKEN")
	}
	if c.homeDir != "" {
		tokenPath := filepath.Join(c.homeDir, "token")
		data, err := os.ReadFile(tokenPath)
		if err != nil {
			return "", err
		}
		tok := strings.TrimSpace(string(data))
		if tok == "" {
			return "", fmt.Errorf("token file %q is empty", tokenPath)
		}
		return tok, nil
	}
	return "", errors.New("no bearer token configured")
}

// EnsureDaemon discovers an already-running local daemon via <home>/daemon.json
// or --addr, or starts `studio serve --home H --addr A --idle-timeout 30m`
// detached when running locally without --server. When --server is explicitly
// set, EnsureDaemon never reads local metadata or spawns a daemon.
func (c *Client) EnsureDaemon(ctx context.Context) error {
	if c.explicitServer {
		return nil
	}

	// 1. Check <home>/daemon.json first (authoritative for this home).
	if metaURL, ok := c.readDaemonMetadataURL(); ok && c.healthzOK(ctx, metaURL) {
		if _, err := c.ResolveToken(); err != nil || c.apiHealthOK(ctx, metaURL) {
			c.setBaseURL(metaURL)
			return nil
		}
	}

	// 2. If --addr is non-ephemeral, check if a daemon matching our token is already listening there.
	if !isEphemeralAddr(c.addr) {
		candidate := "http://" + normalizeHost(c.addr)
		if c.apiHealthOK(ctx, candidate) {
			c.setBaseURL(candidate)
			return nil
		}
	}

	// 3. Auto-start a detached local daemon with --idle-timeout 30m.
	if c.homeDir == "" {
		return errors.New("cannot auto-start daemon without a home directory")
	}
	if err := os.MkdirAll(c.homeDir, 0o755); err != nil {
		return fmt.Errorf("create studio home %q: %w", c.homeDir, err)
	}
	startAddr := c.addr
	if !isEphemeralAddr(startAddr) && addrInUse(startAddr) {
		startAddr = "127.0.0.1:0"
	}
	metaPath := filepath.Join(c.homeDir, "daemon.json")
	if isEphemeralAddr(startAddr) {
		if err := os.Remove(metaPath); err != nil && !os.IsNotExist(err) {
			return fmt.Errorf("remove stale daemon.json: %w", err)
		}
	}

	starter := c.daemonStarter
	if starter == nil {
		starter = defaultStartDaemonProcess
	}
	exitCh, err := starter(ctx, StartConfig{
		HomeDir:     c.homeDir,
		Addr:        startAddr,
		IdleTimeout: DefaultAutoStartIdleTimeout,
	})
	if err != nil {
		return fmt.Errorf("auto-start daemon for home %q: %w", c.homeDir, err)
	}

	deadline := time.NewTimer(10 * time.Second)
	defer deadline.Stop()
	ticker := time.NewTicker(50 * time.Millisecond)
	defer ticker.Stop()

	checkReady := func() bool {
		if metaURL, ok := c.readDaemonMetadataURL(); ok && c.healthzOK(ctx, metaURL) {
			if _, err := c.ResolveToken(); err == nil {
				c.setBaseURL(metaURL)
				return true
			}
		}
		if !isEphemeralAddr(startAddr) {
			candidate := "http://" + normalizeHost(startAddr)
			if c.healthzOK(ctx, candidate) {
				if _, err := c.ResolveToken(); err == nil {
					c.setBaseURL(candidate)
					return true
				}
			}
		}
		return false
	}

	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case exitErr := <-exitCh:
			if checkReady() {
				return nil
			}
			if exitErr != nil {
				return fmt.Errorf("auto-started daemon exited before becoming ready: %w", exitErr)
			}
			return errors.New("auto-started daemon exited before becoming ready")
		case <-deadline.C:
			return fmt.Errorf("auto-started daemon for %q did not become ready within 10s", c.homeDir)
		case <-ticker.C:
			if checkReady() {
				return nil
			}
		}
	}
}

type daemonMetadata struct {
	URL  string `json:"url"`
	Addr string `json:"addr"`
	PID  int    `json:"pid"`
}

func (c *Client) readDaemonMetadata() (daemonMetadata, bool) {
	if c.homeDir == "" {
		return daemonMetadata{}, false
	}
	data, err := os.ReadFile(filepath.Join(c.homeDir, "daemon.json"))
	if err != nil {
		return daemonMetadata{}, false
	}
	var meta daemonMetadata
	if err := json.Unmarshal(data, &meta); err != nil {
		return daemonMetadata{}, false
	}
	meta.URL = strings.TrimRight(strings.TrimSpace(meta.URL), "/")
	meta.Addr = strings.TrimSpace(meta.Addr)
	if meta.URL == "" && meta.Addr != "" {
		meta.URL = "http://" + normalizeHost(meta.Addr)
	}
	if meta.URL == "" {
		return daemonMetadata{}, false
	}
	return meta, true
}

func (c *Client) readDaemonMetadataURL() (string, bool) {
	meta, ok := c.readDaemonMetadata()
	if !ok {
		return "", false
	}
	return meta.URL, true
}

func (c *Client) daemonMetadataMatchesPID(pid int) bool {
	meta, ok := c.readDaemonMetadata()
	if !ok {
		return false
	}
	if pid <= 0 {
		return true
	}
	return meta.PID == pid
}

func (c *Client) healthzOK(ctx context.Context, baseURL string) bool {
	reqCtx, cancel := context.WithTimeout(ctx, 700*time.Millisecond)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, strings.TrimRight(baseURL, "/")+"/healthz", nil)
	if err != nil {
		return false
	}
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return false
	}
	var body struct {
		OK bool `json:"ok"`
	}
	return json.NewDecoder(resp.Body).Decode(&body) == nil && body.OK
}

func (c *Client) apiHealthOK(ctx context.Context, baseURL string) bool {
	tok, err := c.ResolveToken()
	if err != nil || tok == "" {
		return false
	}
	reqCtx, cancel := context.WithTimeout(ctx, 700*time.Millisecond)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, strings.TrimRight(baseURL, "/")+"/api/health", nil)
	if err != nil {
		return false
	}
	req.Header.Set("Authorization", "Bearer "+tok)
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return false
	}
	var body struct {
		OK bool `json:"ok"`
	}
	return json.NewDecoder(resp.Body).Decode(&body) == nil && body.OK
}

func defaultStartDaemonProcess(_ context.Context, cfg StartConfig) (<-chan error, error) {
	executable, err := os.Executable()
	if err != nil {
		return nil, err
	}
	idle := strings.TrimSpace(cfg.IdleTimeout)
	if idle == "" {
		idle = DefaultAutoStartIdleTimeout
	}
	args := []string{"serve", "--home", cfg.HomeDir, "--addr", cfg.Addr, "--idle-timeout", idle}
	cmd := exec.Command(executable, args...)
	detachCommand(cmd)
	logPath := filepath.Join(cfg.HomeDir, "daemon.log")
	logFile, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return nil, err
	}
	cmd.Stdout = logFile
	cmd.Stderr = logFile
	if err := cmd.Start(); err != nil {
		_ = logFile.Close()
		return nil, err
	}
	_ = logFile.Close()
	exitCh := make(chan error, 1)
	go func() {
		exitCh <- cmd.Wait()
	}()
	return exitCh, nil
}

// DoJSON sends an authenticated JSON request to the daemon and decodes the response.
func (c *Client) DoJSON(ctx context.Context, method, path string, headers map[string]string, body, output any) error {
	if err := c.EnsureDaemon(ctx); err != nil {
		return err
	}
	return c.doJSONDirect(ctx, c.BaseURL(), method, path, headers, body, output)
}

func (c *Client) doJSONDirect(ctx context.Context, baseURL, method, path string, headers map[string]string, body, output any) error {
	var reader io.Reader
	if body != nil {
		encoded, err := json.Marshal(body)
		if err != nil {
			return err
		}
		reader = bytes.NewReader(encoded)
	}
	token, err := c.ResolveToken()
	if err != nil {
		return fmt.Errorf("resolve studio token: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, method, strings.TrimRight(baseURL, "/")+path, reader)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if c.agentLabel != "" {
		req.Header.Set("X-Studio-Agent", c.agentLabel)
	}
	if c.preferEmbedded {
		req.Header.Set("X-Studio-Prefer-Embedded", "1")
	}
	for k, v := range headers {
		if v != "" {
			req.Header.Set(k, v)
		}
	}
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 64<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		apiErr := &APIError{Status: resp.StatusCode, Method: method, Path: path}
		var payload struct {
			Error   string         `json:"error"`
			Code    string         `json:"code"`
			Details map[string]any `json:"details"`
		}
		if json.Unmarshal(data, &payload) == nil && (payload.Error != "" || payload.Code != "") {
			apiErr.Code = payload.Code
			apiErr.Message = payload.Error
			apiErr.Details = payload.Details
		} else {
			apiErr.Message = strings.TrimSpace(string(data))
		}
		return apiErr
	}
	if output == nil || len(bytes.TrimSpace(data)) == 0 {
		return nil
	}
	if err := json.Unmarshal(data, output); err != nil {
		return fmt.Errorf("decode daemon response: %w", err)
	}
	return nil
}

// UploadBlob streams raw bytes to POST /api/blobs and returns the server-verified SHA-256 and size.
func (c *Client) UploadBlob(ctx context.Context, r io.Reader, expectedSHA256 string) (string, int64, error) {
	if err := c.EnsureDaemon(ctx); err != nil {
		return "", 0, err
	}
	token, err := c.ResolveToken()
	if err != nil {
		return "", 0, fmt.Errorf("resolve studio token: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.BaseURL()+"/api/blobs", r)
	if err != nil {
		return "", 0, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/octet-stream")
	if expectedSHA256 != "" {
		req.Header.Set("X-Content-SHA256", expectedSHA256)
	}
	if c.agentLabel != "" {
		req.Header.Set("X-Studio-Agent", c.agentLabel)
	}
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return "", 0, err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return "", 0, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		apiErr := &APIError{Status: resp.StatusCode, Method: http.MethodPost, Path: "/api/blobs"}
		var payload struct {
			Error string `json:"error"`
			Code  string `json:"code"`
		}
		if json.Unmarshal(data, &payload) == nil && payload.Error != "" {
			apiErr.Code = payload.Code
			apiErr.Message = payload.Error
		} else {
			apiErr.Message = strings.TrimSpace(string(data))
		}
		return "", 0, apiErr
	}
	var out struct {
		SHA256 string `json:"sha256"`
		Size   int64  `json:"size"`
	}
	if err := json.Unmarshal(data, &out); err != nil {
		return "", 0, fmt.Errorf("decode blob upload response: %w", err)
	}
	return out.SHA256, out.Size, nil
}

// UploadLocalFile opens localPath, hashes it, and streams it to POST /api/blobs.
func (c *Client) UploadLocalFile(ctx context.Context, localPath string) (string, int64, error) {
	file, err := os.Open(localPath)
	if err != nil {
		return "", 0, fmt.Errorf("open local file %q: %w", localPath, err)
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return "", 0, err
	}
	if info.IsDir() {
		return "", 0, fmt.Errorf("local path %q is a directory", localPath)
	}
	hasher := sha256.New()
	if _, err := io.Copy(hasher, file); err != nil {
		return "", 0, fmt.Errorf("hash local file %q: %w", localPath, err)
	}
	expected := hex.EncodeToString(hasher.Sum(nil))
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return "", 0, err
	}
	return c.UploadBlob(ctx, file, expected)
}

// DownloadURLToFile downloads a signed /dl/... or daemon-relative URL to destPath atomically.
func (c *Client) DownloadURLToFile(ctx context.Context, rawURL, destPath string) (int64, error) {
	targetURL := strings.TrimSpace(rawURL)
	if targetURL == "" {
		return 0, errors.New("empty downloadUrl")
	}
	needAuth := false
	if strings.HasPrefix(targetURL, "/") {
		if err := c.EnsureDaemon(ctx); err != nil {
			return 0, err
		}
		needAuth = !strings.HasPrefix(targetURL, "/dl/")
		targetURL = c.BaseURL() + targetURL
	} else if parsed, err := url.Parse(targetURL); err == nil {
		if strings.HasPrefix(parsed.Path, "/api/") {
			needAuth = true
		}
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, targetURL, nil)
	if err != nil {
		return 0, err
	}
	if needAuth {
		token, err := c.ResolveToken()
		if err != nil {
			return 0, fmt.Errorf("resolve studio token: %w", err)
		}
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return 0, fmt.Errorf("download %s: HTTP %d: %s", targetURL, resp.StatusCode, strings.TrimSpace(string(msg)))
	}

	dir := filepath.Dir(destPath)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return 0, err
	}
	tmp, err := os.CreateTemp(dir, ".studio-dl-*")
	if err != nil {
		return 0, err
	}
	tmpName := tmp.Name()
	closed := false
	committed := false
	defer func() {
		if !closed {
			_ = tmp.Close()
		}
		if !committed {
			_ = os.Remove(tmpName)
		}
	}()
	n, err := io.Copy(tmp, resp.Body)
	if err != nil {
		return 0, err
	}
	if err := tmp.Chmod(0o644); err != nil {
		return 0, err
	}
	if err := tmp.Close(); err != nil {
		return 0, err
	}
	closed = true
	if err := os.Rename(tmpName, destPath); err != nil {
		return 0, err
	}
	committed = true
	return n, nil
}

// OpenBrowser opens target using the configured Opener, STUDIO_OPENER env var
// (without a shell), or the OS default browser opener.
func (c *Client) OpenBrowser(target string) error {
	if c.opener != nil {
		return c.opener(target)
	}
	return OpenSystemBrowser(target)
}

// OpenSystemBrowser runs $STUDIO_OPENER <target> (without a shell) when
// STUDIO_OPENER is set, otherwise invokes the platform browser opener without
// blocking the caller on long-running processes.
func OpenSystemBrowser(target string) error {
	return opener.Open(target)
}

func normalizeHost(addr string) string {
	host, port, err := net.SplitHostPort(strings.TrimSpace(addr))
	if err != nil {
		return strings.TrimSpace(addr)
	}
	if host == "" || host == "0.0.0.0" || host == "::" {
		host = "127.0.0.1"
	}
	return net.JoinHostPort(host, port)
}

func isEphemeralAddr(addr string) bool {
	_, port, err := net.SplitHostPort(strings.TrimSpace(addr))
	return err == nil && port == "0"
}

func addrInUse(addr string) bool {
	conn, err := net.DialTimeout("tcp", normalizeHost(addr), 200*time.Millisecond)
	if err != nil {
		return false
	}
	_ = conn.Close()
	return true
}
