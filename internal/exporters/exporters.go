// Package exporters implements the built-in artifact exporters for Artifact Studio.
//
// Exporters deliberately depend on small interfaces (rather than the browser
// implementation) so they can be used by the daemon, CLI, and tests alike.
package exporters

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"

	"github.com/artifact-studio/studio/internal/types"
)

// BrowserRenderer is the subset of the headless browser needed by exporters.
// Keeping this interface here avoids an import cycle and makes renderer-backed
// exports straightforward to fake in unit tests.
type BrowserRenderer interface {
	Snapshot(ctx context.Context, targetURL string, width, height int, theme string) ([]byte, error)
	PrintPDF(ctx context.Context, targetURL string, landscape bool) ([]byte, error)
	CaptureFrames(ctx context.Context, targetURL string, width, height, fps int, durationSec float64, outDir string) ([]string, error)
}

// ExportRequest describes one export. RootDir is the artifact root on disk.
// OutputPath may name a file; when it is an existing directory (or ends in a
// path separator), a deterministic artifact-type filename is used.
type ExportRequest struct {
	ArtifactType types.ArtifactTypeID `json:"artifactType"`
	Type         types.ArtifactTypeID `json:"type,omitempty"`
	Format       string               `json:"format"`
	RootDir      string               `json:"rootDir"`
	OutputDir    string               `json:"outputDir,omitempty"`
	OutputPath   string               `json:"outputPath,omitempty"`
	OutPath      string               `json:"outPath,omitempty"`

	TargetURL  string `json:"targetUrl,omitempty"`
	BrowserURL string `json:"browserUrl,omitempty"`
	URL        string `json:"url,omitempty"`

	Width       int     `json:"width,omitempty"`
	Height      int     `json:"height,omitempty"`
	Theme       string  `json:"theme,omitempty"`
	Landscape   bool    `json:"landscape,omitempty"`
	FPS         int     `json:"fps,omitempty"`
	DurationSec float64 `json:"durationSec,omitempty"`
	SheetName   string  `json:"sheetName,omitempty"`
	Title       string  `json:"title,omitempty"`
}

// ExportResult describes a completed export. Data is populated for reasonably
// sized files as a convenience; callers should stream large videos from Path.
type ExportResult struct {
	Path       string         `json:"path"`
	OutputPath string         `json:"outputPath,omitempty"`
	Format     string         `json:"format"`
	MIMEType   string         `json:"mimeType"`
	Size       int64          `json:"size"`
	Data       []byte         `json:"-"`
	Metadata   map[string]any `json:"metadata,omitempty"`
}

// Bytes returns the exported bytes, reading them from disk when they were not
// retained in Data (for example, for a large video).
func (r *ExportResult) Bytes() ([]byte, error) {
	if r == nil {
		return nil, errors.New("nil export result")
	}
	if r.Data != nil {
		return r.Data, nil
	}
	return os.ReadFile(r.Path)
}

// Manager creates artifact exports. Browser may be nil for disk-only formats.
type Manager struct {
	Browser       BrowserRenderer
	maxInlineData int64
}

// NewManager constructs an exporter manager. The renderer is optional for
// disk-only exporters; accepting it as a variadic argument also permits
// NewManager() in CLI and test setups.
func NewManager(browsers ...BrowserRenderer) *Manager {
	var browser BrowserRenderer
	if len(browsers) > 0 {
		browser = browsers[0]
	}
	return &Manager{Browser: browser, maxInlineData: 32 << 20}
}

// New is a concise alias for NewManager.
func New(browsers ...BrowserRenderer) *Manager { return NewManager(browsers...) }

// Export dispatches an export to the implementation for its artifact type.
func (m *Manager) Export(ctx context.Context, req ExportRequest) (*ExportResult, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if strings.TrimSpace(req.RootDir) == "" {
		return nil, errors.New("export: rootDir is required")
	}
	root, err := filepath.Abs(req.RootDir)
	if err != nil {
		return nil, fmt.Errorf("export: resolve rootDir: %w", err)
	}
	info, err := os.Stat(root)
	if err != nil {
		return nil, fmt.Errorf("export: stat rootDir: %w", err)
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("export: rootDir %q is not a directory", root)
	}
	req.RootDir = root

	artifactType := req.ArtifactType
	if artifactType == "" {
		artifactType = req.Type
	}
	req.Format = strings.ToLower(strings.TrimSpace(req.Format))
	if req.Format == "" {
		return nil, errors.New("export: format is required")
	}

	out, ext, err := m.outputPath(req)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Dir(out), 0o755); err != nil {
		return nil, fmt.Errorf("export: create output directory: %w", err)
	}

	switch artifactType {
	case types.TypeDesign:
		err = m.exportDesign(ctx, req, out)
	case types.TypeDesignSystem:
		err = m.exportDesignSystem(ctx, req, out)
	case types.TypeSlides:
		err = m.exportSlides(ctx, req, out)
	case types.TypeWhiteboard:
		err = m.exportWhiteboard(ctx, req, out)
	case types.TypeDocs:
		err = m.exportDocs(ctx, req, out)
	case types.TypeSheets:
		err = m.exportSheets(ctx, req, out)
	case types.TypeData:
		err = m.exportData(ctx, req, out)
	case types.TypeMotion:
		err = m.exportMotion(ctx, req, out)
	case types.TypePage:
		err = m.exportPage(ctx, req, out)
	default:
		return nil, fmt.Errorf("export: unsupported artifact type %q", artifactType)
	}
	if err != nil {
		return nil, err
	}

	stat, err := os.Stat(out)
	if err != nil {
		return nil, fmt.Errorf("export: output was not created: %w", err)
	}
	if stat.IsDir() {
		return nil, fmt.Errorf("export: output path %q is a directory", out)
	}
	result := &ExportResult{
		Path:       out,
		OutputPath: out,
		Format:     req.Format,
		MIMEType:   mimeType(ext),
		Size:       stat.Size(),
	}
	if stat.Size() <= m.maxInlineData {
		result.Data, err = os.ReadFile(out)
		if err != nil {
			return nil, fmt.Errorf("export: read output: %w", err)
		}
	}
	return result, nil
}

