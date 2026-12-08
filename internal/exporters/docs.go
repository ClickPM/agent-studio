package exporters

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/extension"
	goldmarkhtml "github.com/yuin/goldmark/renderer/html"
)

type docDocument struct {
	Title   string          `json:"title"`
	Name    string          `json:"name"`
	Tabs    []docTab        `json:"tabs"`
	Content json.RawMessage `json:"content"`
}

type docTab struct {
	ID      string          `json:"id"`
	Title   string          `json:"title"`
	Name    string          `json:"name"`
	File    string          `json:"file"`
	Path    string          `json:"path"`
	Content json.RawMessage `json:"content"`
}

type resolvedDocTab struct {
	ID      string
	Title   string
	Content json.RawMessage
}

type tiptapNode struct {
	Type    string                     `json:"type"`
	Attrs   map[string]json.RawMessage `json:"attrs"`
	Content []tiptapNode               `json:"content"`
	Marks   []tiptapMark               `json:"marks"`
	Text    string                     `json:"text"`
}

type tiptapMark struct {
	Type  string                     `json:"type"`
	Attrs map[string]json.RawMessage `json:"attrs"`
}

func (m *Manager) exportDocs(ctx context.Context, req ExportRequest, outputPath string) error {
	switch req.Format {
	case "md", "html", "docx", "pdf":
		tabs, title, err := loadDocTabs(req.RootDir)
		if err != nil {
			return err
		}
		markdown := docsToMarkdown(title, tabs)
		switch req.Format {
		case "md":
			return writeAtomic(outputPath, []byte(markdown), 0o644)
		case "html":
			return docsMarkdownToHTML(markdown, title, outputPath)
		case "docx":
			return buildDOCX(outputPath, markdown)
		case "pdf":
			return m.exportDocsPDF(ctx, req, markdown, title, outputPath)
		}
	case "zip":
		return zipDirectory(ctx, req.RootDir, outputPath)
	default:
		return fmt.Errorf("export: docs does not support format %q", req.Format)
	}
	return nil
}

func loadDocTabs(root string) ([]resolvedDocTab, string, error) {
	docDir := filepath.Join(root, "doc")
	var document docDocument
	if err := readJSON(filepath.Join(docDir, "doc.json"), &document); err != nil {
		return nil, "", fmt.Errorf("export: read doc.json: %w", err)
	}
	title := firstNonEmpty(document.Title, document.Name, "Document")
	resolved := make([]resolvedDocTab, 0, len(document.Tabs)+1)
	seen := map[string]bool{}
	for index, tab := range document.Tabs {
		content := tab.Content
		fileName := firstNonEmpty(tab.File, tab.Path)
		if len(content) == 0 && fileName != "" {
			path, err := resolveDocFile(root, docDir, fileName)
			if err != nil {
				return nil, "", err
			}
			content, err = readTiptapContent(path)
			if err != nil {
				return nil, "", err
			}
			seen[filepath.Clean(path)] = true
		}
		if len(content) == 0 {
			continue
		}
		id := firstNonEmpty(tab.ID, fmt.Sprintf("tab-%d", index+1))
		resolved = append(resolved, resolvedDocTab{ID: id, Title: firstNonEmpty(tab.Title, tab.Name, id), Content: content})
	}
	if len(document.Tabs) == 0 && len(document.Content) > 0 {
		resolved = append(resolved, resolvedDocTab{ID: "main", Title: title, Content: document.Content})
	}

	files, err := sortedFiles(filepath.Join(docDir, "tabs"), "*.json")
	if err != nil {
		return nil, "", err
	}
	for _, file := range files {
		abs, _ := filepath.Abs(file)
		if seen[abs] {
			continue
		}
		var tab docTab
		if err := readJSON(file, &tab); err == nil && len(tab.Content) > 0 {
			resolved = append(resolved, resolvedDocTab{ID: firstNonEmpty(tab.ID, strings.TrimSuffix(filepath.Base(file), ".json")), Title: firstNonEmpty(tab.Title, tab.Name, strings.TrimSuffix(filepath.Base(file), ".json")), Content: tab.Content})
			continue
		}
		content, err := readTiptapContent(file)
		if err != nil {
			return nil, "", err
		}
		resolved = append(resolved, resolvedDocTab{ID: strings.TrimSuffix(filepath.Base(file), ".json"), Title: strings.TrimSuffix(filepath.Base(file), ".json"), Content: content})
	}
	if len(resolved) == 0 {
		return nil, "", fmt.Errorf("export: document contains no tabs")
	}
	return resolved, title, nil
}

