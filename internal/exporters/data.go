package exporters

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	xhtml "golang.org/x/net/html"
)

type dashboardExport struct {
	Metadata map[string]any `json:"metadata,omitempty"`
	Datasets map[string]any `json:"datasets"`
	Title    string         `json:"title,omitempty"`
}

func (m *Manager) exportData(ctx context.Context, req ExportRequest, outputPath string) error {
	switch req.Format {
	case "json":
		data, err := loadDashboardData(req.RootDir)
		if err != nil {
			return err
		}
		return writeJSON(outputPath, data)
	case "html":
		return exportDashboardHTML(req.RootDir, outputPath)
	case "pdf":
		return m.exportBrowser(ctx, req, outputPath)
	case "zip":
		return zipDirectory(ctx, req.RootDir, outputPath)
	default:
		return fmt.Errorf("export: data does not support format %q", req.Format)
	}
}

func loadDashboardData(root string) (*dashboardExport, error) {
	metadata := map[string]any{}
	_ = readJSON(filepath.Join(root, "db", "dash", "meta.json"), &metadata)
	dir := filepath.Join(root, "db", "dash", "datasets")
	files, err := sortedFiles(dir, "*.json")
	if err != nil {
		return nil, err
	}
	if len(files) == 0 {
		return nil, fmt.Errorf("export: no dashboard datasets found in %s", dir)
	}
	datasets := make(map[string]any, len(files))
	for _, file := range files {
		data, err := os.ReadFile(file)
		if err != nil {
			return nil, err
		}
		var value any
		if err := json.Unmarshal(data, &value); err != nil {
			return nil, fmt.Errorf("export: parse dataset %s: %w", file, err)
		}
		name := strings.TrimSuffix(filepath.Base(file), filepath.Ext(file))
		if object, ok := value.(map[string]any); ok {
			if explicit, ok := object["name"].(string); ok && strings.TrimSpace(explicit) != "" {
				name = explicit
			}
		}
		datasets[name] = value
	}
	title, _ := metadata["title"].(string)
	if title == "" {
		title, _ = metadata["name"].(string)
	}
	return &dashboardExport{Metadata: metadata, Datasets: datasets, Title: title}, nil
}

func exportDashboardHTML(root, outputPath string) error {
	data, err := loadDashboardData(root)
	if err != nil {
		return err
	}
	source := firstExisting(
		filepath.Join(root, "project", "dashboard.html"),
		filepath.Join(root, "project", "dashboard.dc.html"),
		filepath.Join(root, "project", "index.html"),
	)
	var page []byte
	if source != "" {
		input, err := os.ReadFile(source)
		if err != nil {
			return err
		}
		page, err = inlineStandaloneHTML(root, filepath.Dir(source), input)
		if err != nil {
			return err
		}
	} else {
		page = []byte(generateDashboardHTML(data))
	}
	page, err = injectDashboardJSON(page, data)
	if err != nil {
		return err
	}
	return writeAtomic(outputPath, page, 0o644)
}

