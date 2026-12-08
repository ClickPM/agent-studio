package daemon

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/artifact-studio/studio/internal/auth"
	"github.com/artifact-studio/studio/internal/store"
	"github.com/artifact-studio/studio/internal/versioning"
	"github.com/gorilla/websocket"
	_ "modernc.org/sqlite"
)

func (a *testAPI) rawRequest(method, path string, body []byte, headers map[string]string) (*http.Response, []byte) {
	a.t.Helper()
	var reader io.Reader
	if body != nil {
		reader = bytes.NewReader(body)
	}
	req, err := http.NewRequest(method, a.http.URL+path, reader)
	if err != nil {
		a.t.Fatal(err)
	}
	if _, hasAuth := headers["Authorization"]; !hasAuth && a.token != "" {
		req.Header.Set("Authorization", "Bearer "+a.token)
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := a.http.Client().Do(req)
	if err != nil {
		a.t.Fatal(err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		a.t.Fatal(err)
	}
	return resp, data
}

func (a *testAPI) jsonRequest(method, path string, payload any, headers map[string]string, wantStatus int) (*http.Response, map[string]any) {
	a.t.Helper()
	var body []byte
	if payload != nil {
		var err error
		body, err = json.Marshal(payload)
		if err != nil {
			a.t.Fatal(err)
		}
	}
	hdrs := make(map[string]string, len(headers)+1)
	for k, v := range headers {
		hdrs[k] = v
	}
	if payload != nil {
		hdrs["Content-Type"] = "application/json"
	}
	resp, data := a.rawRequest(method, path, body, hdrs)
	if resp.StatusCode != wantStatus {
		a.t.Fatalf("%s %s: status %d, want %d: %s", method, path, resp.StatusCode, wantStatus, data)
	}
	var decoded map[string]any
	if len(bytes.TrimSpace(data)) > 0 {
		if err := json.Unmarshal(data, &decoded); err != nil {
			a.t.Fatalf("decode %s %s: %v: %s", method, path, err, data)
		}
	}
	return resp, decoded
}

func assertNoRootDir(t *testing.T, v any) {
	t.Helper()
	switch x := v.(type) {
	case map[string]any:
		if _, found := x["rootDir"]; found {
			t.Fatalf("response unexpectedly exposed rootDir: %#v", x)
		}
		for _, child := range x {
			assertNoRootDir(t, child)
		}
	case []any:
		for _, item := range x {
			assertNoRootDir(t, item)
		}
	}
}

func TestS3ProjectsCRUDAndSlugDerivation(t *testing.T) {
	a := newTestAPI(t)

	// Default project exists initially.
	_, listed := a.jsonRequest(http.MethodGet, "/api/projects", nil, nil, http.StatusOK)
	projs := listed["projects"].([]any)
	if len(projs) != 1 || projs[0].(map[string]any)["slug"] != "default" {
		t.Fatalf("expected default project, got %#v", projs)
	}

	// Create explicit slug, duplicate -> 409 conflict, invalid -> 400.
	_, created := a.jsonRequest(http.MethodPost, "/api/projects", map[string]any{
		"name": "Acme Site", "slug": "acme", "description": "marketing",
	}, nil, http.StatusCreated)
	acme := created["project"].(map[string]any)
	acmeID := acme["id"].(string)
	if acme["slug"] != "acme" || acme["artifactCount"] != float64(0) || acme["designSystemId"] != nil {
		t.Fatalf("unexpected created project: %#v", acme)
	}

	_, dup := a.jsonRequest(http.MethodPost, "/api/projects", map[string]any{"name": "Dup", "slug": "acme"}, nil, http.StatusConflict)
	if dup["code"] != "conflict" {
		t.Fatalf("duplicate slug code = %#v, want conflict", dup["code"])
	}
	a.jsonRequest(http.MethodPost, "/api/projects", map[string]any{"name": "Bad", "slug": "Not Valid!"}, nil, http.StatusBadRequest)

	// Derived slug from name + collision suffixes -2, -3.
	_, d1 := a.jsonRequest(http.MethodPost, "/api/projects", map[string]any{"name": "Field Notes"}, nil, http.StatusCreated)
	_, d2 := a.jsonRequest(http.MethodPost, "/api/projects", map[string]any{"name": "Field   Notes!"}, nil, http.StatusCreated)
	_, d3 := a.jsonRequest(http.MethodPost, "/api/projects", map[string]any{"name": "Field--Notes"}, nil, http.StatusCreated)
	if d1["project"].(map[string]any)["slug"] != "field-notes" ||
		d2["project"].(map[string]any)["slug"] != "field-notes-2" ||
		d3["project"].(map[string]any)["slug"] != "field-notes-3" {
		t.Fatalf("derived slugs mismatch: %v %v %v", d1, d2, d3)
	}

	// Get by slug & id; create artifact and check artifactCount.
	_, bySlug := a.jsonRequest(http.MethodGet, "/api/projects/acme", nil, nil, http.StatusOK)
	if bySlug["project"].(map[string]any)["id"] != acmeID {
		t.Fatalf("slug lookup mismatch: %#v", bySlug)
	}
	ds := a.create("design-system", "Acme DS", "")
	_, artResp := a.jsonRequest(http.MethodPost, "/api/artifacts", map[string]any{
		"project": "acme", "type": "page", "title": "Home",
	}, nil, http.StatusCreated)
	artID := artResp["artifact"].(map[string]any)["id"].(string)

	// Patch project: rename, set designSystemId, clear designSystemId with null.
	_, patched := a.jsonRequest(http.MethodPatch, "/api/projects/"+acmeID, map[string]any{
		"name": "Acme Website", "description": "updated", "designSystemId": ds.ID,
	}, nil, http.StatusOK)
	pProj := patched["project"].(map[string]any)
	if pProj["name"] != "Acme Website" || pProj["designSystemId"] != ds.ID || pProj["artifactCount"] != float64(1) {
		t.Fatalf("unexpected patched project: %#v", pProj)
	}
	// Reject non-DS artifact as project designSystemId.
	a.jsonRequest(http.MethodPatch, "/api/projects/"+acmeID, map[string]any{"designSystemId": artID}, nil, http.StatusBadRequest)
	// Clear designSystemId with null.
	_, cleared := a.jsonRequest(http.MethodPatch, "/api/projects/acme", map[string]any{"designSystemId": nil}, nil, http.StatusOK)
	if cleared["project"].(map[string]any)["designSystemId"] != nil {
		t.Fatalf("expected cleared designSystemId, got %#v", cleared)
	}
}

func TestS3CreatePublishOptimisticLockingAndConcurrency(t *testing.T) {
	a := newTestAPI(t)
	_, tokResp := a.jsonRequest(http.MethodPost, "/api/tokens", map[string]any{"name": "ci/publisher", "role": "agent"}, nil, http.StatusCreated)
	agentHeaders := map[string]string{
		"Authorization":  "Bearer " + tokResp["token"].(string),
		"X-Studio-Agent": "codex 7",
	}

	// Create with inline file overlay + message + check=true (default).
	_, created := a.jsonRequest(http.MethodPost, "/api/artifacts", map[string]any{
		"type":    "page",
		"title":   "Landing",
		"message": "initial publish",
		"files":   []any{map[string]any{"path": "index.html", "content": "<!doctype html><title>L</title><h1>v1</h1>"}},
	}, agentHeaders, http.StatusCreated)
	assertNoRootDir(t, created)
	artID := created["artifact"].(map[string]any)["id"].(string)
	ver1 := created["version"].(map[string]any)
	if ver1["number"] != float64(1) || ver1["kind"] != "create" || ver1["message"] != "initial publish" ||
		ver1["tokenName"] != "ci/publisher" || ver1["agentLabel"] != "codex 7" {
		t.Fatalf("unexpected create version meta: %#v", ver1)
	}
	if created["unchanged"] != false || created["viewUrl"] != a.server.PublicOrigin()+"/a/"+artID {
		t.Fatalf("unexpected publish result metadata: %#v", created)
	}
	if created["diagnostics"] == nil || created["presented"] == nil {
		t.Fatalf("missing diagnostics or presented in create response: %#v", created)
	}
	if _, err := os.Stat(filepath.Join(a.workDir(artID), ".artifact.json")); err != nil {
		t.Fatalf("scaffold file missing after overlay create: %v", err)
	}

	// Create with replaceAll=true and check=false.
	_, bare := a.jsonRequest(http.MethodPost, "/api/artifacts", map[string]any{
		"type": "page", "title": "Bare", "replaceAll": true, "check": false,
		"files": []any{map[string]any{"path": "index.html", "content": "bare"}},
	}, agentHeaders, http.StatusCreated)
	if _, hasDiag := bare["diagnostics"]; hasDiag {
		t.Fatalf("check:false must omit diagnostics: %#v", bare)
	}
	bareID := bare["artifact"].(map[string]any)["id"].(string)
	_, bareFiles := a.jsonRequest(http.MethodGet, "/api/artifacts/"+bareID+"/files", nil, nil, http.StatusOK)
	if len(bareFiles["files"].([]any)) != 1 {
		t.Fatalf("replaceAll create should only contain 1 file: %#v", bareFiles)
	}

	// Publish without baseVersion/If-Match -> 428 base_version_required.
	_, reqBase := a.jsonRequest(http.MethodPost, "/api/artifacts/"+artID+"/versions", map[string]any{
		"files": []any{map[string]any{"path": "index.html", "content": "x"}},
	}, agentHeaders, http.StatusPreconditionRequired)
	if reqBase["code"] != "base_version_required" {
		t.Fatalf("428 code = %#v, want base_version_required", reqBase["code"])
	}

	// Publish v2 with base64 binary + utf8 text.
	pngRaw := []byte("\x89PNG\r\n\x1a\nbinary\x00payload")
	pngB64 := base64.StdEncoding.EncodeToString(pngRaw)
	_, v2 := a.jsonRequest(http.MethodPost, "/api/artifacts/"+artID+"/versions", map[string]any{
		"baseVersion": 1,
		"message":     "add logo",
		"files": []any{
			map[string]any{"path": "index.html", "content": "<h1>v2</h1>"},
			map[string]any{"path": "img/logo.png", "content": pngB64, "encoding": "base64"},
		},
	}, agentHeaders, http.StatusCreated)
	v2Changes := v2["version"].(map[string]any)["changes"].(map[string]any)
	if len(v2Changes["added"].([]any)) != 1 || v2Changes["added"].([]any)[0] != "img/logo.png" ||
		len(v2Changes["modified"].([]any)) != 1 || v2Changes["modified"].([]any)[0] != "index.html" {
		t.Fatalf("unexpected v2 changes: %#v", v2Changes)
	}
	gotDisk, err := os.ReadFile(filepath.Join(a.workDir(artID), "img", "logo.png"))
	if err != nil || !bytes.Equal(gotDisk, pngRaw) {
		t.Fatalf("decoded base64 mismatch: err=%v got=%x", err, gotDisk)
	}

	// Stale baseVersion -> 409 version_conflict with details.currentVersion.
	_, conflict := a.jsonRequest(http.MethodPost, "/api/artifacts/"+artID+"/versions", map[string]any{
		"baseVersion": 1,
		"files":       []any{map[string]any{"path": "index.html", "content": "stale"}},
	}, agentHeaders, http.StatusConflict)
	if conflict["code"] != "version_conflict" || conflict["details"].(map[string]any)["currentVersion"] != float64(2) {
		t.Fatalf("unexpected conflict payload: %#v", conflict)
	}

	// Unchanged publish using If-Match: "v2" -> 200 unchanged:true.
	ifMatchHeaders := map[string]string{
		"Authorization": agentHeaders["Authorization"],
		"If-Match":      `"v2"`,
	}
	_, noop := a.jsonRequest(http.MethodPost, "/api/artifacts/"+artID+"/versions", map[string]any{
		"files": []any{map[string]any{"path": "index.html", "content": "<h1>v2</h1>"}},
	}, ifMatchHeaders, http.StatusOK)
	if noop["unchanged"] != true || noop["version"].(map[string]any)["number"] != float64(2) {
		t.Fatalf("unexpected unchanged publish: %#v", noop)
	}

	// Delete missing path -> 422 path_not_found; content + blob together -> 400.
	_, missingDel := a.jsonRequest(http.MethodPost, "/api/artifacts/"+artID+"/versions", map[string]any{
		"baseVersion": 2, "delete": []string{"ghost.txt"},
	}, agentHeaders, http.StatusUnprocessableEntity)
	if missingDel["code"] != "path_not_found" {
		t.Fatalf("missing delete code = %#v, want path_not_found", missingDel["code"])
	}
	a.jsonRequest(http.MethodPost, "/api/artifacts/"+artID+"/versions", map[string]any{
		"baseVersion": 2,
		"files":       []any{map[string]any{"path": "a.txt", "content": "x", "blob": strings.Repeat("a", 64)}},
	}, agentHeaders, http.StatusBadRequest)

	// 8 concurrent racing publishers on baseVersion 2 -> exactly one 201, seven 409.
	const racers = 8
	var wg sync.WaitGroup
	statuses := make([]int, racers)
	for i := 0; i < racers; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			payload, _ := json.Marshal(map[string]any{
				"baseVersion": 2,
				"files":       []any{map[string]any{"path": "race.txt", "content": fmt.Sprintf("racer-%d", idx)}},
			})
			req, _ := http.NewRequest(http.MethodPost, a.http.URL+"/api/artifacts/"+artID+"/versions", bytes.NewReader(payload))
			req.Header.Set("Authorization", agentHeaders["Authorization"])
			req.Header.Set("Content-Type", "application/json")
			resp, err := a.http.Client().Do(req)
			if err != nil {
				statuses[idx] = -1
				return
			}
			_ = resp.Body.Close()
			statuses[idx] = resp.StatusCode
		}(i)
	}
	wg.Wait()
	wins, conflicts := 0, 0
	for _, st := range statuses {
		switch st {
		case http.StatusCreated:
			wins++
		case http.StatusConflict:
			conflicts++
		}
	}
	if wins != 1 || conflicts != racers-1 {
		t.Fatalf("race outcomes: wins=%d conflicts=%d statuses=%v", wins, conflicts, statuses)
	}
}

