package daemon

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/artifact-studio/studio/internal/auth"
	"github.com/artifact-studio/studio/internal/conformance"
	"github.com/artifact-studio/studio/internal/store"
	"github.com/artifact-studio/studio/internal/types"
	"github.com/artifact-studio/studio/internal/versioning"
	"github.com/go-chi/chi/v5"
)

// CheckResult is the structured conformance check output (§7.3).
type CheckResult struct {
	Diagnostics  []types.Diagnostic `json:"diagnostics"`
	ErrorCount   int                `json:"errorCount"`
	WarningCount int                `json:"warningCount"`
	Passed       bool               `json:"passed"`
}

// DSStatus reports the installed vs latest design-system version (§7.3, §12).
type DSStatus struct {
	DesignSystemID   string `json:"designSystemId"`
	InstalledVersion int    `json:"installedVersion"`
	LatestVersion    int    `json:"latestVersion"`
	Outdated         bool   `json:"outdated"`
}

// PublishResult is the unified response for create, publish, edit, rollback,
// and design-system generate/install mutations (§7.3).
type PublishResult struct {
	Artifact    *types.Artifact         `json:"artifact"`
	Version     *versioning.VersionMeta `json:"version"`
	Unchanged   bool                    `json:"unchanged"`
	ViewURL     string                  `json:"viewUrl"`
	Diagnostics *CheckResult            `json:"diagnostics,omitempty"`
	Presented   Presented               `json:"presented"`
}

type fileInput struct {
	Path     string  `json:"path"`
	Content  *string `json:"content"`
	Encoding string  `json:"encoding"`
	Blob     string  `json:"blob"`
}

type textEdit struct {
	OldString  string `json:"oldString"`
	NewString  string `json:"newString"`
	ReplaceAll bool   `json:"replaceAll"`
}

type editNoMatchError struct {
	Index       int
	Occurrences int
}

func (e *editNoMatchError) Error() string {
	if e.Occurrences == 0 {
		return fmt.Sprintf("edit %d: oldString not found", e.Index)
	}
	return fmt.Sprintf("edit %d: oldString matched %d times (expected 1; set replaceAll to replace all)", e.Index, e.Occurrences)
}

type notTextError struct {
	path string
}

func (e *notTextError) Error() string {
	return fmt.Sprintf("file %q is not valid UTF-8 text", e.path)
}

type artifactCursor struct {
	UpdatedAt string `json:"u"`
	ID        string `json:"i"`
}

func encodeArtifactCursor(a *types.Artifact) string {
	payload, _ := json.Marshal(artifactCursor{
		UpdatedAt: a.UpdatedAt.UTC().Format(time.RFC3339Nano),
		ID:        a.ID,
	})
	return base64.RawURLEncoding.EncodeToString(payload)
}

func decodeArtifactCursor(raw string) (artifactCursor, error) {
	data, err := base64.RawURLEncoding.DecodeString(raw)
	if err != nil {
		return artifactCursor{}, fmt.Errorf("%w: invalid cursor", errInvalidRequest)
	}
	var c artifactCursor
	if err := json.Unmarshal(data, &c); err != nil || c.UpdatedAt == "" || c.ID == "" {
		return artifactCursor{}, fmt.Errorf("%w: invalid cursor", errInvalidRequest)
	}
	if _, err := time.Parse(time.RFC3339Nano, c.UpdatedAt); err != nil {
		return artifactCursor{}, fmt.Errorf("%w: invalid cursor timestamp", errInvalidRequest)
	}
	return c, nil
}

func parseIfMatchVersion(r *http.Request) (*int, error) {
	raw := strings.TrimSpace(r.Header.Get("If-Match"))
	if raw == "" {
		return nil, nil
	}
	unquoted := raw
	if strings.HasPrefix(unquoted, `"`) && strings.HasSuffix(unquoted, `"`) && len(unquoted) >= 2 {
		unquoted = unquoted[1 : len(unquoted)-1]
	} else {
		return nil, fmt.Errorf("%w: If-Match must be a quoted version tag like \"v1\"", errInvalidRequest)
	}
	v, ok := parseVersionSegment(unquoted)
	if !ok {
		return nil, fmt.Errorf("%w: If-Match must have format \"v<n>\"", errInvalidRequest)
	}
	return &v, nil
}

