// Package dc implements the deliberately small .dc.html design-component
// format. All ranges are half-open UTF-8 byte offsets into the original source.
package dc

import (
	"encoding/json"
	"errors"
	"fmt"
	stdhtml "html"
	"io"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/artifact-studio/studio/internal/types"
	xhtml "golang.org/x/net/html"
)

// SourceRange identifies a half-open UTF-8 byte range. Start and End are not
// rune indexes: patching them directly is what preserves unrelated source bytes.
type SourceRange struct {
	Start int `json:"start"`
	End   int `json:"end"`
}

// Valid reports whether r is a non-empty, structurally plausible range. Callers
// still need to validate End against the length of their source.
func (r SourceRange) Valid() bool { return r.Start >= 0 && r.End > r.Start }

// Document is the parsed representation of a .dc.html file. Template and Script
// include their outer tags; TemplateBody and ScriptBody contain only the inner
// bytes. PropsAttr is the complete data-props attribute (name through quote).
type Document struct {
	Source           string
	Head             SourceRange
	HeadBody         SourceRange
	SupportScript    SourceRange
	SupportScriptSrc string
	Template         SourceRange
	TemplateBody     SourceRange
	Script           SourceRange
	ScriptOpenTag    SourceRange
	ScriptBody       SourceRange
	PropsAttr        SourceRange
	Props            map[string]any
	Title            string
	TitleRange       SourceRange
	Lang             string
}

type parseIssue struct {
	code    string
	message string
	fix     string
	offset  int
}

type openElement struct {
	name       string
	start      int
	openEnd    int
	documentID int
}

var propsAttrPattern = regexp.MustCompile("(?i)\\bdata-props\\s*=\\s*(?:\"([^\"]*)\"|'([^']*)'|([^\\s\"'=<>`]+))")
var holePathPattern = regexp.MustCompile(`^[A-Za-z_$][A-Za-z0-9_$]*(?:\.[A-Za-z_$][A-Za-z0-9_$]*)*$`)

// Parse parses a .dc.html document. Missing optional/required elements are left
// for Check to diagnose. Malformed JSON and unclosed elements return a useful
// error while still returning the partially populated Document.
func Parse(source string) (*Document, error) {
	doc, issues := parseDocument(source)
	if len(issues) > 0 {
		messages := make([]string, 0, len(issues))
		for _, issue := range issues {
			messages = append(messages, issue.message)
		}
		return doc, errors.New(strings.Join(messages, "; "))
	}
	return doc, nil
}

