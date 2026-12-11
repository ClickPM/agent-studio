package daemon

import (
	"bytes"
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
)

func fetchContentURL(t *testing.T, ts *httptest.Server, rawContentURL string) (*http.Response, []byte) {
	t.Helper()
	parsed, err := url.Parse(rawContentURL)
	if err != nil {
		t.Fatalf("parse content url %q: %v", rawContentURL, err)
	}
	req, err := http.NewRequest(http.MethodGet, ts.URL+parsed.RequestURI(), nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Host = parsed.Host
	resp, err := ts.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	return resp, body
}

func TestPlayManifestDiscoveryDesignAndPage(t *testing.T) {
	a := newTestAPI(t)

	// 1. Design multi-artboard discovery (including project/-relative and root-relative paths,
	// doc dimension fallback, version query ?v=, and unsafe path rejection in canvas.json).
	design := a.create("design", "Mobile App Flow", "")
	a.request(http.MethodPut, "/api/artifacts/"+design.ID+"/file?path=project/s1.dc.html", map[string]any{
		"content": "<!doctype html><html><head><title>Login</title></head><body><x-dc>S1</x-dc></body></html>",
	}, http.StatusOK)
	a.request(http.MethodPut, "/api/artifacts/"+design.ID+"/file?path=project/s2.dc.html", map[string]any{
		"content": "<!doctype html><html><head><title>Checkout</title></head><body><x-dc>S2</x-dc></body></html>",
	}, http.StatusOK)
	canvasJSON := `{
  "version": 1,
  "name": "Mobile Flow",
  "width": 390,
  "height": 844,
  "artboards": [
    {"id": "S1", "title": "首页登录", "file": "s1.dc.html", "width": 375, "height": 812},
    {"id": "S2", "name": "确认订单", "file": "project/s2.dc.html"},
    {"id": "evil", "name": "Traversal", "file": "../../etc/passwd"},
    {"id": "hidden-one", "name": "Hidden", "file": "home.dc.html", "hidden": true}
  ]
}`
	canvasResp := a.request(http.MethodPut, "/api/artifacts/"+design.ID+"/file?path=project/canvas.json", map[string]any{
		"content": canvasJSON,
	}, http.StatusOK)
	latestDesignVersion := int(canvasResp["version"].(float64))

	designManifest := a.request(http.MethodGet, "/api/artifacts/"+design.ID+"/play-manifest", nil, http.StatusOK)
	if designManifest["artifactId"] != design.ID || designManifest["type"] != "design" || designManifest["title"] != "Mobile App Flow" {
		t.Fatalf("unexpected design play-manifest header: %#v", designManifest)
	}
	if int(designManifest["version"].(float64)) != latestDesignVersion {
		t.Fatalf("version = %v, want %d", designManifest["version"], latestDesignVersion)
	}
	if designManifest["defaultScreen"] != "S1" {
		t.Fatalf("defaultScreen = %v, want S1", designManifest["defaultScreen"])
	}
	designScreens := designManifest["screens"].([]any)
	if len(designScreens) != 2 {
		t.Fatalf("design screens len = %d, want 2 (traversal & hidden excluded): %#v", len(designScreens), designScreens)
	}
	s1 := designScreens[0].(map[string]any)
	if s1["id"] != "S1" || s1["title"] != "首页登录" || s1["path"] != "project/s1.dc.html" ||
		int(s1["width"].(float64)) != 375 || int(s1["height"].(float64)) != 812 {
		t.Fatalf("unexpected S1: %#v", s1)
	}
	s1URL := s1["contentUrl"].(string)
	if !strings.HasPrefix(s1URL, a.server.ContentOrigin()+"/c/") || !strings.HasSuffix(s1URL, "/project/s1.dc.html?play=1") {
		t.Fatalf("unexpected S1 contentUrl = %q", s1URL)
	}
	s2 := designScreens[1].(map[string]any)
	if s2["id"] != "S2" || s2["title"] != "确认订单" || s2["path"] != "project/s2.dc.html" ||
		int(s2["width"].(float64)) != 390 || int(s2["height"].(float64)) != 844 {
		t.Fatalf("unexpected S2 (doc dimension fallback): %#v", s2)
	}

	// Querying ?v=1 returns the original v1 scaffold artboard.
	designV1 := a.request(http.MethodGet, "/api/artifacts/"+design.ID+"/play-manifest?v=1", nil, http.StatusOK)
	if int(designV1["version"].(float64)) != 1 {
		t.Fatalf("v1 play-manifest version = %v, want 1", designV1["version"])
	}
	v1Screens := designV1["screens"].([]any)
	if len(v1Screens) != 1 || v1Screens[0].(map[string]any)["id"] != "home" {
		t.Fatalf("unexpected v1 screens: %#v", v1Screens)
	}
	// Invalid version rejected with 400; nonexistent version returns 404.
	a.request(http.MethodGet, "/api/artifacts/"+design.ID+"/play-manifest?v=0", nil, http.StatusBadRequest)
	a.request(http.MethodGet, "/api/artifacts/"+design.ID+"/play-manifest?v=999", nil, http.StatusNotFound)

	// 2. Page with screens/*.html auto-scan: natural order, <title>, inline width inference, default 375.
	multiPage := a.create("page", "Multi Screen Proto", "")
	a.request(http.MethodPut, "/api/artifacts/"+multiPage.ID+"/file?path=screens/S10.html", map[string]any{
		"content": `<!doctype html><html><head><title>第十屏</title></head><body><div>Plain</div></body></html>`,
	}, http.StatusOK)
	a.request(http.MethodPut, "/api/artifacts/"+multiPage.ID+"/file?path=screens/S1.html", map[string]any{
		"content": `<!doctype html><html><head><title>国际舱位 · 限时立减</title><style>body.top #xstage{width:390px;height:844px}</style></head><body><div id="xstage">S1</div></body></html>`,
	}, http.StatusOK)
	a.request(http.MethodPut, "/api/artifacts/"+multiPage.ID+"/file?path=screens/S2.html", map[string]any{
		"content": `<!doctype html><html><head><title>支付确认</title></head><body><div style="width:414px">S2</div></body></html>`,
	}, http.StatusOK)

	multiManifest := a.request(http.MethodGet, "/api/artifacts/"+multiPage.ID+"/play-manifest", nil, http.StatusOK)
	if multiManifest["defaultScreen"] != "S1" {
		t.Fatalf("multiPage defaultScreen = %v, want S1", multiManifest["defaultScreen"])
	}
	multiScreens := multiManifest["screens"].([]any)
	if len(multiScreens) != 3 {
		t.Fatalf("multiPage screens len = %d, want 3", len(multiScreens))
	}
	gotIDs := []string{
		multiScreens[0].(map[string]any)["id"].(string),
		multiScreens[1].(map[string]any)["id"].(string),
		multiScreens[2].(map[string]any)["id"].(string),
	}
	if strings.Join(gotIDs, ",") != "S1,S2,S10" {
		t.Fatalf("natural sort order = %v, want [S1 S2 S10]", gotIDs)
	}
	ms0 := multiScreens[0].(map[string]any)
	ms1 := multiScreens[1].(map[string]any)
	ms2 := multiScreens[2].(map[string]any)
	if ms0["title"] != "国际舱位 · 限时立减" || int(ms0["width"].(float64)) != 390 || int(ms0["height"].(float64)) != 844 {
		t.Fatalf("unexpected S1 screen: %#v", ms0)
	}
	if ms1["title"] != "支付确认" || int(ms1["width"].(float64)) != 414 || int(ms1["height"].(float64)) != 812 {
		t.Fatalf("unexpected S2 screen: %#v", ms1)
	}
	if ms2["title"] != "第十屏" || int(ms2["width"].(float64)) != 375 || int(ms2["height"].(float64)) != 812 {
		t.Fatalf("unexpected S10 screen (default 375): %#v", ms2)
	}

	// Explicit play.screens in .artifact.json takes priority and rejects traversal paths.
	a.request(http.MethodPut, "/api/artifacts/"+multiPage.ID+"/file?path=.artifact.json", map[string]any{
		"content": `{
  "version": 1,
  "type": "page",
  "capabilities": ["dom", "javascript"],
  "play": {
    "defaultScreen": "custom-2",
    "screens": [
      {"id": "bad", "path": "../secret.html"},
      {"id": "custom-1", "title": "自定义首屏", "path": "screens/S1.html", "width": 360, "height": 800},
      {"id": "custom-2", "title": "自定义次屏", "path": "screens/S2.html"}
    ]
  }
}`,
	}, http.StatusOK)
	explicitManifest := a.request(http.MethodGet, "/api/artifacts/"+multiPage.ID+"/play-manifest", nil, http.StatusOK)
	if explicitManifest["defaultScreen"] != "custom-2" {
		t.Fatalf("explicit defaultScreen = %v, want custom-2", explicitManifest["defaultScreen"])
	}
	explicitScreens := explicitManifest["screens"].([]any)
	if len(explicitScreens) != 2 {
		t.Fatalf("explicit screens len = %d, want 2: %#v", len(explicitScreens), explicitScreens)
	}
	if explicitScreens[0].(map[string]any)["id"] != "custom-1" || int(explicitScreens[0].(map[string]any)["width"].(float64)) != 360 {
		t.Fatalf("unexpected custom-1: %#v", explicitScreens[0])
	}

	// 3. Page with only index.html (no screens/ directory) falls back to single screen index.html.
	singlePage := a.create("page", "Single Page App", "")
	singleManifest := a.request(http.MethodGet, "/api/artifacts/"+singlePage.ID+"/play-manifest", nil, http.StatusOK)
	if singleManifest["defaultScreen"] != "index" {
		t.Fatalf("singlePage defaultScreen = %v, want index", singleManifest["defaultScreen"])
	}
	singleScreens := singleManifest["screens"].([]any)
	if len(singleScreens) != 1 {
		t.Fatalf("singlePage screens len = %d, want 1", len(singleScreens))
	}
	if singleScreens[0].(map[string]any)["path"] != "index.html" {
		t.Fatalf("singlePage screen path = %v, want index.html", singleScreens[0].(map[string]any)["path"])
	}

	// 4. Unsupported artifact type returns 400 unsupported_type.
	doc := a.create("docs", "Not Playable", "")
	errBody := a.request(http.MethodGet, "/api/artifacts/"+doc.ID+"/play-manifest", nil, http.StatusBadRequest)
	if errBody["code"] != "unsupported_type" {
		t.Fatalf("unsupported type code = %v, want unsupported_type", errBody["code"])
	}
}

func TestSharedPlayEndpointsSecurityAndPWA(t *testing.T) {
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
	bearer := strings.TrimSpace(string(tokenBytes))

	authedJSON := func(method, target string, body any, want int) map[string]any {
		t.Helper()
		var rdr io.Reader
		if body != nil {
			b, _ := json.Marshal(body)
			rdr = bytes.NewReader(b)
		}
		req, _ := http.NewRequest(method, ts.URL+target, rdr)
		req.Header.Set("Authorization", "Bearer "+bearer)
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
			t.Fatalf("%s %s = %d (want %d): %s", method, target, resp.StatusCode, want, raw)
		}
		var out map[string]any
		_ = json.Unmarshal(raw, &out)
		return out
	}

	publicDo := func(method, target string) (*http.Response, []byte) {
		t.Helper()
		req, _ := http.NewRequest(method, ts.URL+target, nil)
		resp, err := ts.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		raw, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		return resp, raw
	}

	// Title includes "$" and HTML special characters to ensure literal & escaped injection.
	pageTitle := `Promo $100 <Mobile>`
	pageID := authedJSON(http.MethodPost, "/api/artifacts", map[string]any{"type": "page", "title": pageTitle}, http.StatusCreated)["artifact"].(map[string]any)["id"].(string)
	authedJSON(http.MethodPut, "/api/artifacts/"+pageID+"/file?path=screens/S1.html", map[string]any{
		"content": `<!doctype html><html><head><title>Screen 1</title></head><body><div class="ios-bar">9:41</div><div id="xstage">Hello Play</div></body></html>`,
	}, http.StatusOK)

	viewShare := authedJSON(http.MethodPost, "/api/artifacts/"+pageID+"/shares", map[string]any{"label": "perm"}, http.StatusCreated)
	viewTok := extractShareToken(t, viewShare["url"].(string), srv.PublicOrigin())

	expShare := authedJSON(http.MethodPost, "/api/artifacts/"+pageID+"/shares", map[string]any{"label": "exp", "expiresInHours": 1}, http.StatusCreated)
	expTok := extractShareToken(t, expShare["url"].(string), srv.PublicOrigin())

	revShare := authedJSON(http.MethodPost, "/api/artifacts/"+pageID+"/shares", map[string]any{"label": "rev"}, http.StatusCreated)
	revShareID := revShare["share"].(map[string]any)["id"].(string)
	revTok := extractShareToken(t, revShare["url"].(string), srv.PublicOrigin())

	agentShare := authedJSON(http.MethodPost, "/api/artifacts/"+pageID+"/shares", map[string]any{"kind": "agent"}, http.StatusCreated)
	agentURL := agentShare["url"].(string)
	agentTok := strings.TrimSuffix(strings.TrimPrefix(agentURL, strings.TrimRight(srv.PublicOrigin(), "/")+"/api/share/"), "/pull")

	// 1. Valid view token: GET /api/share/{token}/play-manifest
	resp, raw := publicDo(http.MethodGet, "/api/share/"+viewTok+"/play-manifest?v=1")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET shared play-manifest = %d: %s", resp.StatusCode, raw)
	}
	if resp.Header.Get("Cache-Control") != "no-store" || resp.Header.Get("Referrer-Policy") != "no-referrer" || resp.Header.Get("X-Robots-Tag") != "noindex" {
		t.Fatalf("missing security headers on play-manifest: %+v", resp.Header)
	}
	if len(resp.Cookies()) != 0 {
		t.Fatalf("play-manifest set cookies: %+v", resp.Cookies())
	}
	var pm playManifestResponse
	if err := json.Unmarshal(raw, &pm); err != nil {
		t.Fatal(err)
	}
	// Ignores ?v=1 and serves HEAD (v2).
	if pm.Version != 2 || len(pm.Screens) != 1 || pm.Screens[0].ID != "S1" {
		t.Fatalf("unexpected shared play-manifest: %+v", pm)
	}
	if !strings.HasPrefix(pm.Screens[0].ContentURL, srv.ContentOrigin()+"/c/") {
		t.Fatalf("contentUrl must target isolated content origin: %q", pm.Screens[0].ContentURL)
	}
	// Signed contentUrl serves injected HTML from content origin with strict CSP.
	cResp, cBody := fetchContentURL(t, ts, pm.Screens[0].ContentURL)
	if cResp.StatusCode != http.StatusOK || !strings.Contains(string(cBody), "data-studio-play") {
		t.Fatalf("contentUrl fetch status=%d body=%s", cResp.StatusCode, cBody)
	}

	// 2. Valid view token: GET /s/{token}/manifest.webmanifest
	mResp, mRaw := publicDo(http.MethodGet, "/s/"+viewTok+"/manifest.webmanifest")
	if mResp.StatusCode != http.StatusOK {
		t.Fatalf("GET manifest.webmanifest = %d: %s", mResp.StatusCode, mRaw)
	}
	if !strings.HasPrefix(mResp.Header.Get("Content-Type"), "application/manifest+json") {
		t.Fatalf("manifest Content-Type = %q", mResp.Header.Get("Content-Type"))
	}
	if mResp.Header.Get("Cache-Control") != "no-store" || mResp.Header.Get("Referrer-Policy") != "no-referrer" || mResp.Header.Get("X-Robots-Tag") != "noindex" {
		t.Fatalf("manifest missing security headers: %+v", mResp.Header)
	}
	var webMan webAppManifest
	if err := json.Unmarshal(mRaw, &webMan); err != nil {
		t.Fatal(err)
	}
	if webMan.Name != pageTitle || webMan.ShortName != pageTitle ||
		webMan.StartURL != "/s/"+viewTok+"/play" || webMan.Scope != "/s/"+viewTok+"/" ||
		webMan.Display != "standalone" || webMan.BackgroundColor != "#ffffff" || webMan.ThemeColor != "#ffffff" ||
		len(webMan.Icons) == 0 || !strings.HasPrefix(webMan.Icons[0].Src, "/assets/") {
		t.Fatalf("unexpected web app manifest: %+v", webMan)
	}

	// 3. Valid view token: GET /s/{token}/play injects PWA manifest, iOS metas, viewport-fit=cover, and escaped title.
	pResp, pBody := publicDo(http.MethodGet, "/s/"+viewTok+"/play")
	if pResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /s/token/play = %d: %s", pResp.StatusCode, pBody)
	}
	if pResp.Header.Get("Referrer-Policy") != "no-referrer" || pResp.Header.Get("X-Robots-Tag") != "noindex" {
		t.Fatalf("/s/token/play missing security headers: %+v", pResp.Header)
	}
	if len(pResp.Cookies()) != 0 {
		t.Fatalf("/s/token/play must not set cookies")
	}
	htmlStr := string(pBody)
	for _, wantSubstr := range []string{
		`<link rel="manifest" href="/s/` + viewTok + `/manifest.webmanifest">`,
		`<meta name="apple-mobile-web-app-capable" content="yes">`,
		`<meta name="apple-mobile-web-app-status-bar-style" content="default">`,
		`viewport-fit=cover`,
		`<title>Promo $100 &lt;Mobile&gt;</title>`,
	} {
		if !strings.Contains(htmlStr, wantSubstr) {
			t.Fatalf("/s/token/play missing %q in:\n%s", wantSubstr, htmlStr)
		}
	}

	// Revoke revTok and expire expTok.
	authedJSON(http.MethodDelete, "/api/artifacts/"+pageID+"/shares/"+revShareID, nil, http.StatusOK)
	advance(61 * time.Minute)

	// 4. Unknown, expired, revoked, and agent tokens are ALL rejected with 404 and identical responses.
	badTokens := []struct {
		name string
		tok  string
	}{
		{"unknown", "unknown-token-value"},
		{"expired", expTok},
		{"revoked", revTok},
		{"agent", agentTok},
	}
	endpoints := []struct {
		name  string
		build func(tok string) string
	}{
		{"play-manifest", func(tok string) string { return "/api/share/" + tok + "/play-manifest" }},
		{"webmanifest", func(tok string) string { return "/s/" + tok + "/manifest.webmanifest" }},
		{"play-shell", func(tok string) string { return "/s/" + tok + "/play" }},
	}
	for _, ep := range endpoints {
		var baseline []byte
		for idx, bt := range badTokens {
			r, b := publicDo(http.MethodGet, ep.build(bt.tok))
			if r.StatusCode != http.StatusNotFound {
				t.Fatalf("%s (%s) = %d, want 404 (body=%s)", ep.name, bt.name, r.StatusCode, b)
			}
			if r.Header.Get("Referrer-Policy") != "no-referrer" || r.Header.Get("Cache-Control") != "no-store" || r.Header.Get("X-Robots-Tag") != "noindex" {
				t.Fatalf("%s (%s) missing security headers: %+v", ep.name, bt.name, r.Header)
			}
			if strings.Contains(string(b), pageTitle) || strings.Contains(string(b), "manifest.webmanifest") {
				t.Fatalf("%s (%s) leaked artifact metadata or manifest link: %s", ep.name, bt.name, b)
			}
			if idx == 0 {
				baseline = b
			} else if !bytes.Equal(b, baseline) {
				t.Fatalf("%s (%s) body differed from unknown token baseline (allows probing)", ep.name, bt.name)
			}
		}
	}

	// 5. Path traversal on content URL with ?play=1 and share token routes is rejected.
	parsedValidContent, _ := url.Parse(pm.Screens[0].ContentURL)
	contentBase := strings.TrimSuffix(parsedValidContent.Path, "screens/S1.html")
	for _, travPath := range []string{
		contentBase + "%2e%2e%2fsecret.html?play=1",
		contentBase + "..%5csecret.html?play=1",
	} {
		travURL := srv.ContentOrigin() + travPath
		tr, tb := fetchContentURL(t, ts, travURL)
		if tr.StatusCode != http.StatusBadRequest || !strings.Contains(string(tb), "unsafe_path") {
			t.Fatalf("content traversal %q = %d %s, want 400 unsafe_path", travURL, tr.StatusCode, tb)
		}
	}
	for _, badShareRoute := range []string{
		"/api/share/..%2Fsecret/play-manifest",
		"/s/..%2Fsecret/manifest.webmanifest",
		"/s/..%2Fsecret/play",
	} {
		r, _ := publicDo(http.MethodGet, badShareRoute)
		if r.StatusCode != http.StatusNotFound && r.StatusCode != http.StatusBadRequest {
			t.Fatalf("traversal route %q = %d, want 404 or 400", badShareRoute, r.StatusCode)
		}
	}

	// 6. Soft-deleted artifact invalidates view token on all play routes too.
	authedJSON(http.MethodDelete, "/api/artifacts/"+pageID, nil, http.StatusOK)
	for _, ep := range endpoints {
		r, _ := publicDo(http.MethodGet, ep.build(viewTok))
		if r.StatusCode != http.StatusNotFound {
			t.Fatalf("soft-deleted %s = %d, want 404", ep.name, r.StatusCode)
		}
	}
}

