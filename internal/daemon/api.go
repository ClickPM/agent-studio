package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/artifact-studio/studio/internal/auth"
	"github.com/artifact-studio/studio/internal/dc"
	"github.com/artifact-studio/studio/internal/exporters"
	"github.com/artifact-studio/studio/internal/registry"
	"github.com/artifact-studio/studio/internal/store"
	"github.com/artifact-studio/studio/internal/types"
	"github.com/artifact-studio/studio/internal/versioning"
	"github.com/go-chi/chi/v5"
)

const maxOptimisticRetries = 5

func (s *Server) healthz(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) health(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":            true,
		"version":       Version,
		"mode":          s.Mode(),
		"publicUrl":     s.PublicOrigin(),
		"contentUrl":    s.ContentOrigin(),
		"schemaVersion": store.SchemaVersion,
	})
}

func (s *Server) listTypes(w http.ResponseWriter, _ *http.Request) {
	if err := s.registry.LoadCustomTypes(s.homeDir); err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"types": s.registry.Types()})
}

func (s *Server) importClaudeType(w http.ResponseWriter, r *http.Request) {
	var body struct {
		SrcPath string `json:"srcPath"`
		ID      string `json:"id"`
		Name    string `json:"name"`
	}
	if err := s.decodeJSON(r, &body); err != nil {
		writeServiceError(w, err)
		return
	}
	if strings.TrimSpace(body.SrcPath) == "" || strings.TrimSpace(body.ID) == "" {
		writeError(w, http.StatusBadRequest, "invalid_request", "srcPath and id are required")
		return
	}
	if err := registry.ImportClaudeHTML(body.SrcPath, filepath.Join(s.homeDir, "custom-types"), body.ID, body.Name); err != nil {
		writeError(w, http.StatusBadRequest, "import_failed", err.Error())
		return
	}
	if err := s.registry.LoadCustomTypes(s.homeDir); err != nil {
		writeServiceError(w, err)
		return
	}
	spec, ok := s.registry.Get(types.ArtifactTypeID(body.ID))
	if !ok {
		writeError(w, http.StatusInternalServerError, "import_failed", "imported type was not registered")
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"type": spec})
}

func (s *Server) listArtifacts(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	inc := strings.ToLower(strings.TrimSpace(q.Get("includeDeleted")))
	filter := store.ListFilter{
		Query:          strings.TrimSpace(q.Get("q")),
		IncludeDeleted: inc == "true" || inc == "1",
	}
	if value := strings.TrimSpace(q.Get("type")); value != "" {
		typeID := types.ArtifactTypeID(value)
		filter.Type = &typeID
	}
	if projectRef := strings.TrimSpace(q.Get("project")); projectRef != "" {
		proj, err := s.store.GetProject(r.Context(), projectRef)
		if err != nil {
			writeServiceError(w, err)
			return
		}
		filter.ProjectID = proj.ID
	}
	limit := 100
	if rawLimit := strings.TrimSpace(q.Get("limit")); rawLimit != "" {
		parsed, err := strconv.Atoi(rawLimit)
		if err != nil || parsed < 1 {
			writeError(w, http.StatusBadRequest, "invalid_request", "limit must be a positive integer")
			return
		}
		if parsed > 200 {
			parsed = 200
		}
		limit = parsed
	}
	if rawCursor := strings.TrimSpace(q.Get("cursor")); rawCursor != "" {
		cursor, err := decodeArtifactCursor(rawCursor)
		if err != nil {
			writeServiceError(w, err)
			return
		}
		filter.CursorUpdatedAt = cursor.UpdatedAt
		filter.CursorID = cursor.ID
	}
	filter.Limit = limit + 1

	artifacts, err := s.store.List(filter)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	var nextCursor *string
	if len(artifacts) > limit {
		artifacts = artifacts[:limit]
		encoded := encodeArtifactCursor(artifacts[len(artifacts)-1])
		nextCursor = &encoded
	}
	if artifacts == nil {
		artifacts = make([]*types.Artifact, 0)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"artifacts":  artifacts,
		"nextCursor": nextCursor,
	})
}

