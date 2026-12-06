package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"image"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/agent-studio/studio/internal/browser"
	"github.com/agent-studio/studio/internal/daemon"
	mcp "github.com/mark3labs/mcp-go/mcp"
)

type fakeMCPBrowser struct {
	tasteCalls int32
	closeCalls int32
}

func (b *fakeMCPBrowser) TasteExtract(context.Context, string) (browser.TasteProfile, error) {
	atomic.AddInt32(&b.tasteCalls, 1)
	return browser.TasteProfile{
		URL:          "https://example.test",
		Palette:      []browser.ColorSample{{Color: "#ffffff", Count: 5, Role: "background"}, {Color: "#171717", Count: 4}, {Color: "#155eef", Count: 3}},
		FontFamilies: []string{"Inter"}, Radii: []string{"8px"}, Spacing: []float64{8, 16},
	}, nil
}
func (b *fakeMCPBrowser) Close() error { atomic.AddInt32(&b.closeCalls, 1); return nil }

type fakeDaemonBrowser struct{}

func (fakeDaemonBrowser) Snapshot(context.Context, string, int, int, string) ([]byte, error) {
	var buffer bytes.Buffer
	if err := png.Encode(&buffer, image.NewRGBA(image.Rect(0, 0, 2, 2))); err != nil {
		return nil, err
	}
	return buffer.Bytes(), nil
}
func (fakeDaemonBrowser) PrintPDF(context.Context, string, bool) ([]byte, error) {
	return []byte("%PDF-1.7\n"), nil
}
func (fakeDaemonBrowser) CaptureFrames(context.Context, string, int, int, int, float64, string) ([]string, error) {
	return nil, nil
}
func (fakeDaemonBrowser) TasteExtract(context.Context, string) (browser.TasteProfile, error) {
	return browser.TasteProfile{
		URL:          "https://example.test",
		Palette:      []browser.ColorSample{{Color: "#ffffff", Count: 5, Role: "background"}, {Color: "#171717", Count: 4}, {Color: "#155eef", Count: 3}},
		FontFamilies: []string{"Inter"}, Radii: []string{"8px"}, Spacing: []float64{8, 16},
	}, nil
}

func newMCPTestService(t *testing.T) *Server {
	t.Helper()
	home := t.TempDir()
	daemonServer, err := daemon.New(daemon.Config{HomeDir: home, Addr: "127.0.0.1:0", Browser: fakeDaemonBrowser{}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = daemonServer.Close() })
	httpServer := httptest.NewServer(daemonServer.Handler())
	t.Cleanup(httpServer.Close)
	if err := daemonServer.BindLocalAddr(httpServer.Listener.Addr().String()); err != nil {
		t.Fatal(err)
	}
	service, err := New(Config{HomeDir: home, Addr: strings.TrimPrefix(httpServer.URL, "http://"), DaemonURL: httpServer.URL})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = service.Close() })
	return service
}

func callTool(t *testing.T, handler func(context.Context, mcp.CallToolRequest) (*mcp.CallToolResult, error), args map[string]any) map[string]any {
	t.Helper()
	result, err := handler(context.Background(), mcp.CallToolRequest{Params: mcp.CallToolParams{Arguments: args}})
	if err != nil {
		t.Fatal(err)
	}
	if result == nil || result.IsError {
		t.Fatalf("tool returned error: %#v", result)
	}
	data, err := json.Marshal(result.StructuredContent)
	if err != nil {
		t.Fatal(err)
	}
	var value map[string]any
	if err := json.Unmarshal(data, &value); err != nil {
		t.Fatal(err)
	}
	return value
}

func artifactIDFromMCP(t *testing.T, value map[string]any) string {
	t.Helper()
	artifact, ok := value["artifact"].(map[string]any)
	if !ok {
		t.Fatalf("missing artifact in %#v", value)
	}
	id, _ := artifact["id"].(string)
	if id == "" {
		t.Fatalf("missing artifact ID in %#v", value)
	}
	return id
}

