package daemon

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/agent-studio/studio/internal/conformance"
	"github.com/agent-studio/studio/internal/dc"
	"github.com/agent-studio/studio/internal/exporters"
	"github.com/agent-studio/studio/internal/registry"
	"github.com/agent-studio/studio/internal/store"
	"github.com/agent-studio/studio/internal/types"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
)

func (s *Server) health(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "version": Version, "home": s.homeDir, "addr": s.Addr()})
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
	if err := decodeJSON(r, &body); err != nil {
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
	filter := store.ListFilter{Query: strings.TrimSpace(r.URL.Query().Get("q"))}
	if value := strings.TrimSpace(r.URL.Query().Get("type")); value != "" {
		typeID := types.ArtifactTypeID(value)
		filter.Type = &typeID
	}
	artifacts, err := s.store.List(filter)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	if artifacts == nil {
		artifacts = make([]*types.Artifact, 0)
	}
	writeJSON(w, http.StatusOK, map[string]any{"artifacts": artifacts})
}

func (s *Server) createArtifact(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Type           types.ArtifactTypeID `json:"type"`
		Title          string               `json:"title"`
		DesignSystemID string               `json:"designSystemId"`
		SessionID      string               `json:"sessionId"`
		AgentName      string               `json:"agentName"`
	}
	if err := decodeJSON(r, &body); err != nil {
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
	if strings.TrimSpace(body.Title) == "" {
		body.Title = "Untitled " + spec.Name
	}
	artifact := &types.Artifact{
		ID: uuid.NewString(), Type: body.Type, Title: strings.TrimSpace(body.Title),
		RootDir:        filepath.Join(s.homeDir, "artifacts", uuid.NewString()),
		DesignSystemID: body.DesignSystemID, SessionID: body.SessionID, AgentName: body.AgentName,
	}
	// Keep ID and directory name identical by construction.
	artifact.RootDir = filepath.Join(s.homeDir, "artifacts", artifact.ID)
	var ds *types.Artifact
	if body.DesignSystemID != "" {
		var err error
		ds, err = s.store.Get(body.DesignSystemID)
		if err != nil {
			writeServiceError(w, err)
			return
		}
		if ds.Type != types.TypeDesignSystem {
			writeError(w, http.StatusBadRequest, "invalid_design_system", "designSystemId must reference a design-system artifact")
			return
		}
	}
	if err := s.registry.Scaffold(body.Type, artifact.RootDir, artifact.Title); err != nil {
		_ = os.RemoveAll(artifact.RootDir)
		writeError(w, http.StatusInternalServerError, "scaffold_failed", err.Error())
		return
	}
	if err := s.store.Create(artifact); err != nil {
		_ = os.RemoveAll(artifact.RootDir)
		writeServiceError(w, err)
		return
	}
	rollback := func() {
		_ = s.store.Delete(artifact.ID)
		_ = os.RemoveAll(artifact.RootDir)
	}
	if artifact.Type == types.TypeDesignSystem {
		if err := s.store.GenerateDesignSystem(artifact.RootDir); err != nil {
			rollback()
			writeServiceError(w, err)
			return
		}
	}
	if ds != nil {
		if err := s.store.InstallDesignSystem(ds, artifact); err != nil {
			rollback()
			writeServiceError(w, err)
			return
		}
	}
	if ds != nil {
		updated, err := s.store.Get(artifact.ID)
		if err != nil {
			rollback()
			writeServiceError(w, err)
			return
		}
		artifact = updated
	}
	if err := s.addWatch(artifact); err != nil {
		rollback()
		writeServiceError(w, err)
		return
	}
	s.emit("artifact.created", artifact.ID, artifact)
	writeJSON(w, http.StatusCreated, map[string]any{"artifact": artifact})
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
	files, err := relativeFiles(artifact.RootDir)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"artifact": artifact, "typeSpec": spec, "files": files})
}