func (s *Server) createArtifact(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Project        string               `json:"project"`
		Type           types.ArtifactTypeID `json:"type"`
		Title          string               `json:"title"`
		Files          []fileInput          `json:"files"`
		ReplaceAll     bool                 `json:"replaceAll"`
		DesignSystemID string               `json:"designSystemId"`
		Message        string               `json:"message"`
		Check          *bool                `json:"check"`
		PreferEmbedded bool                 `json:"preferEmbedded"`
		SessionID      string               `json:"sessionId"`
		AgentName      string               `json:"agentName"`
	}
	if err := s.decodeJSON(r, &body); err != nil {
		writeServiceError(w, err)
		return
	}
	if body.Type == "" {
		writeError(w, http.StatusBadRequest, "invalid_request", "type is required")
		return
	}
	if err := s.registry.LoadCustomTypes(s.homeDir); err != nil {
		writeServiceError(w, err)
		return
	}
	spec, ok := s.registry.Get(body.Type)
	if !ok {
		writeError(w, http.StatusBadRequest, "unknown_type", fmt.Sprintf("unknown artifact type %q", body.Type))
		return
	}
	fileChanges, err := parseFileInputs(body.Files)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	title := strings.TrimSpace(body.Title)
	if title == "" {
		title = "Untitled " + spec.Name
	}

	projectRef := strings.TrimSpace(body.Project)
	if projectRef == "" {
		projectRef = store.DefaultProjectSlug
	}
	proj, err := s.store.GetProject(r.Context(), projectRef)
	if err != nil {
		writeServiceError(w, err)
		return
	}

	var dsChanges []store.FileChange
	var meta *versioning.MetadataUpdate
	var extraDiags []types.Diagnostic

	dsID := strings.TrimSpace(body.DesignSystemID)
	fromProjectDefault := false
	if dsID == "" && !body.ReplaceAll && spec.SupportsDS && proj.DesignSystemID != nil && *proj.DesignSystemID != "" {
		dsID = *proj.DesignSystemID
		fromProjectDefault = true
	}
	if dsID != "" {
		ds, err := s.store.GetContext(r.Context(), dsID)
		if err != nil {
			if !fromProjectDefault {
				writeServiceError(w, err)
				return
			}
			if !errors.Is(err, os.ErrNotExist) {
				writeServiceError(w, err)
				return
			}
			reason := "does not exist"
			if inc, incErr := s.store.GetIncludingDeleted(r.Context(), dsID); incErr == nil && inc.DeletedAt != nil {
				reason = "was soft-deleted"
			} else if incErr != nil && !errors.Is(incErr, os.ErrNotExist) {
				writeServiceError(w, incErr)
				return
			}
			extraDiags = append(extraDiags, types.Diagnostic{
				Code:     "ds.default_unavailable",
				Severity: "warning",
				Message:  fmt.Sprintf("project default design system %s %s; skipped automatic install", dsID, reason),
			})
		} else if ds.Type != types.TypeDesignSystem {
			if !fromProjectDefault {
				writeError(w, http.StatusBadRequest, "invalid_design_system", "designSystemId must reference a design-system artifact")
				return
			}
			extraDiags = append(extraDiags, types.Diagnostic{
				Code:     "ds.default_unavailable",
				Severity: "warning",
				Message:  fmt.Sprintf("project default design system %s has type %q instead of %q; skipped automatic install", ds.ID, ds.Type, types.TypeDesignSystem),
			})
		} else {
			dsVer := ds.CurrentVersion
			cssBytes, _, cssErr := s.versioning.ReadFile(r.Context(), ds.ID, dsVer, "project/tokens.css")
			manifestBytes, _, manErr := s.versioning.ReadFile(r.Context(), ds.ID, dsVer, "project/manifest.json")
			if cssErr != nil || manErr != nil {
				if fromProjectDefault && (errors.Is(cssErr, os.ErrNotExist) || errors.Is(manErr, os.ErrNotExist)) {
					extraDiags = append(extraDiags, types.Diagnostic{
						Code:     "ds.not_generated",
						Severity: "warning",
						File:     "project/tokens.css",
						Message:  fmt.Sprintf("project default design system %s has not generated tokens.css yet", ds.ID),
					})
				} else {
					if cssErr != nil {
						writeServiceError(w, fmt.Errorf("read generated tokens.css from design system %s: %w", ds.ID, cssErr))
					} else {
						writeServiceError(w, fmt.Errorf("read generated manifest.json from design system %s: %w", ds.ID, manErr))
					}
					return
				}
			} else {
				dsChanges, err = store.ComputeInstallDesignSystemFiles(cssBytes, manifestBytes)
				if err != nil {
					writeError(w, http.StatusBadRequest, "invalid_design_system", err.Error())
					return
				}
				dsIDCopy := ds.ID
				meta = &versioning.MetadataUpdate{
					DesignSystemID:      &dsIDCopy,
					DesignSystemVersion: &dsVer,
				}
			}
		}
	}

	merged := make(map[string]versioning.Change, len(fileChanges)+len(dsChanges)+8)
	if !body.ReplaceAll {
		// Scaffold into an isolated temp dir, then collect every file as Changes so
		// only the versioning materializer ever writes inside <home>/artifacts/<id>/.
		scaffoldDir, err := os.MkdirTemp("", "studio-scaffold-*")
		if err != nil {
			writeServiceError(w, err)
			return
		}
		defer func() { _ = os.RemoveAll(scaffoldDir) }()

		if err := s.registry.Scaffold(body.Type, scaffoldDir, title); err != nil {
			writeError(w, http.StatusInternalServerError, "scaffold_failed", err.Error())
			return
		}
		scaffoldFiles, err := collectDirectoryChanges(scaffoldDir)
		if err != nil {
			writeServiceError(w, err)
			return
		}
		for _, ch := range scaffoldFiles {
			merged[ch.Path] = ch
		}
		for _, fc := range dsChanges {
			merged[fc.Path] = versioning.Change{Path: fc.Path, Content: fc.Content}
		}
	} else {
		for _, fc := range dsChanges {
			merged[fc.Path] = versioning.Change{Path: fc.Path, Content: fc.Content}
		}
	}

	callerPaths := make(map[string]bool, len(fileChanges))
	for _, ch := range fileChanges {
		merged[ch.Path] = ch
		callerPaths[ch.Path] = true
	}

	if body.Type == types.TypeDesignSystem && !body.ReplaceAll {
		tokensCh, hasTokens := merged["project/tokens.json"]
		if !hasTokens {
			writeError(w, http.StatusInternalServerError, "scaffold_failed", "design-system scaffold did not emit project/tokens.json")
			return
		}
		tokensBytes := tokensCh.Content
		if tokensCh.BlobSHA256 != "" {
			var err error
			tokensBytes, err = s.blobs.ReadBytes(tokensCh.BlobSHA256)
			if err != nil {
				writeServiceError(w, &versioning.BlobMissingError{SHA256: tokensCh.BlobSHA256})
				return
			}
		}
		generated, err := store.ComputeDesignSystemFiles(tokensBytes)
		if err != nil {
			writeServiceError(w, err)
			return
		}
		for _, fc := range generated {
			if !callerPaths[fc.Path] {
				merged[fc.Path] = versioning.Change{Path: fc.Path, Content: fc.Content}
			}
		}
	}

	changes := sortedChanges(merged)
	res, err := s.versioning.Commit(r.Context(), versioning.CommitRequest{
		Kind:      "create",
		Message:   body.Message,
		Principal: versioningPrincipal(r, body.SessionID),
		Create: &versioning.CreateSpec{
			ProjectID: proj.ID,
			Type:      body.Type,
			Title:     title,
		},
		Changes:  changes,
		Metadata: meta,
	})
	if err != nil {
		writeServiceError(w, err)
		return
	}
	runCheck := body.Check == nil || *body.Check
	pub, err := s.buildPublishResult(r.Context(), r, res, runCheck, body.PreferEmbedded, extraDiags...)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	s.emit("artifact.created", res.Artifact.ID, res.Artifact)
	writeJSON(w, http.StatusCreated, pub)
}