func resolveBaseVersion(r *http.Request, bodyBase *int, required bool) (*int, int, string, string) {
	ifMatch, err := parseIfMatchVersion(r)
	if err != nil {
		return nil, http.StatusBadRequest, "invalid_request", err.Error()
	}
	if bodyBase != nil && *bodyBase < 1 {
		return nil, http.StatusBadRequest, "invalid_request", "baseVersion must be >= 1"
	}
	if bodyBase != nil && ifMatch != nil && *bodyBase != *ifMatch {
		return nil, http.StatusBadRequest, "invalid_request", "baseVersion and If-Match header disagree"
	}
	base := bodyBase
	if base == nil {
		base = ifMatch
	}
	if base == nil && required {
		return nil, http.StatusPreconditionRequired, "base_version_required", "baseVersion or If-Match header is required"
	}
	return base, 0, "", ""
}

func parseFileInputs(inputs []fileInput) ([]versioning.Change, error) {
	out := make([]versioning.Change, 0, len(inputs))
	for _, item := range inputs {
		if err := versioning.ValidatePath(item.Path); err != nil {
			return nil, err
		}
		hasContent := item.Content != nil
		hasBlob := item.Blob != ""
		if hasContent && hasBlob {
			return nil, fmt.Errorf("%w: file %q cannot specify both content and blob", errInvalidRequest, item.Path)
		}
		if !hasContent && !hasBlob {
			return nil, fmt.Errorf("%w: file %q must specify either content or blob", errInvalidRequest, item.Path)
		}
		if hasBlob {
			if item.Encoding != "" {
				return nil, fmt.Errorf("%w: file %q cannot specify encoding with blob", errInvalidRequest, item.Path)
			}
			out = append(out, versioning.Change{Path: item.Path, BlobSHA256: item.Blob})
			continue
		}
		enc := strings.ToLower(strings.TrimSpace(item.Encoding))
		var data []byte
		switch enc {
		case "", "utf8", "utf-8":
			data = []byte(*item.Content)
		case "base64":
			decoded, err := base64.StdEncoding.DecodeString(*item.Content)
			if err != nil {
				return nil, fmt.Errorf("%w: file %q has invalid base64 content: %v", errInvalidRequest, item.Path, err)
			}
			data = decoded
		default:
			return nil, fmt.Errorf("%w: file %q has unsupported encoding %q", errInvalidRequest, item.Path, item.Encoding)
		}
		out = append(out, versioning.Change{Path: item.Path, Content: data})
	}
	return out, nil
}

func parseOptionalVersionQuery(r *http.Request, defaultVersion int) (int, error) {
	raw := strings.TrimSpace(r.URL.Query().Get("version"))
	if raw == "" {
		return defaultVersion, nil
	}
	v, err := strconv.Atoi(raw)
	if err != nil || v < 1 {
		return 0, fmt.Errorf("%w: version must be a positive integer", errInvalidRequest)
	}
	return v, nil
}

func (s *Server) runConformanceCheck(ctx context.Context, artifactID string, typeID types.ArtifactTypeID, version int, extra ...types.Diagnostic) (*CheckResult, error) {
	var diagnostics []types.Diagnostic
	if err := s.versioning.WithVersionDir(ctx, artifactID, version, func(rootDir string) error {
		var err error
		diagnostics, err = conformance.CheckArtifact(rootDir, typeID)
		return err
	}); err != nil {
		return nil, err
	}
	if len(extra) > 0 {
		diagnostics = append(diagnostics, extra...)
	}
	if diagnostics == nil {
		diagnostics = make([]types.Diagnostic, 0)
	}
	errorCount, warningCount := 0, 0
	for _, d := range diagnostics {
		switch d.Severity {
		case "error":
			errorCount++
		case "warning":
			warningCount++
		}
	}
	return &CheckResult{
		Diagnostics:  diagnostics,
		ErrorCount:   errorCount,
		WarningCount: warningCount,
		Passed:       errorCount == 0,
	}, nil
}

