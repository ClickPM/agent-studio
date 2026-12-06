// Package mcp exposes Agent Studio's MCP tools over stdio, delegating all
// artifact, data, comment, and rendering operations to the daemon HTTP API.
package mcp

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/agent-studio/studio/internal/browser"
	"github.com/agent-studio/studio/internal/registry"
	mcp "github.com/mark3labs/mcp-go/mcp"
	mcpserver "github.com/mark3labs/mcp-go/server"
)

const Version = "0.1.0"

type mcpCallToolRequest = mcp.CallToolRequest
type mcpCallToolResult = mcp.CallToolResult

// Browser is the renderer used by standalone TasteURL without an artifact.
// All artifact-scoped actions (including taste with applyToTokens, snapshot,
// and export) route through the daemon HTTP API.
type Browser interface {
	TasteExtract(ctx context.Context, targetURL string) (browser.TasteProfile, error)
	Close() error
}

// Config configures the stdio MCP service. DaemonURL defaults to Addr. Opener
// and DaemonStarter are injectable for tests and alternate launchers.
type Config struct {
	HomeDir        string
	Addr           string
	DaemonURL      string
	Token          string
	TokenFile      string
	Opener         func(string) error
	DaemonStarter  func(context.Context, StartConfig) error
	Browser        Browser
	BrowserFactory func(context.Context) (Browser, error)
	HTTPClient     *http.Client
}

// StartConfig describes the daemon process an MCP client asks its host to run.
type StartConfig struct {
	HomeDir string
	Addr    string
	URL     string
}

// Server owns the MCP tool registry and HTTP daemon client. It never opens
// studio.db directly.
type Server struct {
	homeDir       string
	addr          string
	daemonURL     string
	token         string
	tokenFile     string
	daemonMu      sync.RWMutex
	registry      *registry.Registry
	opener        func(string) error
	daemonStarter func(context.Context, StartConfig) error
	client        *http.Client
	mcp           *mcpserver.MCPServer

	starterMu       sync.Mutex
	lastStarterExit <-chan error

	browserMu      sync.Mutex
	browser        Browser
	browserFactory func(context.Context) (Browser, error)
	browserClosed  bool
	closeOnce      sync.Once
	closeErr       error
}

// New initializes the MCP server without opening studio.db.
func New(cfg Config) (*Server, error) {
	homeDir, err := resolveMCPHome(cfg.HomeDir)
	if err != nil {
		return nil, err
	}
	addr := strings.TrimSpace(cfg.Addr)
	if addr == "" {
		addr = "127.0.0.1:4810"
	}
	catalogue := registry.NewRegistry()
	if err := catalogue.LoadCustomTypes(homeDir); err != nil {
		return nil, err
	}
	daemonURL := strings.TrimRight(strings.TrimSpace(cfg.DaemonURL), "/")
	if daemonURL == "" {
		daemonURL = "http://" + normalizeHost(addr)
	}
	client := cfg.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: 90 * time.Second}
	}
	renderer := cfg.Browser
	if renderer == nil {
		renderer = &lazyMCPBrowser{factory: cfg.BrowserFactory}
	}
	s := &Server{
		homeDir: homeDir, addr: addr, daemonURL: daemonURL,
		token: strings.TrimSpace(cfg.Token), tokenFile: strings.TrimSpace(cfg.TokenFile),
		registry: catalogue,
		opener:   cfg.Opener, daemonStarter: cfg.DaemonStarter, client: client,
		browser: renderer, browserFactory: cfg.BrowserFactory,
	}
	s.mcp = mcpserver.NewMCPServer("agent-studio", Version,
		mcpserver.WithToolCapabilities(false),
		mcpserver.WithInstructions("Use Artifact for artifact lifecycle and rendering, ArtifactData for confined JSON data, and ArtifactComments for review queues."),
	)
	s.registerTools()
	return s, nil
}

// NewServer is an alias for New.
func NewServer(cfg Config) (*Server, error) { return New(cfg) }

// MCPServer returns the underlying mcp-go server for transport integrations.
func (s *Server) MCPServer() *mcpserver.MCPServer { return s.mcp }

// ServeStdio serves MCP until ctx is cancelled or stdio closes.
func (s *Server) ServeStdio(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	return mcpserver.ServeStdio(s.mcp, mcpserver.WithStdioContextFunc(func(context.Context) context.Context { return ctx }))
}

// Close releases optional standalone browser resources.
func (s *Server) Close() error {
	s.closeOnce.Do(func() {
		s.browserMu.Lock()
		s.browserClosed = true
		renderer := s.browser
		s.browserMu.Unlock()
		if renderer != nil {
			s.closeErr = errors.Join(s.closeErr, renderer.Close())
		}
	})
	return s.closeErr
}