func (s *Server) getArtifact(w http.ResponseWriter, r *http.Request) {
	artifact, err := s.artifact(chi.URLParam(r, "id"))
	if err != nil {
		writeServiceError(w, err)
		return
	}
	spec, ok := s.registry.Get(artifact.Type)
	if !ok {
		writeError(w, http.StatusInternalServerError, "unknown_type", "artifact type is not registered")
		return
	}
	verMeta, err := s.versioning.GetVersionMeta(r.Context(), artifact.ID, artifact.CurrentVersion)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	manifest, err := s.versioning.Manifest(r.Context(), artifact.ID, artifact.CurrentVersion)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	dsStatus, err := s.computeDSStatus(r.Context(), artifact)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	w.Header().Set("ETag", fmt.Sprintf("\"v%d\"", artifact.CurrentVersion))
	writeJSON(w, http.StatusOK, map[string]any{
		"artifact":     artifact,
		"typeSpec":     spec,
		"version":      verMeta,
		"files":        manifest,
		"designSystem": dsStatus,
	})
}

func (s *Server) updateArtifact(w http.ResponseWriter, r *http.Request) {
	artifact, err := s.artifact(chi.URLParam(r, "id"))
	if err != nil {
		writeServiceError(w, err)
		return
	}
	var body struct {
		Title          *string `json:"title"`
		Project        *string `json:"project"`
		DesignSystemID *string `json:"designSystemId"`
	}
	if err := s.decodeJSON(r, &body); err != nil {
		writeServiceError(w, err)
		return
	}
	if body.Title != nil && strings.TrimSpace(*body.Title) == "" {
		writeError(w, http.StatusBadRequest, "invalid_request", "title cannot be empty")
		return
	}
	var projectID *string
	if body.Project != nil {
		proj, err := s.store.GetProject(r.Context(), strings.TrimSpace(*body.Project))
		if err != nil {
			writeServiceError(w, err)
			return
		}
		projectID = &proj.ID
	}
	if body.DesignSystemID != nil && *body.DesignSystemID != "" {
		if body.Title != nil || projectID != nil {
			if _, err := s.store.UpdateMetadata(artifact.ID, body.Title, projectID, false); err != nil {
				writeServiceError(w, err)
				return
			}
		}
		res, status, code, msg, err := s.commitInstallDesignSystem(r.Context(), r, artifact.ID, *body.DesignSystemID, nil)
		if err != nil {
			if status > 0 {
				writeError(w, status, code, msg)
			} else {
				writeServiceError(w, err)
			}
			return
		}
		s.emit("artifact.updated", res.Artifact.ID, res.Artifact)
		writeJSON(w, http.StatusOK, map[string]any{"artifact": res.Artifact, "version": res.Version.Number})
		return
	}
	clearDS := body.DesignSystemID != nil && *body.DesignSystemID == ""
	updated, err := s.store.UpdateMetadata(artifact.ID, body.Title, projectID, clearDS)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	principal := versioningPrincipal(r, "")
	s.recordActivity(r.Context(), store.ActivityInput{
		Actor:      principal.Actor,
		TokenName:  principal.TokenName,
		AgentLabel: principal.AgentLabel,
		ProjectID:  updated.ProjectID,
		ArtifactID: updated.ID,
		Action:     "artifact.update",
	})
	s.emitAgentActivity(agentActivityEvent{
		Actor:         principal.Actor,
		TokenName:     principal.TokenName,
		AgentLabel:    principal.AgentLabel,
		ProjectID:     updated.ProjectID,
		ArtifactID:    updated.ID,
		ArtifactTitle: updated.Title,
		Action:        "artifact.update",
	})
	s.emit("artifact.updated", updated.ID, updated)
	writeJSON(w, http.StatusOK, map[string]any{"artifact": updated})
}

func (s *Server) deleteArtifact(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if strings.TrimSpace(id) == "" {
		writeError(w, http.StatusBadRequest, "invalid_request", "artifact id is required")
		return
	}
	deletedArt, err := s.versioning.SoftDeleteArtifact(r.Context(), id)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	principal := versioningPrincipal(r, "")
	s.recordActivity(r.Context(), store.ActivityInput{
		Actor:      principal.Actor,
		TokenName:  principal.TokenName,
		AgentLabel: principal.AgentLabel,
		ProjectID:  deletedArt.ProjectID,
		ArtifactID: id,
		Action:     "artifact.delete",
	})
	s.emitAgentActivity(agentActivityEvent{
		Actor:         principal.Actor,
		TokenName:     principal.TokenName,
		AgentLabel:    principal.AgentLabel,
		ProjectID:     deletedArt.ProjectID,
		ArtifactID:    id,
		ArtifactTitle: deletedArt.Title,
		Action:        "artifact.delete",
	})
	s.hub.Broadcast(types.Event{
		Type:       "artifact.deleted",
		ProjectID:  deletedArt.ProjectID,
		ArtifactID: deletedArt.ID,
		Actor: &types.EventActor{
			Actor:      principal.Actor,
			TokenName:  principal.TokenName,
			AgentLabel: principal.AgentLabel,
		},
		Payload: map[string]any{
			"id":       deletedArt.ID,
			"artifact": deletedArt,
		},
		Timestamp: time.Now().UnixMilli(),
	})
	writeJSON(w, http.StatusOK, map[string]any{"deleted": true, "artifact": deletedArt})
}

