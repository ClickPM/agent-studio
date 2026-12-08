package exporters

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/artifact-studio/studio/internal/dc"
	xhtml "golang.org/x/net/html"
)

type canvasDocument struct {
	Title     string          `json:"title"`
	Name      string          `json:"name"`
	Width     float64         `json:"width"`
	Height    float64         `json:"height"`
	Artboards []canvasBoard   `json:"artboards"`
	Styles    json.RawMessage `json:"styles"`
	CSS       string          `json:"css"`
}

type canvasBoard struct {
	ID            string          `json:"id"`
	Name          string          `json:"name"`
	Title         string          `json:"title"`
	Slug          string          `json:"slug"`
	X             float64         `json:"x"`
	Y             float64         `json:"y"`
	Width         float64         `json:"width"`
	Height        float64         `json:"height"`
	HTML          json.RawMessage `json:"html"`
	HTMLFile      string          `json:"htmlFile"`
	HTMLPath      string          `json:"htmlPath"`
	File          string          `json:"file"`
	Path          string          `json:"path"`
	Src           string          `json:"src"`
	Source        string          `json:"source"`
	Component     string          `json:"component"`
	ComponentFile string          `json:"componentFile"`
	ComponentPath string          `json:"componentPath"`
	Props         map[string]any  `json:"props"`
	Styles        json.RawMessage `json:"styles"`
	CSS           string          `json:"css"`
}

type resolvedArtboard struct {
	ID      string
	Name    string
	Width   float64
	Height  float64
	Styles  string
	Content string
}

const designGotoScript = `<script>
(() => {
  document.addEventListener('click', (event) => {
    const target = event.target instanceof Element ? event.target.closest('[data-goto]') : null;
    if (!target) return;
    const slug = target.getAttribute('data-goto');
    if (!slug) return;
    const scope = target.closest('.artboard') || document;
    const boards = scope.querySelectorAll('[data-artboard]');
    if (!Array.from(boards).some((node) => node.getAttribute('data-artboard') === slug)) return;
    boards.forEach((node) => { node.hidden = node.getAttribute('data-artboard') !== slug; });
  });
})();
</script>`

func (m *Manager) exportDesign(ctx context.Context, req ExportRequest, outputPath string) error {
	switch req.Format {
	case "html", "figma-html":
		return m.exportDesignHTML(ctx, req, outputPath, req.Format == "figma-html")
	case "png", "pdf":
		return m.exportBrowser(ctx, req, outputPath)
	case "zip":
		return zipDirectory(ctx, req.RootDir, outputPath)
	default:
		return fmt.Errorf("export: design does not support format %q", req.Format)
	}
}

func (m *Manager) exportDesignHTML(ctx context.Context, req ExportRequest, outputPath string, figma bool) error {
	projectDir := filepath.Join(req.RootDir, "project")
	if info, err := os.Stat(projectDir); err != nil || !info.IsDir() {
		return fmt.Errorf("export: design project directory not found: %s", projectDir)
	}
	boards, err := loadArtboards(projectDir)
	if err != nil {
		return err
	}
	if len(boards) == 0 {
		return fmt.Errorf("export: no artboards found in %s", filepath.Join(projectDir, "canvas.json"))
	}

	var b strings.Builder
	b.WriteString("<!doctype html>\n<html lang=\"en\"><head><meta charset=\"utf-8\">")
	b.WriteString("<meta name=\"viewport\" content=\"width=device-width,initial-scale=1\">")
	title := "Design export"
	if canvas, err := loadCanvasDocument(filepath.Join(projectDir, "canvas.json")); err == nil {
		if canvas.Title != "" {
			title = canvas.Title
		} else if canvas.Name != "" {
			title = canvas.Name
		}
	}
	b.WriteString("<title>" + escapeHTML(title) + "</title>")
	b.WriteString(`<style>
:root{color-scheme:light}*{box-sizing:border-box}html,body{margin:0;padding:0;background:#e9edf2;color:#172033;font-family:Inter,ui-sans-serif,system-ui,-apple-system,"Segoe UI",sans-serif}.export-canvas{display:flex;flex-flow:row nowrap;align-items:flex-start;gap:32px;padding:32px;width:max-content;min-width:100%;min-height:100vh}.artboard{position:relative;flex:0 0 auto;overflow:hidden;background:#fff;box-shadow:0 8px 30px rgba(15,23,42,.14);border-radius:2px}.artboard[data-figma-label]:before{content:attr(data-figma-label);position:absolute;left:0;top:-24px;font:600 11px/1.4 ui-monospace,SFMono-Regular,Menlo,monospace;color:#64748b;white-space:nowrap}.artboard>*{box-sizing:border-box}[hidden]{display:none!important}
</style>`)
	if figma {
		b.WriteString(`<style>.export-canvas{padding-top:56px}.artboard{margin-top:24px}</style>`)
	}
	if tokens := designTokensCSS(req.RootDir, projectDir); tokens != "" {
		b.WriteString("<style data-studio-tokens>" + protectStyleText(tokens) + "</style>")
	}
	b.WriteString("</head><body><main class=\"export-canvas\">")
	for _, board := range boards {
		if err := ctx.Err(); err != nil {
			return err
		}
		width := board.Width
		if width <= 0 {
			width = 1280
		}
		height := board.Height
		if height <= 0 {
			height = 720
		}
		name := board.Name
		if name == "" {
			name = board.ID
		}
		if name == "" {
			name = "Artboard"
		}
		fmt.Fprintf(&b, "<section class=\"artboard\" data-artboard-id=\"%s\" data-figma-label=\"%s\" style=\"width:%gpx;height:%gpx\">", escapeHTML(board.ID), escapeHTML(name), width, height)
		if board.Styles != "" {
			b.WriteString("<style>" + protectStyleText(board.Styles) + "</style>")
		}
		content := board.Content
		if figma {
			content = removeHTMLTag(content, "script")
		}
		b.WriteString(content)
		b.WriteString("</section>")
	}
	b.WriteString("</main>")
	if !figma {
		b.WriteString(designGotoScript)
	}
	b.WriteString("</body></html>")
	return writeAtomic(outputPath, []byte(b.String()), 0o644)
}