func (s *Server) computeDSStatus(ctx context.Context, artifact *types.Artifact) (*DSStatus, error) {
	if artifact == nil || artifact.DesignSystemID == "" {
		return nil, nil
	}
	latest := artifact.DesignSystemVersion
	ds, err := s.store.GetIncludingDeleted(ctx, artifact.DesignSystemID)
	if err == nil {
		latest = ds.CurrentVersion
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	return &DSStatus{
		DesignSystemID:   artifact.DesignSystemID,
		InstalledVersion: artifact.DesignSystemVersion,
		LatestVersion:    latest,
		Outdated:         artifact.DesignSystemVersion < latest,
	}, nil
}

func (s *Server) buildPublishResult(ctx context.Context, r *http.Request, res *versioning.CommitResult, runCheck bool, preferEmbedded bool, extraDiags ...types.Diagnostic) (*PublishResult, error) {
	if r.Header.Get("X-Studio-Prefer-Embedded") == "1" {
		preferEmbedded = true
	}
	principal, _ := auth.PrincipalFromContext(ctx)
	reason := "write"
	if res.Version != nil && res.Version.Kind != "" {
		reason = res.Version.Kind
	}
	presented := s.presenter.PresentArtifact(ctx, principal, res.Artifact.ProjectID, res.Artifact.ID, reason, preferEmbedded, false)
	var diagnostics *CheckResult
	if runCheck {
		var err error
		diagnostics, err = s.runConformanceCheck(ctx, res.Artifact.ID, res.Artifact.Type, res.Version.Number, extraDiags...)
		if err != nil {
			return nil, err
		}
	}
	return &PublishResult{
		Artifact:    res.Artifact,
		Version:     res.Version,
		Unchanged:   res.Unchanged,
		ViewURL:     presented.ViewURL,
		Diagnostics: diagnostics,
		Presented:   presented,
	}, nil
}

func (s *Server) publishVersion(w http.ResponseWriter, r *http.Request) {
	artifact, err := s.artifact(chi.URLParam(r, "id"))
	if err != nil {
		writeServiceError(w, err)
		return
	}
	var body struct {
		BaseVersion    *int        `json:"baseVersion"`
		Files          []fileInput `json:"files"`
		Delete         []string    `json:"delete"`
		ReplaceAll     bool        `json:"replaceAll"`
		Message        string      `json:"message"`
		Check          *bool       `json:"check"`
		PreferEmbedded bool        `json:"preferEmbedded"`
	}
	if err := s.decodeJSON(r, &body); err != nil {
		writeServiceError(w, err)
		return
	}
	base, status, code, msg := resolveBaseVersion(r, body.BaseVersion, true)
	if status != 0 {
		writeError(w, status, code, msg)
		return
	}
	fileChanges, err := parseFileInputs(body.Files)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	changes := make([]versioning.Change, 0, len(body.Delete)+len(fileChanges))
	for _, delPath := range body.Delete {
		if err := versioning.ValidatePath(delPath); err != nil {
			writeServiceError(w, err)
			return
		}
		changes = append(changes, versioning.Change{Path: delPath, Delete: true})
	}
	changes = append(changes, fileChanges...)

	res, err := s.versioning.Commit(r.Context(), versioning.CommitRequest{
		ArtifactID:    artifact.ID,
		BaseVersion:   base,
		Kind:          "publish",
		Message:       body.Message,
		Principal:     versioningPrincipal(r, ""),
		Changes:       changes,
		ReplaceAll:    body.ReplaceAll,
		StrictDeletes: true,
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
	respStatus := http.StatusCreated
	if res.Unchanged {
		respStatus = http.StatusOK
	}
	writeJSON(w, respStatus, pub)
}

func (s *Server) editArtifact(w http.ResponseWriter, r *http.Request) {
	artifact, err := s.artifact(chi.URLParam(r, "id"))
	if err != nil {
		writeServiceError(w, err)
		return
	}
	var body struct {
		BaseVersion    *int       `json:"baseVersion"`
		Path           string     `json:"path"`
		Edits          []textEdit `json:"edits"`
		Message        string     `json:"message"`
		Check          *bool      `json:"check"`
		PreferEmbedded bool       `json:"preferEmbedded"`
	}
	if err := s.decodeJSON(r, &body); err != nil {
		writeServiceError(w, err)
		return
	}
	base, status, code, msg := resolveBaseVersion(r, body.BaseVersion, false)
	if status != 0 {
		writeError(w, status, code, msg)
		return
	}
	if err := versioning.ValidatePath(body.Path); err != nil {
		writeServiceError(w, err)
		return
	}
	if len(body.Edits) == 0 {
		writeError(w, http.StatusBadRequest, "invalid_request", "edits must contain at least one edit")
		return
	}
	for i, ed := range body.Edits {
		if ed.OldString == "" {
			writeError(w, http.StatusBadRequest, "invalid_request", fmt.Sprintf("edit %d: oldString must not be empty", i))
			return
		}
	}

	principal := versioningPrincipal(r, "")
	res, err := s.retryCommit(r.Context(), artifact.ID, base, func(head int) (*versioning.CommitRequest, error) {
		data, _, err := s.versioning.ReadFile(r.Context(), artifact.ID, head, body.Path)
		if err != nil {
			return nil, err
		}
		if !utf8.Valid(data) || bytes.IndexByte(data, 0) >= 0 {
			return nil, &notTextError{path: body.Path}
		}
		updated := string(data)
		for i, ed := range body.Edits {
			occ := strings.Count(updated, ed.OldString)
			if ed.ReplaceAll {
				if occ == 0 {
					return nil, &editNoMatchError{Index: i, Occurrences: 0}
				}
				updated = strings.ReplaceAll(updated, ed.OldString, ed.NewString)
			} else {
				if occ != 1 {
					return nil, &editNoMatchError{Index: i, Occurrences: occ}
				}
				updated = strings.Replace(updated, ed.OldString, ed.NewString, 1)
			}
		}
		baseVer := head
		return &versioning.CommitRequest{
			ArtifactID:  artifact.ID,
			BaseVersion: &baseVer,
			Kind:        "edit",
			Message:     body.Message,
			Principal:   principal,
			Changes:     []versioning.Change{{Path: body.Path, Content: []byte(updated)}},
		}, nil
	})
	if err != nil {
		var noMatch *editNoMatchError
		var notText *notTextError
		switch {
		case errors.As(err, &noMatch):
			writeErrorWithDetails(w, http.StatusUnprocessableEntity, "edit_no_match", noMatch.Error(), map[string]any{
				"editIndex":   noMatch.Index,
				"occurrences": noMatch.Occurrences,
			})
		case errors.As(err, &notText):
			writeError(w, http.StatusUnprocessableEntity, "not_text", notText.Error())
		default:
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
	respStatus := http.StatusCreated
	if res.Unchanged {
		respStatus = http.StatusOK
	}
	writeJSON(w, respStatus, pub)
}

func (s *Server) rollbackArtifact(w http.ResponseWriter, r *http.Request) {
	artifact, err := s.artifact(chi.URLParam(r, "id"))
	if err != nil {
		writeServiceError(w, err)
		return
	}
	var body struct {
		ToVersion      int    `json:"toVersion"`
		BaseVersion    *int   `json:"baseVersion"`
		Message        string `json:"message"`
		Check          *bool  `json:"check"`
		PreferEmbedded bool   `json:"preferEmbedded"`
	}
	if err := s.decodeJSON(r, &body); err != nil {
		writeServiceError(w, err)
		return
	}
	if body.ToVersion < 1 {
		writeError(w, http.StatusBadRequest, "invalid_request", "toVersion must be >= 1")
		return
	}
	base, status, code, msg := resolveBaseVersion(r, body.BaseVersion, false)
	if status != 0 {
		writeError(w, status, code, msg)
		return
	}
	res, err := s.versioning.Rollback(r.Context(), artifact.ID, body.ToVersion, base, versioningPrincipal(r, ""), body.Message)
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
	respStatus := http.StatusCreated
	if res.Unchanged {
		respStatus = http.StatusOK
	}
	writeJSON(w, respStatus, pub)
}

func (s *Server) listVersions(w http.ResponseWriter, r *http.Request) {
	artifact, err := s.artifact(chi.URLParam(r, "id"))
	if err != nil {
		writeServiceError(w, err)
		return
	}
	q := r.URL.Query()
	limit := 50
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
	before := 0
	if rawBefore := strings.TrimSpace(q.Get("before")); rawBefore != "" {
		parsed, err := strconv.Atoi(rawBefore)
		if err != nil || parsed < 1 {
			writeError(w, http.StatusBadRequest, "invalid_request", "before must be a positive integer")
			return
		}
		before = parsed
	}
	versions, nextBefore, err := s.versioning.ListVersions(r.Context(), artifact.ID, limit, before)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"versions":   versions,
		"nextBefore": nextBefore,
	})
}

func (s *Server) getVersion(w http.ResponseWriter, r *http.Request) {
	artifact, err := s.artifact(chi.URLParam(r, "id"))
	if err != nil {
		writeServiceError(w, err)
		return
	}
	num, err := strconv.Atoi(strings.TrimSpace(chi.URLParam(r, "number")))
	if err != nil || num < 1 {
		writeError(w, http.StatusBadRequest, "invalid_request", "version number must be a positive integer")
		return
	}
	verMeta, err := s.versioning.GetVersionMeta(r.Context(), artifact.ID, num)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	files, err := s.versioning.Manifest(r.Context(), artifact.ID, num)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"version": verMeta,
		"files":   files,
	})
}

func (s *Server) diffArtifact(w http.ResponseWriter, r *http.Request) {
	artifact, err := s.artifact(chi.URLParam(r, "id"))
	if err != nil {
		writeServiceError(w, err)
		return
	}
	q := r.URL.Query()
	rawFrom := strings.TrimSpace(q.Get("from"))
	if rawFrom == "" {
		writeError(w, http.StatusBadRequest, "invalid_request", "from query parameter is required")
		return
	}
	from, err := strconv.Atoi(rawFrom)
	if err != nil || from < 1 {
		writeError(w, http.StatusBadRequest, "invalid_request", "from must be a positive integer")
		return
	}
	to := artifact.CurrentVersion
	if rawTo := strings.TrimSpace(q.Get("to")); rawTo != "" {
		parsed, err := strconv.Atoi(rawTo)
		if err != nil || parsed < 1 {
			writeError(w, http.StatusBadRequest, "invalid_request", "to must be a positive integer")
			return
		}
		to = parsed
	}
	diff, err := s.versioning.Diff(r.Context(), artifact.ID, from, to)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, diff)
}