func (s *Server) patchDC(w http.ResponseWriter, r *http.Request) {
	artifact, err := s.artifact(chi.URLParam(r, "id"))
	if err != nil {
		writeServiceError(w, err)
		return
	}
	var body struct {
		Path        string         `json:"path"`
		Mode        string         `json:"mode"`
		Start       int            `json:"start"`
		End         int            `json:"end"`
		Replacement string         `json:"replacement"`
		OldText     string         `json:"oldText"`
		NewText     string         `json:"newText"`
		Props       map[string]any `json:"props"`
	}
	if err := s.decodeJSON(r, &body); err != nil {
		writeServiceError(w, err)
		return
	}
	if err := versioning.ValidatePath(body.Path); err != nil {
		writeServiceError(w, err)
		return
	}
	if !strings.HasSuffix(strings.ToLower(body.Path), ".dc.html") {
		writeError(w, http.StatusBadRequest, "invalid_request", "DC patch path must end in .dc.html")
		return
	}
	switch body.Mode {
	case "range", "text", "props":
	default:
		writeError(w, http.StatusBadRequest, "invalid_request", "mode must be range, text, or props")
		return
	}

	principal := versioningPrincipal(r, "")
	var patched string
	res, err := s.retryCommit(r.Context(), artifact.ID, nil, func(head int) (*versioning.CommitRequest, error) {
		data, _, err := s.versioning.ReadFile(r.Context(), artifact.ID, head, body.Path)
		if err != nil {
			return nil, err
		}
		source := string(data)
		switch body.Mode {
		case "range":
			patched, err = dc.PatchRange(source, dc.SourceRange{Start: body.Start, End: body.End}, body.Replacement)
		case "text":
			patched, err = dc.PatchText(source, body.OldText, body.NewText)
		case "props":
			patched, err = dc.PatchProps(source, body.Props)
		}
		if err != nil {
			return nil, &patchFailedError{err: err}
		}
		base := head
		return &versioning.CommitRequest{
			ArtifactID:  artifact.ID,
			BaseVersion: &base,
			Kind:        "dc_patch",
			Principal:   principal,
			Changes:     []versioning.Change{{Path: body.Path, Content: []byte(patched)}},
		}, nil
	})
	if err != nil {
		var patchErr *patchFailedError
		if errors.As(err, &patchErr) {
			writeError(w, http.StatusBadRequest, "patch_failed", patchErr.err.Error())
			return
		}
		writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"path":    body.Path,
		"content": patched,
		"version": res.Version.Number,
	})
}

type patchFailedError struct{ err error }

func (e *patchFailedError) Error() string { return e.err.Error() }

func (s *Server) getData(w http.ResponseWriter, r *http.Request) {
	artifact, err := s.artifact(chi.URLParam(r, "id"))
	if err != nil {
		writeServiceError(w, err)
		return
	}
	rel := r.URL.Query().Get("path")
	if rel == "" || strings.HasSuffix(rel, "/") {
		manifest, err := s.versioning.Manifest(r.Context(), artifact.ID, 0)
		if err != nil {
			writeServiceError(w, err)
			return
		}
		mfiles := make([]store.ManifestFile, 0, len(manifest))
		for _, f := range manifest {
			mfiles = append(mfiles, store.ManifestFile{Path: f.Path, Size: f.Size})
		}
		entries, err := store.ListDataFromManifest(mfiles, rel)
		if err != nil {
			writeServiceError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"entries": entries})
		return
	}
	if err := store.ValidateDataPath(rel, true); err != nil {
		writeServiceError(w, err)
		return
	}
	data, _, err := s.versioning.ReadFile(r.Context(), artifact.ID, 0, rel)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	value, err := store.DecodeData(data)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"path": rel, "value": value})
}

func (s *Server) setData(w http.ResponseWriter, r *http.Request) {
	artifact, err := s.artifact(chi.URLParam(r, "id"))
	if err != nil {
		writeServiceError(w, err)
		return
	}
	var body struct {
		Value          json.RawMessage `json:"value"`
		BaseVersion    *int            `json:"baseVersion"`
		Message        string          `json:"message"`
		PreferEmbedded bool            `json:"preferEmbedded"`
	}
	if err := s.decodeJSON(r, &body); err != nil {
		writeServiceError(w, err)
		return
	}
	if len(body.Value) == 0 {
		writeError(w, http.StatusBadRequest, "invalid_request", "value is required")
		return
	}
	var value any
	if err := json.Unmarshal(body.Value, &value); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "value must be valid JSON")
		return
	}
	rel := r.URL.Query().Get("path")
	change, err := store.ComputeSetData(rel, value)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	res, err := s.versioning.Commit(r.Context(), versioning.CommitRequest{
		ArtifactID:  artifact.ID,
		BaseVersion: body.BaseVersion,
		Kind:        "data",
		Message:     body.Message,
		Principal:   versioningPrincipal(r, ""),
		Changes:     []versioning.Change{{Path: change.Path, Content: change.Content}},
	})
	if err != nil {
		writeServiceError(w, err)
		return
	}
	preferEmbedded := body.PreferEmbedded || r.Header.Get("X-Studio-Prefer-Embedded") == "1"
	reqPrincipal, _ := auth.PrincipalFromContext(r.Context())
	presented := s.presenter.PresentArtifact(r.Context(), reqPrincipal, artifact.ProjectID, artifact.ID, "data", preferEmbedded, false)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "version": res.Version.Number, "presented": presented})
}

