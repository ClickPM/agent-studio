package registry_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/artifact-studio/studio/internal/conformance"
	"github.com/artifact-studio/studio/internal/registry"
	"github.com/artifact-studio/studio/internal/store"
	"github.com/artifact-studio/studio/internal/types"
)

func TestSupportsDesignSystemTypes(t *testing.T) {
	r := registry.NewRegistry()
	wantDS := map[types.ArtifactTypeID]bool{
		types.TypeData:         true,
		types.TypeDesign:       true,
		types.TypeDesignSystem: false,
		types.TypeDocs:         false,
		types.TypeMotion:       true,
		types.TypePage:         true,
		types.TypeSheets:       false,
		types.TypeSlides:       true,
		types.TypeWhiteboard:   false,
	}
	for id, want := range wantDS {
		spec, ok := r.Get(id)
		if !ok {
			t.Fatalf("missing type %s", id)
		}
		if spec.SupportsDS != want {
			t.Errorf("%s SupportsDS = %v, want %v", id, spec.SupportsDS, want)
		}
	}
}

func TestQuickstartIntentMappingAllTypes(t *testing.T) {
	cases := []struct {
		intent string
		want   types.ArtifactTypeID
	}{
		// Required §12 examples
		{"investor slide deck", types.TypeSlides},
		{"quarterly budget spreadsheet", types.TypeSheets},
		{"brand color tokens design system", types.TypeDesignSystem},
		{"animated product intro video", types.TypeMotion},
		// Remaining five types + additional phrasings
		{"brand design system", types.TypeDesignSystem},
		{"mobile checkout UI mockup artboard", types.TypeDesign},
		{"system architecture brainstorm flowchart whiteboard", types.TypeWhiteboard},
		{"product requirements specification document", types.TypeDocs},
		{"monthly revenue KPI analytics dashboard", types.TypeData},
		{"interactive marketing landing page website", types.TypePage},
		{"", types.TypeDesign},
	}

	r := registry.NewRegistry()
	for _, tc := range cases {
		t.Run(tc.intent, func(t *testing.T) {
			first := r.Quickstart(tc.intent, nil)
			second := r.Quickstart(tc.intent, nil)
			if first.TypeID != tc.want {
				t.Errorf("Quickstart(%q) = %s (score=%d reason=%q), want %s", tc.intent, first.TypeID, first.Score, first.Reason, tc.want)
			}
			if first.TypeID != second.TypeID || first.Score != second.Score || first.Reason != second.Reason {
				t.Errorf("Quickstart(%q) is not deterministic: %+v vs %+v", tc.intent, first, second)
			}
		})
	}
}

func TestStarterFilesPassCheckWithAndWithoutDS(t *testing.T) {
	// Generate a real DS from the design-system starter tokens.
	dsRoot := filepath.Join(t.TempDir(), "ds")
	if err := registry.Scaffold(types.TypeDesignSystem, dsRoot, "Brand DS"); err != nil {
		t.Fatal(err)
	}
	tokensJSON, err := os.ReadFile(filepath.Join(dsRoot, "project", "tokens.json"))
	if err != nil {
		t.Fatal(err)
	}
	generated, err := store.ComputeDesignSystemFiles(tokensJSON)
	if err != nil {
		t.Fatal(err)
	}
	genByPath := make(map[string][]byte, len(generated))
	for _, ch := range generated {
		genByPath[ch.Path] = ch.Content
	}
	installFiles, err := store.ComputeInstallDesignSystemFiles(genByPath["project/tokens.css"], genByPath["project/manifest.json"])
	if err != nil {
		t.Fatal(err)
	}

	r := registry.NewRegistry()
	for _, spec := range r.Builtins() {
		t.Run(string(spec.ID)+"/no_ds", func(t *testing.T) {
			root := filepath.Join(t.TempDir(), "plain")
			if err := r.Scaffold(spec.ID, root, "Starter "+spec.Name); err != nil {
				t.Fatal(err)
			}
			diags, err := conformance.CheckArtifact(root, spec.ID)
			if err != nil {
				t.Fatal(err)
			}
			for _, d := range diags {
				if d.Severity == "error" {
					t.Errorf("%s starter without DS failed check: %+v", spec.ID, d)
				}
			}
		})

		t.Run(string(spec.ID)+"/with_ds", func(t *testing.T) {
			root := filepath.Join(t.TempDir(), "branded")
			if err := r.Scaffold(spec.ID, root, "Branded "+spec.Name); err != nil {
				t.Fatal(err)
			}
			if spec.SupportsDS {
				for _, f := range installFiles {
					dst := filepath.Join(root, filepath.FromSlash(f.Path))
					if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
						t.Fatal(err)
					}
					if err := os.WriteFile(dst, f.Content, 0o644); err != nil {
						t.Fatal(err)
					}
				}
			}
			diags, err := conformance.CheckArtifact(root, spec.ID)
			if err != nil {
				t.Fatal(err)
			}
			if len(diags) != 0 {
				t.Errorf("%s starter with DS produced diagnostics: %+v", spec.ID, diags)
			}
		})
	}
}
