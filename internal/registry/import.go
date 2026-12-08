package registry

import (
	"bytes"
	"fmt"
	stdhtml "html"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/artifact-studio/studio/internal/types"
	xhtml "golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

var (
	claudeRuntimePattern = regexp.MustCompile(`(?i)claude\.ai|anthropic|claude-artifact|window\.claude`)
	urlLikePattern       = regexp.MustCompile(`(?i)(?:fetch\s*\(|XMLHttpRequest|WebSocket|https?://)`)
	storagePattern       = regexp.MustCompile(`(?i)localStorage|sessionStorage|indexedDB`)
	clipboardPattern     = regexp.MustCompile(`(?i)navigator\.clipboard`)
	downloadPattern      = regexp.MustCompile(`(?i)createObjectURL|download\s*=`)
	cameraPattern        = regexp.MustCompile(`(?i)getUserMedia|video\.srcObject`)
	microphonePattern    = regexp.MustCompile(`(?i)getUserMedia|AudioContext|MediaRecorder`)
	geoPattern           = regexp.MustCompile(`(?i)navigator\.geolocation`)
	scriptPattern        = regexp.MustCompile(`(?is)<script\b|on(?:click|load|change|input|submit)\s*=`)
	canvasPattern        = regexp.MustCompile(`(?i)<canvas\b|getContext\s*\(`)
)

// ImportClaudeHTML imports a saved claude.ai artifact as a custom artifact type.
// Runtime scripts and claude-specific wrapper markup are removed. Agent-only
// notes-for-claude blocks are moved into SKILL.md instead of being shipped to
// the rendered page.
func ImportClaudeHTML(srcPath, customDir, id, name string) error {
	if !customIDPattern.MatchString(id) || isBuiltinID(types.ArtifactTypeID(id)) {
		return fmt.Errorf("registry: custom id %q is invalid or reserved", id)
	}
	if strings.TrimSpace(name) == "" {
		name = id
	}
	source, err := os.ReadFile(srcPath)
	if err != nil {
		return fmt.Errorf("registry: read Claude HTML: %w", err)
	}
	doc, err := xhtml.Parse(bytes.NewReader(source))
	if err != nil {
		return fmt.Errorf("registry: parse Claude HTML: %w", err)
	}
	var notes []string
	collectNotes(doc, &notes)
	cleanClaudeRuntime(doc, doc)

	var rendered bytes.Buffer
	if err := xhtml.Render(&rendered, doc); err != nil {
		return fmt.Errorf("registry: render imported HTML: %w", err)
	}
	page := rendered.String()
	lowerSource := strings.ToLower(page)
	capabilities := inferCapabilities(lowerSource)
	// dom is the baseline capability; richer permissions are inferred from the
	// actual APIs present in the cleaned artifact.
	if !IsAllowedCapability("dom") {
		return fmt.Errorf("registry: internal capability vocabulary is invalid")
	}
	capabilities = appendUnique(capabilities, "dom")

	spec := types.TypeSpec{
		ID: types.ArtifactTypeID(id), Name: name, Description: "Imported Claude HTML artifact",
		Storage: types.StorageFiles, MarkerFile: ".artifact.json", Exports: []string{"html", "zip"},
		Capabilities: capabilities, DefaultWidth: 1440, DefaultHeight: 900,
	}
	targetDir := filepath.Join(customDir, id)
	if err := os.MkdirAll(targetDir, 0o755); err != nil {
		return fmt.Errorf("registry: create custom type directory: %w", err)
	}
	files := []scaffoldFile{
		{"artifact-type.json", jsonBytes(spec)},
		{"index.html", []byte(page)},
		{".artifact.json", jsonBytes(map[string]any{"version": 1, "name": name, "type": id, "capabilities": capabilities})},
	}
	if len(notes) > 0 {
		var skill strings.Builder
		skill.WriteString("---\nname: ")
		skill.WriteString(id)
		skill.WriteString("\ndescription: Agent guidance imported with the ")
		skill.WriteString(name)
		skill.WriteString(" artifact type.\n---\n\n# ")
		skill.WriteString(name)
		skill.WriteString("\n\n## Notes for Claude\n\n")
		for i, note := range notes {
			if i > 0 {
				skill.WriteString("\n\n---\n\n")
			}
			skill.WriteString(note)
		}
		skill.WriteString("\n")
		files = append(files, scaffoldFile{"SKILL.md", []byte(skill.String())})
	}
	for _, file := range files {
		if err := writeNewFile(targetDir, file.path, file.data); err != nil {
			return err
		}
	}
	return nil
}

func inferCapabilities(source string) []string {
	var out []string
	add := func(name string, match bool) {
		if match {
			out = appendUnique(out, name)
		}
	}
	add("javascript", scriptPattern.MatchString(source))
	add("network", urlLikePattern.MatchString(source))
	add("local-storage", storagePattern.MatchString(source))
	add("clipboard", clipboardPattern.MatchString(source))
	add("downloads", downloadPattern.MatchString(source))
	add("camera", cameraPattern.MatchString(source))
	add("microphone", microphonePattern.MatchString(source))
	add("geolocation", geoPattern.MatchString(source))
	add("canvas", canvasPattern.MatchString(source))
	return out
}

func appendUnique(values []string, value string) []string {
	for _, existing := range values {
		if existing == value {
			return values
		}
	}
	return append(values, value)
}

func collectNotes(node *xhtml.Node, notes *[]string) {
	if node.Type == xhtml.ElementNode && isNotesForClaude(node) {
		*notes = append(*notes, strings.TrimSpace(nodeText(node)))
		return
	}
	for child := node.FirstChild; child != nil; child = child.NextSibling {
		collectNotes(child, notes)
	}
}

func isNotesForClaude(node *xhtml.Node) bool {
	for _, attr := range node.Attr {
		key := strings.ToLower(attr.Key)
		if key == "id" || key == "class" || key == "data-role" {
			for _, token := range strings.Fields(strings.ReplaceAll(attr.Val, "_", "-")) {
				if strings.EqualFold(token, "notes-for-claude") {
					return true
				}
			}
		}
	}
	return node.Data == "notes-for-claude"
}

func nodeText(node *xhtml.Node) string {
	if node.Type == xhtml.TextNode {
		return node.Data
	}
	if node.Type == xhtml.ElementNode && (node.Data == "br" || node.DataAtom == atom.Br) {
		return "\n"
	}
	var b strings.Builder
	for child := node.FirstChild; child != nil; child = child.NextSibling {
		text := nodeText(child)
		b.WriteString(text)
		if child.Type == xhtml.ElementNode && (child.Data == "p" || child.Data == "div" || child.Data == "li" || child.Data == "pre" || child.Data == "h1" || child.Data == "h2" || child.Data == "h3") {
			b.WriteString("\n")
		}
	}
	return b.String()
}

func cleanClaudeRuntime(node, root *xhtml.Node) {
	for child := node.FirstChild; child != nil; {
		next := child.NextSibling
		cleanClaudeRuntime(child, root)
		if child.Type == xhtml.ElementNode {
			if isNotesForClaude(child) || isClaudeRuntimeNode(child) {
				node.RemoveChild(child)
				child = next
				continue
			}
			// Unwrap custom claude artifact containers while retaining their
			// authored content and ordinary children.
			name := strings.ToLower(child.Data)
			if name == "claude-artifact" || name == "claude-artifacts" || name == "claude-component" {
				for grandchild := child.FirstChild; grandchild != nil; {
					following := grandchild.NextSibling
					child.RemoveChild(grandchild)
					node.InsertBefore(grandchild, child)
					grandchild = following
				}
				node.RemoveChild(child)
				child = next
				continue
			}
			attrs := child.Attr[:0]
			for _, attr := range child.Attr {
				key := strings.ToLower(attr.Key)
				if strings.HasPrefix(key, "data-claude") || strings.HasPrefix(key, "data-anthropic") || key == "data-claude-artifact" {
					continue
				}
				attrs = append(attrs, attr)
			}
			child.Attr = attrs
		}
		child = next
	}
	_ = root
}

func isClaudeRuntimeNode(node *xhtml.Node) bool {
	name := strings.ToLower(node.Data)
	if name == "script" || name == "link" || name == "meta" {
		for _, attr := range node.Attr {
			value := strings.ToLower(attr.Val)
			if strings.Contains(value, "claude.ai") || strings.Contains(value, "anthropic") || claudeRuntimePattern.MatchString(value) {
				return true
			}
		}
		if name == "script" {
			text := strings.ToLower(nodeText(node))
			return strings.Contains(text, "claude.ai") || strings.Contains(text, "anthropic") || strings.Contains(text, "window.claude")
		}
	}
	// Ordinary elements with data-claude-* attributes are retained; the
	// caller strips those attributes after unwrapping any runtime container.
	return false
}

// htmlEscape is used by tests and kept here to make it explicit that titles in
// generated script data attributes are escaped for the surrounding single
// quoted attribute, not only for HTML text.
func htmlEscape(value string) string { return stdhtml.EscapeString(value) }
