// Package daemon implements Agent Studio's local HTTP, WebSocket, versioned
// persistence, browser-rendering, and export service.
package daemon

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/agent-studio/studio/internal/blobstore"
	"github.com/agent-studio/studio/internal/browser"
	"github.com/agent-studio/studio/internal/exporters"
	"github.com/agent-studio/studio/internal/registry"
	"github.com/agent-studio/studio/internal/store"
	"github.com/agent-studio/studio/internal/types"
	"github.com/agent-studio/studio/internal/versioning"
	"github.com/go-chi/chi/v5"
)

const Version = "0.1.0"

// Browser is the complete rendering surface used by the daemon. Implementations
// must be safe for concurrent use; the default lazyBrowser launches Chrome only
// when one of these methods is called.
type Browser interface {
	exporters.BrowserRenderer
	TasteExtract(ctx context.Context, targetURL string) (browser.TasteProfile, error)
}

// Config configures a Server. Empty values select the documented defaults.
// Browser and BrowserFactory are injectable for tests and embedders.
type Config struct {
	HomeDir        string
	Addr           string
	Browser        Browser
	BrowserFactory func(context.Context) (Browser, error)
}

// Server owns the local daemon's resources. Handler may be used without Start,
// which is useful for tests and for embedding the API in another HTTP server.
type Server struct {
	homeDir    string
	addr       string
	homeLock   *homeLock
	store      *store.Store
	blobs      *blobstore.Store
	versioning *versioning.Service
	registry   *registry.Registry
	exporter   *exporters.Manager
	browser    Browser

	httpServer  *http.Server
	handlerOnce sync.Once
	handler     http.Handler
	hub         *eventHub

	mu        sync.Mutex
	started   bool
	closed    bool
	listener  net.Listener
	closeOnce sync.Once
	closeErr  error
}

// New acquires the exclusive home lock, opens the studio v2 store (migrating v1
// homes automatically), initializes versioning, and repairs stale work trees.
// It never launches a browser.
func New(cfg Config) (*Server, error) {
	homeDir, err := resolveHome(cfg.HomeDir)
	if err != nil {
		return nil, err
	}
	addr := strings.TrimSpace(cfg.Addr)
	if addr == "" {
		addr = "127.0.0.1:4810"
	}
	lock, err := acquireHomeLock(homeDir)
	if err != nil {
		return nil, err
	}
	index, err := store.New(homeDir)
	if err != nil {
		_ = lock.Release()
		return nil, err
	}
	blobs, err := blobstore.New(homeDir)
	if err != nil {
		_ = index.Close()
		_ = lock.Release()
		return nil, err
	}
	vers, err := versioning.New(versioning.Config{Store: index, Blobs: blobs})
	if err != nil {
		_ = index.Close()
		_ = lock.Release()
		return nil, err
	}
	catalogue := registry.NewRegistry()
	if err := catalogue.LoadCustomTypes(homeDir); err != nil {
		_ = index.Close()
		_ = lock.Release()
		return nil, err
	}
	if err := vers.RepairAll(context.Background()); err != nil {
		_ = index.Close()
		_ = lock.Release()
		return nil, err
	}
	renderer := cfg.Browser
	if renderer == nil {
		renderer = &lazyBrowser{factory: cfg.BrowserFactory}
	}
	s := &Server{
		homeDir:    homeDir,
		addr:       addr,
		homeLock:   lock,
		store:      index,
		blobs:      blobs,
		versioning: vers,
		registry:   catalogue,
		exporter:   exporters.NewManager(renderer),
		browser:    renderer,
		hub:        newEventHub(),
	}
	vers.SetOnCommit(s.onVersionCommit)
	s.httpServer = &http.Server{
		Handler:           s.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       90 * time.Second,
		MaxHeaderBytes:    1 << 20,
	}
	s.handler = s.httpServer.Handler
	return s, nil
}

// HomeDir returns the absolute studio home directory.
func (s *Server) HomeDir() string { return s.homeDir }

// Addr returns the bound listen address. After Start it contains the actual
// port, including when Config.Addr used :0.
func (s *Server) Addr() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.addr
}

// URL returns the loopback URL suitable for browsers and MCP clients.
func (s *Server) URL() string {
	addr := s.Addr()
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return "http://" + addr
	}
	if host == "" || host == "0.0.0.0" || host == "::" {
		host = "127.0.0.1"
	}
	return "http://" + net.JoinHostPort(host, port)
}

// Handler returns the chi router. It is fully functional before Start.
func (s *Server) Handler() http.Handler {
	s.handlerOnce.Do(func() { s.handler = s.routes() })
	return s.handler
}

