package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/artifact-studio/studio/internal/auth"
	"github.com/artifact-studio/studio/internal/types"
	"github.com/gorilla/websocket"
	"github.com/mark3labs/mcp-go/mcp"
)

type wsTestTab struct {
	t      *testing.T
	conn   *websocket.Conn
	events chan types.Event
}

func dialWSTestTab(t *testing.T, baseURL, token string) *wsTestTab {
	t.Helper()
	wsURL := "ws" + strings.TrimPrefix(baseURL, "http") + "/ws"
	conn, _, err := websocket.DefaultDialer.Dial(wsURL, http.Header{"Authorization": {"Bearer " + token}})
	if err != nil {
		t.Fatalf("dial ws: %v", err)
	}
	tab := &wsTestTab{
		t:      t,
		conn:   conn,
		events: make(chan types.Event, 64),
	}
	go func() {
		for {
			_, data, err := conn.ReadMessage()
			if err != nil {
				close(tab.events)
				return
			}
			var ev types.Event
			if json.Unmarshal(data, &ev) == nil {
				tab.events <- ev
			}
		}
	}()
	t.Cleanup(func() { _ = conn.Close() })
	return tab
}

func (w *wsTestTab) send(msg any) {
	w.t.Helper()
	if err := w.conn.WriteJSON(msg); err != nil {
		w.t.Fatalf("ws write: %v", err)
	}
}

func (w *wsTestTab) expectNavigate(wantPath string) types.Event {
	w.t.Helper()
	deadline := time.After(3 * time.Second)
	for {
		select {
		case ev, ok := <-w.events:
			if !ok {
				w.t.Fatalf("ws closed while waiting for workbench.navigate %s", wantPath)
			}
			if ev.Type == "workbench.navigate" {
				payload, _ := ev.Payload.(map[string]any)
				if payload["path"] != wantPath {
					w.t.Fatalf("workbench.navigate path = %v, want %q", payload["path"], wantPath)
				}
				return ev
			}
		case <-deadline:
			w.t.Fatalf("timed out waiting for workbench.navigate %s", wantPath)
		}
	}
}

func (w *wsTestTab) expectNoNavigate(wait time.Duration) {
	w.t.Helper()
	timer := time.NewTimer(wait)
	defer timer.Stop()
	for {
		select {
		case ev, ok := <-w.events:
			if !ok {
				return
			}
			if ev.Type == "workbench.navigate" {
				w.t.Fatalf("unexpected workbench.navigate event: %+v", ev)
			}
		case <-timer.C:
			return
		}
	}
}

