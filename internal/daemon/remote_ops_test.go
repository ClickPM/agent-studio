package daemon

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/artifact-studio/studio/internal/auth"
	"github.com/artifact-studio/studio/internal/browser"
	"github.com/artifact-studio/studio/internal/store"
	"github.com/gorilla/websocket"
)

func TestParseDurationWithDays(t *testing.T) {
	cases := []struct {
		in   string
		want time.Duration
	}{
		{"0", 0},
		{"0s", 0},
		{"0d", 0},
		{"24h", 24 * time.Hour},
		{"30d", 30 * 24 * time.Hour},
		{"1d12h30m", 36*time.Hour + 30*time.Minute},
		{"1.5d", 36 * time.Hour},
		{"500ms", 500 * time.Millisecond},
	}
	for _, tc := range cases {
		got, err := ParseDurationWithDays(tc.in)
		if err != nil {
			t.Fatalf("ParseDurationWithDays(%q) unexpected error: %v", tc.in, err)
		}
		if got != tc.want {
			t.Fatalf("ParseDurationWithDays(%q) = %v, want %v", tc.in, got, tc.want)
		}
	}
	for _, bad := range []string{"", "-1s", "-5d", "abc", "10x", "10", "d"} {
		if _, err := ParseDurationWithDays(bad); err == nil {
			t.Fatalf("ParseDurationWithDays(%q) expected error", bad)
		}
	}
}

