package daemon

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/artifact-studio/studio/internal/blobstore"
	"github.com/artifact-studio/studio/internal/store"
	"github.com/artifact-studio/studio/internal/types"
	"github.com/go-chi/chi/v5"
)

// nullableString distinguishes omitted JSON keys from explicit null or string values.
type nullableString struct {
	Set   bool
	Value *string
}

func (n *nullableString) UnmarshalJSON(data []byte) error {
	n.Set = true
	if string(data) == "null" {
		n.Value = nil
		return nil
	}
	var s string
	if err := json.Unmarshal(data, &s); err != nil {
		return err
	}
	n.Value = &s
	return nil
}

func (s *Server) listProjects(w http.ResponseWriter, r *http.Request) {
	projects, err := s.store.ListProjects(r.Context())
	if err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"projects": projects})
}

func (s *Server) createProject(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Name           string  `json:"name"`
		Slug           string  `json:"slug"`
		Description    string  `json:"description"`
		DesignSystemID *string `json:"designSystemId"`
	}
	if err := s.decodeJSON(r, &body); err != nil {
		writeServiceError(w, err)
		return
	}
	if strings.TrimSpace(body.Name) == "" {
		writeError(w, http.StatusBadRequest, "invalid_request", "name is required")
		return
	}
	var dsID string
	if body.DesignSystemID != nil && strings.TrimSpace(*body.DesignSystemID) != "" {
		dsID = strings.TrimSpace(*body.DesignSystemID)
		ds, err := s.store.GetContext(r.Context(), dsID)
		if err != nil {
			writeServiceError(w, err)
			return
		}
		if ds.Type != types.TypeDesignSystem {
			writeError(w, http.StatusBadRequest, "invalid_design_system", "designSystemId must reference a design-system artifact")
			return
		}
	}

	principal := versioningPrincipal(r, "")
	project, err := s.store.CreateProject(r.Context(), store.CreateProjectInput{
		Name:           body.Name,
		Slug:           body.Slug,
		Description:    body.Description,
		DesignSystemID: dsID,
		CreatedBy:      principal.TokenName,
	})
	if err != nil {
		writeServiceError(w, err)
		return
	}
	s.recordActivity(r.Context(), store.ActivityInput{
		Actor:      principal.Actor,
		TokenName:  principal.TokenName,
		AgentLabel: principal.AgentLabel,
		ProjectID:  project.ID,
		Action:     "project.create",
	})
	s.emitAgentActivity(agentActivityEvent{
		Actor:      principal.Actor,
		TokenName:  principal.TokenName,
		AgentLabel: principal.AgentLabel,
		ProjectID:  project.ID,
		Action:     "project.create",
	})
	s.hub.Broadcast(types.Event{
		Type:      "project.created",
		ProjectID: project.ID,
		Payload:   map[string]any{"project": project},
		Timestamp: time.Now().UnixMilli(),
	})
	writeJSON(w, http.StatusCreated, map[string]any{"project": project})
}

func (s *Server) getProject(w http.ResponseWriter, r *http.Request) {
	idOrSlug := strings.TrimSpace(chi.URLParam(r, "idOrSlug"))
	if idOrSlug == "" {
		writeError(w, http.StatusBadRequest, "invalid_request", "project id or slug is required")
		return
	}
	project, err := s.store.GetProject(r.Context(), idOrSlug)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"project": project})
}

