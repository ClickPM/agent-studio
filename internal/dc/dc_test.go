package dc_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/artifact-studio/studio/internal/dc"
	"github.com/artifact-studio/studio/internal/types"
)

const validSource = `π-prefix
<!doctype html><html lang="zh-CN"><head><meta charset="utf-8"><title>Café &amp; 设计</title><script src="./support.js"></script></head><body><x-dc><h1>{{ title }} / {{ user.name }} / {{ 42 }} / {{ true }} / {{ null }} / {{ undefined }} / {{ "ok" }}</h1></x-dc><script type="text/x-dc" data-dc-script data-props='{"title":"Café"}'></script></body></html>`

func TestParseRecordsExactByteRanges(t *testing.T) {
	doc, err := dc.Parse(validSource)
	if err != nil {
		t.Fatal(err)
	}
	if doc.Title != "Café & 设计" || doc.Lang != "zh-CN" {
		t.Errorf("metadata: title=%q lang=%q", doc.Title, doc.Lang)
	}
	if doc.Props["title"] != "Café" {
		t.Errorf("props: %#v", doc.Props)
	}
	ranges := map[string]dc.SourceRange{"head": doc.Head, "support": doc.SupportScript, "template": doc.Template, "templateBody": doc.TemplateBody, "script": doc.Script, "props": doc.PropsAttr}
	for name, span := range ranges {
		if span.Start < 0 || span.End <= span.Start || span.End > len(validSource) {
			t.Errorf("%s invalid range: %+v", name, span)
			continue
		}
		if strings.Index(validSource, validSource[span.Start:span.End]) != span.Start {
			t.Errorf("%s range is not anchored at its first occurrence", name)
		}
	}
	if got := validSource[doc.Template.Start:doc.Template.End]; !strings.HasPrefix(got, "<x-dc>") || !strings.HasSuffix(got, "</x-dc>") {
		t.Errorf("template slice = %q", got)
	}
	if got := validSource[doc.PropsAttr.Start:doc.PropsAttr.End]; got != `data-props='{"title":"Café"}'` {
		t.Errorf("props attr = %q", got)
	}
	if got := validSource[doc.TemplateBody.Start:doc.TemplateBody.End]; !strings.Contains(got, "Café") && !strings.Contains(got, "{{ title }}") {
		t.Errorf("template body = %q", got)
	}
}

func TestPatchRangePreservesUnrelatedUTF8Bytes(t *testing.T) {
	doc, err := dc.Parse(validSource)
	if err != nil {
		t.Fatal(err)
	}
	replacement := `<h1>你好 {{ title }}</h1>`
	patched, err := dc.PatchRange(validSource, doc.TemplateBody, replacement)
	if err != nil {
		t.Fatal(err)
	}
	want := validSource[:doc.TemplateBody.Start] + replacement + validSource[doc.TemplateBody.End:]
	if patched != want {
		t.Error("PatchRange changed bytes outside the target range")
	}
	if !strings.HasPrefix(patched, "π-prefix\n") {
		t.Error("UTF-8 prefix was not preserved")
	}
	if _, err := dc.PatchRange("é", dc.SourceRange{Start: 0, End: 1}, "x"); err == nil {
		t.Error("split UTF-8 range must fail")
	}
	if _, err := dc.PatchRange("abc", dc.SourceRange{Start: 4, End: 4}, "x"); err == nil {
		t.Error("out-of-bounds range must fail")
	}
	if _, err := dc.PatchRange("abc", dc.SourceRange{Start: 0, End: 1}, string([]byte{0xff})); err == nil {
		t.Error("invalid UTF-8 replacement must fail")
	}
	if got, err := dc.PatchRange("é", dc.SourceRange{Start: 2, End: 2}, "!"); err != nil || got != "é!" {
		t.Errorf("EOF insertion: %q %v", got, err)
	}
}

func TestPatchTextRejectsAmbiguity(t *testing.T) {
	got, err := dc.PatchText("a / b / c", "a / b", "a + b")
	if err != nil || got != "a + b / c" {
		t.Fatalf("unique patch: %q %v", got, err)
	}
	if _, err := dc.PatchText("same same", "same", "x"); err == nil {
		t.Error("ambiguous text patch must fail")
	}
	if _, err := dc.PatchText("abc", "", "x"); err == nil {
		t.Error("empty old text must fail")
	}
}

func TestPatchPropsPreservesAttributeAndSurroundingBytes(t *testing.T) {
	source := `<html><head><script src="./support.js"></script></head><body><x-dc><p>{{ title }}</p></x-dc><script type="text/x-dc" data-dc-script data-props='{"title":"Before","keep":1}'></script></body></html>`
	patched, err := dc.PatchProps(source, map[string]any{"title": "After", "keep": 1})
	if err != nil {
		t.Fatal(err)
	}
	want := strings.Replace(source, `{"title":"Before","keep":1}`, `{"keep":1,"title":"After"}`, 1)
	if patched != want {
		t.Errorf("PatchProps changed unrelated bytes\n got: %s\nwant: %s", patched, want)
	}
	doc, err := dc.Parse(patched)
	if err != nil {
		t.Fatal(err)
	}
	if doc.Props["title"] != "After" || doc.Props["keep"] != json.Number("1") {
		t.Errorf("patched props: %#v", doc.Props)
	}

	without := strings.Replace(source, ` data-props='{"title":"Before","keep":1}'`, "", 1)
	inserted, err := dc.PatchProps(without, map[string]any{"title": `O"Reilly`})
	if err != nil {
		t.Fatal(err)
	}
	doc, err = dc.Parse(inserted)
	if err != nil {
		t.Fatal(err)
	}
	if doc.Props["title"] != `O"Reilly` {
		t.Errorf("inserted props: %#v", doc.Props)
	}
	if !strings.Contains(inserted, "&#34;") {
		t.Error("double quote was not escaped for a double-quoted attribute")
	}
}

