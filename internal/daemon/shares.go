package daemon

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/artifact-studio/studio/internal/auth"
	"github.com/artifact-studio/studio/internal/store"
	"github.com/artifact-studio/studio/internal/types"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
)

const (
	shareTokenBytes     = 32
	minShareExpiryHours = 1
	maxShareExpiryHours = 8760
	maxShareLabelRunes  = 80
	invalidShareMessage = "share link is invalid or has been revoked"
)

type shareResponse struct {
	ID        string     `json:"id"`
	Kind      string     `json:"kind"`
	Label     string     `json:"label"`
	TokenHint string     `json:"tokenHint"`
	CreatedBy string     `json:"createdBy"`
	CreatedAt time.Time  `json:"createdAt"`
	ExpiresAt *time.Time `json:"expiresAt"`
	RevokedAt *time.Time `json:"revokedAt"`
	Active    bool       `json:"active"`
}

type publicShareArtifact struct {
	ID             string               `json:"id"`
	Type           types.ArtifactTypeID `json:"type"`
	Title          string               `json:"title"`
	CurrentVersion int                  `json:"currentVersion"`
	UpdatedAt      time.Time            `json:"updatedAt"`
}

type publicShareVersion struct {
	Number    int       `json:"number"`
	CreatedAt time.Time `json:"createdAt"`
}

func toShareResponse(row store.ShareRow, now time.Time) shareResponse {
	return shareResponse{
		ID:        row.ID,
		Kind:      row.Kind,
		Label:     row.Label,
		TokenHint: row.TokenHint,
		CreatedBy: row.CreatedBy,
		CreatedAt: row.CreatedAt,
		ExpiresAt: row.ExpiresAt,
		RevokedAt: row.RevokedAt,
		Active:    row.IsActive(now),
	}
}

func generateShareToken() (rawToken, tokenHash, tokenHint string, err error) {
	buf := make([]byte, shareTokenBytes)
	if _, err := rand.Read(buf); err != nil {
		return "", "", "", fmt.Errorf("daemon: generate share token: %w", err)
	}
	rawToken = base64.RawURLEncoding.EncodeToString(buf)
	tokenHash = hashShareToken(rawToken)
	tokenHint = rawToken[len(rawToken)-4:]
	return rawToken, tokenHash, tokenHint, nil
}

func hashShareToken(rawToken string) string {
	sum := sha256.Sum256([]byte(rawToken))
	return hex.EncodeToString(sum[:])
}

func setPublicShareHeaders(w http.ResponseWriter) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("X-Robots-Tag", "noindex")
}

func writePublicJSON(w http.ResponseWriter, r *http.Request, status int, value any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	if r.Method == http.MethodHead {
		return
	}
	_ = json.NewEncoder(w).Encode(value)
}

func writeInvalidShare(w http.ResponseWriter, r *http.Request) {
	writePublicJSON(w, r, http.StatusNotFound, apiError{
		Error: invalidShareMessage,
		Code:  "not_found",
	})
}

func (s *Server) createShare(w http.ResponseWriter, r *http.Request) {
	artifact, err := s.artifact(chi.URLParam(r, "id"))
	if err != nil {
		writeServiceError(w, err)
		return
	}
	principal, ok := auth.PrincipalFromContext(r.Context())
	if !ok {
		writeUnauthorized(w, "authentication required")
		return
	}

	var body struct {
		ExpiresInHours *int   `json:"expiresInHours"`
		Label          string `json:"label"`
		Kind           string `json:"kind"`
	}
	if r.Body != nil {
		limit := s.maxRequestBytes
		if limit <= 0 {
			limit = DefaultMaxRequestBytes
		}
		raw, readErr := io.ReadAll(http.MaxBytesReader(w, r.Body, limit))
		if readErr != nil {
			writeServiceError(w, readErr)
			return
		}
		if len(bytes.TrimSpace(raw)) > 0 {
			reqCopy := r.Clone(r.Context())
			reqCopy.Body = io.NopCloser(bytes.NewReader(raw))
			if err := s.decodeJSON(reqCopy, &body); err != nil {
				writeServiceError(w, err)
				return
			}
		}
	}

	if body.ExpiresInHours != nil {
		hours := *body.ExpiresInHours
		if hours < minShareExpiryHours || hours > maxShareExpiryHours {
			writeError(w, http.StatusBadRequest, "invalid_request",
				fmt.Sprintf("expiresInHours must be between %d and %d", minShareExpiryHours, maxShareExpiryHours))
			return
		}
	}
	kind := strings.ToLower(strings.TrimSpace(body.Kind))
	if kind == "" {
		kind = store.ShareKindView
	}
	if kind != store.ShareKindView && kind != store.ShareKindAgent {
		writeError(w, http.StatusBadRequest, "invalid_request", `kind must be "view" or "agent"`)
		return
	}
	label := strings.TrimSpace(body.Label)
	if utf8.RuneCountInString(label) > maxShareLabelRunes {
		writeError(w, http.StatusBadRequest, "invalid_request",
			fmt.Sprintf("label must be at most %d characters", maxShareLabelRunes))
		return
	}

	rawToken, tokenHash, tokenHint, err := generateShareToken()
	if err != nil {
		writeServiceError(w, err)
		return
	}
	now := s.nowTime()
	var expiresAt *time.Time
	if body.ExpiresInHours != nil {
		exp := now.Add(time.Duration(*body.ExpiresInHours) * time.Hour)
		expiresAt = &exp
	}

	row := store.ShareRow{
		ID:         uuid.NewString(),
		ArtifactID: artifact.ID,
		TokenHash:  tokenHash,
		TokenHint:  tokenHint,
		Label:      label,
		CreatedBy:  principal.TokenName,
		CreatedAt:  now,
		ExpiresAt:  expiresAt,
		Kind:       kind,
	}
	if err := s.store.CreateShare(r.Context(), row); err != nil {
		writeServiceError(w, err)
		return
	}

	s.recordActivity(r.Context(), store.ActivityInput{
		Actor:      principal.Actor,
		TokenName:  principal.TokenName,
		AgentLabel: principal.AgentLabel,
		ProjectID:  artifact.ProjectID,
		ArtifactID: artifact.ID,
		Action:     "share_created",
	})
	s.emitAgentActivity(agentActivityEvent{
		Actor:         principal.Actor,
		TokenName:     principal.TokenName,
		AgentLabel:    principal.AgentLabel,
		ProjectID:     artifact.ProjectID,
		ArtifactID:    artifact.ID,
		ArtifactTitle: artifact.Title,
		Action:        "share_created",
	})

	origin := strings.TrimRight(s.URL(), "/")
	shareURL := origin + "/s/" + rawToken
	if kind == store.ShareKindAgent {
		shareURL = s.sharePullBaseURL(rawToken)
	}
	writeJSON(w, http.StatusCreated, map[string]any{
		"share": toShareResponse(row, now),
		"url":   shareURL,
	})
}

