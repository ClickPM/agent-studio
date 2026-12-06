package daemon

import (
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/agent-studio/studio/internal/types"
	"github.com/fsnotify/fsnotify"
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

func (s *Server) addWatch(artifact *types.Artifact) error {
	if artifact == nil {
		return nil
	}
	root, err := filepath.EvalSymlinks(artifact.RootDir)
	if err != nil {
		return err
	}
	s.watchMu.Lock()
	defer s.watchMu.Unlock()
	if _, exists := s.watched[root]; exists {
		return nil
	}
	if err := s.watcher.Add(root); err != nil {
		return err
	}
	s.watched[root] = artifact.ID
	return nil
}

func (s *Server) removeWatch(root string) {
	resolved, err := filepath.EvalSymlinks(root)
	if err != nil {
		resolved = filepath.Clean(root)
	}
	s.watchMu.Lock()
	defer s.watchMu.Unlock()
	if _, exists := s.watched[resolved]; exists {
		_ = s.watcher.Remove(resolved)
		delete(s.watched, resolved)
	}
}

func (s *Server) watchFiles() {
	pending := make(map[string]map[string]struct{})
	var timer *time.Timer
	var timerC <-chan time.Time
	flush := func() {
		if timer != nil {
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
		}
		timerC = nil
		roots := make([]string, 0, len(pending))
		for root := range pending {
			roots = append(roots, root)
		}
		sort.Strings(roots)
		for _, root := range roots {
			s.watchMu.Lock()
			id := s.watched[root]
			s.watchMu.Unlock()
			if id == "" {
				delete(pending, root)
				continue
			}
			paths := make([]string, 0, len(pending[root]))
			for path := range pending[root] {
				paths = append(paths, path)
			}
			sort.Strings(paths)
			s.emit("files.changed", id, map[string]any{"paths": paths})
			delete(pending, root)
		}
	}
	for {
		select {
		case event, ok := <-s.watcher.Events:
			if !ok {
				if timer != nil {
					timer.Stop()
				}
				return
			}
			if event.Op&(fsnotify.Remove|fsnotify.Rename) != 0 {
				// Removed children still represent a meaningful artifact change.
				// Root removal is handled by deleteArtifact.
			}
			root := filepath.Clean(event.Name)
			s.watchMu.Lock()
			id := s.watched[root]
			s.watchMu.Unlock()
			if id == "" {
				// fsnotify reports children. Find the longest watched ancestor.
				s.watchMu.Lock()
				best := ""
				for candidate, candidateID := range s.watched {
					if rel, err := filepath.Rel(candidate, root); err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && len(candidate) > len(best) {
						best, id = candidate, candidateID
					}
				}
				s.watchMu.Unlock()
				if best == "" {
					continue
				}
				root = best
			}
			rel, err := filepath.Rel(root, event.Name)
			if err != nil {
				continue
			}
			if pending[root] == nil {
				pending[root] = make(map[string]struct{})
			}
			pending[root][filepath.ToSlash(rel)] = struct{}{}
			if timer == nil {
				timer = time.NewTimer(150 * time.Millisecond)
			} else {
				if !timer.Stop() {
					select {
					case <-timer.C:
					default:
					}
				}
				timer.Reset(150 * time.Millisecond)
			}
			timerC = timer.C
		case <-timerC:
			flush()
		}
	}
}
