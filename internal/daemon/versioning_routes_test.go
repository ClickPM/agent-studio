package daemon

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"image"
	"image/png"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/artifact-studio/studio/internal/auth"
	"github.com/artifact-studio/studio/internal/browser"
	"github.com/artifact-studio/studio/internal/types"
	"github.com/go-chi/chi/v5"
	"github.com/gorilla/websocket"
)

type stubTestBrowser struct{}

func (stubTestBrowser) Snapshot(context.Context, string, int, int, string) ([]byte, error) {
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 2, 2))); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func (stubTestBrowser) PrintPDF(context.Context, string, bool) ([]byte, error) {
	return []byte("%PDF-1.7\n"), nil
}

func (stubTestBrowser) CaptureFrames(context.Context, string, int, int, int, float64, string) ([]string, error) {
	return nil, nil
}

func (stubTestBrowser) TasteExtract(context.Context, string) (browser.TasteProfile, error) {
	return browser.TasteProfile{
		URL: "https://example.test",
		Palette: []browser.ColorSample{
			{Color: "#fafafa", Count: 6, Role: "background"},
			{Color: "#111827", Count: 5, Role: "text"},
			{Color: "#2563eb", Count: 4, Role: "primary"},
		},
		FontFamilies: []string{"Inter"},
		Radii:        []string{"8px"},
		Spacing:      []float64{8, 16},
	}, nil
}

