package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"

	"github.com/artifact-studio/studio/internal/auth"
	"github.com/go-chi/chi/v5"
	"github.com/mark3labs/mcp-go/mcp"
	mcpserver "github.com/mark3labs/mcp-go/server"
)

// mcpInstructions is delivered to MCP clients in the initialize response (§9.4, <= 1500 chars).
const mcpInstructions = `Artifact Studio hosts versioned design artifacts (design, design-system, slides, whiteboard, docs, sheets, data, motion, page) grouped into projects. The user watches a live canvas while you work.
1. Call studio_quickstart(type, project) before creating a new kind of artifact: it returns the authoring guide, starter files and the project's design system.
2. Create with studio_publish(type, title, files). Update with studio_publish(artifact_id, base_version, files) or small studio_edit(old_string→new_string). Content travels in the call; never write to the server's disk.
3. Always pass the base_version you last read. On version_conflict: studio_read, merge, retry with the returned version.
4. Every write returns check diagnostics; fix errors before telling the user you are done.
5. The canvas opens or follows automatically. If presented.mode is "none", give the user viewUrl.
6. Each write is an immutable version with you as author; studio_history and studio_rollback recover earlier states.
7. Share read-only HEAD links with studio_share(action="create"|"list"|"revoke", artifact_id); kind="agent" returns a pull URL another agent can download files and exports from.
Binary or large files: studio_upload then reference {path, blob}.`

type mcpPreferEmbeddedKey struct{}

func withMCPPreferEmbedded(ctx context.Context, prefer bool) context.Context {
	return context.WithValue(ctx, mcpPreferEmbeddedKey{}, prefer)
}

func mcpPreferEmbeddedFromContext(ctx context.Context) bool {
	if ctx == nil {
		return false
	}
	v, _ := ctx.Value(mcpPreferEmbeddedKey{}).(bool)
	return v
}

func (s *Server) mountMCP(r chi.Router) {
	handler := s.mcpHandler()
	r.Group(func(r chi.Router) {
		r.Use(s.requireBearerOnly)
		r.Handle("/mcp", handler)
		r.Handle("/mcp/*", handler)
	})
}