func (s *Server) listShares(w http.ResponseWriter, r *http.Request) {
	artifact, err := s.artifact(chi.URLParam(r, "id"))
	if err != nil {
		writeServiceError(w, err)
		return
	}
	rows, err := s.store.ListShares(r.Context(), artifact.ID)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	now := s.nowTime()
	out := make([]shareResponse, 0, len(rows))
	for _, row := range rows {
		out = append(out, toShareResponse(row, now))
	}
	writeJSON(w, http.StatusOK, map[string]any{"shares": out})
}

func (s *Server) revokeShare(w http.ResponseWriter, r *http.Request) {
	artifact, err := s.artifact(chi.URLParam(r, "id"))
	if err != nil {
		writeServiceError(w, err)
		return
	}
	shareID := strings.TrimSpace(chi.URLParam(r, "shareId"))
	if shareID == "" {
		writeError(w, http.StatusBadRequest, "invalid_request", "shareId is required")
		return
	}
	principal, ok := auth.PrincipalFromContext(r.Context())
	if !ok {
		writeUnauthorized(w, "authentication required")
		return
	}

	now := s.nowTime()
	row, newlyRevoked, err := s.store.RevokeShare(r.Context(), artifact.ID, shareID, now)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	if newlyRevoked {
		s.recordActivity(r.Context(), store.ActivityInput{
			Actor:      principal.Actor,
			TokenName:  principal.TokenName,
			AgentLabel: principal.AgentLabel,
			ProjectID:  artifact.ProjectID,
			ArtifactID: artifact.ID,
			Action:     "share_revoked",
		})
		s.emitAgentActivity(agentActivityEvent{
			Actor:         principal.Actor,
			TokenName:     principal.TokenName,
			AgentLabel:    principal.AgentLabel,
			ProjectID:     artifact.ProjectID,
			ArtifactID:    artifact.ID,
			ArtifactTitle: artifact.Title,
			Action:        "share_revoked",
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"share": toShareResponse(*row, now),
	})
}

// resolvePublicShare resolves the share token in the URL. A token of a
// different kind than required produces the exact same 404 as an invalid token
// so kinds cannot be probed.
func (s *Server) resolvePublicShare(w http.ResponseWriter, r *http.Request, requiredKind string) (*store.ShareRow, *types.Artifact, bool) {
	setPublicShareHeaders(w)
	rawToken := strings.TrimSpace(chi.URLParam(r, "token"))
	if rawToken == "" {
		writeInvalidShare(w, r)
		return nil, nil, false
	}
	share, artifact, err := s.store.ResolveShareByTokenHash(r.Context(), hashShareToken(rawToken), s.nowTime())
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			writeInvalidShare(w, r)
			return nil, nil, false
		}
		writeServiceError(w, err)
		return nil, nil, false
	}
	if share.Kind != requiredKind {
		writeInvalidShare(w, r)
		return nil, nil, false
	}
	return share, artifact, true
}