func resolveDocFile(root, docDir, fileName string) (string, error) {
	path, err := safeJoin(root, fileName)
	if err == nil {
		if _, statErr := os.Stat(path); statErr == nil {
			return path, nil
		}
	}
	return safeJoin(root, filepath.Join("doc", fileName))
}

func readTiptapContent(path string) (json.RawMessage, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var envelope struct {
		Title    string          `json:"title"`
		Name     string          `json:"name"`
		Content  json.RawMessage `json:"content"`
		Document json.RawMessage `json:"document"`
		Doc      json.RawMessage `json:"doc"`
	}
	if json.Unmarshal(data, &envelope) == nil {
		for _, content := range []json.RawMessage{envelope.Content, envelope.Document, envelope.Doc} {
			if len(content) > 0 && string(content) != "null" {
				return content, nil
			}
		}
	}
	return json.RawMessage(data), nil
}

func docsToMarkdown(title string, tabs []resolvedDocTab) string {
	var b strings.Builder
	if title != "" {
		fmt.Fprintf(&b, "# %s\n\n", title)
	}
	for index, tab := range tabs {
		if len(tabs) > 1 || !strings.EqualFold(strings.TrimSpace(tab.Title), strings.TrimSpace(title)) {
			fmt.Fprintf(&b, "## %s\n\n", tab.Title)
		}
		var node tiptapNode
		if err := json.Unmarshal(tab.Content, &node); err != nil {
			fmt.Fprintf(&b, "%s\n\n", strings.TrimSpace(string(tab.Content)))
			continue
		}
		b.WriteString(renderTiptapMarkdown(node))
		if index < len(tabs)-1 {
			b.WriteString("\n---\n\n")
		}
	}
	return strings.TrimSpace(b.String()) + "\n"
}

func renderTiptapMarkdown(node tiptapNode) string {
	switch node.Type {
	case "doc":
		return renderTiptapChildren(node.Content)
	case "text":
		return renderTiptapInline(node)
	case "paragraph":
		return strings.TrimSpace(renderTiptapChildren(node.Content)) + "\n\n"
	case "heading":
		level := attrInt(node.Attrs, "level", 1)
		if level < 1 {
			level = 1
		}
		if level > 6 {
			level = 6
		}
		return strings.Repeat("#", level) + " " + strings.TrimSpace(renderTiptapChildren(node.Content)) + "\n\n"
	case "bulletList":
		return renderTiptapList(node, false)
	case "orderedList":
		return renderTiptapList(node, true)
	case "listItem":
		return renderTiptapChildren(node.Content)
	case "blockquote":
		content := strings.TrimSpace(renderTiptapChildren(node.Content))
		lines := strings.Split(content, "\n")
		for index := range lines {
			lines[index] = "> " + lines[index]
		}
		return strings.Join(lines, "\n") + "\n\n"
	case "codeBlock":
		language := attrString(node.Attrs, "language")
		return "```" + language + "\n" + tiptapRawText(node) + "\n```\n\n"
	case "hardBreak":
		return "  \n"
	case "horizontalRule":
		return "---\n\n"
	case "table":
		return renderTiptapTable(node)
	case "image":
		src := attrString(node.Attrs, "src")
		alt := attrString(node.Attrs, "alt")
		if src != "" {
			return "![" + escapeMarkdownLabel(alt) + "](" + src + ")\n\n"
		}
	}
	if node.Text != "" {
		return renderTiptapInline(node)
	}
	return renderTiptapChildren(node.Content)
}

func renderTiptapChildren(nodes []tiptapNode) string {
	var b strings.Builder
	for _, node := range nodes {
		b.WriteString(renderTiptapMarkdown(node))
	}
	return b.String()
}

func renderTiptapInline(node tiptapNode) string {
	text := node.Text
	if node.Type == "hardBreak" {
		return "  \n"
	}
	text = strings.ReplaceAll(text, "\\", "\\\\")
	text = strings.ReplaceAll(text, "*", "\\*")
	text = strings.ReplaceAll(text, "_", "\\_")
	text = strings.ReplaceAll(text, "[", "\\[")
	text = strings.ReplaceAll(text, "]", "\\]")
	for _, mark := range node.Marks {
		switch mark.Type {
		case "bold", "strong":
			text = "**" + text + "**"
		case "italic", "em":
			text = "*" + text + "*"
		case "strike", "s":
			text = "~~" + text + "~~"
		case "code":
			text = "`" + text + "`"
		case "link":
			href := attrString(mark.Attrs, "href")
			if href != "" {
				text = "[" + text + "](" + href + ")"
			}
		}
	}
	return text
}

