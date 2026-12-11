// Package daemon implements Artifact Studio's local/remote HTTP, WebSocket,
// authentication, content-origin isolation, versioned persistence,
// browser-rendering, and export service.
package daemon

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/artifact-studio/studio/internal/auth"
	"github.com/artifact-studio/studio/internal/blobstore"
	"github.com/artifact-studio/studio/internal/browser"
	"github.com/artifact-studio/studio/internal/exporters"
	"github.com/artifact-studio/studio/internal/homedir"
	"github.com/artifact-studio/studio/internal/registry"
	"github.com/artifact-studio/studio/internal/store"
	"github.com/artifact-studio/studio/internal/types"
	"github.com/artifact-studio/studio/internal/versioning"
	"github.com/go-chi/chi/v5"
	mcpserver "github.com/mark3labs/mcp-go/server"
)

const Version = "0.1.0"

const (
	ModeLocal  = "local"
	ModeRemote = "remote"

	OpenBrowserAuto  = "auto"
	OpenBrowserNever = "never"
)

// Browser is the complete rendering surface used by the daemon. Implementations
// must be safe for concurrent use; the default lazyBrowser launches Chrome only
// when one of these methods is called.
type Browser interface {
	exporters.BrowserRenderer
	TasteExtract(ctx context.Context, targetURL string) (browser.TasteProfile, error)
}

// Config configures a Server. Empty values select the documented defaults.
// Browser, BrowserFactory, and Now are injectable for tests and embedders.
type Config struct {
	HomeDir         string
	Addr            string
	Mode            string             // "local" (default) | "remote"
	OpenBrowser     string             // "auto" (default in local) | "never" (forced in remote)
	Opener          func(string) error // optional browser opener override for tests
	PublicURL       string             // required in remote mode; auto-derived in local mode
	ContentURL      string             // required in remote mode; auto-derived in local mode
	MaxBlobBytes    int64              // maximum size of a single blob (default blobstore.DefaultMaxSize)
	MaxRequestBytes int64              // maximum JSON request body bytes (default DefaultMaxRequestBytes)
	IdleTimeout     time.Duration      // optional clean idle exit duration (0 disables)
	GCInterval      time.Duration      // optional background GC interval (defaults to 6h)
	Now             func() time.Time
	Browser         Browser
	BrowserFactory  func(context.Context) (Browser, error)
}

// Server owns the daemon's resources. Handler may be used without Start,
// which is useful for tests and for embedding the API in another HTTP server.
type Server struct {
	homeDir          string
	mode             string
	maxRequestBytes  int64
	idleTimeout      time.Duration
	gcInterval       time.Duration
	now              func() time.Time
	lastActivity     atomic.Int64
	gcMu             sync.Mutex
	shutdownCh       chan struct{}
	shutdownOnce     sync.Once
	homeLock         *homeLock
	store            *store.Store
	blobs            *blobstore.Store
	auth             *auth.Service
	versioning       *versioning.Service
	registry         *registry.Registry
	exporter         *exporters.Manager
	shareExportSlots chan struct{}
	browser          Browser
	presenter        *presenter

	explicitURLs bool

	httpServer    *http.Server
	handlerOnce   sync.Once
	handler       http.Handler
	appRouter     chi.Router
	contentRouter http.Handler
	hub           *eventHub
	mcpOnce       sync.Once
	mcpHTTP       *mcpserver.StreamableHTTPServer
	mcpSessions   sync.Map // sessionID -> sanitized clientInfo agentLabel

	renderMu       sync.Mutex
	renderListener net.Listener
	renderServer   *http.Server
	renderAddr     string

	mu          sync.RWMutex
	addr        string
	publicSpec  *auth.OriginSpec
	contentSpec *auth.OriginSpec
	started     bool
	closed      bool
	listener    net.Listener
	readyCh     chan struct{}
	readyOnce   sync.Once
	closeOnce   sync.Once
	closeErr    error
}

