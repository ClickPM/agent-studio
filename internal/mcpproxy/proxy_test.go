package mcpproxy_test

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/agent-studio/studio/internal/browser"
	"github.com/agent-studio/studio/internal/client"
	"github.com/agent-studio/studio/internal/daemon"
	"github.com/agent-studio/studio/internal/mcpproxy"
	_ "modernc.org/sqlite"
)

type proxyTestBrowser struct {
	pngBytes []byte
}

func newProxyTestBrowser(t *testing.T) *proxyTestBrowser {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 8, 8))
	img.Set(0, 0, color.RGBA{R: 10, G: 20, B: 30, A: 255})
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return &proxyTestBrowser{pngBytes: buf.Bytes()}
}

func (b *proxyTestBrowser) Snapshot(_ context.Context, _ string, _, _ int, _ string) ([]byte, error) {
	return append([]byte(nil), b.pngBytes...), nil
}

func (b *proxyTestBrowser) PrintPDF(_ context.Context, _ string, _ bool) ([]byte, error) {
	return []byte("%PDF-1.4\n%%EOF\n"), nil
}

func (b *proxyTestBrowser) CaptureFrames(_ context.Context, _ string, _, _, _ int, _ float64, outDir string) ([]string, error) {
	p := filepath.Join(outDir, "frame-0001.png")
	if err := os.WriteFile(p, b.pngBytes, 0o644); err != nil {
		return nil, err
	}
	return []string{p}, nil
}

func (b *proxyTestBrowser) TasteExtract(_ context.Context, u string) (browser.TasteProfile, error) {
	return browser.TasteProfile{URL: u}, nil
}

func startRealDaemon(t *testing.T) (string, string, string) {
	t.Helper()
	home := t.TempDir()
	srv, err := daemon.New(daemon.Config{
		HomeDir: home,
		Addr:    "127.0.0.1:0",
		Browser: newProxyTestBrowser(t),
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- srv.Start(ctx) }()
	select {
	case <-srv.Started():
	case err := <-done:
		t.Fatalf("daemon start failed: %v", err)
	case <-time.After(5 * time.Second):
		cancel()
		t.Fatal("daemon start timed out")
	}
	t.Cleanup(func() {
		cancel()
		select {
		case <-done:
		case <-time.After(10 * time.Second):
			t.Error("daemon did not stop")
		}
	})
	tokBytes, err := os.ReadFile(filepath.Join(home, "token"))
	if err != nil {
		t.Fatal(err)
	}
	return home, srv.URL(), strings.TrimSpace(string(tokBytes))
}

type stdioHarness struct {
	t      *testing.T
	inW    *io.PipeWriter
	outR   *bufio.Reader
	nextID int
	cancel context.CancelFunc
	done   chan error
}

func startProxyHarness(t *testing.T, cfg mcpproxy.Config) *stdioHarness {
	t.Helper()
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	cfg.Stdin = inR
	cfg.Stdout = outW

	ctx, cancel := context.WithCancel(context.Background())
	proxy, err := mcpproxy.New(ctx, cfg)
	if err != nil {
		cancel()
		t.Fatalf("mcpproxy.New failed: %v", err)
	}
	done := make(chan error, 1)
	go func() {
		err := proxy.Serve(ctx)
		_ = outW.Close()
		_ = proxy.Close()
		done <- err
	}()
	h := &stdioHarness{
		t:      t,
		inW:    inW,
		outR:   bufio.NewReader(outR),
		cancel: cancel,
		done:   done,
	}
	t.Cleanup(func() {
		_ = inW.Close()
		cancel()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Error("proxy did not exit")
		}
	})
	return h
}

func (h *stdioHarness) rpc(method string, params any) map[string]any {
	h.t.Helper()
	h.nextID++
	id := h.nextID
	reqBytes, err := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"id":      id,
		"method":  method,
		"params":  params,
	})
	if err != nil {
		h.t.Fatal(err)
	}
	if _, err := h.inW.Write(append(reqBytes, '\n')); err != nil {
		h.t.Fatalf("write rpc %s: %v", method, err)
	}
	line, err := h.outR.ReadBytes('\n')
	if err != nil {
		h.t.Fatalf("read rpc %s response: %v", method, err)
	}
	var resp map[string]any
	if err := json.Unmarshal(line, &resp); err != nil {
		h.t.Fatalf("unmarshal rpc %s: %v\nraw=%s", method, err, string(line))
	}
	return resp
}

