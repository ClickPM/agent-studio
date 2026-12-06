package store

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/agent-studio/studio/internal/types"
)

// GenerateDesignSystem reads project/tokens.json and transactionally refreshes
// tokens.css, manifest.json, and DESIGN.md. All content is generated before any
// destination is replaced, and prior files are restored if a rename fails.
func (s *Store) GenerateDesignSystem(dsRoot string) error {
	if strings.TrimSpace(dsRoot) == "" {
		return errors.New("store: design-system root is empty")
	}
	projectDir := filepath.Join(dsRoot, "project")
	tokensPath := filepath.Join(projectDir, "tokens.json")
	data, err := os.ReadFile(tokensPath)
	if err != nil {
		return fmt.Errorf("store: read design-system tokens: %w", err)
	}
	var tokens map[string]any
	if err := json.Unmarshal(data, &tokens); err != nil {
		return fmt.Errorf("store: parse design-system tokens: %w", err)
	}
	themes, ok := tokens["themes"].(map[string]any)
	if !ok || len(themes) == 0 {
		return errors.New("store: tokens.json must declare at least one theme")
	}
	for name, value := range themes {
		if _, ok := value.(map[string]any); !ok {
			return fmt.Errorf("store: theme %q must be an object", name)
		}
	}
	css := generateTokensCSS(tokens, themes)
	name, _ := tokens["name"].(string)
	if name == "" {
		name = "Design System"
	}
	themeNames := sortedKeys(themes)
	checksum := sha256.Sum256(data)
	manifest := map[string]any{
		"version": 1, "name": name, "tokens": "tokens.json", "css": "tokens.css", "designMd": "DESIGN.md",
		"themes": themeNames, "tokensSha256": hex.EncodeToString(checksum[:]), "generatedBy": "agent-studio",
	}
	manifestJSON, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return err
	}
	files := []scaffoldOutput{
		{path: filepath.Join(projectDir, "tokens.css"), data: []byte(css)},
		{path: filepath.Join(projectDir, "manifest.json"), data: append(manifestJSON, '\n')},
		{path: filepath.Join(projectDir, "DESIGN.md"), data: []byte(generateDesignMD(name, themes, themeNames))},
	}
	if err := writeFilesTransactionally(files); err != nil {
		return fmt.Errorf("store: generate design system: %w", err)
	}
	return nil
}