func TestS3EditsEdgeCasesAndBytePreservation(t *testing.T) {
	a := newTestAPI(t)
	design := a.create("design", "Edit Target", "")
	origBytes, err := os.ReadFile(filepath.Join(a.workDir(design.ID), "project", "home.dc.html"))
	if err != nil {
		t.Fatal(err)
	}

	// Exact-once byte-preserving edit.
	_, edited := a.jsonRequest(http.MethodPost, "/api/artifacts/"+design.ID+"/edits", map[string]any{
		"path":    "project/home.dc.html",
		"message": "add attr",
		"edits":   []any{map[string]any{"oldString": `<main class="canvas">`, "newString": `<main class="canvas" data-edit="1">`}},
	}, nil, http.StatusCreated)
	if edited["version"].(map[string]any)["kind"] != "edit" {
		t.Fatalf("unexpected edit version: %#v", edited["version"])
	}
	afterBytes, err := os.ReadFile(filepath.Join(a.workDir(design.ID), "project", "home.dc.html"))
	if err != nil {
		t.Fatal(err)
	}
	wantBytes := bytes.Replace(origBytes, []byte(`<main class="canvas">`), []byte(`<main class="canvas" data-edit="1">`), 1)
	if !bytes.Equal(afterBytes, wantBytes) {
		t.Fatal("edit was not byte-preserving outside replaced range")
	}

	// Zero occurrences -> 422 edit_no_match {editIndex:0, occurrences:0}.
	_, noMatch := a.jsonRequest(http.MethodPost, "/api/artifacts/"+design.ID+"/edits", map[string]any{
		"path":  "project/home.dc.html",
		"edits": []any{map[string]any{"oldString": "does-not-exist", "newString": "x"}},
	}, nil, http.StatusUnprocessableEntity)
	if noMatch["code"] != "edit_no_match" ||
		noMatch["details"].(map[string]any)["editIndex"] != float64(0) ||
		noMatch["details"].(map[string]any)["occurrences"] != float64(0) {
		t.Fatalf("unexpected no-match error: %#v", noMatch)
	}

	// Ambiguous (>1) without replaceAll -> 422 edit_no_match with occurrences > 1.
	_, ambig := a.jsonRequest(http.MethodPost, "/api/artifacts/"+design.ID+"/edits", map[string]any{
		"path":  "project/home.dc.html",
		"edits": []any{map[string]any{"oldString": "<", "newString": "<"}},
	}, nil, http.StatusUnprocessableEntity)
	if ambig["code"] != "edit_no_match" || ambig["details"].(map[string]any)["occurrences"].(float64) <= 1 {
		t.Fatalf("unexpected ambiguous edit error: %#v", ambig)
	}

	// All-or-nothing batch: edit 0 matches, edit 1 fails -> edit 0 must not persist.
	_, partial := a.jsonRequest(http.MethodPost, "/api/artifacts/"+design.ID+"/edits", map[string]any{
		"path": "project/home.dc.html",
		"edits": []any{
			map[string]any{"oldString": `data-edit="1"`, "newString": `data-edit="2"`},
			map[string]any{"oldString": "missing", "newString": "y"},
		},
	}, nil, http.StatusUnprocessableEntity)
	if partial["details"].(map[string]any)["editIndex"] != float64(1) {
		t.Fatalf("expected editIndex 1, got %#v", partial)
	}
	stillOne, _ := os.ReadFile(filepath.Join(a.workDir(design.ID), "project", "home.dc.html"))
	if !bytes.Contains(stillOne, []byte(`data-edit="1"`)) {
		t.Fatal("failed batch partially modified file")
	}

	// Stale baseVersion must return 409 even when oldString wasn't in v1.
	a.jsonRequest(http.MethodPost, "/api/artifacts/"+design.ID+"/edits", map[string]any{
		"baseVersion": 1,
		"path":        "project/home.dc.html",
		"edits":       []any{map[string]any{"oldString": `data-edit="1"`, "newString": `data-edit="3"`}},
	}, nil, http.StatusConflict)

	// replaceAll no-op returns 200 unchanged:true.
	_, noop := a.jsonRequest(http.MethodPost, "/api/artifacts/"+design.ID+"/edits", map[string]any{
		"path":  "project/home.dc.html",
		"edits": []any{map[string]any{"oldString": "<section", "newString": "<section", "replaceAll": true}},
	}, nil, http.StatusOK)
	if noop["unchanged"] != true {
		t.Fatalf("expected unchanged=true on replaceAll no-op: %#v", noop)
	}

	// Binary file edit -> 422 not_text.
	binB64 := base64.StdEncoding.EncodeToString([]byte("\x89PNG\r\n\x1a\n\x00data"))
	a.jsonRequest(http.MethodPost, "/api/artifacts/"+design.ID+"/versions", map[string]any{
		"baseVersion": 2,
		"files":       []any{map[string]any{"path": "bin.png", "content": binB64, "encoding": "base64"}},
	}, nil, http.StatusCreated)
	_, binErr := a.jsonRequest(http.MethodPost, "/api/artifacts/"+design.ID+"/edits", map[string]any{
		"path":  "bin.png",
		"edits": []any{map[string]any{"oldString": "PNG", "newString": "GIF"}},
	}, nil, http.StatusUnprocessableEntity)
	if binErr["code"] != "not_text" {
		t.Fatalf("binary edit code = %#v, want not_text", binErr["code"])
	}
}