func loadCanvasDocument(path string) (*canvasDocument, error) {
	var doc canvasDocument
	if err := readJSON(path, &doc); err != nil {
		return nil, fmt.Errorf("export: read canvas.json: %w", err)
	}
	return &doc, nil
}

func loadArtboards(projectDir string) ([]resolvedArtboard, error) {
	canvas, err := loadCanvasDocument(filepath.Join(projectDir, "canvas.json"))
	if err != nil {
		return nil, err
	}
	root := filepath.Dir(projectDir)
	boards := make([]resolvedArtboard, 0, len(canvas.Artboards))
	for index, source := range canvas.Artboards {
		board := resolvedArtboard{
			ID:     source.ID,
			Name:   firstNonEmpty(source.Name, source.Title, source.Slug, fmt.Sprintf("Artboard %d", index+1)),
			Width:  source.Width,
			Height: source.Height,
		}
		htmlData, sourceDir, err := artboardHTML(root, projectDir, source)
		if err != nil {
			return nil, fmt.Errorf("export: artboard %s: %w", board.Name, err)
		}
		doc, _ := dc.Parse(string(htmlData))
		mergedProps := make(map[string]any, len(source.Props))
		if doc != nil {
			for key, value := range doc.Props {
				mergedProps[key] = value
			}
		}
		for key, value := range source.Props {
			mergedProps[key] = value
		}
		htmlData = applyTemplateProps(htmlData, mergedProps)
		styles, fragment, err := extractFragmentHTML(root, sourceDir, htmlData)
		if err != nil {
			return nil, fmt.Errorf("export: artboard %s: %w", board.Name, err)
		}
		fragment = removeHTMLTag(fragment, "iframe")
		board.Styles = joinCSS(styles, rawString(source.Styles), source.CSS)
		board.Content = fragment
		boards = append(boards, board)
	}
	return boards, nil
}

func artboardHTML(root, projectDir string, board canvasBoard) ([]byte, string, error) {
	fileName := firstNonEmpty(board.HTMLFile, board.HTMLPath, board.File, board.Path, board.Src, board.Source, board.Component, board.ComponentFile, board.ComponentPath)
	if fileName != "" {
		path, err := safeJoin(root, fileName)
		if err != nil {
			return nil, "", err
		}
		if _, err := os.Stat(path); err != nil {
			// Component paths are commonly relative to project/ rather than the
			// artifact root.
			if !filepath.IsAbs(fileName) {
				path, err = safeJoin(root, filepath.Join("project", fileName))
			}
			if err != nil {
				return nil, "", err
			}
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return nil, "", fmt.Errorf("read %s: %w", fileName, err)
		}
		return data, filepath.Dir(path), nil
	}
	if len(board.HTML) > 0 && string(board.HTML) != "null" {
		if data, ok := rawBytes(board.HTML); ok {
			return data, projectDir, nil
		}
		if text := rawString(board.HTML); text != "" {
			return []byte(text), projectDir, nil
		}
		return nil, "", fmt.Errorf("artboard html must be a string or byte-like JSON value")
	}
	return nil, "", fmt.Errorf("artboard has no HTML source")
}

func rawString(raw json.RawMessage) string {
	if len(raw) == 0 || string(raw) == "null" {
		return ""
	}
	var value string
	if json.Unmarshal(raw, &value) == nil {
		return value
	}
	return ""
}

func rawBytes(raw json.RawMessage) ([]byte, bool) {
	var value []byte
	if err := json.Unmarshal(raw, &value); err == nil {
		return value, true
	}
	return nil, false
}