func TestMCPToolRegistrationAndArtifactActions(t *testing.T) {
	service := newMCPTestService(t)
	tools := service.MCPServer().ListTools()
	if len(tools) != 3 {
		t.Fatalf("registered %d tools, want 3", len(tools))
	}
	for _, name := range []string{"Artifact", "ArtifactData", "ArtifactComments"} {
		tool := tools[name]
		if tool == nil {
			t.Fatalf("missing tool %s", name)
		}
		if tool.Tool.InputSchema.Type != "object" || tool.Tool.InputSchema.Properties["action"] == nil {
			t.Fatalf("incomplete schema for %s: %#v", name, tool.Tool.InputSchema)
		}
	}
	if tools["Artifact"].Tool.InputSchema.Properties["prefer_embedded"] == nil {
		t.Fatal("Artifact schema does not advertise prefer_embedded")
	}
	quickstart := callTool(t, service.HandleArtifact, map[string]any{"action": "quickstart", "intent": "sales presentation deck"})
	recommendation := quickstart["recommendation"].(map[string]any)
	if recommendation["typeId"] != "slides" {
		t.Fatalf("quickstart recommendation = %#v", recommendation)
	}
	created := callTool(t, service.HandleArtifact, map[string]any{"action": "create", "type": "design-system", "title": "MCP Design System", "sessionId": "session-1"})
	dsID := artifactIDFromMCP(t, created)
	if _, err := os.Stat(filepath.Join(service.HomeDir(), "artifacts", dsID, "project", "tokens.css")); err != nil {
		t.Fatal(err)
	}
	design := callTool(t, service.HandleArtifact, map[string]any{"action": "create", "type": "design", "title": "MCP Design", "designSystemId": dsID, "sessionId": "session-1"})
	designID := artifactIDFromMCP(t, design)
	got := callTool(t, service.HandleArtifact, map[string]any{"action": "get", "id": designID})
	if got["typeSpec"] == nil || len(got["files"].([]any)) == 0 {
		t.Fatalf("incomplete get response: %#v", got)
	}
	checked := callTool(t, service.HandleArtifact, map[string]any{"action": "check", "id": designID})
	if checked["passed"] != true {
		t.Fatalf("design check failed: %#v", checked)
	}
	installed := callTool(t, service.HandleArtifact, map[string]any{"action": "install_ds", "id": designID, "designSystemId": dsID})
	if installed["ok"] != true {
		t.Fatalf("install_ds failed: %#v", installed)
	}
	listed := callTool(t, service.HandleArtifact, map[string]any{"action": "list", "type": "design"})
	if len(listed["artifacts"].([]any)) != 1 {
		t.Fatalf("list response: %#v", listed)
	}
	deleted := callTool(t, service.HandleArtifact, map[string]any{"action": "delete", "id": designID})
	if deleted["deleted"] != true {
		t.Fatalf("delete response: %#v", deleted)
	}
	if _, err := service.Artifact(context.Background(), map[string]any{"action": "get", "id": designID}); err == nil {
		t.Fatalf("soft-deleted artifact remained visible via get")
	}
}