// rawRelPathAfter extracts and validates the escaped relative file path that
// follows marker in the request URL. Encoded separators and NUL are rejected so
// a colliding or traversing path cannot smuggle past manifest validation.
func rawRelPathAfter(r *http.Request, marker string) (string, error) {
	// EscapedPath is the escaped form whether or not Go kept RawPath, so the
	// path below is unescaped exactly once (a file named "50%.png" arrives as
	// "50%25.png" and must not be decoded twice).
	rawURLPath := r.URL.EscapedPath()
	idx := strings.Index(rawURLPath, marker)
	if idx < 0 {
		return "", errors.New("missing raw file path")
	}
	rawRel := rawURLPath[idx+len(marker):]
	lowerRaw := strings.ToLower(rawRel)
	if rawRel == "" || strings.Contains(lowerRaw, "%2f") || strings.Contains(lowerRaw, "%5c") || strings.Contains(lowerRaw, "%00") {
		return "", errors.New("unsafe file path")
	}
	relPath, err := url.PathUnescape(rawRel)
	if err != nil {
		return "", errors.New("invalid path encoding")
	}
	return relPath, nil
}

func (s *Server) getRawFile(w http.ResponseWriter, r *http.Request) {
	artifact, err := s.artifact(chi.URLParam(r, "id"))
	if err != nil {
		writeServiceError(w, err)
		return
	}
	version, err := parseOptionalVersionQuery(r, artifact.CurrentVersion)
	if err != nil {
		writeServiceError(w, err)
		return
	}

	relPath, err := rawRelPathAfter(r, "/raw/")
	if err != nil {
		writeError(w, http.StatusBadRequest, "unsafe_path", err.Error())
		return
	}
	data, meta, err := s.versioning.ReadFile(r.Context(), artifact.ID, version, relPath)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	w.Header().Set("Content-Type", detectServedContentType(meta.Path, data))
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": path.Base(meta.Path)}))
	w.Header().Set("Content-Security-Policy", "sandbox")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("ETag", `"`+meta.SHA256+`"`)
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(data)
}