func (m *Manager) outputPath(req ExportRequest) (string, string, error) {
	ext := strings.TrimPrefix(req.Format, ".")
	switch req.Format {
	case "figma-html":
		ext = "html"
	case "design-md":
		ext = "md"
	}
	ext = strings.TrimLeft(ext, ".")
	if ext == "" || strings.ContainsAny(ext, `/\\`) {
		return "", "", fmt.Errorf("export: invalid format %q", req.Format)
	}

	requested := req.OutputPath
	if requested == "" {
		requested = req.OutPath
	}
	if requested != "" {
		if strings.HasSuffix(requested, string(os.PathSeparator)) || strings.HasSuffix(requested, "/") {
			requested = filepath.Join(requested, defaultFilename(req, ext))
		} else if info, err := os.Stat(requested); err == nil && info.IsDir() {
			requested = filepath.Join(requested, defaultFilename(req, ext))
		}
		if filepath.Ext(requested) == "" {
			requested += "." + ext
		}
		abs, err := filepath.Abs(requested)
		if err != nil {
			return "", "", fmt.Errorf("export: resolve outputPath: %w", err)
		}
		return abs, filepath.Ext(abs), nil
	}

	dir := req.OutputDir
	if dir == "" {
		dir = filepath.Join(req.RootDir, "exports")
	}
	abs, err := filepath.Abs(filepath.Join(dir, defaultFilename(req, ext)))
	if err != nil {
		return "", "", fmt.Errorf("export: resolve output directory: %w", err)
	}
	return abs, "." + ext, nil
}

func defaultFilename(req ExportRequest, ext string) string {
	artifactType := req.ArtifactType
	if artifactType == "" {
		artifactType = req.Type
	}
	name := string(artifactType)
	if name == "" {
		name = "artifact"
	}
	name = SanitizeFilename(name)
	if req.Title != "" {
		name = SanitizeFilename(req.Title)
	}
	return name + "." + ext
}

// SanitizeFilename normalizes a title into a safe single-file filename component.
func SanitizeFilename(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return "artifact"
	}
	var b strings.Builder
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_':
			b.WriteRune(r)
		case r == ' ':
			b.WriteByte('-')
		}
	}
	if b.Len() == 0 {
		return "artifact"
	}
	return strings.Trim(b.String(), "-_")
}

func (m *Manager) browser() (BrowserRenderer, error) {
	if m == nil || isNilInterface(m.Browser) {
		return nil, errors.New("export: browser renderer is unavailable")
	}
	return m.Browser, nil
}

func isNilInterface(v any) bool {
	if v == nil {
		return true
	}
	rv := reflect.ValueOf(v)
	switch rv.Kind() {
	case reflect.Chan, reflect.Func, reflect.Interface, reflect.Map, reflect.Pointer, reflect.Slice:
		return rv.IsNil()
	default:
		return false
	}
}

func (r ExportRequest) targetURL() string {
	if r.TargetURL != "" {
		return r.TargetURL
	}
	if r.BrowserURL != "" {
		return r.BrowserURL
	}
	return r.URL
}

func mimeType(ext string) string {
	switch strings.ToLower(ext) {
	case ".html", ".htm":
		return "text/html; charset=utf-8"
	case ".css":
		return "text/css; charset=utf-8"
	case ".md":
		return "text/markdown; charset=utf-8"
	case ".json":
		return "application/json; charset=utf-8"
	case ".png":
		return "image/png"
	case ".pdf":
		return "application/pdf"
	case ".svg":
		return "image/svg+xml"
	case ".zip":
		return "application/zip"
	case ".pptx":
		return "application/vnd.openxmlformats-officedocument.presentationml.presentation"
	case ".docx":
		return "application/vnd.openxmlformats-officedocument.wordprocessingml.document"
	case ".xlsx":
		return "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet"
	case ".csv":
		return "text/csv; charset=utf-8"
	case ".mp4":
		return "video/mp4"
	case ".gif":
		return "image/gif"
	default:
		return "application/octet-stream"
	}
}