func renderTiptapList(node tiptapNode, ordered bool) string {
	start := 1
	if ordered {
		start = attrInt(node.Attrs, "start", 1)
	}
	var b strings.Builder
	index := 0
	for _, item := range node.Content {
		if item.Type != "listItem" {
			continue
		}
		index++
		content := strings.TrimSpace(renderTiptapChildren(item.Content))
		lines := strings.Split(content, "\n")
		prefix := "- "
		if ordered {
			prefix = fmt.Sprintf("%d. ", start+index-1)
		}
		b.WriteString(prefix + lines[0] + "\n")
		for _, line := range lines[1:] {
			if strings.TrimSpace(line) == "" {
				continue
			}
			b.WriteString("  " + line + "\n")
		}
	}
	b.WriteByte('\n')
	return b.String()
}

func renderTiptapTable(node tiptapNode) string {
	var rows [][]string
	for _, row := range node.Content {
		if row.Type != "tableRow" {
			continue
		}
		cells := []string{}
		for _, cell := range row.Content {
			if cell.Type != "tableCell" && cell.Type != "tableHeader" {
				continue
			}
			cells = append(cells, strings.Join(strings.Fields(renderTiptapChildren(cell.Content)), " "))
		}
		if len(cells) > 0 {
			rows = append(rows, cells)
		}
	}
	if len(rows) == 0 {
		return ""
	}
	columns := len(rows[0])
	var b strings.Builder
	b.WriteString("| " + strings.Join(rows[0], " | ") + " |\n")
	b.WriteString("|" + strings.Repeat("---|", columns) + "\n")
	for _, row := range rows[1:] {
		for len(row) < columns {
			row = append(row, "")
		}
		b.WriteString("| " + strings.Join(row, " | ") + " |\n")
	}
	b.WriteByte('\n')
	return b.String()
}

func tiptapRawText(node tiptapNode) string {
	if node.Text != "" {
		return node.Text
	}
	var b strings.Builder
	for _, child := range node.Content {
		b.WriteString(tiptapRawText(child))
	}
	return b.String()
}

func attrString(attrs map[string]json.RawMessage, key string) string {
	raw, ok := attrs[key]
	if !ok {
		return ""
	}
	var value string
	if json.Unmarshal(raw, &value) == nil {
		return value
	}
	return ""
}

func attrInt(attrs map[string]json.RawMessage, key string, fallback int) int {
	raw, ok := attrs[key]
	if !ok {
		return fallback
	}
	var value int
	if json.Unmarshal(raw, &value) == nil {
		return value
	}
	return fallback
}

func escapeMarkdownLabel(value string) string {
	return strings.ReplaceAll(strings.ReplaceAll(value, "[", "\\["), "]", "\\]")
}

func docsMarkdownToHTML(markdown, title, outputPath string) error {
	page, err := renderDocsHTML(markdown, title, "")
	if err != nil {
		return err
	}
	return writeAtomic(outputPath, page, 0o644)
}

// renderDocsHTML renders the document markdown as a standalone styled page;
// headExtra is inserted first in <head>.
func renderDocsHTML(markdown, title, headExtra string) ([]byte, error) {
	var rendered bytes.Buffer
	md := goldmark.New(goldmark.WithExtensions(extension.GFM), goldmark.WithRendererOptions(goldmarkhtml.WithUnsafe()))
	if err := md.Convert([]byte(markdown), &rendered); err != nil {
		return nil, fmt.Errorf("export: render document HTML: %w", err)
	}
	page := "<!doctype html><html lang=\"en\"><head>" + headExtra + "<meta charset=\"utf-8\"><meta name=\"viewport\" content=\"width=device-width,initial-scale=1\"><title>" + escapeHTML(title) + "</title><style>" + documentCSS + "</style></head><body><article class=\"document\">" + rendered.String() + "</article></body></html>"
	return []byte(page), nil
}

// docsRenderCSP locks down the printed document page. Documents may carry raw
// HTML and the page is loaded from a local file, so scripts, frames, objects
// and every file: load are refused; images inside the artifact are inlined
// as data: URIs beforehand and remote images still load.
const docsRenderCSP = "default-src 'none'; img-src data: http: https:; style-src 'unsafe-inline'; font-src data:; base-uri 'none'; form-action 'none'"