// New acquires the exclusive home lock, opens the studio v2 store (migrating v1
// homes automatically), bootstraps auth secrets, initializes versioning, and
// repairs stale work trees. It never launches a browser.
func New(cfg Config) (*Server, error) {
	mode := strings.ToLower(strings.TrimSpace(cfg.Mode))
	if mode == "" {
		mode = ModeLocal
	}
	if mode != ModeLocal && mode != ModeRemote {
		return nil, fmt.Errorf("daemon: unsupported --mode %q (expected %q or %q)", cfg.Mode, ModeLocal, ModeRemote)
	}

	openBrowser := strings.ToLower(strings.TrimSpace(cfg.OpenBrowser))
	if openBrowser == "" {
		if mode == ModeRemote {
			openBrowser = OpenBrowserNever
		} else {
			openBrowser = OpenBrowserAuto
		}
	}
	if openBrowser != OpenBrowserAuto && openBrowser != OpenBrowserNever {
		return nil, fmt.Errorf("daemon: unsupported --open-browser %q (expected %q or %q)", cfg.OpenBrowser, OpenBrowserAuto, OpenBrowserNever)
	}
	if mode == ModeRemote {
		openBrowser = OpenBrowserNever
	}

	addr := strings.TrimSpace(cfg.Addr)
	if addr == "" {
		if mode == ModeRemote {
			addr = "0.0.0.0:4810"
		} else {
			addr = "127.0.0.1:4810"
		}
	}

	var pubSpec, contentSpec *auth.OriginSpec
	explicitURLs := false

	switch mode {
	case ModeRemote:
		if strings.TrimSpace(cfg.PublicURL) == "" {
			return nil, errors.New("daemon: remote mode requires --public-url and --content-url")
		}
		if strings.TrimSpace(cfg.ContentURL) == "" {
			return nil, errors.New("daemon: remote mode requires --content-url (distinct from --public-url)")
		}
		var err error
		pubSpec, err = auth.ParseOriginURL(cfg.PublicURL)
		if err != nil {
			return nil, fmt.Errorf("daemon: invalid --public-url: %w", err)
		}
		contentSpec, err = auth.ParseOriginURL(cfg.ContentURL)
		if err != nil {
			return nil, fmt.Errorf("daemon: invalid --content-url: %w", err)
		}
		if auth.OriginsEqual(pubSpec, contentSpec) {
			return nil, fmt.Errorf("daemon: remote mode requires distinct public and content origins (content origin %s cannot equal public origin %s)", contentSpec.Origin, pubSpec.Origin)
		}
		if auth.SameHostDifferentPort(pubSpec, contentSpec) {
			log.Printf("WARNING: content origin %s shares host with public origin %s; use distinct hostnames in production", contentSpec.Origin, pubSpec.Origin)
		}
		explicitURLs = true
	case ModeLocal:
		if strings.TrimSpace(cfg.PublicURL) != "" || strings.TrimSpace(cfg.ContentURL) != "" {
			if strings.TrimSpace(cfg.PublicURL) == "" || strings.TrimSpace(cfg.ContentURL) == "" {
				return nil, errors.New("daemon: --public-url and --content-url must both be set when overriding local origins")
			}
			var err error
			pubSpec, err = auth.ParseOriginURL(cfg.PublicURL)
			if err != nil {
				return nil, fmt.Errorf("daemon: invalid --public-url: %w", err)
			}
			contentSpec, err = auth.ParseOriginURL(cfg.ContentURL)
			if err != nil {
				return nil, fmt.Errorf("daemon: invalid --content-url: %w", err)
			}
			if auth.OriginsEqual(pubSpec, contentSpec) {
				return nil, fmt.Errorf("daemon: content origin %s cannot equal public origin %s", contentSpec.Origin, pubSpec.Origin)
			}
			explicitURLs = true
		} else {
			pubSpec, contentSpec = deriveLocalSpecs(addr)
		}
	}

	homeDir, err := resolveHome(cfg.HomeDir)
	if err != nil {
		return nil, err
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
	authSvc, err := auth.New(auth.Config{
		Store:   index,
		HomeDir: homeDir,
		Mode:    mode,
		Now:     cfg.Now,
	})
	if err != nil {
		_ = index.Close()
		_ = lock.Release()
		return nil, err
	}
	maxBlobBytes := cfg.MaxBlobBytes
	if maxBlobBytes <= 0 {
		maxBlobBytes = blobstore.DefaultMaxSize
	}
	maxRequestBytes := cfg.MaxRequestBytes
	if maxRequestBytes <= 0 {
		maxRequestBytes = DefaultMaxRequestBytes
	}
	blobs, err := blobstore.NewWithMaxSize(homeDir, maxBlobBytes)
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
	hub := newEventHub()
	s := &Server{
		homeDir:          homeDir,
		mode:             mode,
		maxRequestBytes:  maxRequestBytes,
		idleTimeout:      cfg.IdleTimeout,
		gcInterval:       cfg.GCInterval,
		now:              cfg.Now,
		shutdownCh:       make(chan struct{}),
		addr:             addr,
		homeLock:         lock,
		store:            index,
		blobs:            blobs,
		auth:             authSvc,
		versioning:       vers,
		registry:         catalogue,
		exporter:         exporters.NewManager(renderer),
		shareExportSlots: make(chan struct{}, 2),
		browser:          renderer,
		explicitURLs:     explicitURLs,
		publicSpec:       pubSpec,
		contentSpec:      contentSpec,
		hub:              hub,
		readyCh:          make(chan struct{}),
	}
	s.presenter = newPresenter(presenterConfig{
		hub:          hub,
		auth:         authSvc,
		publicOrigin: s.PublicOrigin,
		mode:         mode,
		openBrowser:  openBrowser,
		opener:       cfg.Opener,
	})
	s.touchActivity()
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

func deriveLocalSpecs(addr string) (*auth.OriginSpec, *auth.OriginSpec) {
	_, port, err := net.SplitHostPort(strings.TrimSpace(addr))
	if err != nil || port == "" || port == "0" {
		return nil, nil
	}
	pub, err1 := auth.ParseOriginURL("http://127.0.0.1:" + port)
	content, err2 := auth.ParseOriginURL("http://localhost:" + port)
	if err1 != nil || err2 != nil {
		return nil, nil
	}
	return pub, content
}

// HomeDir returns the absolute studio home directory.
func (s *Server) HomeDir() string { return s.homeDir }

// Mode returns the deployment mode ("local" or "remote").
func (s *Server) Mode() string { return s.mode }

// Auth returns the authentication service (used by tests and embedders).
func (s *Server) Auth() *auth.Service { return s.auth }

// Started returns a channel closed once Start binds its listening socket.
func (s *Server) Started() <-chan struct{} { return s.readyCh }

// Addr returns the bound listen address. After Start it contains the actual
// port, including when Config.Addr used :0.
func (s *Server) Addr() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.addr
}

// BindLocalAddr updates the server's active listen address and (in local mode
// without explicit URLs) derives public/content origins from its port. This is
// called automatically by Start and may also be called by tests embedding
// Handler() in httptest.NewServer.
func (s *Server) BindLocalAddr(addr string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.addr = addr
	if s.mode == ModeLocal && !s.explicitURLs {
		pub, content := deriveLocalSpecs(addr)
		if pub == nil || content == nil {
			return fmt.Errorf("daemon: cannot derive local origins from addr %q", addr)
		}
		s.publicSpec = pub
		s.contentSpec = content
	}
	return nil
}

// URL returns the public base URL suitable for browsers, CLI, and MCP clients.
func (s *Server) URL() string {
	if origin := s.PublicOrigin(); origin != "" {
		return origin
	}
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

// ContentURL returns the canonical content origin URL.
func (s *Server) ContentURL() string {
	return s.ContentOrigin()
}

// PublicOrigin returns the canonical public origin string.
func (s *Server) PublicOrigin() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.publicSpec == nil {
		return ""
	}
	return s.publicSpec.Origin
}

// ContentOrigin returns the canonical content origin string.
func (s *Server) ContentOrigin() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.contentSpec == nil {
		return ""
	}
	return s.contentSpec.Origin
}