func (s *Server) requireBearerOnly(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		principal, ok := auth.PrincipalFromContext(r.Context())
		if !ok || principal.AuthMethod != auth.AuthMethodBearer {
			writeUnauthorized(w, "bearer token required for /mcp")
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) mcpHandler() http.Handler {
	s.mcpOnce.Do(func() {
		hooks := &mcpserver.Hooks{}
		hooks.AddAfterInitialize(func(ctx context.Context, _ any, message *mcp.InitializeRequest, _ *mcp.InitializeResult) {
			sess := mcpserver.ClientSessionFromContext(ctx)
			if sess == nil || sess.SessionID() == "" || message == nil {
				return
			}
			label := formatClientInfoLabel(message.Params.ClientInfo.Name, message.Params.ClientInfo.Version)
			if label != "" {
				s.mcpSessions.Store(sess.SessionID(), label)
			}
		})
		hooks.AddOnUnregisterSession(func(_ context.Context, session mcpserver.ClientSession) {
			if session != nil && session.SessionID() != "" {
				s.mcpSessions.Delete(session.SessionID())
				if s.presenter != nil {
					s.presenter.ForgetSession(session.SessionID())
				}
			}
		})

		mcpSrv := mcpserver.NewMCPServer(
			"artifact-studio",
			Version,
			mcpserver.WithToolCapabilities(false),
			mcpserver.WithInstructions(mcpInstructions),
			mcpserver.WithHooks(hooks),
		)
		s.registerMCPTools(mcpSrv)

		maxBody := s.maxRequestBytes
		if maxBody <= 0 {
			maxBody = DefaultMaxRequestBytes
		}
		s.mcpHTTP = mcpserver.NewStreamableHTTPServer(
			mcpSrv,
			mcpserver.WithDisableLocalhostProtection(true),
			mcpserver.WithMaxRequestBodyBytes(maxBody),
			mcpserver.WithHTTPContextFunc(s.mcpHTTPContextFunc),
		)
	})
	return s.mcpHTTP
}

func (s *Server) mcpHTTPContextFunc(ctx context.Context, r *http.Request) context.Context {
	principal, ok := auth.PrincipalFromContext(r.Context())
	if !ok {
		return ctx
	}
	var sessionID string
	if sess := mcpserver.ClientSessionFromContext(ctx); sess != nil {
		sessionID = strings.TrimSpace(sess.SessionID())
	}
	if sessionID == "" {
		sessionID = strings.TrimSpace(r.Header.Get(mcpserver.HeaderKeySessionID))
	}
	if sessionID != "" {
		principal.MCPSessionID = sessionID
	}
	if principal.AgentLabel == "" && sessionID != "" {
		if stored, ok := s.mcpSessions.Load(sessionID); ok {
			if label, ok := stored.(string); ok {
				principal.AgentLabel = label
			}
		}
	}
	ctx = auth.WithPrincipal(ctx, principal)
	if r.Header.Get("X-Studio-Prefer-Embedded") == "1" {
		ctx = withMCPPreferEmbedded(ctx, true)
	}
	return ctx
}

func formatClientInfoLabel(name, version string) string {
	name = strings.TrimSpace(name)
	version = strings.TrimSpace(version)
	switch {
	case name != "" && version != "":
		return auth.SanitizeAgentLabel(name + "/" + version)
	case name != "":
		return auth.SanitizeAgentLabel(name)
	case version != "":
		return auth.SanitizeAgentLabel(version)
	default:
		return ""
	}
}

func mcpPrincipalForCall(ctx context.Context, agentOverride string) context.Context {
	principal, ok := auth.PrincipalFromContext(ctx)
	if !ok {
		return ctx
	}
	if sess := mcpserver.ClientSessionFromContext(ctx); sess != nil && principal.MCPSessionID == "" {
		principal.MCPSessionID = strings.TrimSpace(sess.SessionID())
	}
	if cleaned := auth.SanitizeAgentLabel(agentOverride); cleaned != "" {
		principal.AgentLabel = cleaned
	}
	return auth.WithPrincipal(ctx, principal)
}

func mcpToolJSON(value any) *mcp.CallToolResult {
	data, err := json.Marshal(value)
	if err != nil {
		return mcpToolErr("internal_error", err.Error(), nil)
	}
	return &mcp.CallToolResult{
		Content: []mcp.Content{mcp.NewTextContent(string(data))},
	}
}

func mcpToolRawJSON(data []byte) *mcp.CallToolResult {
	return &mcp.CallToolResult{
		Content: []mcp.Content{mcp.NewTextContent(string(bytes.TrimSpace(data)))},
	}
}

func mcpToolErr(code, message string, details any) *mcp.CallToolResult {
	payload := map[string]any{
		"code":    code,
		"message": message,
	}
	if details != nil {
		payload["details"] = details
	}
	data, _ := json.Marshal(payload)
	return &mcp.CallToolResult{
		Content: []mcp.Content{mcp.NewTextContent(string(data))},
		IsError: true,
	}
}

func mcpInvalidParams(format string, args ...any) *mcp.CallToolResult {
	return mcpToolErr("invalid_params", fmt.Sprintf(format, args...), nil)
}

// invokeAPIHandler runs an existing daemon HTTP handler in-process using the
// caller's authenticated principal context so MCP tools share the exact same
// write path, validation, activity logging, WS broadcasts, and presenter as
// the HTTP API.
func (s *Server) invokeAPIHandler(
	ctx context.Context,
	handler http.HandlerFunc,
	method string,
	target string,
	urlParams map[string]string,
	body any,
	headers map[string]string,
) (int, []byte, error) {
	var reader io.Reader
	var contentLength int64
	if body != nil {
		switch b := body.(type) {
		case []byte:
			reader = bytes.NewReader(b)
			contentLength = int64(len(b))
		case io.Reader:
			reader = b
			contentLength = -1
		default:
			encoded, err := json.Marshal(body)
			if err != nil {
				return 0, nil, err
			}
			reader = bytes.NewReader(encoded)
			contentLength = int64(len(encoded))
		}
	}
	req := httptest.NewRequest(method, target, reader)
	req.ContentLength = contentLength
	if body != nil {
		if _, isBytes := body.([]byte); !isBytes {
			if _, isReader := body.(io.Reader); !isReader {
				req.Header.Set("Content-Type", "application/json")
			}
		}
	}
	if mcpPreferEmbeddedFromContext(ctx) {
		req.Header.Set("X-Studio-Prefer-Embedded", "1")
	}
	for k, v := range headers {
		if v != "" {
			req.Header.Set(k, v)
		}
	}
	rctx := chi.NewRouteContext()
	for k, v := range urlParams {
		rctx.URLParams.Add(k, v)
	}
	req = req.WithContext(context.WithValue(ctx, chi.RouteCtxKey, rctx))
	rec := httptest.NewRecorder()
	handler(rec, req)
	return rec.Code, rec.Body.Bytes(), nil
}

func mcpErrorFromHTTP(status int, rawBody []byte, sentBaseVersion *int) *mcp.CallToolResult {
	var parsed struct {
		Error   string         `json:"error"`
		Code    string         `json:"code"`
		Details map[string]any `json:"details"`
	}
	_ = json.Unmarshal(rawBody, &parsed)
	code := parsed.Code
	if code == "" {
		code = fmt.Sprintf("http_%d", status)
	}
	message := parsed.Error
	if message == "" {
		message = strings.TrimSpace(string(rawBody))
	}
	if message == "" {
		message = http.StatusText(status)
	}
	details := parsed.Details
	if code == "version_conflict" && details != nil {
		if curFloat, ok := details["currentVersion"].(float64); ok {
			cur := int(curFloat)
			if sentBaseVersion != nil {
				message = fmt.Sprintf("artifact is at v%d, you sent base_version %d", cur, *sentBaseVersion)
			}
			details["hint"] = fmt.Sprintf("studio_read the artifact, merge your change, publish again with base_version %d", cur)
		}
	}
	if len(details) == 0 {
		return mcpToolErr(code, message, nil)
	}
	return mcpToolErr(code, message, details)
}
