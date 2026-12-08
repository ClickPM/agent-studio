package registry_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/artifact-studio/studio/internal/conformance"
	"github.com/artifact-studio/studio/internal/dc"
	"github.com/artifact-studio/studio/internal/registry"
	"github.com/artifact-studio/studio/internal/types"
)

func TestBuiltinRegistryHasNineTypes(t *testing.T) {
	r := registry.NewRegistry()
	specs := r.Types()
	if len(specs) != 9 {
		t.Fatalf("got %d types, want 9", len(specs))
	}
	want := []types.ArtifactTypeID{types.TypeDesign, types.TypeDesignSystem, types.TypeSlides, types.TypeWhiteboard, types.TypeDocs, types.TypeSheets, types.TypeData, types.TypeMotion, types.TypePage}
	for _, id := range want {
		spec, ok := r.Get(id)
		if !ok {
			t.Errorf("missing built-in %s", id)
			continue
		}
		if spec.MarkerFile == "" || len(spec.Exports) == 0 {
			t.Errorf("incomplete spec for %s: %+v", id, spec)
		}
	}
	design, _ := r.Get(types.TypeDesign)
	if !design.SupportsDS {
		t.Error("design must support design-system install")
	}
	// Returned specs are defensive copies.
	design.Exports[0] = "corrupted"
	again, _ := r.Get(types.TypeDesign)
	if again.Exports[0] != "png" {
		t.Error("registry spec was mutated through a returned pointer")
	}
}

func TestScaffoldEveryBuiltin(t *testing.T) {
	ids := []types.ArtifactTypeID{types.TypeDesign, types.TypeDesignSystem, types.TypeSlides, types.TypeWhiteboard, types.TypeDocs, types.TypeSheets, types.TypeData, types.TypeMotion, types.TypePage}
	for _, id := range ids {
		t.Run(string(id), func(t *testing.T) {
			root := filepath.Join(t.TempDir(), "artifact")
			if err := registry.Scaffold(id, root, "Café & 设计"); err != nil {
				t.Fatal(err)
			}
			spec, _ := registry.NewRegistry().Get(id)
			if _, err := os.Stat(filepath.Join(root, filepath.FromSlash(spec.MarkerFile))); err != nil {
				t.Fatalf("marker file: %v", err)
			}
			assertJSONFilesValid(t, root)
			switch id {
			case types.TypeDesign:
				assertDCClean(t, filepath.Join(root, "project", "home.dc.html"))
			case types.TypeSlides:
				assertDCClean(t, filepath.Join(root, "project", "slides", "slide-01.dc.html"))
			case types.TypeDesignSystem:
				diagnostics, err := conformance.CheckArtifact(root, id)
				if err != nil {
					t.Fatal(err)
				}
				assertNoDiagnostics(t, diagnostics)
				var tokens map[string]any
				data, _ := os.ReadFile(filepath.Join(root, "project", "tokens.json"))
				if err := json.Unmarshal(data, &tokens); err != nil {
					t.Fatal(err)
				}
				themes := tokens["themes"].(map[string]any)
				if themes["light"] == nil || themes["dark"] == nil {
					t.Error("starter DS must have light and dark themes")
				}
			case types.TypePage:
				diagnostics, err := conformance.CheckArtifact(root, id)
				if err != nil {
					t.Fatal(err)
				}
				assertNoDiagnostics(t, diagnostics)
			}
			if err := registry.Scaffold(id, root, "Again"); err == nil {
				t.Error("Scaffold must not overwrite existing files")
			}
		})
	}
}

func TestScaffoldPreflightsAllFiles(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "project"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "project", "support.js"), []byte("existing"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := registry.Scaffold(types.TypeDesign, root, "Collision"); err == nil {
		t.Fatal("expected collision error")
	}
	if _, err := os.Stat(filepath.Join(root, "project", "canvas.json")); !os.IsNotExist(err) {
		t.Error("Scaffold partially wrote canvas.json before detecting the collision")
	}
}

