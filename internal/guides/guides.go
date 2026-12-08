// Package guides embeds authoritative authoring guides for every built-in
// Artifact Studio artifact type.
package guides

import (
	"embed"
	"fmt"
	"strings"

	"github.com/artifact-studio/studio/internal/types"
)

//go:embed *.md
var guideFS embed.FS

// RequiredHeadings are the exact level-2 Markdown headings required in every
// built-in authoring guide (§12).
var RequiredHeadings = []string{
	"## Entry",
	"## Layout",
	"## Design system",
	"## Checks",
	"## Example",
}

// BuiltinTypes lists the nine built-in artifact type IDs with embedded guides.
var BuiltinTypes = []types.ArtifactTypeID{
	types.TypeData,
	types.TypeDesign,
	types.TypeDesignSystem,
	types.TypeDocs,
	types.TypeMotion,
	types.TypePage,
	types.TypeSheets,
	types.TypeSlides,
	types.TypeWhiteboard,
}

// ForType returns the embedded Markdown authoring guide for a built-in type.
func ForType(id types.ArtifactTypeID) (string, bool) {
	if id == "" {
		return "", false
	}
	data, err := guideFS.ReadFile(string(id) + ".md")
	if err != nil {
		return "", false
	}
	return string(data), true
}

// ForSpec returns the embedded Markdown guide for built-in types, or a
// structured guide using the same five sections for custom artifact types.
func ForSpec(spec *types.TypeSpec) string {
	if spec == nil {
		return ""
	}
	if guide, ok := ForType(spec.ID); ok {
		return guide
	}
	dsNote := "This custom type does not auto-install a project design system. You may still install one explicitly or define local styles."
	if spec.SupportsDS {
		dsNote = "When a project has a default design system, `project/tokens.css` and `project/design-system/tokens.css` are installed automatically on create. Reference semantic custom properties such as `var(--color-foreground)` and `var(--color-background)`."
	}
	return fmt.Sprintf(`# %s Artifact Guide

## Entry

- Marker file: `+"`%s`"+` (storage: `+"`%s`"+`).
- Main entry file for HTML-based custom types is `+"`index.html`"+` alongside `+"`.artifact.json`"+`.

## Layout

- Keep all local CSS, JavaScript, and image assets inside the artifact tree using relative paths.
- Previews render inside a sandboxed opaque-origin iframe (`+"`CSP: sandbox`"+`), so avoid `+"`localStorage`"+`, `+"`sessionStorage`"+`, and `+"`IndexedDB`"+`.

## Design system

%s

## Checks

- Every write via `+"`studio_publish`"+` or `+"`studio_edit`"+` runs conformance checks on the resulting version unless `+"`check: false`"+` is passed.
- Fix all reported errors before finishing.

## Example

`+"```html"+`
<!doctype html>
<html lang="en">
<head>
  <meta charset="utf-8">
  <title>%s</title>
</head>
<body>
  <main><h1>%s</h1></main>
</body>
</html>
`+"```"+`
`, spec.Name, spec.MarkerFile, spec.Storage, dsNote, strings.TrimSpace(spec.Name), strings.TrimSpace(spec.Name))
}