func TestS3ReadsHistoryDiffRollbackAndDSStatus(t *testing.T) {
	a := newTestAPI(t)
	ds := a.create("design-system", "Status DS", "")
	page := a.create("page", "History Page", ds.ID)

	// Update DS to v2 -> page's DSStatus should report outdated=true.
	a.jsonRequest(http.MethodPost, "/api/artifacts/"+ds.ID+"/versions", map[string]any{
		"baseVersion": 1,
		"files":       []any{map[string]any{"path": "project/notes.txt", "content": "v2"}},
	}, nil, http.StatusCreated)

	// Publish v2 (text + binary) and v3 (add extra.txt).
	binBytes := []byte("\x89PNG\r\n\x1a\n\x00raw")
	a.jsonRequest(http.MethodPost, "/api/artifacts/"+page.ID+"/versions", map[string]any{
		"baseVersion": 1,
		"files": []any{
			map[string]any{"path": "index.html", "content": "<h1>v2</h1>"},
			map[string]any{"path": "img/logo.png", "content": base64.StdEncoding.EncodeToString(binBytes), "encoding": "base64"},
		},
	}, nil, http.StatusCreated)
	a.jsonRequest(http.MethodPost, "/api/artifacts/"+page.ID+"/versions", map[string]any{
		"baseVersion": 2,
		"files":       []any{map[string]any{"path": "extra.txt", "content": "extra"}},
	}, nil, http.StatusCreated)

	// GET detail with ETag, VersionMeta, FileMeta[], DSStatus.
	detailResp, detail := a.jsonRequest(http.MethodGet, "/api/artifacts/"+page.ID, nil, nil, http.StatusOK)
	assertNoRootDir(t, detail)
	if detailResp.Header.Get("ETag") != `"v3"` {
		t.Fatalf("ETag = %q, want \"v3\"", detailResp.Header.Get("ETag"))
	}
	dsStat := detail["designSystem"].(map[string]any)
	if dsStat["designSystemId"] != ds.ID || dsStat["installedVersion"] != float64(1) || dsStat["latestVersion"] != float64(2) || dsStat["outdated"] != true {
		t.Fatalf("unexpected DSStatus: %#v", dsStat)
	}
	_, dsEndpoint := a.jsonRequest(http.MethodGet, "/api/artifacts/"+page.ID+"/design-system", nil, nil, http.StatusOK)
	if dsEndpoint["outdated"] != true {
		t.Fatalf("GET /design-system mismatch: %#v", dsEndpoint)
	}

	// Historical text & binary file reads + raw attachment.
	_, f1 := a.jsonRequest(http.MethodGet, "/api/artifacts/"+page.ID+"/file?path=index.html&version=2", nil, nil, http.StatusOK)
	if f1["encoding"] != "utf8" || f1["content"] != "<h1>v2</h1>" || f1["version"] != float64(2) {
		t.Fatalf("unexpected utf8 file read: %#v", f1)
	}
	_, fb := a.jsonRequest(http.MethodGet, "/api/artifacts/"+page.ID+"/file?path=img/logo.png", nil, nil, http.StatusOK)
	if fb["encoding"] != "base64" || fb["content"] != base64.StdEncoding.EncodeToString(binBytes) {
		t.Fatalf("unexpected binary file read: %#v", fb)
	}
	rawResp, rawData := a.rawRequest(http.MethodGet, "/api/artifacts/"+page.ID+"/raw/img/logo.png?version=2", nil, nil)
	if rawResp.StatusCode != http.StatusOK || !bytes.Equal(rawData, binBytes) {
		t.Fatalf("raw download status=%d len=%d", rawResp.StatusCode, len(rawData))
	}
	if !strings.HasPrefix(rawResp.Header.Get("Content-Disposition"), "attachment") ||
		rawResp.Header.Get("Content-Security-Policy") != "sandbox" {
		t.Fatalf("raw headers missing attachment or CSP sandbox: %v", rawResp.Header)
	}

	// History pagination (limit=2 -> [3, 2], nextBefore=2 -> [1], nextBefore=null).
	_, hist1 := a.jsonRequest(http.MethodGet, "/api/artifacts/"+page.ID+"/versions?limit=2", nil, nil, http.StatusOK)
	if hist1["nextBefore"] != float64(2) || len(hist1["versions"].([]any)) != 2 {
		t.Fatalf("history page 1: %#v", hist1)
	}
	_, hist2 := a.jsonRequest(http.MethodGet, "/api/artifacts/"+page.ID+"/versions?limit=10&before=2", nil, nil, http.StatusOK)
	if hist2["nextBefore"] != nil || len(hist2["versions"].([]any)) != 1 {
		t.Fatalf("history page 2: %#v", hist2)
	}

	// Version detail & diff.
	_, vDetail := a.jsonRequest(http.MethodGet, "/api/artifacts/"+page.ID+"/versions/2", nil, nil, http.StatusOK)
	if vDetail["version"].(map[string]any)["number"] != float64(2) || len(vDetail["files"].([]any)) == 0 {
		t.Fatalf("version detail: %#v", vDetail)
	}
	_, diff := a.jsonRequest(http.MethodGet, "/api/artifacts/"+page.ID+"/diff?from=1&to=3", nil, nil, http.StatusOK)
	if len(diff["added"].([]any)) != 2 || len(diff["modified"].([]any)) != 1 || len(diff["deleted"].([]any)) != 0 {
		t.Fatalf("unexpected diff: %#v", diff)
	}

	// Rollback: stale base -> 409, missing target -> 404, valid -> 201, repeat -> 200 unchanged.
	a.jsonRequest(http.MethodPost, "/api/artifacts/"+page.ID+"/rollback", map[string]any{"toVersion": 1, "baseVersion": 2}, nil, http.StatusConflict)
	a.jsonRequest(http.MethodPost, "/api/artifacts/"+page.ID+"/rollback", map[string]any{"toVersion": 999}, nil, http.StatusNotFound)
	_, rb := a.jsonRequest(http.MethodPost, "/api/artifacts/"+page.ID+"/rollback", map[string]any{"toVersion": 1, "message": "revert"}, nil, http.StatusCreated)
	rbVer := rb["version"].(map[string]any)
	if rbVer["kind"] != "rollback" || rbVer["restoredFrom"] != float64(1) || rbVer["number"] != float64(4) {
		t.Fatalf("unexpected rollback version: %#v", rbVer)
	}
	_, rbNoop := a.jsonRequest(http.MethodPost, "/api/artifacts/"+page.ID+"/rollback", map[string]any{"toVersion": 1}, nil, http.StatusOK)
	if rbNoop["unchanged"] != true {
		t.Fatalf("expected unchanged rollback: %#v", rbNoop)
	}
}