func injectDashboardJSON(page []byte, data *dashboardExport) ([]byte, error) {
	doc, err := xhtml.Parse(bytes.NewReader(page))
	if err != nil {
		return nil, err
	}
	payload := scriptJSON(data.Datasets)
	script := &xhtml.Node{Type: xhtml.ElementNode, Data: "script", Attr: []xhtml.Attribute{{Key: "id", Val: "studio-datasets"}, {Key: "type", Val: "application/json"}}}
	script.AppendChild(&xhtml.Node{Type: xhtml.TextNode, Data: payload})
	bridge := &xhtml.Node{Type: xhtml.ElementNode, Data: "script"}
	bridge.AppendChild(&xhtml.Node{Type: xhtml.TextNode, Data: `window.__STUDIO_DATASETS__=JSON.parse(document.getElementById('studio-datasets').textContent);`})
	body := findFirstElement(doc, "body")
	if body == nil {
		body = doc
	}
	body.AppendChild(script)
	body.AppendChild(bridge)
	var out bytes.Buffer
	if err := xhtml.Render(&out, doc); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

func generateDashboardHTML(data *dashboardExport) string {
	title := firstNonEmpty(data.Title, "Dashboard")
	names := make([]string, 0, len(data.Datasets))
	for name := range data.Datasets {
		names = append(names, name)
	}
	sort.Strings(names)
	var b strings.Builder
	b.WriteString("<!doctype html><html lang=\"en\"><head><meta charset=\"utf-8\"><meta name=\"viewport\" content=\"width=device-width,initial-scale=1\"><title>" + escapeHTML(title) + "</title><style>" + dashboardCSS + "</style></head><body><main class=\"dashboard\"><header><p class=\"eyebrow\">DATA</p><h1>" + escapeHTML(title) + "</h1></header>")
	for _, name := range names {
		fmt.Fprintf(&b, "<section class=\"panel\" data-dataset=\"%s\"><h2>%s</h2>", escapeHTML(name), escapeHTML(name))
		b.WriteString(datasetTable(data.Datasets[name]))
		b.WriteString("</section>")
	}
	b.WriteString("</main></body></html>")
	return b.String()
}

const dashboardCSS = `
:root{color-scheme:light}*{box-sizing:border-box}body{margin:0;background:#f6f8fb;color:#172033;font:14px/1.55 Inter,ui-sans-serif,system-ui,-apple-system,"Segoe UI",sans-serif}.dashboard{max-width:1200px;margin:0 auto;padding:40px 28px 64px}header{margin-bottom:28px}h1{font-size:30px;line-height:1.2;margin:4px 0 0;letter-spacing:-.02em}.eyebrow{margin:0;color:#2563eb;font:700 11px/1.2 ui-monospace,SFMono-Regular,Menlo,monospace;letter-spacing:.14em}.panel{background:#fff;border:1px solid #e2e8f0;border-radius:12px;padding:22px 24px;margin:18px 0;box-shadow:0 4px 18px rgba(15,23,42,.04);overflow:auto}.panel h2{font-size:17px;margin:0 0 16px}table{width:100%;border-collapse:collapse;white-space:nowrap}th,td{padding:10px 12px;border-bottom:1px solid #eef2f7;text-align:left;vertical-align:top}th{position:sticky;top:0;background:#f8fafc;color:#475569;font-size:12px;text-transform:uppercase;letter-spacing:.04em}tbody tr:hover{background:#f8fbff}.empty{color:#64748b}.scroll{max-height:480px;overflow:auto}@media(max-width:640px){.dashboard{padding:24px 14px}.panel{padding:18px 14px}}
`

func datasetTable(value any) string {
	array, ok := value.([]any)
	if !ok {
		if object, isObject := value.(map[string]any); isObject {
			if nested, nestedOK := object["data"].([]any); nestedOK {
				array, ok = nested, true
			} else if rows, rowsOK := object["rows"].([]any); rowsOK {
				array, ok = rows, true
			}
		}
	}
	if !ok || len(array) == 0 {
		encoded, _ := json.MarshalIndent(value, "", "  ")
		return "<pre class=\"empty\">" + escapeHTML(string(encoded)) + "</pre>"
	}
	columns := []string{}
	if first, ok := array[0].(map[string]any); ok {
		for key := range first {
			columns = append(columns, key)
		}
		sort.Strings(columns)
	} else {
		columns = []string{"Value"}
	}
	var b strings.Builder
	b.WriteString("<div class=\"scroll\"><table><thead><tr>")
	for _, column := range columns {
		b.WriteString("<th>" + escapeHTML(column) + "</th>")
	}
	b.WriteString("</tr></thead><tbody>")
	limit := len(array)
	if limit > 250 {
		limit = 250
	}
	for _, rawRow := range array[:limit] {
		b.WriteString("<tr>")
		for _, column := range columns {
			var cell any
			if object, ok := rawRow.(map[string]any); ok {
				cell = object[column]
			} else if column == "Value" {
				cell = rawRow
			}
			b.WriteString("<td>" + escapeHTML(stringValue(cell)) + "</td>")
		}
		b.WriteString("</tr>")
	}
	b.WriteString("</tbody></table></div>")
	if len(array) > limit {
		fmt.Fprintf(&b, "<p class=\"empty\">Showing %d of %d rows.</p>", limit, len(array))
	}
	return b.String()
}
