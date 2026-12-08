package daemon

import (
	"encoding/json"
	"log"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/artifact-studio/studio/internal/types"
	"github.com/artifact-studio/studio/internal/versioning"
	"github.com/gorilla/websocket"
)

const (
	maxWSClientIDLen = 128
	maxWSPathLen     = 2048
)

// WSClientState tracks per-connection workbench presence reported by hello and
// state client messages (§8).
type WSClientState struct {
	ClientID      string    `json:"clientId"`
	Follow        bool      `json:"follow"`
	Path          string    `json:"path"`
	Visible       bool      `json:"visible"`
	Focused       bool      `json:"focused"`
	LastFocusedAt time.Time `json:"lastFocusedAt"`
	seq           uint64
}

type eventHub struct {
	mu      sync.RWMutex
	clients map[*eventClient]*WSClientState
	nextSeq uint64
	now     func() time.Time
	closed  bool
}

type eventClient struct {
	conn *websocket.Conn
	send chan []byte
	mu   sync.Mutex
}

func newEventHub() *eventHub {
	return &eventHub{
		clients: make(map[*eventClient]*WSClientState),
		now:     time.Now,
	}
}

func (h *eventHub) Add(client *eventClient) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		return false
	}
	h.nextSeq++
	h.clients[client] = &WSClientState{seq: h.nextSeq}
	return true
}

func (h *eventHub) Remove(client *eventClient) {
	h.mu.Lock()
	if _, ok := h.clients[client]; ok {
		delete(h.clients, client)
		close(client.send)
	}
	h.mu.Unlock()
}

// ClientCount reports the number of connected WebSocket clients in the registry.
func (h *eventHub) ClientCount() int {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return len(h.clients)
}

// ClientStates returns a snapshot of all registered client states.
func (h *eventHub) ClientStates() []WSClientState {
	h.mu.RLock()
	defer h.mu.RUnlock()
	out := make([]WSClientState, 0, len(h.clients))
	for _, st := range h.clients {
		if st != nil {
			out = append(out, *st)
		}
	}
	return out
}

func (h *eventHub) nowTime() time.Time {
	if h.now != nil {
		return h.now().UTC()
	}
	return time.Now().UTC()
}

func validWSClientPath(raw string) bool {
	if raw == "" {
		return true
	}
	if len(raw) > maxWSPathLen || !strings.HasPrefix(raw, "/") || strings.HasPrefix(raw, "//") {
		return false
	}
	for i := 0; i < len(raw); i++ {
		if raw[i] < 0x20 || raw[i] == 0x7f {
			return false
		}
	}
	return true
}

func validWSClientID(raw string) bool {
	if raw == "" || len(raw) > maxWSClientIDLen {
		return false
	}
	for i := 0; i < len(raw); i++ {
		if raw[i] < 0x20 || raw[i] == 0x7f {
			return false
		}
	}
	return true
}

// HandleClientMessage parses and validates a client→server WebSocket message
// (§8: hello, state) and updates the in-memory registry. Malformed JSON,
// invalid fields, and unknown message types are ignored without closing the
// connection.
func (h *eventHub) HandleClientMessage(client *eventClient, raw []byte) {
	var envelope struct {
		Type string `json:"type"`
	}
	if err := json.Unmarshal(raw, &envelope); err != nil {
		log.Printf("daemon: ws ignoring malformed client JSON: %v", err)
		return
	}
	switch envelope.Type {
	case "hello":
		var msg struct {
			ClientID string `json:"clientId"`
			Follow   *bool  `json:"follow"`
			Path     string `json:"path"`
			Visible  *bool  `json:"visible"`
			Focused  *bool  `json:"focused"`
		}
		if err := json.Unmarshal(raw, &msg); err != nil {
			log.Printf("daemon: ws ignoring invalid hello payload: %v", err)
			return
		}
		if !validWSClientID(msg.ClientID) || !validWSClientPath(msg.Path) {
			log.Printf("daemon: ws ignoring invalid hello fields (clientId=%q path=%q)", msg.ClientID, msg.Path)
			return
		}
		now := h.nowTime()
		h.mu.Lock()
		if st, ok := h.clients[client]; ok && st != nil {
			h.nextSeq++
			st.seq = h.nextSeq
			st.ClientID = msg.ClientID
			if msg.Follow != nil {
				st.Follow = *msg.Follow
			}
			st.Path = msg.Path
			if msg.Visible != nil {
				st.Visible = *msg.Visible
			}
			if msg.Focused != nil {
				st.Focused = *msg.Focused
				if *msg.Focused {
					st.LastFocusedAt = now
				}
			}
		}
		h.mu.Unlock()
	case "state":
		var msg struct {
			Follow  *bool   `json:"follow"`
			Path    *string `json:"path"`
			Visible *bool   `json:"visible"`
			Focused *bool   `json:"focused"`
		}
		if err := json.Unmarshal(raw, &msg); err != nil {
			log.Printf("daemon: ws ignoring invalid state payload: %v", err)
			return
		}
		if msg.Path != nil && !validWSClientPath(*msg.Path) {
			log.Printf("daemon: ws ignoring invalid state path %q", *msg.Path)
			return
		}
		now := h.nowTime()
		h.mu.Lock()
		if st, ok := h.clients[client]; ok && st != nil {
			h.nextSeq++
			st.seq = h.nextSeq
			if msg.Follow != nil {
				st.Follow = *msg.Follow
			}
			if msg.Path != nil {
				st.Path = *msg.Path
			}
			if msg.Visible != nil {
				st.Visible = *msg.Visible
			}
			if msg.Focused != nil {
				st.Focused = *msg.Focused
				if *msg.Focused {
					st.LastFocusedAt = now
				}
			}
		}
		h.mu.Unlock()
	default:
		log.Printf("daemon: ws ignoring unknown client message type %q", envelope.Type)
	}
}

