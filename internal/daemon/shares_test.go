package daemon

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/artifact-studio/studio/internal/auth"
	"github.com/go-chi/chi/v5"
)

func extractShareToken(t *testing.T, shareURL, expectedOrigin string) string {
	t.Helper()
	prefix := strings.TrimRight(expectedOrigin, "/") + "/s/"
	if !strings.HasPrefix(shareURL, prefix) {
		t.Fatalf("share url = %q, want prefix %q", shareURL, prefix)
	}
	token := strings.TrimPrefix(shareURL, prefix)
	if len(token) != 43 {
		t.Fatalf("share token length = %d (%q), want 43 (base64url of 32 bytes)", len(token), token)
	}
	return token
}

func TestShareManagementAdminAndAgentAndAuthRequired(t *testing.T) {
	a := newTestAPI(t)
	board := a.create("whiteboard", "Shared Board", "")

	// Unauthenticated requests to share management routes must return 401.
	for _, tc := range []struct {
		method string
		path   string
		body   string
	}{
		{http.MethodPost, "/api/artifacts/" + board.ID + "/shares", `{"label":"no-auth"}`},
		{http.MethodGet, "/api/artifacts/" + board.ID + "/shares", ""},
		{http.MethodDelete, "/api/artifacts/" + board.ID + "/shares/does-not-matter", ""},
	} {
		req, err := http.NewRequest(tc.method, a.http.URL+tc.path, strings.NewReader(tc.body))
		if err != nil {
			t.Fatal(err)
		}
		if tc.body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		resp, err := a.http.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("%s %s without auth = %d, want 401", tc.method, tc.path, resp.StatusCode)
		}
	}

	// Admin creates a share with expiry and label.
	created := a.request(http.MethodPost, "/api/artifacts/"+board.ID+"/shares", map[string]any{
		"expiresInHours": 24,
		"label":          "Admin link",
	}, http.StatusCreated)
	adminShare := created["share"].(map[string]any)
	adminShareID := adminShare["id"].(string)
	adminURL := created["url"].(string)
	adminToken := extractShareToken(t, adminURL, a.server.PublicOrigin())
	if adminShare["label"] != "Admin link" || adminShare["active"] != true || adminShare["createdBy"] != "local" {
		t.Fatalf("unexpected admin share payload: %#v", adminShare)
	}
	if adminShare["tokenHint"] != adminToken[len(adminToken)-4:] {
		t.Fatalf("tokenHint = %v, want %q", adminShare["tokenHint"], adminToken[len(adminToken)-4:])
	}
	if adminShare["expiresAt"] == nil || adminShare["revokedAt"] != nil {
		t.Fatalf("unexpected timestamps: %#v", adminShare)
	}

	// Create an agent token and verify agent role can also create/list/revoke shares.
	agentTokResp := a.request(http.MethodPost, "/api/tokens", map[string]any{
		"name": "share-agent",
		"role": auth.RoleAgent,
	}, http.StatusCreated)
	agentBearer := agentTokResp["token"].(string)

	agentReq := func(method, path string, body any, wantStatus int) map[string]any {
		t.Helper()
		var rdr io.Reader
		if body != nil {
			b, err := json.Marshal(body)
			if err != nil {
				t.Fatal(err)
			}
			rdr = bytes.NewReader(b)
		}
		req, err := http.NewRequest(method, a.http.URL+path, rdr)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+agentBearer)
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		resp, err := a.http.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		raw, _ := io.ReadAll(resp.Body)
		if resp.StatusCode != wantStatus {
			t.Fatalf("agent %s %s = %d (want %d): %s", method, path, resp.StatusCode, wantStatus, raw)
		}
		var out map[string]any
		if err := json.Unmarshal(raw, &out); err != nil {
			t.Fatalf("decode agent response: %v (%s)", err, raw)
		}
		return out
	}

	agentCreated := agentReq(http.MethodPost, "/api/artifacts/"+board.ID+"/shares", map[string]any{
		"label": "Agent link",
	}, http.StatusCreated)
	agentShare := agentCreated["share"].(map[string]any)
	agentShareID := agentShare["id"].(string)
	agentToken := extractShareToken(t, agentCreated["url"].(string), a.server.PublicOrigin())
	if agentShare["createdBy"] != "share-agent" || agentShare["expiresAt"] != nil {
		t.Fatalf("unexpected agent share: %#v", agentShare)
	}

	// Validation: expiresInHours out of range and label > 80 chars rejected with 400.
	agentReq(http.MethodPost, "/api/artifacts/"+board.ID+"/shares", map[string]any{"expiresInHours": 0}, http.StatusBadRequest)
	agentReq(http.MethodPost, "/api/artifacts/"+board.ID+"/shares", map[string]any{"expiresInHours": 8761}, http.StatusBadRequest)
	agentReq(http.MethodPost, "/api/artifacts/"+board.ID+"/shares", map[string]any{"label": strings.Repeat("x", 81)}, http.StatusBadRequest)

	// List shares never includes plaintext tokens or hashes.
	listed := agentReq(http.MethodGet, "/api/artifacts/"+board.ID+"/shares", nil, http.StatusOK)
	shares := listed["shares"].([]any)
	if len(shares) != 2 {
		t.Fatalf("list shares len = %d, want 2", len(shares))
	}
	listedRaw, _ := json.Marshal(listed)
	if strings.Contains(string(listedRaw), adminToken) || strings.Contains(string(listedRaw), agentToken) {
		t.Fatalf("list shares leaked plaintext token: %s", listedRaw)
	}

	// Revoke is idempotent.
	rev1 := agentReq(http.MethodDelete, "/api/artifacts/"+board.ID+"/shares/"+agentShareID, nil, http.StatusOK)
	rev1Share := rev1["share"].(map[string]any)
	if rev1Share["active"] != false || rev1Share["revokedAt"] == nil {
		t.Fatalf("first revoke response unexpected: %#v", rev1Share)
	}
	rev2 := agentReq(http.MethodDelete, "/api/artifacts/"+board.ID+"/shares/"+agentShareID, nil, http.StatusOK)
	rev2Share := rev2["share"].(map[string]any)
	if rev2Share["revokedAt"] != rev1Share["revokedAt"] || rev2Share["active"] != false {
		t.Fatalf("idempotent revoke changed revokedAt: %#v vs %#v", rev2Share, rev1Share)
	}

	// Activity events recorded for share_created and share_revoked.
	act := a.request(http.MethodGet, "/api/activity?limit=20", nil, http.StatusOK)
	entries := act["activity"].([]any)
	var sawCreated, sawRevoked bool
	for _, item := range entries {
		m := item.(map[string]any)
		if m["artifactId"] != board.ID {
			continue
		}
		if m["action"] == "share_created" {
			sawCreated = true
		}
		if m["action"] == "share_revoked" {
			sawRevoked = true
		}
	}
	if !sawCreated || !sawRevoked {
		t.Fatalf("expected share_created and share_revoked activity events, got %#v", entries)
	}
	_ = adminShareID
}