func TestAllArtifactMutationRoutesCovered(t *testing.T) {
	home := t.TempDir()
	a := newTestAPIWithConfig(t, Config{HomeDir: home, Addr: "127.0.0.1:0", Browser: stubTestBrowser{}})
	srv := a.server
	ts := a.http

	// Verify /notify was removed.
	probe := a.create("page", "Notify Probe", "")
	notifyReq, err := http.NewRequest(http.MethodPost, ts.URL+"/api/artifacts/"+probe.ID+"/notify", strings.NewReader(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	notifyReq.Header.Set("Content-Type", "application/json")
	notifyReq.Header.Set("Authorization", "Bearer "+a.token)
	notifyResp, err := a.http.Client().Do(notifyReq)
	if err != nil {
		t.Fatal(err)
	}
	_ = notifyResp.Body.Close()
	if notifyResp.StatusCode != http.StatusNotFound && notifyResp.StatusCode != http.StatusMethodNotAllowed {
		t.Fatalf("removed /notify returned %d, want 404/405", notifyResp.StatusCode)
	}

	// Walk the chi app router and collect every mutating HTTP method route under /api/artifacts/{id}/.
	_ = srv.Handler()
	router := srv.appRouter
	if router == nil {
		t.Fatal("server appRouter is nil")
	}
	discovered := make(map[string]bool)
	if err := chi.Walk(router, func(method, route string, _ http.Handler, _ ...func(http.Handler) http.Handler) error {
		if !strings.HasPrefix(route, "/api/artifacts/{id}/") {
			return nil
		}
		switch method {
		case http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete:
			discovered[method+" "+route] = true
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	// Create fixtures needed by the routes.
	ds := a.create("design-system", "Coverage DS", "")
	design := a.create("design", "Coverage Design", "")
	board := a.create("whiteboard", "Coverage Board", "")
	sheet := a.create("sheets", "Coverage Sheet", "")

	// Seed a comment so reply/resolve have a target.
	seedComment := a.request(http.MethodPost, "/api/artifacts/"+design.ID+"/comments", map[string]any{"body": "seed"}, http.StatusCreated)
	seedCommentID := seedComment["comment"].(map[string]any)["id"].(string)

	// Seed a share so revoke has a target.
	seedShare := a.request(http.MethodPost, "/api/artifacts/"+design.ID+"/shares", map[string]any{"label": "seed"}, http.StatusCreated)
	seedShareID := seedShare["share"].(map[string]any)["id"].(string)

	// Update DS tokens so design-system/generate produces a real change.
	dsTokens := `{"name":"Coverage DS","themes":{"light":{"colors":{"primary":"#1d4ed8","background":"#ffffff","text":"#111827"}},"dark":{"colors":{"primary":"#60a5fa","background":"#111827","text":"#f9fafb"}}}}` + "\n"
	a.request(http.MethodPut, "/api/artifacts/"+ds.ID+"/file?path=project/tokens.json", map[string]any{"content": dsTokens}, http.StatusOK)

	// Seed data file for PATCH and DELETE data.
	a.request(http.MethodPut, "/api/artifacts/"+board.ID+"/data?path=db/cov/target.json", map[string]any{"value": map[string]any{"k": 1}}, http.StatusOK)

	// Seed a soft-deleted artifact for POST /restore coverage.
	restorable := a.create("page", "Coverage Restore", "")
	a.request(http.MethodDelete, "/api/artifacts/"+restorable.ID, nil, http.StatusOK)

	// Seed a separate artifact for publish/edit/rollback routes.
	pubArt := a.create("page", "Coverage Publish", "")

	type routeCase struct {
		routeKey   string
		artifactID string
		method     string
		path       string
		body       any
		wantStatus int
		wantDelta  int
		wantKind   string
		extraCheck func(t *testing.T, resp map[string]any)
	}

	cases := []routeCase{
		{
			routeKey:   "POST /api/artifacts/{id}/versions",
			artifactID: pubArt.ID,
			method:     http.MethodPost,
			path:       "/api/artifacts/" + pubArt.ID + "/versions",
			body:       map[string]any{"baseVersion": 1, "files": []any{map[string]any{"path": "index.html", "content": "<h1>v2</h1>"}}, "message": "pub"},
			wantStatus: http.StatusCreated,
			wantDelta:  1,
			wantKind:   "publish",
		},
		{
			routeKey:   "POST /api/artifacts/{id}/edits",
			artifactID: pubArt.ID,
			method:     http.MethodPost,
			path:       "/api/artifacts/" + pubArt.ID + "/edits",
			body:       map[string]any{"path": "index.html", "edits": []any{map[string]any{"oldString": "v2", "newString": "v3"}}},
			wantStatus: http.StatusCreated,
			wantDelta:  1,
			wantKind:   "edit",
		},
		{
			routeKey:   "POST /api/artifacts/{id}/rollback",
			artifactID: pubArt.ID,
			method:     http.MethodPost,
			path:       "/api/artifacts/" + pubArt.ID + "/rollback",
			body:       map[string]any{"toVersion": 1},
			wantStatus: http.StatusCreated,
			wantDelta:  1,
			wantKind:   "rollback",
		},
		{
			routeKey:   "POST /api/artifacts/{id}/restore",
			artifactID: restorable.ID,
			method:     http.MethodPost,
			path:       "/api/artifacts/" + restorable.ID + "/restore",
			body:       map[string]any{},
			wantStatus: http.StatusOK,
			wantDelta:  0,
		},
		{
			routeKey:   "POST /api/artifacts/{id}/open",
			artifactID: pubArt.ID,
			method:     http.MethodPost,
			path:       "/api/artifacts/" + pubArt.ID + "/open",
			body:       map[string]any{},
			wantStatus: http.StatusOK,
			wantDelta:  0,
		},
		{
			routeKey:   "PUT /api/artifacts/{id}/file",
			artifactID: design.ID,
			method:     http.MethodPut,
			path:       "/api/artifacts/" + design.ID + "/file?path=project/cov.txt",
			body:       map[string]any{"content": "cov-body"},
			wantStatus: http.StatusOK,
			wantDelta:  1,
			wantKind:   "file",
		},
		{
			routeKey:   "POST /api/artifacts/{id}/dc/patch",
			artifactID: design.ID,
			method:     http.MethodPost,
			path:       "/api/artifacts/" + design.ID + "/dc/patch",
			body:       map[string]any{"path": "project/home.dc.html", "mode": "text", "oldText": "<main class=\"canvas\">", "newText": "<main class=\"canvas\" data-cov=\"1\">"},
			wantStatus: http.StatusOK,
			wantDelta:  1,
			wantKind:   "dc_patch",
		},
		{
			routeKey:   "PUT /api/artifacts/{id}/data",
			artifactID: board.ID,
			method:     http.MethodPut,
			path:       "/api/artifacts/" + board.ID + "/data?path=db/cov/put.json",
			body:       map[string]any{"value": map[string]any{"v": 1}},
			wantStatus: http.StatusOK,
			wantDelta:  1,
			wantKind:   "data",
		},
		{
			routeKey:   "PATCH /api/artifacts/{id}/data",
			artifactID: board.ID,
			method:     http.MethodPatch,
			path:       "/api/artifacts/" + board.ID + "/data?path=db/cov/target.json",
			body:       map[string]any{"patch": map[string]any{"k": 2}},
			wantStatus: http.StatusOK,
			wantDelta:  1,
			wantKind:   "data",
		},
		{
			routeKey:   "DELETE /api/artifacts/{id}/data",
			artifactID: board.ID,
			method:     http.MethodDelete,
			path:       "/api/artifacts/" + board.ID + "/data?path=db/cov/target.json",
			body:       nil,
			wantStatus: http.StatusOK,
			wantDelta:  1,
			wantKind:   "data",
		},
		{
			routeKey:   "POST /api/artifacts/{id}/data/batch",
			artifactID: board.ID,
			method:     http.MethodPost,
			path:       "/api/artifacts/" + board.ID + "/data/batch",
			body: map[string]any{"operations": []any{
				map[string]any{"action": "set", "path": "db/cov/b1.json", "value": 1},
				map[string]any{"action": "set", "path": "db/cov/b2.json", "value": 2},
			}},
			wantStatus: http.StatusOK,
			wantDelta:  1,
			wantKind:   "data",
		},
		{
			routeKey:   "POST /api/artifacts/{id}/sheets/eval",
			artifactID: sheet.ID,
			method:     http.MethodPost,
			path:       "/api/artifacts/" + sheet.ID + "/sheets/eval",
			body:       map[string]any{},
			wantStatus: http.StatusOK,
			wantDelta:  0,
		},
		{
			routeKey:   "POST /api/artifacts/{id}/sheets/import-csv",
			artifactID: sheet.ID,
			method:     http.MethodPost,
			path:       "/api/artifacts/" + sheet.ID + "/sheets/import-csv",
			body:       map[string]any{"csv": "x,y\n1,2\n", "sheetName": "Cov"},
			wantStatus: http.StatusOK,
			wantDelta:  1,
			wantKind:   "csv_import",
		},
		{
			routeKey:   "POST /api/artifacts/{id}/comments",
			artifactID: design.ID,
			method:     http.MethodPost,
			path:       "/api/artifacts/" + design.ID + "/comments",
			body:       map[string]any{"body": "coverage comment"},
			wantStatus: http.StatusCreated,
			wantDelta:  0,
		},
		{
			routeKey:   "POST /api/artifacts/{id}/comments/{commentId}/reply",
			artifactID: design.ID,
			method:     http.MethodPost,
			path:       "/api/artifacts/" + design.ID + "/comments/" + seedCommentID + "/reply",
			body:       map[string]any{"body": "coverage reply"},
			wantStatus: http.StatusCreated,
			wantDelta:  0,
		},
		{
			routeKey:   "POST /api/artifacts/{id}/comments/{commentId}/resolve",
			artifactID: design.ID,
			method:     http.MethodPost,
			path:       "/api/artifacts/" + design.ID + "/comments/" + seedCommentID + "/resolve",
			body:       map[string]any{},
			wantStatus: http.StatusOK,
			wantDelta:  0,
		},
		{
			routeKey:   "POST /api/artifacts/{id}/check",
			artifactID: design.ID,
			method:     http.MethodPost,
			path:       "/api/artifacts/" + design.ID + "/check",
			body:       map[string]any{},
			wantStatus: http.StatusOK,
			wantDelta:  0,
		},
		{
			routeKey:   "POST /api/artifacts/{id}/design-system/generate",
			artifactID: ds.ID,
			method:     http.MethodPost,
			path:       "/api/artifacts/" + ds.ID + "/design-system/generate",
			body:       map[string]any{},
			wantStatus: http.StatusOK,
			wantDelta:  1,
			wantKind:   "ds_generate",
		},
		{
			routeKey:   "POST /api/artifacts/{id}/design-system/install",
			artifactID: design.ID,
			method:     http.MethodPost,
			path:       "/api/artifacts/" + design.ID + "/design-system/install",
			body:       map[string]any{"designSystemId": ds.ID},
			wantStatus: http.StatusOK,
			wantDelta:  1,
			wantKind:   "ds_install",
		},
		{
			routeKey:   "POST /api/artifacts/{id}/taste",
			artifactID: ds.ID,
			method:     http.MethodPost,
			path:       "/api/artifacts/" + ds.ID + "/taste",
			body:       map[string]any{"url": "https://example.test", "applyToTokens": false},
			wantStatus: http.StatusOK,
			wantDelta:  0,
		},
		{
			routeKey:   "POST /api/artifacts/{id}/taste",
			artifactID: ds.ID,
			method:     http.MethodPost,
			path:       "/api/artifacts/" + ds.ID + "/taste",
			body:       map[string]any{"url": "https://example.test", "applyToTokens": true},
			wantStatus: http.StatusOK,
			wantDelta:  1,
			wantKind:   "taste",
		},
		{
			routeKey:   "POST /api/artifacts/{id}/snapshot",
			artifactID: design.ID,
			method:     http.MethodPost,
			path:       "/api/artifacts/" + design.ID + "/snapshot",
			body:       map[string]any{"width": 32, "height": 24},
			wantStatus: http.StatusOK,
			wantDelta:  0,
		},
		{
			routeKey:   "POST /api/artifacts/{id}/export",
			artifactID: design.ID,
			method:     http.MethodPost,
			path:       "/api/artifacts/" + design.ID + "/export",
			body:       map[string]any{"format": "html"},
			wantStatus: http.StatusOK,
			wantDelta:  0,
		},
		{
			routeKey:   "POST /api/artifacts/{id}/shares",
			artifactID: design.ID,
			method:     http.MethodPost,
			path:       "/api/artifacts/" + design.ID + "/shares",
			body:       map[string]any{"label": "coverage"},
			wantStatus: http.StatusCreated,
			wantDelta:  0,
		},
		{
			routeKey:   "DELETE /api/artifacts/{id}/shares/{shareId}",
			artifactID: design.ID,
			method:     http.MethodDelete,
			path:       "/api/artifacts/" + design.ID + "/shares/" + seedShareID,
			wantStatus: http.StatusOK,
			wantDelta:  0,
		},
	}

	covered := make(map[string]bool)
	for _, tc := range cases {
		covered[tc.routeKey] = true
		if !discovered[tc.routeKey] {
			t.Fatalf("case table entry %q does not match any live router route", tc.routeKey)
		}
		beforeArt, err := srv.store.GetIncludingDeleted(context.Background(), tc.artifactID)
		if err != nil {
			t.Fatalf("%s: load before artifact: %v", tc.routeKey, err)
		}
		resp := a.request(tc.method, tc.path, tc.body, tc.wantStatus)
		afterArt, err := srv.store.Get(tc.artifactID)
		if err != nil {
			t.Fatalf("%s: load after artifact: %v", tc.routeKey, err)
		}
		gotDelta := afterArt.CurrentVersion - beforeArt.CurrentVersion
		if gotDelta != tc.wantDelta {
			t.Fatalf("%s (delta=%d): version went %d -> %d, want delta %d (resp=%#v)",
				tc.routeKey, tc.wantDelta, beforeArt.CurrentVersion, afterArt.CurrentVersion, tc.wantDelta, resp)
		}
		if tc.wantDelta == 1 {
			ver, err := srv.store.LoadVersionMeta(context.Background(), tc.artifactID, afterArt.CurrentVersion)
			if err != nil {
				t.Fatalf("%s: load version meta: %v", tc.routeKey, err)
			}
			if ver.Kind != tc.wantKind {
				t.Fatalf("%s: version kind = %q, want %q", tc.routeKey, ver.Kind, tc.wantKind)
			}
			gotVer := resp["version"]
			if verMap, ok := gotVer.(map[string]any); ok {
				gotVer = verMap["number"]
			}
			if gotVer != float64(afterArt.CurrentVersion) {
				t.Fatalf("%s: response version = %#v, want %d", tc.routeKey, resp["version"], afterArt.CurrentVersion)
			}
		}
		if tc.extraCheck != nil {
			tc.extraCheck(t, resp)
		}
		assertWorkTreeEqualsHeadManifest(t, srv, tc.artifactID)
	}

	// Ensure NO mutating route under /api/artifacts/{id}/ escaped the case table.
	var uncovered []string
	for routeKey := range discovered {
		if !covered[routeKey] {
			uncovered = append(uncovered, routeKey)
		}
	}
	sort.Strings(uncovered)
	if len(uncovered) > 0 {
		t.Fatalf("mutating routes under /api/artifacts/{id}/ missing from route-coverage table: %v", uncovered)
	}
}

func TestDaemonHomeLockRefusesSecondInstance(t *testing.T) {
	home := t.TempDir()
	first, err := New(Config{HomeDir: home, Addr: "127.0.0.1:0", Opener: func(string) error { return nil }})
	if err != nil {
		t.Fatal(err)
	}
	metaPath := filepath.Join(home, "daemon.json")
	sentinel := fmt.Sprintf(`{"pid":%d,"url":"http://127.0.0.1:9999"}`, os.Getpid())
	if err := os.WriteFile(metaPath, []byte(sentinel), 0o644); err != nil {
		t.Fatal(err)
	}

	second, err := New(Config{HomeDir: home, Addr: "127.0.0.1:0", Opener: func(string) error { return nil }})
	if err == nil {
		_ = second.Close()
		_ = first.Close()
		t.Fatal("second daemon on same home unexpectedly succeeded")
	}
	msg := err.Error()
	if !strings.Contains(strings.ToLower(msg), "lock") || !strings.Contains(msg, fmt.Sprint(os.Getpid())) {
		t.Fatalf("lock error %q must contain 'lock' and holder pid %d", msg, os.Getpid())
	}
	metaAfter, err := os.ReadFile(metaPath)
	if err != nil || string(metaAfter) != sentinel {
		t.Fatalf("second daemon modified daemon.json: %q %v", metaAfter, err)
	}

	if err := first.Close(); err != nil {
		t.Fatal(err)
	}
	// After release, a new daemon can acquire the lock.
	third, err := New(Config{HomeDir: home, Addr: "127.0.0.1:0", Opener: func(string) error { return nil }})
	if err != nil {
		t.Fatalf("daemon after release failed: %v", err)
	}
	_ = third.Close()
}

func TestDaemonBroadcastsVersionCreatedAndFilesChanged(t *testing.T) {
	a := newTestAPI(t)
	page := a.create("page", "WS Events", "")

	wsURL := "ws" + strings.TrimPrefix(a.http.URL, "http") + "/ws"
	conn, _, err := websocket.DefaultDialer.Dial(wsURL, http.Header{"Authorization": {"Bearer " + a.token}})
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()

	req, err := http.NewRequest(http.MethodPut, a.http.URL+"/api/artifacts/"+page.ID+"/file?path=notes.txt", strings.NewReader(`{"content":"hello ws"}`))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+a.token)
	req.Header.Set("X-Studio-Agent", "  ws-agent/2.0  ")
	resp, err := a.http.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("PUT file status = %d", resp.StatusCode)
	}

	var gotVersionCreated, gotFilesChanged bool
	_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	for !gotVersionCreated || !gotFilesChanged {
		var ev types.Event
		if err := conn.ReadJSON(&ev); err != nil {
			t.Fatalf("read ws event: %v (gotVersionCreated=%v gotFilesChanged=%v)", err, gotVersionCreated, gotFilesChanged)
		}
		if ev.ArtifactID != page.ID {
			continue
		}
		payload, _ := ev.Payload.(map[string]any)
		switch ev.Type {
		case "version.created":
			gotVersionCreated = true
			ver, ok := payload["version"].(map[string]any)
			if !ok || payload["artifact"] == nil {
				t.Fatalf("incomplete version.created payload: %#v", payload)
			}
			if ver["number"] != float64(2) || ver["kind"] != "file" || ver["actor"] != "agent" || ver["tokenName"] != "local" || ver["agentLabel"] != "ws-agent/2.0" {
				t.Fatalf("unexpected version metadata: %#v", ver)
			}
			changes, ok := ver["changes"].(map[string]any)
			if !ok || len(changes["added"].([]any)) != 1 || changes["added"].([]any)[0] != "notes.txt" {
				t.Fatalf("unexpected version changes: %#v", ver["changes"])
			}
		case "files.changed":
			gotFilesChanged = true
			if payload["version"] != float64(2) {
				t.Fatalf("files.changed missing version 2: %#v", payload)
			}
			paths, _ := payload["paths"].([]any)
			if len(paths) != 1 || paths[0] != "notes.txt" {
				t.Fatalf("files.changed paths = %#v", payload["paths"])
			}
		}
	}
}

func TestSanitizeAgentLabel(t *testing.T) {
	if got := auth.SanitizeAgentLabel("  acc-agent/1.0\x00\n\x1f\x7f  "); got != "acc-agent/1.0" {
		t.Fatalf("sanitizeAgentLabel control chars = %q, want acc-agent/1.0", got)
	}
	long := strings.Repeat("a", 100)
	if got := auth.SanitizeAgentLabel(long); len(got) != 64 {
		t.Fatalf("sanitizeAgentLabel length = %d, want 64", len(got))
	}
}

func TestDaemonStartupRepairsStaleWorkTree(t *testing.T) {
	home := t.TempDir()
	srv1, err := New(Config{HomeDir: home, Addr: "127.0.0.1:0", Opener: func(string) error { return nil }})
	if err != nil {
		t.Fatal(err)
	}
	ts1 := httptest.NewServer(srv1.Handler())
	if err := srv1.BindLocalAddr(ts1.Listener.Addr().String()); err != nil {
		t.Fatal(err)
	}
	tokBytes, err := os.ReadFile(filepath.Join(home, "token"))
	if err != nil {
		t.Fatal(err)
	}
	a := &testAPI{t: t, server: srv1, http: ts1, token: strings.TrimSpace(string(tokBytes))}
	page := a.create("page", "Repair Test", "")
	a.request(http.MethodPut, "/api/artifacts/"+page.ID+"/file?path=keep.txt", map[string]any{"content": "keep-me"}, http.StatusOK)
	if err := srv1.store.UpdateMaterializedVersion(context.Background(), page.ID, 0); err != nil {
		t.Fatal(err)
	}
	ts1.Close()
	if err := srv1.Close(); err != nil {
		t.Fatal(err)
	}

	// Corrupt the work tree while daemon is stopped.
	workDir := filepath.Join(home, "artifacts", page.ID)
	if err := os.Remove(filepath.Join(workDir, "keep.txt")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(workDir, "stray.txt"), []byte("junk"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Restart daemon -> startup repair rebuilds from HEAD.
	srv2, err := New(Config{HomeDir: home, Addr: "127.0.0.1:0", Opener: func(string) error { return nil }})
	if err != nil {
		t.Fatal(err)
	}
	defer srv2.Close()

	assertWorkTreeEqualsHeadManifest(t, srv2, page.ID)
	reloaded, err := srv2.store.Get(page.ID)
	if err != nil {
		t.Fatal(err)
	}
	if reloaded.MaterializedVersion != reloaded.CurrentVersion {
		t.Fatalf("materialized_version = %d, want %d", reloaded.MaterializedVersion, reloaded.CurrentVersion)
	}
}

func assertWorkTreeEqualsHeadManifest(t *testing.T, srv *Server, artifactID string) {
	t.Helper()
	art, err := srv.store.Get(artifactID)
	if err != nil {
		t.Fatalf("get artifact %s: %v", artifactID, err)
	}
	if art.MaterializedVersion != art.CurrentVersion {
		t.Fatalf("artifact %s materialized_version=%d != current_version=%d", artifactID, art.MaterializedVersion, art.CurrentVersion)
	}
	manifest, err := srv.versioning.Manifest(context.Background(), artifactID, 0)
	if err != nil {
		t.Fatalf("load manifest %s: %v", artifactID, err)
	}
	want := make(map[string]string, len(manifest))
	for _, f := range manifest {
		want[f.Path] = f.SHA256
	}
	workDir := filepath.Join(srv.HomeDir(), "artifacts", artifactID)
	got := make(map[string]string)
	if err := filepath.WalkDir(workDir, func(current string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if current == workDir || entry.IsDir() {
			return nil
		}
		if entry.Type()&os.ModeSymlink != 0 {
			t.Fatalf("unexpected symlink in work tree: %s", current)
		}
		rel, err := filepath.Rel(workDir, current)
		if err != nil {
			return err
		}
		data, err := os.ReadFile(current)
		if err != nil {
			return err
		}
		sum := sha256.Sum256(data)
		got[filepath.ToSlash(rel)] = hex.EncodeToString(sum[:])
		return nil
	}); err != nil {
		t.Fatalf("walk work tree %s: %v", workDir, err)
	}
	if len(got) != len(want) {
		t.Fatalf("artifact %s work tree file count=%d, manifest=%d (got=%v want=%v)", artifactID, len(got), len(want), got, want)
	}
	for p, wantSHA := range want {
		if got[p] != wantSHA {
			t.Fatalf("artifact %s work tree %s sha=%q, manifest sha=%q", artifactID, p, got[p], wantSHA)
		}
	}
}
