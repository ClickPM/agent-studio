package daemon

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/artifact-studio/studio/internal/browser"
	"github.com/gorilla/websocket"
	mcpclient "github.com/mark3labs/mcp-go/client"
	"github.com/mark3labs/mcp-go/client/transport"
	"github.com/mark3labs/mcp-go/mcp"
	_ "modernc.org/sqlite"
)

type stubMCPBrowser struct {
	pngBytes []byte
}

func newStubMCPBrowser(t *testing.T) *stubMCPBrowser {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 8, 8))
	for y := 0; y < 8; y++ {
		for x := 0; x < 8; x++ {
			img.Set(x, y, color.RGBA{R: 21, G: 94, B: 239, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return &stubMCPBrowser{pngBytes: buf.Bytes()}
}

func (b *stubMCPBrowser) Snapshot(_ context.Context, _ string, _, _ int, _ string) ([]byte, error) {
	return append([]byte(nil), b.pngBytes...), nil
}

func (b *stubMCPBrowser) PrintPDF(_ context.Context, _ string, _ bool) ([]byte, error) {
	return []byte("%PDF-1.4\n%%EOF\n"), nil
}

func (b *stubMCPBrowser) CaptureFrames(_ context.Context, _ string, _, _, _ int, _ float64, outDir string) ([]string, error) {
	p := filepath.Join(outDir, "frame-0001.png")
	if err := os.WriteFile(p, b.pngBytes, 0o644); err != nil {
		return nil, err
	}
	return []string{p}, nil
}

func (b *stubMCPBrowser) TasteExtract(_ context.Context, targetURL string) (browser.TasteProfile, error) {
	return browser.TasteProfile{
		URL: targetURL,
		Palette: []browser.ColorSample{
			{Color: "#155eef", Role: "accent", Count: 10},
			{Color: "#ffffff", Role: "background", Count: 20},
			{Color: "#111827", Role: "text", Count: 15},
		},
		FontFamilies: []string{"Inter"},
	}, nil
}

func startRealDaemonForMCP(t *testing.T, idle time.Duration) (*Server, string, string, string) {
	t.Helper()
	home := t.TempDir()
	srv, err := New(Config{
		HomeDir:     home,
		Addr:        "127.0.0.1:0",
		IdleTimeout: idle,
		Browser:     newStubMCPBrowser(t),
		Opener:      func(string) error { return nil },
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
		t.Fatalf("daemon exited during start: %v", err)
	case <-time.After(5 * time.Second):
		cancel()
		t.Fatal("daemon did not start")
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
	return srv, home, srv.URL(), strings.TrimSpace(string(tokBytes))
}

func newConnectedMCPClient(t *testing.T, baseURL, token, clientName, clientVersion string, extraHeaders map[string]string) (*mcpclient.Client, *mcp.InitializeResult) {
	t.Helper()
	headers := map[string]string{
		"Authorization": "Bearer " + token,
	}
	for k, v := range extraHeaders {
		headers[k] = v
	}
	c, err := mcpclient.NewStreamableHttpClient(baseURL+"/mcp", transport.WithHTTPHeaders(headers))
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if err := c.Start(ctx); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	initRes, err := c.Initialize(ctx, mcp.InitializeRequest{
		Params: mcp.InitializeParams{
			ProtocolVersion: "2025-06-18",
			ClientInfo:      mcp.Implementation{Name: clientName, Version: clientVersion},
		},
	})
	if err != nil {
		t.Fatalf("MCP initialize failed: %v", err)
	}
	return c, initRes
}

func callMCPJSON(t *testing.T, c *mcpclient.Client, name string, args map[string]any) (*mcp.CallToolResult, map[string]any) {
	t.Helper()
	res, err := c.CallTool(context.Background(), mcp.CallToolRequest{
		Params: mcp.CallToolParams{Name: name, Arguments: args},
	})
	if err != nil {
		t.Fatalf("CallTool(%s) transport error: %v", name, err)
	}
	if res == nil || len(res.Content) == 0 {
		t.Fatalf("CallTool(%s) returned empty result", name)
	}
	var text string
	for _, item := range res.Content {
		if tc, ok := item.(mcp.TextContent); ok {
			text = tc.Text
			break
		}
	}
	var out map[string]any
	if err := json.Unmarshal([]byte(text), &out); err != nil {
		t.Fatalf("CallTool(%s) text is not JSON object: %v\nraw=%s", name, err, text)
	}
	return res, out
}

func mustMCPToolOK(t *testing.T, c *mcpclient.Client, name string, args map[string]any) (*mcp.CallToolResult, map[string]any) {
	t.Helper()
	res, out := callMCPJSON(t, c, name, args)
	if res.IsError {
		t.Fatalf("CallTool(%s) unexpected error: %#v", name, out)
	}
	return res, out
}

func mustMCPToolErr(t *testing.T, c *mcpclient.Client, name string, args map[string]any, wantCode string) map[string]any {
	t.Helper()
	res, out := callMCPJSON(t, c, name, args)
	if !res.IsError {
		t.Fatalf("CallTool(%s) expected isError with code %q, got success: %#v", name, wantCode, out)
	}
	if got, _ := out["code"].(string); got != wantCode {
		t.Fatalf("CallTool(%s) error code = %q, want %q (body=%#v)", name, got, wantCode, out)
	}
	return out
}

func TestMCPTransportAuthOriginAndCookieRejection(t *testing.T) {
	_, _, baseURL, token := startRealDaemonForMCP(t, 0)
	initBody := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"t","version":"1"}}}`

	// 1. Missing Authorization -> 401
	req, _ := http.NewRequest(http.MethodPost, baseURL+"/mcp", strings.NewReader(initBody))
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("no auth /mcp status = %d, want 401", resp.StatusCode)
	}

	// 2. Origin: null with valid Bearer -> 403
	req, _ = http.NewRequest(http.MethodPost, baseURL+"/mcp", strings.NewReader(initBody))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Origin", "null")
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("Origin: null /mcp status = %d, want 403", resp.StatusCode)
	}

	// 3. Foreign Origin -> 403
	req, _ = http.NewRequest(http.MethodPost, baseURL+"/mcp", strings.NewReader(initBody))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Origin", "https://evil.example")
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("foreign Origin /mcp status = %d, want 403", resp.StatusCode)
	}

	// 4. Browser session cookie (without Bearer) -> 401 on /mcp
	sessReq, _ := http.NewRequest(http.MethodPost, baseURL+"/api/auth/session", strings.NewReader(`{"token":"`+token+`"}`))
	sessReq.Header.Set("Content-Type", "application/json")
	sessReq.Header.Set("Origin", baseURL)
	sessResp, err := http.DefaultClient.Do(sessReq)
	if err != nil {
		t.Fatal(err)
	}
	cookies := sessResp.Cookies()
	_ = sessResp.Body.Close()
	if sessResp.StatusCode != http.StatusOK || len(cookies) == 0 {
		t.Fatalf("session login failed: status=%d cookies=%d", sessResp.StatusCode, len(cookies))
	}
	req, _ = http.NewRequest(http.MethodPost, baseURL+"/mcp", strings.NewReader(initBody))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", baseURL)
	for _, ck := range cookies {
		req.AddCookie(ck)
	}
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("cookie auth on /mcp status = %d, want 401", resp.StatusCode)
	}
}

func TestMCPInitializeInstructionsAndToolCatalogue(t *testing.T) {
	_, _, baseURL, token := startRealDaemonForMCP(t, 0)
	c, initRes := newConnectedMCPClient(t, baseURL, token, "test-client", "2.0", nil)

	if len(initRes.Instructions) == 0 || len(initRes.Instructions) > 1500 {
		t.Fatalf("instructions length = %d, want 1..1500", len(initRes.Instructions))
	}
	for _, kw := range []string{"studio_quickstart", "studio_publish", "base_version", "studio_edit", "viewUrl"} {
		if !strings.Contains(initRes.Instructions, kw) {
			t.Fatalf("instructions missing %q", kw)
		}
	}

	listRes, err := c.ListTools(context.Background(), mcp.ListToolsRequest{})
	if err != nil {
		t.Fatal(err)
	}
	wantNames := []string{
		"studio_check", "studio_comments", "studio_data", "studio_delete",
		"studio_design_system", "studio_edit", "studio_export", "studio_history",
		"studio_list", "studio_open", "studio_project", "studio_publish",
		"studio_quickstart", "studio_read", "studio_rollback", "studio_share",
		"studio_snapshot", "studio_upload",
	}
	gotNames := make([]string, 0, len(listRes.Tools))
	for _, tool := range listRes.Tools {
		gotNames = append(gotNames, tool.Name)
		raw, err := json.Marshal(tool)
		if err != nil {
			t.Fatal(err)
		}
		var doc map[string]any
		if err := json.Unmarshal(raw, &doc); err != nil {
			t.Fatal(err)
		}
		schema, _ := doc["inputSchema"].(map[string]any)
		for _, forbidden := range []string{"oneOf", "anyOf", "allOf"} {
			if _, has := schema[forbidden]; has {
				t.Fatalf("tool %s has top-level %s", tool.Name, forbidden)
			}
		}
		props, _ := schema["properties"].(map[string]any)
		if _, hasAgent := props["agent"]; !hasAgent {
			t.Fatalf("tool %s missing agent parameter", tool.Name)
		}
		for propName, propVal := range props {
			if tool.Name == "studio_data" && propName == "value" {
				continue
			}
			pm, _ := propVal.(map[string]any)
			if _, hasType := pm["type"]; !hasType {
				t.Fatalf("tool %s property %s has no type", tool.Name, propName)
			}
		}
	}
	sort.Strings(gotNames)
	if strings.Join(gotNames, ",") != strings.Join(wantNames, ",") {
		t.Fatalf("tools = %v, want %v", gotNames, wantNames)
	}
}

func TestMCPAllToolsEndToEnd(t *testing.T) {
	_, home, baseURL, token := startRealDaemonForMCP(t, 0)
	c, _ := newConnectedMCPClient(t, baseURL, token, "e2e-agent", "3.1", nil)

	// 1. studio_project create / list / update
	_, projCreate := mustMCPToolOK(t, c, "studio_project", map[string]any{
		"action": "create", "name": "Alpha", "slug": "alpha", "description": "initial",
	})
	if proj, _ := projCreate["project"].(map[string]any); proj["slug"] != "alpha" {
		t.Fatalf("unexpected project: %#v", projCreate)
	}
	_, projList := mustMCPToolOK(t, c, "studio_project", map[string]any{"action": "list"})
	if list, _ := projList["projects"].([]any); len(list) < 2 {
		t.Fatalf("expected >=2 projects, got %#v", projList)
	}

	// 2. studio_publish design-system + studio_design_system generate + set project default DS
	_, dsPub := mustMCPToolOK(t, c, "studio_publish", map[string]any{
		"project": "alpha", "type": "design-system", "title": "Alpha DS", "prefer_embedded": true,
	})
	dsID := dsPub["artifact"].(map[string]any)["id"].(string)
	mustMCPToolOK(t, c, "studio_design_system", map[string]any{"action": "generate", "artifact_id": dsID})
	mustMCPToolOK(t, c, "studio_project", map[string]any{
		"action": "update", "project": "alpha", "design_system_id": dsID, "description": "updated",
	})

	// 3. studio_quickstart (explicit type + intent + project default DS)
	_, qs := mustMCPToolOK(t, c, "studio_quickstart", map[string]any{"type": "page", "project": "alpha"})
	if qs["recommendedType"] != "page" || qs["guide"] == "" {
		t.Fatalf("unexpected quickstart: %#v", qs)
	}
	if qsDS, _ := qs["designSystem"].(map[string]any); qsDS == nil || qsDS["id"] != dsID {
		t.Fatalf("quickstart did not return project default DS: %#v", qs["designSystem"])
	}
	_, qsIntent := mustMCPToolOK(t, c, "studio_quickstart", map[string]any{"intent": "build a pitch slide deck"})
	if qsIntent["recommendedType"] != "slides" {
		t.Fatalf("intent quickstart recommended %v, want slides", qsIntent["recommendedType"])
	}

	// 4. studio_publish create & update, conflict, base_version_required, local_path rejection
	_, pagePub := mustMCPToolOK(t, c, "studio_publish", map[string]any{
		"project": "alpha", "type": "page", "title": "MCP Page",
		"files":   []map[string]any{{"path": "index.html", "content": "<h1>v1</h1>"}},
		"message": "initial", "prefer_embedded": true,
	})
	pageID := pagePub["artifact"].(map[string]any)["id"].(string)
	if pagePub["viewUrl"] != baseURL+"/a/"+pageID {
		t.Fatalf("viewUrl = %v", pagePub["viewUrl"])
	}

	mustMCPToolErr(t, c, "studio_publish", map[string]any{
		"artifact_id": pageID,
		"files":       []map[string]any{{"path": "index.html", "content": "<h1>x</h1>"}},
	}, "base_version_required")

	mustMCPToolOK(t, c, "studio_publish", map[string]any{
		"artifact_id": pageID, "base_version": 1,
		"files": []map[string]any{{"path": "index.html", "content": "<h1>v2</h1>"}},
	})
	conflict := mustMCPToolErr(t, c, "studio_publish", map[string]any{
		"artifact_id": pageID, "base_version": 1,
		"files": []map[string]any{{"path": "index.html", "content": "<h1>stale</h1>"}},
	}, "version_conflict")
	if details, _ := conflict["details"].(map[string]any); details["currentVersion"] != float64(2) || !strings.Contains(details["hint"].(string), "base_version 2") {
		t.Fatalf("conflict details = %#v", conflict)
	}
	lpErr := mustMCPToolErr(t, c, "studio_publish", map[string]any{
		"artifact_id": pageID, "base_version": 2,
		"files": []map[string]any{{"path": "a.bin", "local_path": "/etc/hosts"}},
	}, "invalid_params")
	if !strings.Contains(lpErr["message"].(string), "stdio") {
		t.Fatalf("local_path error should mention stdio: %#v", lpErr)
	}

	// 5. studio_edit (ok + edit_no_match)
	_, editRes := mustMCPToolOK(t, c, "studio_edit", map[string]any{
		"artifact_id": pageID, "path": "index.html",
		"edits": []map[string]any{{"old_string": "v2", "new_string": "v3"}},
	})
	if editRes["version"].(map[string]any)["kind"] != "edit" {
		t.Fatalf("edit kind = %#v", editRes["version"])
	}
	mustMCPToolErr(t, c, "studio_edit", map[string]any{
		"artifact_id": pageID, "path": "index.html",
		"edits": []map[string]any{{"old_string": "missing", "new_string": "x"}},
	}, "edit_no_match")

	// 6. studio_read (manifest, historical manifest, single path, multi paths)
	_, manifest := mustMCPToolOK(t, c, "studio_read", map[string]any{"artifact_id": pageID})
	if manifest["artifact"].(map[string]any)["currentVersion"] != float64(3) {
		t.Fatalf("manifest = %#v", manifest)
	}
	_, v1File := mustMCPToolOK(t, c, "studio_read", map[string]any{"artifact_id": pageID, "path": "index.html", "version": 1})
	if v1File["files"].([]any)[0].(map[string]any)["content"] != "<h1>v1</h1>" {
		t.Fatalf("v1 content = %#v", v1File)
	}
	_, multi := mustMCPToolOK(t, c, "studio_read", map[string]any{"artifact_id": pageID, "paths": []string{"index.html", ".artifact.json"}})
	if len(multi["files"].([]any)) != 2 {
		t.Fatalf("multi paths = %#v", multi)
	}

	// 7. studio_list
	_, listed := mustMCPToolOK(t, c, "studio_list", map[string]any{"project": "alpha", "type": "page", "query": "MCP"})
	if len(listed["artifacts"].([]any)) != 1 {
		t.Fatalf("listed = %#v", listed)
	}

	// 8. studio_history + diff
	_, hist := mustMCPToolOK(t, c, "studio_history", map[string]any{
		"artifact_id": pageID, "from_version": 1, "to_version": 3,
	})
	if len(hist["versions"].([]any)) != 3 {
		t.Fatalf("history versions = %#v", hist["versions"])
	}
	if hist["diff"].(map[string]any)["modified"].([]any)[0].(map[string]any)["path"] != "index.html" {
		t.Fatalf("history diff = %#v", hist["diff"])
	}

	// 9. studio_rollback
	_, rb := mustMCPToolOK(t, c, "studio_rollback", map[string]any{"artifact_id": pageID, "to_version": 1})
	if rb["version"].(map[string]any)["restoredFrom"] != float64(1) {
		t.Fatalf("rollback = %#v", rb)
	}
	diskBytes, err := os.ReadFile(filepath.Join(home, "artifacts", pageID, "index.html"))
	if err != nil || string(diskBytes) != "<h1>v1</h1>" {
		t.Fatalf("disk after rollback = %q (err=%v)", string(diskBytes), err)
	}

	// 10. studio_check
	_, chk := mustMCPToolOK(t, c, "studio_check", map[string]any{"artifact_id": pageID})
	if _, ok := chk["passed"].(bool); !ok {
		t.Fatalf("check = %#v", chk)
	}

	// 11. studio_upload + publish by blob
	rawBin := []byte{0x00, 0x01, 0x02, 0x03, 0xff, 0xfe}
	sum := sha256.Sum256(rawBin)
	wantSHA := hex.EncodeToString(sum[:])
	_, up := mustMCPToolOK(t, c, "studio_upload", map[string]any{
		"content_base64": base64.StdEncoding.EncodeToString(rawBin),
	})
	if up["blob"] != wantSHA {
		t.Fatalf("upload sha = %v, want %s", up["blob"], wantSHA)
	}
	mustMCPToolErr(t, c, "studio_upload", map[string]any{"local_path": "/etc/hosts"}, "invalid_params")
	mustMCPToolOK(t, c, "studio_publish", map[string]any{
		"artifact_id": pageID, "base_version": 4,
		"files": []map[string]any{{"path": "bin/data.bin", "blob": wantSHA}},
	})

	// 12. studio_data (set, get, patch, list, batch, delete)
	_, boardPub := mustMCPToolOK(t, c, "studio_publish", map[string]any{
		"project": "alpha", "type": "whiteboard", "title": "Board", "prefer_embedded": true,
	})
	boardID := boardPub["artifact"].(map[string]any)["id"].(string)
	mustMCPToolOK(t, c, "studio_data", map[string]any{
		"action": "set", "artifact_id": boardID, "path": "db/x/a.json", "value": map[string]any{"n": 1},
	})
	mustMCPToolOK(t, c, "studio_data", map[string]any{
		"action": "patch", "artifact_id": boardID, "path": "db/x/a.json", "patch": map[string]any{"m": 2},
	})
	_, dataGet := mustMCPToolOK(t, c, "studio_data", map[string]any{
		"action": "get", "artifact_id": boardID, "path": "db/x/a.json",
	})
	if val := dataGet["value"].(map[string]any); val["n"] != float64(1) || val["m"] != float64(2) {
		t.Fatalf("data get after patch = %#v", dataGet)
	}
	mustMCPToolOK(t, c, "studio_data", map[string]any{"action": "list", "artifact_id": boardID, "path": "db/x/"})
	mustMCPToolOK(t, c, "studio_data", map[string]any{
		"action": "batch", "artifact_id": boardID,
		"operations": []map[string]any{
			{"action": "set", "path": "db/x/b.json", "value": []any{1, 2}},
			{"action": "delete", "path": "db/x/a.json"},
		},
	})
	mustMCPToolOK(t, c, "studio_data", map[string]any{"action": "delete", "artifact_id": boardID, "path": "db/x/b.json"})

	// 13. studio_comments (add, reply, list, pending, resolve)
	_, cAdd := mustMCPToolOK(t, c, "studio_comments", map[string]any{
		"action": "add", "artifact_id": pageID, "body": "tighten heading",
		"anchor": map[string]any{"selector": "h1", "time_sec": 1.5},
	})
	cid := cAdd["comment"].(map[string]any)["id"].(string)
	mustMCPToolOK(t, c, "studio_comments", map[string]any{
		"action": "reply", "artifact_id": pageID, "comment_id": cid, "body": "done",
	})
	_, cPend := mustMCPToolOK(t, c, "studio_comments", map[string]any{"action": "pending", "project": "alpha"})
	if len(cPend["comments"].([]any)) == 0 {
		t.Fatalf("pending comments empty")
	}
	mustMCPToolOK(t, c, "studio_comments", map[string]any{
		"action": "resolve", "artifact_id": pageID, "comment_id": cid,
	})
	_, cList := mustMCPToolOK(t, c, "studio_comments", map[string]any{
		"action": "list", "artifact_id": pageID, "include_resolved": true,
	})
	if len(cList["comments"].([]any)) != 2 {
		t.Fatalf("comments list = %#v", cList)
	}

	// 14. studio_design_system (install, status, taste)
	_, desPub := mustMCPToolOK(t, c, "studio_publish", map[string]any{
		"project": "alpha", "type": "design", "title": "Design", "prefer_embedded": true,
	})
	desID := desPub["artifact"].(map[string]any)["id"].(string)
	mustMCPToolOK(t, c, "studio_design_system", map[string]any{
		"action": "install", "artifact_id": desID, "design_system_id": dsID,
	})
	_, dsStat := mustMCPToolOK(t, c, "studio_design_system", map[string]any{
		"action": "status", "artifact_id": desID,
	})
	if dsStat["designSystemId"] != dsID || dsStat["outdated"] != false {
		t.Fatalf("ds status = %#v", dsStat)
	}
	_, tasteRes := mustMCPToolOK(t, c, "studio_design_system", map[string]any{
		"action": "taste", "artifact_id": dsID, "url": "https://example.com", "apply_to_tokens": true,
	})
	if tasteRes["profile"] == nil || tasteRes["version"] == nil {
		t.Fatalf("taste = %#v", tasteRes)
	}

	// 15. studio_export -> signed /dl/ URL works without auth; bad cap -> 404
	_, expRes := mustMCPToolOK(t, c, "studio_export", map[string]any{"artifact_id": pageID, "format": "html"})
	dlURL := expRes["downloadUrl"].(string)
	if !strings.HasPrefix(dlURL, baseURL+"/dl/") {
		t.Fatalf("downloadUrl = %q", dlURL)
	}
	dlResp, err := http.Get(dlURL)
	if err != nil {
		t.Fatal(err)
	}
	dlBody, _ := io.ReadAll(dlResp.Body)
	_ = dlResp.Body.Close()
	if dlResp.StatusCode != http.StatusOK || !bytes.Contains(bytes.ToLower(dlBody), []byte("<html")) {
		t.Fatalf("signed download status=%d body=%q", dlResp.StatusCode, string(dlBody))
	}
	badCapResp, err := http.Get(baseURL + "/dl/9999999999.badsignature00000000000000000000/" + pageID + "/index.html")
	if err != nil {
		t.Fatal(err)
	}
	_ = badCapResp.Body.Close()
	if badCapResp.StatusCode != http.StatusNotFound {
		t.Fatalf("invalid /dl/ cap status = %d, want 404", badCapResp.StatusCode)
	}
	saveErr := mustMCPToolErr(t, c, "studio_export", map[string]any{
		"artifact_id": pageID, "format": "html", "save_to": "/tmp/out.html",
	}, "invalid_params")
	if !strings.Contains(saveErr["message"].(string), "stdio") {
		t.Fatalf("save_to error should mention stdio: %#v", saveErr)
	}

	// 16. studio_snapshot -> returns PNG image content + JSON metadata
	snapRes, snapMeta := mustMCPToolOK(t, c, "studio_snapshot", map[string]any{
		"artifact_id": pageID, "width": 640, "height": 480, "theme": "dark",
	})
	if !strings.HasPrefix(snapMeta["downloadUrl"].(string), baseURL+"/dl/") {
		t.Fatalf("snapshot downloadUrl = %#v", snapMeta)
	}
	foundPNG := false
	for _, item := range snapRes.Content {
		if img, ok := item.(mcp.ImageContent); ok && img.MIMEType == "image/png" {
			raw, decErr := base64.StdEncoding.DecodeString(img.Data)
			if decErr == nil && bytes.HasPrefix(raw, []byte{0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a}) {
				foundPNG = true
			}
		}
	}
	if !foundPNG {
		t.Fatalf("studio_snapshot did not include valid inline PNG image content")
	}
	mustMCPToolErr(t, c, "studio_snapshot", map[string]any{"artifact_id": pageID, "save_to": "/tmp/s.png"}, "invalid_params")

	// 17. studio_open (artifact + project + root)
	_, openArt := mustMCPToolOK(t, c, "studio_open", map[string]any{"artifact_id": pageID, "prefer_embedded": true})
	if openArt["viewUrl"] != baseURL+"/a/"+pageID {
		t.Fatalf("open artifact = %#v", openArt)
	}
	_, openProj := mustMCPToolOK(t, c, "studio_open", map[string]any{"project": "alpha", "prefer_embedded": true})
	if openProj["viewUrl"] != baseURL+"/p/alpha" {
		t.Fatalf("open project = %#v", openProj)
	}

	// 18. studio_delete (soft delete)
	_, delRes := mustMCPToolOK(t, c, "studio_delete", map[string]any{"artifact_id": boardID})
	if delRes["deleted"] != true || delRes["restoreHint"] == "" {
		t.Fatalf("delete = %#v", delRes)
	}

	// Clear project default DS via empty string
	_, cleared := mustMCPToolOK(t, c, "studio_project", map[string]any{
		"action": "update", "project": "alpha", "design_system_id": "",
	})
	if cleared["project"].(map[string]any)["designSystemId"] != nil {
		t.Fatalf("expected nil designSystemId after clear: %#v", cleared)
	}
}

func TestMCPActionParamMatrixValidation(t *testing.T) {
	_, _, baseURL, token := startRealDaemonForMCP(t, 0)
	c, _ := newConnectedMCPClient(t, baseURL, token, "validator", "1.0", nil)

	_, pub := mustMCPToolOK(t, c, "studio_publish", map[string]any{
		"type": "whiteboard", "title": "Matrix Board", "prefer_embedded": true,
	})
	id := pub["artifact"].(map[string]any)["id"].(string)

	cases := []struct {
		name string
		tool string
		args map[string]any
	}{
		{"publish_unknown_key", "studio_publish", map[string]any{"type": "page", "bogus": 1}},
		{"publish_create_missing_type", "studio_publish", map[string]any{"title": "no type"}},
		{"publish_create_with_base_version", "studio_publish", map[string]any{"type": "page", "base_version": 1}},
		{"publish_create_with_delete", "studio_publish", map[string]any{"type": "page", "delete": []string{"a.txt"}}},
		{"publish_update_with_type", "studio_publish", map[string]any{"artifact_id": id, "base_version": 1, "type": "page"}},
		{"publish_float_base_version", "studio_publish", map[string]any{"artifact_id": id, "base_version": 1.5}},
		{"edit_empty_edits", "studio_edit", map[string]any{"artifact_id": id, "path": "a.txt", "edits": []any{}}},
		{"edit_empty_old_string", "studio_edit", map[string]any{"artifact_id": id, "path": "a.txt", "edits": []any{map[string]any{"old_string": "", "new_string": "x"}}}},
		{"read_both_path_and_paths", "studio_read", map[string]any{"artifact_id": id, "path": "a", "paths": []string{"a"}}},
		{"read_empty_paths", "studio_read", map[string]any{"artifact_id": id, "paths": []string{}}},
		{"history_only_from_version", "studio_history", map[string]any{"artifact_id": id, "from_version": 1}},
		{"open_both_artifact_and_project", "studio_open", map[string]any{"artifact_id": id, "project": "default"}},
		{"upload_missing_content", "studio_upload", map[string]any{}},
		{"upload_bad_base64", "studio_upload", map[string]any{"content_base64": "!!!not-base64!!!"}},
		{"export_bad_format", "studio_export", map[string]any{"artifact_id": id, "format": "exe"}},
		{"snapshot_bad_theme", "studio_snapshot", map[string]any{"artifact_id": id, "theme": "neon"}},
		// studio_data matrix
		{"data_get_with_value", "studio_data", map[string]any{"action": "get", "artifact_id": id, "path": "db/a.json", "value": 1}},
		{"data_list_with_patch", "studio_data", map[string]any{"action": "list", "artifact_id": id, "patch": map[string]any{}}},
		{"data_set_missing_value", "studio_data", map[string]any{"action": "set", "artifact_id": id, "path": "db/a.json"}},
		{"data_set_with_patch", "studio_data", map[string]any{"action": "set", "artifact_id": id, "path": "db/a.json", "value": 1, "patch": map[string]any{}}},
		{"data_patch_missing_patch", "studio_data", map[string]any{"action": "patch", "artifact_id": id, "path": "db/a.json"}},
		{"data_patch_non_object", "studio_data", map[string]any{"action": "patch", "artifact_id": id, "path": "db/a.json", "patch": "bad"}},
		{"data_delete_with_value", "studio_data", map[string]any{"action": "delete", "artifact_id": id, "path": "db/a.json", "value": 1}},
		{"data_batch_with_path", "studio_data", map[string]any{"action": "batch", "artifact_id": id, "path": "db/a.json", "operations": []any{}}},
		{"data_batch_missing_ops", "studio_data", map[string]any{"action": "batch", "artifact_id": id}},
		// studio_comments matrix
		{"comments_list_missing_artifact", "studio_comments", map[string]any{"action": "list"}},
		{"comments_list_with_body", "studio_comments", map[string]any{"action": "list", "artifact_id": id, "body": "x"}},
		{"comments_add_missing_body", "studio_comments", map[string]any{"action": "add", "artifact_id": id}},
		{"comments_add_with_comment_id", "studio_comments", map[string]any{"action": "add", "artifact_id": id, "body": "x", "comment_id": "c1"}},
		{"comments_reply_missing_comment_id", "studio_comments", map[string]any{"action": "reply", "artifact_id": id, "body": "x"}},
		{"comments_resolve_with_body", "studio_comments", map[string]any{"action": "resolve", "artifact_id": id, "comment_id": "c1", "body": "x"}},
		{"comments_pending_with_body", "studio_comments", map[string]any{"action": "pending", "body": "x"}},
		// studio_project matrix
		{"project_list_with_name", "studio_project", map[string]any{"action": "list", "name": "x"}},
		{"project_create_missing_name", "studio_project", map[string]any{"action": "create"}},
		{"project_create_with_project", "studio_project", map[string]any{"action": "create", "name": "x", "project": "default"}},
		{"project_update_missing_project", "studio_project", map[string]any{"action": "update", "name": "x"}},
		{"project_update_with_slug", "studio_project", map[string]any{"action": "update", "project": "default", "slug": "new"}},
		// studio_design_system matrix
		{"ds_status_with_url", "studio_design_system", map[string]any{"action": "status", "artifact_id": id, "url": "https://example.com"}},
		{"ds_install_with_url", "studio_design_system", map[string]any{"action": "install", "artifact_id": id, "url": "https://example.com"}},
		{"ds_generate_with_ds_id", "studio_design_system", map[string]any{"action": "generate", "artifact_id": id, "design_system_id": id}},
		{"ds_taste_missing_url", "studio_design_system", map[string]any{"action": "taste", "artifact_id": id}},
		{"ds_taste_with_base_version", "studio_design_system", map[string]any{"action": "taste", "artifact_id": id, "url": "https://example.com", "base_version": 1}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			mustMCPToolErr(t, c, tc.tool, tc.args, "invalid_params")
		})
	}
}

func TestMCPAgentLabelPrecedenceAndSessionID(t *testing.T) {
	_, home, baseURL, token := startRealDaemonForMCP(t, 0)

	// Client 1: only clientInfo (no X-Studio-Agent header)
	c1, _ := newConnectedMCPClient(t, baseURL, token, "claude-code", "1.4", nil)
	_, p1 := mustMCPToolOK(t, c1, "studio_publish", map[string]any{
		"type": "page", "title": "Labels", "files": []map[string]any{{"path": "index.html", "content": "<h1>1</h1>"}},
		"prefer_embedded": true,
	})
	artID := p1["artifact"].(map[string]any)["id"].(string)

	// Tool arg agent overrides clientInfo
	mustMCPToolOK(t, c1, "studio_publish", map[string]any{
		"artifact_id": artID, "base_version": 1,
		"files": []map[string]any{{"path": "index.html", "content": "<h1>2</h1>"}},
		"agent": "param-override",
	})

	// Client 2: X-Studio-Agent header beats clientInfo, tool arg beats header
	c2, _ := newConnectedMCPClient(t, baseURL, token, "ignored-client", "9.9", map[string]string{
		"X-Studio-Agent": "header-agent",
	})
	mustMCPToolOK(t, c2, "studio_publish", map[string]any{
		"artifact_id": artID, "base_version": 2,
		"files": []map[string]any{{"path": "index.html", "content": "<h1>3</h1>"}},
	})
	mustMCPToolOK(t, c2, "studio_publish", map[string]any{
		"artifact_id": artID, "base_version": 3,
		"files": []map[string]any{{"path": "index.html", "content": "<h1>4</h1>"}},
		"agent": "param-wins-header",
	})

	db, err := sql.Open("sqlite", filepath.Join(home, "studio.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	wantLabels := map[int]string{
		1: "claude-code/1.4",
		2: "param-override",
		3: "header-agent",
		4: "param-wins-header",
	}
	for ver, want := range wantLabels {
		var label, sess string
		if err := db.QueryRow(`SELECT agent_label, mcp_session_id FROM versions WHERE artifact_id = ? AND number = ?`, artID, ver).Scan(&label, &sess); err != nil {
			t.Fatalf("query v%d: %v", ver, err)
		}
		if label != want {
			t.Fatalf("v%d agent_label = %q, want %q", ver, label, want)
		}
		if sess == "" {
			t.Fatalf("v%d mcp_session_id was empty", ver)
		}
	}
}

func TestIdleTimeoutExitsCleanlyWithoutWSAndHoldsWithWS(t *testing.T) {
	// Part 1: Without WS client, daemon exits cleanly after IdleTimeout and releases home lock.
	home1 := t.TempDir()
	srv1, err := New(Config{HomeDir: home1, Addr: "127.0.0.1:0", IdleTimeout: 250 * time.Millisecond, Opener: func(string) error { return nil }})
	if err != nil {
		t.Fatal(err)
	}
	done1 := make(chan error, 1)
	go func() { done1 <- srv1.Start(context.Background()) }()
	select {
	case <-srv1.Started():
	case err := <-done1:
		t.Fatalf("srv1 exited early: %v", err)
	case <-time.After(3 * time.Second):
		t.Fatal("srv1 never started")
	}

	// Keep alive briefly with an HTTP request.
	time.Sleep(120 * time.Millisecond)
	resp, err := http.Get(srv1.URL() + "/healthz")
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()

	select {
	case err := <-done1:
		if err != nil {
			t.Fatalf("idle exit returned error: %v", err)
		}
	case <-time.After(3 * time.Second):
		_ = srv1.Close()
		t.Fatal("daemon with IdleTimeout=250ms did not exit after becoming idle")
	}
	// Verify home lock was released by immediately starting a second Server on home1.
	srvCheck, err := New(Config{HomeDir: home1, Addr: "127.0.0.1:0", Opener: func(string) error { return nil }})
	if err != nil {
		t.Fatalf("home lock was not released after idle exit: %v", err)
	}
	_ = srvCheck.Close()

	// Part 2: With a connected WS client, daemon does NOT exit while connected, then exits once WS closes.
	home2 := t.TempDir()
	srv2, err := New(Config{HomeDir: home2, Addr: "127.0.0.1:0", IdleTimeout: 250 * time.Millisecond, Opener: func(string) error { return nil }})
	if err != nil {
		t.Fatal(err)
	}
	done2 := make(chan error, 1)
	go func() { done2 <- srv2.Start(context.Background()) }()
	select {
	case <-srv2.Started():
	case err := <-done2:
		t.Fatalf("srv2 exited early: %v", err)
	case <-time.After(3 * time.Second):
		t.Fatal("srv2 never started")
	}
	tokBytes, err := os.ReadFile(filepath.Join(home2, "token"))
	if err != nil {
		t.Fatal(err)
	}
	token := strings.TrimSpace(string(tokBytes))
	u, _ := url.Parse(srv2.URL())
	u.Scheme = "ws"
	u.Path = "/ws"
	wsHeader := http.Header{"Authorization": []string{"Bearer " + token}}
	conn, _, err := websocket.DefaultDialer.Dial(u.String(), wsHeader)
	if err != nil {
		_ = srv2.Close()
		t.Fatalf("ws dial failed: %v", err)
	}

	// Wait > 2.5x idleTimeout; daemon must stay running while WS client is attached.
	select {
	case err := <-done2:
		_ = conn.Close()
		t.Fatalf("daemon exited while WS client was connected: %v", err)
	case <-time.After(650 * time.Millisecond):
	}

	// Close WS client; daemon should exit cleanly shortly after IdleTimeout.
	_ = conn.Close()
	select {
	case err := <-done2:
		if err != nil {
			t.Fatalf("idle exit after WS disconnect returned error: %v", err)
		}
	case <-time.After(3 * time.Second):
		_ = srv2.Close()
		t.Fatal("daemon did not exit after WS client disconnected")
	}
}
