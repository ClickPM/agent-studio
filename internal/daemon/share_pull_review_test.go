package daemon

import (
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// agentPullFixture creates an agent share for artifactID and returns the
// public pull path plus a helper that performs unauthenticated requests.
func agentPullFixture(t *testing.T, a *testAPI, artifactID string) (string, string, func(method, path string) (*http.Response, []byte)) {
	t.Helper()
	created := a.request(http.MethodPost, "/api/artifacts/"+artifactID+"/shares", map[string]any{"kind": "agent"}, http.StatusCreated)
	prefix := strings.TrimRight(a.server.PublicOrigin(), "/") + "/api/share/"
	token := strings.TrimSuffix(strings.TrimPrefix(created["url"].(string), prefix), "/pull")
	shareID := created["share"].(map[string]any)["id"].(string)
	do := func(method, path string) (*http.Response, []byte) {
		t.Helper()
		req, _ := http.NewRequest(method, a.http.URL+path, nil)
		resp, err := a.http.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		raw, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		return resp, raw
	}
	return "/api/share/" + token + "/pull", shareID, do
}

func pullManifest(t *testing.T, do func(string, string) (*http.Response, []byte), pullPath string) map[string]any {
	t.Helper()
	resp, raw := do(http.MethodGet, pullPath)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET manifest = %d: %s", resp.StatusCode, raw)
	}
	var manifest map[string]any
	if err := json.Unmarshal(raw, &manifest); err != nil {
		t.Fatal(err)
	}
	return manifest
}

func manifestExportFormats(manifest map[string]any) []string {
	var formats []string
	for _, entry := range manifest["exports"].([]any) {
		formats = append(formats, entry.(map[string]any)["format"].(string))
	}
	return formats
}

// createPage publishes a page artifact through the versions API and returns
// its id and version number.
func createPage(t *testing.T, a *testAPI, files []any) (string, int) {
	t.Helper()
	_, created := a.jsonRequest(http.MethodPost, "/api/artifacts", map[string]any{
		"type": "page", "title": "Pinned", "files": files,
	}, nil, http.StatusCreated)
	artifact := created["artifact"].(map[string]any)
	return artifact["id"].(string), int(artifact["currentVersion"].(float64))
}

// fillExportSlots occupies every share export slot so requests queue, and
// returns a function that frees them again. The slots are also freed when the
// test ends, so a failed assertion cannot leave a request blocked forever.
func fillExportSlots(t *testing.T, srv *Server) func() {
	n := cap(srv.shareExportSlots)
	for i := 0; i < n; i++ {
		srv.shareExportSlots <- struct{}{}
	}
	var once sync.Once
	release := func() {
		once.Do(func() {
			for i := 0; i < n; i++ {
				<-srv.shareExportSlots
			}
		})
	}
	t.Cleanup(release)
	return release
}

type pullResult struct {
	resp *http.Response
	body []byte
}

func TestAgentPullDocsPDFAndBoardPNGRenderStoredContent(t *testing.T) {
	browser := &recordingBrowser{}
	a := newTestAPIWithConfig(t, Config{HomeDir: t.TempDir(), Addr: "127.0.0.1:0", Browser: browser})

	docID := a.create("docs", "Guide", "").ID
	a.request(http.MethodPut, "/api/artifacts/"+docID+"/data?path=doc/tabs/main.json", map[string]any{"value": map[string]any{
		"version": 1, "id": "main", "name": "Main",
		"content": map[string]any{"type": "doc", "content": []any{
			map[string]any{"type": "paragraph", "content": []any{map[string]any{"type": "text", "text": "Guide body."}}},
		}},
	}}, http.StatusOK)
	pullPath, _, do := agentPullFixture(t, a, docID)
	resp, raw := do(http.MethodGet, pullPath+"/export/pdf")
	if resp.StatusCode != http.StatusOK || !strings.HasPrefix(string(raw), "%PDF") {
		t.Fatalf("docs pdf export = %d %q", resp.StatusCode, raw)
	}

	boardID := a.create("whiteboard", "Board", "").ID
	a.request(http.MethodPut, "/api/artifacts/"+boardID+"/data?path=db/board/items.json", map[string]any{"value": map[string]any{
		"items": []any{map[string]any{"id": "r1", "type": "rect", "x": 0, "y": 0, "width": 100, "height": 60}},
	}}, http.StatusOK)
	boardPull, _, doBoard := agentPullFixture(t, a, boardID)
	resp, raw = doBoard(http.MethodGet, boardPull+"/export/png")
	if resp.StatusCode != http.StatusOK || resp.Header.Get("Content-Type") != "image/png" {
		t.Fatalf("board png export = %d %s", resp.StatusCode, resp.Header.Get("Content-Type"))
	}

	browser.mu.Lock()
	defer browser.mu.Unlock()
	for _, target := range append(append([]string(nil), browser.pdfURLs...), browser.snapshotURLs...) {
		if !strings.HasPrefix(target, "file://") {
			t.Fatalf("browser was pointed at %q; docs and boards have no index.html to render", target)
		}
	}
	if len(browser.pdfURLs) != 1 || len(browser.snapshotURLs) != 1 {
		t.Fatalf("renders: pdf=%v png=%v", browser.pdfURLs, browser.snapshotURLs)
	}
}

