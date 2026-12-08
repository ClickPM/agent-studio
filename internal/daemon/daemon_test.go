package daemon

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/artifact-studio/studio/internal/browser"
	"github.com/artifact-studio/studio/internal/types"
	"github.com/gorilla/websocket"
	"github.com/xuri/excelize/v2"
)

type testAPI struct {
	t      *testing.T
	server *Server
	http   *httptest.Server
	token  string
}

func newTestAPI(t *testing.T) *testAPI {
	t.Helper()
	return newTestAPIWithConfig(t, Config{HomeDir: t.TempDir(), Addr: "127.0.0.1:0"})
}

func newTestAPIWithConfig(t *testing.T, cfg Config) *testAPI {
	t.Helper()
	if cfg.Opener == nil {
		cfg.Opener = func(string) error { return nil }
	}
	server, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = server.Close() })
	httpServer := httptest.NewServer(server.Handler())
	t.Cleanup(httpServer.Close)
	if err := server.BindLocalAddr(httpServer.Listener.Addr().String()); err != nil {
		t.Fatal(err)
	}
	tokenBytes, err := os.ReadFile(filepath.Join(server.HomeDir(), "token"))
	if err != nil {
		t.Fatalf("read bootstrap token: %v", err)
	}
	return &testAPI{t: t, server: server, http: httpServer, token: strings.TrimSpace(string(tokenBytes))}
}

func (a *testAPI) request(method, path string, body any, status int) map[string]any {
	a.t.Helper()
	var reader io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			a.t.Fatal(err)
		}
		reader = bytes.NewReader(data)
	}
	request, err := http.NewRequest(method, a.http.URL+path, reader)
	if err != nil {
		a.t.Fatal(err)
	}
	if a.token != "" {
		request.Header.Set("Authorization", "Bearer "+a.token)
	}
	if body != nil {
		request.Header.Set("Content-Type", "application/json")
	}
	response, err := a.http.Client().Do(request)
	if err != nil {
		a.t.Fatal(err)
	}
	defer response.Body.Close()
	data, err := io.ReadAll(response.Body)
	if err != nil {
		a.t.Fatal(err)
	}
	if response.StatusCode != status {
		a.t.Fatalf("%s %s: status %d, want %d: %s", method, path, response.StatusCode, status, data)
	}
	var result map[string]any
	if len(bytes.TrimSpace(data)) > 0 {
		if err := json.Unmarshal(data, &result); err != nil {
			a.t.Fatalf("decode %s %s: %v: %s", method, path, err, data)
		}
	}
	return result
}

func (a *testAPI) getContentBytes(artifactID, relPath string, status int) []byte {
	a.t.Helper()
	cu := a.request(http.MethodGet, "/api/artifacts/"+artifactID+"/content-url", nil, http.StatusOK)
	baseURL, _ := cu["baseUrl"].(string)
	if baseURL == "" {
		a.t.Fatalf("missing baseUrl in content-url response: %#v", cu)
	}
	req, err := http.NewRequest(http.MethodGet, baseURL+relPath, nil)
	if err != nil {
		a.t.Fatal(err)
	}
	response, err := a.http.Client().Do(req)
	if err != nil {
		a.t.Fatal(err)
	}
	defer response.Body.Close()
	data, err := io.ReadAll(response.Body)
	if err != nil {
		a.t.Fatal(err)
	}
	if response.StatusCode != status {
		a.t.Fatalf("GET %s%s: status %d, want %d: %s", baseURL, relPath, response.StatusCode, status, data)
	}
	return data
}

func (a *testAPI) workDir(id string) string {
	return filepath.Join(a.server.HomeDir(), "artifacts", id)
}

func (a *testAPI) create(typeID, title, ds string) *types.Artifact {
	a.t.Helper()
	body := map[string]any{"type": typeID, "title": title, "sessionId": "test-session", "agentName": "integration-test"}
	if ds != "" {
		body["designSystemId"] = ds
	}
	response := a.request(http.MethodPost, "/api/artifacts", body, http.StatusCreated)
	return decodeArtifact(a.t, response["artifact"])
}