func (s *Server) registerTools() {
	artifactTool := mcp.NewTool("Artifact",
		mcp.WithDescription("Create, inspect, open, check, render, export, install design systems into, taste, or delete an Agent Studio artifact."),
		mcp.WithString("action", mcp.Required(), mcp.Enum("quickstart", "create", "list", "get", "open", "check", "snapshot", "export", "install_ds", "taste", "delete"), mcp.Description("Unified artifact action.")),
		mcp.WithString("id", mcp.Description("Artifact ID for all actions except quickstart/create/list.")),
		mcp.WithString("type", mcp.Description("Artifact type ID for create, or an override for quickstart.")),
		mcp.WithString("title"), mcp.WithString("intent", mcp.Description("Natural-language intent for quickstart.")),
		mcp.WithString("designSystemId"), mcp.WithString("sessionId"), mcp.WithString("agentName"),
		mcp.WithBoolean("create", mcp.Description("When true, quickstart also creates its recommendation.")),
		mcp.WithBoolean("prefer_embedded", mcp.Description("Return a live embedded view URL without launching a system browser.")),
		mcp.WithBoolean("preferEmbedded", mcp.Description("Alias for prefer_embedded.")),
		mcp.WithString("format", mcp.Enum("png", "pdf", "html", "figma-html", "zip", "pptx", "docx", "md", "xlsx", "csv", "json", "svg", "mp4", "gif", "css", "design-md")),
		mcp.WithString("outputPath"), mcp.WithString("path"), mcp.WithString("url"),
		mcp.WithInteger("width"), mcp.WithInteger("height"), mcp.WithString("theme"),
		mcp.WithBoolean("landscape"), mcp.WithInteger("fps"), mcp.WithNumber("durationSec"), mcp.WithString("sheetName"),
		mcp.WithBoolean("applyToTokens"), mcp.WithString("q"),
	)
	dataTool := mcp.NewTool("ArtifactData",
		mcp.WithDescription("Read and mutate confined structured JSON data inside an artifact."),
		mcp.WithString("action", mcp.Required(), mcp.Enum("get", "list", "set", "patch", "delete", "batch")),
		mcp.WithString("id", mcp.Required()), mcp.WithString("path"),
		mcp.WithAny("value", mcp.Description("Arbitrary JSON value for set.")),
		mcp.WithObject("patch", mcp.Description("RFC 7396 merge patch object.")),
		mcp.WithArray("operations", mcp.Description("Batch set/patch/delete operations."), mcp.Items(map[string]any{
			"type": "object", "required": []string{"action", "path"},
			"properties": map[string]any{
				"action": map[string]any{"type": "string", "enum": []string{"set", "patch", "delete"}},
				"path":   map[string]any{"type": "string"}, "value": map[string]any{},
			},
		})),
	)
	commentsTool := mcp.NewTool("ArtifactComments",
		mcp.WithDescription("List, add, reply to, resolve, and drain artifact review comments."),
		mcp.WithString("action", mcp.Required(), mcp.Enum("list", "add", "reply", "resolve", "pending")),
		mcp.WithString("id", mcp.Description("Artifact ID; required except for pending with sessionId.")),
		mcp.WithString("commentId"), mcp.WithString("parentId"), mcp.WithString("author"), mcp.WithString("body"),
		mcp.WithString("sessionId"), mcp.WithBoolean("includeResolved"),
		mcp.WithObject("anchor", mcp.Description("Optional spatial, DOM, tab, cell, or timeline anchor."), mcp.AdditionalProperties(true)),
	)
	s.mcp.AddTools(
		mcpserver.ServerTool{Tool: artifactTool, Handler: s.HandleArtifact},
		mcpserver.ServerTool{Tool: dataTool, Handler: s.HandleArtifactData},
		mcpserver.ServerTool{Tool: commentsTool, Handler: s.HandleArtifactComments},
	)
}

// HandleArtifact adapts the unified Artifact action to mcp-go.
func (s *Server) HandleArtifact(ctx context.Context, request mcpCallToolRequest) (*mcpCallToolResult, error) {
	result, err := s.Artifact(ctx, request.GetArguments())
	if err != nil {
		return mcpErrorResult(err), nil
	}
	return mcpJSONResult(result)
}

// HandleArtifactData adapts ArtifactData to mcp-go.
func (s *Server) HandleArtifactData(ctx context.Context, request mcpCallToolRequest) (*mcpCallToolResult, error) {
	result, err := s.ArtifactData(ctx, request.GetArguments())
	if err != nil {
		return mcpErrorResult(err), nil
	}
	return mcpJSONResult(result)
}

// HandleArtifactComments adapts ArtifactComments to mcp-go.
func (s *Server) HandleArtifactComments(ctx context.Context, request mcpCallToolRequest) (*mcpCallToolResult, error) {
	result, err := s.ArtifactComments(ctx, request.GetArguments())
	if err != nil {
		return mcpErrorResult(err), nil
	}
	return mcpJSONResult(result)
}

func resolveMCPHome(value string) (string, error) {
	if strings.TrimSpace(value) == "" {
		value = os.Getenv("STUDIO_HOME")
	}
	if strings.TrimSpace(value) == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		value = filepath.Join(home, ".agent-studio")
	}
	absolute, err := filepath.Abs(value)
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(absolute, 0o755); err != nil {
		return "", err
	}
	return filepath.Clean(absolute), nil
}

func normalizeHost(addr string) string {
	if strings.HasPrefix(addr, ":") {
		return "127.0.0.1" + addr
	}
	if strings.HasPrefix(addr, "0.0.0.0:") {
		return "127.0.0.1:" + strings.TrimPrefix(addr, "0.0.0.0:")
	}
	return addr
}

func defaultOpener(target string) error {
	var name string
	var args []string
	if custom := strings.TrimSpace(os.Getenv("STUDIO_OPENER")); custom != "" {
		name, args = custom, []string{target}
	} else {
		switch runtime.GOOS {
		case "darwin":
			name, args = "open", []string{target}
		case "windows":
			name, args = "rundll32", []string{"url.dll,FileProtocolHandler", target}
		default:
			name, args = "xdg-open", []string{target}
		}
	}
	command := exec.Command(name, args...)
	if err := command.Start(); err != nil {
		return err
	}
	done := make(chan error, 1)
	go func() { done <- command.Wait() }()
	select {
	case err := <-done:
		return err
	case <-time.After(8 * time.Second):
		_ = command.Process.Kill()
		return fmt.Errorf("system browser opener timed out")
	}
}