func parseDocument(source string) (*Document, []parseIssue) {
	doc := &Document{Source: source, Props: map[string]any{}}
	if !utf8.ValidString(source) {
		return doc, []parseIssue{{code: "dc.invalid_utf8", message: "source is not valid UTF-8"}}
	}
	tokenizer := xhtml.NewTokenizer(strings.NewReader(source))
	var issues []parseIssue
	var stack []openElement
	var titleStart int
	var titleText strings.Builder
	seenTemplates := 0
	templateClosed := false
	var scriptSeen bool
	scriptClosed := false
	offset := 0

	for {
		start := offset
		tokenType := tokenizer.Next()
		raw := tokenizer.Raw()
		offset += len(raw)
		end := offset
		if tokenType == xhtml.ErrorToken {
			if err := tokenizer.Err(); err != nil && !errors.Is(err, io.EOF) {
				// html.Tokenizer reports io.EOF at normal completion. Any other
				// error is surfaced rather than silently truncating the document.
				issues = append(issues, parseIssue{code: "dc.parse_error", message: "HTML parse error: " + err.Error(), offset: start})
			}
			break
		}
		token := tokenizer.Token()
		switch tokenType {
		case xhtml.StartTagToken, xhtml.SelfClosingTagToken:
			name := strings.ToLower(token.Data)
			if name == "html" {
				doc.Lang = attrValue(token, "lang")
			}
			if name == "head" && !doc.Head.Valid() {
				doc.Head.Start = start
			}
			if name == "title" && titleStart == 0 {
				titleStart = start
				doc.TitleRange.Start = start
			}
			if name == "x-dc" {
				seenTemplates++
				if seenTemplates == 1 {
					doc.Template = SourceRange{Start: start, End: end}
				} else {
					issues = append(issues, parseIssue{code: "dc.multiple_templates", message: "multiple <x-dc> template roots are not supported", offset: start})
				}
			}
			if name == "script" {
				if _, ok := attr(token, "data-dc-script"); ok {
					if scriptSeen {
						issues = append(issues, parseIssue{code: "dc.multiple_scripts", message: "multiple data-dc-script blocks are not supported", offset: start})
					}
					scriptSeen = true
					doc.Script = SourceRange{Start: start, End: end}
					doc.ScriptOpenTag = SourceRange{Start: start, End: end}
					doc.ScriptBody.Start = end
					if isDCScript(token) {
						doc.Props = map[string]any{}
						if rawProps, ok := attr(token, "data-props"); ok {
							propsRange := rawAttrRange(raw, "data-props")
							propsRange.Start += start
							propsRange.End += start
							doc.PropsAttr = propsRange
							decoded, err := decodeProps(rawProps)
							if err != nil {
								issues = append(issues, parseIssue{code: "dc.invalid_props", message: "invalid data-props JSON: " + err.Error(), fix: "Use a JSON object, for example data-props=\"{&quot;title&quot;:&quot;Hello&quot;}\"", offset: doc.PropsAttr.Start})
							} else {
								doc.Props = decoded
							}
						}
					}
				}
				if src := attrValue(token, "src"); isSupportScript(src) && !doc.SupportScript.Valid() {
					doc.SupportScript = SourceRange{Start: start, End: end}
					doc.SupportScriptSrc = src
				}
			}
			if tokenType != xhtml.SelfClosingTagToken && !isVoidElement(name) {
				stack = append(stack, openElement{name: name, start: start, openEnd: end})
			}
		case xhtml.EndTagToken:
			name := strings.ToLower(token.Data)
			index := matchingOpen(stack, name)
			if index < 0 {
				continue
			}
			opening := stack[index]
			stack = stack[:index]
			switch name {
			case "head":
				doc.Head.End = end
				doc.HeadBody = SourceRange{Start: opening.openEnd, End: start}
			case "title":
				doc.TitleRange.End = end
			case "x-dc":
				if seenTemplates == 1 || doc.Template.Start == opening.start {
					templateClosed = true
					doc.Template.End = end
					doc.TemplateBody = SourceRange{Start: opening.openEnd, End: start}
				}
			case "script":
				if doc.Script.Start == opening.start {
					scriptClosed = true
					doc.Script.End = end
					doc.ScriptBody.End = start
				}
				if doc.SupportScript.Start == opening.start {
					doc.SupportScript.End = end
				}
			}
		case xhtml.TextToken:
			if len(stack) > 0 && stack[len(stack)-1].name == "title" {
				titleText.WriteString(token.Data)
			}
		}
	}

	doc.Title = stdhtml.UnescapeString(strings.TrimSpace(titleText.String()))
	// The HTML tokenizer implicitly closes ancestors at </body> or </html>.
	// .dc.html is stricter: a missing explicit </x-dc> or script close is an
	// error even when the surrounding HTML happened to parse successfully.
	if seenTemplates > 0 && !templateClosed {
		doc.Template.End = len(source)
		doc.TemplateBody.End = len(source)
		issues = append(issues, parseIssue{code: "dc.unclosed_template", message: "unclosed <x-dc> template", fix: "Add a matching </x-dc> tag.", offset: doc.Template.Start})
	}
	if scriptSeen && !scriptClosed {
		doc.Script.End = len(source)
		doc.ScriptBody.End = len(source)
		issues = append(issues, parseIssue{code: "dc.unclosed_script", message: "unclosed <script> element", offset: doc.Script.Start})
	}
	// Record unclosed ranges through EOF, but keep diagnostics distinct from a
	// valid, simply absent element.
	for _, opening := range stack {
		switch opening.name {
		case "head":
			if doc.Head.Start == opening.start && doc.Head.End == 0 {
				doc.Head.End = len(source)
				doc.HeadBody.End = len(source)
			}
		case "title":
			if doc.TitleRange.Start == opening.start && doc.TitleRange.End == 0 {
				doc.TitleRange.End = len(source)
			}
		case "x-dc":
			if doc.Template.Start == opening.start && doc.Template.End <= doc.Template.Start {
				doc.Template.End = len(source)
				doc.TemplateBody.End = len(source)
				issues = append(issues, parseIssue{code: "dc.unclosed_template", message: "unclosed <x-dc> template", fix: "Add a matching </x-dc> tag.", offset: opening.start})
			}
		case "script":
			if doc.Script.Start == opening.start && doc.Script.End <= doc.Script.Start {
				doc.Script.End = len(source)
				doc.ScriptBody.End = len(source)
				issues = append(issues, parseIssue{code: "dc.unclosed_script", message: "unclosed <script> element", offset: opening.start})
			}
			if doc.SupportScript.Start == opening.start && doc.SupportScript.End <= doc.SupportScript.Start {
				doc.SupportScript.End = len(source)
			}
		}
	}
	return doc, issues
}