func decodeArtifact(t *testing.T, value any) *types.Artifact {
	t.Helper()
	data, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	var artifact types.Artifact
	if err := json.Unmarshal(data, &artifact); err != nil {
		t.Fatal(err)
	}
	return &artifact
}

func (a *testAPI) check(id string) map[string]any {
	a.t.Helper()
	return a.request(http.MethodPost, "/api/artifacts/"+id+"/check", map[string]any{}, http.StatusOK)
}

func (a *testAPI) export(id, format string) map[string]any {
	a.t.Helper()
	return a.request(http.MethodPost, "/api/artifacts/"+id+"/export", map[string]any{"format": format}, http.StatusOK)
}

func TestDaemonAllArtifactTypesEndToEnd(t *testing.T) {
	a := newTestAPI(t)
	health := a.request(http.MethodGet, "/api/health", nil, http.StatusOK)
	if health["ok"] != true || health["version"] != Version || health["mode"] != ModeLocal || health["publicUrl"] != a.server.URL() || health["contentUrl"] != a.server.ContentURL() {
		t.Fatalf("unexpected health: %#v", health)
	}
	if _, leaked := health["home"]; leaked {
		t.Fatalf("health exposed home path: %#v", health)
	}
	typeResponse := a.request(http.MethodGet, "/api/types", nil, http.StatusOK)
	if specs, ok := typeResponse["types"].([]any); !ok || len(specs) != 9 {
		t.Fatalf("expected nine types, got %#v", typeResponse["types"])
	}

	wsURL := "ws" + strings.TrimPrefix(a.http.URL, "http") + "/ws"
	wsHeaders := http.Header{"Authorization": {"Bearer " + a.token}}
	conn, _, err := websocket.DefaultDialer.Dial(wsURL, wsHeaders)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()

	designSystem := a.create("design-system", "Integration Design System", "")
	waitForEvent(t, conn, "artifact.created", designSystem.ID)
	for _, relative := range []string{"project/tokens.css", "project/DESIGN.md", "project/manifest.json"} {
		if _, err := os.Stat(filepath.Join(a.workDir(designSystem.ID), filepath.FromSlash(relative))); err != nil {
			t.Fatalf("generated design-system file %s: %v", relative, err)
		}
	}
	assertPassed(t, a.check(designSystem.ID))

	design := a.create("design", "Integration Design", designSystem.ID)
	waitForEvent(t, conn, "artifact.created", design.ID)
	if design.DesignSystemID != designSystem.ID {
		t.Fatalf("design system was not installed: %+v", design)
	}
	original := readTestFile(t, filepath.Join(a.workDir(design.ID), "project", "home.dc.html"))
	served := a.getContentBytes(design.ID, "project/home.dc.html", http.StatusOK)
	if !bytes.Equal(served, original) {
		t.Fatal("static .dc.html bytes differ from disk")
	}
	if got := a.getContentBytes(design.ID, "project/home.dc.html", http.StatusOK); !bytes.Contains(got, []byte("x-dc")) {
		t.Fatal("served design is not a DC document")
	}
	oldText := "A clean starting point for your next idea."
	newText := "A byte-preserving integration starting point."
	patched := a.request(http.MethodPost, "/api/artifacts/"+design.ID+"/dc/patch", map[string]any{
		"path": "project/home.dc.html", "mode": "text", "oldText": oldText, "newText": newText,
	}, http.StatusOK)
	patchedContent, _ := patched["content"].(string)
	wantPatched := strings.Replace(string(original), oldText, newText, 1)
	if patchedContent != wantPatched {
		t.Fatal("DC text patch changed bytes outside the target text")
	}
	prefix := strings.Split(string(original), oldText)[0]
	suffix := strings.Split(string(original), oldText)[1]
	if !strings.HasPrefix(patchedContent, prefix) || !strings.HasSuffix(patchedContent, suffix) {
		t.Fatal("unrelated DC source bytes were not preserved")
	}
	assertPassed(t, a.check(design.ID))

	comment := a.request(http.MethodPost, "/api/artifacts/"+design.ID+"/comments", map[string]any{
		"author": "reviewer", "body": "Tighten the hero spacing", "anchor": map[string]any{"artboard": "home", "x": 12, "y": 24},
	}, http.StatusCreated)
	commentID, _ := comment["comment"].(map[string]any)["id"].(string)
	if commentID == "" {
		t.Fatalf("missing comment ID: %#v", comment)
	}
	waitForEvent(t, conn, "comment.created", design.ID)
	reply := a.request(http.MethodPost, "/api/artifacts/"+design.ID+"/comments/"+commentID+"/reply", map[string]any{
		"author": "agent", "body": "Updated the starting copy",
	}, http.StatusCreated)
	waitForEvent(t, conn, "comment.created", design.ID)
	if reply["comment"] == nil {
		t.Fatal("reply was not returned")
	}
	a.request(http.MethodPost, "/api/artifacts/"+design.ID+"/comments/"+commentID+"/resolve", map[string]any{}, http.StatusOK)
	waitForEvent(t, conn, "comment.updated", design.ID)
	comments := a.request(http.MethodGet, "/api/artifacts/"+design.ID+"/comments?includeResolved=1", nil, http.StatusOK)
	if got := len(comments["comments"].([]any)); got != 2 {
		t.Fatalf("got %d comments, want 2", got)
	}
	for _, format := range []string{"figma-html", "html", "zip"} {
		result := a.export(design.ID, format)
		assertExportFile(t, result, format)
	}
	downloadResult := a.export(design.ID, "html")
	downloadURL, _ := downloadResult["downloadUrl"].(string)
	if !strings.HasPrefix(downloadURL, a.http.URL+"/dl/") {
		t.Fatalf("downloadUrl = %q, want absolute signed /dl/ URL under %s", downloadURL, a.http.URL)
	}
	downloadReq, err := http.NewRequest(http.MethodGet, downloadURL, nil)
	if err != nil {
		t.Fatal(err)
	}
	downloadResponse, err := a.http.Client().Do(downloadReq)
	if err != nil {
		t.Fatal(err)
	}
	downloadData, err := io.ReadAll(downloadResponse.Body)
	_ = downloadResponse.Body.Close()
	if err != nil || downloadResponse.StatusCode != http.StatusOK || !strings.Contains(downloadResponse.Header.Get("Content-Disposition"), "attachment") || !bytes.Contains(downloadData, []byte("Integration Design")) {
		t.Fatalf("export download failed: status=%d disposition=%q err=%v", downloadResponse.StatusCode, downloadResponse.Header.Get("Content-Disposition"), err)
	}

	whiteboard := a.create("whiteboard", "Integration Whiteboard", "")
	a.request(http.MethodPut, "/api/artifacts/"+whiteboard.ID+"/data?path=db/board/items.json", map[string]any{"value": map[string]any{
		"width": 800, "height": 600,
		"items": []any{map[string]any{"id": "rect-1", "type": "rect", "x": 20, "y": 30, "width": 160, "height": 90, "fill": "#155eef", "name": "Blue rectangle"}},
	}}, http.StatusOK)
	waitForEvent(t, conn, "files.changed", whiteboard.ID)
	svgResult := a.export(whiteboard.ID, "svg")
	svgPath, _ := svgResult["path"].(string)
	svg := readTestFile(t, svgPath)
	if !bytes.Contains(svg, []byte("<svg")) || !bytes.Contains(svg, []byte("<rect")) || !bytes.Contains(svg, []byte("#155eef")) {
		t.Fatalf("whiteboard SVG is not real vector output: %s", svg)
	}

	slides := a.create("slides", "Integration Slides", "")
	for _, format := range []string{"pptx", "html"} {
		result := a.export(slides.ID, format)
		path := assertExportFile(t, result, format)
		if format == "pptx" {
			assertZipContains(t, path, "[Content_Types].xml", "ppt/presentation.xml", "ppt/slides/slide1.xml")
		} else if !bytes.Contains(readTestFile(t, path), []byte("Integration Slides")) {
			t.Fatal("slide HTML lost its title")
		}
	}

	docs := a.create("docs", "Integration Docs", "")
	a.request(http.MethodPut, "/api/artifacts/"+docs.ID+"/data?path=doc/tabs/main.json", map[string]any{"value": map[string]any{
		"version": 1, "id": "main", "name": "Main",
		"content": map[string]any{"type": "doc", "content": []any{
			map[string]any{"type": "heading", "attrs": map[string]any{"level": 1}, "content": []any{map[string]any{"type": "text", "text": "Integration guide"}}},
			map[string]any{"type": "paragraph", "content": []any{map[string]any{"type": "text", "text": "Real document content."}}},
		}},
	}}, http.StatusOK)
	for _, format := range []string{"docx", "md", "html"} {
		result := a.export(docs.ID, format)
		path := assertExportFile(t, result, format)
		switch format {
		case "docx":
			assertZipContains(t, path, "[Content_Types].xml", "word/document.xml")
		case "md":
			if !bytes.Contains(readTestFile(t, path), []byte("Real document content.")) {
				t.Fatal("Markdown export lost document content")
			}
		case "html":
			if !bytes.Contains(readTestFile(t, path), []byte("Real document content.")) {
				t.Fatal("HTML export lost document content")
			}
		}
	}

	sheets := a.create("sheets", "Integration Sheets", "")
	evaluated := a.request(http.MethodPost, "/api/artifacts/"+sheets.ID+"/sheets/eval", map[string]any{}, http.StatusOK)
	sheetValues := evaluated["sheets"].(map[string]any)["Sheet 1"].([]any)
	if got := fmt.Sprint(sheetValues[1].([]any)[3]); got != "37.5" {
		t.Fatalf("=B2*C2 evaluated to %q, want 37.5", got)
	}
	if got := fmt.Sprint(sheetValues[3].([]any)[3]); got != "46.5" {
		t.Fatalf("=SUM(D2:D3) evaluated to %q, want 46.5", got)
	}
	imported := a.request(http.MethodPost, "/api/artifacts/"+sheets.ID+"/sheets/import-csv", map[string]any{
		"csv": "name,quantity\nAlpha,2\nBeta,3\n", "sheetName": "Imported",
	}, http.StatusOK)
	if imported["ok"] != true || imported["sheet"] == nil {
		t.Fatalf("CSV import failed: %#v", imported)
	}
	for _, format := range []string{"xlsx", "csv"} {
		result := a.export(sheets.ID, format)
		path := assertExportFile(t, result, format)
		if format == "xlsx" {
			assertZipContains(t, path, "[Content_Types].xml", "xl/workbook.xml")
			workbook, err := excelize.OpenFile(path)
			if err != nil {
				t.Fatalf("open exported workbook: %v", err)
			}
			_ = workbook.Close()
		} else {
			rows, err := csv.NewReader(bytes.NewReader(readTestFile(t, path))).ReadAll()
			if err != nil || len(rows) < 2 {
				t.Fatalf("invalid exported CSV: rows=%v err=%v", rows, err)
			}
		}
	}

	data := a.create("data", "Integration Data", "")
	a.request(http.MethodPut, "/api/artifacts/"+data.ID+"/data?path=db/dash/datasets/sample.json", map[string]any{"value": map[string]any{
		"version": 1, "name": "sample", "columns": []string{"label", "value"},
		"rows": []any{map[string]any{"label": "Updated", "value": 99}},
	}}, http.StatusOK)
	for _, format := range []string{"json", "html"} {
		result := a.export(data.ID, format)
		path := assertExportFile(t, result, format)
		if format == "json" && !bytes.Contains(readTestFile(t, path), []byte("Updated")) {
			t.Fatal("dataset JSON export lost updated data")
		}
		if format == "html" && !bytes.Contains(readTestFile(t, path), []byte("Updated")) {
			t.Fatal("dashboard HTML export lost updated data")
		}
	}

	motion := a.create("motion", "Integration Motion", "")
	for _, relative := range []string{"db/film/meta.json", "project/scenes/scene-01.html"} {
		if _, err := os.Stat(filepath.Join(a.workDir(motion.ID), filepath.FromSlash(relative))); err != nil {
			t.Fatalf("motion file %s: %v", relative, err)
		}
	}
	for _, format := range []string{"html", "zip"} {
		assertExportFile(t, a.export(motion.ID, format), format)
	}

	page := a.create("page", "Integration Page", "")
	assertPassed(t, a.check(page.ID))
	if _, err := os.Stat(filepath.Join(a.workDir(page.ID), ".artifact.json")); err != nil {
		t.Fatal(err)
	}
	assertExportFile(t, a.export(page.ID, "html"), "html")

	deleted := a.request(http.MethodDelete, "/api/artifacts/"+page.ID, nil, http.StatusOK)
	if deleted["deleted"] != true {
		t.Fatalf("delete response: %#v", deleted)
	}
	a.request(http.MethodGet, "/api/artifacts/"+page.ID, nil, http.StatusNotFound)
}