func (s *Server) updateArtifact(w http.ResponseWriter, r *http.Request) {
	artifact, err := s.artifact(chi.URLParam(r, "id"))
	if err != nil {
		writeServiceError(w, err)
		return
	}
	var body struct {
		Title          *string `json:"title"`
		DesignSystemID *string `json:"designSystemId"`
	}
	if err := decodeJSON(r, &body); err != nil {
		writeServiceError(w, err)
		return
	}
	if body.Title != nil {
		if strings.TrimSpace(*body.Title) == "" {
			writeError(w, http.StatusBadRequest, "invalid_request", "title cannot be empty")
			return
		}
		artifact.Title = strings.TrimSpace(*body.Title)
	}
	if body.DesignSystemID != nil && *body.DesignSystemID != "" {
		ds, err := s.store.Get(*body.DesignSystemID)
		if err != nil {
			writeServiceError(w, err)
			return
		}
		if ds.Type != types.TypeDesignSystem {
			writeError(w, http.StatusBadRequest, "invalid_design_system", "designSystemId must reference a design-system artifact")
			return
		}
		if err := s.store.InstallDesignSystem(ds, artifact); err != nil {
			writeServiceError(w, err)
			return
		}
	} else if body.DesignSystemID != nil {
		artifact.DesignSystemID = ""
	}
	if err := s.store.Update(artifact); err != nil {
		writeServiceError(w, err)
		return
	}
	artifact, err = s.store.Get(artifact.ID)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	s.emit("artifact.updated", artifact.ID, artifact)
	writeJSON(w, http.StatusOK, map[string]any{"artifact": artifact})
}

func (s *Server) deleteArtifact(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	artifact, err := s.artifact(id)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	expected := filepath.Join(s.homeDir, "artifacts", id)
	canonicalExpected, err := filepath.EvalSymlinks(expected)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	resolved, err := filepath.EvalSymlinks(artifact.RootDir)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	if filepath.Clean(resolved) != filepath.Clean(canonicalExpected) {
		writeError(w, http.StatusConflict, "unsafe_artifact_root", "artifact root is not the managed artifact directory")
		return
	}
	s.removeWatch(artifact.RootDir)
	if err := s.store.Delete(id); err != nil {
		writeServiceError(w, err)
		return
	}
	if err := os.RemoveAll(artifact.RootDir); err != nil {
		writeServiceError(w, err)
		return
	}
	s.emit("artifact.deleted", id, map[string]any{"id": id})
	writeJSON(w, http.StatusOK, map[string]any{"deleted": true})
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
	if err := decodeJSON(r, &body); err != nil {
		writeServiceError(w, err)
		return
	}
	rel, absolute, err := confinedFile(artifact.RootDir, body.Path)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	if !strings.HasSuffix(strings.ToLower(rel), ".dc.html") {
		writeError(w, http.StatusBadRequest, "invalid_request", "DC patch path must end in .dc.html")
		return
	}
	data, err := os.ReadFile(absolute)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	source := string(data)
	var patched string
	switch body.Mode {
	case "range":
		patched, err = dc.PatchRange(source, dc.SourceRange{Start: body.Start, End: body.End}, body.Replacement)
	case "text":
		patched, err = dc.PatchText(source, body.OldText, body.NewText)
	case "props":
		patched, err = dc.PatchProps(source, body.Props)
	default:
		writeError(w, http.StatusBadRequest, "invalid_request", "mode must be range, text, or props")
		return
	}
	if err != nil {
		writeError(w, http.StatusBadRequest, "patch_failed", err.Error())
		return
	}
	if err := writeFileAtomic(absolute, []byte(patched), 0o644); err != nil {
		writeServiceError(w, err)
		return
	}
	s.emit("files.changed", artifact.ID, map[string]any{"paths": []string{rel}})
	writeJSON(w, http.StatusOK, map[string]any{"path": rel, "content": patched})
}