func escapeRelPath(relPath string) string {
	cleanRel := strings.TrimLeft(relPath, "/")
	parts := make([]string, 0)
	for _, seg := range strings.Split(cleanRel, "/") {
		if seg != "" {
			parts = append(parts, url.PathEscape(seg))
		}
	}
	return strings.Join(parts, "/")
}

func isHTMLFile(relPath string) bool {
	lower := strings.ToLower(relPath)
	return strings.HasSuffix(lower, ".html") || strings.HasSuffix(lower, ".htm")
}

func (s *Server) shareHTMLEntryPath(ctx context.Context, artifact *types.Artifact) (string, error) {
	switch artifact.Type {
	case types.TypeWhiteboard, types.TypeDocs, types.TypeSheets:
		return "", nil
	}
	manifest, err := s.versioning.Manifest(ctx, artifact.ID, artifact.CurrentVersion)
	if err != nil {
		return "", err
	}
	byPath := make(map[string]bool, len(manifest))
	for _, f := range manifest {
		byPath[f.Path] = true
	}
	defPath := defaultViewPath(artifact)
	if isHTMLFile(defPath) && byPath[defPath] {
		return defPath, nil
	}
	if byPath["index.html"] {
		return "index.html", nil
	}
	for _, f := range manifest {
		if isHTMLFile(f.Path) {
			return f.Path, nil
		}
	}
	return "", nil
}

func (s *Server) getSharedArtifact(w http.ResponseWriter, r *http.Request) {
	_, artifact, ok := s.resolvePublicShare(w, r, store.ShareKindView)
	if !ok {
		return
	}
	verMeta, err := s.store.LoadVersionMeta(r.Context(), artifact.ID, artifact.CurrentVersion)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			writeInvalidShare(w, r)
			return
		}
		writeServiceError(w, err)
		return
	}

	resp := map[string]any{
		"artifact": publicShareArtifact{
			ID:             artifact.ID,
			Type:           artifact.Type,
			Title:          artifact.Title,
			CurrentVersion: artifact.CurrentVersion,
			UpdatedAt:      artifact.UpdatedAt,
		},
		"version": publicShareVersion{
			Number:    verMeta.Number,
			CreatedAt: verMeta.CreatedAt,
		},
	}

	entryPath, err := s.shareHTMLEntryPath(r.Context(), artifact)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	if entryPath != "" {
		capToken, _ := s.auth.SignContentCap(artifact.ID, auth.WorkbenchContentCapTTL)
		resp["contentUrl"] = fmt.Sprintf(
			"%s/c/%s/%s/v%d/%s",
			s.ContentOrigin(),
			capToken,
			url.PathEscape(artifact.ID),
			artifact.CurrentVersion,
			escapeRelPath(entryPath),
		)
	}

	writePublicJSON(w, r, http.StatusOK, resp)
}

func (s *Server) listSharedFiles(w http.ResponseWriter, r *http.Request) {
	_, artifact, ok := s.resolvePublicShare(w, r, store.ShareKindView)
	if !ok {
		return
	}
	manifest, err := s.versioning.Manifest(r.Context(), artifact.ID, artifact.CurrentVersion)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	writePublicJSON(w, r, http.StatusOK, map[string]any{
		"version": artifact.CurrentVersion,
		"files":   manifest,
	})
}

func (s *Server) getSharedFile(w http.ResponseWriter, r *http.Request) {
	_, artifact, ok := s.resolvePublicShare(w, r, store.ShareKindView)
	if !ok {
		return
	}
	rawPath := r.URL.Query().Get("path")
	data, meta, err := s.versioning.ReadFile(r.Context(), artifact.ID, artifact.CurrentVersion, rawPath)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	encoding := "utf8"
	content := ""
	if utf8.Valid(data) && bytes.IndexByte(data, 0) < 0 {
		content = string(data)
	} else {
		encoding = "base64"
		content = base64.StdEncoding.EncodeToString(data)
	}
	writePublicJSON(w, r, http.StatusOK, map[string]any{
		"path":     meta.Path,
		"version":  artifact.CurrentVersion,
		"sha256":   meta.SHA256,
		"size":     meta.Size,
		"encoding": encoding,
		"content":  content,
	})
}

func (s *Server) getSharedData(w http.ResponseWriter, r *http.Request) {
	_, artifact, ok := s.resolvePublicShare(w, r, store.ShareKindView)
	if !ok {
		return
	}
	rel := r.URL.Query().Get("path")
	if rel == "" || strings.HasSuffix(rel, "/") {
		manifest, err := s.versioning.Manifest(r.Context(), artifact.ID, artifact.CurrentVersion)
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
		writePublicJSON(w, r, http.StatusOK, map[string]any{"entries": entries})
		return
	}
	if err := store.ValidateDataPath(rel, true); err != nil {
		writeServiceError(w, err)
		return
	}
	data, _, err := s.versioning.ReadFile(r.Context(), artifact.ID, artifact.CurrentVersion, rel)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	value, err := store.DecodeData(data)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	writePublicJSON(w, r, http.StatusOK, map[string]any{"path": rel, "value": value})
}