func (s *Server) patchData(w http.ResponseWriter, r *http.Request) {
	artifact, err := s.artifact(chi.URLParam(r, "id"))
	if err != nil {
		writeServiceError(w, err)
		return
	}
	var body struct {
		Patch          map[string]any `json:"patch"`
		BaseVersion    *int           `json:"baseVersion"`
		Message        string         `json:"message"`
		PreferEmbedded bool           `json:"preferEmbedded"`
	}
	if err := s.decodeJSON(r, &body); err != nil {
		writeServiceError(w, err)
		return
	}
	if body.Patch == nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "patch must be a JSON object")
		return
	}
	rel := r.URL.Query().Get("path")
	if err := store.ValidateDataPath(rel, true); err != nil {
		writeServiceError(w, err)
		return
	}
	principal := versioningPrincipal(r, "")
	res, err := s.retryCommit(r.Context(), artifact.ID, body.BaseVersion, func(head int) (*versioning.CommitRequest, error) {
		data, _, err := s.versioning.ReadFile(r.Context(), artifact.ID, head, rel)
		if err != nil {
			return nil, err
		}
		change, err := store.ComputePatchData(rel, data, body.Patch)
		if err != nil {
			return nil, &versioning.InvalidRequestError{Reason: err.Error()}
		}
		base := head
		return &versioning.CommitRequest{
			ArtifactID:  artifact.ID,
			BaseVersion: &base,
			Kind:        "data",
			Message:     body.Message,
			Principal:   principal,
			Changes:     []versioning.Change{{Path: change.Path, Content: change.Content}},
		}, nil
	})
	if err != nil {
		writeServiceError(w, err)
		return
	}
	preferEmbedded := body.PreferEmbedded || r.Header.Get("X-Studio-Prefer-Embedded") == "1"
	reqPrincipal, _ := auth.PrincipalFromContext(r.Context())
	presented := s.presenter.PresentArtifact(r.Context(), reqPrincipal, artifact.ProjectID, artifact.ID, "data", preferEmbedded, false)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "version": res.Version.Number, "presented": presented})
}

func (s *Server) deleteData(w http.ResponseWriter, r *http.Request) {
	artifact, err := s.artifact(chi.URLParam(r, "id"))
	if err != nil {
		writeServiceError(w, err)
		return
	}
	rel := r.URL.Query().Get("path")
	if err := store.ValidateDataPath(rel, true); err != nil {
		writeServiceError(w, err)
		return
	}
	var body struct {
		BaseVersion    *int   `json:"baseVersion"`
		Message        string `json:"message"`
		PreferEmbedded bool   `json:"preferEmbedded"`
	}
	if r.Body != nil && r.ContentLength != 0 {
		if err := s.decodeJSON(r, &body); err != nil {
			writeServiceError(w, err)
			return
		}
	}
	principal := versioningPrincipal(r, "")
	res, err := s.retryCommit(r.Context(), artifact.ID, body.BaseVersion, func(head int) (*versioning.CommitRequest, error) {
		_, _, err := s.versioning.ReadFile(r.Context(), artifact.ID, head, rel)
		exists := err == nil
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
		change, err := store.ComputeDeleteData(rel, exists)
		if err != nil {
			return nil, err
		}
		base := head
		return &versioning.CommitRequest{
			ArtifactID:  artifact.ID,
			BaseVersion: &base,
			Kind:        "data",
			Message:     body.Message,
			Principal:   principal,
			Changes:     []versioning.Change{{Path: change.Path, Delete: true}},
		}, nil
	})
	if err != nil {
		writeServiceError(w, err)
		return
	}
	preferEmbedded := body.PreferEmbedded || r.Header.Get("X-Studio-Prefer-Embedded") == "1"
	reqPrincipal, _ := auth.PrincipalFromContext(r.Context())
	presented := s.presenter.PresentArtifact(r.Context(), reqPrincipal, artifact.ProjectID, artifact.ID, "data", preferEmbedded, false)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "version": res.Version.Number, "presented": presented})
}

func (s *Server) batchData(w http.ResponseWriter, r *http.Request) {
	artifact, err := s.artifact(chi.URLParam(r, "id"))
	if err != nil {
		writeServiceError(w, err)
		return
	}
	var body struct {
		Operations     *[]store.DataOperation `json:"operations"`
		BaseVersion    *int                   `json:"baseVersion"`
		Message        string                 `json:"message"`
		PreferEmbedded bool                   `json:"preferEmbedded"`
	}
	if err := s.decodeJSON(r, &body); err != nil {
		writeServiceError(w, err)
		return
	}
	if body.Operations == nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "operations is required")
		return
	}
	if len(*body.Operations) == 0 {
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "version": artifact.CurrentVersion})
		return
	}
	principal := versioningPrincipal(r, "")
	res, err := s.retryCommit(r.Context(), artifact.ID, body.BaseVersion, func(head int) (*versioning.CommitRequest, error) {
		readCurrent := func(p string) ([]byte, bool, error) {
			data, _, err := s.versioning.ReadFile(r.Context(), artifact.ID, head, p)
			if errors.Is(err, os.ErrNotExist) {
				return nil, false, nil
			}
			if err != nil {
				return nil, false, err
			}
			return data, true, nil
		}
		fileChanges, err := store.ComputeBatchData(*body.Operations, readCurrent)
		if err != nil {
			return nil, classifyDataError(err)
		}
		changes := make([]versioning.Change, 0, len(fileChanges))
		for _, fc := range fileChanges {
			changes = append(changes, versioning.Change{Path: fc.Path, Delete: fc.Delete, Content: fc.Content})
		}
		base := head
		return &versioning.CommitRequest{
			ArtifactID:  artifact.ID,
			BaseVersion: &base,
			Kind:        "data",
			Message:     body.Message,
			Principal:   principal,
			Changes:     changes,
		}, nil
	})
	if err != nil {
		writeServiceError(w, err)
		return
	}
	preferEmbedded := body.PreferEmbedded || r.Header.Get("X-Studio-Prefer-Embedded") == "1"
	reqPrincipal, _ := auth.PrincipalFromContext(r.Context())
	presented := s.presenter.PresentArtifact(r.Context(), reqPrincipal, artifact.ProjectID, artifact.ID, "data", preferEmbedded, false)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "version": res.Version.Number, "presented": presented})
}