func TestDaemonFileConfinementSupportFallbackAndUI(t *testing.T) {
	a := newTestAPI(t)
	design := a.create("design", "Confinement", "")
	originalSupport := readTestFile(t, filepath.Join(a.workDir(design.ID), "project", "support.js"))
	if err := os.Remove(filepath.Join(a.workDir(design.ID), "project", "support.js")); err != nil {
		t.Fatal(err)
	}
	fallback := a.getContentBytes(design.ID, "project/support.js", http.StatusOK)
	if !bytes.Equal(fallback, originalSupport) {
		t.Fatal("fallback support.js differs from registry.Scaffold output")
	}
	rootFallback := a.getContentBytes(design.ID, "support.js", http.StatusOK)
	if !bytes.Equal(rootFallback, originalSupport) {
		t.Fatal("root fallback support.js differs from registry.Scaffold output")
	}
	for _, unsafe := range []string{"../studio.db", "..%2Fstudio.db", "/etc/passwd", `..\studio.db`} {
		req, err := http.NewRequest(http.MethodGet, a.http.URL+"/api/artifacts/"+design.ID+"/file?path="+unsafe, nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+a.token)
		response, err := a.http.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = response.Body.Close()
		if response.StatusCode < 400 || response.StatusCode == http.StatusUnauthorized {
			t.Fatalf("unsafe path %q returned %d", unsafe, response.StatusCode)
		}
	}
	outside := filepath.Join(t.TempDir(), "secret.txt")
	if err := os.WriteFile(outside, []byte("secret"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(a.workDir(design.ID), "project", "escape.txt")); err != nil {
		t.Fatal(err)
	}
	symlinkReq, err := http.NewRequest(http.MethodGet, a.http.URL+"/api/artifacts/"+design.ID+"/file?path=project/escape.txt", nil)
	if err != nil {
		t.Fatal(err)
	}
	symlinkReq.Header.Set("Authorization", "Bearer "+a.token)
	response, err := a.http.Client().Do(symlinkReq)
	if err != nil {
		t.Fatal(err)
	}
	bodyBytes, _ := io.ReadAll(response.Body)
	_ = response.Body.Close()
	// Reads come from the HEAD manifest via blobs, so a planted disk symlink is
	// invisible (404) and cannot leak the outside file.
	if response.StatusCode != http.StatusNotFound || bytes.Contains(bodyBytes, []byte("secret")) {
		t.Fatalf("symlink read status = %d body=%q, want 404 without secret", response.StatusCode, bodyBytes)
	}
	badData := a.request(http.MethodPut, "/api/artifacts/"+design.ID+"/data?path=../escape.json", map[string]any{"value": true}, http.StatusBadRequest)
	if badData["code"] != "unsafe_path" {
		t.Fatalf("unsafe data path code = %#v, want unsafe_path", badData["code"])
	}
	a.request(http.MethodGet, "/api/artifacts/"+design.ID+"/export/download?file=../studio.db", nil, http.StatusBadRequest)
	a.request(http.MethodGet, "/api/not-a-route", nil, http.StatusNotFound)
	ui := getBytes(t, a.http, "/a/"+design.ID, http.StatusOK)
	if !bytes.Contains(ui, []byte("Artifact Studio")) {
		t.Fatalf("SPA fallback did not return a usable page: %s", ui)
	}
}

func TestDaemonBrowserIsLazyAndUnavailableIs503(t *testing.T) {
	calls := 0
	a := newTestAPIWithConfig(t, Config{
		HomeDir: t.TempDir(), Addr: "127.0.0.1:0",
		BrowserFactory: func(context.Context) (Browser, error) {
			calls++
			return nil, browser.ErrBrowserUnavailable
		},
	})
	design := a.create("design", "Browser Lazy", "")
	if calls != 0 {
		t.Fatal("browser launched during artifact creation")
	}
	a.request(http.MethodPost, "/api/artifacts/"+design.ID+"/snapshot", map[string]any{}, http.StatusServiceUnavailable)
	if calls != 1 {
		t.Fatalf("browser factory calls = %d, want 1", calls)
	}
	a.request(http.MethodPost, "/api/artifacts/"+design.ID+"/export", map[string]any{"format": "png"}, http.StatusServiceUnavailable)
}

func TestDaemonStartBindsEphemeralPortAndCloses(t *testing.T) {
	server, err := New(Config{HomeDir: t.TempDir(), Addr: "127.0.0.1:0", Opener: func(string) error { return nil }})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- server.Start(ctx) }()
	deadline := time.Now().Add(3 * time.Second)
	for server.Addr() == "127.0.0.1:0" && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if server.Addr() == "127.0.0.1:0" {
		t.Fatal("server did not bind an ephemeral port")
	}
	response, err := http.Get(server.URL() + "/healthz")
	if err != nil {
		t.Fatal(err)
	}
	_ = response.Body.Close()
	if response.StatusCode != http.StatusOK {
		t.Fatalf("/healthz status = %d, want 200", response.StatusCode)
	}
	cancel()
	select {
	case err := <-done:
		if err != context.Canceled {
			t.Fatalf("Start returned %v, want context.Canceled", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Start did not shut down")
	}
}

func assertPassed(t *testing.T, result map[string]any) {
	t.Helper()
	if result["passed"] != true || result["errorCount"] != float64(0) {
		t.Fatalf("conformance did not pass: %#v", result)
	}
}

func assertExportFile(t *testing.T, result map[string]any, format string) string {
	t.Helper()
	path, _ := result["path"].(string)
	if path == "" {
		t.Fatalf("export %s returned no path: %#v", format, result)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("export %s: %v", format, err)
	}
	if info.Size() == 0 {
		t.Fatalf("export %s is empty", format)
	}
	if result["format"] != format || result["mimeType"] == "" || result["downloadUrl"] == nil {
		t.Fatalf("incomplete export response: %#v", result)
	}
	return path
}

func assertZipContains(t *testing.T, path string, names ...string) {
	t.Helper()
	reader, err := zip.OpenReader(path)
	if err != nil {
		t.Fatalf("open zip %s: %v", path, err)
	}
	defer reader.Close()
	present := map[string]bool{}
	for _, file := range reader.File {
		present[file.Name] = true
	}
	for _, name := range names {
		if !present[name] {
			t.Fatalf("zip %s missing %s", path, name)
		}
	}
}

func readTestFile(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func getBytes(t *testing.T, server *httptest.Server, path string, status int) []byte {
	t.Helper()
	response, err := http.Get(server.URL + path)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	data, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatal(err)
	}
	if response.StatusCode != status {
		t.Fatalf("GET %s: status %d, want %d: %s", path, response.StatusCode, status, data)
	}
	return data
}

func waitForEvent(t *testing.T, conn *websocket.Conn, eventType, artifactID string) types.Event {
	t.Helper()
	_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	for {
		var event types.Event
		if err := conn.ReadJSON(&event); err != nil {
			t.Fatalf("waiting for %s/%s: %v", eventType, artifactID, err)
		}
		if event.Type == eventType && event.ArtifactID == artifactID {
			return event
		}
	}
}
