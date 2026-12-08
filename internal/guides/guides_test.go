package guides_test

import (
	"strings"
	"testing"

	"github.com/artifact-studio/studio/internal/guides"
	"github.com/artifact-studio/studio/internal/registry"
	"github.com/artifact-studio/studio/internal/types"
)

func TestBuiltinGuidesHaveRequiredHeadings(t *testing.T) {
	builtins := registry.NewRegistry().Builtins()
	if len(builtins) != len(guides.BuiltinTypes) {
		t.Fatalf("registry has %d built-ins, guides lists %d", len(builtins), len(guides.BuiltinTypes))
	}
	for _, spec := range builtins {
		t.Run(string(spec.ID), func(t *testing.T) {
			content, ok := guides.ForType(spec.ID)
			if !ok {
				t.Fatalf("missing embedded guide for %s", spec.ID)
			}
			assertHasAllHeadingsWithContent(t, string(spec.ID), content)
		})
	}
}

func TestForSpecCustomFallbackHasRequiredHeadings(t *testing.T) {
	spec := &types.TypeSpec{
		ID:         "custom-quiz",
		Name:       "Custom Quiz",
		Storage:    types.StorageFiles,
		MarkerFile: ".artifact.json",
		SupportsDS: true,
		Custom:     true,
	}
	content := guides.ForSpec(spec)
	assertHasAllHeadingsWithContent(t, "custom-quiz", content)
}

func assertHasAllHeadingsWithContent(t *testing.T, name, content string) {
	t.Helper()
	lines := strings.Split(strings.ReplaceAll(content, "\r\n", "\n"), "\n")
	positions := make(map[string]int, len(guides.RequiredHeadings))
	for i, line := range lines {
		for _, heading := range guides.RequiredHeadings {
			if line == heading {
				if _, dup := positions[heading]; dup {
					t.Errorf("%s guide repeats heading %q", name, heading)
				}
				positions[heading] = i
			}
		}
	}
	for idx, heading := range guides.RequiredHeadings {
		pos, ok := positions[heading]
		if !ok {
			t.Errorf("%s guide missing exact heading %q", name, heading)
			continue
		}
		end := len(lines)
		if idx+1 < len(guides.RequiredHeadings) {
			if nextPos, ok := positions[guides.RequiredHeadings[idx+1]]; ok && nextPos > pos {
				end = nextPos
			}
		}
		body := strings.TrimSpace(strings.Join(lines[pos+1:end], "\n"))
		if body == "" {
			t.Errorf("%s guide has empty section under %q", name, heading)
		}
	}
}
