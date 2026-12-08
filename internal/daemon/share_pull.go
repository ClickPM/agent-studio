package daemon

import (
	"archive/zip"
	"fmt"
	"io"
	"mime"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/artifact-studio/studio/internal/exporters"
	"github.com/artifact-studio/studio/internal/store"
	"github.com/artifact-studio/studio/internal/types"
	"github.com/go-chi/chi/v5"
)

// sharePullBaseURL builds the public base URL for an agent pull share.
func (s *Server) sharePullBaseURL(rawToken string) string {
	return strings.TrimRight(s.URL(), "/") + "/api/share/" + rawToken + "/pull"
}

// sharePullExports lists the formats runArtifactExport can produce for the
// artifact type, excluding zip (files are served as an archive).
func (s *Server) sharePullExports(artifactType types.ArtifactTypeID) []string {
	formats := s.exportFormats(artifactType)
	out := make([]string, 0, len(formats))
	for _, format := range formats {
		if format == "zip" {
			continue
		}
		out = append(out, format)
	}
	return out
}

func shareArchiveFilename(title string, version int) string {
	return exporters.SanitizeFilename(title) + "-v" + strconv.Itoa(version) + ".zip"
}

func (s *Server) getSharePullManifest(w http.ResponseWriter, r *http.Request) {
	_, artifact, ok := s.resolvePublicShare(w, r, store.ShareKindAgent)
	if !ok {
		return
	}
	verMeta, err := s.store.LoadVersionMeta(r.Context(), artifact.ID, artifact.CurrentVersion)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	manifest, err := s.versioning.Manifest(r.Context(), artifact.ID, artifact.CurrentVersion)
	if err != nil {
		writeServiceError(w, err)
		return
	}

	rawToken := strings.TrimSpace(chi.URLParam(r, "token"))
	base := s.sharePullBaseURL(rawToken)

	files := make([]map[string]any, 0, len(manifest))
	for _, f := range manifest {
		files = append(files, map[string]any{
			"path":        f.Path,
			"size":        f.Size,
			"sha256":      f.SHA256,
			"contentType": f.ContentType,
			"url":         base + "/files/" + escapeRelPath(f.Path),
		})
	}
	exportFormats := s.sharePullExports(artifact.Type)
	exportEntries := make([]map[string]any, 0, len(exportFormats))
	for _, format := range exportFormats {
		exportEntries = append(exportEntries, map[string]any{
			"format": format,
			"url":    base + "/export/" + format,
		})
	}

	archiveURL := base + "/archive"
	archiveName := shareArchiveFilename(artifact.Title, artifact.CurrentVersion)
	instructions := fmt.Sprintf("Read-only Artifact Studio artifact %q (%s, version %d). Download every file as a zip: curl -fsSL '%s' -o '%s'. Fetch one file: GET files[].url. Rendered exports: GET exports[].url (may take a while). URLs always serve the latest version; re-fetch this manifest to pick up changes.",
		artifact.Title, artifact.Type, artifact.CurrentVersion, archiveURL, archiveName)

	writePublicJSON(w, r, http.StatusOK, map[string]any{
		"kind": store.ShareKindAgent,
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
		"files": files,
		"archive": map[string]any{
			"format": "zip",
			"url":    archiveURL,
		},
		"exports":      exportEntries,
		"instructions": instructions,
	})
}

func (s *Server) getSharePullFile(w http.ResponseWriter, r *http.Request) {
	_, artifact, ok := s.resolvePublicShare(w, r, store.ShareKindAgent)
	if !ok {
		return
	}
	relPath, err := rawRelPathAfter(r, "/pull/files/")
	if err != nil {
		writeError(w, http.StatusBadRequest, "unsafe_path", err.Error())
		return
	}
	data, meta, err := s.versioning.ReadFile(r.Context(), artifact.ID, artifact.CurrentVersion, relPath)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	w.Header().Set("Content-Type", detectServedContentType(meta.Path, data))
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": path.Base(meta.Path)}))
	w.Header().Set("Content-Security-Policy", "sandbox")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("ETag", `"`+meta.SHA256+`"`)
	w.Header().Set("X-Studio-Version", strconv.Itoa(artifact.CurrentVersion))
	w.WriteHeader(http.StatusOK)
	if r.Method == http.MethodHead {
		return
	}
	_, _ = w.Write(data)
}