// exportDocsPDF prints the rendered document. Docs are stored as JSON with no
// HTML entry point in the artifact, so the browser is pointed at a page
// rendered from that JSON rather than at the artifact's content URL.
func (m *Manager) exportDocsPDF(ctx context.Context, req ExportRequest, markdown, title, outputPath string) error {
	page, err := renderDocsHTML(markdown, title, cspMeta(docsRenderCSP))
	if err != nil {
		return err
	}
	// Inline images and other assets that live inside the artifact; refs
	// outside the artifact root are left as they are and blocked by the CSP.
	page, err = inlineStandaloneHTML(req.RootDir, req.RootDir, page)
	if err != nil {
		return fmt.Errorf("export: inline document assets: %w", err)
	}
	return m.exportBrowserPage(ctx, req, "document.html", page, outputPath)
}

const documentCSS = `
:root{color-scheme:light}*{box-sizing:border-box}body{margin:0;background:#f8fafc;color:#172033;font:16px/1.7 Inter,ui-sans-serif,system-ui,-apple-system,"Segoe UI",sans-serif}.document{max-width:860px;margin:40px auto;padding:56px 64px;background:#fff;box-shadow:0 8px 32px rgba(15,23,42,.08);border-radius:8px}h1,h2,h3,h4{line-height:1.25;margin:1.8em 0 .7em}h1{margin-top:0;font-size:2.2rem}h2{font-size:1.55rem}h3{font-size:1.25rem}p{margin:.8em 0}a{color:#2563eb}pre{background:#0f172a;color:#e2e8f0;padding:16px 18px;border-radius:8px;overflow:auto}code{font-family:ui-monospace,SFMono-Regular,Menlo,monospace;font-size:.9em}:not(pre)>code{background:#f1f5f9;padding:.15em .35em;border-radius:4px}blockquote{margin:1em 0;padding:.2em 1em;border-left:4px solid #93c5fd;color:#475569;background:#f8fbff}table{border-collapse:collapse;width:100%;margin:1.2em 0}th,td{border:1px solid #cbd5e1;padding:.55em .7em;text-align:left;vertical-align:top}th{background:#f1f5f9}img{max-width:100%;height:auto}hr{border:0;border-top:1px solid #e2e8f0;margin:2em 0}@media(max-width:700px){.document{margin:0;padding:28px 20px;border-radius:0;box-shadow:none}}@media print{body{background:#fff}.document{margin:0;padding:0;max-width:none;box-shadow:none}}
`

type docxBlock struct {
	Kind    string
	Text    string
	Level   int
	Ordered bool
	Number  int
	Rows    [][]string
}

func buildDOCX(outputPath, markdown string) error {
	blocks := parseMarkdownBlocks(markdown)
	parts := map[string][]byte{
		"[Content_Types].xml":          docxContentTypes(),
		"_rels/.rels":                  rootRelationships(true),
		"word/document.xml":            docxDocument(blocks),
		"word/styles.xml":              docxStyles(),
		"word/numbering.xml":           docxNumbering(),
		"word/settings.xml":            docxSettings(),
		"word/fontTable.xml":           docxFontTable(),
		"word/_rels/document.xml.rels": docxDocumentRels(),
		"docProps/core.xml":            coreProperties("Artifact Studio Document"),
		"docProps/app.xml":             appProperties(true, 0),
	}
	return writeOOXML(outputPath, parts)
}