func matchingOpen(stack []openElement, name string) int {
	for i := len(stack) - 1; i >= 0; i-- {
		if stack[i].name == name {
			return i
		}
	}
	return -1
}

func isVoidElement(name string) bool {
	switch name {
	case "area", "base", "br", "col", "embed", "hr", "img", "input", "link", "meta", "param", "source", "track", "wbr":
		return true
	}
	return false
}

func attr(token xhtml.Token, name string) (string, bool) {
	for _, attribute := range token.Attr {
		if strings.EqualFold(attribute.Key, name) {
			return attribute.Val, true
		}
	}
	return "", false
}

func attrValue(token xhtml.Token, name string) string {
	value, _ := attr(token, name)
	return value
}

func isSupportScript(src string) bool {
	if src == "" {
		return false
	}
	parsed, err := url.Parse(src)
	if err != nil {
		return false
	}
	return parsed.Host == "" && path.Base(parsed.Path) == "support.js"
}

func isDCScript(token xhtml.Token) bool {
	return strings.EqualFold(attrValue(token, "type"), "text/x-dc")
}

func rawAttrRange(raw []byte, name string) SourceRange {
	match := propsAttrPattern.FindSubmatchIndex(raw)
	if match == nil {
		return SourceRange{}
	}
	// The expression is intentionally data-props-specific today; keeping the
	// helper narrow prevents accidental edits to a user's other attributes.
	return SourceRange{Start: match[0], End: match[1]}
}

func decodeProps(raw string) (map[string]any, error) {
	decoder := json.NewDecoder(strings.NewReader(raw))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil {
		return nil, err
	}
	if decoder.More() {
		return nil, errors.New("multiple JSON values")
	}
	var trailing any
	if err := decoder.Decode(&trailing); err == nil {
		return nil, errors.New("multiple JSON values")
	}
	object, ok := value.(map[string]any)
	if !ok {
		return nil, errors.New("data-props must be a JSON object")
	}
	return object, nil
}

// Check returns actionable diagnostics without modifying source.
func Check(source, filePath string) []types.Diagnostic {
	doc, issues := parseDocument(source)
	var diagnostics []types.Diagnostic
	for _, issue := range issues {
		diagnostics = append(diagnostics, diagnosticAt(issue.code, "error", filePath, source, issue.offset, issue.message, issue.fix))
	}
	if !doc.SupportScript.Valid() {
		diagnostics = append(diagnostics, diagnosticAt("dc.missing_support_script", "error", filePath, source, 0,
			"missing support.js script", "Add <script src=\"./support.js\"></script> in <head> (use ../support.js for nested slides)."))
	} else if filePath != "" {
		if parsed, err := url.Parse(doc.SupportScriptSrc); err == nil && parsed.Host == "" {
			supportPath := filepath.Join(filepath.Dir(filePath), filepath.FromSlash(parsed.Path))
			if info, err := os.Stat(supportPath); err != nil || info.IsDir() {
				diagnostics = append(diagnostics, diagnosticAt("dc.missing_support_file", "error", filePath, source, doc.SupportScript.Start,
					"support.js file does not exist at "+supportPath, "Create the support.js runtime next to the component or correct the script src."))
			}
		}
	}
	if !doc.Template.Valid() {
		diagnostics = append(diagnostics, diagnosticAt("dc.missing_template", "error", filePath, source, 0,
			"missing <x-dc> template", "Wrap the component markup in <x-dc>...</x-dc>."))
	}
	if doc.TemplateBody.Valid() {
		for _, part := range ParseHoles(source[doc.TemplateBody.Start:doc.TemplateBody.End]) {
			if part.Kind != PartInvalid {
				continue
			}
			offset := doc.TemplateBody.Start + part.Start
			diagnostics = append(diagnostics, diagnosticAt("dc.invalid_hole", "error", filePath, source, offset,
				"invalid template interpolation "+strconv.Quote(part.Raw), "Use only a dotted path (a.b.c) or a string, number, boolean, null, or undefined literal."))
		}
	}
	return diagnostics
}

func diagnosticAt(code, severity, file, source string, offset int, message, fix string) types.Diagnostic {
	line, column := lineColumn(source, offset)
	return types.Diagnostic{Code: code, Severity: severity, File: file, Line: line, Column: column, Message: message, Fix: fix}
}

func lineColumn(source string, offset int) (int, int) {
	if offset < 0 {
		offset = 0
	}
	if offset > len(source) {
		offset = len(source)
	}
	line := 1 + strings.Count(source[:offset], "\n")
	lastNewline := strings.LastIndex(source[:offset], "\n")
	column := utf8.RuneCountInString(source[lastNewline+1:offset]) + 1
	return line, column
}