// Start listens and serves until ctx is cancelled or the HTTP server fails.
// Shutdown is graceful and all daemon resources are closed before return.
func (s *Server) Start(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return errors.New("daemon: server is closed")
	}
	if s.started {
		s.mu.Unlock()
		return errors.New("daemon: server is already started")
	}
	listener, err := net.Listen("tcp", s.addr)
	if err != nil {
		s.mu.Unlock()
		return fmt.Errorf("daemon: listen %s: %w", s.addr, err)
	}
	s.listener = listener
	s.addr = listener.Addr().String()
	s.started = true
	s.mu.Unlock()

	serveErrors := make(chan error, 1)
	go func() { serveErrors <- s.httpServer.Serve(listener) }()
	select {
	case <-ctx.Done():
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := s.httpServer.Shutdown(shutdownCtx); err != nil {
			_ = s.httpServer.Close()
		}
		serveErr := <-serveErrors
		_ = s.Close()
		if serveErr != nil && !errors.Is(serveErr, http.ErrServerClosed) {
			return serveErr
		}
		return ctx.Err()
	case serveErr := <-serveErrors:
		_ = s.Close()
		if errors.Is(serveErr, http.ErrServerClosed) {
			return nil
		}
		return serveErr
	}
}

// Close releases the listener, browser, WebSocket clients, store, and home lock.
// It is idempotent and safe for concurrent use.
func (s *Server) Close() error {
	s.closeOnce.Do(func() {
		s.mu.Lock()
		s.closed = true
		listener := s.listener
		s.mu.Unlock()
		if listener != nil {
			_ = listener.Close()
		}
		_ = s.httpServer.Close()
		s.hub.Close()
		if closer, ok := s.browser.(interface{ Close() error }); ok {
			s.closeErr = errors.Join(s.closeErr, closer.Close())
		}
		s.closeErr = errors.Join(s.closeErr, s.store.Close())
		s.closeErr = errors.Join(s.closeErr, s.homeLock.Release())
	})
	return s.closeErr
}

func resolveHome(value string) (string, error) {
	if strings.TrimSpace(value) == "" {
		value = os.Getenv("STUDIO_HOME")
	}
	if strings.TrimSpace(value) == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", fmt.Errorf("daemon: resolve user home: %w", err)
		}
		value = filepath.Join(home, ".agent-studio")
	}
	absolute, err := filepath.Abs(value)
	if err != nil {
		return "", fmt.Errorf("daemon: resolve studio home: %w", err)
	}
	if err := os.MkdirAll(filepath.Join(absolute, "artifacts"), 0o755); err != nil {
		return "", fmt.Errorf("daemon: create studio home: %w", err)
	}
	return filepath.Clean(absolute), nil
}

func (s *Server) routes() chi.Router {
	r := chi.NewRouter()
	r.Use(requestLogger)
	r.Get("/healthz", s.healthz)
	r.Get("/api/health", s.health)
	r.Get("/api/types", s.listTypes)
	r.Post("/api/types/import-claude", s.importClaudeType)
	r.Get("/api/comments/pending", s.pendingComments)
	r.Get("/api/artifacts", s.listArtifacts)
	r.Post("/api/artifacts", s.createArtifact)
	r.Get("/api/artifacts/{id}", s.getArtifact)
	r.Patch("/api/artifacts/{id}", s.updateArtifact)
	r.Delete("/api/artifacts/{id}", s.deleteArtifact)
	r.Get("/api/artifacts/{id}/files", s.listFiles)
	r.Get("/api/artifacts/{id}/file", s.getFile)
	r.Put("/api/artifacts/{id}/file", s.putFile)
	r.Post("/api/artifacts/{id}/dc/patch", s.patchDC)
	r.Get("/files/{id}/*", s.serveArtifactFile)
	r.Get("/files/{id}", s.serveArtifactFile)
	r.Get("/api/artifacts/{id}/data", s.getData)
	r.Put("/api/artifacts/{id}/data", s.setData)
	r.Patch("/api/artifacts/{id}/data", s.patchData)
	r.Delete("/api/artifacts/{id}/data", s.deleteData)
	r.Post("/api/artifacts/{id}/data/batch", s.batchData)
	r.Post("/api/artifacts/{id}/sheets/eval", s.evalSheet)
	r.Post("/api/artifacts/{id}/sheets/import-csv", s.importCSV)
	r.Get("/api/artifacts/{id}/comments", s.listComments)
	r.Post("/api/artifacts/{id}/comments", s.addComment)
	r.Post("/api/artifacts/{id}/comments/{commentId}/reply", s.replyComment)
	r.Post("/api/artifacts/{id}/comments/{commentId}/resolve", s.resolveComment)
	r.Post("/api/artifacts/{id}/check", s.checkArtifact)
	r.Post("/api/artifacts/{id}/design-system/generate", s.generateDesignSystem)
	r.Post("/api/artifacts/{id}/design-system/install", s.installDesignSystem)
	r.Post("/api/artifacts/{id}/taste", s.tasteArtifact)
	r.Post("/api/artifacts/{id}/snapshot", s.snapshotArtifact)
	r.Post("/api/artifacts/{id}/export", s.exportArtifact)
	r.Get("/api/artifacts/{id}/export/download", s.downloadExport)
	r.Get("/ws", s.websocket)
	r.Get("/*", s.serveUI)
	r.Head("/*", s.serveUI)
	r.NotFound(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/") {
			writeError(w, http.StatusNotFound, "not_found", "API route not found")
			return
		}
		http.NotFound(w, r)
	})
	return r
}

func (s *Server) emit(eventType, artifactID string, payload any) {
	s.hub.Broadcast(types.Event{Type: eventType, ArtifactID: artifactID, Payload: payload, Timestamp: time.Now().UnixMilli()})
}