// InstallDesignSystem copies generated tokens.css and manifest.json into the
// target artifact, mirrors tokens.css at the project root for template imports,
// and records the source design-system ID in SQLite.
func (s *Store) InstallDesignSystem(dsArtifact, targetArtifact *types.Artifact) error {
	if dsArtifact == nil || targetArtifact == nil {
		return errors.New("store: source and target artifacts are required")
	}
	if dsArtifact.Type != types.TypeDesignSystem {
		return errors.New("store: source artifact is not a design-system")
	}
	if dsArtifact.ID == "" || targetArtifact.ID == "" {
		return errors.New("store: source and target IDs are required")
	}
	if dsArtifact.ID == targetArtifact.ID {
		return errors.New("store: cannot install a design system into itself")
	}
	sourceDir := filepath.Join(dsArtifact.RootDir, "project")
	targetDir := filepath.Join(targetArtifact.RootDir, "project", "design-system")
	outputs := make([]scaffoldOutput, 0, 3)
	for _, name := range []string{"tokens.css", "manifest.json"} {
		data, err := os.ReadFile(filepath.Join(sourceDir, name))
		if err != nil {
			return fmt.Errorf("store: read generated %s (run GenerateDesignSystem first): %w", name, err)
		}
		outputs = append(outputs, scaffoldOutput{path: filepath.Join(targetDir, name), data: data})
		if name == "tokens.css" {
			// Artifact templates use both ./tokens.css and ../tokens.css, while
			// design-system documentation points at ./design-system/tokens.css.
			// Keep every entry point byte-for-byte identical.
			outputs = append(outputs, scaffoldOutput{path: filepath.Join(targetArtifact.RootDir, "project", "tokens.css"), data: data})
		}
	}
	if err := writeFilesTransactionally(outputs); err != nil {
		return fmt.Errorf("store: install design-system files: %w", err)
	}
	result, err := s.db.Exec(`UPDATE artifacts SET design_system_id=?,updated_at=? WHERE id=?`, dsArtifact.ID, formatTime(time.Now().UTC()), targetArtifact.ID)
	if err != nil {
		return fmt.Errorf("store: record design-system installation: %w", err)
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if affected == 0 {
		return sql.ErrNoRows
	}
	targetArtifact.DesignSystemID = dsArtifact.ID
	targetArtifact.UpdatedAt = time.Now().UTC()
	return nil
}

type scaffoldOutput struct {
	path string
	data []byte
}

func writeFilesTransactionally(outputs []scaffoldOutput) error {
	type stagedFile struct {
		output    scaffoldOutput
		temp      string
		mode      os.FileMode
		old       []byte
		existed   bool
		committed bool
	}
	staged := make([]stagedFile, 0, len(outputs))
	rollback := func() {
		for index := len(staged) - 1; index >= 0; index-- {
			item := staged[index]
			if item.temp != "" {
				_ = os.Remove(item.temp)
			}
			if item.committed {
				if item.existed {
					_ = atomicWriteFile(item.output.path, item.old, item.mode)
				} else {
					_ = os.Remove(item.output.path)
				}
			}
		}
	}
	for _, output := range outputs {
		if err := os.MkdirAll(filepath.Dir(output.path), 0o755); err != nil {
			rollback()
			return err
		}
		item := stagedFile{output: output, mode: 0o644}
		if info, err := os.Stat(output.path); err == nil {
			item.existed = true
			item.mode = info.Mode().Perm()
			item.old, err = os.ReadFile(output.path)
			if err != nil {
				rollback()
				return err
			}
		} else if !os.IsNotExist(err) {
			rollback()
			return err
		}
		file, err := os.CreateTemp(filepath.Dir(output.path), ".studio-stage-*")
		if err != nil {
			rollback()
			return err
		}
		item.temp = file.Name()
		staged = append(staged, item)
		if err := file.Chmod(item.mode); err != nil {
			_ = file.Close()
			rollback()
			return err
		}
		if _, err := file.Write(output.data); err != nil {
			_ = file.Close()
			rollback()
			return err
		}
		if err := file.Sync(); err != nil {
			_ = file.Close()
			rollback()
			return err
		}
		if err := file.Close(); err != nil {
			rollback()
			return err
		}
	}
	for index := range staged {
		if err := os.Rename(staged[index].temp, staged[index].output.path); err != nil {
			rollback()
			return err
		}
		staged[index].temp = ""
		// From this point the destination has changed and must be restored if a
		// later rename fails.
		staged[index].committed = true
	}
	return nil
}

func sortedKeys(object map[string]any) []string {
	keys := make([]string, 0, len(object))
	for key := range object {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

func generateTokensCSS(tokens map[string]any, themes map[string]any) string {
	var b strings.Builder
	b.WriteString("/* Generated by Agent Studio. Edit project/tokens.json, not this file. */\n")
	light := lookupThemeFold(themes, "light")
	if light == nil {
		light, _ = themes[sortedKeys(themes)[0]].(map[string]any)
	}
	if declarations := cssDeclarations(light); declarations != "" {
		b.WriteString(":root, [data-theme=\"light\"] {\n")
		b.WriteString(declarations)
		b.WriteString("}\n")
	}
	for _, name := range sortedKeys(themes) {
		if strings.EqualFold(name, "light") {
			continue
		}
		declarations := cssDeclarations(themes[name])
		if declarations == "" {
			continue
		}
		fmt.Fprintf(&b, "[data-theme=%q] {\n%s}\n", name, declarations)
	}
	dark := lookupThemeFold(themes, "dark")
	if dark != nil && light != nil {
		fmt.Fprintf(&b, "@media (prefers-color-scheme: dark) {\n  :root:not([data-theme=\"light\"]) {\n%s  }\n}\n", indentCSS(cssDeclarations(dark), "  "))
	}
	if metadata, ok := tokens["metadata"].(map[string]any); ok {
		// Metadata is intentionally not emitted as CSS custom properties; the
		// canonical copy remains in tokens.json and manifest.json.
		_ = metadata
	}
	return b.String()
}

func cssDeclarations(theme any) string {
	object, ok := theme.(map[string]any)
	if !ok {
		return ""
	}
	var b strings.Builder
	for _, group := range sortedKeys(object) {
		values, ok := object[group].(map[string]any)
		if !ok {
			continue
		}
		for _, key := range sortedKeys(values) {
			value, ok := cssTokenValue(values[key])
			if !ok {
				continue
			}
			fmt.Fprintf(&b, "  --%s: %s;\n", cssVariableName(group, key), value)
		}
	}
	return b.String()
}

func cssVariableName(group, key string) string {
	identifier := cssIdentifier(key)
	switch strings.ToLower(group) {
	case "typography", "type":
		if strings.HasPrefix(identifier, "font-") {
			return identifier
		}
		if strings.HasPrefix(identifier, "line-height") {
			return identifier
		}
		return "font-" + identifier
	case "colors", "color":
		return "color-" + identifier
	case "radii", "radius":
		return "radius-" + identifier
	case "shadows", "shadow":
		return "shadow-" + identifier
	default:
		return cssIdentifier(group) + "-" + identifier
	}
}

func cssGroupName(group string) string {
	switch strings.ToLower(group) {
	case "colors", "color":
		return "color"
	case "typography", "type":
		return "font"
	case "radii", "radius":
		return "radius"
	case "shadows", "shadow":
		return "shadow"
	default:
		return cssIdentifier(group)
	}
}

func cssIdentifier(value string) string {
	var b strings.Builder
	for _, char := range value {
		if char >= 'A' && char <= 'Z' {
			if b.Len() > 0 && !strings.HasSuffix(b.String(), "-") {
				b.WriteByte('-')
			}
			b.WriteRune(char + ('a' - 'A'))
			continue
		}
		if (char >= 'a' && char <= 'z') || (char >= '0' && char <= '9') || char == '-' || char == '_' {
			b.WriteRune(char)
		} else {
			b.WriteByte('-')
		}
	}
	return strings.Trim(b.String(), "-")
}

func cssTokenValue(value any) (string, bool) {
	switch typed := value.(type) {
	case string:
		if strings.TrimSpace(typed) == "" {
			return "", false
		}
		return typed, true
	case float64, json.Number, bool:
		return fmt.Sprint(typed), true
	default:
		return "", false
	}
}

func indentCSS(value, prefix string) string {
	lines := strings.Split(strings.TrimSuffix(value, "\n"), "\n")
	for index := range lines {
		if lines[index] != "" {
			lines[index] = prefix + lines[index]
		}
	}
	return strings.Join(lines, "\n") + "\n"
}

func lookupThemeFold(themes map[string]any, name string) map[string]any {
	for key, value := range themes {
		if strings.EqualFold(key, name) {
			object, _ := value.(map[string]any)
			return object
		}
	}
	return nil
}

func generateDesignMD(name string, themes map[string]any, themeNames []string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "---\nname: %s\ngenerated-by: agent-studio\n---\n\n# %s — Design System\n\n", name, name)
	b.WriteString("## Brand & Style\n\nThis document is generated from `tokens.json`. Keep the token file as the source of truth and regenerate this document after changes.\n\n")
	b.WriteString("## Colors\n\n")
	for _, theme := range themeNames {
		object, _ := themes[theme].(map[string]any)
		colors, _ := object["colors"].(map[string]any)
		fmt.Fprintf(&b, "### %s theme\n\n| Token | Value |\n|---|---|\n", strings.Title(theme))
		for _, key := range sortedKeys(colors) {
			fmt.Fprintf(&b, "| `%s` | `%v` |\n", markdownCell(key), markdownCell(fmt.Sprint(colors[key])))
		}
		b.WriteString("\n")
	}
	b.WriteString("## Typography\n\n")
	for _, theme := range themeNames {
		object, _ := themes[theme].(map[string]any)
		typography, _ := object["typography"].(map[string]any)
		if len(typography) == 0 {
			continue
		}
		fmt.Fprintf(&b, "### %s theme\n\n| Token | Value |\n|---|---|\n", strings.Title(theme))
		for _, key := range sortedKeys(typography) {
			fmt.Fprintf(&b, "| `%s` | `%v` |\n", markdownCell(key), markdownCell(fmt.Sprint(typography[key])))
		}
		b.WriteString("\n")
	}
	b.WriteString("## Layout & Spacing\n\nUse spacing tokens rather than arbitrary pixel values.\n\n")
	b.WriteString("## Elevation & Depth\n\nUse shadow tokens for surfaces that need separation from the canvas.\n\n")
	b.WriteString("## Shapes\n\nUse radius tokens consistently for controls, cards, and overlays.\n\n")
	b.WriteString("## Components\n\n- Buttons use the primary color token and a medium radius.\n- Inputs and cards use border, surface, and spacing tokens.\n- Icon-only controls require an accessible `aria-label`.\n\n")
	b.WriteString("## Usage\n\n```html\n<link rel=\"stylesheet\" href=\"./design-system/tokens.css\">\n<button style=\"background: var(--color-primary)\">Continue</button>\n```\n\nSwitch themes with `data-theme=\"light\"` or `data-theme=\"dark\"` on a container.\n")
	return b.String()
}

func markdownCell(value string) string {
	value = strings.ReplaceAll(value, "|", `\|`)
	value = strings.ReplaceAll(value, "\n", " ")
	return value
}