func TestS3ListingCursorSoftDeleteRestoreAndMetadataPatch(t *testing.T) {
	a := newTestAPI(t)
	_, pResp := a.jsonRequest(http.MethodPost, "/api/projects", map[string]any{"name": "Alpha", "slug": "alpha"}, nil, http.StatusCreated)
	alphaID := pResp["project"].(map[string]any)["id"].(string)

	a1 := a.create("page", "One", "")
	a2 := a.create("design", "Two", "")
	a3 := a.create("page", "Three", "")

	// Move a1 to alpha and rename without creating a version.
	_, patched := a.jsonRequest(http.MethodPatch, "/api/artifacts/"+a1.ID, map[string]any{"title": "One Renamed", "project": "alpha"}, nil, http.StatusOK)
	if patched["artifact"].(map[string]any)["projectId"] != alphaID || patched["artifact"].(map[string]any)["currentVersion"] != float64(1) {
		t.Fatalf("unexpected metadata patch: %#v", patched)
	}

	// Paginate all 3 artifacts 1 per page via nextCursor until nextCursor == null.
	seen := map[string]bool{}
	cursor := ""
	for pages := 0; pages < 10; pages++ {
		path := "/api/artifacts?limit=1"
		if cursor != "" {
			path += "&cursor=" + cursor
		}
		_, page := a.jsonRequest(http.MethodGet, path, nil, nil, http.StatusOK)
		assertNoRootDir(t, page)
		items := page["artifacts"].([]any)
		for _, item := range items {
			seen[item.(map[string]any)["id"].(string)] = true
		}
		if page["nextCursor"] == nil {
			break
		}
		cursor = page["nextCursor"].(string)
	}
	if len(seen) != 3 || !seen[a1.ID] || !seen[a2.ID] || !seen[a3.ID] {
		t.Fatalf("cursor pagination missed items: %v", seen)
	}

	// Capture live content URL before soft delete.
	_, cu := a.jsonRequest(http.MethodGet, "/api/artifacts/"+a1.ID+"/content-url", nil, nil, http.StatusOK)
	liveURL := cu["baseUrl"].(string) + "index.html"

	// Soft delete hides detail, hides content URL, omits from default list, shows in includeDeleted=true.
	a.jsonRequest(http.MethodDelete, "/api/artifacts/"+a1.ID, nil, nil, http.StatusOK)
	a.jsonRequest(http.MethodGet, "/api/artifacts/"+a1.ID, nil, nil, http.StatusNotFound)
	contentResp, err := a.http.Client().Get(liveURL)
	if err != nil {
		t.Fatal(err)
	}
	_ = contentResp.Body.Close()
	if contentResp.StatusCode != http.StatusNotFound {
		t.Fatalf("deleted artifact content URL returned %d, want 404", contentResp.StatusCode)
	}

	_, hiddenList := a.jsonRequest(http.MethodGet, "/api/artifacts?project=alpha", nil, nil, http.StatusOK)
	if len(hiddenList["artifacts"].([]any)) != 0 {
		t.Fatalf("deleted artifact appeared in default list: %#v", hiddenList)
	}
	_, withDeleted := a.jsonRequest(http.MethodGet, "/api/artifacts?project=alpha&includeDeleted=true", nil, nil, http.StatusOK)
	delItems := withDeleted["artifacts"].([]any)
	if len(delItems) != 1 || delItems[0].(map[string]any)["deletedAt"] == nil {
		t.Fatalf("includeDeleted listing missing deletedAt: %#v", withDeleted)
	}

	// Restore brings artifact back with versions intact.
	_, restored := a.jsonRequest(http.MethodPost, "/api/artifacts/"+a1.ID+"/restore", map[string]any{}, nil, http.StatusOK)
	if restored["artifact"].(map[string]any)["deletedAt"] != nil {
		t.Fatalf("restored artifact still has deletedAt: %#v", restored)
	}
	a.jsonRequest(http.MethodGet, "/api/artifacts/"+a1.ID, nil, nil, http.StatusOK)
}