func (s *Server) isPublicHTTPS() bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.publicSpec != nil && s.publicSpec.IsHTTPS
}

func (s *Server) originSpecs() (*auth.OriginSpec, *auth.OriginSpec) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.publicSpec, s.contentSpec
}

// Handler returns the Host-routing HTTP handler. It is functional before Start
// once origins are known (configured or bound via BindLocalAddr).
func (s *Server) Handler() http.Handler {
	s.handlerOnce.Do(func() {
		s.appRouter = s.appRoutes()
		s.contentRouter = s.contentRoutes()
		s.handler = http.HandlerFunc(s.dispatchHost)
	})
	return s.handler
}

func (s *Server) nowTime() time.Time {
	if s.now != nil {
		return s.now().UTC()
	}
	return time.Now().UTC()
}

func (s *Server) requestShutdown() {
	s.shutdownOnce.Do(func() {
		if s.shutdownCh != nil {
			close(s.shutdownCh)
		}
	})
}

func (s *Server) touchActivity() {
	s.lastActivity.Store(time.Now().UnixNano())
}

func (s *Server) dispatchHost(w http.ResponseWriter, r *http.Request) {
	s.touchActivity()
	if r.URL.Path == "/healthz" && (r.Method == http.MethodGet || r.Method == http.MethodHead) {
		s.healthz(w, r)
		return
	}
	pub, content := s.originSpecs()
	if pub != nil && pub.MatchesAuthority(r.Host) {
		s.appRouter.ServeHTTP(w, r)
		return
	}
	if content != nil && content.MatchesAuthority(r.Host) {
		s.contentRouter.ServeHTTP(w, r)
		return
	}
	writeError(w, http.StatusMisdirectedRequest, "misdirected_request", "unknown host")
}

