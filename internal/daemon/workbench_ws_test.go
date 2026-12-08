package daemon

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/artifact-studio/studio/internal/types"
	"github.com/gorilla/websocket"
)

func TestSPAShellAuthExemptions(t *testing.T) {
	a := newTestAPI(t)

	for _, route := range []string{"/", "/login", "/login/", "/p/brand", "/a/demo-123"} {
		resp, err := a.http.Client().Get(a.http.URL + route)
		if err != nil {
			t.Fatalf("GET %s: %v", route, err)
		}
		body, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("GET %s without auth: status=%d want 200 body=%s", route, resp.StatusCode, string(body))
		}
		if ct := resp.Header.Get("Content-Type"); !strings.Contains(ct, "text/html") {
			t.Fatalf("GET %s Content-Type=%q want text/html", route, ct)
		}
		if !strings.Contains(string(body), "Artifact Studio") {
			t.Fatalf("GET %s did not return SPA shell: %s", route, string(body))
		}
	}

	// Missing asset under /assets/* returns 404 without auth (never falls back to HTML).
	resp, err := a.http.Client().Get(a.http.URL + "/assets/does-not-exist.js")
	if err != nil {
		t.Fatalf("GET /assets/does-not-exist.js: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("GET /assets/does-not-exist.js status=%d want 404", resp.StatusCode)
	}

	// Non-SPA paths keep S2 authentication: 401 without credentials, 404 with credentials.
	for _, route := range []string{"/unknown-route", "/admin", "/api/projects", "/ws"} {
		resp, err := a.http.Client().Get(a.http.URL + route)
		if err != nil {
			t.Fatalf("GET %s: %v", route, err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("GET %s without auth: status=%d want 401", route, resp.StatusCode)
		}
	}

	req, _ := http.NewRequest(http.MethodGet, a.http.URL+"/unknown-route", nil)
	req.Header.Set("Authorization", "Bearer "+a.token)
	resp, err = a.http.Client().Do(req)
	if err != nil {
		t.Fatalf("authenticated GET /unknown-route: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("authenticated GET /unknown-route: status=%d want 404", resp.StatusCode)
	}
}

func TestWSClientHelloStateRegistry(t *testing.T) {
	a := newTestAPI(t)
	page := a.create("page", "Registry Page", "")

	wsURL := "ws" + strings.TrimPrefix(a.http.URL, "http") + "/ws"
	conn, _, err := websocket.DefaultDialer.Dial(wsURL, http.Header{"Authorization": {"Bearer " + a.token}})
	if err != nil {
		t.Fatalf("dial ws: %v", err)
	}

	waitCondition := func(desc string, pred func() bool) {
		t.Helper()
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			if pred() {
				return
			}
			time.Sleep(15 * time.Millisecond)
		}
		t.Fatalf("timed out waiting for %s; states=%+v", desc, a.server.hub.ClientStates())
	}

	waitCondition("client registration", func() bool {
		return a.server.hub.ClientCount() == 1
	})

	// Presenter reads clientCount from the registry.
	_, openResp := a.jsonRequest(http.MethodPost, "/api/artifacts/"+page.ID+"/open", map[string]any{}, nil, http.StatusOK)
	pres := openResp["presented"].(map[string]any)
	if pres["clientCount"] != float64(1) {
		t.Fatalf("presented.clientCount = %v, want 1", pres["clientCount"])
	}

	// Send hello message.
	if err := conn.WriteJSON(map[string]any{
		"type":     "hello",
		"clientId": "tab-alpha",
		"follow":   true,
		"path":     "/p/brand",
	}); err != nil {
		t.Fatalf("write hello: %v", err)
	}
	waitCondition("hello recorded", func() bool {
		states := a.server.hub.ClientStates()
		return len(states) == 1 &&
			states[0].ClientID == "tab-alpha" &&
			states[0].Follow &&
			states[0].Path == "/p/brand"
	})

	// Malformed JSON and unknown types must not close the connection.
	if err := conn.WriteMessage(websocket.TextMessage, []byte("{malformed json")); err != nil {
		t.Fatalf("write malformed: %v", err)
	}
	if err := conn.WriteJSON(map[string]any{"type": "unknown.custom", "foo": 123}); err != nil {
		t.Fatalf("write unknown: %v", err)
	}
	if err := conn.WriteJSON(map[string]any{"type": "state", "path": "//evil.test/nope"}); err != nil {
		t.Fatalf("write invalid path: %v", err)
	}

	// Follow-up valid state update proves connection is still open and updates registry.
	if err := conn.WriteJSON(map[string]any{
		"type":    "state",
		"follow":  false,
		"path":    "/a/" + page.ID,
		"visible": true,
		"focused": true,
	}); err != nil {
		t.Fatalf("write state: %v", err)
	}
	waitCondition("state updated", func() bool {
		states := a.server.hub.ClientStates()
		return len(states) == 1 &&
			states[0].ClientID == "tab-alpha" &&
			!states[0].Follow &&
			states[0].Path == "/a/"+page.ID &&
			states[0].Visible &&
			states[0].Focused &&
			!states[0].LastFocusedAt.IsZero()
	})

	// Closing the connection removes it from the registry and drops clientCount to 0.
	_ = conn.Close()
	waitCondition("client removed", func() bool {
		return a.server.hub.ClientCount() == 0
	})
	_, openAfter := a.jsonRequest(http.MethodPost, "/api/artifacts/"+page.ID+"/open", map[string]any{}, nil, http.StatusOK)
	presAfter := openAfter["presented"].(map[string]any)
	if presAfter["clientCount"] != float64(0) {
		t.Fatalf("presented.clientCount after close = %v, want 0", presAfter["clientCount"])
	}
}

func TestAgentActivityBroadcastsOnMutations(t *testing.T) {
	a := newTestAPI(t)

	wsURL := "ws" + strings.TrimPrefix(a.http.URL, "http") + "/ws"
	conn, _, err := websocket.DefaultDialer.Dial(wsURL, http.Header{"Authorization": {"Bearer " + a.token}})
	if err != nil {
		t.Fatalf("dial ws: %v", err)
	}
	defer conn.Close()

	eventsCh := make(chan types.Event, 32)
	go func() {
		for {
			_, data, err := conn.ReadMessage()
			if err != nil {
				return
			}
			var ev types.Event
			if json.Unmarshal(data, &ev) == nil {
				eventsCh <- ev
			}
		}
	}()

	waitActivity := func(action string) types.Event {
		t.Helper()
		deadline := time.After(3 * time.Second)
		for {
			select {
			case ev := <-eventsCh:
				if ev.Type == "agent.activity" {
					if payload, ok := ev.Payload.(map[string]any); ok && payload["action"] == action {
						return ev
					}
				}
			case <-deadline:
				t.Fatalf("timed out waiting for agent.activity action=%q", action)
			}
		}
	}

	agentHdrs := map[string]string{"X-Studio-Agent": "codex 7"}
	_, projResp := a.jsonRequest(http.MethodPost, "/api/projects", map[string]any{"name": "Live Act"}, agentHdrs, http.StatusCreated)
	projObj := projResp["project"].(map[string]any)
	evProj := waitActivity("project.create")
	if evProj.Actor == nil || evProj.Actor.AgentLabel != "codex 7" || evProj.ProjectID != projObj["id"] {
		t.Fatalf("unexpected project.create activity event: %+v", evProj)
	}

	_, artResp := a.jsonRequest(http.MethodPost, "/api/artifacts", map[string]any{
		"project": projObj["slug"],
		"type":    "page",
		"title":   "Activity Landing",
	}, agentHdrs, http.StatusCreated)
	artID := artResp["artifact"].(map[string]any)["id"].(string)
	evCreate := waitActivity("create")
	payloadCreate := evCreate.Payload.(map[string]any)
	if evCreate.ArtifactID != artID || payloadCreate["artifactTitle"] != "Activity Landing" || evCreate.Actor == nil || evCreate.Actor.AgentLabel != "codex 7" {
		t.Fatalf("unexpected create activity event: %+v", evCreate)
	}

	a.jsonRequest(http.MethodDelete, "/api/artifacts/"+artID, nil, agentHdrs, http.StatusOK)
	evDel := waitActivity("artifact.delete")
	if evDel.ArtifactID != artID {
		t.Fatalf("unexpected artifact.delete activity event: %+v", evDel)
	}

	a.jsonRequest(http.MethodPost, "/api/artifacts/"+artID+"/restore", map[string]any{}, agentHdrs, http.StatusOK)
	evRestore := waitActivity("artifact.restore")
	if evRestore.ArtifactID != artID {
		t.Fatalf("unexpected artifact.restore activity event: %+v", evRestore)
	}
}
