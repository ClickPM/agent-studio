package daemon

import (
	"sort"
	"sync"
	"time"

	"github.com/agent-studio/studio/internal/types"
	"github.com/agent-studio/studio/internal/versioning"
	"github.com/gorilla/websocket"
)

type eventHub struct {
	mu      sync.RWMutex
	clients map[*eventClient]struct{}
	closed  bool
}

type eventClient struct {
	conn *websocket.Conn
	send chan []byte
	mu   sync.Mutex
}

func newEventHub() *eventHub { return &eventHub{clients: make(map[*eventClient]struct{})} }

func (h *eventHub) Add(client *eventClient) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		return false
	}
	h.clients[client] = struct{}{}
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

func (h *eventHub) ClientCount() int {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return len(h.clients)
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
}
