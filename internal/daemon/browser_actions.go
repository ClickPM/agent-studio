package daemon

import (
	"encoding/json"
	"errors"
	"fmt"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"github.com/agent-studio/studio/internal/browser"
	"github.com/agent-studio/studio/internal/exporters"
	"github.com/agent-studio/studio/internal/types"
	"github.com/go-chi/chi/v5"
)

func (s *Server) tasteArtifact(w http.ResponseWriter, r *http.Request) {
	artifact, err := s.artifact(chi.URLParam(r, "id"))
	if err != nil {
		writeServiceError(w, err)
		return
	}
	var body struct {
		URL           string `json:"url"`
		ApplyToTokens bool   `json:"applyToTokens"`
	}
	if err := decodeJSON(r, &body); err != nil {
		writeServiceError(w, err)
		return
	}
	if strings.TrimSpace(body.URL) == "" {
		writeError(w, http.StatusBadRequest, "invalid_request", "url is required")
		return
	}
	renderer, ok := s.browser.(Browser)
	if !ok {
		writeBrowserError(w, browser.ErrBrowserUnavailable)
		return
	}
	profile, err := renderer.TasteExtract(r.Context(), body.URL)
	if err != nil {
		writeBrowserError(w, err)
		return
	}
	tokens := browser.TasteToTokens(profile)
	if body.ApplyToTokens {
		if artifact.Type != "design-system" {
			writeError(w, http.StatusBadRequest, "invalid_artifact_type", "applyToTokens requires a design-system artifact")
			return
		}
		data, err := json.MarshalIndent(tokens, "", "  ")
		if err != nil {
			writeServiceError(w, err)
			return
		}
		rel, absolute, err := confinedFile(artifact.RootDir, "project/tokens.json")
		if err != nil {
			writeServiceError(w, err)
			return
		}
		if err := writeFileAtomic(absolute, append(data, '\n'), 0o644); err != nil {
			writeServiceError(w, err)
			return
		}
		if err := s.store.GenerateDesignSystem(artifact.RootDir); err != nil {
			writeServiceError(w, err)
			return
		}
		s.emit("files.changed", artifact.ID, map[string]any{"paths": []string{rel, "project/tokens.css", "project/DESIGN.md", "project/manifest.json"}})
	}
	writeJSON(w, http.StatusOK, map[string]any{"profile": profile, "tokens": tokens})
}

func (s *Server) snapshotArtifact(w http.ResponseWriter, r *http.Request) {
	artifact, err := s.artifact(chi.URLParam(r, "id"))
	if err != nil {
		writeServiceError(w, err)
		return
	}
	var body struct {
		Path   string `json:"path"`
		Width  int    `json:"width"`
		Height int    `json:"height"`
		Theme  string `json:"theme"`
	}
	if r.Body != nil && r.ContentLength != 0 {
		if err := decodeJSON(r, &body); err != nil {
			writeServiceError(w, err)
			return
		}
	}
	if body.Path == "" {
		body.Path = defaultViewPath(artifact)
	}
	rel, _, err := confinedFile(artifact.RootDir, body.Path)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	if body.Width <= 0 || body.Height <= 0 {
		if spec, ok := s.registry.Get(artifact.Type); ok {
			if body.Width <= 0 {
				body.Width = spec.DefaultWidth
			}
			if body.Height <= 0 {
				body.Height = spec.DefaultHeight
			}
		}
	}
	data, err := s.browser.Snapshot(r.Context(), artifactURL(r, artifact.ID, rel, body.Theme), body.Width, body.Height, body.Theme)
	if err != nil {
		writeBrowserError(w, err)
		return
	}
	exportDir := filepath.Join(s.homeDir, "exports", artifact.ID)
	if err := os.MkdirAll(exportDir, 0o755); err != nil {
		writeServiceError(w, err)
		return
	}
	output := filepath.Join(exportDir, "snapshot.png")
	if err := writeFileAtomic(output, data, 0o644); err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"path": output, "size": len(data),
		"downloadUrl": fmt.Sprintf("/api/artifacts/%s/export/download?file=snapshot.png", url.PathEscape(artifact.ID)),
	})
}

