package conformance_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/agent-studio/studio/internal/conformance"
	"github.com/agent-studio/studio/internal/types"
)

func TestDesignRawColorsAndAllowlist(t *testing.T) {
	root := newDCFixture(t)
	writeFile(t, root, "project/tokens.css", ":root { --color-primary: #155eef; }\n")
	writeFile(t, root, "project/home.dc.html", `<html><head><script src="./support.js"></script><style>.x { color: #ff0000; background: rgb(1, 2, 3); }</style></head><body><x-dc><div class="x">Hello</div></x-dc></body></html>`)
	diagnostics, err := conformance.CheckArtifact(root, types.TypeDesign)
	if err != nil {
		t.Fatal(err)
	}
	if countCode(diagnostics, "ds.raw_color") != 2 {
		t.Fatalf("want two raw color diagnostics: %+v", diagnostics)
	}
	writeFile(t, root, "_ds_conformance.json", `{"allow":{"project/home.dc.html":["#ff0000","rgb(1, 2, 3)"]}}`)
	diagnostics, err = conformance.CheckArtifact(root, types.TypeDesign)
	if err != nil {
		t.Fatal(err)
	}
	if countCode(diagnostics, "ds.raw_color") != 0 {
		t.Errorf("allowlisted colors still flagged: %+v", diagnostics)
	}
}

func TestBaselineDeslopRules(t *testing.T) {
	root := newDCFixture(t)
	writeFile(t, root, "project/home.dc.html", `<html><head><script src="./support.js"></script><style>
.card { transition: width 0.3s, opacity 0.2s; min-height: 100vh; background: linear-gradient(90deg, #8b5cf6, #ec4899, #3b82f6); }
@keyframes slide { from { left: 0; } to { left: 20px; } }
</style></head><body><x-dc><button><svg viewBox="0 0 10 10"></svg></button><img src="x.png"></x-dc></body></html>`)
	diagnostics, err := conformance.CheckArtifact(root, types.TypeDesign)
	if err != nil {
		t.Fatal(err)
	}
	for _, code := range []string{"baseline.layout_animation", "baseline.slow_transition", "baseline.unrequested_gradient", "baseline.fixed_viewport", "baseline.button_label", "baseline.img_alt"} {
		if countCode(diagnostics, code) == 0 {
			t.Errorf("missing %s in %+v", code, diagnostics)
		}
	}
	if countCode(diagnostics, "baseline.layout_animation") < 2 {
		t.Errorf("transition and keyframes should both be flagged: %+v", diagnostics)
	}
}

func TestBaselineIntentionalMotionAndGradientAllowlist(t *testing.T) {
	root := newDCFixture(t)
	writeFile(t, root, "project/home.dc.html", `<html><head><script src="./support.js"></script><style>.x { background: linear-gradient(90deg, #8b5cf6, #ec4899, #3b82f6); }</style></head><body><x-dc><button data-motion-intentional style="transition: opacity 0.4s">Go</button><div class="x"></div></x-dc></body></html>`)
	writeFile(t, root, "_ds_conformance.json", `{"allow":{"project/home.dc.html":["#8b5cf6","#ec4899","#3b82f6"]}}`)
	diagnostics, err := conformance.CheckArtifact(root, types.TypeDesign)
	if err != nil {
		t.Fatal(err)
	}
	if countCode(diagnostics, "baseline.slow_transition") != 0 {
		t.Errorf("intentional transition flagged: %+v", diagnostics)
	}
	if countCode(diagnostics, "baseline.unrequested_gradient") != 0 {
		t.Errorf("allowlisted gradient flagged: %+v", diagnostics)
	}
}

func TestSlidesChecksNestedDCFiles(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, "project/deck.json", `{}`)
	writeFile(t, root, "project/slides/slide-01.dc.html", `<x-dc><p>{{ a + b }}</p></x-dc>`)
	diagnostics, err := conformance.CheckArtifact(root, types.TypeSlides)
	if err != nil {
		t.Fatal(err)
	}
	for _, code := range []string{"dc.missing_support_script", "dc.invalid_hole"} {
		if countCode(diagnostics, code) == 0 {
			t.Errorf("missing %s: %+v", code, diagnostics)
		}
	}
}

