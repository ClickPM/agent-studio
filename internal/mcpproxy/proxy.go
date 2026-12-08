// Package mcpproxy implements Artifact Studio's stdio MCP thin client.
// It discovers tool definitions and instructions exclusively from the upstream
// Streamable HTTP /mcp endpoint, and intercepts only local-machine concerns:
// local_path blob uploads, save_to export/snapshot downloads, and local
// browser opening when presented.mode == "none".
package mcpproxy

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/artifact-studio/studio/internal/client"
	mcpclient "github.com/mark3labs/mcp-go/client"
	"github.com/mark3labs/mcp-go/client/transport"
	"github.com/mark3labs/mcp-go/mcp"
	mcpserver "github.com/mark3labs/mcp-go/server"
)

const proxyVersion = "0.1.0"

// Config configures the stdio MCP thin client.
type Config struct {
	Client         client.Config
	Agent          string // --agent flag override
	PreferEmbedded bool   // --prefer-embedded flag
	Stdin          io.Reader
	Stdout         io.Writer
	Stderr         io.Writer
}

// Proxy connects to an upstream /mcp server and exposes its exact tool catalogue
// over stdio.
type Proxy struct {
	httpClient     *client.Client
	upstream       *mcpclient.Client
	stdioMCP       *mcpserver.MCPServer
	agentFlag      string
	preferEmbedded bool
	stdin          io.Reader
	stdout         io.Writer
	stderr         io.Writer

	hostMu          sync.RWMutex
	hostClientLabel string
	openedOnce      atomic.Bool
	closeOnce       sync.Once
	closeErr        error
}

// New connects to the daemon (auto-starting a local daemon with --idle-timeout 30m
// when --server is not set), initializes the upstream MCP session, fetches its
// tool catalogue and instructions, and prepares the local stdio MCP server.
func New(ctx context.Context, cfg Config) (*Proxy, error) {
	clientCfg := cfg.Client
	if strings.TrimSpace(cfg.Agent) != "" {
		clientCfg.AgentLabel = strings.TrimSpace(cfg.Agent)
	}
	if cfg.PreferEmbedded {
		clientCfg.PreferEmbedded = true
	}
	httpClient, err := client.New(clientCfg)
	if err != nil {
		return nil, err
	}
	if err := httpClient.EnsureDaemon(ctx); err != nil {
		return nil, err
	}
	token, err := httpClient.ResolveToken()
	if err != nil {
		return nil, fmt.Errorf("mcpproxy: resolve bearer token: %w", err)
	}

	stdin := cfg.Stdin
	if stdin == nil {
		stdin = os.Stdin
	}
	stdout := cfg.Stdout
	if stdout == nil {
		stdout = os.Stdout
	}
	stderr := cfg.Stderr
	if stderr == nil {
		stderr = os.Stderr
	}

	p := &Proxy{
		httpClient:     httpClient,
		agentFlag:      strings.TrimSpace(cfg.Agent),
		preferEmbedded: cfg.PreferEmbedded,
		stdin:          stdin,
		stdout:         stdout,
		stderr:         stderr,
	}

	opts := []transport.StreamableHTTPCOption{
		transport.WithHTTPHeaderFunc(func(_ context.Context) map[string]string {
			headers := map[string]string{
				"Authorization": "Bearer " + token,
			}
			if label := p.effectiveAgentLabel(); label != "" {
				headers["X-Studio-Agent"] = label
			}
			if p.preferEmbedded {
				headers["X-Studio-Prefer-Embedded"] = "1"
			}
			return headers
		}),
	}
	if clientCfg.HTTPClient != nil {
		opts = append(opts, transport.WithHTTPBasicClient(clientCfg.HTTPClient))
	} else {
		opts = append(opts, transport.WithHTTPBasicClient(&http.Client{}))
	}

	mcpURL := strings.TrimRight(httpClient.BaseURL(), "/") + "/mcp"
	upstream, err := mcpclient.NewStreamableHttpClient(mcpURL, opts...)
	if err != nil {
		return nil, fmt.Errorf("mcpproxy: create upstream MCP client: %w", err)
	}
	if err := upstream.Start(ctx); err != nil {
		_ = upstream.Close()
		return nil, fmt.Errorf("mcpproxy: start upstream MCP client: %w", err)
	}

	initRes, err := upstream.Initialize(ctx, mcp.InitializeRequest{
		Params: mcp.InitializeParams{
			ProtocolVersion: "2025-06-18",
			ClientInfo: mcp.Implementation{
				Name:    "studio-mcp",
				Version: proxyVersion,
			},
		},
	})
	if err != nil {
		_ = upstream.Close()
		return nil, fmt.Errorf("mcpproxy: initialize upstream MCP session: %w", err)
	}

	listRes, err := upstream.ListTools(ctx, mcp.ListToolsRequest{})
	if err != nil {
		_ = upstream.Close()
		return nil, fmt.Errorf("mcpproxy: fetch upstream tools: %w", err)
	}

	hooks := &mcpserver.Hooks{}
	hooks.AddAfterInitialize(func(_ context.Context, _ any, message *mcp.InitializeRequest, _ *mcp.InitializeResult) {
		if message == nil {
			return
		}
		label := formatHostClientInfo(message.Params.ClientInfo.Name, message.Params.ClientInfo.Version)
		if label != "" {
			p.hostMu.Lock()
			p.hostClientLabel = label
			p.hostMu.Unlock()
		}
	})

	serverName := initRes.ServerInfo.Name
	if serverName == "" {
		serverName = "artifact-studio"
	}
	serverVersion := initRes.ServerInfo.Version
	if serverVersion == "" {
		serverVersion = proxyVersion
	}

	stdioMCP := mcpserver.NewMCPServer(
		serverName,
		serverVersion,
		mcpserver.WithToolCapabilities(false),
		mcpserver.WithInstructions(initRes.Instructions),
		mcpserver.WithHooks(hooks),
	)
	for _, tool := range listRes.Tools {
		toolName := tool.Name
		stdioMCP.AddTool(tool, func(callCtx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			return p.handleToolCall(callCtx, toolName, req)
		})
	}

	p.upstream = upstream
	p.stdioMCP = stdioMCP
	return p, nil
}