func TestMCPGenerateDesignSystemViaDaemon(t *testing.T) {
	service := newMCPTestService(t)
	created := callTool(t, service.HandleArtifact, map[string]any{"action": "create", "type": "design-system", "title": "Daemon Generation"})
	dsID := artifactIDFromMCP(t, created)
	dsRoot := filepath.Join(service.HomeDir(), "artifacts", dsID)
	callTool(t, service.HandleArtifactData, map[string]any{
		"action": "set",
		"id":     dsID,
		"path":   "project/tokens.json",
		"value": map[string]any{
			"name":   "Daemon Generation",
			"themes": map[string]any{"light": map[string]any{"colors": map[string]any{"primary": "#0f766e"}}},
		},
	})
	value, err := service.GenerateDesignSystem(context.Background(), dsID)
	if err != nil {
		t.Fatal(err)
	}
	result, ok := value.(map[string]any)
	verMap, _ := result["version"].(map[string]any)
	if !ok || result["ok"] != true || result["id"] != dsID || verMap["number"] != float64(3) {
		t.Fatalf("unexpected generate response: %#v", value)
	}
	files, ok := result["files"].([]string)
	if !ok || len(files) != 3 {
		t.Fatalf("unexpected generated files: %#v", result["files"])
	}
	css, err := os.ReadFile(filepath.Join(dsRoot, "project", "tokens.css"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(css), "#0f766e") {
		t.Fatalf("generated CSS does not contain updated primary color:\n%s", css)
	}

	design := callTool(t, service.HandleArtifact, map[string]any{"action": "create", "type": "design", "title": "Not a Design System"})
	designID := artifactIDFromMCP(t, design)
	if _, err := service.GenerateDesignSystem(context.Background(), designID); err == nil || !strings.Contains(err.Error(), "artifact is not a design-system") {
		t.Fatalf("generate non-design-system error = %v", err)
	}
}

func TestMCPArtifactDataAndComments(t *testing.T) {
	service := newMCPTestService(t)
	created := callTool(t, service.HandleArtifact, map[string]any{"action": "create", "type": "data", "title": "MCP Data", "sessionId": "session-data"})
	id := artifactIDFromMCP(t, created)
	callTool(t, service.HandleArtifactData, map[string]any{"action": "set", "id": id, "path": "db/dash/datasets/test.json", "value": map[string]any{"name": "test", "rows": []any{1, 2}, "keep": true}})
	value := callTool(t, service.HandleArtifactData, map[string]any{"action": "get", "id": id, "path": "db/dash/datasets/test.json"})
	if value["value"].(map[string]any)["name"] != "test" {
		t.Fatalf("get response: %#v", value)
	}
	callTool(t, service.HandleArtifactData, map[string]any{"action": "patch", "id": id, "path": "db/dash/datasets/test.json", "patch": map[string]any{"rows": []any{3}, "keep": nil, "added": "yes"}})
	value = callTool(t, service.HandleArtifactData, map[string]any{"action": "get", "id": id, "path": "db/dash/datasets/test.json"})
	object := value["value"].(map[string]any)
	if object["keep"] != nil || object["added"] != "yes" || len(object["rows"].([]any)) != 1 {
		t.Fatalf("merge patch was not applied: %#v", object)
	}
	listed := callTool(t, service.HandleArtifactData, map[string]any{"action": "list", "id": id, "path": "db/dash/datasets/"})
	if len(listed["entries"].([]any)) != 2 {
		t.Fatalf("list response: %#v", listed)
	}
	callTool(t, service.HandleArtifactData, map[string]any{"action": "batch", "id": id, "operations": []any{
		map[string]any{"action": "set", "path": "db/dash/datasets/batch.json", "value": map[string]any{"ok": true}},
		map[string]any{"action": "patch", "path": "db/dash/datasets/batch.json", "value": map[string]any{"count": 2}},
	}})
	batch := callTool(t, service.HandleArtifactData, map[string]any{"action": "get", "id": id, "path": "db/dash/datasets/batch.json"})
	if batch["value"].(map[string]any)["count"] != float64(2) {
		t.Fatalf("batch response: %#v", batch)
	}
	callTool(t, service.HandleArtifactData, map[string]any{"action": "delete", "id": id, "path": "db/dash/datasets/batch.json"})

	comment := callTool(t, service.HandleArtifactComments, map[string]any{"action": "add", "id": id, "author": "reviewer", "body": "Please revise", "anchor": map[string]any{"selector": "#chart"}})
	commentID := comment["comment"].(map[string]any)["id"].(string)
	callTool(t, service.HandleArtifactComments, map[string]any{"action": "reply", "id": id, "commentId": commentID, "author": "agent", "body": "Done"})
	pending := callTool(t, service.HandleArtifactComments, map[string]any{"action": "pending", "sessionId": "session-data"})
	if len(pending["comments"].([]any)) != 2 {
		t.Fatalf("pending response: %#v", pending)
	}
	comments := callTool(t, service.HandleArtifactComments, map[string]any{"action": "list", "id": id, "includeResolved": true})
	if len(comments["comments"].([]any)) != 2 {
		t.Fatalf("comments response: %#v", comments)
	}
	callTool(t, service.HandleArtifactComments, map[string]any{"action": "resolve", "id": id, "commentId": commentID})
	remaining := callTool(t, service.HandleArtifactComments, map[string]any{"action": "pending", "sessionId": "session-data"})
	if len(remaining["comments"].([]any)) != 1 {
		t.Fatalf("resolved comment remained pending: %#v", remaining)
	}
}

func TestMCPAcceptsSnakeCaseAliases(t *testing.T) {
	service := newMCPTestService(t)
	designSystem := callTool(t, service.HandleArtifact, map[string]any{
		"action": "create", "type": "design-system", "title": "Alias DS", "session_id": "alias-session", "agent_name": "alias-agent",
	})
	dsID := artifactIDFromMCP(t, designSystem)
	design := callTool(t, service.HandleArtifact, map[string]any{
		"action": "create", "type": "design", "title": "Alias Design", "design_system_id": dsID, "session_id": "alias-session", "agent_name": "alias-agent",
	})
	id := artifactIDFromMCP(t, design)
	got := callTool(t, service.HandleArtifact, map[string]any{"action": "get", "id": id})
	artifact := got["artifact"].(map[string]any)
	if artifact["designSystemId"] != dsID || artifact["designSystemVersion"] != float64(1) || artifact["currentVersion"] != float64(1) {
		t.Fatalf("snake_case create aliases were not persisted: %#v", artifact)
	}
	installed := callTool(t, service.HandleArtifact, map[string]any{"action": "install_ds", "id": id, "design_system_id": dsID})
	if installed["ok"] != true {
		t.Fatalf("snake_case install_ds failed: %#v", installed)
	}
	comment := callTool(t, service.HandleArtifactComments, map[string]any{"action": "add", "id": id, "body": "Alias review"})
	commentID := comment["comment"].(map[string]any)["id"].(string)
	callTool(t, service.HandleArtifactComments, map[string]any{"action": "reply", "id": id, "comment_id": commentID, "body": "Alias reply"})
	pending := callTool(t, service.HandleArtifactComments, map[string]any{"action": "pending", "session_id": "alias-session"})
	if len(pending["comments"].([]any)) != 2 {
		t.Fatalf("snake_case pending failed: %#v", pending)
	}
	callTool(t, service.HandleArtifactComments, map[string]any{"action": "resolve", "id": id, "comment_id": commentID})
	comments := callTool(t, service.HandleArtifactComments, map[string]any{"action": "list", "id": id, "include_resolved": true})
	if len(comments["comments"].([]any)) != 2 {
		t.Fatalf("snake_case include_resolved failed: %#v", comments)
	}
}

func TestMCPFailsWhenDaemonUnreachableNoLocalFallback(t *testing.T) {
	home := t.TempDir()
	service, err := New(Config{
		HomeDir:   home,
		Addr:      "127.0.0.1:1",
		DaemonURL: "http://127.0.0.1:1",
		DaemonStarter: func(context.Context, StartConfig) error {
			return errors.New("daemon unavailable")
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer service.Close()

	if _, err := service.Artifact(context.Background(), map[string]any{"action": "create", "type": "page", "title": "Offline"}); err == nil {
		t.Fatal("expected error when daemon is unreachable")
	}
	if _, err := os.Stat(filepath.Join(home, "studio.db")); !os.IsNotExist(err) {
		t.Fatalf("MCP opened/created studio.db directly without a daemon: %v", err)
	}
}

func TestMCPOpenPreferEmbeddedAndSystemBrowser(t *testing.T) {
	var healthCalls int32
	var viewCalls int32
	var openCalls int32
	var starterCalls int32
	home := t.TempDir()
	const testToken = "ast_mcp_open_test_token"
	if err := os.WriteFile(filepath.Join(home, "token"), []byte(testToken+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	const id = "artifact-open-test"
	daemonServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/api/health":
			if r.Header.Get("Authorization") != "Bearer "+testToken {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			atomic.AddInt32(&healthCalls, 1)
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
		case r.URL.Path == "/api/artifacts/"+id:
			if r.Header.Get("Authorization") != "Bearer "+testToken {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"artifact": map[string]any{"id": id}})
		case strings.HasPrefix(r.URL.Path, "/a/"):
			atomic.AddInt32(&viewCalls, 1)
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte("Agent Studio"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer daemonServer.Close()

	service, err := New(Config{
		HomeDir: home, Addr: "127.0.0.1:4810", DaemonURL: daemonServer.URL,
		Opener:        func(string) error { atomic.AddInt32(&openCalls, 1); return nil },
		DaemonStarter: func(context.Context, StartConfig) error { atomic.AddInt32(&starterCalls, 1); return nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	defer service.Close()
	embedded := callTool(t, service.HandleArtifact, map[string]any{"action": "open", "id": id, "prefer_embedded": true})
	if embedded["opened_system_browser"] != false || embedded["view_url"] != daemonServer.URL+"/a/"+id {
		t.Fatalf("embedded open response: %#v", embedded)
	}
	response, err := http.Get(embedded["view_url"].(string))
	if err != nil {
		t.Fatalf("embedded view_url is not live: %v", err)
	}
	_ = response.Body.Close()
	if response.StatusCode != http.StatusOK || atomic.LoadInt32(&viewCalls) != 1 {
		t.Fatalf("embedded view_url status = %d", response.StatusCode)
	}
	if atomic.LoadInt32(&openCalls) != 0 || atomic.LoadInt32(&healthCalls) == 0 || atomic.LoadInt32(&starterCalls) != 0 {
		t.Fatal("prefer_embedded did not verify the daemon or opened a browser")
	}
	system := callTool(t, service.HandleArtifact, map[string]any{"action": "open", "id": id, "prefer_embedded": false})
	if system["opened_system_browser"] != true || atomic.LoadInt32(&openCalls) != 1 || atomic.LoadInt32(&healthCalls) == 0 {
		t.Fatalf("system open response: %#v calls=%d health=%d", system, openCalls, healthCalls)
	}
	if atomic.LoadInt32(&starterCalls) != 0 {
		t.Fatal("reachable daemon was unnecessarily started")
	}
}

func TestMCPTasteSnapshotAndExportUseRealServices(t *testing.T) {
	home := t.TempDir()
	renderer := &fakeMCPBrowser{}
	daemonServer, err := daemon.New(daemon.Config{HomeDir: home, Addr: "127.0.0.1:0", Browser: fakeDaemonBrowser{}})
	if err != nil {
		t.Fatal(err)
	}
	defer daemonServer.Close()
	httpServer := httptest.NewServer(daemonServer.Handler())
	defer httpServer.Close()
	if err := daemonServer.BindLocalAddr(httpServer.Listener.Addr().String()); err != nil {
		t.Fatal(err)
	}
	service, err := New(Config{HomeDir: home, Addr: "127.0.0.1:0", DaemonURL: httpServer.URL, Browser: renderer})
	if err != nil {
		t.Fatal(err)
	}
	defer service.Close()
	created := callTool(t, service.HandleArtifact, map[string]any{"action": "create", "type": "design-system", "title": "Taste Target"})
	id := artifactIDFromMCP(t, created)
	tasted := callTool(t, service.HandleArtifact, map[string]any{"action": "taste", "id": id, "url": "https://example.test", "applyToTokens": true})
	if tasted["profile"] == nil || tasted["tokens"] == nil || tasted["version"] != float64(2) {
		t.Fatalf("taste response: %#v", tasted)
	}
	if _, err := os.Stat(filepath.Join(home, "artifacts", id, "project", "tokens.css")); err != nil {
		t.Fatal(err)
	}
	page := callTool(t, service.HandleArtifact, map[string]any{"action": "create", "type": "page", "title": "Snapshot Page"})
	pageID := artifactIDFromMCP(t, page)
	snapshot := callTool(t, service.HandleArtifact, map[string]any{"action": "snapshot", "id": pageID, "width": 32, "height": 24})
	path, _ := snapshot["path"].(string)
	data, err := os.ReadFile(path)
	if err != nil || len(data) == 0 {
		t.Fatalf("snapshot was not written: %v", err)
	}
	if _, err := png.Decode(bytes.NewReader(data)); err != nil {
		t.Fatalf("snapshot is not PNG: %v", err)
	}
	exported := callTool(t, service.HandleArtifact, map[string]any{"action": "export", "id": pageID, "format": "html"})
	exportPath, _ := exported["path"].(string)
	html, err := os.ReadFile(exportPath)
	if err != nil || !strings.Contains(string(html), "Snapshot Page") {
		t.Fatalf("page export failed: %v %s", err, html)
	}
}

func TestMCPDirectTasteIsLazy(t *testing.T) {
	renderer := &fakeMCPBrowser{}
	service, err := New(Config{HomeDir: t.TempDir(), Browser: renderer})
	if err != nil {
		t.Fatal(err)
	}
	defer service.Close()
	if atomic.LoadInt32(&renderer.tasteCalls) != 0 {
		t.Fatal("browser used before taste action")
	}
	result, err := service.TasteURL(context.Background(), "https://example.test", "")
	if err != nil {
		t.Fatal(err)
	}
	if result.(map[string]any)["tokens"] == nil || atomic.LoadInt32(&renderer.tasteCalls) != 1 {
		t.Fatalf("taste result: %#v", result)
	}
}