func (s *Server) restoreArtifact(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if strings.TrimSpace(id) == "" {
		writeError(w, http.StatusBadRequest, "invalid_request", "artifact id is required")
		return
	}
	restored, err := s.versioning.RestoreArtifact(r.Context(), id)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	principal := versioningPrincipal(r, "")
	s.recordActivity(r.Context(), store.ActivityInput{
		Actor:      principal.Actor,
		TokenName:  principal.TokenName,
		AgentLabel: principal.AgentLabel,
		ProjectID:  restored.ProjectID,
		ArtifactID: restored.ID,
		Action:     "artifact.restore",
	})
	s.emitAgentActivity(agentActivityEvent{
		Actor:         principal.Actor,
		TokenName:     principal.TokenName,
		AgentLabel:    principal.AgentLabel,
		ProjectID:     restored.ProjectID,
		ArtifactID:    restored.ID,
		ArtifactTitle: restored.Title,
		Action:        "artifact.restore",
	})
	s.hub.Broadcast(types.Event{
		Type:       "artifact.restored",
		ProjectID:  restored.ProjectID,
		ArtifactID: restored.ID,
		Payload:    map[string]any{"artifact": restored},
		Timestamp:  time.Now().UnixMilli(),
	})
	writeJSON(w, http.StatusOK, map[string]any{"artifact": restored})
}