func joinCSS(parts ...string) string {
	var out []string
	for _, part := range parts {
		if strings.TrimSpace(part) != "" {
			out = append(out, strings.TrimSpace(part))
		}
	}
	return strings.Join(out, "\n")
}

var templateExprPattern = regexp.MustCompile(`\{\{\s*([^{}]+?)\s*\}\}`)

func applyTemplateProps(data []byte, props map[string]any) []byte {
	if len(props) == 0 {
		return data
	}
	return []byte(templateExprPattern.ReplaceAllStringFunc(string(data), func(match string) string {
		parts := templateExprPattern.FindStringSubmatch(match)
		if len(parts) != 2 {
			return match
		}
		expr := strings.TrimSpace(parts[1])
		var current any = props
		for _, segment := range strings.Split(expr, ".") {
			object, ok := current.(map[string]any)
			if !ok {
				return match
			}
			current, ok = object[segment]
			if !ok {
				return match
			}
		}
		switch value := current.(type) {
		case string:
			return value
		case nil:
			return ""
		default:
			encoded, _ := json.Marshal(value)
			return string(encoded)
		}
	}))
}

func removeHTMLTag(fragment, tag string) string {
	doc, err := xhtml.Parse(strings.NewReader(fragment))
	if err != nil {
		return fragment
	}
	var remove func(*xhtml.Node)
	remove = func(parent *xhtml.Node) {
		for child := parent.FirstChild; child != nil; {
			next := child.NextSibling
			if child.Type == xhtml.ElementNode && strings.EqualFold(child.Data, tag) {
				parent.RemoveChild(child)
			} else {
				remove(child)
			}
			child = next
		}
	}
	remove(doc)
	body := findFirstElement(doc, "body")
	if body == nil {
		body = doc
		out, _ := renderChildren(body)
		return out
	}
	out, _ := renderChildren(body)
	return out
}

func designTokensCSS(root, projectDir string) string {
	path := firstExisting(
		filepath.Join(projectDir, "design-system", "tokens.css"),
		filepath.Join(projectDir, "tokens.css"),
		filepath.Join(projectDir, "styles", "tokens.css"),
		filepath.Join(root, "tokens.css"),
	)
	if path == "" {
		return ""
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	css, err := inlineCSS(root, filepath.Dir(path), string(data))
	if err != nil {
		return string(data)
	}
	return css
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return strings.TrimSpace(value)
		}
	}
	return ""
}

// exportBrowserPage writes page to a private temporary file and renders it
// with the browser, for artifact types whose stored form is not a web page.
func (m *Manager) exportBrowserPage(ctx context.Context, req ExportRequest, name string, page []byte, outputPath string) error {
	dir, err := os.MkdirTemp("", "studio-render-*")
	if err != nil {
		return fmt.Errorf("export: create render directory: %w", err)
	}
	defer func() { _ = os.RemoveAll(dir) }()
	pagePath := filepath.Join(dir, name)
	if err := os.WriteFile(pagePath, page, 0o600); err != nil {
		return fmt.Errorf("export: write render page: %w", err)
	}
	req.TargetURL = fileURL(pagePath)
	req.BrowserURL, req.URL = "", ""
	return m.exportBrowser(ctx, req, outputPath)
}

// cspMeta is a <meta> Content-Security-Policy for a page exportBrowserPage
// renders. Those pages load from a local file, so each must carry a policy
// that keeps the page from loading anything else from the filesystem.
func cspMeta(policy string) string {
	return "<meta http-equiv=\"Content-Security-Policy\" content=\"" + escapeHTML(policy) + "\">"
}

// fileURL returns the file:// URL of path.
func fileURL(path string) string {
	abs, err := filepath.Abs(path)
	if err != nil {
		abs = path
	}
	slashed := filepath.ToSlash(abs)
	if !strings.HasPrefix(slashed, "/") {
		slashed = "/" + slashed
	}
	return (&url.URL{Scheme: "file", Path: slashed}).String()
}

func (m *Manager) exportBrowser(ctx context.Context, req ExportRequest, outputPath string) error {
	renderer, err := m.browser()
	if err != nil {
		return err
	}
	target := req.targetURL()
	if strings.TrimSpace(target) == "" {
		return fmt.Errorf("export: %s export requires a target URL", req.Format)
	}
	var data []byte
	switch req.Format {
	case "png":
		width, height := req.Width, req.Height
		if width <= 0 {
			width = 1280
		}
		if height <= 0 {
			height = 720
		}
		data, err = renderer.Snapshot(ctx, target, width, height, req.Theme)
	case "pdf":
		data, err = renderer.PrintPDF(ctx, target, req.Landscape)
	default:
		return fmt.Errorf("export: unsupported browser format %q", req.Format)
	}
	if err != nil {
		return fmt.Errorf("export: browser %s: %w", req.Format, err)
	}
	if len(data) == 0 {
		return fmt.Errorf("export: browser returned empty %s output", req.Format)
	}
	return writeAtomic(outputPath, data, 0o644)
}