func parseMarkdownBlocks(markdown string) []docxBlock {
	lines := strings.Split(strings.ReplaceAll(markdown, "\r\n", "\n"), "\n")
	blocks := []docxBlock{}
	for index := 0; index < len(lines); {
		line := strings.TrimSpace(lines[index])
		if line == "" {
			index++
			continue
		}
		if strings.HasPrefix(line, "```") {
			language := strings.TrimSpace(strings.TrimPrefix(line, "```"))
			index++
			var code []string
			for index < len(lines) && !strings.HasPrefix(strings.TrimSpace(lines[index]), "```") {
				code = append(code, lines[index])
				index++
			}
			if index < len(lines) {
				index++
			}
			blocks = append(blocks, docxBlock{Kind: "code", Text: strings.Join(code, "\n"), Level: len(language)})
			continue
		}
		if heading := parseMarkdownHeading(line); heading.level > 0 {
			blocks = append(blocks, docxBlock{Kind: "heading", Text: strings.TrimSpace(line[heading.level+1:]), Level: heading.level})
			index++
			continue
		}
		if line == "---" || line == "***" || line == "___" {
			blocks = append(blocks, docxBlock{Kind: "hr"})
			index++
			continue
		}
		if isTableSeparator(lines, index+1) && strings.Contains(line, "|") {
			header := splitTableRow(line)
			rows := [][]string{header}
			index += 2
			for index < len(lines) && strings.Contains(lines[index], "|") && strings.TrimSpace(lines[index]) != "" {
				rows = append(rows, splitTableRow(lines[index]))
				index++
			}
			blocks = append(blocks, docxBlock{Kind: "table", Rows: rows})
			continue
		}
		if item, ok := parseMarkdownListItem(line); ok {
			ordered := item.Ordered
			number := item.Number
			for index < len(lines) {
				item, ok = parseMarkdownListItem(strings.TrimSpace(lines[index]))
				if !ok || item.Ordered != ordered {
					break
				}
				blocks = append(blocks, docxBlock{Kind: "list", Text: item.Text, Ordered: ordered, Number: item.Number})
				if ordered && item.Number == number+1 {
					number = item.Number
				}
				index++
			}
			continue
		}
		if strings.HasPrefix(line, "> ") {
			var quote []string
			for index < len(lines) && strings.HasPrefix(strings.TrimSpace(lines[index]), "> ") {
				quote = append(quote, strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(lines[index]), "> ")))
				index++
			}
			blocks = append(blocks, docxBlock{Kind: "quote", Text: strings.Join(quote, " ")})
			continue
		}
		paragraph := []string{line}
		index++
		for index < len(lines) && strings.TrimSpace(lines[index]) != "" {
			next := strings.TrimSpace(lines[index])
			if strings.HasPrefix(next, "#") || strings.HasPrefix(next, "```") || strings.HasPrefix(next, "> ") || strings.HasPrefix(next, "- ") || strings.HasPrefix(next, "* ") {
				break
			}
			paragraph = append(paragraph, next)
			index++
		}
		blocks = append(blocks, docxBlock{Kind: "paragraph", Text: strings.Join(paragraph, " ")})
	}
	return blocks
}

type markdownHeadingMatch struct{ level int }
type markdownListItem struct {
	Text    string
	Ordered bool
	Number  int
}

func parseMarkdownHeading(line string) markdownHeadingMatch {
	level := 0
	for level < len(line) && line[level] == '#' {
		level++
	}
	if level > 0 && level <= 6 && level < len(line) && (line[level] == ' ' || line[level] == '\t') {
		return markdownHeadingMatch{level: level}
	}
	return markdownHeadingMatch{}
}

func isTableSeparator(lines []string, index int) bool {
	if index < 0 || index >= len(lines) {
		return false
	}
	line := strings.TrimSpace(lines[index])
	if line == "" || !strings.Contains(line, "-") {
		return false
	}
	for _, r := range line {
		if r != '-' && r != ':' && r != '|' && r != ' ' && r != '\t' {
			return false
		}
	}
	return true
}

func splitTableRow(line string) []string {
	line = strings.TrimSpace(line)
	line = strings.TrimPrefix(line, "|")
	line = strings.TrimSuffix(line, "|")
	parts := strings.Split(line, "|")
	for index := range parts {
		parts[index] = strings.TrimSpace(strings.ReplaceAll(parts[index], "\\|", "|"))
	}
	return parts
}

func parseMarkdownListItem(line string) (markdownListItem, bool) {
	if strings.HasPrefix(line, "- ") || strings.HasPrefix(line, "* ") || strings.HasPrefix(line, "+ ") {
		return markdownListItem{Text: strings.TrimSpace(line[2:])}, true
	}
	dot := strings.IndexByte(line, '.')
	if dot > 0 {
		number := 0
		for _, r := range line[:dot] {
			if r < '0' || r > '9' {
				return markdownListItem{}, false
			}
			number = number*10 + int(r-'0')
		}
		if dot+1 < len(line) && line[dot+1] == ' ' {
			return markdownListItem{Text: strings.TrimSpace(line[dot+2:]), Ordered: true, Number: number}, true
		}
	}
	return markdownListItem{}, false
}