func (s *Server) getDesignSystemStatus(w http.ResponseWriter, r *http.Request) {
	artifact, err := s.artifact(chi.URLParam(r, "id"))
	if err != nil {
		writeServiceError(w, err)
		return
	}
	status, err := s.computeDSStatus(r.Context(), artifact)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, status)
}

func (s *Server) openArtifact(w http.ResponseWriter, r *http.Request) {
	artifact, err := s.artifact(chi.URLParam(r, "id"))
	if err != nil {
		writeServiceError(w, err)
		return
	}
	var body struct {
		PreferEmbedded bool `json:"preferEmbedded"`
	}
	if r.Body != nil && r.ContentLength != 0 {
		if err := s.decodeJSON(r, &body); err != nil {
			writeServiceError(w, err)
			return
		}
	}
	preferEmbedded := body.PreferEmbedded || r.Header.Get("X-Studio-Prefer-Embedded") == "1"
	s.handleOpenTarget(w, r, "/a/"+url.PathEscape(artifact.ID), artifact.ProjectID, artifact.ID, artifact.Title, preferEmbedded)
}

func (s *Server) openWorkbench(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Project        string `json:"project"`
		PreferEmbedded bool   `json:"preferEmbedded"`
	}
	if r.Body != nil && r.ContentLength != 0 {
		if err := s.decodeJSON(r, &body); err != nil {
			writeServiceError(w, err)
			return
		}
	}
	targetPath := "/"
	projectID := ""
	if projRef := strings.TrimSpace(body.Project); projRef != "" {
		proj, err := s.store.GetProject(r.Context(), projRef)
		if err != nil {
			writeServiceError(w, err)
			return
		}
		projectID = proj.ID
		targetPath = "/p/" + url.PathEscape(proj.Slug)
	}
	preferEmbedded := body.PreferEmbedded || r.Header.Get("X-Studio-Prefer-Embedded") == "1"
	s.handleOpenTarget(w, r, targetPath, projectID, "", "", preferEmbedded)
}

func (s *Server) handleOpenTarget(w http.ResponseWriter, r *http.Request, targetPath, projectID, artifactID, artifactTitle string, preferEmbedded bool) {
	principal, _ := auth.PrincipalFromContext(r.Context())
	s.recordActivity(r.Context(), store.ActivityInput{
		Actor:      principal.Actor,
		TokenName:  principal.TokenName,
		AgentLabel: principal.AgentLabel,
		ProjectID:  projectID,
		ArtifactID: artifactID,
		Action:     "open",
	})
	s.emitAgentActivity(agentActivityEvent{
		Actor:         principal.Actor,
		TokenName:     principal.TokenName,
		AgentLabel:    principal.AgentLabel,
		ProjectID:     projectID,
		ArtifactID:    artifactID,
		ArtifactTitle: artifactTitle,
		Action:        "open",
	})
	presented, err := s.presenter.PresentPath(r.Context(), presentRequest{
		Principal:      principal,
		TargetPath:     targetPath,
		ProjectID:      projectID,
		ArtifactID:     artifactID,
		Reason:         "open",
		PreferEmbedded: preferEmbedded,
		ExplicitOpen:   true,
	})
	if err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"viewUrl":   presented.ViewURL,
		"presented": presented,
	})
}