func TestS3BlobsLimitsCommentsActivityAndPresenter(t *testing.T) {
	home := t.TempDir()
	a := newTestAPIWithConfig(t, Config{
		HomeDir:         home,
		Addr:            "127.0.0.1:0",
		MaxBlobBytes:    1024,
		MaxRequestBytes: 2048,
	})

	// Blob upload + digest verification + HEAD 200/404.
	payload := bytes.Repeat([]byte("A"), 512)
	sumBytes := sha256.Sum256(payload)
	sumHex := hex.EncodeToString(sumBytes[:])
	resp, raw := a.rawRequest(http.MethodPost, "/api/blobs", payload, map[string]string{
		"Content-Type":     "application/octet-stream",
		"X-Content-SHA256": sumHex,
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("blob upload status=%d body=%s", resp.StatusCode, raw)
	}
	var uploaded map[string]any
	_ = json.Unmarshal(raw, &uploaded)
	if uploaded["sha256"] != sumHex || uploaded["size"] != float64(512) {
		t.Fatalf("unexpected blob upload response: %#v", uploaded)
	}
	headOK, _ := a.rawRequest(http.MethodHead, "/api/blobs/"+sumHex, nil, nil)
	if headOK.StatusCode != http.StatusOK {
		t.Fatalf("HEAD existing blob = %d, want 200", headOK.StatusCode)
	}
	headMiss, _ := a.rawRequest(http.MethodHead, "/api/blobs/"+strings.Repeat("0", 64), nil, nil)
	if headMiss.StatusCode != http.StatusNotFound {
		t.Fatalf("HEAD missing blob = %d, want 404", headMiss.StatusCode)
	}

	// Digest mismatch -> 400 and nothing persisted for the wrong hash or payload.
	mismatchPayload := bytes.Repeat([]byte("B"), 256)
	mismatchSum := sha256.Sum256(mismatchPayload)
	mismatchHex := hex.EncodeToString(mismatchSum[:])
	badResp, _ := a.rawRequest(http.MethodPost, "/api/blobs", mismatchPayload, map[string]string{
		"Content-Type":     "application/octet-stream",
		"X-Content-SHA256": strings.Repeat("f", 64),
	})
	if badResp.StatusCode != http.StatusBadRequest {
		t.Fatalf("digest mismatch status=%d, want 400", badResp.StatusCode)
	}
	if a.server.blobs.Has(mismatchHex) {
		t.Fatal("mismatched blob was persisted")
	}

	// Oversized blob -> 413 too_large, nothing persisted outside blobs/tmp/.
	bigPayload := bytes.Repeat([]byte("C"), 2048)
	bigSum := sha256.Sum256(bigPayload)
	bigHex := hex.EncodeToString(bigSum[:])
	overResp, overBody := a.rawRequest(http.MethodPost, "/api/blobs", bigPayload, map[string]string{
		"Content-Type": "application/octet-stream",
	})
	if overResp.StatusCode != http.StatusRequestEntityTooLarge || !strings.Contains(string(overBody), "too_large") {
		t.Fatalf("oversized blob status=%d body=%s", overResp.StatusCode, overBody)
	}
	if a.server.blobs.Has(bigHex) {
		t.Fatal("oversized blob was persisted")
	}

	// Oversized JSON request -> 413 too_large.
	_, overJSON := a.jsonRequest(http.MethodPost, "/api/projects", map[string]any{
		"name":        "Big",
		"description": strings.Repeat("x", 4096),
	}, nil, http.StatusRequestEntityTooLarge)
	if overJSON["code"] != "too_large" {
		t.Fatalf("oversized JSON code = %#v, want too_large", overJSON["code"])
	}

	// Comment attribution ignores forged author.
	_, tokResp := a.jsonRequest(http.MethodPost, "/api/tokens", map[string]any{"name": "linux/agent", "role": "agent"}, nil, http.StatusCreated)
	agentHeaders := map[string]string{
		"Authorization":  "Bearer " + tokResp["token"].(string),
		"X-Studio-Agent": "claude-code 1.0",
	}
	page := a.create("page", "Comment Page", "")
	_, cResp := a.jsonRequest(http.MethodPost, "/api/artifacts/"+page.ID+"/comments", map[string]any{
		"body": "agent comment", "author": "user",
	}, agentHeaders, http.StatusCreated)
	comment := cResp["comment"].(map[string]any)
	if comment["actor"] != "agent" || comment["tokenName"] != "linux/agent" || comment["author"] == "user" || comment["versionNumber"] != float64(1) {
		t.Fatalf("comment forged identity: %#v", comment)
	}

	// Activity returns rows with all required fields.
	_, act := a.jsonRequest(http.MethodGet, "/api/activity?limit=10", nil, nil, http.StatusOK)
	entries := act["activity"].([]any)
	if len(entries) == 0 {
		t.Fatal("expected activity entries")
	}
	first := entries[0].(map[string]any)
	for _, field := range []string{"action", "tokenName", "agentLabel", "actor", "artifactId", "projectId", "versionNumber", "ts"} {
		if _, ok := first[field]; !ok {
			t.Fatalf("activity entry missing %q: %#v", field, first)
		}
	}

	// Presenter reflects connected WS clients and issues a real working loginUrl.
	wsURL := "ws" + strings.TrimPrefix(a.http.URL, "http") + "/ws"
	conn, _, err := websocket.DefaultDialer.Dial(wsURL, http.Header{"Authorization": {"Bearer " + a.token}})
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()

	_, openResp := a.jsonRequest(http.MethodPost, "/api/artifacts/"+page.ID+"/open", map[string]any{}, nil, http.StatusOK)
	pres := openResp["presented"].(map[string]any)
	if pres["mode"] != "none" || pres["clientCount"] != float64(1) || pres["viewUrl"] != a.server.PublicOrigin()+"/a/"+page.ID {
		t.Fatalf("unexpected presented payload: %#v", pres)
	}
	loginURL, _ := pres["loginUrl"].(string)
	if !strings.HasPrefix(loginURL, a.server.PublicOrigin()+"/auth/login?") {
		t.Fatalf("unexpected presenter loginUrl: %q", loginURL)
	}
	// Verify loginUrl actually exchanges for a 303 redirect to /a/<id>.
	noRedirect := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	loginResp, err := noRedirect.Get(loginURL)
	if err != nil {
		t.Fatal(err)
	}
	_ = loginResp.Body.Close()
	if loginResp.StatusCode != http.StatusSeeOther || loginResp.Header.Get("Location") != "/a/"+page.ID {
		t.Fatalf("presenter loginUrl status=%d location=%q", loginResp.StatusCode, loginResp.Header.Get("Location"))
	}

	// Ensure context import is used for real DB verification.
	if _, err := a.server.store.GetContext(context.Background(), page.ID); err != nil {
		t.Fatal(err)
	}
}

func TestS3DiagnosticsTargetCommittedVersionAndConcurrency(t *testing.T) {
	a := newTestAPI(t)
	design := a.create("design", "Diag Version Target", "")
	ctx := context.Background()

	docWithAsset := func(asset string) string {
		return fmt.Sprintf(`<!doctype html><html><head><script src="./support.js"></script><link rel="stylesheet" href=%q></head><body><x-dc><main class="canvas">ok</main></x-dc></body></html>`, asset)
	}

	// Commit v2 through the HTTP handler path with a v2-only missing asset.
	_, v2HTTP := a.jsonRequest(http.MethodPost, "/api/artifacts/"+design.ID+"/versions", map[string]any{
		"baseVersion": 1,
		"message":     "v2 broken asset",
		"files":       []any{map[string]any{"path": "project/home.dc.html", "content": docWithAsset("./only-in-v2.css")}},
	}, nil, http.StatusCreated)
	v2HTTPDiags, _ := json.Marshal(v2HTTP["diagnostics"])
	if !strings.Contains(string(v2HTTPDiags), "only-in-v2.css") {
		t.Fatalf("HTTP v2 diagnostics did not report v2 missing asset: %s", v2HTTPDiags)
	}

	artV2, err := a.server.store.GetContext(ctx, design.ID)
	if err != nil {
		t.Fatal(err)
	}
	v2Meta, err := a.server.versioning.GetVersionMeta(ctx, design.ID, 2)
	if err != nil {
		t.Fatal(err)
	}
	v2CommitResult := &versioning.CommitResult{
		Artifact: artV2,
		Version:  v2Meta,
	}

	// Commit v3 directly through versioning before building v2's PublishResult,
	// so the work tree and HEAD are now at v3 with a completely different missing asset.
	base2 := 2
	v3Res, err := a.server.versioning.Commit(ctx, versioning.CommitRequest{
		ArtifactID:  design.ID,
		BaseVersion: &base2,
		Kind:        "publish",
		Message:     "v3 different asset",
		Principal:   versioning.Principal{TokenName: "local", Actor: "agent"},
		Changes:     []versioning.Change{{Path: "project/home.dc.html", Content: []byte(docWithAsset("./only-in-v3.css"))}},
	})
	if err != nil {
		t.Fatalf("commit v3: %v", err)
	}
	if v3Res.Version.Number != 3 {
		t.Fatalf("v3 version = %d, want 3", v3Res.Version.Number)
	}

	// Building the PublishResult for v2 after v3 exists must compute diagnostics against v2, not the v3 work tree.
	reqCtx := auth.WithPrincipal(ctx, auth.Principal{TokenName: "local", Role: auth.RoleAdmin, Actor: auth.ActorAgent})
	req := httptest.NewRequest(http.MethodPost, "/api/artifacts/"+design.ID+"/versions", nil).WithContext(reqCtx)
	pubV2, err := a.server.buildPublishResult(reqCtx, req, v2CommitResult, true, false)
	if err != nil {
		t.Fatalf("buildPublishResult(v2): %v", err)
	}
	if pubV2.Diagnostics == nil {
		t.Fatal("buildPublishResult(v2) returned nil diagnostics")
	}
	diagsV2Bytes, _ := json.Marshal(pubV2.Diagnostics)
	if !strings.Contains(string(diagsV2Bytes), "only-in-v2.css") {
		t.Fatalf("v2 PublishResult diagnostics missing v2 asset: %s", diagsV2Bytes)
	}
	if strings.Contains(string(diagsV2Bytes), "only-in-v3.css") {
		t.Fatalf("v2 PublishResult diagnostics leaked v3 work-tree asset: %s", diagsV2Bytes)
	}

	// checkArtifact must also respect historical ?version=2 vs HEAD (v3).
	_, checkV2 := a.jsonRequest(http.MethodPost, "/api/artifacts/"+design.ID+"/check?version=2", nil, nil, http.StatusOK)
	checkV2JSON, _ := json.Marshal(checkV2)
	if !strings.Contains(string(checkV2JSON), "only-in-v2.css") || strings.Contains(string(checkV2JSON), "only-in-v3.css") {
		t.Fatalf("check?version=2 returned wrong diagnostics: %s", checkV2JSON)
	}
	_, checkHead := a.jsonRequest(http.MethodPost, "/api/artifacts/"+design.ID+"/check", nil, nil, http.StatusOK)
	checkHeadJSON, _ := json.Marshal(checkHead)
	if !strings.Contains(string(checkHeadJSON), "only-in-v3.css") || strings.Contains(string(checkHeadJSON), "only-in-v2.css") {
		t.Fatalf("HEAD check returned wrong diagnostics: %s", checkHeadJSON)
	}

	// Concurrent publishers + readers under -race: every 201 PublishResult must report
	// diagnostics matching its own committed version's unique missing asset.
	const workers = 4
	const commitsPerWorker = 4
	var wg sync.WaitGroup
	errCh := make(chan error, workers*commitsPerWorker+4)
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func(workerID int) {
			defer wg.Done()
			for iter := 0; iter < commitsPerWorker; iter++ {
				marker := fmt.Sprintf("./worker-%d-iter-%d.css", workerID, iter)
				// Retry on 409 with the reported currentVersion until our commit lands.
				base := 3
				landed := false
				for attempt := 0; attempt < 64 && !landed; attempt++ {
					payload, _ := json.Marshal(map[string]any{
						"baseVersion": base,
						"files":       []any{map[string]any{"path": "project/home.dc.html", "content": docWithAsset(marker)}},
					})
					httpReq, err := http.NewRequest(http.MethodPost, a.http.URL+"/api/artifacts/"+design.ID+"/versions", bytes.NewReader(payload))
					if err != nil {
						errCh <- err
						return
					}
					httpReq.Header.Set("Authorization", "Bearer "+a.token)
					httpReq.Header.Set("Content-Type", "application/json")
					resp, err := a.http.Client().Do(httpReq)
					if err != nil {
						errCh <- err
						return
					}
					body, readErr := io.ReadAll(resp.Body)
					_ = resp.Body.Close()
					if readErr != nil {
						errCh <- readErr
						return
					}
					var decoded map[string]any
					if err := json.Unmarshal(body, &decoded); err != nil {
						errCh <- fmt.Errorf("decode status %d: %w: %s", resp.StatusCode, err, body)
						return
					}
					if resp.StatusCode == http.StatusConflict {
						details, _ := decoded["details"].(map[string]any)
						cur, _ := details["currentVersion"].(float64)
						if cur < 1 {
							errCh <- fmt.Errorf("409 missing currentVersion: %s", body)
							return
						}
						base = int(cur)
						continue
					}
					if resp.StatusCode != http.StatusCreated {
						errCh <- fmt.Errorf("unexpected status %d: %s", resp.StatusCode, body)
						return
					}
					diagRaw, _ := json.Marshal(decoded["diagnostics"])
					if !strings.Contains(string(diagRaw), marker) {
						errCh <- fmt.Errorf("worker %d iter %d: diagnostics did not match committed marker %q: %s", workerID, iter, marker, diagRaw)
						return
					}
					// Ensure no other worker's asset leaked into this version's diagnostics.
					if strings.Count(string(diagRaw), "./worker-") != 1 {
						errCh <- fmt.Errorf("worker %d iter %d: unexpected extra worker assets in diagnostics: %s", workerID, iter, diagRaw)
						return
					}
					landed = true
				}
				if !landed {
					errCh <- fmt.Errorf("worker %d iter %d: commit never landed after 64 conflict retries", workerID, iter)
					return
				}
			}
		}(w)
	}
	// Concurrent check reader while publishers are racing.
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; i < 12; i++ {
			httpReq, err := http.NewRequest(http.MethodPost, a.http.URL+"/api/artifacts/"+design.ID+"/check", nil)
			if err != nil {
				errCh <- err
				return
			}
			httpReq.Header.Set("Authorization", "Bearer "+a.token)
			resp, err := a.http.Client().Do(httpReq)
			if err != nil {
				errCh <- err
				return
			}
			_, _ = io.ReadAll(resp.Body)
			_ = resp.Body.Close()
			if resp.StatusCode != http.StatusOK {
				errCh <- fmt.Errorf("concurrent check status = %d, want 200", resp.StatusCode)
				return
			}
		}
	}()
	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Fatal(err)
	}
}