func (s *Server) evalSheet(w http.ResponseWriter, r *http.Request) {
	artifact, err := s.artifact(chi.URLParam(r, "id"))
	if err != nil {
		writeServiceError(w, err)
		return
	}
	if artifact.Type != types.TypeSheets {
		writeError(w, http.StatusBadRequest, "invalid_artifact_type", "artifact is not a spreadsheet")
		return
	}
	var body struct {
		Path string `json:"path"`
	}
	if r.Body != nil && r.ContentLength != 0 {
		if err := s.decodeJSON(r, &body); err != nil {
			writeServiceError(w, err)
			return
		}
	}
	if body.Path == "" {
		body.Path = "sheet/sheet.json"
	}
	if err := versioning.ValidatePath(body.Path); err != nil {
		writeServiceError(w, err)
		return
	}
	workDir, err := s.versioning.EnsureMaterialized(r.Context(), artifact.ID)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	absolute := filepath.Join(workDir, filepath.FromSlash(body.Path))
	if body.Path == "sheet/sheet.json" {
		effectiveRoot, cleanup, err := compatibleSheetRoot(workDir)
		if err != nil {
			writeServiceError(w, err)
			return
		}
		defer cleanup()
		absolute = filepath.Join(effectiveRoot, "sheet", "sheet.json")
	}
	values, err := exporters.EvalWorkbook(absolute)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"sheets": values})
}

func (s *Server) importCSV(w http.ResponseWriter, r *http.Request) {
	artifact, err := s.artifact(chi.URLParam(r, "id"))
	if err != nil {
		writeServiceError(w, err)
		return
	}
	if artifact.Type != types.TypeSheets {
		writeError(w, http.StatusBadRequest, "invalid_artifact_type", "artifact is not a spreadsheet")
		return
	}
	var body struct {
		CSV       string `json:"csv"`
		SheetName string `json:"sheetName"`
	}
	if err := s.decodeJSON(r, &body); err != nil {
		writeServiceError(w, err)
		return
	}
	sheet, err := exporters.ImportCSV([]byte(body.CSV), body.SheetName)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_csv", err.Error())
		return
	}
	res, err := s.versioning.Commit(r.Context(), versioning.CommitRequest{
		ArtifactID: artifact.ID,
		Kind:       "csv_import",
		Principal:  versioningPrincipal(r, ""),
		Changes:    []versioning.Change{{Path: "sheet/sheet.json", Content: sheet}},
	})
	if err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":      true,
		"sheet":   json.RawMessage(sheet),
		"version": res.Version.Number,
	})
}

func (s *Server) listComments(w http.ResponseWriter, r *http.Request) {
	artifact, err := s.artifact(chi.URLParam(r, "id"))
	if err != nil {
		writeServiceError(w, err)
		return
	}
	comments, err := s.store.ListComments(artifact.ID, r.URL.Query().Get("includeResolved") == "1")
	if err != nil {
		writeServiceError(w, err)
		return
	}
	if comments == nil {
		comments = make([]*types.Comment, 0)
	}
	writeJSON(w, http.StatusOK, map[string]any{"comments": comments})
}

func (s *Server) pendingComments(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	filter := store.PendingCommentsFilter{
		Project:    strings.TrimSpace(q.Get("project")),
		ArtifactID: strings.TrimSpace(q.Get("artifact")),
		SessionID:  strings.TrimSpace(q.Get("sessionId")),
	}
	if filter.ArtifactID == "" {
		filter.ArtifactID = strings.TrimSpace(q.Get("artifactId"))
	}
	comments, err := s.store.PendingComments(filter)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	if comments == nil {
		comments = make([]*types.Comment, 0)
	}
	writeJSON(w, http.StatusOK, map[string]any{"comments": comments})
}

func (s *Server) addComment(w http.ResponseWriter, r *http.Request) {
	artifact, err := s.artifact(chi.URLParam(r, "id"))
	if err != nil {
		writeServiceError(w, err)
		return
	}
	var body struct {
		Body          string               `json:"body"`
		ParentID      string               `json:"parentId"`
		Anchor        *types.CommentAnchor `json:"anchor"`
		VersionNumber *int                 `json:"versionNumber"`
	}
	if err := s.decodeJSON(r, &body); err != nil {
		writeServiceError(w, err)
		return
	}
	principal := versioningPrincipal(r, "")
	author := defaultCommentAuthor(principal)
	var comment *types.Comment
	if body.ParentID != "" {
		parent, err := s.store.GetComment(body.ParentID)
		if err != nil {
			writeServiceError(w, err)
			return
		}
		if parent.ArtifactID != artifact.ID {
			writeError(w, http.StatusBadRequest, "invalid_parent", "parent comment belongs to another artifact")
			return
		}
		comment, err = s.store.ReplyComment(body.ParentID, author, body.Body, body.Anchor, principal.Actor, principal.TokenName)
		if err != nil {
			writeServiceError(w, err)
			return
		}
	} else {
		versionNum := artifact.CurrentVersion
		if body.VersionNumber != nil {
			if *body.VersionNumber < 1 {
				writeError(w, http.StatusBadRequest, "invalid_request", "versionNumber must be >= 1")
				return
			}
			if _, err := s.store.LoadVersionMeta(r.Context(), artifact.ID, *body.VersionNumber); err != nil {
				writeServiceError(w, err)
				return
			}
			versionNum = *body.VersionNumber
		}
		comment, err = s.store.AddComment(&types.Comment{
			ArtifactID:    artifact.ID,
			VersionNumber: versionNum,
			Actor:         principal.Actor,
			TokenName:     principal.TokenName,
			Author:        author,
			Body:          body.Body,
			Anchor:        body.Anchor,
		})
		if err != nil {
			writeServiceError(w, err)
			return
		}
	}
	s.emit("comment.created", artifact.ID, comment)
	writeJSON(w, http.StatusCreated, map[string]any{"comment": comment})
}