func (h *eventHub) enqueue(client *eventClient, payload []byte) {
	select {
	case client.send <- payload:
	default:
		// A slow client must never block artifact mutations. Dropping its
		// oldest queued event leaves it able to receive the next state change.
		select {
		case <-client.send:
		default:
		}
		select {
		case client.send <- payload:
		default:
		}
	}
}

func stripPathQuery(raw string) string {
	if i := strings.IndexAny(raw, "?#"); i >= 0 {
		raw = raw[:i]
	}
	if len(raw) > 1 {
		raw = strings.TrimRight(raw, "/")
	}
	return raw
}

// FollowingTarget describes the result of checking connected WS clients for
// presenter rule 1 (§8).
type FollowingTarget struct {
	ClientCount    int
	HasFollower    bool
	AlreadyVisible bool
	Sent           bool
	TargetClientID string
}

func clientMoreRecentlyFocused(candidate, current *WSClientState) bool {
	if current == nil {
		return true
	}
	if !candidate.LastFocusedAt.Equal(current.LastFocusedAt) {
		return candidate.LastFocusedAt.After(current.LastFocusedAt)
	}
	if candidate.Focused != current.Focused {
		return candidate.Focused
	}
	if candidate.Visible != current.Visible {
		return candidate.Visible
	}
	return candidate.seq > current.seq
}

// PresentToFollowing selects the most recently focused connected client with
// follow=true. If its path (ignoring query string) already equals targetPath,
// no navigate message is sent (preserving query state like ?panel=history).
// Otherwise, a targeted workbench.navigate event is enqueued only to that client.
func (h *eventHub) PresentToFollowing(targetPath, reason, projectID, artifactID string, actor *types.EventActor) FollowingTarget {
	h.mu.RLock()
	defer h.mu.RUnlock()
	if h.closed || len(h.clients) == 0 {
		return FollowingTarget{}
	}
	res := FollowingTarget{ClientCount: len(h.clients)}
	var bestClient *eventClient
	var bestState *WSClientState
	for client, st := range h.clients {
		if st == nil || !st.Follow {
			continue
		}
		if clientMoreRecentlyFocused(st, bestState) {
			bestClient = client
			bestState = st
		}
	}
	if bestClient == nil || bestState == nil {
		return res
	}
	res.HasFollower = true
	res.TargetClientID = bestState.ClientID
	if stripPathQuery(bestState.Path) == stripPathQuery(targetPath) {
		res.AlreadyVisible = true
		return res
	}
	payload, err := marshalEvent(types.Event{
		Type:       "workbench.navigate",
		ProjectID:  projectID,
		ArtifactID: artifactID,
		Actor:      actor,
		Payload: map[string]any{
			"path":   targetPath,
			"reason": reason,
		},
		Timestamp: h.nowTime().UnixMilli(),
	})
	if err != nil {
		log.Printf("daemon: ws marshal workbench.navigate: %v", err)
		return res
	}
	h.enqueue(bestClient, payload)
	res.Sent = true
	return res
}

func (h *eventHub) Broadcast(event types.Event) {
	payload, err := marshalEvent(event)
	if err != nil {
		return
	}
	h.mu.RLock()
	defer h.mu.RUnlock()
	if h.closed {
		return
	}
	for client := range h.clients {
		h.enqueue(client, payload)
	}
}

func (h *eventHub) Close() {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		return
	}
	h.closed = true
	for client := range h.clients {
		close(client.send)
		_ = client.conn.Close()
		delete(h.clients, client)
	}
}

func (c *eventClient) writeLoop() {
	for payload := range c.send {
		_ = c.conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
		c.mu.Lock()
		err := c.conn.WriteMessage(websocket.TextMessage, payload)
		c.mu.Unlock()
		if err != nil {
			_ = c.conn.Close()
			return
		}
	}
}

func (s *Server) onVersionCommit(res *versioning.CommitResult) {
	if res == nil || res.Unchanged || res.Artifact == nil || res.Version == nil {
		return
	}
	now := time.Now().UnixMilli()
	s.hub.Broadcast(types.Event{
		Type:       "version.created",
		ProjectID:  res.Artifact.ProjectID,
		ArtifactID: res.Artifact.ID,
		Actor: &types.EventActor{
			Actor:      res.Version.Actor,
			TokenName:  res.Version.TokenName,
			AgentLabel: res.Version.AgentLabel,
		},
		Payload: map[string]any{
			"artifact": res.Artifact,
			"version":  res.Version,
		},
		Timestamp: now,
	})
	paths := make([]string, 0, len(res.Version.Changes.Added)+len(res.Version.Changes.Modified)+len(res.Version.Changes.Deleted))
	paths = append(paths, res.Version.Changes.Added...)
	paths = append(paths, res.Version.Changes.Modified...)
	paths = append(paths, res.Version.Changes.Deleted...)
	sort.Strings(paths)
	s.hub.Broadcast(types.Event{
		Type:       "files.changed",
		ProjectID:  res.Artifact.ProjectID,
		ArtifactID: res.Artifact.ID,
		Payload: map[string]any{
			"paths":   paths,
			"version": res.Version.Number,
		},
		Timestamp: now,
	})
	s.emitVersionActivity(res)
}
