package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"image"
	"image/png"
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
	"github.com/artifact-studio/studio/internal/browser"
	"github.com/gorilla/websocket"
)

type recordingBrowser struct {
	mu           sync.Mutex
	snapshotURLs []string
	pdfURLs      []string
}

func (b *recordingBrowser) Snapshot(_ context.Context, targetURL string, _, _ int, _ string) ([]byte, error) {
	b.mu.Lock()
	b.snapshotURLs = append(b.snapshotURLs, targetURL)
	b.mu.Unlock()
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 2, 2))); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func (b *recordingBrowser) PrintPDF(_ context.Context, targetURL string, _ bool) ([]byte, error) {
	b.mu.Lock()
	b.pdfURLs = append(b.pdfURLs, targetURL)
	b.mu.Unlock()
	return []byte("%PDF-1.7\n"), nil
}

func (b *recordingBrowser) CaptureFrames(context.Context, string, int, int, int, float64, string) ([]string, error) {
	return nil, nil
}

func (b *recordingBrowser) TasteExtract(context.Context, string) (browser.TasteProfile, error) {
	return browser.TasteProfile{}, nil
}

func TestHostAndOriginRuleTables(t *testing.T) {
	a := newTestAPI(t)
	pubOrigin := a.server.PublicOrigin()
	contentOrigin := a.server.ContentOrigin()
	pubHost := strings.TrimPrefix(pubOrigin, "http://")
	contentHost := strings.TrimPrefix(contentOrigin, "http://")

	// Mint a browser session cookie via POST /api/auth/session.
	sessReq, _ := http.NewRequest(http.MethodPost, a.http.URL+"/api/auth/session", strings.NewReader(`{"token":"`+a.token+`"}`))
	sessReq.Header.Set("Content-Type", "application/json")
	sessReq.Header.Set("Origin", pubOrigin)
	sessResp, err := a.http.Client().Do(sessReq)
	if err != nil {
		t.Fatal(err)
	}
	_ = sessResp.Body.Close()
	if sessResp.StatusCode != http.StatusOK {
		t.Fatalf("create session status = %d, want 200", sessResp.StatusCode)
	}
	var sessionCookie *http.Cookie
	for _, c := range sessResp.Cookies() {
		if c.Name == auth.CookieNameHTTP {
			sessionCookie = c
		}
	}
	if sessionCookie == nil || !sessionCookie.HttpOnly || sessionCookie.SameSite != http.SameSiteStrictMode || sessionCookie.Path != "/" {
		t.Fatalf("unexpected session cookie: %+v", sessionCookie)
	}

	page := a.create("page", "Origin Rules Page", "")

	// Host routing rule table
	hostCases := []struct {
		name       string
		method     string
		path       string
		host       string
		bearer     string
		wantStatus int
		wantCode   string
	}{
		{"healthz_public", http.MethodGet, "/healthz", pubHost, "", http.StatusOK, ""},
		{"healthz_content", http.MethodGet, "/healthz", contentHost, "", http.StatusOK, ""},
		{"healthz_unknown", http.MethodGet, "/healthz", "anything.test", "", http.StatusOK, ""},
		{"api_unknown_host", http.MethodGet, "/api/health", "evil.test:9999", a.token, http.StatusMisdirectedRequest, "misdirected_request"},
		{"api_content_host", http.MethodGet, "/api/health", contentHost, a.token, http.StatusNotFound, ""},
		{"ws_content_host", http.MethodGet, "/ws", contentHost, a.token, http.StatusNotFound, ""},
		{"mcp_content_host", http.MethodPost, "/mcp", contentHost, a.token, http.StatusNotFound, ""},
		{"files_removed_app_host", http.MethodGet, "/files/" + page.ID + "/index.html", pubHost, a.token, http.StatusNotFound, "not_found"},
		{"content_route_app_host", http.MethodGet, "/c/123.sig/" + page.ID + "/v1/index.html", pubHost, "", http.StatusNotFound, "not_found"},
		{"bridge_route_app_host", http.MethodGet, "/__studio/bridge.js", pubHost, "", http.StatusNotFound, "not_found"},
		{"api_no_auth", http.MethodGet, "/api/health", pubHost, "", http.StatusUnauthorized, "unauthorized"},
		{"mcp_no_auth", http.MethodPost, "/mcp", pubHost, "", http.StatusUnauthorized, "unauthorized"},
	}

	for _, tc := range hostCases {
		t.Run("host_"+tc.name, func(t *testing.T) {
			req, err := http.NewRequest(tc.method, a.http.URL+tc.path, nil)
			if err != nil {
				t.Fatal(err)
			}
			req.Host = tc.host
			if tc.bearer != "" {
				req.Header.Set("Authorization", "Bearer "+tc.bearer)
			}
			resp, err := a.http.Client().Do(req)
			if err != nil {
				t.Fatal(err)
			}
			bodyBytes, _ := io.ReadAll(resp.Body)
			_ = resp.Body.Close()
			if resp.StatusCode != tc.wantStatus {
				t.Fatalf("status = %d, want %d (body=%s)", resp.StatusCode, tc.wantStatus, bodyBytes)
			}
			if tc.wantStatus == http.StatusUnauthorized && !strings.EqualFold(resp.Header.Get("WWW-Authenticate"), "Bearer") {
				t.Fatalf("401 missing WWW-Authenticate: Bearer (got %q)", resp.Header.Get("WWW-Authenticate"))
			}
			if tc.wantCode != "" {
				var m map[string]any
				if err := json.Unmarshal(bodyBytes, &m); err != nil || m["code"] != tc.wantCode {
					t.Fatalf("code = %#v, want %q (body=%s)", m["code"], tc.wantCode, bodyBytes)
				}
			}
		})
	}

	// Origin & CSRF rule table
	originCases := []struct {
		name         string
		method       string
		path         string
		body         string
		useCookie    bool
		useBearer    bool
		origin       string
		secFetchSite string
		wantStatus   int
		wantCode     string
	}{
		{"bearer_no_origin", http.MethodGet, "/api/artifacts", "", false, true, "", "", http.StatusOK, ""},
		{"bearer_public_origin", http.MethodGet, "/api/artifacts", "", false, true, pubOrigin, "", http.StatusOK, ""},
		{"bearer_null_origin", http.MethodGet, "/api/artifacts", "", false, true, "null", "", http.StatusForbidden, "origin_forbidden"},
		{"bearer_evil_origin", http.MethodGet, "/api/artifacts", "", false, true, "http://evil.test", "", http.StatusForbidden, "origin_forbidden"},
		{"bearer_content_origin", http.MethodGet, "/api/artifacts", "", false, true, contentOrigin, "", http.StatusForbidden, "origin_forbidden"},
		{"cookie_get_no_origin", http.MethodGet, "/api/auth/whoami", "", true, false, "", "", http.StatusOK, ""},
		{"cookie_get_null_origin", http.MethodGet, "/api/auth/whoami", "", true, false, "null", "", http.StatusForbidden, "origin_forbidden"},
		{"cookie_put_no_origin", http.MethodPut, "/api/artifacts/" + page.ID + "/file?path=c.txt", `{"content":"x"}`, true, false, "", "", http.StatusForbidden, "origin_forbidden"},
		{"cookie_put_cross_site", http.MethodPut, "/api/artifacts/" + page.ID + "/file?path=c.txt", `{"content":"x"}`, true, false, pubOrigin, "cross-site", http.StatusForbidden, "origin_forbidden"},
		{"cookie_put_same_origin", http.MethodPut, "/api/artifacts/" + page.ID + "/file?path=c.txt", `{"content":"from-ui"}`, true, false, pubOrigin, "same-origin", http.StatusOK, ""},
		{"session_post_no_origin", http.MethodPost, "/api/auth/session", `{"token":"` + a.token + `"}`, false, false, "", "", http.StatusForbidden, "origin_forbidden"},
		{"session_post_evil_origin", http.MethodPost, "/api/auth/session", `{"token":"` + a.token + `"}`, false, false, "http://evil.test", "", http.StatusForbidden, "origin_forbidden"},
		{"session_post_bad_token", http.MethodPost, "/api/auth/session", `{"token":"ast_invalid"}`, false, false, pubOrigin, "same-origin", http.StatusUnauthorized, "unauthorized"},
	}

	for _, tc := range originCases {
		t.Run("origin_"+tc.name, func(t *testing.T) {
			var body io.Reader
			if tc.body != "" {
				body = strings.NewReader(tc.body)
			}
			req, err := http.NewRequest(tc.method, a.http.URL+tc.path, body)
			if err != nil {
				t.Fatal(err)
			}
			if tc.body != "" {
				req.Header.Set("Content-Type", "application/json")
			}
			if tc.useBearer {
				req.Header.Set("Authorization", "Bearer "+a.token)
			}
			if tc.useCookie {
				req.AddCookie(sessionCookie)
			}
			if tc.origin != "" {
				req.Header.Set("Origin", tc.origin)
			}
			if tc.secFetchSite != "" {
				req.Header.Set("Sec-Fetch-Site", tc.secFetchSite)
			}
			resp, err := a.http.Client().Do(req)
			if err != nil {
				t.Fatal(err)
			}
			data, _ := io.ReadAll(resp.Body)
			_ = resp.Body.Close()
			if resp.StatusCode != tc.wantStatus {
				t.Fatalf("status = %d, want %d (body=%s)", resp.StatusCode, tc.wantStatus, data)
			}
			if tc.wantCode != "" {
				var m map[string]any
				if err := json.Unmarshal(data, &m); err != nil || m["code"] != tc.wantCode {
					t.Fatalf("code = %#v, want %q (body=%s)", m["code"], tc.wantCode, data)
				}
			}
		})
	}

	// Verify cookie write attribution recorded actor=user, token_name=local, agent_label=workbench.
	ver, err := a.server.store.LoadVersionMeta(context.Background(), page.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	if ver.Actor != auth.ActorUser || ver.TokenName != "local" || ver.AgentLabel != "workbench" {
		t.Fatalf("cookie write version attribution = %+v, want user/local/workbench", ver)
	}

	// WebSocket auth & origin table
	wsURL := "ws" + strings.TrimPrefix(a.http.URL, "http") + "/ws"
	wsCases := []struct {
		name       string
		headers    http.Header
		wantStatus int
	}{
		{"no_creds", http.Header{}, http.StatusUnauthorized},
		{"bearer_no_origin", http.Header{"Authorization": {"Bearer " + a.token}}, http.StatusSwitchingProtocols},
		{"bearer_public_origin", http.Header{"Authorization": {"Bearer " + a.token}, "Origin": {pubOrigin}}, http.StatusSwitchingProtocols},
		{"bearer_foreign_origin", http.Header{"Authorization": {"Bearer " + a.token}, "Origin": {"http://evil.test"}}, http.StatusForbidden},
		{"bearer_null_origin", http.Header{"Authorization": {"Bearer " + a.token}, "Origin": {"null"}}, http.StatusForbidden},
		{"cookie_public_origin", http.Header{"Cookie": {sessionCookie.String()}, "Origin": {pubOrigin}}, http.StatusSwitchingProtocols},
		{"cookie_no_origin", http.Header{"Cookie": {sessionCookie.String()}}, http.StatusForbidden},
		{"cookie_foreign_origin", http.Header{"Cookie": {sessionCookie.String()}, "Origin": {"http://evil.test"}}, http.StatusForbidden},
	}
	for _, tc := range wsCases {
		t.Run("ws_"+tc.name, func(t *testing.T) {
			conn, resp, err := websocket.DefaultDialer.Dial(wsURL, tc.headers)
			if conn != nil {
				_ = conn.Close()
			}
			gotStatus := 0
			if resp != nil {
				gotStatus = resp.StatusCode
				_ = resp.Body.Close()
			}
			if tc.wantStatus == http.StatusSwitchingProtocols {
				if err != nil {
					t.Fatalf("expected WS upgrade, got err=%v status=%d", err, gotStatus)
				}
			} else if gotStatus != tc.wantStatus {
				t.Fatalf("ws status = %d (err=%v), want %d", gotStatus, err, tc.wantStatus)
			}
		})
	}
}

func TestNamedTokenRolesAttributionAndURLEncodedRevoke(t *testing.T) {
	a := newTestAPI(t)

	created := a.request(http.MethodPost, "/api/tokens", map[string]any{"name": "mac/claude-code", "role": "agent"}, http.StatusCreated)
	agentToken, _ := created["token"].(string)
	if !strings.HasPrefix(agentToken, "ast_") {
		t.Fatalf("unexpected token: %#v", created)
	}

	// Agent role cannot access /api/tokens.
	req, _ := http.NewRequest(http.MethodGet, a.http.URL+"/api/tokens", nil)
	req.Header.Set("Authorization", "Bearer "+agentToken)
	resp, err := a.http.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("agent GET /api/tokens status = %d, want 403", resp.StatusCode)
	}

	// Agent creates artifact with X-Studio-Agent header -> created_by + version attribution.
	createReq, _ := http.NewRequest(http.MethodPost, a.http.URL+"/api/artifacts", strings.NewReader(`{"type":"page","title":"Agent Owned"}`))
	createReq.Header.Set("Content-Type", "application/json")
	createReq.Header.Set("Authorization", "Bearer "+agentToken)
	createReq.Header.Set("X-Studio-Agent", "claude-code 9.9")
	createResp, err := a.http.Client().Do(createReq)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(createResp.Body)
	_ = createResp.Body.Close()
	if createResp.StatusCode != http.StatusCreated {
		t.Fatalf("agent create status = %d: %s", createResp.StatusCode, body)
	}
	var payload map[string]any
	_ = json.Unmarshal(body, &payload)
	art := decodeArtifact(t, payload["artifact"])
	if art.CreatedBy != "mac/claude-code" {
		t.Fatalf("artifact createdBy = %q, want mac/claude-code", art.CreatedBy)
	}
	ver, err := a.server.store.LoadVersionMeta(context.Background(), art.ID, 1)
	if err != nil {
		t.Fatal(err)
	}
	if ver.Actor != "agent" || ver.TokenName != "mac/claude-code" || ver.AgentLabel != "claude-code 9.9" {
		t.Fatalf("version attribution = %+v", ver)
	}

	// Revoke via URL-encoded slash in path.
	a.request(http.MethodDelete, "/api/tokens/"+url.PathEscape("mac/claude-code"), nil, http.StatusOK)

	// Revoked token gets 401.
	revokedReq, _ := http.NewRequest(http.MethodGet, a.http.URL+"/api/artifacts", nil)
	revokedReq.Header.Set("Authorization", "Bearer "+agentToken)
	revokedResp, err := a.http.Client().Do(revokedReq)
	if err != nil {
		t.Fatal(err)
	}
	_ = revokedResp.Body.Close()
	if revokedResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("revoked token status = %d, want 401", revokedResp.StatusCode)
	}
}