func TestLoadCustomTypes(t *testing.T) {
	home := t.TempDir()
	if specs, err := registry.LoadCustomTypes(home); err != nil || len(specs) != 0 {
		t.Fatalf("missing custom dir: specs=%v err=%v", specs, err)
	}
	dir := filepath.Join(home, "custom-types", "quiz")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	spec := `{"id":"quiz","name":"Quiz","storage":"files","markerFile":".artifact.json","exports":["html"],"capabilities":["dom"]}`
	if err := os.WriteFile(filepath.Join(dir, "artifact-type.json"), []byte(spec), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "index.html"), []byte("<h1>Quiz</h1>"), 0o644); err != nil {
		t.Fatal(err)
	}
	specs, err := registry.LoadCustomTypes(home)
	if err != nil {
		t.Fatal(err)
	}
	if len(specs) != 1 || !specs[0].Custom || specs[0].CustomDir != dir {
		t.Fatalf("unexpected specs: %+v", specs)
	}
	r := registry.NewRegistry()
	if err := r.LoadCustomTypes(home); err != nil {
		t.Fatal(err)
	}
	if _, ok := r.Get("quiz"); !ok {
		t.Error("custom type not registered")
	}
	customRoot := filepath.Join(t.TempDir(), "custom-artifact")
	if err := r.Scaffold("quiz", customRoot, "My Quiz"); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(filepath.Join(customRoot, "index.html")); err != nil || !strings.Contains(string(data), "Quiz") {
		t.Errorf("custom index not scaffolded: %q %v", data, err)
	}

	if err := os.WriteFile(filepath.Join(dir, "artifact-type.json"), []byte(`{"id":"wrong","storage":"files","markerFile":".artifact.json"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := registry.LoadCustomTypes(home); err == nil {
		t.Error("mismatched custom id must fail")
	}
}

func TestImportClaudeHTML(t *testing.T) {
	home := t.TempDir()
	source := filepath.Join(t.TempDir(), "claude.html")
	input := `<!doctype html><html><head><script src="https://claude.ai/runtime.js"></script></head><body data-claude-runtime="true"><claude-artifact data-claude-id="a"><h1>Imported Demo</h1><script>fetch('/api'); localStorage.setItem('x', 1);</script><div class="notes-for-claude"><p>Keep the &amp; spacing.</p></div></claude-artifact></body></html>`
	if err := os.WriteFile(source, []byte(input), 0o644); err != nil {
		t.Fatal(err)
	}
	customDir := filepath.Join(home, "custom-types")
	if err := registry.ImportClaudeHTML(source, customDir, "imported-demo", "Imported Demo"); err != nil {
		t.Fatal(err)
	}
	index, err := os.ReadFile(filepath.Join(customDir, "imported-demo", "index.html"))
	if err != nil {
		t.Fatal(err)
	}
	page := string(index)
	if strings.Contains(page, "claude.ai") || strings.Contains(page, "claude-artifact") || strings.Contains(page, "data-claude") {
		t.Errorf("runtime markup leaked into index: %s", page)
	}
	if !strings.Contains(page, "Imported Demo") || !strings.Contains(page, "fetch('/api')") {
		t.Errorf("authored content missing: %s", page)
	}
	if strings.Contains(page, "notes-for-claude") {
		t.Error("agent notes leaked into rendered page")
	}
	skill, err := os.ReadFile(filepath.Join(customDir, "imported-demo", "SKILL.md"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(skill), "Keep the & spacing.") {
		t.Errorf("notes not extracted: %s", skill)
	}
	specs, err := registry.LoadCustomTypes(home)
	if err != nil {
		t.Fatal(err)
	}
	if len(specs) != 1 {
		t.Fatalf("got %d specs", len(specs))
	}
	capabilities := strings.Join(specs[0].Capabilities, ",")
	for _, want := range []string{"dom", "javascript", "network", "local-storage"} {
		if !strings.Contains(capabilities, want) {
			t.Errorf("missing inferred capability %s in %s", want, capabilities)
		}
	}
	if err := registry.ImportClaudeHTML(source, customDir, "design", "Reserved"); err == nil {
		t.Error("reserved built-in id must be rejected")
	}
}

func TestQuickstart(t *testing.T) {
	ds := &types.Artifact{ID: "ds-1", Type: types.TypeDesignSystem, Title: "Commerce design system", UpdatedAt: time.Now()}
	other := &types.Artifact{ID: "ds-2", Type: types.TypeDesignSystem, Title: "General", UpdatedAt: time.Now().Add(-time.Hour)}
	result := registry.Quickstart("create a sales presentation deck", []*types.Artifact{other, ds, nil})
	if result.Type == nil || result.Type.ID != types.TypeSlides {
		t.Fatalf("wrong recommendation: %+v", result.Type)
	}
	if result.Score <= 0 || result.Reason == "" {
		t.Error("recommendation lacks evidence")
	}
	if len(result.RelatedDesignSystems) != 2 || result.RelatedDesignSystems[0].ID != "ds-1" {
		t.Errorf("design systems not related/sorted: %+v", result.RelatedDesignSystems)
	}
	if got := registry.Quickstart("spreadsheet budget with formulas", nil).Type.ID; got != types.TypeSheets {
		t.Errorf("sheets intent got %s", got)
	}
	if got := registry.Quickstart("", nil).Type.ID; got != types.TypeDesign {
		t.Errorf("empty intent got %s", got)
	}
}

func assertJSONFilesValid(t *testing.T, root string) {
	t.Helper()
	err := filepath.WalkDir(root, func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		var value any
		if err := json.Unmarshal(data, &value); err != nil {
			t.Errorf("%s is invalid JSON: %v", path, err)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func assertDCClean(t *testing.T, path string) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := dc.Parse(string(data)); err != nil {
		t.Fatalf("parse starter: %v", err)
	}
	assertNoDiagnostics(t, dc.Check(string(data), path))
}

func assertNoDiagnostics(t *testing.T, diagnostics []types.Diagnostic) {
	t.Helper()
	for _, diagnostic := range diagnostics {
		t.Errorf("unexpected diagnostic: %+v", diagnostic)
	}
}
