package mcp

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/agent-studio/studio/internal/browser"
	"github.com/agent-studio/studio/internal/types"
)

// Artifact executes one unified Artifact action via the daemon HTTP API.
func (s *Server) Artifact(ctx context.Context, args map[string]any) (any, error) {
	action := strings.ToLower(strings.TrimSpace(argString(args, "action")))
	if action == "" {
		return nil, fmt.Errorf("action is required")
	}
	switch action {
	case "quickstart":
		if err := s.ensureDaemon(ctx); err != nil {
			return nil, err
		}
		var listed struct {
			Artifacts []*types.Artifact `json:"artifacts"`
		}
		if err := s.doDaemonJSON(ctx, http.MethodGet, "/api/artifacts", nil, &listed); err != nil {
			return nil, err
		}
		recommendation := s.registry.Quickstart(argString(args, "intent"), listed.Artifacts)
		result := map[string]any{"recommendation": recommendation}
		if argBool(args, "create", false) {
			createArgs := map[string]any{
				"type":           argString(args, "type"),
				"title":          argString(args, "title"),
				"designSystemId": argStringAny(args, "design_system_id", "designSystemId"),
				"sessionId":      argStringAny(args, "session_id", "sessionId"),
				"agentName":      argStringAny(args, "agent_name", "agentName"),
			}
			if createArgs["type"] == "" {
				createArgs["type"] = string(recommendation.TypeID)
			}
			created, err := s.createArtifact(ctx, createArgs)
			if err != nil {
				return nil, err
			}
			result["artifact"] = created
		}
		return result, nil
	case "create":
		return s.createArtifact(ctx, args)
	case "list":
		if err := s.ensureDaemon(ctx); err != nil {
			return nil, err
		}
		query := url.Values{}
		if t := argString(args, "type"); t != "" {
			query.Set("type", t)
		}
		if q := argString(args, "q"); q != "" {
			query.Set("q", q)
		}
		endpoint := "/api/artifacts"
		if encoded := query.Encode(); encoded != "" {
			endpoint += "?" + encoded
		}
		var result map[string]any
		if err := s.doDaemonJSON(ctx, http.MethodGet, endpoint, nil, &result); err != nil {
			return nil, err
		}
		return result, nil
	case "get":
		id, err := requireID(args)
		if err != nil {
			return nil, err
		}
		if err := s.ensureDaemon(ctx); err != nil {
			return nil, err
		}
		var result map[string]any
		if err := s.doDaemonJSON(ctx, http.MethodGet, "/api/artifacts/"+url.PathEscape(id), nil, &result); err != nil {
			return nil, err
		}
		return result, nil
	case "open":
		return s.openArtifact(ctx, args)
	case "check":
		return s.checkArtifact(ctx, args)
	case "snapshot", "export":
		id, err := requireID(args)
		if err != nil {
			return nil, err
		}
		if err := s.ensureDaemon(ctx); err != nil {
			return nil, err
		}
		body := map[string]any{
			"path":        argString(args, "path"),
			"width":       argInt(args, "width", 0),
			"height":      argInt(args, "height", 0),
			"theme":       argString(args, "theme"),
			"format":      argString(args, "format"),
			"outputPath":  argStringAny(args, "output_path", "outputPath"),
			"landscape":   argBool(args, "landscape", false),
			"fps":         argInt(args, "fps", 0),
			"durationSec": argFloatAny(args, 0, "duration_sec", "durationSec"),
			"sheetName":   argStringAny(args, "sheet_name", "sheetName"),
		}
		var result map[string]any
		endpoint := "/api/artifacts/" + url.PathEscape(id) + "/" + action
		if err := s.doDaemonJSON(ctx, http.MethodPost, endpoint, body, &result); err != nil {
			return nil, err
		}
		return result, nil
	case "install_ds":
		return s.installDesignSystem(ctx, args)
	case "taste":
		return s.taste(ctx, args)
	case "delete":
		return s.deleteArtifact(ctx, args)
	default:
		return nil, fmt.Errorf("unsupported Artifact action %q", action)
	}
}

func requireID(args map[string]any) (string, error) {
	id := strings.TrimSpace(argString(args, "id"))
	if id == "" {
		return "", fmt.Errorf("id is required")
	}
	return id, nil
}

func agentHeaders(args map[string]any) map[string]string {
	label := strings.TrimSpace(argStringAny(args, "agent", "agent_name", "agentName"))
	if label == "" {
		return nil
	}
	return map[string]string{"X-Studio-Agent": label}
}

func (s *Server) createArtifact(ctx context.Context, args map[string]any) (any, error) {
	typeID := strings.TrimSpace(argString(args, "type"))
	if typeID == "" {
		return nil, fmt.Errorf("type is required")
	}
	if err := s.ensureDaemon(ctx); err != nil {
		return nil, err
	}
	var result map[string]any
	body := map[string]any{
		"type":           typeID,
		"title":          argString(args, "title"),
		"designSystemId": argStringAny(args, "design_system_id", "designSystemId"),
		"sessionId":      argStringAny(args, "session_id", "sessionId"),
		"agentName":      argStringAny(args, "agent_name", "agentName"),
	}
	if err := s.doDaemonJSONWithHeaders(ctx, http.MethodPost, "/api/artifacts", agentHeaders(args), body, &result); err != nil {
		return nil, err
	}
	return result, nil
}