func (s *Server) replyComment(w http.ResponseWriter, r *http.Request) {
	artifact, err := s.artifact(chi.URLParam(r, "id"))
	if err != nil {
		writeServiceError(w, err)
		return
	}
	parent, err := s.store.GetComment(chi.URLParam(r, "commentId"))
	if err != nil {
		writeServiceError(w, err)
		return
	}
	if parent.ArtifactID != artifact.ID {
		writeError(w, http.StatusBadRequest, "invalid_parent", "parent comment belongs to another artifact")
		return
	}
	var body struct {
		Body   string               `json:"body"`
		Anchor *types.CommentAnchor `json:"anchor"`
	}
	if err := s.decodeJSON(r, &body); err != nil {
		writeServiceError(w, err)
		return
	}
	principal := versioningPrincipal(r, "")
	author := defaultCommentAuthor(principal)
	comment, err := s.store.ReplyComment(parent.ID, author, body.Body, body.Anchor, principal.Actor, principal.TokenName)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	s.emit("comment.created", artifact.ID, comment)
	writeJSON(w, http.StatusCreated, map[string]any{"comment": comment})
}

func (s *Server) resolveComment(w http.ResponseWriter, r *http.Request) {
	artifact, err := s.artifact(chi.URLParam(r, "id"))
	if err != nil {
		writeServiceError(w, err)
		return
	}
	comment, err := s.store.GetComment(chi.URLParam(r, "commentId"))
	if err != nil {
		writeServiceError(w, err)
		return
	}
	if comment.ArtifactID != artifact.ID {
		writeError(w, http.StatusBadRequest, "invalid_comment", "comment belongs to another artifact")
		return
	}
	if err := s.store.ResolveComment(comment.ID); err != nil {
		writeServiceError(w, err)
		return
	}
	comment, err = s.store.GetComment(comment.ID)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	s.emit("comment.updated", artifact.ID, comment)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) checkArtifact(w http.ResponseWriter, r *http.Request) {
	artifact, err := s.artifact(chi.URLParam(r, "id"))
	if err != nil {
		writeServiceError(w, err)
		return
	}
	version, err := parseOptionalVersionQuery(r, 0)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	result, err := s.runConformanceCheck(r.Context(), artifact.ID, artifact.Type, version)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, result)
}

func (s *Server) generateDesignSystem(w http.ResponseWriter, r *http.Request) {
	artifact, err := s.artifact(chi.URLParam(r, "id"))
	if err != nil {
		writeServiceError(w, err)
		return
	}
	if artifact.Type != types.TypeDesignSystem {
		writeError(w, http.StatusBadRequest, "invalid_artifact_type", "artifact is not a design-system")
		return
	}
	var body struct {
		Check          *bool `json:"check"`
		PreferEmbedded bool  `json:"preferEmbedded"`
	}
	if r.Body != nil && r.ContentLength != 0 {
		if err := s.decodeJSON(r, &body); err != nil {
			writeServiceError(w, err)
			return
		}
	}
	principal := versioningPrincipal(r, "")
	res, err := s.retryCommit(r.Context(), artifact.ID, nil, func(head int) (*versioning.CommitRequest, error) {
		tokensJSON, _, err := s.versioning.ReadFile(r.Context(), artifact.ID, head, "project/tokens.json")
		if err != nil {
			return nil, err
		}
		fileChanges, err := store.ComputeDesignSystemFiles(tokensJSON)
		if err != nil {
			return nil, &versioning.InvalidRequestError{Reason: err.Error()}
		}
		changes := make([]versioning.Change, 0, len(fileChanges))
		for _, fc := range fileChanges {
			changes = append(changes, versioning.Change{Path: fc.Path, Content: fc.Content})
		}
		base := head
		return &versioning.CommitRequest{
			ArtifactID:  artifact.ID,
			BaseVersion: &base,
			Kind:        "ds_generate",
			Principal:   principal,
			Changes:     changes,
		}, nil
	})
	if err != nil {
		writeServiceError(w, err)
		return
	}
	runCheck := body.Check == nil || *body.Check
	pub, err := s.buildPublishResult(r.Context(), r, res, runCheck, body.PreferEmbedded)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, pub)
}

func (s *Server) installDesignSystem(w http.ResponseWriter, r *http.Request) {
	artifact, err := s.artifact(chi.URLParam(r, "id"))
	if err != nil {
		writeServiceError(w, err)
		return
	}
	var body struct {
		DesignSystemID string `json:"designSystemId"`
		BaseVersion    *int   `json:"baseVersion"`
		Check          *bool  `json:"check"`
		PreferEmbedded bool   `json:"preferEmbedded"`
	}
	if r.Body != nil && r.ContentLength != 0 {
		if err := s.decodeJSON(r, &body); err != nil {
			writeServiceError(w, err)
			return
		}
	}
	base, status, code, msg := resolveBaseVersion(r, body.BaseVersion, false)
	if status != 0 {
		writeError(w, status, code, msg)
		return
	}
	dsID := strings.TrimSpace(body.DesignSystemID)
	if dsID == "" {
		proj, err := s.store.GetProject(r.Context(), artifact.ProjectID)
		if err != nil {
			writeServiceError(w, err)
			return
		}
		if proj.DesignSystemID == nil || *proj.DesignSystemID == "" {
			writeError(w, http.StatusBadRequest, "invalid_request", "designSystemId is required when project has no default design system")
			return
		}
		dsID = *proj.DesignSystemID
	}
	res, status, code, msg, err := s.commitInstallDesignSystem(r.Context(), r, artifact.ID, dsID, base)
	if err != nil {
		if status > 0 {
			writeError(w, status, code, msg)
		} else {
			writeServiceError(w, err)
		}
		return
	}
	runCheck := body.Check == nil || *body.Check
	pub, err := s.buildPublishResult(r.Context(), r, res, runCheck, body.PreferEmbedded)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	s.emit("artifact.updated", res.Artifact.ID, res.Artifact)
	writeJSON(w, http.StatusOK, pub)
}