func TestPublicShareReadOnlyIsolationAndSecurity(t *testing.T) {
	var mu sync.Mutex
	now := time.Date(2026, 6, 1, 10, 0, 0, 0, time.UTC)
	nowFn := func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		return now
	}
	advance := func(d time.Duration) {
		mu.Lock()
		now = now.Add(d)
		mu.Unlock()
	}

	home := t.TempDir()
	srv, err := New(Config{
		HomeDir: home,
		Addr:    "127.0.0.1:0",
		Now:     nowFn,
		Browser: &recordingBrowser{},
		Opener:  func(string) error { return nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(srv.Handler())
	if err := srv.BindLocalAddr(ts.Listener.Addr().String()); err != nil {
		ts.Close()
		_ = srv.Close()
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ts.Close()
		_ = srv.Close()
	})
	tokenBytes, err := os.ReadFile(filepath.Join(home, "token"))
	if err != nil {
		t.Fatal(err)
	}
	token := strings.TrimSpace(string(tokenBytes))

	authedJSON := func(method, path string, body any, want int) map[string]any {
		t.Helper()
		var rdr io.Reader
		if body != nil {
			b, _ := json.Marshal(body)
			rdr = bytes.NewReader(b)
		}
		req, _ := http.NewRequest(method, ts.URL+path, rdr)
		req.Header.Set("Authorization", "Bearer "+token)
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		resp, err := ts.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		raw, _ := io.ReadAll(resp.Body)
		if resp.StatusCode != want {
			t.Fatalf("%s %s = %d (want %d): %s", method, path, resp.StatusCode, want, raw)
		}
		var out map[string]any
		_ = json.Unmarshal(raw, &out)
		return out
	}

	publicGet := func(method, path string) (*http.Response, []byte) {
		t.Helper()
		req, _ := http.NewRequest(method, ts.URL+path, nil)
		resp, err := ts.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		raw, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		return resp, raw
	}

	// Create artifact A (whiteboard) and artifact B (page) + comment on A.
	boardA := authedJSON(http.MethodPost, "/api/artifacts", map[string]any{"type": "whiteboard", "title": "Board A"}, http.StatusCreated)["artifact"].(map[string]any)["id"].(string)
	pageB := authedJSON(http.MethodPost, "/api/artifacts", map[string]any{"type": "page", "title": "Page B"}, http.StatusCreated)["artifact"].(map[string]any)["id"].(string)
	authedJSON(http.MethodPost, "/api/artifacts/"+boardA+"/comments", map[string]any{"body": "internal secret comment"}, http.StatusCreated)
	// Update board A to v2 so we can verify HEAD-only reads.
	authedJSON(http.MethodPut, "/api/artifacts/"+boardA+"/data?path=db/board/items.json", map[string]any{
		"value": map[string]any{"version": 1, "items": []any{map[string]any{"id": "n1", "type": "rect", "x": 10, "y": 20, "width": 100, "height": 50}}},
	}, http.StatusOK)
	// Put a distinct file in page B.
	authedJSON(http.MethodPut, "/api/artifacts/"+pageB+"/file?path=secret-b.txt", map[string]any{"content": "only-in-B"}, http.StatusOK)

	// Create shares for boardA (permanent + expiring) and pageB.
	shareA := authedJSON(http.MethodPost, "/api/artifacts/"+boardA+"/shares", map[string]any{"label": "A-perm"}, http.StatusCreated)
	tokenA := extractShareToken(t, shareA["url"].(string), srv.PublicOrigin())
	shareAExp := authedJSON(http.MethodPost, "/api/artifacts/"+boardA+"/shares", map[string]any{"label": "A-exp", "expiresInHours": 1}, http.StatusCreated)
	tokenAExp := extractShareToken(t, shareAExp["url"].(string), srv.PublicOrigin())
	shareARev := authedJSON(http.MethodPost, "/api/artifacts/"+boardA+"/shares", map[string]any{"label": "A-rev"}, http.StatusCreated)
	shareARevID := shareARev["share"].(map[string]any)["id"].(string)
	tokenARev := extractShareToken(t, shareARev["url"].(string), srv.PublicOrigin())
	shareB := authedJSON(http.MethodPost, "/api/artifacts/"+pageB+"/shares", map[string]any{"label": "B-page"}, http.StatusCreated)
	tokenB := extractShareToken(t, shareB["url"].(string), srv.PublicOrigin())

	// 1. Public metadata for whiteboard A: no auth, strict headers, no cookies, no contentUrl, no private fields.
	resp, raw := publicGet(http.MethodGet, "/api/share/"+tokenA)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/share/tokenA = %d: %s", resp.StatusCode, raw)
	}
	if resp.Header.Get("Cache-Control") != "no-store" || resp.Header.Get("Referrer-Policy") != "no-referrer" || resp.Header.Get("X-Robots-Tag") != "noindex" {
		t.Fatalf("unexpected public share headers: %+v", resp.Header)
	}
	if len(resp.Cookies()) != 0 {
		t.Fatalf("public share must not set cookies: %+v", resp.Cookies())
	}
	var metaA map[string]any
	if err := json.Unmarshal(raw, &metaA); err != nil {
		t.Fatal(err)
	}
	if _, hasContentURL := metaA["contentUrl"]; hasContentURL {
		t.Fatalf("whiteboard share must omit contentUrl, got %v", metaA["contentUrl"])
	}
	artA := metaA["artifact"].(map[string]any)
	if artA["id"] != boardA || artA["type"] != "whiteboard" || artA["title"] != "Board A" || artA["currentVersion"] != float64(2) {
		t.Fatalf("unexpected public artifact payload: %#v", artA)
	}
	for _, forbidden := range []string{"projectId", "createdBy", "comments", "agentName", "sessionId", "token"} {
		if _, exists := artA[forbidden]; exists {
			t.Fatalf("public artifact leaked forbidden field %q: %#v", forbidden, artA)
		}
		if _, exists := metaA[forbidden]; exists {
			t.Fatalf("public response leaked forbidden field %q: %#v", forbidden, metaA)
		}
	}
	if strings.Contains(string(raw), "internal secret comment") {
		t.Fatalf("public share leaked comment body: %s", raw)
	}

	// 2. Public metadata for HTML-entry page B includes signed contentUrl that actually serves HEAD content.
	resp, raw = publicGet(http.MethodGet, "/api/share/"+tokenB)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/share/tokenB = %d: %s", resp.StatusCode, raw)
	}
	var metaB map[string]any
	_ = json.Unmarshal(raw, &metaB)
	contentURL, _ := metaB["contentUrl"].(string)
	if contentURL == "" || !strings.HasPrefix(contentURL, srv.ContentOrigin()+"/c/") {
		t.Fatalf("page share contentUrl = %q, want prefix %q", contentURL, srv.ContentOrigin()+"/c/")
	}
	parsedContentURL, err := url.Parse(contentURL)
	if err != nil {
		t.Fatal(err)
	}
	cReq, _ := http.NewRequest(http.MethodGet, ts.URL+parsedContentURL.RequestURI(), nil)
	cReq.Host = parsedContentURL.Host
	cResp, err := ts.Client().Do(cReq)
	if err != nil {
		t.Fatal(err)
	}
	cBody, _ := io.ReadAll(cResp.Body)
	_ = cResp.Body.Close()
	if cResp.StatusCode != http.StatusOK || !strings.Contains(string(cBody), "<html") {
		t.Fatalf("contentUrl fetch status=%d body=%s", cResp.StatusCode, cBody)
	}

	// 3. Public files/file/data read HEAD only (even if ?version=1 is passed).
	resp, raw = publicGet(http.MethodGet, "/api/share/"+tokenA+"/files?version=1")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /files = %d: %s", resp.StatusCode, raw)
	}
	var filesRes map[string]any
	_ = json.Unmarshal(raw, &filesRes)
	if filesRes["version"] != float64(2) {
		t.Fatalf("shared /files version = %v, want HEAD 2", filesRes["version"])
	}

	resp, raw = publicGet(http.MethodGet, "/api/share/"+tokenA+"/file?path=db/board/items.json&version=1")
	var fileRes map[string]any
	_ = json.Unmarshal(raw, &fileRes)
	fileContent, _ := fileRes["content"].(string)
	if resp.StatusCode != http.StatusOK || fileRes["version"] != float64(2) || !strings.Contains(fileContent, `"n1"`) {
		t.Fatalf("GET /file HEAD failed: status=%d body=%s", resp.StatusCode, raw)
	}

	resp, raw = publicGet(http.MethodGet, "/api/share/"+tokenA+"/data?path=db/board/items.json")
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(raw), `"n1"`) {
		t.Fatalf("GET /data HEAD failed: status=%d body=%s", resp.StatusCode, raw)
	}

	resp, raw = publicGet(http.MethodGet, "/api/share/"+tokenA+"/data?path=db/board/")
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(raw), `db/board/items.json`) {
		t.Fatalf("GET /data list failed: status=%d body=%s", resp.StatusCode, raw)
	}

	// HEAD method succeeds with empty body.
	resp, raw = publicGet(http.MethodHead, "/api/share/"+tokenA)
	if resp.StatusCode != http.StatusOK || len(raw) != 0 {
		t.Fatalf("HEAD /api/share/tokenA status=%d len=%d", resp.StatusCode, len(raw))
	}

	// 4. Token for artifact A cannot reach artifact B's files.
	resp, _ = publicGet(http.MethodGet, "/api/share/"+tokenA+"/file?path=secret-b.txt")
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("token A accessing B's file = %d, want 404", resp.StatusCode)
	}

	// 5. Path traversal is rejected with 400 unsafe_path.
	for _, bad := range []string{
		"/api/share/" + tokenA + "/file?path=../secret.txt",
		"/api/share/" + tokenA + "/file?path=/etc/passwd",
		"/api/share/" + tokenA + "/data?path=../board.json",
	} {
		resp, raw = publicGet(http.MethodGet, bad)
		if resp.StatusCode != http.StatusBadRequest || !strings.Contains(string(raw), "unsafe_path") {
			t.Fatalf("path traversal %s = %d %s, want 400 unsafe_path", bad, resp.StatusCode, raw)
		}
	}

	// 6. Write methods on public share endpoints are rejected (401 unauthenticated; 404/405 even if authenticated).
	for _, method := range []string{http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete} {
		resp, _ = publicGet(method, "/api/share/"+tokenA+"/file?path=db/board/items.json")
		if resp.StatusCode != http.StatusUnauthorized && resp.StatusCode != http.StatusMethodNotAllowed {
			t.Fatalf("%s on public share without auth = %d, want 401 or 405", method, resp.StatusCode)
		}
		authedReq, _ := http.NewRequest(method, ts.URL+"/api/share/"+tokenA+"/file?path=db/board/items.json", nil)
		authedReq.Header.Set("Authorization", "Bearer "+token)
		authedResp, err := ts.Client().Do(authedReq)
		if err != nil {
			t.Fatal(err)
		}
		_ = authedResp.Body.Close()
		if authedResp.StatusCode != http.StatusNotFound && authedResp.StatusCode != http.StatusMethodNotAllowed {
			t.Fatalf("%s on public share with auth = %d, want 404 or 405", method, authedResp.StatusCode)
		}
	}

	// 7. Unknown, revoked, expired tokens and soft-deleted artifact all return the EXACT same 404 body.
	respUnknown, bodyUnknown := publicGet(http.MethodGet, "/api/share/nonexistent-token-value")
	if respUnknown.StatusCode != http.StatusNotFound {
		t.Fatalf("unknown token = %d, want 404", respUnknown.StatusCode)
	}
	if respUnknown.Header.Get("Cache-Control") != "no-store" || respUnknown.Header.Get("Referrer-Policy") != "no-referrer" || respUnknown.Header.Get("X-Robots-Tag") != "noindex" {
		t.Fatalf("404 response missing security headers: %+v", respUnknown.Header)
	}

	// Revoke tokenARev.
	authedJSON(http.MethodDelete, "/api/artifacts/"+boardA+"/shares/"+shareARevID, nil, http.StatusOK)
	respRevoked, bodyRevoked := publicGet(http.MethodGet, "/api/share/"+tokenARev)
	if respRevoked.StatusCode != http.StatusNotFound || !bytes.Equal(bodyRevoked, bodyUnknown) {
		t.Fatalf("revoked token = (%d, %q), want (404, %q)", respRevoked.StatusCode, bodyRevoked, bodyUnknown)
	}

	// Advance clock past 1h expiry of tokenAExp.
	advance(61 * time.Minute)
	respExpired, bodyExpired := publicGet(http.MethodGet, "/api/share/"+tokenAExp)
	if respExpired.StatusCode != http.StatusNotFound || !bytes.Equal(bodyExpired, bodyUnknown) {
		t.Fatalf("expired token = (%d, %q), want (404, %q)", respExpired.StatusCode, bodyExpired, bodyUnknown)
	}

	// Soft-delete boardA: permanent tokenA now returns the exact same 404 body.
	authedJSON(http.MethodDelete, "/api/artifacts/"+boardA, nil, http.StatusOK)
	respDeleted, bodyDeleted := publicGet(http.MethodGet, "/api/share/"+tokenA)
	if respDeleted.StatusCode != http.StatusNotFound || !bytes.Equal(bodyDeleted, bodyUnknown) {
		t.Fatalf("soft-deleted artifact share = (%d, %q), want (404, %q)", respDeleted.StatusCode, bodyDeleted, bodyUnknown)
	}

	// 8. /s/{token} serves SPA shell with Referrer-Policy: no-referrer without auth.
	spaResp, spaBody := publicGet(http.MethodGet, "/s/"+tokenB)
	if spaResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /s/token = %d, want 200", spaResp.StatusCode)
	}
	if spaResp.Header.Get("Referrer-Policy") != "no-referrer" {
		t.Fatalf("GET /s/token Referrer-Policy = %q, want no-referrer", spaResp.Header.Get("Referrer-Policy"))
	}
	if !strings.Contains(strings.ToLower(string(spaBody)), "<html") && !strings.Contains(strings.ToLower(string(spaBody)), "<!doctype html") {
		t.Fatalf("GET /s/token did not return HTML shell: %s", spaBody)
	}
}

