package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"github.com/artifact-studio/studio/internal/auth"
	"github.com/artifact-studio/studio/internal/browser"
	"github.com/artifact-studio/studio/internal/exporters"
	"github.com/artifact-studio/studio/internal/store"
	"github.com/artifact-studio/studio/internal/types"
	"github.com/artifact-studio/studio/internal/versioning"
	"github.com/go-chi/chi/v5"
)

func (s *Server) tasteURL(w http.ResponseWriter, r *http.Request) {
	var body struct {
		URL string `json:"url"`
	}
	if err := s.decodeJSON(r, &body); err != nil {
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
	writeJSON(w, http.StatusOK, map[string]any{"profile": profile, "tokens": tokens})
}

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
	if err := s.decodeJSON(r, &body); err != nil {
		writeServiceError(w, err)
		return
	}
	if strings.TrimSpace(body.URL) == "" {
		writeError(w, http.StatusBadRequest, "invalid_request", "url is required")
		return
	}
	if body.ApplyToTokens && artifact.Type != types.TypeDesignSystem {
		writeError(w, http.StatusBadRequest, "invalid_artifact_type", "applyToTokens requires a design-system artifact")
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
	resp := map[string]any{"profile": profile, "tokens": tokens}
	if body.ApplyToTokens {
		data, err := json.MarshalIndent(tokens, "", "  ")
		if err != nil {
			writeServiceError(w, err)
			return
		}
		tokensJSON := append(data, '\n')
		generated, err := store.ComputeDesignSystemFiles(tokensJSON)
		if err != nil {
			writeServiceError(w, err)
			return
		}
		changes := make([]versioning.Change, 0, 1+len(generated))
		changes = append(changes, versioning.Change{Path: "project/tokens.json", Content: tokensJSON})
		for _, fc := range generated {
			changes = append(changes, versioning.Change{Path: fc.Path, Content: fc.Content})
		}
		res, err := s.versioning.Commit(r.Context(), versioning.CommitRequest{
			ArtifactID: artifact.ID,
			Kind:       "taste",
			Principal:  versioningPrincipal(r, ""),
			Changes:    changes,
		})
		if err != nil {
			writeServiceError(w, err)
			return
		}
		resp["version"] = res.Version.Number
	}
	writeJSON(w, http.StatusOK, resp)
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
		if err := s.decodeJSON(r, &body); err != nil {
			writeServiceError(w, err)
			return
		}
	}
	if body.Path == "" {
		body.Path = defaultViewPath(artifact)
	}
	if err := versioning.ValidatePath(body.Path); err != nil {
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
	if _, err := s.versioning.EnsureMaterialized(r.Context(), artifact.ID); err != nil {
		writeServiceError(w, err)
		return
	}
	targetURL, err := s.internalContentURL(artifact.ID, artifact.CurrentVersion, body.Path, body.Theme)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	data, err := s.browser.Snapshot(r.Context(), targetURL, body.Width, body.Height, body.Theme)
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
	if err := writeExportFileAtomic(output, data, 0o644); err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"path": output, "size": len(data),
		"downloadUrl": s.signedDownloadURL(artifact.ID, "snapshot.png"),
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
	if err := s.decodeJSON(r, &body); err != nil {
		writeServiceError(w, err)
		return
	}
	body.Format = strings.ToLower(strings.TrimSpace(body.Format))
	if body.Format == "" {
		writeError(w, http.StatusBadRequest, "invalid_request", "format is required")
		return
	}
	exportDir := filepath.Join(s.homeDir, "exports", artifact.ID)
	result, err := s.runArtifactExport(r.Context(), artifact, exportDir, exportOptions{
		Format:      body.Format,
		OutputPath:  body.OutputPath,
		Width:       body.Width,
		Height:      body.Height,
		Theme:       body.Theme,
		Landscape:   body.Landscape,
		FPS:         body.FPS,
		DurationSec: body.DurationSec,
		SheetName:   body.SheetName,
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
		"downloadUrl": s.signedDownloadURL(artifact.ID, downloadName),
	})
}

// exportOptions carries the optional rendering/export knobs shared by the
// authenticated export endpoint and the public agent pull export endpoint.
type exportOptions struct {
	Format      string
	OutputPath  string
	Width       int
	Height      int
	Theme       string
	Landscape   bool
	FPS         int
	DurationSec float64
	SheetName   string
	// Version pins the export to one immutable version: the files are
	// materialized privately and the browser renders that same version. Zero
	// exports HEAD from the shared work tree.
	Version int
}

// exportFormats lists every format runArtifactExport can produce for an
// artifact type. Both advertising formats and validating requests use it so
// the two cannot disagree.
func (s *Server) exportFormats(artifactType types.ArtifactTypeID) []string {
	spec, ok := s.registry.Get(artifactType)
	if !ok {
		return nil
	}
	if !spec.Custom {
		return append([]string(nil), spec.Exports...)
	}
	// Custom types have no exporter of their own; file-backed ones are pages
	// with an index.html and go through the page exporter.
	if spec.Storage != types.StorageFiles {
		return nil
	}
	pageFormats := map[string]bool{"html": true, "png": true, "pdf": true, "zip": true}
	out := make([]string, 0, len(spec.Exports))
	for _, format := range spec.Exports {
		if pageFormats[format] {
			out = append(out, format)
		}
	}
	return out
}

// exporterType is the exporter that handles artifactType: built-in types use
// their own, file-backed custom types use the page exporter.
func (s *Server) exporterType(artifactType types.ArtifactTypeID) types.ArtifactTypeID {
	if spec, ok := s.registry.Get(artifactType); ok && spec.Custom && spec.Storage == types.StorageFiles {
		return types.TypePage
	}
	return artifactType
}

// runArtifactExport materializes the artifact (HEAD, or opts.Version when
// pinned), applies the sheets/docs compatibility shims, and runs the export
// into outputDir.
func (s *Server) runArtifactExport(ctx context.Context, artifact *types.Artifact, outputDir string, opts exportOptions) (*exporters.ExportResult, error) {
	version := artifact.CurrentVersion
	var workDir string
	if opts.Version > 0 {
		version = opts.Version
		pinnedDir, err := os.MkdirTemp("", "studio-export-version-*")
		if err != nil {
			return nil, err
		}
		defer func() { _ = os.RemoveAll(pinnedDir) }()
		if err := s.versioning.MaterializeVersionToDir(ctx, artifact.ID, version, pinnedDir); err != nil {
			return nil, err
		}
		workDir = pinnedDir
	} else {
		headDir, err := s.versioning.EnsureMaterialized(ctx, artifact.ID)
		if err != nil {
			return nil, err
		}
		workDir = headDir
	}
	if err := os.MkdirAll(outputDir, 0o755); err != nil {
		return nil, err
	}
	var err error
	exportRoot := workDir
	if artifact.Type == types.TypeSheets && (opts.Format == "xlsx" || opts.Format == "csv") {
		var cleanup func()
		exportRoot, cleanup, err = compatibleSheetRoot(workDir)
		if err != nil {
			return nil, err
		}
		defer cleanup()
	}
	if artifact.Type == types.TypeDocs && (opts.Format == "md" || opts.Format == "html" || opts.Format == "docx" || opts.Format == "pdf") {
		var cleanup func()
		exportRoot, cleanup, err = compatibleDocsRoot(workDir)
		if err != nil {
			return nil, err
		}
		defer cleanup()
	}
	targetURL, err := s.internalContentURL(artifact.ID, version, defaultViewPath(artifact), opts.Theme)
	if err != nil {
		return nil, err
	}
	return s.exporter.Export(ctx, exporters.ExportRequest{
		ArtifactType: s.exporterType(artifact.Type), Format: opts.Format, RootDir: exportRoot,
		OutputDir: outputDir, OutputPath: opts.OutputPath, Title: artifact.Title,
		TargetURL: targetURL,
		Width:     opts.Width, Height: opts.Height, Theme: opts.Theme, Landscape: opts.Landscape,
		FPS: opts.FPS, DurationSec: opts.DurationSec, SheetName: opts.SheetName,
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
		if err := writeExportFileAtomic(destination, data, 0o644); err != nil {
			return "", err
		}
	}
	return name, nil
}

func (s *Server) signedDownloadURL(artifactID, fileName string) string {
	capToken, _ := s.auth.SignDownloadCap(artifactID, fileName, auth.DownloadCapTTL)
	return fmt.Sprintf("%s/dl/%s/%s/%s", s.PublicOrigin(), capToken, url.PathEscape(artifactID), url.PathEscape(fileName))
}

func (s *Server) downloadSignedExport(w http.ResponseWriter, r *http.Request) {
	capToken := strings.TrimSpace(chi.URLParam(r, "cap"))
	artifactID := strings.TrimSpace(chi.URLParam(r, "artifactId"))
	name := chi.URLParam(r, "file")
	if capToken == "" || artifactID == "" || name == "" || name == "." || name == ".." || strings.ContainsAny(name, `/\`) || filepath.Base(name) != name {
		http.NotFound(w, r)
		return
	}
	if !s.auth.VerifyDownloadCap(capToken, artifactID, name) {
		http.NotFound(w, r)
		return
	}
	// A soft-deleted artifact hides its exports too, even under a still-valid cap.
	if _, err := s.artifact(artifactID); err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			log.Printf("daemon: signed download lookup for artifact %s: %v", artifactID, err)
		}
		http.NotFound(w, r)
		return
	}
	if err := versioning.ValidatePath(name); err != nil {
		http.NotFound(w, r)
		return
	}
	s.serveExportFile(w, r, artifactID, name)
}

func (s *Server) downloadExport(w http.ResponseWriter, r *http.Request) {
	artifact, err := s.artifact(chi.URLParam(r, "id"))
	if err != nil {
		writeServiceError(w, err)
		return
	}
	name := r.URL.Query().Get("file")
	if name == "" || name == "." || name == ".." || strings.ContainsAny(name, `/\`) || filepath.Base(name) != name {
		writeError(w, http.StatusBadRequest, "invalid_request", "file must be an export basename")
		return
	}
	if err := versioning.ValidatePath(name); err != nil {
		writeServiceError(w, err)
		return
	}
	s.serveExportFile(w, r, artifact.ID, name)
}

func (s *Server) serveExportFile(w http.ResponseWriter, r *http.Request, artifactID, name string) {
	exportDir := filepath.Join(s.homeDir, "exports", artifactID)
	target := filepath.Join(exportDir, name)
	linfo, err := os.Lstat(target)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	if linfo.Mode()&os.ModeSymlink != 0 {
		writeError(w, http.StatusBadRequest, "unsafe_path", "export symlinks are not allowed")
		return
	}
	if linfo.IsDir() {
		writeError(w, http.StatusBadRequest, "invalid_request", "export download must name a file")
		return
	}
	file, err := os.Open(target)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	defer file.Close()
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": name}))
	w.Header().Set("Content-Security-Policy", "sandbox")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	http.ServeContent(w, r, name, linfo.ModTime(), file)
}

func writeBrowserError(w http.ResponseWriter, err error) {
	if errors.Is(err, browser.ErrBrowserUnavailable) || strings.Contains(err.Error(), "browser renderer is unavailable") {
		writeError(w, http.StatusServiceUnavailable, "browser_unavailable", "Chrome/Chromium is unavailable; install Chrome or set CHROME_PATH")
		return
	}
	writeServiceError(w, err)
}
