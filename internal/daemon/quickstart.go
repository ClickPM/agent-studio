package daemon

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"regexp"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/artifact-studio/studio/internal/guides"
	"github.com/artifact-studio/studio/internal/store"
	"github.com/artifact-studio/studio/internal/types"
)

const (
	quickstartMaxStarterContentBytes = 65536
	quickstartMaxDesignMDBytes       = 4096
)

var cssVarDeclPattern = regexp.MustCompile(`(--[a-zA-Z0-9_-]+)\s*:`)

// QuickstartStarterFile describes one starter file returned by quickstart (§9.3).
type QuickstartStarterFile struct {
	Path    string  `json:"path"`
	Size    int     `json:"size"`
	Content *string `json:"content,omitempty"`
}

// QuickstartDesignSystem summarizes the project's default design system (§9.3).
type QuickstartDesignSystem struct {
	ID           string   `json:"id"`
	Version      int      `json:"version"`
	Name         string   `json:"name"`
	CSSVariables []string `json:"cssVariables"`
	DesignMD     string   `json:"designMd"`
}

// QuickstartResult is the shared payload for HTTP /api/quickstart and MCP
// studio_quickstart (§7, §9.3, §12).
type QuickstartResult struct {
	RecommendedType types.ArtifactTypeID    `json:"recommendedType"`
	TypeSpec        *types.TypeSpec         `json:"typeSpec"`
	Guide           string                  `json:"guide"`
	StarterFiles    []QuickstartStarterFile `json:"starterFiles"`
	DesignSystem    *QuickstartDesignSystem `json:"designSystem"`
	Project         *types.Project          `json:"project"`
	Warnings        []types.Diagnostic      `json:"warnings,omitempty"`
}

type quickstartRequest struct {
	Type    string `json:"type"`
	Intent  string `json:"intent"`
	Project string `json:"project"`
}

func (s *Server) quickstart(w http.ResponseWriter, r *http.Request) {
	var req quickstartRequest
	if r.Method == http.MethodPost && r.Body != nil && r.ContentLength != 0 {
		if err := s.decodeJSON(r, &req); err != nil {
			writeServiceError(w, err)
			return
		}
	}
	q := r.URL.Query()
	if strings.TrimSpace(req.Type) == "" {
		req.Type = q.Get("type")
	}
	if strings.TrimSpace(req.Intent) == "" {
		req.Intent = q.Get("intent")
	}
	if strings.TrimSpace(req.Project) == "" {
		req.Project = q.Get("project")
	}

	result, status, code, msg, err := s.buildQuickstart(r.Context(), req)
	if err != nil {
		if status > 0 {
			writeError(w, status, code, msg)
		} else {
			writeServiceError(w, err)
		}
		return
	}
	writeJSON(w, http.StatusOK, result)
}

func (s *Server) buildQuickstart(ctx context.Context, req quickstartRequest) (*QuickstartResult, int, string, string, error) {
	if err := s.registry.LoadCustomTypes(s.homeDir); err != nil {
		return nil, 0, "", "", err
	}

	projectRef := strings.TrimSpace(req.Project)
	if projectRef == "" {
		projectRef = store.DefaultProjectSlug
	}
	proj, err := s.store.GetProject(ctx, projectRef)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, http.StatusNotFound, "not_found", fmt.Sprintf("project %q not found", projectRef), err
		}
		return nil, 0, "", "", err
	}

	var spec *types.TypeSpec
	if trimmed := strings.TrimSpace(req.Type); trimmed != "" {
		found, ok := s.registry.Get(types.ArtifactTypeID(trimmed))
		if !ok {
			return nil, http.StatusBadRequest, "invalid_params", fmt.Sprintf("unknown artifact type %q", trimmed), errors.New("unknown artifact type")
		}
		spec = found
	} else {
		existing, err := s.store.List(store.ListFilter{ProjectID: proj.ID, Limit: 100})
		if err != nil {
			return nil, 0, "", "", err
		}
		rec := s.registry.Quickstart(req.Intent, existing)
		spec = rec.Type
	}
	if spec == nil {
		return nil, http.StatusInternalServerError, "internal_error", "failed to resolve artifact type", errors.New("nil type spec")
	}

	starterFiles, err := s.buildStarterFiles(spec)
	if err != nil {
		return nil, http.StatusInternalServerError, "scaffold_failed", err.Error(), err
	}

	dsSummary, warnings, err := s.resolveProjectDefaultDS(ctx, proj)
	if err != nil {
		return nil, 0, "", "", err
	}

	return &QuickstartResult{
		RecommendedType: spec.ID,
		TypeSpec:        spec,
		Guide:           guides.ForSpec(spec),
		StarterFiles:    starterFiles,
		DesignSystem:    dsSummary,
		Project:         proj,
		Warnings:        warnings,
	}, 0, "", "", nil
}

