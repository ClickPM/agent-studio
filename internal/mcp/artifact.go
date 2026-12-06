package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"github.com/agent-studio/studio/internal/browser"
	"github.com/agent-studio/studio/internal/conformance"
	"github.com/agent-studio/studio/internal/store"
	"github.com/agent-studio/studio/internal/types"
	"github.com/google/uuid"
)

// Artifact executes one unified Artifact action and returns JSON-compatible data.
func (s *Server) Artifact(ctx context.Context, args map[string]any) (any, error) {
	action := strings.ToLower(strings.TrimSpace(argString(args, "action")))
	if action == "" {
		return nil, fmt.Errorf("action is required")
	}
	switch action {
	case "quickstart":
		existing, err := s.store.List()
		if err != nil {
			return nil, err
		}
		recommendation := s.registry.Quickstart(argString(args, "intent"), existing)
		result := map[string]any{"recommendation": recommendation}
		if argBool(args, "create", false) {
			createArgs := map[string]any{
				"type": argString(args, "type"), "title": argString(args, "title"),
				"designSystemId": argStringAny(args, "design_system_id", "designSystemId"), "sessionId": argStringAny(args, "session_id", "sessionId"), "agentName": argStringAny(args, "agent_name", "agentName"),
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
		filter := store.ListFilter{Query: argString(args, "q")}
		if value := argString(args, "type"); value != "" {
			typeID := types.ArtifactTypeID(value)
			filter.Type = &typeID
		}
		artifacts, err := s.store.List(filter)
		if err != nil {
			return nil, err
		}
		if artifacts == nil {
			artifacts = make([]*types.Artifact, 0)
		}
		return map[string]any{"artifacts": artifacts}, nil
	case "get":
		artifact, err := s.requireArtifact(args)
		if err != nil {
			return nil, err
		}
		spec, ok := s.registry.Get(artifact.Type)
		if !ok {
			if err := s.registry.LoadCustomTypes(s.homeDir); err != nil {
				return nil, err
			}
			spec, ok = s.registry.Get(artifact.Type)
		}
		if !ok {
			return nil, fmt.Errorf("artifact type %q is not registered", artifact.Type)
		}
		files, err := listArtifactFiles(artifact.RootDir)
		if err != nil {
			return nil, err
		}
		return map[string]any{"artifact": artifact, "typeSpec": spec, "files": files}, nil
	case "open":
		return s.openArtifact(ctx, args)
	case "check":
		return s.checkArtifact(args)
	case "snapshot", "export":
		artifact, err := s.requireArtifact(args)
		if err != nil {
			return nil, err
		}
		if err := s.ensureDaemon(ctx); err != nil {
			return nil, err
		}
		body := map[string]any{
			"path": argString(args, "path"), "width": argInt(args, "width", 0), "height": argInt(args, "height", 0),
			"theme": argString(args, "theme"), "format": argString(args, "format"), "outputPath": argStringAny(args, "output_path", "outputPath"),
			"landscape": argBool(args, "landscape", false), "fps": argInt(args, "fps", 0), "durationSec": argFloatAny(args, 0, "duration_sec", "durationSec"),
			"sheetName": argStringAny(args, "sheet_name", "sheetName"),
		}
		var result map[string]any
		endpoint := "/api/artifacts/" + url.PathEscape(artifact.ID) + "/" + action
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

func (s *Server) requireArtifact(args map[string]any) (*types.Artifact, error) {
	id := argString(args, "id")
	if id == "" {
		return nil, fmt.Errorf("id is required")
	}
	artifact, err := s.store.Get(id)
	if err != nil {
		return nil, err
	}
	return artifact, nil
}

func (s *Server) createArtifact(ctx context.Context, args map[string]any) (any, error) {
	typeID := types.ArtifactTypeID(argString(args, "type"))
	if typeID == "" {
		return nil, fmt.Errorf("type is required")
	}
	if err := s.registry.LoadCustomTypes(s.homeDir); err != nil {
		return nil, err
	}
	if _, ok := s.registry.Get(typeID); !ok {
		return nil, fmt.Errorf("unknown artifact type %q", typeID)
	}
	if s.daemonReachable(ctx) {
		var result map[string]any
		body := map[string]any{
			"type": string(typeID), "title": argString(args, "title"), "designSystemId": argStringAny(args, "design_system_id", "designSystemId"),
			"sessionId": argStringAny(args, "session_id", "sessionId"), "agentName": argStringAny(args, "agent_name", "agentName"),
		}
		if err := s.doDaemonJSON(ctx, http.MethodPost, "/api/artifacts", body, &result); err != nil {
			return nil, err
		}
		return result, nil
	}
	spec, _ := s.registry.Get(typeID)
	title := strings.TrimSpace(argString(args, "title"))
	if title == "" {
		title = "Untitled " + spec.Name
	}
	id := uuid.NewString()
	artifact := &types.Artifact{
		ID: id, Type: typeID, Title: title, RootDir: filepath.Join(s.homeDir, "artifacts", id),
		DesignSystemID: argStringAny(args, "design_system_id", "designSystemId"), SessionID: argStringAny(args, "session_id", "sessionId"), AgentName: argStringAny(args, "agent_name", "agentName"),
	}
	var ds *types.Artifact
	if artifact.DesignSystemID != "" {
		var err error
		ds, err = s.store.Get(artifact.DesignSystemID)
		if err != nil {
			return nil, err
		}
		if ds.Type != types.TypeDesignSystem {
			return nil, fmt.Errorf("designSystemId must reference a design-system artifact")
		}
	}
	if err := s.registry.Scaffold(typeID, artifact.RootDir, title); err != nil {
		_ = os.RemoveAll(artifact.RootDir)
		return nil, err
	}
	if err := s.store.Create(artifact); err != nil {
		_ = os.RemoveAll(artifact.RootDir)
		return nil, err
	}
	rollback := func() {
		_ = s.store.Delete(artifact.ID)
		_ = os.RemoveAll(artifact.RootDir)
	}
	if artifact.Type == types.TypeDesignSystem {
		if err := s.store.GenerateDesignSystem(artifact.RootDir); err != nil {
			rollback()
			return nil, err
		}
	}
	if ds != nil {
		if err := s.store.InstallDesignSystem(ds, artifact); err != nil {
			rollback()
			return nil, err
		}
		updated, err := s.store.Get(artifact.ID)
		if err != nil {
			rollback()
			return nil, err
		}
		artifact = updated
	}
	return map[string]any{"artifact": artifact}, nil
}

func (s *Server) openArtifact(ctx context.Context, args map[string]any) (any, error) {
	artifact, err := s.requireArtifact(args)
	if err != nil {
		return nil, err
	}
	if err := s.ensureDaemon(ctx); err != nil {
		return nil, err
	}
	viewURL := s.DaemonURL() + "/a/" + url.PathEscape(artifact.ID)
	result := map[string]any{
		"view_url": viewURL, "daemon_url": s.DaemonURL(), "opened_system_browser": false,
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

func (s *Server) checkArtifact(args map[string]any) (any, error) {
	artifact, err := s.requireArtifact(args)
	if err != nil {
		return nil, err
	}
	diagnostics, err := conformance.CheckArtifact(artifact.RootDir, artifact.Type)
	if err != nil {
		return nil, err
	}
	if diagnostics == nil {
		diagnostics = make([]types.Diagnostic, 0)
	}
	errorCount, warningCount := 0, 0
	for _, diagnostic := range diagnostics {
		switch diagnostic.Severity {
		case "error":
			errorCount++
		case "warning":
			warningCount++
		}
	}
	return map[string]any{"diagnostics": diagnostics, "errorCount": errorCount, "warningCount": warningCount, "passed": errorCount == 0}, nil
}

// GenerateDesignSystem refreshes the generated files for a design-system artifact.
func (s *Server) GenerateDesignSystem(ctx context.Context, id string) (any, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return nil, fmt.Errorf("id is required")
	}
	artifact, err := s.store.Get(id)
	if err != nil {
		return nil, err
	}
	if artifact.Type != types.TypeDesignSystem {
		return nil, fmt.Errorf("artifact is not a design-system")
	}
	if s.daemonReachable(ctx) {
		var result map[string]any
		if err := s.doDaemonJSON(ctx, http.MethodPost, "/api/artifacts/"+url.PathEscape(artifact.ID)+"/design-system/generate", map[string]any{}, &result); err != nil {
			return nil, err
		}
		return result, nil
	}
	if err := s.store.GenerateDesignSystem(artifact.RootDir); err != nil {
		return nil, err
	}
	return map[string]any{
		"ok": true, "id": artifact.ID,
		"files": []string{"project/tokens.css", "project/DESIGN.md", "project/manifest.json"},
	}, nil
}

func (s *Server) installDesignSystem(ctx context.Context, args map[string]any) (any, error) {
	artifact, err := s.requireArtifact(args)
	if err != nil {
		return nil, err
	}
	id := argStringAny(args, "design_system_id", "designSystemId")
	if id == "" {
		return nil, fmt.Errorf("designSystemId is required")
	}
	if s.daemonReachable(ctx) {
		var result map[string]any
		if err := s.doDaemonJSON(ctx, http.MethodPost, "/api/artifacts/"+url.PathEscape(artifact.ID)+"/design-system/install", map[string]any{"designSystemId": id}, &result); err != nil {
			return nil, err
		}
		return result, nil
	}
	ds, err := s.store.Get(id)
	if err != nil {
		return nil, err
	}
	if ds.Type != types.TypeDesignSystem {
		return nil, fmt.Errorf("designSystemId must reference a design-system artifact")
	}
	if err := s.store.InstallDesignSystem(ds, artifact); err != nil {
		return nil, err
	}
	updated, err := s.store.Get(artifact.ID)
	if err != nil {
		return nil, err
	}
	s.notifyDaemon(ctx, artifact.ID, "artifact.updated", updated)
	return map[string]any{"ok": true, "artifact": updated}, nil
}

func (s *Server) taste(ctx context.Context, args map[string]any) (any, error) {
	artifact, err := s.requireArtifact(args)
	if err != nil {
		return nil, err
	}
	targetURL := argString(args, "url")
	if targetURL == "" {
		return nil, fmt.Errorf("url is required")
	}
	apply := argBoolAny(args, false, "apply_to_tokens", "applyToTokens")
	if s.daemonReachable(ctx) {
		var result map[string]any
		if err := s.doDaemonJSON(ctx, http.MethodPost, "/api/artifacts/"+url.PathEscape(artifact.ID)+"/taste", map[string]any{"url": targetURL, "applyToTokens": apply}, &result); err != nil {
			return nil, err
		}
		return result, nil
	}
	if apply && artifact.Type != types.TypeDesignSystem {
		return nil, fmt.Errorf("applyToTokens requires a design-system artifact")
	}
	s.browserMu.Lock()
	renderer := s.browser
	s.browserMu.Unlock()
	profile, err := renderer.TasteExtract(ctx, targetURL)
	if err != nil {
		return nil, err
	}
	tokens := browser.TasteToTokens(profile)
	if apply {
		data, err := json.MarshalIndent(tokens, "", "  ")
		if err != nil {
			return nil, err
		}
		output := filepath.Join(artifact.RootDir, "project", "tokens.json")
		if err := writeAtomic(output, append(data, '\n'), 0o644); err != nil {
			return nil, err
		}
		if err := s.store.GenerateDesignSystem(artifact.RootDir); err != nil {
			return nil, err
		}
		s.notifyDaemon(ctx, artifact.ID, "files.changed", map[string]any{"paths": []string{"project/tokens.json", "project/tokens.css", "project/DESIGN.md", "project/manifest.json"}})
	}
	return map[string]any{"profile": profile, "tokens": tokens}, nil
}

// TasteURL extracts a profile without requiring an artifact. applyDSID optionally
// installs the generated tokens into a design-system artifact.
func (s *Server) TasteURL(ctx context.Context, targetURL, applyDSID string) (any, error) {
	if strings.TrimSpace(targetURL) == "" {
		return nil, fmt.Errorf("url is required")
	}
	args := map[string]any{"url": targetURL, "applyToTokens": applyDSID != ""}
	if applyDSID != "" {
		if _, err := s.store.Get(applyDSID); err != nil {
			return nil, err
		}
		args["id"] = applyDSID
		return s.taste(ctx, args)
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
	artifact, err := s.requireArtifact(args)
	if err != nil {
		return nil, err
	}
	if s.daemonReachable(ctx) {
		var result map[string]any
		if err := s.doDaemonJSON(ctx, http.MethodDelete, "/api/artifacts/"+url.PathEscape(artifact.ID), nil, &result); err != nil {
			return nil, err
		}
		return result, nil
	}
	expected := filepath.Join(s.homeDir, "artifacts", artifact.ID)
	canonicalExpected, err := filepath.EvalSymlinks(expected)
	if err != nil {
		return nil, err
	}
	resolved, err := filepath.EvalSymlinks(artifact.RootDir)
	if err != nil {
		return nil, err
	}
	if filepath.Clean(resolved) != filepath.Clean(canonicalExpected) {
		return nil, fmt.Errorf("artifact root is not the managed artifact directory")
	}
	if err := s.store.Delete(artifact.ID); err != nil {
		return nil, err
	}
	if err := os.RemoveAll(artifact.RootDir); err != nil {
		return nil, err
	}
	return map[string]any{"deleted": true}, nil
}

func listArtifactFiles(root string) ([]string, error) {
	files := make([]string, 0)
	err := filepath.WalkDir(root, func(filePath string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.Type()&os.ModeSymlink != 0 || entry.IsDir() {
			return nil
		}
		rel, err := filepath.Rel(root, filePath)
		if err != nil {
			return err
		}
		files = append(files, filepath.ToSlash(rel))
		return nil
	})
	return files, err
}