func docxDocument(blocks []docxBlock) []byte {
	var b strings.Builder
	b.WriteString(xmlHeader)
	b.WriteString(`<w:document xmlns:w="` + wNS + `" xmlns:r="` + rNS + `"><w:body>`)
	for _, block := range blocks {
		switch block.Kind {
		case "heading":
			level := block.Level
			if level < 1 {
				level = 1
			}
			if level > 6 {
				level = 6
			}
			fmt.Fprintf(&b, `<w:p><w:pPr><w:pStyle w:val="Heading%d"/></w:pPr>`, level)
			writeDocxInline(&b, block.Text)
			b.WriteString(`</w:p>`)
		case "list":
			numID := 1
			if block.Ordered {
				numID = 2
			}
			fmt.Fprintf(&b, `<w:p><w:pPr><w:pStyle w:val="ListParagraph"/><w:numPr><w:ilvl w:val="0"/><w:numId w:val="%d"/></w:numPr></w:pPr>`, numID)
			writeDocxInline(&b, block.Text)
			b.WriteString(`</w:p>`)
		case "code":
			b.WriteString(`<w:p><w:pPr><w:pStyle w:val="Code"/></w:pPr>`)
			for index, line := range strings.Split(block.Text, "\n") {
				if index > 0 {
					b.WriteString(`<w:r><w:br/></w:r>`)
				}
				fmt.Fprintf(&b, `<w:r><w:t xml:space="preserve">%s</w:t></w:r>`, xmlEscape(line))
			}
			b.WriteString(`</w:p>`)
		case "quote":
			b.WriteString(`<w:p><w:pPr><w:pStyle w:val="Quote"/></w:pPr>`)
			writeDocxInline(&b, block.Text)
			b.WriteString(`</w:p>`)
		case "hr":
			b.WriteString(`<w:p><w:pPr><w:pBdr><w:bottom w:val="single" w:sz="6" w:space="1" w:color="CBD5E1"/></w:pBdr></w:pPr></w:p>`)
		case "table":
			writeDocxTable(&b, block.Rows)
		default:
			b.WriteString(`<w:p>`)
			writeDocxInline(&b, block.Text)
			b.WriteString(`</w:p>`)
		}
	}
	b.WriteString(`<w:sectPr><w:pgSz w:w="12240" w:h="15840"/><w:pgMar w:top="1440" w:right="1440" w:bottom="1440" w:left="1440" w:header="720" w:footer="720" w:gutter="0"/></w:sectPr></w:body></w:document>`)
	return xmlBytes(b.String())
}

var docxInlinePattern = regexp.MustCompile("(`[^`]+`|\\*\\*[^*]+\\*\\*|__[^_]+__|\\*[^*]+\\*|_[^_]+_|\\[[^\\]]+\\]\\([^)]+\\))")

func writeDocxInline(b *strings.Builder, text string) {
	matches := docxInlinePattern.FindAllStringIndex(text, -1)
	cursor := 0
	writeRun := func(value string, bold, italic, code bool) {
		if value == "" {
			return
		}
		b.WriteString(`<w:r>`)
		if bold || italic || code {
			b.WriteString(`<w:rPr>`)
			if bold {
				b.WriteString(`<w:b/>`)
			}
			if italic {
				b.WriteString(`<w:i/>`)
			}
			if code {
				b.WriteString(`<w:rFonts w:ascii="Consolas" w:hAnsi="Consolas"/>`)
			}
			b.WriteString(`</w:rPr>`)
		}
		fmt.Fprintf(b, `<w:t xml:space="preserve">%s</w:t>`, xmlEscape(value))
		b.WriteString(`</w:r>`)
	}
	for _, match := range matches {
		writeRun(text[cursor:match[0]], false, false, false)
		token := text[match[0]:match[1]]
		switch {
		case strings.HasPrefix(token, "`"):
			writeRun(strings.Trim(token, "`"), false, false, true)
		case strings.HasPrefix(token, "**") || strings.HasPrefix(token, "__"):
			writeRun(token[2:len(token)-2], true, false, false)
		case strings.HasPrefix(token, "*") || strings.HasPrefix(token, "_"):
			writeRun(token[1:len(token)-1], false, true, false)
		case strings.HasPrefix(token, "["):
			if close := strings.Index(token, "]("); close >= 0 {
				writeRun(token[1:close], false, false, false)
			} else {
				writeRun(token, false, false, false)
			}
		default:
			writeRun(token, false, false, false)
		}
		cursor = match[1]
	}
	writeRun(text[cursor:], false, false, false)
}