func (s *Server) getData(w http.ResponseWriter, r *http.Request) {
	artifact, err := s.artifact(chi.URLParam(r, "id"))
	if err != nil {
		writeServiceError(w, err)
		return
	}
	rel := r.URL.Query().Get("path")
	if rel == "" || strings.HasSuffix(rel, "/") {
		entries, err := s.store.ListData(artifact, rel)
		if err != nil {
			writeServiceError(w, err)
			return
		}
		if entries == nil {
			entries = make([]store.DataEntry, 0)
		}
		writeJSON(w, http.StatusOK, map[string]any{"entries": entries})
		return
	}
	value, err := s.store.GetData(artifact, rel)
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
		Value json.RawMessage `json:"value"`
	}
	if err := decodeJSON(r, &body); err != nil {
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
	if err := s.store.SetData(artifact, rel, value); err != nil {
		writeServiceError(w, err)
		return
	}
	s.emit("files.changed", artifact.ID, map[string]any{"paths": []string{rel}})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) patchData(w http.ResponseWriter, r *http.Request) {
	artifact, err := s.artifact(chi.URLParam(r, "id"))
	if err != nil {
		writeServiceError(w, err)
		return
	}
	var body struct {
		Patch map[string]any `json:"patch"`
	}
	if err := decodeJSON(r, &body); err != nil {
		writeServiceError(w, err)
		return
	}
	if body.Patch == nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "patch must be a JSON object")
		return
	}
	rel := r.URL.Query().Get("path")
	if err := s.store.PatchData(artifact, rel, body.Patch); err != nil {
		writeServiceError(w, err)
		return
	}
	s.emit("files.changed", artifact.ID, map[string]any{"paths": []string{rel}})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) deleteData(w http.ResponseWriter, r *http.Request) {
	artifact, err := s.artifact(chi.URLParam(r, "id"))
	if err != nil {
		writeServiceError(w, err)
		return
	}
	rel := r.URL.Query().Get("path")
	if err := s.store.DeleteData(artifact, rel); err != nil {
		writeServiceError(w, err)
		return
	}
	s.emit("files.changed", artifact.ID, map[string]any{"paths": []string{rel}})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) batchData(w http.ResponseWriter, r *http.Request) {
	artifact, err := s.artifact(chi.URLParam(r, "id"))
	if err != nil {
		writeServiceError(w, err)
		return
	}
	var body struct {
		Operations *[]store.DataOperation `json:"operations"`
	}
	if err := decodeJSON(r, &body); err != nil {
		writeServiceError(w, err)
		return
	}
	if body.Operations == nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "operations is required")
		return
	}
	if err := s.store.BatchData(artifact, *body.Operations); err != nil {
		writeServiceError(w, err)
		return
	}
	paths := make([]string, 0, len(*body.Operations))
	for _, operation := range *body.Operations {
		paths = append(paths, operation.Path)
	}
	s.emit("files.changed", artifact.ID, map[string]any{"paths": paths})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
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
		if err := decodeJSON(r, &body); err != nil {
			writeServiceError(w, err)
			return
		}
	}
	if body.Path == "" {
		body.Path = "sheet/sheet.json"
	}
	rel, absolute, err := confinedFile(artifact.RootDir, body.Path)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	if rel == "sheet/sheet.json" {
		effectiveRoot, cleanup, err := compatibleSheetRoot(artifact.RootDir)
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
	if err := decodeJSON(r, &body); err != nil {
		writeServiceError(w, err)
		return
	}
	sheet, err := exporters.ImportCSV([]byte(body.CSV), body.SheetName)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_csv", err.Error())
		return
	}
	rel, absolute, err := confinedFile(artifact.RootDir, "sheet/sheet.json")
	if err != nil {
		writeServiceError(w, err)
		return
	}
	if err := writeFileAtomic(absolute, sheet, 0o644); err != nil {
		writeServiceError(w, err)
		return
	}
	s.emit("files.changed", artifact.ID, map[string]any{"paths": []string{rel}})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "sheet": json.RawMessage(sheet)})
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