func (s *Server) getSharePullArchive(w http.ResponseWriter, r *http.Request) {
	_, artifact, ok := s.resolvePublicShare(w, r, store.ShareKindAgent)
	if !ok {
		return
	}
	verMeta, err := s.store.LoadVersionMeta(r.Context(), artifact.ID, artifact.CurrentVersion)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	manifest, err := s.versioning.Manifest(r.Context(), artifact.ID, artifact.CurrentVersion)
	if err != nil {
		writeServiceError(w, err)
		return
	}

	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{
		"filename": shareArchiveFilename(artifact.Title, artifact.CurrentVersion),
	}))
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("X-Studio-Version", strconv.Itoa(artifact.CurrentVersion))
	w.WriteHeader(http.StatusOK)
	if r.Method == http.MethodHead {
		return
	}

	zw := zip.NewWriter(w)
	for _, f := range manifest {
		blobFile, err := s.blobs.Open(f.SHA256)
		if err != nil {
			_ = zw.Close()
			return
		}
		header := &zip.FileHeader{
			Name:     f.Path,
			Method:   zip.Deflate,
			Modified: verMeta.CreatedAt,
		}
		entry, err := zw.CreateHeader(header)
		if err == nil {
			_, err = io.Copy(entry, blobFile)
		}
		_ = blobFile.Close()
		if err != nil {
			_ = zw.Close()
			return
		}
	}
	_ = zw.Close()
}

// sharePullExportWriteTimeout bounds how long one export download may take, so
// a stalled receiver cannot hold its connection open indefinitely.
const sharePullExportWriteTimeout = 5 * time.Minute

func (s *Server) getSharePullExport(w http.ResponseWriter, r *http.Request) {
	share, artifact, ok := s.resolvePublicShare(w, r, store.ShareKindAgent)
	if !ok {
		return
	}
	// The version is fixed when the request is authorized: the export, the
	// browser target and X-Studio-Version all describe this one version, even
	// if the owner publishes while the request waits for a render slot.
	version := artifact.CurrentVersion
	format := strings.ToLower(strings.TrimSpace(chi.URLParam(r, "format")))
	allowed := false
	for _, candidate := range s.sharePullExports(artifact.Type) {
		if candidate == format {
			allowed = true
			break
		}
	}
	if format == "" || !allowed {
		writeError(w, http.StatusBadRequest, "invalid_request", "unsupported export format")
		return
	}

	select {
	case s.shareExportSlots <- struct{}{}:
	case <-r.Context().Done():
		return
	}
	// The slot only covers rendering; it is released before the download so
	// a slow receiver cannot keep other shares from exporting.
	slotHeld := true
	releaseSlot := func() {
		if slotHeld {
			slotHeld = false
			<-s.shareExportSlots
		}
	}
	defer releaseSlot()

	// The share may have been revoked or expired while the request waited.
	if !s.sharePullStillValid(w, r, share.ID, artifact.ID) {
		return
	}

	outputDir, err := os.MkdirTemp("", "studio-share-export-*")
	if err != nil {
		writeServiceError(w, err)
		return
	}
	defer func() { _ = os.RemoveAll(outputDir) }()

	result, err := s.runArtifactExport(r.Context(), artifact, outputDir, exportOptions{Format: format, Version: version})
	releaseSlot()
	if err != nil {
		writeBrowserError(w, err)
		return
	}
	// Do not hand out an export of a share revoked while it rendered.
	if !s.sharePullStillValid(w, r, share.ID, artifact.ID) {
		return
	}

	exportFile, err := os.Open(result.Path)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	defer func() { _ = exportFile.Close() }()
	info, err := exportFile.Stat()
	if err != nil {
		writeServiceError(w, err)
		return
	}
	w.Header().Set("Content-Type", result.MIMEType)
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{
		"filename": filepath.Base(result.Path),
	}))
	w.Header().Set("Content-Security-Policy", "sandbox")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("X-Studio-Version", strconv.Itoa(version))
	w.Header().Set("Content-Length", strconv.FormatInt(info.Size(), 10))
	_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(sharePullExportWriteTimeout))
	w.WriteHeader(http.StatusOK)
	_, _ = io.Copy(w, exportFile)
}

// sharePullStillValid re-resolves the share token and confirms it still names
// the same live share and artifact; otherwise it answers with the standard
// invalid-share 404.
func (s *Server) sharePullStillValid(w http.ResponseWriter, r *http.Request, shareID, artifactID string) bool {
	share, artifact, ok := s.resolvePublicShare(w, r, store.ShareKindAgent)
	if !ok {
		return false
	}
	if share.ID != shareID || artifact.ID != artifactID {
		writeInvalidShare(w, r)
		return false
	}
	return true
}