func (s *Server) commitInstallDesignSystem(ctx context.Context, r *http.Request, targetID, dsID string, baseVersion *int) (*versioning.CommitResult, int, string, string, error) {
	if dsID == targetID {
		return nil, http.StatusBadRequest, "invalid_design_system", "cannot install a design system into itself", errors.New("self install")
	}
	ds, err := s.store.GetContext(ctx, dsID)
	if err != nil {
		return nil, 0, "", "", err
	}
	if ds.Type != types.TypeDesignSystem {
		return nil, http.StatusBadRequest, "invalid_design_system", "designSystemId must reference a design-system artifact", errors.New("not a design-system")
	}
	dsVer := ds.CurrentVersion
	cssBytes, _, err := s.versioning.ReadFile(ctx, ds.ID, dsVer, "project/tokens.css")
	if err != nil {
		return nil, 0, "", "", fmt.Errorf("read generated tokens.css from %s: %w", ds.ID, err)
	}
	manifestBytes, _, err := s.versioning.ReadFile(ctx, ds.ID, dsVer, "project/manifest.json")
	if err != nil {
		return nil, 0, "", "", fmt.Errorf("read generated manifest.json from %s: %w", ds.ID, err)
	}
	fileChanges, err := store.ComputeInstallDesignSystemFiles(cssBytes, manifestBytes)
	if err != nil {
		return nil, http.StatusBadRequest, "invalid_design_system", err.Error(), err
	}
	changes := make([]versioning.Change, 0, len(fileChanges))
	for _, fc := range fileChanges {
		changes = append(changes, versioning.Change{Path: fc.Path, Content: fc.Content})
	}
	dsIDCopy := ds.ID
	res, err := s.versioning.Commit(ctx, versioning.CommitRequest{
		ArtifactID:  targetID,
		BaseVersion: baseVersion,
		Kind:        "ds_install",
		Principal:   versioningPrincipal(r, ""),
		Changes:     changes,
		Metadata: &versioning.MetadataUpdate{
			DesignSystemID:      &dsIDCopy,
			DesignSystemVersion: &dsVer,
		},
	})
	if err != nil {
		return nil, 0, "", "", err
	}
	return res, 0, "", "", nil
}

// retryCommit performs read-modify-commit with optimistic locking. When callerBase
// is non-nil, no retry is attempted so caller conflicts return 409 immediately.
func (s *Server) retryCommit(ctx context.Context, artifactID string, callerBase *int, build func(head int) (*versioning.CommitRequest, error)) (*versioning.CommitResult, error) {
	attempts := maxOptimisticRetries
	if callerBase != nil {
		attempts = 1
	}
	for attempt := 0; attempt < attempts; attempt++ {
		art, err := s.store.GetContext(ctx, artifactID)
		if err != nil {
			return nil, err
		}
		head := art.CurrentVersion
		if callerBase != nil && *callerBase != head {
			return nil, &versioning.ConflictError{Current: head, Base: *callerBase}
		}
		req, err := build(head)
		if err != nil {
			return nil, err
		}
		if callerBase != nil {
			req.BaseVersion = callerBase
		}
		res, err := s.versioning.Commit(ctx, *req)
		if err == nil {
			return res, nil
		}
		var conflict *versioning.ConflictError
		if callerBase == nil && errors.As(err, &conflict) && attempt < attempts-1 {
			continue
		}
		return nil, err
	}
	return nil, &versioning.ConflictError{}
}

func classifyDataError(err error) error {
	var unsafe *versioning.UnsafePathError
	if errors.As(err, &unsafe) || errors.Is(err, os.ErrNotExist) || errors.Is(err, store.ErrInvalidDataPath) {
		return err
	}
	return &versioning.InvalidRequestError{Reason: err.Error()}
}

func collectDirectoryChanges(root string) ([]versioning.Change, error) {
	var changes []versioning.Change
	err := filepath.WalkDir(root, func(current string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if current == root || entry.IsDir() {
			return nil
		}
		if entry.Type()&os.ModeSymlink != 0 {
			return fmt.Errorf("scaffold produced unexpected symlink %s", current)
		}
		rel, err := filepath.Rel(root, current)
		if err != nil {
			return err
		}
		data, err := os.ReadFile(current)
		if err != nil {
			return err
		}
		changes = append(changes, versioning.Change{
			Path:    filepath.ToSlash(rel),
			Content: data,
		})
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.Slice(changes, func(i, j int) bool { return changes[i].Path < changes[j].Path })
	return changes, nil
}

func defaultCommentAuthor(p versioning.Principal) string {
	if p.Actor == "user" {
		return "user"
	}
	if p.AgentLabel != "" {
		return p.AgentLabel
	}
	if p.TokenName != "" {
		return p.TokenName
	}
	return "agent"
}

func sortedChanges(byPath map[string]versioning.Change) []versioning.Change {
	keys := make([]string, 0, len(byPath))
	for k := range byPath {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([]versioning.Change, 0, len(keys))
	for _, k := range keys {
		out = append(out, byPath[k])
	}
	return out
}
