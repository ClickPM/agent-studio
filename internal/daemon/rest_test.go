package daemon

import (
	"bytes"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDaemonRemainingRESTContract(t *testing.T) {
	a := newTestAPI(t)
	page := a.create("page", "Original Title", "")
	artifact := a.request(http.MethodGet, "/api/artifacts/"+page.ID, nil, http.StatusOK)
	if artifact["artifact"] == nil || artifact["typeSpec"] == nil || artifact["files"] == nil {
		t.Fatalf("get artifact response is incomplete: %#v", artifact)
	}
	patched := a.request(http.MethodPatch, "/api/artifacts/"+page.ID, map[string]any{"title": "Patched Title"}, http.StatusOK)
	if patched["artifact"].(map[string]any)["title"] != "Patched Title" {
		t.Fatalf("patch response: %#v", patched)
	}
	a.request(http.MethodPut, "/api/artifacts/"+page.ID+"/file?path=notes/hello.txt", map[string]any{"content": "hello π"}, http.StatusOK)
	file := a.request(http.MethodGet, "/api/artifacts/"+page.ID+"/file?path=notes/hello.txt", nil, http.StatusOK)
	if file["path"] != "notes/hello.txt" || file["content"] != "hello π" {
		t.Fatalf("file response: %#v", file)
	}
	files := a.request(http.MethodGet, "/api/artifacts/"+page.ID+"/files", nil, http.StatusOK)
	if !containsFilePath(files["files"].([]any), "notes/hello.txt") {
		t.Fatalf("files response: %#v", files)
	}
	a.request(http.MethodPut, "/api/artifacts/"+page.ID+"/file?path=notes/hello.txt", map[string]any{}, http.StatusBadRequest)
	a.request(http.MethodPut, "/api/artifacts/"+page.ID+"/file?path=../escape.txt", map[string]any{"content": "bad"}, http.StatusBadRequest)

	a.request(http.MethodPut, "/api/artifacts/"+page.ID+"/data?path=data/test.json", map[string]any{"value": map[string]any{"count": 1, "keep": "yes"}}, http.StatusOK)
	a.request(http.MethodPatch, "/api/artifacts/"+page.ID+"/data?path=data/test.json", map[string]any{"patch": map[string]any{"count": 2, "keep": nil}}, http.StatusOK)
	value := a.request(http.MethodGet, "/api/artifacts/"+page.ID+"/data?path=data/test.json", nil, http.StatusOK)
	object := value["value"].(map[string]any)
	if object["count"] != float64(2) || object["keep"] != nil {
		t.Fatalf("data patch response: %#v", value)
	}
	entries := a.request(http.MethodGet, "/api/artifacts/"+page.ID+"/data?path=data/", nil, http.StatusOK)
	if len(entries["entries"].([]any)) != 1 {
		t.Fatalf("data list response: %#v", entries)
	}
	a.request(http.MethodPut, "/api/artifacts/"+page.ID+"/data?path=data/test.json", map[string]any{}, http.StatusBadRequest)
	a.request(http.MethodPost, "/api/artifacts/"+page.ID+"/data/batch", map[string]any{}, http.StatusBadRequest)
	a.request(http.MethodPost, "/api/artifacts/"+page.ID+"/data/batch", map[string]any{"operations": []any{
		map[string]any{"action": "set", "path": "data/batch.json", "value": map[string]any{"ok": true}},
		map[string]any{"action": "patch", "path": "data/batch.json", "value": map[string]any{"count": 3}},
	}}, http.StatusOK)
	batch := a.request(http.MethodGet, "/api/artifacts/"+page.ID+"/data?path=data/batch.json", nil, http.StatusOK)
	if batch["value"].(map[string]any)["count"] != float64(3) {
		t.Fatalf("batch response: %#v", batch)
	}
	a.request(http.MethodDelete, "/api/artifacts/"+page.ID+"/data?path=data/batch.json", nil, http.StatusOK)

	ds := a.create("design-system", "REST Design System", "")
	generated := a.request(http.MethodPost, "/api/artifacts/"+ds.ID+"/design-system/generate", map[string]any{}, http.StatusOK)
	if generated["artifact"] == nil || generated["version"] == nil || generated["presented"] == nil {
		t.Fatalf("generate response: %#v", generated)
	}
	installed := a.request(http.MethodPost, "/api/artifacts/"+page.ID+"/design-system/install", map[string]any{"designSystemId": ds.ID}, http.StatusOK)
	if installed["artifact"].(map[string]any)["designSystemId"] != ds.ID || installed["version"] == nil {
		t.Fatalf("install response: %#v", installed)
	}

	comment := a.request(http.MethodPost, "/api/artifacts/"+page.ID+"/comments", map[string]any{"body": "Parent"}, http.StatusCreated)
	parentID := comment["comment"].(map[string]any)["id"].(string)
	child := a.request(http.MethodPost, "/api/artifacts/"+page.ID+"/comments", map[string]any{"body": "Child", "parentId": parentID}, http.StatusCreated)
	if child["comment"].(map[string]any)["parentId"] != parentID {
		t.Fatalf("parentId comment response: %#v", child)
	}

	source := filepath.Join(t.TempDir(), "claude.html")
	if err := os.WriteFile(source, []byte(`<!doctype html><html><body><h1>REST Import</h1></body></html>`), 0o644); err != nil {
		t.Fatal(err)
	}
	imported := a.request(http.MethodPost, "/api/types/import-claude", map[string]any{"srcPath": source, "id": "rest-import", "name": "REST Import"}, http.StatusCreated)
	if imported["type"].(map[string]any)["id"] != "rest-import" {
		t.Fatalf("import response: %#v", imported)
	}
	custom := a.create("rest-import", "Custom Artifact", "")
	if data := a.getContentBytes(custom.ID, "index.html", http.StatusOK); !bytes.Contains(data, []byte("REST Import")) {
		t.Fatalf("custom index was not served: %s", data)
	}
}

func containsFilePath(values []any, want string) bool {
	for _, value := range values {
		if m, ok := value.(map[string]any); ok {
			if p, ok := m["path"].(string); ok && strings.TrimSpace(p) == want {
				return true
			}
		}
	}
	return false
}

func TestDaemonCheckDiagnosticsUseRelativePaths(t *testing.T) {
	a := newTestAPI(t)
	design := a.create("design", "Relative Diag Check", "")
	badHTML := `<!doctype html><html><head><script src="./support.js"></script></head><body><x-dc><h1>{{ 1 + 1 }}</h1></x-dc></body></html>`
	a.request(http.MethodPut, "/api/artifacts/"+design.ID+"/file?path=project/home.dc.html", map[string]any{"content": badHTML}, http.StatusOK)

	checked := a.request(http.MethodPost, "/api/artifacts/"+design.ID+"/check", map[string]any{}, http.StatusOK)
	if checked["passed"] != false {
		t.Fatalf("expected conformance check to fail for invalid dc expression: %#v", checked)
	}
	diags, ok := checked["diagnostics"].([]any)
	if !ok || len(diags) == 0 {
		t.Fatalf("expected non-empty diagnostics: %#v", checked)
	}
	workDir := a.workDir(design.ID)
	for _, item := range diags {
		diag := item.(map[string]any)
		file, _ := diag["file"].(string)
		if filepath.IsAbs(file) || strings.Contains(file, workDir) {
			t.Fatalf("diagnostic leaked absolute server path: %q (root=%q)", file, workDir)
		}
	}
}