func (h *stdioHarness) notify(method string) {
	h.t.Helper()
	reqBytes, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "method": method})
	if _, err := h.inW.Write(append(reqBytes, '\n')); err != nil {
		h.t.Fatal(err)
	}
}

func (h *stdioHarness) callTool(name string, args map[string]any) (map[string]any, map[string]any) {
	h.t.Helper()
	resp := h.rpc("tools/call", map[string]any{"name": name, "arguments": args})
	result, ok := resp["result"].(map[string]any)
	if !ok {
		h.t.Fatalf("tools/call %s missing result: %#v", name, resp)
	}
	if isErr, _ := result["isError"].(bool); isErr {
		h.t.Fatalf("tools/call %s failed: %#v", name, result)
	}
	content, _ := result["content"].([]any)
	var parsed map[string]any
	for _, item := range content {
		m, _ := item.(map[string]any)
		if m["type"] == "text" {
			_ = json.Unmarshal([]byte(m["text"].(string)), &parsed)
			break
		}
	}
	return result, parsed
}

func TestProxyThreeInterceptionsAndLabelPrecedence(t *testing.T) {
	home, baseURL, token := startRealDaemon(t)

	var openMu sync.Mutex
	var opened []string
	recordOpen := func(u string) error {
		openMu.Lock()
		opened = append(opened, u)
		openMu.Unlock()
		return nil
	}

	// Proxy 1: no --agent flag -> should forward stdio host clientInfo name/version,
	// and open browser once on presented.mode == "none" when not prefer_embedded.
	h1 := startProxyHarness(t, mcpproxy.Config{
		Client: client.Config{
			ServerURL: baseURL,
			Token:     token,
			Opener:    recordOpen,
		},
	})
	initResp := h1.rpc("initialize", map[string]any{
		"protocolVersion": "2025-06-18",
		"capabilities":    map[string]any{},
		"clientInfo":      map[string]any{"name": "host-ide", "version": "4.2"},
	})
	if instr, _ := initResp["result"].(map[string]any)["instructions"].(string); !strings.Contains(instr, "studio_publish") {
		t.Fatalf("proxy did not forward server instructions: %#v", initResp)
	}
	h1.notify("notifications/initialized")

	toolsResp := h1.rpc("tools/list", map[string]any{})
	tools := toolsResp["result"].(map[string]any)["tools"].([]any)
	if len(tools) != 17 {
		t.Fatalf("proxy tools/list count = %d, want 17", len(tools))
	}

	// Interception 1a: studio_publish with files[].local_path + Interception 3: browser open once
	localDir := t.TempDir()
	localBin := []byte{0xde, 0xad, 0xbe, 0xef, 0x00, 0x42, 0x99}
	localPath := filepath.Join(localDir, "asset.bin")
	if err := os.WriteFile(localPath, localBin, 0o644); err != nil {
		t.Fatal(err)
	}
	wantSum := sha256.Sum256(localBin)
	wantSHA := hex.EncodeToString(wantSum[:])

	_, pub1 := h1.callTool("studio_publish", map[string]any{
		"type":  "page",
		"title": "Proxy Test",
		"files": []map[string]any{
			{"path": "index.html", "content": "<h1>hello proxy</h1>"},
			{"path": "bin/asset.bin", "local_path": localPath},
		},
	})
	artID := pub1["artifact"].(map[string]any)["id"].(string)

	gotDisk, err := os.ReadFile(filepath.Join(home, "artifacts", artID, "bin", "asset.bin"))
	if err != nil || !bytes.Equal(gotDisk, localBin) {
		t.Fatalf("uploaded local_path mismatch: err=%v len=%d", err, len(gotDisk))
	}

	// Opener must have been called once with loginUrl.
	openMu.Lock()
	if len(opened) != 1 || !strings.Contains(opened[0], "/auth/login?") {
		t.Fatalf("expected 1 browser open with loginUrl, got %v", opened)
	}
	openMu.Unlock()

	// Second write should NOT re-open browser (once per proxy process).
	h1.callTool("studio_publish", map[string]any{
		"artifact_id":  artID,
		"base_version": 1,
		"files":        []map[string]any{{"path": "index.html", "content": "<h1>v2</h1>"}},
	})
	openMu.Lock()
	if len(opened) != 1 {
		t.Fatalf("second write re-opened browser unexpectedly: %v", opened)
	}
	openMu.Unlock()

	// Explicit studio_open DOES open browser again.
	h1.callTool("studio_open", map[string]any{"artifact_id": artID})
	openMu.Lock()
	if len(opened) != 2 {
		t.Fatalf("explicit studio_open should open browser, got %v", opened)
	}
	openMu.Unlock()

	// Interception 1b: studio_upload with local_path
	_, upRes := h1.callTool("studio_upload", map[string]any{"local_path": localPath})
	if upRes["blob"] != wantSHA {
		t.Fatalf("studio_upload local_path blob = %v, want %s", upRes["blob"], wantSHA)
	}

	// Interception 2a: studio_export with save_to
	exportDest := filepath.Join(localDir, "nested", "exported.html")
	_, expRes := h1.callTool("studio_export", map[string]any{
		"artifact_id": artID,
		"format":      "html",
		"save_to":     exportDest,
	})
	if expRes["savedTo"] != exportDest {
		t.Fatalf("studio_export savedTo = %#v, want %q", expRes["savedTo"], exportDest)
	}
	expData, err := os.ReadFile(exportDest)
	if err != nil || !bytes.Contains(bytes.ToLower(expData), []byte("<html")) {
		t.Fatalf("saved export invalid: err=%v data=%q", err, string(expData))
	}

	// Interception 2b: studio_snapshot with save_to preserves PNG image content AND writes local file
	snapDest := filepath.Join(localDir, "nested", "snap.png")
	snapRaw, snapMeta := h1.callTool("studio_snapshot", map[string]any{
		"artifact_id": artID,
		"save_to":     snapDest,
	})
	if snapMeta["savedTo"] != snapDest {
		t.Fatalf("studio_snapshot savedTo = %#v, want %q", snapMeta["savedTo"], snapDest)
	}
	snapBytes, err := os.ReadFile(snapDest)
	if err != nil || !bytes.HasPrefix(snapBytes, []byte{0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a}) {
		t.Fatalf("saved snapshot is not PNG: err=%v len=%d", err, len(snapBytes))
	}
	hasImage := false
	for _, item := range snapRaw["content"].([]any) {
		if m, _ := item.(map[string]any); m["type"] == "image" && m["mimeType"] == "image/png" {
			hasImage = true
		}
	}
	if !hasImage {
		t.Fatalf("studio_snapshot with save_to dropped inline PNG image content")
	}

	// Proxy 2: --agent flag overrides host clientInfo; --prefer-embedded suppresses browser open.
	var opened2 []string
	h2 := startProxyHarness(t, mcpproxy.Config{
		Client: client.Config{
			ServerURL: baseURL,
			Token:     token,
			Opener:    func(u string) error { opened2 = append(opened2, u); return nil },
		},
		Agent:          "cli-agent-flag",
		PreferEmbedded: true,
	})
	h2.rpc("initialize", map[string]any{
		"protocolVersion": "2025-06-18",
		"capabilities":    map[string]any{},
		"clientInfo":      map[string]any{"name": "should-not-win", "version": "1.0"},
	})
	h2.notify("notifications/initialized")
	h2.callTool("studio_publish", map[string]any{
		"artifact_id":  artID,
		"base_version": 2,
		"files":        []map[string]any{{"path": "index.html", "content": "<h1>v3</h1>"}},
	})
	h2.callTool("studio_publish", map[string]any{
		"artifact_id":  artID,
		"base_version": 3,
		"files":        []map[string]any{{"path": "index.html", "content": "<h1>v4</h1>"}},
		"agent":        "tool-param-wins",
	})
	if len(opened2) != 0 {
		t.Fatalf("prefer-embedded proxy opened browser: %v", opened2)
	}

	// Verify exact agent_label values recorded in SQLite.
	db, err := sql.Open("sqlite", filepath.Join(home, "studio.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	want := map[int]string{
		1: "host-ide/4.2",
		2: "host-ide/4.2",
		3: "cli-agent-flag",
		4: "tool-param-wins",
	}
	for v, wantLabel := range want {
		var got string
		if err := db.QueryRow(`SELECT agent_label FROM versions WHERE artifact_id = ? AND number = ?`, artID, v).Scan(&got); err != nil {
			t.Fatalf("query v%d: %v", v, err)
		}
		if got != wantLabel {
			t.Fatalf("v%d agent_label = %q, want %q", v, got, wantLabel)
		}
	}
}