func (s *Server) updateProject(w http.ResponseWriter, r *http.Request) {
	idOrSlug := strings.TrimSpace(chi.URLParam(r, "idOrSlug"))
	if idOrSlug == "" {
		writeError(w, http.StatusBadRequest, "invalid_request", "project id or slug is required")
		return
	}
	var body struct {
		Name           *string        `json:"name"`
		Description    *string        `json:"description"`
		DesignSystemID nullableString `json:"designSystemId"`
	}
	if err := s.decodeJSON(r, &body); err != nil {
		writeServiceError(w, err)
		return
	}
	if body.Name != nil && strings.TrimSpace(*body.Name) == "" {
		writeError(w, http.StatusBadRequest, "invalid_request", "name cannot be empty")
		return
	}
	if body.DesignSystemID.Set && body.DesignSystemID.Value != nil && strings.TrimSpace(*body.DesignSystemID.Value) != "" {
		dsID := strings.TrimSpace(*body.DesignSystemID.Value)
		ds, err := s.store.GetContext(r.Context(), dsID)
		if err != nil {
			writeServiceError(w, err)
			return
		}
		if ds.Type != types.TypeDesignSystem {
			writeError(w, http.StatusBadRequest, "invalid_design_system", "designSystemId must reference a design-system artifact")
			return
		}
	}

	project, err := s.store.UpdateProject(r.Context(), idOrSlug, store.ProjectPatch{
		Name:              body.Name,
		Description:       body.Description,
		DesignSystemIDSet: body.DesignSystemID.Set,
		DesignSystemID:    body.DesignSystemID.Value,
	})
	if err != nil {
		writeServiceError(w, err)
		return
	}
	principal := versioningPrincipal(r, "")
	s.recordActivity(r.Context(), store.ActivityInput{
		Actor:      principal.Actor,
		TokenName:  principal.TokenName,
		AgentLabel: principal.AgentLabel,
		ProjectID:  project.ID,
		Action:     "project.update",
	})
	s.emitAgentActivity(agentActivityEvent{
		Actor:      principal.Actor,
		TokenName:  principal.TokenName,
		AgentLabel: principal.AgentLabel,
		ProjectID:  project.ID,
		Action:     "project.update",
	})
	s.hub.Broadcast(types.Event{
		Type:      "project.updated",
		ProjectID: project.ID,
		Payload:   map[string]any{"project": project},
		Timestamp: time.Now().UnixMilli(),
	})
	writeJSON(w, http.StatusOK, map[string]any{"project": project})
}

func (s *Server) uploadBlob(w http.ResponseWriter, r *http.Request) {
	expected := strings.ToLower(strings.TrimSpace(r.Header.Get("X-Content-SHA256")))
	if expected != "" && !blobstore.IsValidSHA256(expected) {
		writeError(w, http.StatusBadRequest, "invalid_request", "X-Content-SHA256 must be 64 lowercase hex characters")
		return
	}
	if r.Body == nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "request body is required")
		return
	}
	sha, size, err := s.blobs.PutVerified(r.Body, expected)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	if err := s.store.EnsureBlob(r.Context(), sha, size, time.Now().UTC()); err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{
		"sha256": sha,
		"size":   size,
	})
}

func (s *Server) headBlob(w http.ResponseWriter, r *http.Request) {
	sha := strings.TrimSpace(chi.URLParam(r, "sha256"))
	if !blobstore.IsValidSHA256(sha) {
		w.Header().Set("Content-Length", "0")
		w.WriteHeader(http.StatusNotFound)
		return
	}
	size, err := s.blobs.Stat(sha)
	if err != nil {
		w.Header().Set("Content-Length", "0")
		w.WriteHeader(http.StatusNotFound)
		return
	}
	w.Header().Set("X-Blob-Size", strconv.FormatInt(size, 10))
	w.Header().Set("Content-Length", "0")
	w.WriteHeader(http.StatusOK)
}

func (s *Server) listActivity(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	filter := store.ActivityFilter{Limit: 50}
	if projectRef := strings.TrimSpace(q.Get("project")); projectRef != "" {
		proj, err := s.store.GetProject(r.Context(), projectRef)
		if err != nil {
			writeServiceError(w, err)
			return
		}
		filter.ProjectID = proj.ID
	}
	if rawLimit := strings.TrimSpace(q.Get("limit")); rawLimit != "" {
		limit, err := strconv.Atoi(rawLimit)
		if err != nil || limit < 1 {
			writeError(w, http.StatusBadRequest, "invalid_request", "limit must be a positive integer")
			return
		}
		if limit > 200 {
			limit = 200
		}
		filter.Limit = limit
	}
	entries, err := s.store.ListActivity(r.Context(), filter)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"activity": entries})
}