func waitForHubCondition(t *testing.T, hub *eventHub, desc string, pred func([]WSClientState) bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if pred(hub.ClientStates()) {
			return
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s; states=%+v", desc, hub.ClientStates())
}

func TestPresenterRule1FollowingTabsMostRecentlyFocusedAndAlreadyVisible(t *testing.T) {
	var openMu sync.Mutex
	var opened []string
	a := newTestAPIWithConfig(t, Config{
		HomeDir: t.TempDir(),
		Addr:    "127.0.0.1:0",
		Opener: func(u string) error {
			openMu.Lock()
			opened = append(opened, u)
			openMu.Unlock()
			return nil
		},
	})

	// Seed two artifacts with prefer_embedded so opener stays at 0.
	_, c1 := a.jsonRequest(http.MethodPost, "/api/artifacts", map[string]any{
		"type": "page", "title": "First", "preferEmbedded": true,
	}, map[string]string{"X-Studio-Agent": "setup"}, http.StatusCreated)
	id1 := c1["artifact"].(map[string]any)["id"].(string)

	_, c2 := a.jsonRequest(http.MethodPost, "/api/artifacts", map[string]any{
		"type": "page", "title": "Second", "preferEmbedded": true,
	}, map[string]string{"X-Studio-Agent": "setup"}, http.StatusCreated)
	id2 := c2["artifact"].(map[string]any)["id"].(string)

	// Connect three tabs: one follow=false, two follow=true with different focus times.
	tabNoFollow := dialWSTestTab(t, a.http.URL, a.token)
	tabOlder := dialWSTestTab(t, a.http.URL, a.token)
	tabNewer := dialWSTestTab(t, a.http.URL, a.token)

	tabNoFollow.send(map[string]any{"type": "hello", "clientId": "tab-nofollow", "follow": false, "path": "/"})
	tabNoFollow.send(map[string]any{"type": "state", "follow": false, "path": "/", "visible": true, "focused": true})

	tabOlder.send(map[string]any{"type": "hello", "clientId": "tab-older", "follow": true, "path": "/"})
	tabOlder.send(map[string]any{"type": "state", "follow": true, "path": "/", "visible": true, "focused": true})
	waitForHubCondition(t, a.server.hub, "tab-older focused", func(states []WSClientState) bool {
		for _, s := range states {
			if s.ClientID == "tab-older" && !s.LastFocusedAt.IsZero() {
				return true
			}
		}
		return false
	})

	time.Sleep(20 * time.Millisecond)
	tabNewer.send(map[string]any{"type": "hello", "clientId": "tab-newer", "follow": true, "path": "/p/default"})
	tabNewer.send(map[string]any{"type": "state", "follow": true, "path": "/p/default", "visible": true, "focused": true})
	waitForHubCondition(t, a.server.hub, "all 3 tabs registered", func(states []WSClientState) bool {
		if len(states) != 3 {
			return false
		}
		for _, s := range states {
			if s.ClientID == "tab-newer" && s.Follow && !s.LastFocusedAt.IsZero() {
				return true
			}
		}
		return false
	})

	// Publish to id1 -> must navigate ONLY tab-newer (most recently focused following tab).
	_, pub1 := a.jsonRequest(http.MethodPost, "/api/artifacts/"+id1+"/versions", map[string]any{
		"baseVersion": 1,
		"files":       []map[string]any{{"path": "index.html", "content": "<h1>v2</h1>"}},
	}, map[string]string{"X-Studio-Agent": "agent-1"}, http.StatusCreated)
	pres1 := pub1["presented"].(map[string]any)
	if pres1["mode"] != "navigated" || pres1["clientCount"] != float64(3) {
		t.Fatalf("expected navigated with clientCount=3, got %#v", pres1)
	}
	navEv := tabNewer.expectNavigate("/a/" + id1)
	if navEv.Payload.(map[string]any)["reason"] != "publish" {
		t.Fatalf("expected reason=publish, got %#v", navEv.Payload)
	}
	tabOlder.expectNoNavigate(120 * time.Millisecond)
	tabNoFollow.expectNoNavigate(120 * time.Millisecond)

	// Now tab-older focuses later AND is already viewing /a/id1?panel=history&v=1.
	time.Sleep(20 * time.Millisecond)
	tabOlder.send(map[string]any{
		"type": "state", "follow": true, "path": "/a/" + id1 + "?panel=history&v=1", "visible": true, "focused": true,
	})
	tabNewer.send(map[string]any{"type": "state", "follow": true, "path": "/a/" + id1, "visible": true, "focused": false})
	waitForHubCondition(t, a.server.hub, "tab-older most recently focused at id1?panel=history", func(states []WSClientState) bool {
		var older, newer WSClientState
		for _, s := range states {
			if s.ClientID == "tab-older" {
				older = s
			}
			if s.ClientID == "tab-newer" {
				newer = s
			}
		}
		return strings.Contains(older.Path, "?panel=history") && older.LastFocusedAt.After(newer.LastFocusedAt)
	})

	// Next publish to id1 -> already_visible (query ignored, preserves ?panel=history, no navigate sent).
	_, pub2 := a.jsonRequest(http.MethodPost, "/api/artifacts/"+id1+"/versions", map[string]any{
		"baseVersion": 2,
		"files":       []map[string]any{{"path": "index.html", "content": "<h1>v3</h1>"}},
	}, map[string]string{"X-Studio-Agent": "agent-1"}, http.StatusCreated)
	pres2 := pub2["presented"].(map[string]any)
	if pres2["mode"] != "already_visible" {
		t.Fatalf("expected already_visible, got %#v", pres2)
	}
	tabOlder.expectNoNavigate(120 * time.Millisecond)
	tabNewer.expectNoNavigate(120 * time.Millisecond)

	// Publish to id2 -> navigates tab-older (now the most recently focused following tab).
	_, pub3 := a.jsonRequest(http.MethodPost, "/api/artifacts/"+id2+"/versions", map[string]any{
		"baseVersion": 1,
		"files":       []map[string]any{{"path": "index.html", "content": "<h1>second v2</h1>"}},
	}, map[string]string{"X-Studio-Agent": "agent-1"}, http.StatusCreated)
	if pub3["presented"].(map[string]any)["mode"] != "navigated" {
		t.Fatalf("expected navigated for id2, got %#v", pub3["presented"])
	}
	tabOlder.expectNavigate("/a/" + id2)
	tabNewer.expectNoNavigate(120 * time.Millisecond)

	// Rule 4: disable follow on all tabs -> mode=none, hint explains follow off, never opens browser.
	tabOlder.send(map[string]any{"type": "state", "follow": false, "path": "/a/" + id2, "visible": true, "focused": true})
	tabNewer.send(map[string]any{"type": "state", "follow": false, "path": "/a/" + id1, "visible": true, "focused": false})
	waitForHubCondition(t, a.server.hub, "all tabs unfollowed", func(states []WSClientState) bool {
		for _, s := range states {
			if s.Follow {
				return false
			}
		}
		return len(states) == 3
	})

	_, pub4 := a.jsonRequest(http.MethodPost, "/api/artifacts/"+id2+"/versions", map[string]any{
		"baseVersion": 2,
		"files":       []map[string]any{{"path": "index.html", "content": "<h1>second v3</h1>"}},
	}, map[string]string{"X-Studio-Agent": "brand-new-agent"}, http.StatusCreated)
	pres4 := pub4["presented"].(map[string]any)
	if pres4["mode"] != "none" || pres4["clientCount"] != float64(3) {
		t.Fatalf("expected mode=none with clientCount=3, got %#v", pres4)
	}
	if hint, _ := pres4["hint"].(string); !strings.Contains(strings.ToLower(hint), "follow") {
		t.Fatalf("expected hint explaining follow disabled, got %q", hint)
	}
	if loginURL, _ := pres4["loginUrl"].(string); !strings.Contains(loginURL, "/auth/login?") {
		t.Fatalf("expected 120s loginUrl on rule 4, got %q", loginURL)
	}

	openMu.Lock()
	if len(opened) != 0 {
		t.Fatalf("connected tabs should suppress browser opening, got %v", opened)
	}
	openMu.Unlock()
}

func TestPresenterRule2SessionKeysExplicitOpenDataWritesAndOpenerError(t *testing.T) {
	var mu sync.Mutex
	var opened []string
	failNext := false
	a := newTestAPIWithConfig(t, Config{
		HomeDir: t.TempDir(),
		Addr:    "127.0.0.1:0",
		Opener: func(u string) error {
			mu.Lock()
			defer mu.Unlock()
			if failNext {
				failNext = false
				return errors.New("simulated opener error")
			}
			opened = append(opened, u)
			return nil
		},
	})

	// Create second agent token to verify tokenName|agentLabel session key isolation.
	_, tokResp := a.jsonRequest(http.MethodPost, "/api/tokens", map[string]any{
		"name": "mac/second", "role": "agent",
	}, nil, http.StatusCreated)
	secondToken := tokResp["token"].(string)

	// 1. First write by alpha -> opened_browser
	_, created := a.jsonRequest(http.MethodPost, "/api/artifacts", map[string]any{
		"type": "whiteboard", "title": "Board",
	}, map[string]string{"X-Studio-Agent": "alpha"}, http.StatusCreated)
	artID := created["artifact"].(map[string]any)["id"].(string)
	if created["presented"].(map[string]any)["mode"] != "opened_browser" {
		t.Fatalf("first alpha write = %#v, want opened_browser", created["presented"])
	}

	// 2. Second write by alpha -> none with hint and loginUrl
	_, edit2 := a.jsonRequest(http.MethodPost, "/api/artifacts/"+artID+"/versions", map[string]any{
		"baseVersion": 1,
		"files":       []map[string]any{{"path": "notes.txt", "content": "two"}},
	}, map[string]string{"X-Studio-Agent": "alpha"}, http.StatusCreated)
	p2 := edit2["presented"].(map[string]any)
	if p2["mode"] != "none" || p2["loginUrl"] == nil || p2["hint"] == nil {
		t.Fatalf("second alpha write = %#v, want none+loginUrl+hint", p2)
	}

	// 3. Same token, different agentLabel (beta) -> opened_browser
	_, edit3 := a.jsonRequest(http.MethodPost, "/api/artifacts/"+artID+"/versions", map[string]any{
		"baseVersion": 2,
		"files":       []map[string]any{{"path": "notes.txt", "content": "three"}},
	}, map[string]string{"X-Studio-Agent": "beta"}, http.StatusCreated)
	if edit3["presented"].(map[string]any)["mode"] != "opened_browser" {
		t.Fatalf("first beta write = %#v, want opened_browser", edit3["presented"])
	}

	// 4. Different token, same agentLabel (alpha) -> opened_browser
	_, edit4 := a.jsonRequest(http.MethodPost, "/api/artifacts/"+artID+"/versions", map[string]any{
		"baseVersion": 3,
		"files":       []map[string]any{{"path": "notes.txt", "content": "four"}},
	}, map[string]string{
		"Authorization":  "Bearer " + secondToken,
		"X-Studio-Agent": "alpha",
	}, http.StatusCreated)
	if edit4["presented"].(map[string]any)["mode"] != "opened_browser" {
		t.Fatalf("second token alpha write = %#v, want opened_browser", edit4["presented"])
	}

	// 5. Explicit open by alpha bypasses once-per-session limit and records open activity.
	_, openRes := a.jsonRequest(http.MethodPost, "/api/artifacts/"+artID+"/open", map[string]any{},
		map[string]string{"X-Studio-Agent": "alpha"}, http.StatusOK)
	if openRes["presented"].(map[string]any)["mode"] != "opened_browser" {
		t.Fatalf("explicit open = %#v, want opened_browser", openRes["presented"])
	}
	_, actRes := a.jsonRequest(http.MethodGet, "/api/activity?limit=5", nil, nil, http.StatusOK)
	actList := actRes["activity"].([]any)
	firstAct := actList[0].(map[string]any)
	if firstAct["action"] != "open" || firstAct["artifactId"] != artID || firstAct["artifactTitle"] != "Board" {
		t.Fatalf("expected recorded open activity with artifactTitle, got %#v", firstAct)
	}

	// 6. Data writes (PUT, PATCH, batch, DELETE) trigger presenter.
	_, dataPut := a.jsonRequest(http.MethodPut, "/api/artifacts/"+artID+"/data?path=db/acc/item.json",
		map[string]any{"value": map[string]any{"a": 1}},
		map[string]string{"X-Studio-Agent": "data-put"}, http.StatusOK)
	if dataPut["presented"].(map[string]any)["mode"] != "opened_browser" {
		t.Fatalf("PUT data = %#v, want opened_browser", dataPut["presented"])
	}
	_, dataPatch := a.jsonRequest(http.MethodPatch, "/api/artifacts/"+artID+"/data?path=db/acc/item.json",
		map[string]any{"patch": map[string]any{"b": 2}},
		map[string]string{"X-Studio-Agent": "data-patch"}, http.StatusOK)
	if dataPatch["presented"].(map[string]any)["mode"] != "opened_browser" {
		t.Fatalf("PATCH data = %#v, want opened_browser", dataPatch["presented"])
	}
	_, dataBatch := a.jsonRequest(http.MethodPost, "/api/artifacts/"+artID+"/data/batch",
		map[string]any{"operations": []map[string]any{{"action": "set", "path": "db/acc/two.json", "value": 2}}},
		map[string]string{"X-Studio-Agent": "data-batch"}, http.StatusOK)
	if dataBatch["presented"].(map[string]any)["mode"] != "opened_browser" {
		t.Fatalf("POST data/batch = %#v, want opened_browser", dataBatch["presented"])
	}
	_, dataDel := a.jsonRequest(http.MethodDelete, "/api/artifacts/"+artID+"/data?path=db/acc/two.json",
		nil, map[string]string{"X-Studio-Agent": "data-del"}, http.StatusOK)
	if dataDel["presented"].(map[string]any)["mode"] != "opened_browser" {
		t.Fatalf("DELETE data = %#v, want opened_browser", dataDel["presented"])
	}

	// 7. prefer_embedded from header or body suppresses open and explains why in hint.
	_, peHdr := a.jsonRequest(http.MethodPut, "/api/artifacts/"+artID+"/data?path=db/acc/pe.json",
		map[string]any{"value": true},
		map[string]string{"X-Studio-Agent": "pe-hdr", "X-Studio-Prefer-Embedded": "1"}, http.StatusOK)
	pePres := peHdr["presented"].(map[string]any)
	if pePres["mode"] != "none" || !strings.Contains(strings.ToLower(pePres["hint"].(string)), "prefer_embedded") {
		t.Fatalf("prefer_embedded header = %#v", pePres)
	}

	// 8. Opener failure falls back to none with loginUrl and does not burn the session key.
	mu.Lock()
	failNext = true
	mu.Unlock()
	_, errRes := a.jsonRequest(http.MethodPost, "/api/artifacts/"+artID+"/rollback", map[string]any{
		"toVersion": 1,
	}, map[string]string{"X-Studio-Agent": "flaky"}, http.StatusCreated)
	errPres := errRes["presented"].(map[string]any)
	if errPres["mode"] != "none" || !strings.Contains(errPres["hint"].(string), "simulated opener error") {
		t.Fatalf("opener error fallback = %#v", errPres)
	}
	// Retry for same session key now succeeds.
	_, retryRes := a.jsonRequest(http.MethodPost, "/api/artifacts/"+artID+"/edits", map[string]any{
		"path":  "db/board/items.json",
		"edits": []map[string]any{{"oldString": "{", "newString": "{ "}},
	}, map[string]string{"X-Studio-Agent": "flaky"}, http.StatusCreated)
	if retryRes["presented"].(map[string]any)["mode"] != "opened_browser" {
		t.Fatalf("retry after opener error = %#v, want opened_browser", retryRes["presented"])
	}

	mu.Lock()
	defer mu.Unlock()
	if len(opened) != 9 {
		t.Fatalf("total opener calls = %d, want 9: %v", len(opened), opened)
	}
}

func TestPresenterMCPSessionKeysAndStudioOpenUnified(t *testing.T) {
	var mu sync.Mutex
	var opened []string
	home := t.TempDir()
	srv, err := New(Config{
		HomeDir: home,
		Addr:    "127.0.0.1:0",
		Browser: newStubMCPBrowser(t),
		Opener: func(u string) error {
			mu.Lock()
			opened = append(opened, u)
			mu.Unlock()
			return nil
		},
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
		t.Fatalf("start failed: %v", err)
	case <-time.After(5 * time.Second):
		cancel()
		t.Fatal("start timed out")
	}
	t.Cleanup(func() {
		cancel()
		<-done
	})
	tokBytes, err := srv.store.ListTokens(context.Background(), false)
	if err != nil || len(tokBytes) == 0 {
		t.Fatalf("bootstrap token missing: %v", err)
	}
	rawTok, err := srv.auth.CreateToken(context.Background(), "mcp/presenter", "agent")
	if err != nil {
		t.Fatal(err)
	}

	callToolJSON := func(c interface {
		CallTool(context.Context, mcp.CallToolRequest) (*mcp.CallToolResult, error)
	}, name string, args map[string]any) map[string]any {
		t.Helper()
		res, err := c.CallTool(context.Background(), mcp.CallToolRequest{
			Params: mcp.CallToolParams{Name: name, Arguments: args},
		})
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if res.IsError {
			t.Fatalf("%s error: %+v", name, res.Content)
		}
		var out map[string]any
		if err := json.Unmarshal([]byte(res.Content[0].(mcp.TextContent).Text), &out); err != nil {
			t.Fatalf("decode %s: %v", name, err)
		}
		return out
	}

	c1, _ := newConnectedMCPClient(t, srv.URL(), rawTok.Token, "same-host", "1.0", nil)
	defer c1.Close()

	pub1 := callToolJSON(c1, "studio_publish", map[string]any{"type": "page", "title": "MCP One"})
	artID := pub1["artifact"].(map[string]any)["id"].(string)
	if pub1["presented"].(map[string]any)["mode"] != "opened_browser" {
		t.Fatalf("MCP session 1 first write = %#v, want opened_browser", pub1["presented"])
	}
	pub2 := callToolJSON(c1, "studio_publish", map[string]any{
		"artifact_id":  artID,
		"base_version": 1,
		"files":        []map[string]any{{"path": "index.html", "content": "<h1>v2</h1>"}},
	})
	if pub2["presented"].(map[string]any)["mode"] != "none" {
		t.Fatalf("MCP session 1 second write = %#v, want none", pub2["presented"])
	}

	// Second MCP session with identical clientInfo gets its own session key.
	c2, _ := newConnectedMCPClient(t, srv.URL(), rawTok.Token, "same-host", "1.0", nil)
	defer c2.Close()
	pub3 := callToolJSON(c2, "studio_publish", map[string]any{
		"artifact_id":  artID,
		"base_version": 2,
		"files":        []map[string]any{{"path": "index.html", "content": "<h1>v3</h1>"}},
	})
	if pub3["presented"].(map[string]any)["mode"] != "opened_browser" {
		t.Fatalf("MCP session 2 first write = %#v, want opened_browser", pub3["presented"])
	}

	// studio_open for project and home routes through the unified presenter too!
	openProj := callToolJSON(c1, "studio_open", map[string]any{"project": "default"})
	if openProj["presented"].(map[string]any)["mode"] != "opened_browser" || openProj["viewUrl"] != srv.URL()+"/p/default" {
		t.Fatalf("studio_open project = %#v", openProj)
	}
	openHome := callToolJSON(c1, "studio_open", map[string]any{})
	if openHome["presented"].(map[string]any)["mode"] != "opened_browser" || openHome["viewUrl"] != srv.URL()+"/" {
		t.Fatalf("studio_open home = %#v", openHome)
	}
	openPE := callToolJSON(c1, "studio_open", map[string]any{"project": "default", "prefer_embedded": true})
	if openPE["presented"].(map[string]any)["mode"] != "none" {
		t.Fatalf("studio_open prefer_embedded = %#v, want none", openPE)
	}

	// MCP session with X-Studio-Prefer-Embedded: 1 header never opens browser.
	cPE, _ := newConnectedMCPClient(t, srv.URL(), rawTok.Token, "embedded-host", "1.0", map[string]string{
		"X-Studio-Prefer-Embedded": "1",
	})
	defer cPE.Close()
	pubPE := callToolJSON(cPE, "studio_publish", map[string]any{"type": "page", "title": "Embedded MCP"})
	if pubPE["presented"].(map[string]any)["mode"] != "none" {
		t.Fatalf("MCP prefer-embedded header = %#v, want none", pubPE["presented"])
	}

	mu.Lock()
	defer mu.Unlock()
	if len(opened) != 4 {
		t.Fatalf("opened count = %d, want 4: %v", len(opened), opened)
	}
}

func TestPresenterOpenBrowserNeverAndRemoteModeHints(t *testing.T) {
	// Invalid --open-browser value is rejected.
	if _, err := New(Config{HomeDir: t.TempDir(), Addr: "127.0.0.1:0", OpenBrowser: "always"}); err == nil {
		t.Fatal("expected error for unsupported OpenBrowser value")
	}

	// --open-browser never
	var neverOpened int
	aNever := newTestAPIWithConfig(t, Config{
		HomeDir:     t.TempDir(),
		Addr:        "127.0.0.1:0",
		OpenBrowser: OpenBrowserNever,
		Opener: func(string) error {
			neverOpened++
			return nil
		},
	})
	_, resNever := aNever.jsonRequest(http.MethodPost, "/api/artifacts", map[string]any{
		"type": "page", "title": "Never",
	}, map[string]string{"X-Studio-Agent": "fresh"}, http.StatusCreated)
	pNever := resNever["presented"].(map[string]any)
	if pNever["mode"] != "none" || !strings.Contains(strings.ToLower(pNever["hint"].(string)), "never") {
		t.Fatalf("open-browser never presented = %#v", pNever)
	}
	if loginURL, _ := pNever["loginUrl"].(string); !strings.HasPrefix(loginURL, aNever.server.PublicOrigin()+"/auth/login?") {
		t.Fatalf("open-browser never loginUrl = %q", loginURL)
	}
	if neverOpened != 0 {
		t.Fatalf("open-browser never invoked opener %d times", neverOpened)
	}

	// Remote mode never opens server-side, even if OpenBrowserAuto is passed.
	var remoteOpened int
	srvRemote, err := New(Config{
		HomeDir:     t.TempDir(),
		Addr:        "127.0.0.1:0",
		Mode:        ModeRemote,
		OpenBrowser: OpenBrowserAuto,
		PublicURL:   "https://as.example.test",
		ContentURL:  "https://content.as.example.test",
		Opener: func(string) error {
			remoteOpened++
			return nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer srvRemote.Close()
	tok, err := srvRemote.auth.CreateToken(context.Background(), "remote/agent", "agent")
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	presented, err := srvRemote.presenter.PresentPath(ctx, presentRequest{
		Principal:  auth.Principal{Actor: auth.ActorAgent, TokenName: tok.Name, AgentLabel: "remote-agent"},
		TargetPath: "/a/remote-1",
		ArtifactID: "remote-1",
		Reason:     "create",
	})
	if err != nil {
		t.Fatalf("remote PresentPath: %v", err)
	}
	if presented.Mode != "none" || !strings.Contains(strings.ToLower(presented.Hint), "remote") {
		t.Fatalf("remote presented = %+v", presented)
	}
	if !strings.HasPrefix(presented.LoginURL, "https://as.example.test/auth/login?") {
		t.Fatalf("remote loginUrl = %q", presented.LoginURL)
	}
	if remoteOpened != 0 {
		t.Fatalf("remote mode invoked opener %d times", remoteOpened)
	}
}

func TestActivityIncludesSoftDeletedArtifactTitleAndDeletedEventPayload(t *testing.T) {
	a := newTestAPI(t)
	tab := dialWSTestTab(t, a.http.URL, a.token)

	_, created := a.jsonRequest(http.MethodPost, "/api/artifacts", map[string]any{
		"type": "page", "title": "Archived Page",
	}, map[string]string{"X-Studio-Agent": "archiver"}, http.StatusCreated)
	artID := created["artifact"].(map[string]any)["id"].(string)

	_, delResp := a.jsonRequest(http.MethodDelete, "/api/artifacts/"+artID, nil,
		map[string]string{"X-Studio-Agent": "archiver"}, http.StatusOK)
	delArt, ok := delResp["artifact"].(map[string]any)
	if !ok || delArt["deletedAt"] == nil || delArt["deletedAt"] == "" {
		t.Fatalf("DELETE response missing artifact.deletedAt: %#v", delResp)
	}
	wantDeletedAt := delArt["deletedAt"].(string)

	// Wait for artifact.deleted WS event and verify it carries server deletedAt.
	deadline := time.After(3 * time.Second)
	var gotDeleted types.Event
	for {
		select {
		case ev := <-tab.events:
			if ev.Type == "artifact.deleted" && ev.ArtifactID == artID {
				gotDeleted = ev
				goto checkDeleted
			}
		case <-deadline:
			t.Fatal("timed out waiting for artifact.deleted WS event")
		}
	}
checkDeleted:
	delPayload, _ := gotDeleted.Payload.(map[string]any)
	evArt, _ := delPayload["artifact"].(map[string]any)
	if evArt == nil || evArt["deletedAt"] != wantDeletedAt {
		t.Fatalf("artifact.deleted payload missing server deletedAt %q: %#v", wantDeletedAt, delPayload)
	}

	// GET /api/activity must still return artifactTitle for the soft-deleted artifact.
	_, actResp := a.jsonRequest(http.MethodGet, "/api/activity?limit=10", nil, nil, http.StatusOK)
	entries := actResp["activity"].([]any)
	foundDelete := false
	foundCreate := false
	for _, raw := range entries {
		entry := raw.(map[string]any)
		if entry["artifactId"] != artID {
			continue
		}
		if entry["artifactTitle"] != "Archived Page" {
			t.Fatalf("activity entry for soft-deleted artifact missing title: %#v", entry)
		}
		if entry["action"] == "artifact.delete" {
			foundDelete = true
		}
		if entry["action"] == "create" {
			foundCreate = true
		}
	}
	if !foundDelete || !foundCreate {
		t.Fatalf("expected create and artifact.delete activity rows for %s, got %#v", artID, entries)
	}
}