func TestAdminGC(t *testing.T) {
	var nowMu sync.Mutex
	currentNow := time.Now().UTC()
	nowFn := func() time.Time {
		nowMu.Lock()
		defer nowMu.Unlock()
		return currentNow
	}

	home := t.TempDir()
	srv, err := New(Config{
		HomeDir:     home,
		Addr:        "127.0.0.1:0",
		OpenBrowser: OpenBrowserNever,
		Opener:      func(string) error { return nil },
		Now:         nowFn,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- srv.Start(ctx) }()
	t.Cleanup(func() {
		cancel()
		<-done
	})
	<-srv.Started()

	adminTok := readHomeToken(t, home)
	baseURL := srv.URL()
	httpClient := &http.Client{Timeout: 10 * time.Second}

	apiReq := func(method, path, token string, body any) (*http.Response, []byte) {
		t.Helper()
		var reader io.Reader
		if body != nil {
			raw, err := json.Marshal(body)
			if err != nil {
				t.Fatal(err)
			}
			reader = bytes.NewReader(raw)
		}
		req, err := http.NewRequest(method, baseURL+path, reader)
		if err != nil {
			t.Fatal(err)
		}
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		resp, err := httpClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		data, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatal(err)
		}
		return resp, data
	}

	// Create an agent token and confirm GC is admin-only (403).
	resp, data := apiReq(http.MethodPost, "/api/tokens", adminTok, map[string]any{"name": "gc-agent", "role": "agent"})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create agent token: %d %s", resp.StatusCode, data)
	}
	var tokResp struct {
		Token string `json:"token"`
	}
	if err := json.Unmarshal(data, &tokResp); err != nil {
		t.Fatal(err)
	}
	resp, data = apiReq(http.MethodPost, "/api/admin/gc", tokResp.Token, map[string]any{})
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("agent gc expected 403, got %d %s", resp.StatusCode, data)
	}

	// Invalid durations return 400.
	resp, _ = apiReq(http.MethodPost, "/api/admin/gc", adminTok, map[string]any{"purgeAfter": "-1h"})
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("negative purgeAfter expected 400, got %d", resp.StatusCode)
	}
	resp, _ = apiReq(http.MethodPost, "/api/admin/gc", adminTok, map[string]any{"blobGrace": "not-a-dur"})
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("invalid blobGrace expected 400, got %d", resp.StatusCode)
	}

	// Create shared blob content used by both DOOMED and KEEPER, plus a unique blob only on DOOMED.
	sharedContent := "<!doctype html><h1>shared body</h1>"
	uniqueContent := "unique doomed payload content"
	sharedSum := sha256.Sum256([]byte(sharedContent))
	sharedSHA := hex.EncodeToString(sharedSum[:])
	uniqueSum := sha256.Sum256([]byte(uniqueContent))
	uniqueSHA := hex.EncodeToString(uniqueSum[:])

	resp, data = apiReq(http.MethodPost, "/api/artifacts", adminTok, map[string]any{
		"type":  "page",
		"title": "Doomed",
		"files": []map[string]any{
			{"path": "index.html", "content": sharedContent},
			{"path": "only-doomed.txt", "content": uniqueContent},
		},
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create doomed: %d %s", resp.StatusCode, data)
	}
	var doomedResp struct {
		Artifact struct {
			ID string `json:"id"`
		} `json:"artifact"`
	}
	if err := json.Unmarshal(data, &doomedResp); err != nil {
		t.Fatal(err)
	}
	doomedID := doomedResp.Artifact.ID

	// Add a comment and an export file on DOOMED so we verify both are cleaned on purge.
	resp, data = apiReq(http.MethodPost, "/api/artifacts/"+doomedID+"/comments", adminTok, map[string]any{"body": "will be purged"})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("add comment: %d %s", resp.StatusCode, data)
	}
	doomedExportDir := filepath.Join(home, "exports", doomedID)
	if err := os.MkdirAll(doomedExportDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(doomedExportDir, "cached.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}

	resp, data = apiReq(http.MethodPost, "/api/artifacts", adminTok, map[string]any{
		"type":  "page",
		"title": "Keeper",
		"files": []map[string]any{
			{"path": "index.html", "content": sharedContent},
		},
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create keeper: %d %s", resp.StatusCode, data)
	}
	var keeperResp struct {
		Artifact struct {
			ID string `json:"id"`
		} `json:"artifact"`
	}
	if err := json.Unmarshal(data, &keeperResp); err != nil {
		t.Fatal(err)
	}
	keeperID := keeperResp.Artifact.ID

	// Upload an orphan blob not referenced by any artifact.
	orphanBytes := bytes.Repeat([]byte("orphan-blob-data-"), 64)
	orphanReq, err := http.NewRequest(http.MethodPost, baseURL+"/api/blobs", bytes.NewReader(orphanBytes))
	if err != nil {
		t.Fatal(err)
	}
	orphanReq.Header.Set("Authorization", "Bearer "+adminTok)
	orphanReq.Header.Set("Content-Type", "application/octet-stream")
	orphanResp, err := httpClient.Do(orphanReq)
	if err != nil {
		t.Fatal(err)
	}
	orphanBody, _ := io.ReadAll(orphanResp.Body)
	orphanResp.Body.Close()
	if orphanResp.StatusCode != http.StatusCreated {
		t.Fatalf("upload orphan: %d %s", orphanResp.StatusCode, orphanBody)
	}
	var orphanInfo struct {
		SHA256 string `json:"sha256"`
	}
	if err := json.Unmarshal(orphanBody, &orphanInfo); err != nil {
		t.Fatal(err)
	}

	// Insert an expired session to confirm GC cleans it (§4.2).
	expiredHash := auth.HashSecret("expired-session-for-gc")
	if err := srv.store.InsertSession(context.Background(), store.SessionRow{
		IDSHA256:   expiredHash,
		TokenName:  "local",
		CreatedAt:  currentNow.Add(-48 * time.Hour),
		ExpiresAt:  currentNow.Add(-1 * time.Hour),
		LastSeenAt: currentNow.Add(-48 * time.Hour),
	}); err != nil {
		t.Fatal(err)
	}

	// Soft-delete DOOMED.
	resp, data = apiReq(http.MethodDelete, "/api/artifacts/"+doomedID, adminTok, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("soft delete doomed: %d %s", resp.StatusCode, data)
	}

	// Default GC (30d / 24h) must NOT purge fresh data.
	resp, data = apiReq(http.MethodPost, "/api/admin/gc", adminTok, map[string]any{})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("default gc: %d %s", resp.StatusCode, data)
	}
	var gc1 GCResult
	if err := json.Unmarshal(data, &gc1); err != nil {
		t.Fatal(err)
	}
	if gc1.PurgedArtifacts != 0 || gc1.DeletedBlobs != 0 {
		t.Fatalf("default gc removed fresh data: %+v", gc1)
	}
	if _, err := os.Stat(filepath.Join(home, "artifacts", doomedID)); err != nil {
		t.Fatalf("default gc removed work tree of fresh soft-deleted artifact: %v", err)
	}

	// Advance clock by 10 days: still under 30d purgeAfter, so artifact stays,
	// while orphan blob is older than 24h blobGrace and gets deleted!
	nowMu.Lock()
	currentNow = currentNow.Add(10 * 24 * time.Hour)
	nowMu.Unlock()

	resp, data = apiReq(http.MethodPost, "/api/admin/gc", adminTok, map[string]any{"purgeAfter": "30d", "blobGrace": "24h"})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("10d gc: %d %s", resp.StatusCode, data)
	}
	var gc10d GCResult
	if err := json.Unmarshal(data, &gc10d); err != nil {
		t.Fatal(err)
	}
	if gc10d.PurgedArtifacts != 0 || gc10d.DeletedBlobs != 1 || gc10d.FreedBytes != int64(len(orphanBytes)) {
		t.Fatalf("10d gc = %+v, want purged=0 deletedBlobs=1 freed=%d", gc10d, len(orphanBytes))
	}
	if srv.blobs.Has(orphanInfo.SHA256) {
		t.Fatalf("orphan blob %s still exists on disk", orphanInfo.SHA256)
	}

	// Now run GC with purgeAfter 7d (artifact was deleted 10d ago -> purged!) and blobGrace 0s.
	resp, data = apiReq(http.MethodPost, "/api/admin/gc", adminTok, map[string]any{"purgeAfter": "7d", "blobGrace": "0s"})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("7d gc: %d %s", resp.StatusCode, data)
	}
	var gc2 GCResult
	if err := json.Unmarshal(data, &gc2); err != nil {
		t.Fatal(err)
	}
	if gc2.PurgedArtifacts != 1 || gc2.DeletedBlobs < 1 || gc2.FreedBytes <= 0 {
		t.Fatalf("7d gc = %+v, want purged=1 deletedBlobs>=1 freedBytes>0", gc2)
	}

	// Purged artifact, its work tree, export dir, comments, activity, and unique blob must be gone.
	if _, err := srv.store.GetIncludingDeleted(context.Background(), doomedID); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("purged artifact still in DB: err=%v", err)
	}
	if _, err := os.Stat(filepath.Join(home, "artifacts", doomedID)); !os.IsNotExist(err) {
		t.Fatalf("purged artifact work tree still exists: %v", err)
	}
	if _, err := os.Stat(doomedExportDir); !os.IsNotExist(err) {
		t.Fatalf("purged artifact export cache still exists: %v", err)
	}
	if srv.blobs.Has(uniqueSHA) {
		t.Fatalf("unique blob %s survived gc", uniqueSHA)
	}
	if has, err := srv.store.HasBlobRow(context.Background(), uniqueSHA); err != nil || has {
		t.Fatalf("unique blob row survived gc: has=%v err=%v", has, err)
	}
	comments, err := srv.store.ListComments(doomedID, true)
	if err != nil || len(comments) != 0 {
		t.Fatalf("purged artifact comments survived: len=%d err=%v", len(comments), err)
	}
	activity, err := srv.store.ListActivity(context.Background(), store.ActivityFilter{Limit: 100})
	if err != nil {
		t.Fatal(err)
	}
	for _, act := range activity {
		if act.ArtifactID != nil && *act.ArtifactID == doomedID {
			t.Fatalf("activity row still references purged artifact %s", doomedID)
		}
	}

	// Shared blob and KEEPER artifact must be completely untouched.
	if !srv.blobs.Has(sharedSHA) {
		t.Fatalf("shared blob %s was deleted by gc", sharedSHA)
	}
	if _, err := srv.store.Get(keeperID); err != nil {
		t.Fatalf("keeper artifact missing after gc: %v", err)
	}
	if _, err := os.Stat(filepath.Join(home, "artifacts", keeperID, "index.html")); err != nil {
		t.Fatalf("keeper work tree damaged by gc: %v", err)
	}

	// Expired session should have been cleaned by GC.
	if _, err := srv.store.GetSessionByHash(context.Background(), expiredHash); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expired session survived gc: err=%v", err)
	}
}