func (s *Server) exportArtifact(w http.ResponseWriter, r *http.Request) {
	artifact, err := s.artifact(chi.URLParam(r, "id"))
	if err != nil {
		writeServiceError(w, err)
		return
	}
	var body struct {
		Format      string  `json:"format"`
		OutputPath  string  `json:"outputPath"`
		Width       int     `json:"width"`
		Height      int     `json:"height"`
		Theme       string  `json:"theme"`
		Landscape   bool    `json:"landscape"`
		FPS         int     `json:"fps"`
		DurationSec float64 `json:"durationSec"`
		SheetName   string  `json:"sheetName"`
	}
	if err := decodeJSON(r, &body); err != nil {
		writeServiceError(w, err)
		return
	}
	body.Format = strings.ToLower(strings.TrimSpace(body.Format))
	if body.Format == "" {
		writeError(w, http.StatusBadRequest, "invalid_request", "format is required")
		return
	}
	exportDir := filepath.Join(s.homeDir, "exports", artifact.ID)
	if err := os.MkdirAll(exportDir, 0o755); err != nil {
		writeServiceError(w, err)
		return
	}
	viewPath := defaultViewPath(artifact)
	exportRoot := artifact.RootDir
	if artifact.Type == types.TypeSheets && (body.Format == "xlsx" || body.Format == "csv") {
		var cleanup func()
		exportRoot, cleanup, err = compatibleSheetRoot(artifact.RootDir)
		if err != nil {
			writeServiceError(w, err)
			return
		}
		defer cleanup()
	}
	if artifact.Type == types.TypeDocs && (body.Format == "md" || body.Format == "html" || body.Format == "docx") {
		var cleanup func()
		exportRoot, cleanup, err = compatibleDocsRoot(artifact.RootDir)
		if err != nil {
			writeServiceError(w, err)
			return
		}
		defer cleanup()
	}
	result, err := s.exporter.Export(r.Context(), exporters.ExportRequest{
		ArtifactType: artifact.Type, Format: body.Format, RootDir: exportRoot,
		OutputDir: exportDir, OutputPath: body.OutputPath, Title: artifact.Title,
		TargetURL: artifactURL(r, artifact.ID, viewPath, body.Theme),
		Width:     body.Width, Height: body.Height, Theme: body.Theme, Landscape: body.Landscape,
		FPS: body.FPS, DurationSec: body.DurationSec, SheetName: body.SheetName,
	})
	if err != nil {
		writeBrowserError(w, err)
		return
	}
	downloadName, err := s.prepareDownload(artifact.ID, result)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"path": result.Path, "format": result.Format, "mimeType": result.MIMEType,
		"size":        result.Size,
		"downloadUrl": fmt.Sprintf("/api/artifacts/%s/export/download?file=%s", url.PathEscape(artifact.ID), url.QueryEscape(downloadName)),
	})
}

func (s *Server) prepareDownload(artifactID string, result *exporters.ExportResult) (string, error) {
	if result == nil || result.Path == "" {
		return "", errors.New("export: empty result path")
	}
	exportDir := filepath.Join(s.homeDir, "exports", artifactID)
	name := filepath.Base(result.Path)
	if name == "." || name == string(filepath.Separator) || name == "" {
		return "", errors.New("export: invalid output filename")
	}
	destination := filepath.Join(exportDir, name)
	if filepath.Clean(destination) != filepath.Clean(result.Path) {
		data, err := result.Bytes()
		if err != nil {
			return "", err
		}
		if err := writeFileAtomic(destination, data, 0o644); err != nil {
			return "", err
		}
	}
	return name, nil
}

func (s *Server) downloadExport(w http.ResponseWriter, r *http.Request) {
	artifact, err := s.artifact(chi.URLParam(r, "id"))
	if err != nil {
		writeServiceError(w, err)
		return
	}
	name := r.URL.Query().Get("file")
	if name == "" || name == "." || name == ".." || strings.ContainsAny(name, `/\\`) || filepath.Base(name) != name {
		writeError(w, http.StatusBadRequest, "invalid_request", "file must be an export basename")
		return
	}
	exportDir := filepath.Join(s.homeDir, "exports", artifact.ID)
	if err := os.MkdirAll(exportDir, 0o755); err != nil {
		writeServiceError(w, err)
		return
	}
	_, absolute, err := confinedFile(exportDir, name)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	file, err := os.Open(absolute)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		writeServiceError(w, err)
		return
	}
	if info.IsDir() {
		writeError(w, http.StatusBadRequest, "invalid_request", "export download must name a file")
		return
	}
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": name}))
	http.ServeContent(w, r, name, info.ModTime(), file)
}

func artifactURL(r *http.Request, artifactID, relative, theme string) string {
	value := &url.URL{Scheme: "http", Host: r.Host, Path: "/files/" + artifactID + "/" + relative}
	if theme != "" {
		query := value.Query()
		query.Set("theme", theme)
		value.RawQuery = query.Encode()
	}
	return value.String()
}

func writeBrowserError(w http.ResponseWriter, err error) {
	if errors.Is(err, browser.ErrBrowserUnavailable) || strings.Contains(err.Error(), "browser renderer is unavailable") {
		writeError(w, http.StatusServiceUnavailable, "browser_unavailable", "Chrome/Chromium is unavailable; install Chrome or set CHROME_PATH")
		return
	}
	writeServiceError(w, err)
}