// ensureRenderListener starts the internal 127.0.0.1:0 HTTP listener mounting
// only the content router for server-side headless Chromium rendering.
func (s *Server) ensureRenderListener() (string, error) {
	s.renderMu.Lock()
	defer s.renderMu.Unlock()
	if s.renderAddr != "" {
		return s.renderAddr, nil
	}
	s.mu.RLock()
	closed := s.closed
	s.mu.RUnlock()
	if closed {
		return "", errors.New("daemon: server is closed")
	}
	// Ensure contentRouter is initialized.
	_ = s.Handler()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return "", fmt.Errorf("daemon: listen internal render listener: %w", err)
	}
	renderSrv := &http.Server{
		Handler:           s.contentRouter,
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       60 * time.Second,
		MaxHeaderBytes:    1 << 20,
	}
	s.renderListener = listener
	s.renderServer = renderSrv
	s.renderAddr = listener.Addr().String()
	go func() {
		if err := renderSrv.Serve(listener); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Printf("daemon: internal render listener stopped: %v", err)
		}
	}()
	return s.renderAddr, nil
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
	if s.mode == ModeLocal && !s.explicitURLs {
		pub, content := deriveLocalSpecs(s.addr)
		s.publicSpec = pub
		s.contentSpec = content
	}
	s.started = true
	s.readyOnce.Do(func() { close(s.readyCh) })
	s.mu.Unlock()

	if _, err := s.ensureRenderListener(); err != nil {
		_ = s.Close()
		return err
	}

	s.touchActivity()
	runCtx, cancelRun := context.WithCancel(ctx)
	defer cancelRun()

	var shutdownRequested atomic.Bool
	go func() {
		select {
		case <-runCtx.Done():
			return
		case <-s.shutdownCh:
			shutdownRequested.Store(true)
			cancelRun()
		}
	}()

	gcInterval := s.gcInterval
	if gcInterval <= 0 {
		gcInterval = DefaultGCInterval
	}
	go func() {
		ticker := time.NewTicker(gcInterval)
		defer ticker.Stop()
		for {
			select {
			case <-runCtx.Done():
				return
			case <-ticker.C:
				res, err := s.RunGC(runCtx, DefaultGCPurgeAfter, DefaultGCBlobGrace)
				if err != nil && !errors.Is(err, context.Canceled) {
					log.Printf("daemon: periodic gc failed: %v", err)
				} else if res.PurgedArtifacts > 0 || res.DeletedBlobs > 0 {
					log.Printf("daemon: periodic gc purged %d artifacts, deleted %d blobs (%d bytes)", res.PurgedArtifacts, res.DeletedBlobs, res.FreedBytes)
				}
			}
		}
	}()

	var idleExited atomic.Bool
	if s.idleTimeout > 0 {
		interval := s.idleTimeout / 4
		if interval > time.Second {
			interval = time.Second
		}
		if interval < 25*time.Millisecond {
			interval = 25 * time.Millisecond
		}
		go func() {
			ticker := time.NewTicker(interval)
			defer ticker.Stop()
			for {
				select {
				case <-runCtx.Done():
					return
				case <-ticker.C:
					if s.hub.ClientCount() > 0 {
						s.touchActivity()
						continue
					}
					last := time.Unix(0, s.lastActivity.Load())
					if time.Since(last) >= s.idleTimeout {
						idleExited.Store(true)
						cancelRun()
						return
					}
				}
			}
		}()
	}

	serveErrors := make(chan error, 1)
	go func() { serveErrors <- s.httpServer.Serve(listener) }()
	select {
	case <-runCtx.Done():
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if s.mcpHTTP != nil {
			s.mcpHTTP.CloseSessions(shutdownCtx)
		}
		if err := s.httpServer.Shutdown(shutdownCtx); err != nil {
			_ = s.httpServer.Close()
		}
		serveErr := <-serveErrors
		_ = s.Close()
		if serveErr != nil && !errors.Is(serveErr, http.ErrServerClosed) {
			return serveErr
		}
		if idleExited.Load() || shutdownRequested.Load() {
			return nil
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

// Close releases the listeners, browser, WebSocket clients, store, and home lock.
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

		s.renderMu.Lock()
		renderListener := s.renderListener
		renderServer := s.renderServer
		s.renderListener = nil
		s.renderServer = nil
		s.renderAddr = ""
		s.renderMu.Unlock()
		if renderListener != nil {
			_ = renderListener.Close()
		}
		if renderServer != nil {
			_ = renderServer.Close()
		}

		if s.mcpHTTP != nil {
			s.mcpHTTP.CloseSessions(context.Background())
		}
		s.hub.Close()
		if closer, ok := s.browser.(interface{ Close() error }); ok {
			s.closeErr = errors.Join(s.closeErr, closer.Close())
		}
		s.closeErr = errors.Join(s.closeErr, s.store.Close())
		removeOwnDaemonMetadata(s.homeDir, os.Getpid())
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
		value = homedir.In(home)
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

func (s *Server) appRoutes() chi.Router {
	r := chi.NewRouter()
	r.Use(requestLogger)
	r.Get("/healthz", s.healthz)

	// One-time login link exchange (no existing credentials required, Origin rule 1 enforced).
	r.With(s.enforceOriginHeader).Get("/auth/login", s.authLogin)

	// Signed export/snapshot downloads (§7.3: 15-minute capability URL, directly curlable).
	r.Get("/dl/{cap}/{artifactId}/{file}", s.downloadSignedExport)
	r.Head("/dl/{cap}/{artifactId}/{file}", s.downloadSignedExport)

	// Paste-token browser login (exact public Origin + non-cross-site required).
	r.With(s.requireSameOriginWrite).Post("/api/auth/session", s.createSession)

	// Public read-only share API (no auth; GET/HEAD only).
	r.Get("/api/share/{token}", s.getSharedArtifact)
	r.Head("/api/share/{token}", s.getSharedArtifact)
	r.Get("/api/share/{token}/files", s.listSharedFiles)
	r.Head("/api/share/{token}/files", s.listSharedFiles)
	r.Get("/api/share/{token}/file", s.getSharedFile)
	r.Head("/api/share/{token}/file", s.getSharedFile)
	r.Get("/api/share/{token}/data", s.getSharedData)
	r.Head("/api/share/{token}/data", s.getSharedData)
	r.Get("/api/share/{token}/play-manifest", s.getSharedPlayManifest)
	r.Head("/api/share/{token}/play-manifest", s.getSharedPlayManifest)

	// Public agent pull share API (no auth; GET/HEAD only).
	r.Get("/api/share/{token}/pull", s.getSharePullManifest)
	r.Head("/api/share/{token}/pull", s.getSharePullManifest)
	r.Get("/api/share/{token}/pull/files/*", s.getSharePullFile)
	r.Head("/api/share/{token}/pull/files/*", s.getSharePullFile)
	r.Get("/api/share/{token}/pull/archive", s.getSharePullArchive)
	r.Head("/api/share/{token}/pull/archive", s.getSharePullArchive)
	r.Get("/api/share/{token}/pull/export/{format}", s.getSharePullExport)

	// Authenticated API, WebSocket, and MCP namespace.
	r.Group(func(r chi.Router) {
		r.Use(s.requireAuth)

		r.Get("/api/health", s.health)
		r.Get("/api/auth/whoami", s.whoami)
		r.Post("/api/auth/login-links", s.createLoginLink)
		r.Delete("/api/auth/session", s.deleteSession)

		r.Group(func(r chi.Router) {
			r.Use(s.requireAdmin)
			r.Get("/api/tokens", s.listTokens)
			r.Post("/api/tokens", s.createToken)
			r.Delete("/api/tokens/*", s.revokeToken)
			r.Post("/api/admin/gc", s.adminGC)
			r.Post("/api/admin/shutdown", s.adminShutdown)
		})

		r.Get("/api/types", s.listTypes)
		r.Post("/api/types/import-claude", s.importClaudeType)
		r.Get("/api/quickstart", s.quickstart)
		r.Post("/api/quickstart", s.quickstart)
		r.Get("/api/projects", s.listProjects)
		r.Post("/api/projects", s.createProject)
		r.Get("/api/projects/{idOrSlug}", s.getProject)
		r.Patch("/api/projects/{idOrSlug}", s.updateProject)
		r.Post("/api/blobs", s.uploadBlob)
		r.Head("/api/blobs/{sha256}", s.headBlob)
		r.Get("/api/activity", s.listActivity)
		r.Get("/api/comments/pending", s.pendingComments)
		r.Get("/api/artifacts", s.listArtifacts)
		r.Post("/api/artifacts", s.createArtifact)
		r.Get("/api/artifacts/{id}", s.getArtifact)
		r.Patch("/api/artifacts/{id}", s.updateArtifact)
		r.Delete("/api/artifacts/{id}", s.deleteArtifact)
		r.Post("/api/artifacts/{id}/restore", s.restoreArtifact)
		r.Post("/api/artifacts/{id}/versions", s.publishVersion)
		r.Get("/api/artifacts/{id}/versions", s.listVersions)
		r.Get("/api/artifacts/{id}/versions/{number}", s.getVersion)
		r.Post("/api/artifacts/{id}/edits", s.editArtifact)
		r.Post("/api/artifacts/{id}/rollback", s.rollbackArtifact)
		r.Get("/api/artifacts/{id}/diff", s.diffArtifact)
		r.Post("/api/artifacts/{id}/open", s.openArtifact)
		r.Get("/api/artifacts/{id}/content-url", s.getContentURL)
		r.Get("/api/artifacts/{id}/play-manifest", s.getPlayManifest)
		r.Head("/api/artifacts/{id}/play-manifest", s.getPlayManifest)
		r.Get("/api/artifacts/{id}/files", s.listFiles)
		r.Get("/api/artifacts/{id}/file", s.getFile)
		r.Put("/api/artifacts/{id}/file", s.putFile)
		r.Get("/api/artifacts/{id}/raw/*", s.getRawFile)
		r.Post("/api/artifacts/{id}/dc/patch", s.patchDC)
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
		r.Get("/api/artifacts/{id}/design-system", s.getDesignSystemStatus)
		r.Post("/api/artifacts/{id}/design-system/generate", s.generateDesignSystem)
		r.Post("/api/artifacts/{id}/design-system/install", s.installDesignSystem)
		r.Post("/api/artifacts/{id}/taste", s.tasteArtifact)
		r.Post("/api/taste", s.tasteURL)
		r.Post("/api/artifacts/{id}/snapshot", s.snapshotArtifact)
		r.Post("/api/artifacts/{id}/export", s.exportArtifact)
		r.Get("/api/artifacts/{id}/export/download", s.downloadExport)
		r.Post("/api/artifacts/{id}/shares", s.createShare)
		r.Get("/api/artifacts/{id}/shares", s.listShares)
		r.Delete("/api/artifacts/{id}/shares/{shareId}", s.revokeShare)
		r.HandleFunc("/api/*", func(w http.ResponseWriter, _ *http.Request) {
			writeError(w, http.StatusNotFound, "not_found", "API route not found")
		})
		r.HandleFunc("/api", func(w http.ResponseWriter, _ *http.Request) {
			writeError(w, http.StatusNotFound, "not_found", "API route not found")
		})

		r.Get("/ws", s.websocket)

		// Streamable HTTP MCP (§9.1): Bearer token required (cookie auth rejected with 401),
		// Origin rules already enforced by requireAuth.
		s.mountMCP(r)
	})

	// App host never serves artifact content bytes (/files/* or /c/* or /__studio/*).
	notFoundHandler := func(w http.ResponseWriter, _ *http.Request) {
		writeError(w, http.StatusNotFound, "not_found", "route not found")
	}
	r.HandleFunc("/files", notFoundHandler)
	r.HandleFunc("/files/*", notFoundHandler)
	r.HandleFunc("/c", notFoundHandler)
	r.HandleFunc("/c/*", notFoundHandler)
	r.HandleFunc("/__studio", notFoundHandler)
	r.HandleFunc("/__studio/*", notFoundHandler)

	// Public share Play Mode shell & dynamic PWA manifest (ShareKindView validated).
	r.Get("/s/{token}/manifest.webmanifest", s.getSharedWebManifest)
	r.Head("/s/{token}/manifest.webmanifest", s.getSharedWebManifest)
	r.Get("/s/{token}/play", s.serveSharedPlayShell)
	r.Head("/s/{token}/play", s.serveSharedPlayShell)
	r.Get("/s/{token}/play/", s.serveSharedPlayShell)
	r.Head("/s/{token}/play/", s.serveSharedPlayShell)

	// Unauthenticated SPA shell routes and static assets (§11).
	for _, spaRoute := range []string{"/", "/login", "/login/", "/p/*", "/a/*", "/s/*"} {
		r.Get(spaRoute, s.serveSPAShell)
		r.Head(spaRoute, s.serveSPAShell)
	}
	r.Get("/assets/*", s.serveUIAsset)
	r.Head("/assets/*", s.serveUIAsset)

	// Any other route requires S2 authentication before returning 404.
	r.NotFound(s.requireAuth(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/") || r.URL.Path == "/api" {
			writeError(w, http.StatusNotFound, "not_found", "API route not found")
			return
		}
		writeError(w, http.StatusNotFound, "not_found", "route not found")
	})).ServeHTTP)
	return r
}

func (s *Server) emit(eventType, artifactID string, payload any) {
	s.hub.Broadcast(types.Event{Type: eventType, ArtifactID: artifactID, Payload: payload, Timestamp: time.Now().UnixMilli()})
}