// Serve runs the stdio MCP server loop until ctx is canceled or stdin reaches EOF.
func (p *Proxy) Serve(ctx context.Context) error {
	stdioSrv := mcpserver.NewStdioServer(p.stdioMCP)
	return stdioSrv.Listen(ctx, p.stdin, p.stdout)
}

// Close closes the upstream MCP client connection.
func (p *Proxy) Close() error {
	p.closeOnce.Do(func() {
		if p.upstream != nil {
			p.closeErr = p.upstream.Close()
		}
	})
	return p.closeErr
}

func (p *Proxy) effectiveAgentLabel() string {
	if p.agentFlag != "" {
		return p.agentFlag
	}
	p.hostMu.RLock()
	defer p.hostMu.RUnlock()
	return p.hostClientLabel
}

func formatHostClientInfo(name, version string) string {
	name = strings.TrimSpace(name)
	version = strings.TrimSpace(version)
	switch {
	case name != "" && version != "":
		return name + "/" + version
	case name != "":
		return name
	case version != "":
		return version
	default:
		return ""
	}
}

func (p *Proxy) handleToolCall(ctx context.Context, toolName string, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	args := cloneArgMap(req.Params.Arguments)

	// Interception 1a: studio_upload with local_path -> stream directly to POST /api/blobs.
	if toolName == "studio_upload" {
		if rawLP, hasLP := args["local_path"]; hasLP {
			lp, ok := rawLP.(string)
			if !ok {
				return proxyErrResult("invalid_params", "parameter \"local_path\" must be a string"), nil
			}
			if strings.TrimSpace(lp) != "" {
				if _, hasB64 := args["content_base64"]; hasB64 {
					return proxyErrResult("invalid_params", "cannot specify both local_path and content_base64"), nil
				}
				sha, size, err := p.httpClient.UploadLocalFile(ctx, lp)
				if err != nil {
					return proxyErrResult("local_file_error", err.Error()), nil
				}
				payload, _ := json.Marshal(map[string]any{"blob": sha, "size": size})
				return &mcp.CallToolResult{
					Content: []mcp.Content{mcp.NewTextContent(string(payload))},
				}, nil
			}
		}
	}

	// Interception 1b: studio_publish files[].local_path -> stream to POST /api/blobs and replace with blob.
	if toolName == "studio_publish" {
		if rawFiles, hasFiles := args["files"]; hasFiles {
			if fileList, ok := rawFiles.([]any); ok {
				for i, item := range fileList {
					obj, ok := item.(map[string]any)
					if !ok {
						continue
					}
					rawLP, hasLP := obj["local_path"]
					if !hasLP {
						continue
					}
					lp, ok := rawLP.(string)
					if !ok {
						return proxyErrResult("invalid_params", fmt.Sprintf("files[%d].local_path must be a string", i)), nil
					}
					if strings.TrimSpace(lp) == "" {
						delete(obj, "local_path")
						continue
					}
					if _, hasContent := obj["content"]; hasContent {
						return proxyErrResult("invalid_params", fmt.Sprintf("files[%d] cannot specify both local_path and content", i)), nil
					}
					if _, hasBlob := obj["blob"]; hasBlob {
						return proxyErrResult("invalid_params", fmt.Sprintf("files[%d] cannot specify both local_path and blob", i)), nil
					}
					sha, _, err := p.httpClient.UploadLocalFile(ctx, lp)
					if err != nil {
						return proxyErrResult("local_file_error", err.Error()), nil
					}
					delete(obj, "local_path")
					obj["blob"] = sha
				}
			}
		}
	}

	// Interception 2 (pre-call): strip save_to before forwarding to upstream server.
	var saveTo string
	if toolName == "studio_export" || toolName == "studio_snapshot" {
		if rawSaveTo, hasSave := args["save_to"]; hasSave {
			st, ok := rawSaveTo.(string)
			if !ok {
				return proxyErrResult("invalid_params", "parameter \"save_to\" must be a string"), nil
			}
			saveTo = strings.TrimSpace(st)
			delete(args, "save_to")
		}
	}

	callPreferEmbedded := p.preferEmbedded
	if rawPE, ok := args["prefer_embedded"].(bool); ok && rawPE {
		callPreferEmbedded = true
	}

	upstreamRes, err := p.upstream.CallTool(ctx, mcp.CallToolRequest{
		Params: mcp.CallToolParams{
			Name:      toolName,
			Arguments: args,
		},
	})
	if err != nil {
		return proxyErrResult("upstream_error", err.Error()), nil
	}
	if upstreamRes == nil || upstreamRes.IsError {
		return upstreamRes, nil
	}

	// Parse first JSON text content for post-call interceptions (save_to & presented.mode == "none").
	textIdx, payload := extractFirstJSONText(upstreamRes)

	// Interception 2 (post-call): download downloadUrl to save_to and add savedTo.
	if saveTo != "" && payload != nil {
		dlURL, _ := payload["downloadUrl"].(string)
		if dlURL == "" {
			return proxyErrResult("download_failed", "upstream response did not include a downloadUrl"), nil
		}
		if _, err := p.httpClient.DownloadURLToFile(ctx, dlURL, saveTo); err != nil {
			return proxyErrResult("download_failed", err.Error()), nil
		}
		payload["savedTo"] = saveTo
		updated, err := json.Marshal(payload)
		if err == nil && textIdx >= 0 {
			upstreamRes.Content[textIdx] = mcp.NewTextContent(string(updated))
		}
	}

	// Interception 3: open loginUrl locally once per process when presented.mode == "none",
	// no workbench tabs are connected, and not prefer_embedded (§8, §9.1).
	if !callPreferEmbedded && payload != nil {
		if presented, ok := payload["presented"].(map[string]any); ok {
			mode, _ := presented["mode"].(string)
			loginURL, _ := presented["loginUrl"].(string)
			clientCount, _ := presented["clientCount"].(float64)
			if mode == "none" && clientCount == 0 && loginURL != "" && p.openedOnce.CompareAndSwap(false, true) {
				if err := p.httpClient.OpenBrowser(loginURL); err != nil {
					fmt.Fprintf(p.stderr, "mcpproxy: open browser: %v\n", err)
				}
			}
		}
	}

	return upstreamRes, nil
}