func TestAgentPullFileWithPercentInName(t *testing.T) {
	a := newTestAPI(t)
	pageID, _ := createPage(t, a, []any{
		map[string]any{"path": "index.html", "content": "<!doctype html><h1>p</h1>"},
		map[string]any{"path": "assets/50%.txt", "content": "fifty percent"},
	})
	pullPath, _, do := agentPullFixture(t, a, pageID)
	manifest := pullManifest(t, do, pullPath)
	var fileURL string
	for _, f := range manifest["files"].([]any) {
		entry := f.(map[string]any)
		if entry["path"] == "assets/50%.txt" {
			fileURL = entry["url"].(string)
		}
	}
	if !strings.HasSuffix(fileURL, "/files/assets/50%25.txt") {
		t.Fatalf("manifest url for 50%%.txt = %q", fileURL)
	}
	resp, raw := do(http.MethodGet, strings.TrimPrefix(fileURL, strings.TrimRight(a.server.PublicOrigin(), "/")))
	if resp.StatusCode != http.StatusOK || string(raw) != "fifty percent" {
		t.Fatalf("GET %s = %d %q", fileURL, resp.StatusCode, raw)
	}
	// Encoded separators are still refused.
	resp, _ = do(http.MethodGet, pullPath+"/files/assets%2F50%25.txt")
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("encoded separator = %d, want 400", resp.StatusCode)
	}
}

func TestAgentPullCustomTypeExports(t *testing.T) {
	a := newTestAPI(t)
	source := filepath.Join(t.TempDir(), "claude.html")
	if err := os.WriteFile(source, []byte(`<!doctype html><html><body><h1>Imported Pull</h1></body></html>`), 0o644); err != nil {
		t.Fatal(err)
	}
	a.request(http.MethodPost, "/api/types/import-claude", map[string]any{"srcPath": source, "id": "pull-import", "name": "Pull Import"}, http.StatusCreated)
	custom := a.create("pull-import", "Custom", "")
	pullPath, _, do := agentPullFixture(t, a, custom.ID)

	formats := manifestExportFormats(pullManifest(t, do, pullPath))
	if strings.Join(formats, ",") != "html" {
		t.Fatalf("custom type export formats = %v, want [html]", formats)
	}
	for _, format := range formats {
		resp, raw := do(http.MethodGet, pullPath+"/export/"+format)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("every advertised export must work: %s = %d %s", format, resp.StatusCode, raw)
		}
		if !strings.Contains(string(raw), "Imported Pull") {
			t.Fatalf("custom html export missing content: %s", raw)
		}
	}
}

func TestAgentPullExportIsPinnedToTheAuthorizedVersion(t *testing.T) {
	a := newTestAPI(t)
	pageID, v1 := createPage(t, a, []any{map[string]any{"path": "index.html", "content": "<!doctype html><h1>alpha-v1</h1>"}})
	pullPath, _, do := agentPullFixture(t, a, pageID)

	release := fillExportSlots(t, a.server)
	done := make(chan pullResult, 1)
	go func() {
		resp, raw := do(http.MethodGet, pullPath+"/export/html")
		done <- pullResult{resp, raw}
	}()
	time.Sleep(300 * time.Millisecond) // let the request resolve its version and queue
	a.jsonRequest(http.MethodPost, "/api/artifacts/"+pageID+"/versions", map[string]any{
		"baseVersion": v1,
		"files":       []any{map[string]any{"path": "index.html", "content": "<!doctype html><h1>bravo-v2</h1>"}},
	}, nil, http.StatusCreated)
	release()

	got := <-done
	if got.resp.StatusCode != http.StatusOK {
		t.Fatalf("queued export = %d %s", got.resp.StatusCode, got.body)
	}
	if !strings.Contains(string(got.body), "alpha-v1") || strings.Contains(string(got.body), "bravo-v2") {
		t.Fatalf("export content is not version %d: %s", v1, got.body)
	}
	if got.resp.Header.Get("X-Studio-Version") != strconv.Itoa(v1) {
		t.Fatalf("X-Studio-Version = %q, want %d", got.resp.Header.Get("X-Studio-Version"), v1)
	}

	// A fresh request sees the new version, labeled as such.
	resp, raw := do(http.MethodGet, pullPath+"/export/html")
	if !strings.Contains(string(raw), "bravo-v2") || resp.Header.Get("X-Studio-Version") != strconv.Itoa(v1+1) {
		t.Fatalf("fresh export = %s %q", resp.Header.Get("X-Studio-Version"), raw)
	}
}

func TestAgentPullExportRevokedWhileQueued(t *testing.T) {
	a := newTestAPI(t)
	pageID, _ := createPage(t, a, []any{map[string]any{"path": "index.html", "content": "<!doctype html><h1>secret</h1>"}})
	pullPath, shareID, do := agentPullFixture(t, a, pageID)

	release := fillExportSlots(t, a.server)
	done := make(chan pullResult, 1)
	go func() {
		resp, raw := do(http.MethodGet, pullPath+"/export/html")
		done <- pullResult{resp, raw}
	}()
	time.Sleep(300 * time.Millisecond)
	a.request(http.MethodDelete, "/api/artifacts/"+pageID+"/shares/"+shareID, nil, http.StatusOK)
	release()

	got := <-done
	if got.resp.StatusCode != http.StatusNotFound || strings.Contains(string(got.body), "secret") {
		t.Fatalf("export of a share revoked while queued = %d %s, want 404", got.resp.StatusCode, got.body)
	}
	if n := len(a.server.shareExportSlots); n != 0 {
		t.Fatalf("export slots still held after request: %d", n)
	}
}