func TestRequestLogRedactsNewPlayShareRoutes(t *testing.T) {
	cases := map[string]string{
		"/api/share/secretTok_123/play-manifest": "/api/share/[redacted]/play-manifest",
		"/s/secretTok_123/play":                  "/s/[redacted]/play",
		"/s/secretTok_123/play?screen=S2":        "/s/[redacted]/play?screen=S2",
		"/s/secretTok_123/manifest.webmanifest":  "/s/[redacted]/manifest.webmanifest",
		"/s/secretTok_123":                       "/s/[redacted]",
		"/api/artifacts/art-1/play-manifest?v=2": "/api/artifacts/art-1/play-manifest?v=2",
		"/a/art-1/play?screen=S1":                "/a/art-1/play?screen=S1",
	}
	for target, want := range cases {
		r := httptest.NewRequest(http.MethodGet, target, nil)
		if got := loggableRequestURI(r); got != want {
			t.Errorf("loggableRequestURI(%q) = %q, want %q", target, got, want)
		}
	}
}

func TestContentPlayInjectionIsolationAndNonHTML(t *testing.T) {
	a := newTestAPI(t)
	page := a.create("page", "Play Inject Page", "")

	origHTML := "<!doctype html><html><head><title>Screen</title><style>#xstage{height:1000px;border-radius:36px}</style></head><body class=\"top\"><nav id=\"xnav\">nav</nav><div id=\"xstage\"><div class=\"ios-bar\">9:41</div><a href=\"S2.html\">Next</a><div class=\"hi\"></div></div><script>window.__ok=1;</script></body></html>"
	origJS := "console.log('keep untouched');\n"
	origCSS := "body { color: #111; }\n"
	noHeadHTML := "<div>No Head Document</div>"

	a.request(http.MethodPut, "/api/artifacts/"+page.ID+"/file?path=screens/S1.html", map[string]any{"content": origHTML}, http.StatusOK)
	a.request(http.MethodPut, "/api/artifacts/"+page.ID+"/file?path=screens/app.js", map[string]any{"content": origJS}, http.StatusOK)
	a.request(http.MethodPut, "/api/artifacts/"+page.ID+"/file?path=screens/style.css", map[string]any{"content": origCSS}, http.StatusOK)
	a.request(http.MethodPut, "/api/artifacts/"+page.ID+"/file?path=screens/nohead.html", map[string]any{"content": noHeadHTML}, http.StatusOK)

	cu := a.request(http.MethodGet, "/api/artifacts/"+page.ID+"/content-url", nil, http.StatusOK)
	baseURL := cu["baseUrl"].(string)

	// 1. HTML with ?play=1 injects play style & bridge script before </head>, preserves CSP and original script.
	respPlay, bodyPlay := fetchContentURL(t, a.http, baseURL+"screens/S1.html?play=1")
	if respPlay.StatusCode != http.StatusOK {
		t.Fatalf("play=1 status = %d", respPlay.StatusCode)
	}
	wantCSP := "sandbox allow-scripts allow-forms allow-modals allow-popups allow-downloads; frame-ancestors " + a.server.PublicOrigin()
	if gotCSP := respPlay.Header.Get("Content-Security-Policy"); gotCSP != wantCSP {
		t.Fatalf("CSP = %q, want %q", gotCSP, wantCSP)
	}
	playHTML := string(bodyPlay)
	styleIdx := strings.Index(playHTML, "<style data-studio-play>")
	headEndIdx := strings.Index(strings.ToLower(playHTML), "</head>")
	if styleIdx < 0 || headEndIdx < 0 || styleIdx > headEndIdx {
		t.Fatalf("play style not injected before </head>: %s", playHTML)
	}
	for _, want := range []string{
		"#xnav",
		"#xstage",
		".ios-bar",
		".hi",
		"as-replay",
		"as-navigate",
		"window.__ok=1;",
	} {
		if !strings.Contains(playHTML, want) {
			t.Fatalf("play=1 HTML missing %q", want)
		}
	}

	// 2. HTML with ?play=1&hideChrome=0 strips desktop shell & injects bridge, but keeps .ios-bar/.hi visible.
	respShowChrome, bodyShowChrome := fetchContentURL(t, a.http, baseURL+"screens/S1.html?play=1&hideChrome=0")
	if respShowChrome.StatusCode != http.StatusOK {
		t.Fatalf("play=1&hideChrome=0 status = %d", respShowChrome.StatusCode)
	}
	showChromeHTML := string(bodyShowChrome)
	if !strings.Contains(showChromeHTML, "#xstage") || !strings.Contains(showChromeHTML, "as-replay") {
		t.Fatalf("hideChrome=0 missing base play runtime")
	}
	if strings.Contains(showChromeHTML, ".ios-bar,.ios-status-bar,.hi") {
		t.Fatalf("hideChrome=0 must not inject chrome hiding CSS")
	}
	if respShowChrome.Header.Get("ETag") == respPlay.Header.Get("ETag") {
		t.Fatalf("ETag must differ between hideChrome=1 and hideChrome=0 (%q)", respPlay.Header.Get("ETag"))
	}

	// 3. HTML without ?play=1 returns exact stored bytes untouched.
	respPlain, bodyPlain := fetchContentURL(t, a.http, baseURL+"screens/S1.html")
	if respPlain.StatusCode != http.StatusOK || string(bodyPlain) != origHTML {
		t.Fatalf("plain HTML modified: got %q, want %q", string(bodyPlain), origHTML)
	}

	// 4. HTML without <head> still injects safely.
	respNoHead, bodyNoHead := fetchContentURL(t, a.http, baseURL+"screens/nohead.html?play=1")
	if respNoHead.StatusCode != http.StatusOK || !strings.Contains(string(bodyNoHead), "<style data-studio-play>") || !strings.Contains(string(bodyNoHead), noHeadHTML) {
		t.Fatalf("nohead play=1 unexpected: status=%d body=%s", respNoHead.StatusCode, bodyNoHead)
	}

	// 5. Non-HTML resources are NEVER injected even with ?play=1.
	respJS, bodyJS := fetchContentURL(t, a.http, baseURL+"screens/app.js?play=1")
	if respJS.StatusCode != http.StatusOK || string(bodyJS) != origJS {
		t.Fatalf("app.js?play=1 modified: %q", string(bodyJS))
	}
	respCSS, bodyCSS := fetchContentURL(t, a.http, baseURL+"screens/style.css?play=1")
	if respCSS.StatusCode != http.StatusOK || string(bodyCSS) != origCSS {
		t.Fatalf("style.css?play=1 modified: %q", string(bodyCSS))
	}

	// 6. Stored file via API remains byte-for-byte identical.
	stored := a.request(http.MethodGet, "/api/artifacts/"+page.ID+"/file?path=screens/S1.html", nil, http.StatusOK)
	if stored["content"] != origHTML {
		t.Fatalf("stored file mutated after ?play=1 serve")
	}
}