func TestPatchPropsPreservesAuthoredHTMLEntityText(t *testing.T) {
	source := `<x-dc><p>{{ title }}</p></x-dc><script type="text/x-dc" data-dc-script data-props='{}'></script>`
	want := `A &#34; B & C`
	patched, err := dc.PatchProps(source, map[string]any{"title": want})
	if err != nil {
		t.Fatal(err)
	}
	doc, err := dc.Parse(patched)
	if err != nil {
		t.Fatal(err)
	}
	if doc.Props["title"] != want {
		t.Errorf("entity text changed: got %q want %q", doc.Props["title"], want)
	}
}

func TestParseHolesSupportedExpressions(t *testing.T) {
	tests := []struct {
		expression, kind, path string
		value                  any
	}{
		{"user.name", dc.PartHole, "user.name", nil},
		{"42", dc.PartHole, "", float64(42)},
		{"-1.5e2", dc.PartHole, "", float64(-150)},
		{"true", dc.PartHole, "", true},
		{"false", dc.PartHole, "", false},
		{"null", dc.PartHole, "", nil},
		{"undefined", dc.PartHole, "", nil},
		{`"hello"`, dc.PartHole, "", "hello"},
		{"'hello'", dc.PartHole, "", "hello"},
	}
	for _, test := range tests {
		t.Run(test.expression, func(t *testing.T) {
			parts := dc.ParseHoles("before {{ " + test.expression + " }} after")
			if len(parts) != 3 || parts[0].Kind != dc.PartText || parts[1].Kind != test.kind || parts[2].Kind != dc.PartText {
				t.Fatalf("parts: %+v", parts)
			}
			if parts[1].Path != test.path {
				t.Errorf("path=%q", parts[1].Path)
			}
			if test.expression != "null" && test.expression != "undefined" && parts[1].Value != test.value {
				t.Errorf("value=%#v want %#v", parts[1].Value, test.value)
			}
			if parts[1].Raw != "{{ "+test.expression+" }}" {
				t.Errorf("raw=%q", parts[1].Raw)
			}
		})
	}
}

func TestParseHolesRejectsArbitraryJavaScript(t *testing.T) {
	for _, expression := range []string{"", "a + b", "items[0]", "fn()", "a?.b", "`template`", "Math.random()", "01", "'unterminated"} {
		t.Run(expression, func(t *testing.T) {
			parts := dc.ParseHoles("{{ " + expression + " }}")
			if len(parts) != 1 || parts[0].Kind != dc.PartInvalid {
				t.Errorf("expression %q was not invalid: %+v", expression, parts)
			}
		})
	}
	parts := dc.ParseHoles("ok {{ unfinished")
	if len(parts) != 2 || parts[1].Kind != dc.PartInvalid || parts[1].Start != 3 {
		t.Errorf("unclosed hole: %+v", parts)
	}
}

func TestCheckDiagnosesContractViolations(t *testing.T) {
	source := `<html><head><title>Bad</title></head><body><x-dc><p>{{ user + name }}</p></x-dc><script type="text/x-dc" data-dc-script data-props='{bad'></script></body></html>`
	diagnostics := dc.Check(source, "")
	codes := diagnosticCodes(diagnostics)
	for _, want := range []string{"dc.missing_support_script", "dc.invalid_props", "dc.invalid_hole"} {
		if !codes[want] {
			t.Errorf("missing %s in %+v", want, diagnostics)
		}
	}
	for _, diagnostic := range diagnostics {
		if diagnostic.Line <= 0 || diagnostic.Column <= 0 {
			t.Errorf("missing source position: %+v", diagnostic)
		}
	}
	unclosed := dc.Check(`<html><head><script src="./support.js"></script></head><body><x-dc><p>open`, "")
	if !diagnosticCodes(unclosed)["dc.unclosed_template"] {
		t.Errorf("unclosed template not diagnosed: %+v", unclosed)
	}
	missing := dc.Check(`<html><head><script src="./support.js"></script></head><body><x-dc></x-dc></body></html>`, filepath.Join(t.TempDir(), "home.dc.html"))
	if !diagnosticCodes(missing)["dc.missing_support_file"] {
		t.Errorf("missing support file not diagnosed: %+v", missing)
	}
}

func TestCheckAcceptsValidComponent(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "home.dc.html")
	if err := os.WriteFile(filepath.Join(dir, "support.js"), []byte("// runtime"), 0o644); err != nil {
		t.Fatal(err)
	}
	if diagnostics := dc.Check(validSource, path); len(diagnostics) != 0 {
		t.Errorf("valid component diagnostics: %+v", diagnostics)
	}
}

func TestPatchPropsRoundTripsJSONTypes(t *testing.T) {
	source := `<x-dc><p>{{ title }}</p></x-dc><script type="text/x-dc" data-dc-script data-props='{"n":1}'></script>`
	props := map[string]any{"title": "你好", "n": json.Number("2.5"), "enabled": true, "nested": map[string]any{"x": "y"}}
	patched, err := dc.PatchProps(source, props)
	if err != nil {
		t.Fatal(err)
	}
	doc, err := dc.Parse(patched)
	if err != nil {
		t.Fatal(err)
	}
	if doc.Props["title"] != "你好" || doc.Props["enabled"] != true {
		t.Errorf("props: %#v", doc.Props)
	}
}

func diagnosticCodes(diagnostics []types.Diagnostic) map[string]bool {
	out := map[string]bool{}
	for _, diagnostic := range diagnostics {
		out[diagnostic.Code] = true
	}
	return out
}