func TestContentRouterBridgeInjectionAndHistoricalVersions(t *testing.T) {
	a := newTestAPI(t)
	page := a.create("page", "Bridge Test", "")

	// Write v2 with distinct HTML, and overwrite work tree to prove content router reads blobs, not disk.
	v1Bytes, _, err := a.server.versioning.ReadFile(context.Background(), page.ID, 1, "index.html")
	if err != nil {
		t.Fatal(err)
	}
	v2HTML := "<!doctype html><html><head lang=\"en\"><meta charset=\"utf-8\"></head><body><h1>v2</h1></body></html>"
	a.request(http.MethodPut, "/api/artifacts/"+page.ID+"/file?path=index.html", map[string]any{"content": v2HTML}, http.StatusOK)
	// Also write an HTML fragment with no <head> tag and a JS file.
	a.request(http.MethodPut, "/api/artifacts/"+page.ID+"/file?path=nohead.html", map[string]any{"content": "<div>no head</div>"}, http.StatusOK)
	a.request(http.MethodPut, "/api/artifacts/"+page.ID+"/file?path=app.js", map[string]any{"content": "console.log(1);"}, http.StatusOK)

	// Corrupt the work-tree index.html to prove content router serves from blobs!
	if err := os.WriteFile(filepath.Join(a.workDir(page.ID), "index.html"), []byte("CORRUPTED DISK"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Fetch content URL for v2 and v1.
	cuV2 := a.request(http.MethodGet, "/api/artifacts/"+page.ID+"/content-url?version=2", nil, http.StatusOK)
	baseV2 := cuV2["baseUrl"].(string)
	cuV1 := a.request(http.MethodGet, "/api/artifacts/"+page.ID+"/content-url?version=1", nil, http.StatusOK)
	baseV1 := cuV1["baseUrl"].(string)
	cuHead := a.request(http.MethodGet, "/api/artifacts/"+page.ID+"/content-url", nil, http.StatusOK)
	baseHead := cuHead["baseUrl"].(string)

	// Historical v1 served verbatim from blobs.
	respV1, err := a.http.Client().Get(baseV1 + "index.html")
	if err != nil {
		t.Fatal(err)
	}
	gotV1, _ := io.ReadAll(respV1.Body)
	_ = respV1.Body.Close()
	if respV1.StatusCode != http.StatusOK || !bytes.Equal(gotV1, v1Bytes) {
		t.Fatalf("v1 content mismatch: status=%d", respV1.StatusCode)
	}

	// Bridge injection on v2 HTML preserves stored bytes and injects right after <head ...>.
	respBridge, err := a.http.Client().Get(baseV2 + "index.html?studio_bridge=1")
	if err != nil {
		t.Fatal(err)
	}
	gotBridge, _ := io.ReadAll(respBridge.Body)
	_ = respBridge.Body.Close()
	if respBridge.StatusCode != http.StatusOK {
		t.Fatalf("bridge status = %d", respBridge.StatusCode)
	}
	wantInjected := `<head lang="en"><script src="/__studio/bridge.js" data-parent-origin="` + a.server.PublicOrigin() + `"></script>`
	if !strings.Contains(string(gotBridge), wantInjected) {
		t.Fatalf("bridge tag not injected after <head>: %s", gotBridge)
	}
	// Verify security headers on content response.
	csp := respBridge.Header.Get("Content-Security-Policy")
	if !strings.Contains(csp, "sandbox allow-scripts") || strings.Contains(csp, "allow-same-origin") || !strings.Contains(csp, "frame-ancestors "+a.server.PublicOrigin()) {
		t.Fatalf("unexpected content CSP: %q", csp)
	}
	if respBridge.Header.Get("X-Content-Type-Options") != "nosniff" || respBridge.Header.Get("Referrer-Policy") != "no-referrer" {
		t.Fatalf("missing security headers: nosniff=%q referrer=%q", respBridge.Header.Get("X-Content-Type-Options"), respBridge.Header.Get("Referrer-Policy"))
	}
	if respBridge.Header.Get("Set-Cookie") != "" {
		t.Fatalf("content router unexpectedly set cookie")
	}

	// Without studio_bridge=1, stored bytes are untouched.
	respRaw, err := a.http.Client().Get(baseV2 + "index.html")
	if err != nil {
		t.Fatal(err)
	}
	gotRaw, _ := io.ReadAll(respRaw.Body)
	_ = respRaw.Body.Close()
	if string(gotRaw) != v2HTML {
		t.Fatalf("raw HTML modified: got %q, want %q", gotRaw, v2HTML)
	}

	// No-<head> HTML gets bridge prepended at start.
	respNoHead, err := a.http.Client().Get(baseHead + "nohead.html?studio_bridge=1")
	if err != nil {
		t.Fatal(err)
	}
	gotNoHead, _ := io.ReadAll(respNoHead.Body)
	_ = respNoHead.Body.Close()
	if !strings.HasPrefix(string(gotNoHead), `<script src="/__studio/bridge.js"`) {
		t.Fatalf("no-head HTML did not prepend bridge script: %s", gotNoHead)
	}

	// Non-HTML file is NOT injected even with ?studio_bridge=1.
	respJS, err := a.http.Client().Get(baseHead + "app.js?studio_bridge=1")
	if err != nil {
		t.Fatal(err)
	}
	gotJS, _ := io.ReadAll(respJS.Body)
	_ = respJS.Body.Close()
	if string(gotJS) != "console.log(1);" {
		t.Fatalf("JS file unexpectedly modified by bridge param: %q", gotJS)
	}

	// /__studio/bridge.js served with javascript content type.
	respBridgeJS, err := a.http.Client().Get(a.server.ContentOrigin() + "/__studio/bridge.js")
	if err != nil {
		t.Fatal(err)
	}
	gotBridgeJS, _ := io.ReadAll(respBridgeJS.Body)
	_ = respBridgeJS.Body.Close()
	if respBridgeJS.StatusCode != http.StatusOK || !strings.Contains(respBridgeJS.Header.Get("Content-Type"), "javascript") {
		t.Fatalf("bridge.js response status=%d ct=%q", respBridgeJS.StatusCode, respBridgeJS.Header.Get("Content-Type"))
	}
	if !strings.Contains(string(gotBridgeJS), "studio:time") || !strings.Contains(string(gotBridgeJS), "studio:goto") || !strings.Contains(string(gotBridgeJS), "event.origin !== parentOrigin") {
		t.Fatalf("bridge.js missing expected handlers/checks")
	}
}

func TestInternalRenderListenerUsedForSnapshotAndExport(t *testing.T) {
	rec := &recordingBrowser{}
	a := newTestAPIWithConfig(t, Config{HomeDir: t.TempDir(), Addr: "127.0.0.1:0", Browser: rec})
	design := a.create("design", "Render Listener Design", "")

	a.request(http.MethodPost, "/api/artifacts/"+design.ID+"/snapshot", map[string]any{"width": 320, "height": 200}, http.StatusOK)
	a.request(http.MethodPost, "/api/artifacts/"+design.ID+"/export", map[string]any{"format": "pdf"}, http.StatusOK)

	rec.mu.Lock()
	snapURLs := append([]string(nil), rec.snapshotURLs...)
	pdfURLs := append([]string(nil), rec.pdfURLs...)
	rec.mu.Unlock()

	if len(snapURLs) != 1 || len(pdfURLs) != 1 {
		t.Fatalf("recorded urls snap=%v pdf=%v", snapURLs, pdfURLs)
	}
	for _, rawURL := range []string{snapURLs[0], pdfURLs[0]} {
		u, err := url.Parse(rawURL)
		if err != nil {
			t.Fatal(err)
		}
		if u.Hostname() != "127.0.0.1" || u.Host == strings.TrimPrefix(a.http.URL, "http://") {
			t.Fatalf("render URL %q did not target isolated 127.0.0.1 internal render listener (main=%s)", rawURL, a.http.URL)
		}
		if !strings.HasPrefix(u.Path, "/c/") || strings.Contains(rawURL, "studio_bridge=") {
			t.Fatalf("unexpected render URL %q", rawURL)
		}
		// Signed render URL is actually served by the internal render listener.
		resp, err := http.Get(rawURL)
		if err != nil {
			t.Fatalf("GET render URL %q: %v", rawURL, err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("GET render URL %q status = %d, want 200", rawURL, resp.StatusCode)
		}
		// Internal render listener does NOT expose /api/health.
		apiResp, err := http.Get("http://" + u.Host + "/api/health")
		if err != nil {
			t.Fatal(err)
		}
		_ = apiResp.Body.Close()
		if apiResp.StatusCode != http.StatusNotFound {
			t.Fatalf("internal render listener /api/health status = %d, want 404", apiResp.StatusCode)
		}
	}
}

func TestRemoteModeValidationHostRoutingAndSecureCookie(t *testing.T) {
	if _, err := New(Config{HomeDir: t.TempDir(), Addr: "127.0.0.1:0", Mode: ModeRemote}); err == nil || !strings.Contains(strings.ToLower(err.Error()), "public-url") {
		t.Fatalf("missing public-url err = %v, want error mentioning public-url", err)
	}
	if _, err := New(Config{
		HomeDir:    t.TempDir(),
		Addr:       "127.0.0.1:0",
		Mode:       ModeRemote,
		PublicURL:  "https://as.test",
		ContentURL: "https://as.test",
	}); err == nil || !strings.Contains(strings.ToLower(err.Error()), "content") {
		t.Fatalf("identical origins err = %v, want error mentioning content", err)
	}

	home := t.TempDir()
	srv, err := New(Config{
		HomeDir:    home,
		Addr:       "127.0.0.1:0",
		Mode:       ModeRemote,
		PublicURL:  "https://as.test",
		ContentURL: "https://content.as.test",
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = srv.Close() })
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)

	tokBytes, err := os.ReadFile(filepath.Join(home, "token"))
	if err != nil {
		t.Fatal(err)
	}
	tok := strings.TrimSpace(string(tokBytes))

	// Raw address refused with 421.
	req, _ := http.NewRequest(http.MethodGet, ts.URL+"/api/health", nil)
	req.Header.Set("Authorization", "Bearer "+tok)
	resp, err := ts.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusMisdirectedRequest {
		t.Fatalf("remote raw addr status = %d, want 421", resp.StatusCode)
	}

	// Login link + exchange issues __Host-as_session; Secure cookie and preserves query string.
	linkReq, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/auth/login-links", strings.NewReader(`{"next":"/a/demo?panel=history"}`))
	linkReq.Host = "as.test"
	linkReq.Header.Set("Content-Type", "application/json")
	linkReq.Header.Set("Authorization", "Bearer "+tok)
	linkResp, err := ts.Client().Do(linkReq)
	if err != nil {
		t.Fatal(err)
	}
	var linkPayload struct {
		URL string `json:"url"`
	}
	_ = json.NewDecoder(linkResp.Body).Decode(&linkPayload)
	_ = linkResp.Body.Close()
	if linkResp.StatusCode != http.StatusCreated || !strings.HasPrefix(linkPayload.URL, "https://as.test/auth/login?") {
		t.Fatalf("remote login-links status=%d url=%q", linkResp.StatusCode, linkPayload.URL)
	}

	noRedirect := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	loginPath := strings.TrimPrefix(linkPayload.URL, "https://as.test")
	loginReq, _ := http.NewRequest(http.MethodGet, ts.URL+loginPath, nil)
	loginReq.Host = "as.test"
	loginResp, err := noRedirect.Do(loginReq)
	if err != nil {
		t.Fatal(err)
	}
	_ = loginResp.Body.Close()
	if loginResp.StatusCode != http.StatusSeeOther || loginResp.Header.Get("Location") != "/a/demo?panel=history" {
		t.Fatalf("remote login status=%d location=%q", loginResp.StatusCode, loginResp.Header.Get("Location"))
	}
	var hostCookie *http.Cookie
	for _, c := range loginResp.Cookies() {
		if c.Name == auth.CookieNameHTTPS {
			hostCookie = c
		}
	}
	if hostCookie == nil || !hostCookie.Secure || !hostCookie.HttpOnly || hostCookie.SameSite != http.SameSiteStrictMode || hostCookie.Path != "/" {
		t.Fatalf("expected __Host-as_session Secure cookie, got %+v", loginResp.Cookies())
	}
}

func TestLoginLinkSingleUseAndExpiryOverHTTP(t *testing.T) {
	now := time.Date(2026, 12, 6, 16, 0, 0, 0, time.UTC)
	var mu sync.Mutex
	clock := func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		return now
	}
	a := newTestAPIWithConfig(t, Config{HomeDir: t.TempDir(), Addr: "127.0.0.1:0", Now: clock})
	noRedirect := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

	// Single-use login link with hostile next falls back to /.
	link := a.request(http.MethodPost, "/api/auth/login-links", map[string]any{"next": "//evil.test/steal"}, http.StatusCreated)
	loginURL := link["url"].(string)

	resp1, err := noRedirect.Get(loginURL)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp1.Body.Close()
	if resp1.StatusCode != http.StatusSeeOther || resp1.Header.Get("Location") != "/" {
		t.Fatalf("first login status=%d location=%q, want 303 /", resp1.StatusCode, resp1.Header.Get("Location"))
	}

	// Replay returns 400.
	resp2, err := noRedirect.Get(loginURL)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp2.Body.Close()
	if resp2.StatusCode != http.StatusBadRequest {
		t.Fatalf("replay login status=%d, want 400", resp2.StatusCode)
	}

	// Expired login link returns 400.
	link2 := a.request(http.MethodPost, "/api/auth/login-links", map[string]any{"next": "/a/abc?panel=history"}, http.StatusCreated)
	mu.Lock()
	now = now.Add(auth.LoginCodeTTL + time.Second)
	mu.Unlock()
	resp3, err := noRedirect.Get(link2["url"].(string))
	if err != nil {
		t.Fatal(err)
	}
	_ = resp3.Body.Close()
	if resp3.StatusCode != http.StatusBadRequest {
		t.Fatalf("expired login status=%d, want 400", resp3.StatusCode)
	}
}