func TestS3DefaultDesignSystemUnavailableAndNotGenerated(t *testing.T) {
	a := newTestAPI(t)

	findDiag := func(resp map[string]any, code string) map[string]any {
		t.Helper()
		diagsObj, ok := resp["diagnostics"].(map[string]any)
		if !ok {
			t.Fatalf("missing diagnostics in response: %#v", resp)
		}
		items, _ := diagsObj["diagnostics"].([]any)
		for _, item := range items {
			m := item.(map[string]any)
			if m["code"] == code {
				return m
			}
		}
		return nil
	}

	// 1. Soft-deleted project default DS -> create succeeds without install + ds.default_unavailable warning.
	dsDeleted := a.create("design-system", "Deleted DS", "")
	a.jsonRequest(http.MethodPost, "/api/projects", map[string]any{
		"name": "Proj Deleted DS", "slug": "proj-deleted-ds", "designSystemId": dsDeleted.ID,
	}, nil, http.StatusCreated)
	a.jsonRequest(http.MethodDelete, "/api/artifacts/"+dsDeleted.ID, nil, nil, http.StatusOK)

	_, createdDel := a.jsonRequest(http.MethodPost, "/api/artifacts", map[string]any{
		"project": "proj-deleted-ds", "type": "design", "title": "With Deleted Default DS",
	}, nil, http.StatusCreated)
	artDel := createdDel["artifact"].(map[string]any)
	if artDel["designSystemId"] != nil && artDel["designSystemId"] != "" {
		t.Fatalf("expected no DS installed when default is soft-deleted: %#v", artDel)
	}
	diagDel := findDiag(createdDel, "ds.default_unavailable")
	if diagDel == nil || diagDel["severity"] != "warning" || !strings.Contains(diagDel["message"].(string), dsDeleted.ID) || !strings.Contains(strings.ToLower(diagDel["message"].(string)), "deleted") {
		t.Fatalf("unexpected ds.default_unavailable diagnostic for soft-deleted DS: %#v (all=%#v)", diagDel, createdDel["diagnostics"])
	}

	// Direct DB handle to set up dangling/missing and wrong-type project defaults.
	db, err := sql.Open("sqlite", filepath.Join(a.server.homeDir, "studio.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	// 2. Missing project default DS -> create succeeds without install + ds.default_unavailable warning.
	_, projMissingResp := a.jsonRequest(http.MethodPost, "/api/projects", map[string]any{
		"name": "Proj Missing DS", "slug": "proj-missing-ds",
	}, nil, http.StatusCreated)
	projMissingID := projMissingResp["project"].(map[string]any)["id"].(string)
	missingDSID := "00000000-0000-0000-0000-00000000dead"
	if _, err := db.Exec(`PRAGMA foreign_keys=OFF`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`UPDATE projects SET design_system_id = ? WHERE id = ?`, missingDSID, projMissingID); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`PRAGMA foreign_keys=ON`); err != nil {
		t.Fatal(err)
	}

	_, createdMissing := a.jsonRequest(http.MethodPost, "/api/artifacts", map[string]any{
		"project": "proj-missing-ds", "type": "design", "title": "With Missing Default DS",
	}, nil, http.StatusCreated)
	if createdMissing["artifact"].(map[string]any)["designSystemId"] != nil && createdMissing["artifact"].(map[string]any)["designSystemId"] != "" {
		t.Fatalf("expected no DS installed when default is missing: %#v", createdMissing["artifact"])
	}
	diagMissing := findDiag(createdMissing, "ds.default_unavailable")
	if diagMissing == nil || diagMissing["severity"] != "warning" || !strings.Contains(diagMissing["message"].(string), missingDSID) || !strings.Contains(strings.ToLower(diagMissing["message"].(string)), "not exist") {
		t.Fatalf("unexpected ds.default_unavailable diagnostic for missing DS: %#v", diagMissing)
	}

	// 3. Wrong-type project default DS -> create succeeds without install + ds.default_unavailable warning.
	wrongTypeArt := a.create("page", "Not A DS", "")
	_, projWrongResp := a.jsonRequest(http.MethodPost, "/api/projects", map[string]any{
		"name": "Proj Wrong Type DS", "slug": "proj-wrong-ds",
	}, nil, http.StatusCreated)
	projWrongID := projWrongResp["project"].(map[string]any)["id"].(string)
	if _, err := db.Exec(`UPDATE projects SET design_system_id = ? WHERE id = ?`, wrongTypeArt.ID, projWrongID); err != nil {
		t.Fatal(err)
	}

	_, createdWrong := a.jsonRequest(http.MethodPost, "/api/artifacts", map[string]any{
		"project": "proj-wrong-ds", "type": "design", "title": "With Wrong Type Default DS",
	}, nil, http.StatusCreated)
	if createdWrong["artifact"].(map[string]any)["designSystemId"] != nil && createdWrong["artifact"].(map[string]any)["designSystemId"] != "" {
		t.Fatalf("expected no DS installed when default is wrong type: %#v", createdWrong["artifact"])
	}
	diagWrong := findDiag(createdWrong, "ds.default_unavailable")
	if diagWrong == nil || diagWrong["severity"] != "warning" || !strings.Contains(diagWrong["message"].(string), wrongTypeArt.ID) || !strings.Contains(diagWrong["message"].(string), "page") {
		t.Fatalf("unexpected ds.default_unavailable diagnostic for wrong-type DS: %#v", diagWrong)
	}

	// 4. Un-generated design-system (missing project/tokens.css) still emits ds.not_generated, not ds.default_unavailable.
	_, bareDSResp := a.jsonRequest(http.MethodPost, "/api/artifacts", map[string]any{
		"type":       "design-system",
		"title":      "Ungenerated DS",
		"replaceAll": true,
		"check":      false,
		"files":      []any{map[string]any{"path": "project/tokens.json", "content": `{}`}},
	}, nil, http.StatusCreated)
	bareDSID := bareDSResp["artifact"].(map[string]any)["id"].(string)
	a.jsonRequest(http.MethodPost, "/api/projects", map[string]any{
		"name": "Proj Ungen DS", "slug": "proj-ungen-ds", "designSystemId": bareDSID,
	}, nil, http.StatusCreated)

	_, createdUngen := a.jsonRequest(http.MethodPost, "/api/artifacts", map[string]any{
		"project": "proj-ungen-ds", "type": "design", "title": "With Ungenerated DS",
	}, nil, http.StatusCreated)
	if findDiag(createdUngen, "ds.default_unavailable") != nil {
		t.Fatalf("ungenerated DS must not emit ds.default_unavailable: %#v", createdUngen["diagnostics"])
	}
	diagNotGen := findDiag(createdUngen, "ds.not_generated")
	if diagNotGen == nil || diagNotGen["severity"] != "warning" || !strings.Contains(diagNotGen["message"].(string), bareDSID) {
		t.Fatalf("expected ds.not_generated warning for ungenerated DS: %#v", createdUngen["diagnostics"])
	}
}

func TestS3DecodeJSONSanitizesErrors(t *testing.T) {
	a := newTestAPI(t)
	page := a.create("page", "Decode Target", "")

	cases := []struct {
		name       string
		rawBody    string
		wantSubstr string
		wantStatus int
		wantCode   string
	}{
		{
			name:       "top-level field type error",
			rawBody:    `{"baseVersion": "not-an-int"}`,
			wantSubstr: `field "baseVersion" must be integer`,
			wantStatus: http.StatusBadRequest,
			wantCode:   "invalid_request",
		},
		{
			name:       "nested field type error",
			rawBody:    `{"baseVersion": 1, "files": [{"path": 123, "content": "hi"}]}`,
			wantSubstr: `field "files.0.path" must be string`,
			wantStatus: http.StatusBadRequest,
			wantCode:   "invalid_request",
		},
		{
			name:       "root type error",
			rawBody:    `"just-a-string"`,
			wantSubstr: `object`,
			wantStatus: http.StatusBadRequest,
			wantCode:   "invalid_request",
		},
		{
			name:       "syntax error",
			rawBody:    `{"baseVersion": }`,
			wantSubstr: `invalid JSON at offset`,
			wantStatus: http.StatusBadRequest,
			wantCode:   "invalid_request",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			resp, data := a.rawRequest(http.MethodPost, "/api/artifacts/"+page.ID+"/versions", []byte(tc.rawBody), map[string]string{
				"Content-Type": "application/json",
			})
			if resp.StatusCode != tc.wantStatus {
				t.Fatalf("status = %d, want %d; body=%s", resp.StatusCode, tc.wantStatus, data)
			}
			var decoded map[string]any
			if err := json.Unmarshal(data, &decoded); err != nil {
				t.Fatalf("unmarshal error body: %v (%s)", err, data)
			}
			if decoded["code"] != tc.wantCode {
				t.Fatalf("code = %#v, want %q", decoded["code"], tc.wantCode)
			}
			msg, _ := decoded["error"].(string)
			if !strings.Contains(msg, tc.wantSubstr) {
				t.Fatalf("error = %q, want substring %q", msg, tc.wantSubstr)
			}
			for _, forbidden := range []string{"Go value of type", "Go struct field", "struct {", "*int", "[]daemon."} {
				if strings.Contains(msg, forbidden) {
					t.Fatalf("error leaked Go type detail %q: %q", forbidden, msg)
				}
			}
		})
	}
}