func (s *Server) buildStarterFiles(spec *types.TypeSpec) ([]QuickstartStarterFile, error) {
	scaffoldDir, err := os.MkdirTemp("", "studio-quickstart-*")
	if err != nil {
		return nil, err
	}
	defer func() { _ = os.RemoveAll(scaffoldDir) }()

	if err := s.registry.Scaffold(spec.ID, scaffoldDir, "Starter "+spec.Name); err != nil {
		return nil, err
	}
	changes, err := collectDirectoryChanges(scaffoldDir)
	if err != nil {
		return nil, err
	}
	starterFiles := make([]QuickstartStarterFile, 0, len(changes))
	for _, ch := range changes {
		sf := QuickstartStarterFile{Path: ch.Path, Size: len(ch.Content)}
		if len(ch.Content) <= quickstartMaxStarterContentBytes && utf8.Valid(ch.Content) && bytes.IndexByte(ch.Content, 0) < 0 {
			content := string(ch.Content)
			sf.Content = &content
		}
		starterFiles = append(starterFiles, sf)
	}
	return starterFiles, nil
}

func (s *Server) resolveProjectDefaultDS(ctx context.Context, proj *types.Project) (*QuickstartDesignSystem, []types.Diagnostic, error) {
	if proj == nil || proj.DesignSystemID == nil || strings.TrimSpace(*proj.DesignSystemID) == "" {
		return nil, nil, nil
	}
	dsID := strings.TrimSpace(*proj.DesignSystemID)
	ds, err := s.store.GetContext(ctx, dsID)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			return nil, nil, err
		}
		reason := "does not exist"
		if inc, incErr := s.store.GetIncludingDeleted(ctx, dsID); incErr == nil && inc.DeletedAt != nil {
			reason = "was soft-deleted"
		} else if incErr != nil && !errors.Is(incErr, os.ErrNotExist) {
			return nil, nil, incErr
		}
		return nil, []types.Diagnostic{{
			Code:     "ds.default_unavailable",
			Severity: "warning",
			Message:  fmt.Sprintf("project default design system %s %s", dsID, reason),
		}}, nil
	}
	if ds.Type != types.TypeDesignSystem {
		return nil, []types.Diagnostic{{
			Code:     "ds.default_unavailable",
			Severity: "warning",
			Message:  fmt.Sprintf("project default design system %s has type %q instead of %q", ds.ID, ds.Type, types.TypeDesignSystem),
		}}, nil
	}

	var warnings []types.Diagnostic
	cssVars := make([]string, 0)
	cssBytes, _, cssErr := s.versioning.ReadFile(ctx, ds.ID, ds.CurrentVersion, "project/tokens.css")
	if cssErr != nil {
		if !errors.Is(cssErr, os.ErrNotExist) {
			return nil, nil, fmt.Errorf("read project/tokens.css for design system %s: %w", ds.ID, cssErr)
		}
		warnings = append(warnings, types.Diagnostic{
			Code:     "ds.not_generated",
			Severity: "warning",
			File:     "project/tokens.css",
			Message:  fmt.Sprintf("project default design system %s has not generated tokens.css yet", ds.ID),
		})
	} else {
		cssVars = extractCSSVariables(string(cssBytes))
	}

	designMD := ""
	mdBytes, _, mdErr := s.versioning.ReadFile(ctx, ds.ID, ds.CurrentVersion, "project/DESIGN.md")
	if mdErr != nil {
		if !errors.Is(mdErr, os.ErrNotExist) {
			return nil, nil, fmt.Errorf("read project/DESIGN.md for design system %s: %w", ds.ID, mdErr)
		}
	} else {
		designMD = truncateUTF8Bytes(string(mdBytes), quickstartMaxDesignMDBytes)
	}

	return &QuickstartDesignSystem{
		ID:           ds.ID,
		Version:      ds.CurrentVersion,
		Name:         ds.Title,
		CSSVariables: cssVars,
		DesignMD:     designMD,
	}, warnings, nil
}

func extractCSSVariables(css string) []string {
	seen := make(map[string]struct{})
	out := make([]string, 0)
	for _, match := range cssVarDeclPattern.FindAllStringSubmatch(css, -1) {
		name := match[1]
		if _, ok := seen[name]; !ok {
			seen[name] = struct{}{}
			out = append(out, name)
		}
	}
	sort.Strings(out)
	return out
}

func truncateUTF8Bytes(value string, maxBytes int) string {
	if len(value) <= maxBytes {
		return value
	}
	cut := maxBytes
	for cut > 0 && !utf8.RuneStart(value[cut]) {
		cut--
	}
	return value[:cut]
}