// PatchRange validates and replaces exactly r. It rejects split UTF-8 runes and
// out-of-bounds ranges; bytes outside the range are never normalized.
func PatchRange(source string, r SourceRange, replacement string) (string, error) {
	if !utf8.ValidString(source) || !utf8.ValidString(replacement) {
		return "", errors.New("dc: source and replacement must be valid UTF-8")
	}
	if r.Start < 0 || r.End < r.Start || r.End > len(source) {
		return "", fmt.Errorf("dc: invalid source range [%d,%d) for %d-byte source", r.Start, r.End, len(source))
	}
	if (r.Start < len(source) && !utf8.RuneStart(source[r.Start])) || (r.End < len(source) && !utf8.RuneStart(source[r.End])) {
		return "", errors.New("dc: range boundary splits a UTF-8 rune")
	}
	return source[:r.Start] + replacement + source[r.End:], nil
}

// PatchText replaces a unique literal span. Ambiguous matches are rejected so
// an agent cannot accidentally patch an unrelated occurrence.
func PatchText(source, oldText, newText string) (string, error) {
	if !utf8.ValidString(source) || !utf8.ValidString(oldText) || !utf8.ValidString(newText) {
		return "", errors.New("dc: source and patch text must be valid UTF-8")
	}
	if oldText == "" {
		return "", errors.New("dc: oldText must not be empty")
	}
	if strings.Count(source, oldText) != 1 {
		return "", fmt.Errorf("dc: oldText occurs %d times; expected exactly once", strings.Count(source, oldText))
	}
	start := strings.Index(source, oldText)
	return source[:start] + newText + source[start+len(oldText):], nil
}

// PatchProps replaces only the data-props value (or inserts the attribute into
// the existing script open tag). Quote style and surrounding attribute bytes
// are retained.
func PatchProps(source string, props map[string]any) (string, error) {
	doc, parseErr := Parse(source)
	if parseErr != nil && !doc.ScriptOpenTag.Valid() {
		return "", fmt.Errorf("dc: cannot patch props: %w", parseErr)
	}
	if !doc.ScriptOpenTag.Valid() {
		return "", errors.New("dc: no data-dc-script script tag found")
	}
	if props == nil {
		props = map[string]any{}
	}
	encoded, err := json.Marshal(props)
	if err != nil {
		return "", fmt.Errorf("dc: encode props: %w", err)
	}
	openTag := source[doc.ScriptOpenTag.Start:doc.ScriptOpenTag.End]
	relative := rawAttrRange([]byte(openTag), "data-props")
	if !relative.Valid() {
		insertAt := len(openTag) - 1
		if insertAt >= 0 && openTag[insertAt-1] == '/' {
			insertAt--
		}
		attribute := ` data-props="` + escapeAttrJSON(string(encoded), '"') + `"`
		return PatchRange(source, SourceRange{Start: doc.ScriptOpenTag.Start + insertAt, End: doc.ScriptOpenTag.Start + insertAt}, attribute)
	}
	match := propsAttrPattern.FindSubmatchIndex([]byte(openTag))
	if match == nil {
		return "", errors.New("dc: internal error locating data-props value")
	}
	var quote byte
	var valueStart, valueEnd int
	switch {
	case match[2] >= 0:
		quote = '"'
		valueStart, valueEnd = match[2], match[3]
	case match[4] >= 0:
		quote = '\''
		valueStart, valueEnd = match[4], match[5]
	case match[6] >= 0:
		quote = 0
		valueStart, valueEnd = match[6], match[7]
	}
	if valueStart < 0 {
		// Fall back to the complete attribute if a future tokenizer shape adds
		// a new quoting form.
		return PatchRange(source, SourceRange{Start: doc.ScriptOpenTag.Start + relative.Start, End: doc.ScriptOpenTag.Start + relative.End},
			`data-props="`+escapeAttrJSON(string(encoded), '"')+`"`)
	}
	unquoted := quote == 0
	if unquoted {
		quote = '"'
	}
	value := escapeAttrJSON(string(encoded), quote)
	if unquoted {
		value = `"` + value + `"`
	}
	return PatchRange(source, SourceRange{Start: doc.ScriptOpenTag.Start + valueStart, End: doc.ScriptOpenTag.Start + valueEnd}, value)
}

func escapeAttrJSON(value string, quote byte) string {
	// Escape ampersands first so authored text such as "&#34;" cannot be
	// reinterpreted as a quote by the HTML attribute parser.
	value = strings.ReplaceAll(value, "&", "&amp;")
	value = strings.ReplaceAll(value, string(quote), fmt.Sprintf("&#%d;", quote))
	return value
}