func writeDocxTable(b *strings.Builder, rows [][]string) {
	if len(rows) == 0 {
		return
	}
	columns := len(rows[0])
	for _, row := range rows {
		if len(row) > columns {
			columns = len(row)
		}
	}
	width := 9360 / columns
	b.WriteString(`<w:tbl><w:tblPr><w:tblW w:w="0" w:type="auto"/><w:tblBorders><w:top w:val="single" w:sz="4" w:color="CBD5E1"/><w:left w:val="single" w:sz="4" w:color="CBD5E1"/><w:bottom w:val="single" w:sz="4" w:color="CBD5E1"/><w:right w:val="single" w:sz="4" w:color="CBD5E1"/><w:insideH w:val="single" w:sz="4" w:color="CBD5E1"/><w:insideV w:val="single" w:sz="4" w:color="CBD5E1"/></w:tblBorders></w:tblPr><w:tblGrid>`)
	for index := 0; index < columns; index++ {
		fmt.Fprintf(b, `<w:gridCol w:w="%d"/>`, width)
	}
	b.WriteString(`</w:tblGrid>`)
	for rowIndex, row := range rows {
		b.WriteString(`<w:tr>`)
		if rowIndex == 0 {
			b.WriteString(`<w:trPr><w:tblHeader/></w:trPr>`)
		}
		for column := 0; column < columns; column++ {
			value := ""
			if column < len(row) {
				value = row[column]
			}
			b.WriteString(`<w:tc><w:tcPr><w:tcW w:w="` + fmt.Sprint(width) + `" w:type="dxa"/>`)
			if rowIndex == 0 {
				b.WriteString(`<w:shd w:val="clear" w:fill="F1F5F9"/>`)
			}
			b.WriteString(`</w:tcPr><w:p>`)
			if rowIndex == 0 {
				b.WriteString(`<w:pPr><w:pStyle w:val="TableHeader"/></w:pPr>`)
				fmt.Fprintf(b, `<w:r><w:rPr><w:b/></w:rPr><w:t xml:space="preserve">%s</w:t></w:r>`, xmlEscape(value))
			} else {
				writeDocxInline(b, value)
			}
			b.WriteString(`</w:p></w:tc>`)
		}
		b.WriteString(`</w:tr>`)
	}
	b.WriteString(`</w:tbl>`)
}

func docxContentTypes() []byte {
	return xmlBytes(`<Types xmlns="` + ctNS + `"><Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/><Default Extension="xml" ContentType="application/xml"/><Override PartName="/word/document.xml" ContentType="application/vnd.openxmlformats-officedocument.wordprocessingml.document.main+xml"/><Override PartName="/word/styles.xml" ContentType="application/vnd.openxmlformats-officedocument.wordprocessingml.styles+xml"/><Override PartName="/word/numbering.xml" ContentType="application/vnd.openxmlformats-officedocument.wordprocessingml.numbering+xml"/><Override PartName="/word/settings.xml" ContentType="application/vnd.openxmlformats-officedocument.wordprocessingml.settings+xml"/><Override PartName="/word/fontTable.xml" ContentType="application/vnd.openxmlformats-officedocument.wordprocessingml.fontTable+xml"/><Override PartName="/docProps/core.xml" ContentType="application/vnd.openxmlformats-package.core-properties+xml"/><Override PartName="/docProps/app.xml" ContentType="application/vnd.openxmlformats-officedocument.extended-properties+xml"/></Types>`)
}

func docxDocumentRels() []byte {
	return xmlBytes(`<Relationships xmlns="` + relNS + `"><Relationship Id="rId1" Type="` + rNS + `/styles" Target="styles.xml"/><Relationship Id="rId2" Type="` + rNS + `/numbering" Target="numbering.xml"/><Relationship Id="rId3" Type="` + rNS + `/settings" Target="settings.xml"/><Relationship Id="rId4" Type="` + rNS + `/fontTable" Target="fontTable.xml"/></Relationships>`)
}