func (s *Server) openArtifact(ctx context.Context, args map[string]any) (any, error) {
	id, err := requireID(args)
	if err != nil {
		return nil, err
	}
	if err := s.ensureDaemon(ctx); err != nil {
		return nil, err
	}
	if err := s.doDaemonJSON(ctx, http.MethodGet, "/api/artifacts/"+url.PathEscape(id), nil, nil); err != nil {
		return nil, err
	}
	viewURL := s.DaemonURL() + "/a/" + url.PathEscape(id)
	result := map[string]any{
		"view_url":              viewURL,
		"daemon_url":            s.DaemonURL(),
		"opened_system_browser": false,
	}
	if argBoolAny(args, false, "prefer_embedded", "preferEmbedded") {
		return result, nil
	}
	if err := s.openSystemBrowser(ctx, viewURL); err != nil {
		result["warning"] = "system browser could not be opened: " + err.Error()
		return result, nil
	}
	result["opened_system_browser"] = true
	return result, nil
}

func (s *Server) checkArtifact(ctx context.Context, args map[string]any) (any, error) {
	id, err := requireID(args)
	if err != nil {
		return nil, err
	}
	if err := s.ensureDaemon(ctx); err != nil {
		return nil, err
	}
	var result map[string]any
	if err := s.doDaemonJSON(ctx, http.MethodPost, "/api/artifacts/"+url.PathEscape(id)+"/check", map[string]any{}, &result); err != nil {
		return nil, err
	}
	return result, nil
}

// GenerateDesignSystem refreshes the generated files for a design-system artifact
// through the daemon HTTP API.
func (s *Server) GenerateDesignSystem(ctx context.Context, id string) (any, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return nil, fmt.Errorf("id is required")
	}
	if err := s.ensureDaemon(ctx); err != nil {
		return nil, err
	}
	var result map[string]any
	if err := s.doDaemonJSON(ctx, http.MethodPost, "/api/artifacts/"+url.PathEscape(id)+"/design-system/generate", map[string]any{}, &result); err != nil {
		return nil, err
	}
	if result == nil {
		result = map[string]any{}
	}
	if result["ok"] == nil {
		result["ok"] = true
	}
	if result["id"] == nil {
		result["id"] = id
	}
	if result["files"] == nil {
		result["files"] = []string{"project/tokens.css", "project/DESIGN.md", "project/manifest.json"}
	}
	return result, nil
}

func (s *Server) installDesignSystem(ctx context.Context, args map[string]any) (any, error) {
	id, err := requireID(args)
	if err != nil {
		return nil, err
	}
	dsID := argStringAny(args, "design_system_id", "designSystemId")
	if dsID == "" {
		return nil, fmt.Errorf("designSystemId is required")
	}
	if err := s.ensureDaemon(ctx); err != nil {
		return nil, err
	}
	var result map[string]any
	if err := s.doDaemonJSONWithHeaders(ctx, http.MethodPost, "/api/artifacts/"+url.PathEscape(id)+"/design-system/install", agentHeaders(args), map[string]any{"designSystemId": dsID}, &result); err != nil {
		return nil, err
	}
	if result == nil {
		result = map[string]any{}
	}
	if result["ok"] == nil {
		result["ok"] = true
	}
	return result, nil
}

func (s *Server) taste(ctx context.Context, args map[string]any) (any, error) {
	id, err := requireID(args)
	if err != nil {
		return nil, err
	}
	targetURL := argString(args, "url")
	if targetURL == "" {
		return nil, fmt.Errorf("url is required")
	}
	apply := argBoolAny(args, false, "apply_to_tokens", "applyToTokens")
	if err := s.ensureDaemon(ctx); err != nil {
		return nil, err
	}
	var result map[string]any
	if err := s.doDaemonJSONWithHeaders(ctx, http.MethodPost, "/api/artifacts/"+url.PathEscape(id)+"/taste", agentHeaders(args), map[string]any{"url": targetURL, "applyToTokens": apply}, &result); err != nil {
		return nil, err
	}
	return result, nil
}

// TasteURL extracts a profile without requiring an artifact. When applyDSID is
// non-empty, the extraction and token update go through the daemon HTTP API.
func (s *Server) TasteURL(ctx context.Context, targetURL, applyDSID string) (any, error) {
	if strings.TrimSpace(targetURL) == "" {
		return nil, fmt.Errorf("url is required")
	}
	if applyDSID != "" {
		return s.taste(ctx, map[string]any{"id": applyDSID, "url": targetURL, "applyToTokens": true})
	}
	s.browserMu.Lock()
	renderer := s.browser
	s.browserMu.Unlock()
	profile, err := renderer.TasteExtract(ctx, targetURL)
	if err != nil {
		return nil, err
	}
	return map[string]any{"profile": profile, "tokens": browser.TasteToTokens(profile)}, nil
}

func (s *Server) deleteArtifact(ctx context.Context, args map[string]any) (any, error) {
	id, err := requireID(args)
	if err != nil {
		return nil, err
	}
	if err := s.ensureDaemon(ctx); err != nil {
		return nil, err
	}
	var result map[string]any
	if err := s.doDaemonJSON(ctx, http.MethodDelete, "/api/artifacts/"+url.PathEscape(id), nil, &result); err != nil {
		return nil, err
	}
	return result, nil
}