func TestWCAGContrastThresholds(t *testing.T) {
	tests := []struct {
		name                         string
		foreground, background, size string
		wantFinding                  bool
	}{
		{"black on white normal", "#000000", "#ffffff", "normal", false},
		{"mid gray normal", "#777777", "#ffffff", "normal", true},
		{"mid gray large", "#777777", "#ffffff", "large", false},
		{"hsl colors", "hsl(0, 0%, 100%)", "rgb(0 0 0)", "normal", false},
		{"rgb percentages", "rgb(100%, 100%, 100%)", "rgb(0%, 0%, 0%)", "normal", false},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			root := t.TempDir()
			tokens := map[string]any{
				"themes":        map[string]any{"light": map[string]any{"colors": map[string]any{"fg": test.foreground, "bg": test.background}}},
				"contrastPairs": []any{map[string]any{"name": "pair", "theme": "light", "foreground": "colors.fg", "background": "colors.bg", "size": test.size}},
			}
			data, _ := json.Marshal(tokens)
			writeFile(t, root, "project/tokens.json", string(data))
			diagnostics, err := conformance.CheckArtifact(root, types.TypeDesignSystem)
			if err != nil {
				t.Fatal(err)
			}
			if got := countCode(diagnostics, "contrast.below_aa") > 0; got != test.wantFinding {
				t.Errorf("finding=%v want %v: %+v", got, test.wantFinding, diagnostics)
			}
		})
	}
}

func TestPageManifestValidation(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, "index.html", "<h1>Page</h1>")
	writeFile(t, root, ".artifact.json", `{"version":1,"capabilities":["dom",{"network":true}]}`)
	diagnostics, err := conformance.CheckArtifact(root, types.TypePage)
	if err != nil {
		t.Fatal(err)
	}
	if countCode(diagnostics, "page.invalid_capabilities") != 1 {
		t.Fatalf("malformed capabilities not diagnosed: %+v", diagnostics)
	}
	writeFile(t, root, ".artifact.json", `{"version":1,"capabilities":["dom","launch-missiles"]}`)
	diagnostics, err = conformance.CheckArtifact(root, types.TypePage)
	if err != nil {
		t.Fatal(err)
	}
	if countCode(diagnostics, "page.unknown_capability") != 1 {
		t.Errorf("unknown capability not diagnosed: %+v", diagnostics)
	}
	writeFile(t, root, ".artifact.json", `{"version":1,"capabilities":{"dom":true,"network":false,"clipboard":true}}`)
	diagnostics, err = conformance.CheckArtifact(root, types.TypePage)
	if err != nil {
		t.Fatal(err)
	}
	if len(diagnostics) != 0 {
		t.Errorf("valid manifest diagnostics: %+v", diagnostics)
	}
	writeFile(t, root, ".artifact.json", `{broken`)
	diagnostics, err = conformance.CheckArtifact(root, types.TypePage)
	if err != nil {
		t.Fatal(err)
	}
	if countCode(diagnostics, "page.invalid_manifest") != 1 {
		t.Errorf("invalid JSON not diagnosed: %+v", diagnostics)
	}
}

func TestMissingArtifactAndTokensReturnErrors(t *testing.T) {
	if _, err := conformance.CheckArtifact(filepath.Join(t.TempDir(), "missing"), types.TypeDesign); err == nil {
		t.Error("missing root must return an error")
	}
	if _, err := conformance.CheckArtifact(t.TempDir(), types.TypeDesignSystem); err == nil {
		t.Error("missing tokens must return an error")
	}
}

func newDCFixture(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	writeFile(t, root, "project/support.js", "// runtime\n")
	writeFile(t, root, "project/home.dc.html", `<html><head><script src="./support.js"></script></head><body><x-dc><p>Hello</p></x-dc></body></html>`)
	return root
}

func writeFile(t *testing.T, root, relative, content string) {
	t.Helper()
	path := filepath.Join(root, filepath.FromSlash(relative))
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func countCode(diagnostics []types.Diagnostic, code string) int {
	count := 0
	for _, diagnostic := range diagnostics {
		if diagnostic.Code == code {
			count++
		}
	}
	return count
}

func TestDiagnosticsAreRootRelativeAndSorted(t *testing.T) {
	root := newDCFixture(t)
	writeFile(t, root, "project/z.dc.html", `<x-dc>{{ nope() }}</x-dc>`)
	writeFile(t, root, "project/a.dc.html", `<x-dc>{{ nope() }}</x-dc>`)
	diagnostics, err := conformance.CheckArtifact(root, types.TypeDesign)
	if err != nil {
		t.Fatal(err)
	}
	for index, diagnostic := range diagnostics {
		if strings.HasPrefix(diagnostic.File, "/") || strings.Contains(diagnostic.File, `\`) {
			t.Errorf("diagnostic path is not root-relative: %+v", diagnostic)
		}
		if index > 0 && diagnostics[index-1].File > diagnostic.File {
			t.Errorf("diagnostics not sorted: %+v", diagnostics)
		}
	}
}