func extractFirstJSONText(res *mcp.CallToolResult) (int, map[string]any) {
	if res == nil {
		return -1, nil
	}
	for i, content := range res.Content {
		tc, ok := content.(mcp.TextContent)
		if !ok {
			if ptr, ok := content.(*mcp.TextContent); ok && ptr != nil {
				tc = *ptr
			} else {
				continue
			}
		}
		var obj map[string]any
		if json.Unmarshal([]byte(tc.Text), &obj) == nil && obj != nil {
			return i, obj
		}
	}
	return -1, nil
}

func cloneArgMap(raw any) map[string]any {
	if raw == nil {
		return map[string]any{}
	}
	data, err := json.Marshal(raw)
	if err != nil {
		if m, ok := raw.(map[string]any); ok {
			cp := make(map[string]any, len(m))
			for k, v := range m {
				cp[k] = v
			}
			return cp
		}
		return map[string]any{}
	}
	var out map[string]any
	if err := json.Unmarshal(data, &out); err != nil || out == nil {
		return map[string]any{}
	}
	return out
}

func proxyErrResult(code, message string) *mcp.CallToolResult {
	data, _ := json.Marshal(map[string]any{
		"code":    code,
		"message": message,
	})
	return &mcp.CallToolResult{
		Content: []mcp.Content{mcp.NewTextContent(string(data))},
		IsError: true,
	}
}