func TestAdminShutdown(t *testing.T) {
	home := t.TempDir()
	srv, err := New(Config{
		HomeDir:     home,
		Addr:        "127.0.0.1:0",
		OpenBrowser: OpenBrowserNever,
		Opener:      func(string) error { return nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()

	done := make(chan error, 1)
	go func() { done <- srv.Start(context.Background()) }()
	<-srv.Started()

	// Write a daemon.json owned by this PID to verify clean shutdown removes it.
	metaPath := filepath.Join(home, "daemon.json")
	metaBytes, _ := json.Marshal(map[string]any{"url": srv.URL(), "addr": srv.Addr(), "pid": os.Getpid()})
	if err := os.WriteFile(metaPath, metaBytes, 0o644); err != nil {
		t.Fatal(err)
	}

	adminTok := readHomeToken(t, home)
	httpClient := &http.Client{Timeout: 5 * time.Second}

	// Create an agent token and confirm shutdown is admin-only (403).
	req, _ := http.NewRequest(http.MethodPost, srv.URL()+"/api/tokens", strings.NewReader(`{"name":"stop-agent","role":"agent"}`))
	req.Header.Set("Authorization", "Bearer "+adminTok)
	req.Header.Set("Content-Type", "application/json")
	resp, err := httpClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	var tokResp struct {
		Token string `json:"token"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&tokResp)
	resp.Body.Close()

	agentReq, _ := http.NewRequest(http.MethodPost, srv.URL()+"/api/admin/shutdown", strings.NewReader(`{}`))
	agentReq.Header.Set("Authorization", "Bearer "+tokResp.Token)
	agentResp, err := httpClient.Do(agentReq)
	if err != nil {
		t.Fatal(err)
	}
	agentResp.Body.Close()
	if agentResp.StatusCode != http.StatusForbidden {
		t.Fatalf("agent shutdown expected 403, got %d", agentResp.StatusCode)
	}

	// Admin shutdown succeeds and exits Start cleanly.
	adminReq, _ := http.NewRequest(http.MethodPost, srv.URL()+"/api/admin/shutdown", strings.NewReader(`{}`))
	adminReq.Header.Set("Authorization", "Bearer "+adminTok)
	adminResp, err := httpClient.Do(adminReq)
	if err != nil {
		t.Fatal(err)
	}
	adminResp.Body.Close()
	if adminResp.StatusCode != http.StatusOK {
		t.Fatalf("admin shutdown expected 200, got %d", adminResp.StatusCode)
	}

	select {
	case startErr := <-done:
		if startErr != nil {
			t.Fatalf("Start returned error after admin shutdown: %v", startErr)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("daemon did not exit after admin shutdown")
	}

	if _, err := os.Stat(metaPath); !os.IsNotExist(err) {
		t.Fatalf("daemon.json was not removed on shutdown: %v", err)
	}

	// Home lock must be released so a new daemon can start immediately on the same home.
	srv2, err := New(Config{
		HomeDir:     home,
		Addr:        "127.0.0.1:0",
		OpenBrowser: OpenBrowserNever,
		Opener:      func(string) error { return nil },
	})
	if err != nil {
		t.Fatalf("re-acquire home after shutdown failed: %v", err)
	}
	_ = srv2.Close()
}

func TestIdleExitWithAndWithoutWSClient(t *testing.T) {
	t.Run("exits_without_ws_client", func(t *testing.T) {
		home := t.TempDir()
		srv, err := New(Config{
			HomeDir:     home,
			Addr:        "127.0.0.1:0",
			IdleTimeout: 180 * time.Millisecond,
			OpenBrowser: OpenBrowserNever,
			Opener:      func(string) error { return nil },
		})
		if err != nil {
			t.Fatal(err)
		}
		defer srv.Close()

		done := make(chan error, 1)
		go func() { done <- srv.Start(context.Background()) }()
		<-srv.Started()

		select {
		case err := <-done:
			if err != nil {
				t.Fatalf("idle Start error: %v", err)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("daemon did not idle out without WS client")
		}
	})

	t.Run("waits_while_ws_client_connected", func(t *testing.T) {
		home := t.TempDir()
		srv, err := New(Config{
			HomeDir:     home,
			Addr:        "127.0.0.1:0",
			IdleTimeout: 200 * time.Millisecond,
			OpenBrowser: OpenBrowserNever,
			Opener:      func(string) error { return nil },
		})
		if err != nil {
			t.Fatal(err)
		}
		defer srv.Close()

		done := make(chan error, 1)
		go func() { done <- srv.Start(context.Background()) }()
		<-srv.Started()

		token := readHomeToken(t, home)
		wsURL := "ws://" + srv.Addr() + "/ws"
		header := http.Header{"Authorization": []string{"Bearer " + token}}
		conn, _, err := websocket.DefaultDialer.Dial(wsURL, header)
		if err != nil {
			t.Fatalf("dial ws: %v", err)
		}
		t.Cleanup(func() { _ = conn.Close() })

		// Stay connected for 3x the idle timeout: daemon must remain alive.
		select {
		case err := <-done:
			t.Fatalf("daemon idled out while WS client was connected: err=%v", err)
		case <-time.After(600 * time.Millisecond):
		}

		// Close WS client: daemon must idle out cleanly shortly thereafter.
		_ = conn.Close()
		select {
		case err := <-done:
			if err != nil {
				t.Fatalf("daemon idle exit error after WS close: %v", err)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("daemon did not idle out after WS client closed")
		}
	})
}

type renderSpyBrowser struct {
	mu          sync.Mutex
	seenURLs    []string
	fetchedBody []string
}

func (r *renderSpyBrowser) fetchInternal(targetURL string) (string, error) {
	u, err := url.Parse(targetURL)
	if err != nil {
		return "", err
	}
	if u.Hostname() != "127.0.0.1" {
		return "", fmt.Errorf("expected internal 127.0.0.1 render listener, got host %q", u.Host)
	}
	resp, err := http.Get(targetURL)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", err
	}
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("internal render listener returned HTTP %d: %s", resp.StatusCode, body)
	}
	r.mu.Lock()
	r.seenURLs = append(r.seenURLs, targetURL)
	r.fetchedBody = append(r.fetchedBody, string(body))
	r.mu.Unlock()
	return string(body), nil
}

func (r *renderSpyBrowser) Snapshot(_ context.Context, targetURL string, _, _ int, _ string) ([]byte, error) {
	if _, err := r.fetchInternal(targetURL); err != nil {
		return nil, err
	}
	return []byte("\x89PNG\r\n\x1a\nfake-png-bytes"), nil
}

func (r *renderSpyBrowser) PrintPDF(_ context.Context, targetURL string, _ bool) ([]byte, error) {
	if _, err := r.fetchInternal(targetURL); err != nil {
		return nil, err
	}
	return []byte("%PDF-1.7\nfake-pdf-bytes"), nil
}

func (r *renderSpyBrowser) CaptureFrames(_ context.Context, targetURL string, _, _, _ int, _ float64, _ string) ([]string, error) {
	if _, err := r.fetchInternal(targetURL); err != nil {
		return nil, err
	}
	return nil, nil
}

func (r *renderSpyBrowser) TasteExtract(_ context.Context, _ string) (browser.TasteProfile, error) {
	return browser.TasteProfile{}, nil
}

func TestRemoteModeRenderListener(t *testing.T) {
	home := t.TempDir()
	spy := &renderSpyBrowser{}
	srv, err := New(Config{
		HomeDir:    home,
		Addr:       "127.0.0.1:0",
		Mode:       ModeRemote,
		PublicURL:  "https://as.test",
		ContentURL: "https://content.as.test",
		Browser:    spy,
		Opener:     func(string) error { return nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- srv.Start(ctx) }()
	t.Cleanup(func() {
		cancel()
		<-done
	})
	<-srv.Started()

	token := readHomeToken(t, home)
	baseAddr := "http://" + srv.Addr()
	httpClient := &http.Client{Timeout: 5 * time.Second}

	doRemoteHostReq := func(method, path, authToken string, body any) (*http.Response, []byte) {
		t.Helper()
		var reader io.Reader
		if body != nil {
			raw, _ := json.Marshal(body)
			reader = bytes.NewReader(raw)
		}
		req, err := http.NewRequest(method, baseAddr+path, reader)
		if err != nil {
			t.Fatal(err)
		}
		req.Host = "as.test"
		if authToken != "" {
			req.Header.Set("Authorization", "Bearer "+authToken)
		}
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		resp, err := httpClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		data, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatal(err)
		}
		return resp, data
	}

	// Create artifact on remote daemon with unresolvable public/content hosts.
	resp, data := doRemoteHostReq(http.MethodPost, "/api/artifacts", token, map[string]any{
		"type":  "page",
		"title": "Remote Render",
		"files": []map[string]any{
			{"path": "index.html", "content": "<!doctype html><h1>render-listener-check</h1>"},
		},
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create artifact: %d %s", resp.StatusCode, data)
	}
	var created struct {
		Artifact struct {
			ID string `json:"id"`
		} `json:"artifact"`
	}
	if err := json.Unmarshal(data, &created); err != nil {
		t.Fatal(err)
	}
	id := created.Artifact.ID

	// Snapshot must render through internal 127.0.0.1 listener and return https://as.test/dl/...
	resp, data = doRemoteHostReq(http.MethodPost, "/api/artifacts/"+id+"/snapshot", token, map[string]any{"width": 640, "height": 400})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("snapshot: %d %s", resp.StatusCode, data)
	}
	var snapResp struct {
		DownloadURL string `json:"downloadUrl"`
	}
	if err := json.Unmarshal(data, &snapResp); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(snapResp.DownloadURL, "https://as.test/dl/") {
		t.Fatalf("snapshot downloadUrl = %q, want https://as.test/dl/...", snapResp.DownloadURL)
	}
	dlResp, dlData := doRemoteHostReq(http.MethodGet, strings.TrimPrefix(snapResp.DownloadURL, "https://as.test"), "", nil)
	if dlResp.StatusCode != http.StatusOK || !bytes.HasPrefix(dlData, []byte("\x89PNG\r\n\x1a\n")) {
		t.Fatalf("snapshot download failed: status=%d len=%d", dlResp.StatusCode, len(dlData))
	}

	// PDF export must also render through the internal listener.
	resp, data = doRemoteHostReq(http.MethodPost, "/api/artifacts/"+id+"/export", token, map[string]any{"format": "pdf"})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("pdf export: %d %s", resp.StatusCode, data)
	}
	var pdfResp struct {
		DownloadURL string `json:"downloadUrl"`
	}
	if err := json.Unmarshal(data, &pdfResp); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(pdfResp.DownloadURL, "https://as.test/dl/") {
		t.Fatalf("pdf downloadUrl = %q, want https://as.test/dl/...", pdfResp.DownloadURL)
	}
	dlResp, dlData = doRemoteHostReq(http.MethodGet, strings.TrimPrefix(pdfResp.DownloadURL, "https://as.test"), "", nil)
	if dlResp.StatusCode != http.StatusOK || !bytes.HasPrefix(dlData, []byte("%PDF-")) {
		t.Fatalf("pdf download failed: status=%d len=%d", dlResp.StatusCode, len(dlData))
	}

	spy.mu.Lock()
	defer spy.mu.Unlock()
	if len(spy.seenURLs) != 2 {
		t.Fatalf("expected 2 internal render fetches, got %d", len(spy.seenURLs))
	}
	for i, u := range spy.seenURLs {
		if !strings.HasPrefix(u, "http://127.0.0.1:") || !strings.Contains(u, "/c/") {
			t.Fatalf("render URL[%d] = %q, expected http://127.0.0.1:<port>/c/...", i, u)
		}
		if strings.Contains(u, "as.test") {
			t.Fatalf("render URL[%d] leaked public/content host: %q", i, u)
		}
		if !strings.Contains(spy.fetchedBody[i], "render-listener-check") {
			t.Fatalf("render URL[%d] body mismatch: %q", i, spy.fetchedBody[i])
		}
	}

	// Tampering with the capability token on the internal listener must return 404.
	tampered := strings.Replace(spy.seenURLs[0], "/c/", "/c/badcap.", 1)
	badResp, err := http.Get(tampered)
	if err != nil {
		t.Fatal(err)
	}
	badResp.Body.Close()
	if badResp.StatusCode != http.StatusNotFound {
		t.Fatalf("tampered internal render cap expected 404, got %d", badResp.StatusCode)
	}
}

func readHomeToken(t *testing.T, home string) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(home, "token"))
	if err != nil {
		t.Fatalf("read home token: %v", err)
	}
	return strings.TrimSpace(string(raw))
}