func docxStyles() []byte {
	return xmlBytes(`<w:styles xmlns:w="` + wNS + `"><w:docDefaults><w:rPrDefault><w:rPr><w:rFonts w:ascii="Aptos" w:hAnsi="Aptos" w:eastAsia="Aptos"/><w:sz w:val="22"/><w:szCs w:val="22"/><w:lang w:val="en-US"/></w:rPr></w:rPrDefault><w:pPrDefault><w:pPr><w:spacing w:after="160" w:line="276" w:lineRule="auto"/></w:pPr></w:pPrDefault></w:docDefaults><w:style w:type="paragraph" w:default="1" w:styleId="Normal"><w:name w:val="Normal"/><w:qFormat/></w:style><w:style w:type="paragraph" w:styleId="Title"><w:name w:val="Title"/><w:basedOn w:val="Normal"/><w:next w:val="Normal"/><w:qFormat/><w:pPr><w:spacing w:before="0" w:after="320"/></w:pPr><w:rPr><w:b/><w:sz w:val="52"/></w:rPr></w:style>` + docxHeadingStyles() + `<w:style w:type="paragraph" w:styleId="ListParagraph"><w:name w:val="List Paragraph"/><w:basedOn w:val="Normal"/><w:pPr><w:spacing w:after="80"/><w:ind w:left="720" w:hanging="360"/></w:pPr></w:style><w:style w:type="paragraph" w:styleId="Quote"><w:name w:val="Quote"/><w:basedOn w:val="Normal"/><w:pPr><w:ind w:left="720" w:right="720"/><w:pBdr><w:left w:val="single" w:sz="18" w:space="8" w:color="93C5FD"/></w:pBdr></w:pPr><w:rPr><w:i/><w:color w:val="475569"/></w:rPr></w:style><w:style w:type="paragraph" w:styleId="Code"><w:name w:val="Code"/><w:basedOn w:val="Normal"/><w:pPr><w:shd w:val="clear" w:fill="F1F5F9"/><w:spacing w:before="120" w:after="120"/></w:pPr><w:rPr><w:rFonts w:ascii="Consolas" w:hAnsi="Consolas"/><w:sz w:val="20"/></w:rPr></w:style><w:style w:type="paragraph" w:styleId="TableHeader"><w:name w:val="Table Header"/><w:basedOn w:val="Normal"/><w:rPr><w:b/></w:rPr></w:style></w:styles>`)
}

func docxHeadingStyles() string {
	var b strings.Builder
	sizes := []int{40, 34, 28, 24, 22, 22}
	for index, size := range sizes {
		fmt.Fprintf(&b, `<w:style w:type="paragraph" w:styleId="Heading%d"><w:name w:val="heading %d"/><w:basedOn w:val="Normal"/><w:next w:val="Normal"/><w:qFormat/><w:pPr><w:keepNext/><w:keepLines/><w:spacing w:before="320" w:after="120"/><w:outlineLvl w:val="%d"/></w:pPr><w:rPr><w:b/><w:color w:val="172033"/><w:sz w:val="%d"/></w:rPr></w:style>`, index+1, index+1, index, size*2)
	}
	return b.String()
}

func docxNumbering() []byte {
	return xmlBytes(`<w:numbering xmlns:w="` + wNS + `"><w:abstractNum w:abstractNumId="0"><w:multiLevelType w:val="hybridMultilevel"/><w:lvl w:ilvl="0"><w:start w:val="1"/><w:numFmt w:val="bullet"/><w:lvlText w:val="•"/><w:lvlJc w:val="left"/><w:pPr><w:ind w:left="720" w:hanging="360"/></w:pPr></w:lvl></w:abstractNum><w:abstractNum w:abstractNumId="1"><w:multiLevelType w:val="hybridMultilevel"/><w:lvl w:ilvl="0"><w:start w:val="1"/><w:numFmt w:val="decimal"/><w:lvlText w:val="%1."/><w:lvlJc w:val="left"/><w:pPr><w:ind w:left="720" w:hanging="360"/></w:pPr></w:lvl></w:abstractNum><w:num w:numId="1"><w:abstractNumId w:val="0"/></w:num><w:num w:numId="2"><w:abstractNumId w:val="1"/></w:num></w:numbering>`)
}

func docxSettings() []byte {
	return xmlBytes(`<w:settings xmlns:w="` + wNS + `"><w:zoom w:percent="100"/><w:defaultTabStop w:val="720"/><w:characterSpacingControl w:val="doNotCompress"/></w:settings>`)
}

func docxFontTable() []byte {
	return xmlBytes(`<w:fonts xmlns:w="` + wNS + `"><w:font w:name="Aptos"><w:family w:val="swiss"/></w:font><w:font w:name="Consolas"><w:family w:val="modern"/></w:font></w:fonts>`)
}