func TestEveryOtherAPIRouteRequiresAuth(t *testing.T) {
	a := newTestAPI(t)

	// Walk every registered route on appRouter; every /api route other than the
	// public share read endpoints and POST /api/auth/session must return 401 without auth.
	checked := 0
	err := chi.Walk(a.server.appRouter, func(method, route string, _ http.Handler, _ ...func(http.Handler) http.Handler) error {
		if route != "/api" && !strings.HasPrefix(route, "/api/") {
			return nil
		}
		if strings.HasPrefix(route, "/api/share/") && (method == http.MethodGet || method == http.MethodHead) {
			return nil
		}
		if route == "/api/auth/session" && method == http.MethodPost {
			return nil
		}
		concrete := route
		concrete = strings.ReplaceAll(concrete, "{id}", "art-1")
		concrete = strings.ReplaceAll(concrete, "{idOrSlug}", "default")
		concrete = strings.ReplaceAll(concrete, "{sha256}", strings.Repeat("a", 64))
		concrete = strings.ReplaceAll(concrete, "{number}", "1")
		concrete = strings.ReplaceAll(concrete, "{commentId}", "c-1")
		concrete = strings.ReplaceAll(concrete, "{shareId}", "s-1")
		concrete = strings.ReplaceAll(concrete, "/*", "/test")

		req, err := http.NewRequest(method, a.http.URL+concrete, nil)
		if err != nil {
			return err
		}
		resp, err := a.http.Client().Do(req)
		if err != nil {
			return err
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusUnauthorized {
			t.Errorf("%s %s (from %s) without auth = %d, want 401", method, concrete, route, resp.StatusCode)
		}
		checked++
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if checked < 30 {
		t.Fatalf("expected to check at least 30 authenticated /api routes, only checked %d", checked)
	}
}

func TestMCPStudioShareCreateListRevoke(t *testing.T) {
	srv, _, baseURL, token := startRealDaemonForMCP(t, 0)
	c, _ := newConnectedMCPClient(t, baseURL, token, "claude-code", "2.0", nil)

	_, pub := mustMCPToolOK(t, c, "studio_publish", map[string]any{
		"type":  "whiteboard",
		"title": "MCP Shared Board",
	})
	artID := pub["artifact"].(map[string]any)["id"].(string)

	// Create share via MCP studio_share.
	_, created := mustMCPToolOK(t, c, "studio_share", map[string]any{
		"action":           "create",
		"artifact_id":      artID,
		"expires_in_hours": 48,
		"label":            "Stakeholder review",
		"agent":            "claude-share-tester",
	})
	shareObj := created["share"].(map[string]any)
	shareID := shareObj["id"].(string)
	shareURL := created["url"].(string)
	rawToken := extractShareToken(t, shareURL, srv.PublicOrigin())
	if shareObj["label"] != "Stakeholder review" || shareObj["active"] != true {
		t.Fatalf("unexpected MCP create share result: %#v", created)
	}

	// List shares via MCP studio_share.
	_, listed := mustMCPToolOK(t, c, "studio_share", map[string]any{
		"action":      "list",
		"artifact_id": artID,
	})
	items := listed["shares"].([]any)
	if len(items) != 1 || items[0].(map[string]any)["id"] != shareID {
		t.Fatalf("unexpected MCP list shares: %#v", listed)
	}

	// Public URL works before revoke.
	resp, err := http.Get(baseURL + "/api/share/" + rawToken)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("public share before MCP revoke = %d, want 200", resp.StatusCode)
	}

	// Revoke via MCP studio_share.
	_, revoked := mustMCPToolOK(t, c, "studio_share", map[string]any{
		"action":      "revoke",
		"artifact_id": artID,
		"share_id":    shareID,
	})
	if revoked["share"].(map[string]any)["active"] != false {
		t.Fatalf("unexpected MCP revoke share: %#v", revoked)
	}

	// Public URL returns 404 after revoke.
	resp2, err := http.Get(baseURL + "/api/share/" + rawToken)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp2.Body.Close()
	if resp2.StatusCode != http.StatusNotFound {
		t.Fatalf("public share after MCP revoke = %d, want 404", resp2.StatusCode)
	}

	// kind=agent create returns a pull URL and share.kind agent.
	_, agentCreated := mustMCPToolOK(t, c, "studio_share", map[string]any{
		"action":      "create",
		"artifact_id": artID,
		"kind":        "agent",
	})
	agentShareObj := agentCreated["share"].(map[string]any)
	if agentShareObj["kind"] != "agent" {
		t.Fatalf("agent share kind = %v, want agent: %#v", agentShareObj["kind"], agentCreated)
	}
	agentURL, _ := agentCreated["url"].(string)
	if !strings.HasSuffix(agentURL, "/pull") {
		t.Fatalf("agent share url = %q, want /pull suffix", agentURL)
	}
	// View share reports kind view.
	if shareObj["kind"] != "view" {
		t.Fatalf("default share kind = %v, want view", shareObj["kind"])
	}
	// kind is rejected for list/revoke and unknown values are rejected on create.
	mustMCPToolErr(t, c, "studio_share", map[string]any{"action": "create", "artifact_id": artID, "kind": "bogus"}, "invalid_params")
	mustMCPToolErr(t, c, "studio_share", map[string]any{"action": "list", "artifact_id": artID, "kind": "agent"}, "invalid_params")
	mustMCPToolErr(t, c, "studio_share", map[string]any{"action": "revoke", "artifact_id": artID, "share_id": shareID, "kind": "agent"}, "invalid_params")

	// Invalid action/param combinations return MCP tool errors.
	for _, tc := range []struct {
		name string
		args map[string]any
	}{
		{"revoke_missing_share_id", map[string]any{"action": "revoke", "artifact_id": artID}},
		{"list_with_label", map[string]any{"action": "list", "artifact_id": artID, "label": "nope"}},
		{"create_with_share_id", map[string]any{"action": "create", "artifact_id": artID, "share_id": shareID}},
		{"create_bad_expiry", map[string]any{"action": "create", "artifact_id": artID, "expires_in_hours": 9000}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mustMCPToolErr(t, c, "studio_share", tc.args, "invalid_params")
		})
	}
}

func TestRequestLogRedactsShareToken(t *testing.T) {
	cases := map[string]string{
		"/api/share/abcDEF_123-xyz":                      "/api/share/[redacted]",
		"/api/share/abcDEF_123-xyz/files":                "/api/share/[redacted]/files",
		"/api/share/abcDEF_123-xyz/file?path=index.html": "/api/share/[redacted]/file?path=index.html",
		"/api/share/abcDEF_123-xyz?x=1":                  "/api/share/[redacted]?x=1",
		"/api/share/abc/pull/files/a.txt":                "/api/share/[redacted]/pull/files/a.txt",
		"/api/artifacts/a1/shares":                       "/api/artifacts/a1/shares",
		"/api/projects?limit=5":                          "/api/projects?limit=5",
	}
	for target, want := range cases {
		r := httptest.NewRequest(http.MethodGet, target, nil)
		if got := loggableRequestURI(r); got != want {
			t.Errorf("loggableRequestURI(%q) = %q, want %q", target, got, want)
		}
	}
}

func TestAgentPullShare(t *testing.T) {
	a := newTestAPIWithConfig(t, Config{
		HomeDir: t.TempDir(),
		Addr:    "127.0.0.1:0",
		Browser: &recordingBrowser{},
	})
	srv := a.server
	origin := strings.TrimRight(srv.PublicOrigin(), "/")

	// Docs artifact with real content so the md export is disk-only.
	docID := a.create("docs", "Pull Guide", "").ID
	a.request(http.MethodPut, "/api/artifacts/"+docID+"/data?path=doc/tabs/main.json", map[string]any{"value": map[string]any{
		"version": 1, "id": "main", "name": "Main",
		"content": map[string]any{"type": "doc", "content": []any{
			map[string]any{"type": "paragraph", "content": []any{map[string]any{"type": "text", "text": "Pull guide body text."}}},
		}},
	}}, http.StatusOK)

	// Default share is kind view with an /s/ URL.
	viewCreated := a.request(http.MethodPost, "/api/artifacts/"+docID+"/shares", map[string]any{"label": "People"}, http.StatusCreated)
	viewShare := viewCreated["share"].(map[string]any)
	if viewShare["kind"] != "view" {
		t.Fatalf("default share kind = %v, want view", viewShare["kind"])
	}
	viewToken := extractShareToken(t, viewCreated["url"].(string), srv.PublicOrigin())

	// kind=agent share returns a pull URL.
	agentCreated := a.request(http.MethodPost, "/api/artifacts/"+docID+"/shares", map[string]any{"kind": "agent"}, http.StatusCreated)
	agentShare := agentCreated["share"].(map[string]any)
	if agentShare["kind"] != "agent" {
		t.Fatalf("agent share kind = %v, want agent", agentShare["kind"])
	}
	agentURL := agentCreated["url"].(string)
	pullPrefix := origin + "/api/share/"
	if !strings.HasPrefix(agentURL, pullPrefix) || !strings.HasSuffix(agentURL, "/pull") {
		t.Fatalf("agent share url = %q, want %s<token>/pull", agentURL, pullPrefix)
	}
	agentToken := strings.TrimSuffix(strings.TrimPrefix(agentURL, pullPrefix), "/pull")

	// Invalid kind is rejected.
	a.request(http.MethodPost, "/api/artifacts/"+docID+"/shares", map[string]any{"kind": "edit"}, http.StatusBadRequest)

	// List shows both kinds.
	listed := a.request(http.MethodGet, "/api/artifacts/"+docID+"/shares", nil, http.StatusOK)
	kinds := map[string]bool{}
	for _, item := range listed["shares"].([]any) {
		kinds[item.(map[string]any)["kind"].(string)] = true
	}
	if !kinds["view"] || !kinds["agent"] {
		t.Fatalf("list kinds = %v, want view+agent", kinds)
	}

	publicDo := func(method, path string) (*http.Response, []byte) {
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
	pullPath := "/api/share/" + agentToken + "/pull"

	// Manifest: 200, public headers, no cookies, sha256 entries, spec exports minus zip.
	resp, raw := publicDo(http.MethodGet, pullPath)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET pull manifest = %d: %s", resp.StatusCode, raw)
	}
	if resp.Header.Get("Cache-Control") != "no-store" || resp.Header.Get("Referrer-Policy") != "no-referrer" || resp.Header.Get("X-Robots-Tag") != "noindex" {
		t.Fatalf("manifest missing public headers: %+v", resp.Header)
	}
	if len(resp.Cookies()) != 0 {
		t.Fatalf("manifest must not set cookies: %+v", resp.Cookies())
	}
	var manifest map[string]any
	if err := json.Unmarshal(raw, &manifest); err != nil {
		t.Fatal(err)
	}
	if manifest["kind"] != "agent" {
		t.Fatalf("manifest kind = %v", manifest["kind"])
	}
	files := manifest["files"].([]any)
	if len(files) == 0 {
		t.Fatal("manifest files empty")
	}
	exports := manifest["exports"].([]any)
	var formats []string
	for _, e := range exports {
		formats = append(formats, e.(map[string]any)["format"].(string))
	}
	wantFormats := []string{"md", "html", "docx", "pdf"}
	if strings.Join(formats, ",") != strings.Join(wantFormats, ",") {
		t.Fatalf("export formats = %v, want %v", formats, wantFormats)
	}
	archiveURL := manifest["archive"].(map[string]any)["url"].(string)
	if archiveURL != origin+pullPath+"/archive" {
		t.Fatalf("archive url = %q", archiveURL)
	}
	instructions, _ := manifest["instructions"].(string)
	if !strings.Contains(instructions, archiveURL) {
		t.Fatalf("instructions missing archive url: %q", instructions)
	}

	// Each file URL serves exact bytes with the required headers; sha256 matches.
	sha256hex := func(b []byte) string {
		sum := sha256.Sum256(b)
		return hex.EncodeToString(sum[:])
	}
	fileBytes := map[string][]byte{}
	for _, item := range files {
		f := item.(map[string]any)
		fileURL := f["url"].(string)
		if !strings.HasPrefix(fileURL, origin+pullPath+"/files/") {
			t.Fatalf("file url = %q", fileURL)
		}
		fresp, fraw := publicDo(http.MethodGet, strings.TrimPrefix(fileURL, origin))
		if fresp.StatusCode != http.StatusOK {
			t.Fatalf("GET %s = %d", fileURL, fresp.StatusCode)
		}
		if sha256hex(fraw) != f["sha256"].(string) {
			t.Fatalf("sha256 mismatch for %s", f["path"])
		}
		if cd := fresp.Header.Get("Content-Disposition"); !strings.HasPrefix(cd, "attachment") {
			t.Fatalf("file Content-Disposition = %q", cd)
		}
		if fresp.Header.Get("Content-Security-Policy") != "sandbox" {
			t.Fatalf("file CSP = %q", fresp.Header.Get("Content-Security-Policy"))
		}
		if fresp.Header.Get("X-Content-Type-Options") != "nosniff" {
			t.Fatalf("file nosniff missing")
		}
		if fresp.Header.Get("ETag") != `"`+f["sha256"].(string)+`"` {
			t.Fatalf("file ETag = %q", fresp.Header.Get("ETag"))
		}
		if fresp.Header.Get("X-Studio-Version") != "2" {
			t.Fatalf("file X-Studio-Version = %q, want 2", fresp.Header.Get("X-Studio-Version"))
		}
		fileBytes[f["path"].(string)] = fraw
	}

	// Publish a new version: manifest and file bytes follow HEAD.
	a.request(http.MethodPut, "/api/artifacts/"+docID+"/data?path=doc/tabs/main.json", map[string]any{"value": map[string]any{
		"version": 1, "id": "main", "name": "Main",
		"content": map[string]any{"type": "doc", "content": []any{
			map[string]any{"type": "paragraph", "content": []any{map[string]any{"type": "text", "text": "Updated v3 body text."}}},
		}},
	}}, http.StatusOK)
	resp, raw = publicDo(http.MethodGet, pullPath)
	var manifest2 map[string]any
	_ = json.Unmarshal(raw, &manifest2)
	if manifest2["version"].(map[string]any)["number"] != float64(3) {
		t.Fatalf("manifest version after publish = %v, want 3", manifest2["version"])
	}
	var newFileEntry map[string]any
	for _, item := range manifest2["files"].([]any) {
		f := item.(map[string]any)
		if f["path"] == "doc/tabs/main.json" {
			newFileEntry = f
		}
	}
	if newFileEntry == nil {
		t.Fatal("manifest v3 missing doc/tabs/main.json")
	}
	_, fraw := publicDo(http.MethodGet, strings.TrimPrefix(newFileEntry["url"].(string), origin))
	if sha256hex(fraw) != newFileEntry["sha256"].(string) || !strings.Contains(string(fraw), "Updated v3 body text.") {
		t.Fatalf("file bytes did not follow HEAD: %s", fraw)
	}

	// Archive is a valid zip whose entries match the manifest.
	resp, raw = publicDo(http.MethodGet, pullPath+"/archive")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET archive = %d", resp.StatusCode)
	}
	if ct := resp.Header.Get("Content-Type"); ct != "application/zip" {
		t.Fatalf("archive content-type = %q", ct)
	}
	if cd := resp.Header.Get("Content-Disposition"); !strings.Contains(cd, "Pull-Guide-v3.zip") {
		t.Fatalf("archive disposition = %q", cd)
	}
	if resp.Header.Get("X-Studio-Version") != "3" {
		t.Fatalf("archive X-Studio-Version = %q", resp.Header.Get("X-Studio-Version"))
	}
	zr, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
	if err != nil {
		t.Fatalf("archive is not a valid zip: %v", err)
	}
	zipEntries := map[string][]byte{}
	for _, zf := range zr.File {
		rc, err := zf.Open()
		if err != nil {
			t.Fatal(err)
		}
		data, _ := io.ReadAll(rc)
		_ = rc.Close()
		zipEntries[zf.Name] = data
	}
	for _, item := range manifest2["files"].([]any) {
		f := item.(map[string]any)
		data, ok := zipEntries[f["path"].(string)]
		if !ok {
			t.Fatalf("zip missing entry %s", f["path"])
		}
		if sha256hex(data) != f["sha256"].(string) {
			t.Fatalf("zip entry %s content mismatch", f["path"])
		}
	}
	if len(zipEntries) != len(manifest2["files"].([]any)) {
		t.Fatalf("zip entry count = %d, want %d", len(zipEntries), len(manifest2["files"].([]any)))
	}

	// Export md: 200 attachment with the document text.
	resp, raw = publicDo(http.MethodGet, pullPath+"/export/md")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET export/md = %d: %s", resp.StatusCode, raw)
	}
	if cd := resp.Header.Get("Content-Disposition"); !strings.HasPrefix(cd, "attachment") || !strings.Contains(cd, ".md") {
		t.Fatalf("export disposition = %q", cd)
	}
	if !strings.Contains(string(raw), "Updated v3 body text.") {
		t.Fatalf("export md missing doc text: %s", raw)
	}
	if resp.Header.Get("X-Studio-Version") != "3" {
		t.Fatalf("export X-Studio-Version = %q", resp.Header.Get("X-Studio-Version"))
	}

	// zip and unknown formats are rejected.
	for _, bad := range []string{"zip", "exe"} {
		resp, raw = publicDo(http.MethodGet, pullPath+"/export/"+bad)
		if resp.StatusCode != http.StatusBadRequest || !strings.Contains(string(raw), "invalid_request") {
			t.Fatalf("export/%s = %d %s, want 400 invalid_request", bad, resp.StatusCode, raw)
		}
	}

	// Kind confusion: view token on pull endpoints and agent token on view endpoints
	// return a body byte-identical to an unknown token.
	_, unknownBody := publicDo(http.MethodGet, "/api/share/definitely-unknown-token/pull")
	for _, path := range []string{
		"/api/share/" + viewToken + "/pull",
		"/api/share/" + viewToken + "/pull/archive",
		"/api/share/" + viewToken + "/pull/files/doc/tabs/main.json",
		"/api/share/" + viewToken + "/pull/export/md",
	} {
		resp, raw = publicDo(http.MethodGet, path)
		if resp.StatusCode != http.StatusNotFound || !bytes.Equal(raw, unknownBody) {
			t.Fatalf("view token on %s = (%d, %q), want (404, %q)", path, resp.StatusCode, raw, unknownBody)
		}
	}
	_, unknownViewBody := publicDo(http.MethodGet, "/api/share/definitely-unknown-token")
	for _, path := range []string{
		"/api/share/" + agentToken,
		"/api/share/" + agentToken + "/files",
		"/api/share/" + agentToken + "/file?path=doc/tabs/main.json",
		"/api/share/" + agentToken + "/data?path=doc/tabs/main.json",
	} {
		resp, raw = publicDo(http.MethodGet, path)
		if resp.StatusCode != http.StatusNotFound || !bytes.Equal(raw, unknownViewBody) {
			t.Fatalf("agent token on %s = (%d, %q), want (404, %q)", path, resp.StatusCode, raw, unknownViewBody)
		}
	}

	// Traversal rejection.
	resp, raw = publicDo(http.MethodGet, pullPath+"/files/..%2fx")
	if resp.StatusCode != http.StatusBadRequest || !strings.Contains(string(raw), "unsafe_path") {
		t.Fatalf("traversal = %d %s, want 400 unsafe_path", resp.StatusCode, raw)
	}

	// Revoked agent share 404s everywhere.
	agentShareID := agentShare["id"].(string)
	a.request(http.MethodDelete, "/api/artifacts/"+docID+"/shares/"+agentShareID, nil, http.StatusOK)
	for _, suffix := range []string{"", "/files/doc/tabs/main.json", "/archive", "/export/md"} {
		resp, _ = publicDo(http.MethodGet, pullPath+suffix)
		if resp.StatusCode != http.StatusNotFound {
			t.Fatalf("revoked pull%s = %d, want 404", suffix, resp.StatusCode)
		}
	}

	// POST to /pull unauthenticated is 401.
	resp, _ = publicDo(http.MethodPost, pullPath)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("POST pull unauthenticated = %d, want 401", resp.StatusCode)
	}
}