func TestS3PresenterAndActivityErrorsLogged(t *testing.T) {
	a := newTestAPI(t)

	var logBuf bytes.Buffer
	origOut := log.Writer()
	log.SetOutput(&logBuf)
	t.Cleanup(func() { log.SetOutput(origOut) })

	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()

	// presenter.Present must log CreateLoginLink errors with artifact ID and leave loginUrl empty.
	pres := a.server.presenter.Present(canceledCtx, auth.Principal{TokenName: "local", Actor: auth.ActorAgent}, "art-log-check", false)
	if pres.LoginURL != "" {
		t.Fatalf("expected empty loginUrl on CreateLoginLink error, got %q", pres.LoginURL)
	}
	if !strings.Contains(logBuf.String(), "art-log-check") {
		t.Fatalf("expected presenter error log to include artifact id, got %q", logBuf.String())
	}

	logBuf.Reset()
	// recordActivity must log failures instead of discarding them.
	a.server.recordActivity(canceledCtx, store.ActivityInput{
		Actor:      "agent",
		TokenName:  "local",
		ProjectID:  "proj-log-check",
		ArtifactID: "art-act-check",
		Action:     "artifact.update",
	})
	logged := logBuf.String()
	if !strings.Contains(logged, "artifact.update") || !strings.Contains(logged, "art-act-check") {
		t.Fatalf("expected recordActivity failure log to include action and artifact id, got %q", logged)
	}
}