func (s *Server) addComment(w http.ResponseWriter, r *http.Request) {
	artifact, err := s.artifact(chi.URLParam(r, "id"))
	if err != nil {
		writeServiceError(w, err)
		return
	}
	var body struct {
		Author   string               `json:"author"`
		Body     string               `json:"body"`
		ParentID string               `json:"parentId"`
		Anchor   *types.CommentAnchor `json:"anchor"`
	}
	if err := decodeJSON(r, &body); err != nil {
		writeServiceError(w, err)
		return
	}
	if body.Author == "" {
		body.Author = "user"
	}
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
		comment, err = s.store.ReplyComment(body.ParentID, body.Author, body.Body, body.Anchor)
		if err != nil {
			writeServiceError(w, err)
			return
		}
	} else {
		comment, err = s.store.AddComment(&types.Comment{ArtifactID: artifact.ID, Author: body.Author, Body: body.Body, Anchor: body.Anchor})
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
		Author string               `json:"author"`
		Body   string               `json:"body"`
		Anchor *types.CommentAnchor `json:"anchor"`
	}
	if err := decodeJSON(r, &body); err != nil {
		writeServiceError(w, err)
		return
	}
	if body.Author == "" {
		body.Author = "user"
	}
	comment, err := s.store.ReplyComment(parent.ID, body.Author, body.Body, body.Anchor)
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
	diagnostics, err := conformance.CheckArtifact(artifact.RootDir, artifact.Type)
	if err != nil {
		writeServiceError(w, err)
		return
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
	writeJSON(w, http.StatusOK, map[string]any{
		"diagnostics": diagnostics, "errorCount": errorCount,
		"warningCount": warningCount, "passed": errorCount == 0,
	})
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
	if err := s.store.GenerateDesignSystem(artifact.RootDir); err != nil {
		writeServiceError(w, err)
		return
	}
	s.emit("files.changed", artifact.ID, map[string]any{"paths": []string{"project/tokens.css", "project/DESIGN.md", "project/manifest.json"}})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "files": []string{"project/tokens.css", "project/DESIGN.md", "project/manifest.json"}})
}

func (s *Server) installDesignSystem(w http.ResponseWriter, r *http.Request) {
	artifact, err := s.artifact(chi.URLParam(r, "id"))
	if err != nil {
		writeServiceError(w, err)
		return
	}
	var body struct {
		DesignSystemID string `json:"designSystemId"`
	}
	if err := decodeJSON(r, &body); err != nil {
		writeServiceError(w, err)
		return
	}
	if body.DesignSystemID == "" {
		writeError(w, http.StatusBadRequest, "invalid_request", "designSystemId is required")
		return
	}
	ds, err := s.store.Get(body.DesignSystemID)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	if ds.Type != types.TypeDesignSystem {
		writeError(w, http.StatusBadRequest, "invalid_design_system", "designSystemId must reference a design-system artifact")
		return
	}
	if err := s.store.InstallDesignSystem(ds, artifact); err != nil {
		writeServiceError(w, err)
		return
	}
	artifact, err = s.store.Get(artifact.ID)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	s.emit("artifact.updated", artifact.ID, artifact)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "artifact": artifact})
}

func (s *Server) notifyArtifact(w http.ResponseWriter, r *http.Request) {
	artifact, err := s.artifact(chi.URLParam(r, "id"))
	if err != nil {
		writeServiceError(w, err)
		return
	}
	var body struct {
		Type    string `json:"type"`
		Payload any    `json:"payload"`
	}
	if r.Body != nil && r.ContentLength != 0 {
		if err := decodeJSON(r, &body); err != nil {
			writeServiceError(w, err)
			return
		}
	}
	eventType := body.Type
	if eventType == "" {
		eventType = "files.changed"
	}
	switch eventType {
	case "files.changed", "comment.created", "comment.updated", "artifact.updated":
	default:
		writeError(w, http.StatusBadRequest, "invalid_event", "unsupported event type")
		return
	}
	s.emit(eventType, artifact.ID, body.Payload)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}
