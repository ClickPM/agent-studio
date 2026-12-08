package conformance

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/artifact-studio/studio/internal/types"
)

type tokenPair struct {
	name, theme, foreground, background, size string
}

func checkDesignSystem(rootDir string) ([]types.Diagnostic, error) {
	path := filepath.Join(rootDir, "project", "tokens.json")
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("design-system tokens: %w", err)
	}
	var document map[string]any
	decoder := json.NewDecoder(strings.NewReader(string(data)))
	decoder.UseNumber()
	if err := decoder.Decode(&document); err != nil {
		return []types.Diagnostic{{Code: "tokens.invalid_json", Severity: "error", File: "project/tokens.json", Message: "invalid tokens.json: " + err.Error()}}, nil
	}
	if document == nil {
		return []types.Diagnostic{{Code: "tokens.invalid_json", Severity: "error", File: "project/tokens.json", Message: "tokens.json must contain a JSON object"}}, nil
	}
	themes, _ := document["themes"].(map[string]any)
	pairs := extractTokenPairs(document["contrastPairs"], document["pairs"])
	var diagnostics []types.Diagnostic
	for _, pair := range pairs {
		themeName := pair.theme
		if themeName == "" {
			themeName = "light"
		}
		theme := lookupFold(themes, themeName)
		if theme == nil {
			diagnostics = append(diagnostics, contrastDiagnostic(pair.name, "contrast.invalid_pair", fmt.Sprintf("theme %q is not declared", themeName), "Declare the theme in tokens.json or correct the pair's theme."))
			continue
		}
		foreground, err := resolveTokenColor(theme, pair.foreground)
		if err != nil {
			diagnostics = append(diagnostics, contrastDiagnostic(pair.name, "contrast.invalid_pair", "invalid foreground: "+err.Error(), "Use a supported CSS color or a dotted token path."))
			continue
		}
		background, err := resolveTokenColor(theme, pair.background)
		if err != nil {
			diagnostics = append(diagnostics, contrastDiagnostic(pair.name, "contrast.invalid_pair", "invalid background: "+err.Error(), "Use a supported CSS color or a dotted token path."))
			continue
		}
		ratio := contrastRatio(foreground, background)
		threshold := 4.5
		size := strings.ToLower(pair.size)
		if size == "large" || size == "lg" || size == "heading" || size == "display" {
			threshold = 3.0
		}
		if ratio < threshold {
			diagnostics = append(diagnostics, contrastDiagnostic(pair.name, "contrast.below_aa",
				fmt.Sprintf("contrast ratio %.2f:1 is below the %.1f:1 %s-text WCAG AA threshold", ratio, threshold, size),
				"Adjust the foreground/background tokens until the declared pair meets WCAG 2.1 AA."))
		}
	}
	return diagnostics, nil
}

func contrastDiagnostic(name, code, message, fix string) types.Diagnostic {
	if name != "" {
		message = name + ": " + message
	}
	return types.Diagnostic{Code: code, Severity: "error", File: "project/tokens.json", Message: message, Fix: fix}
}

func extractTokenPairs(values ...any) []tokenPair {
	var out []tokenPair
	for _, value := range values {
		switch typed := value.(type) {
		case []any:
			for _, item := range typed {
				if pair, ok := tokenPairFromMap(item); ok {
					out = append(out, pair)
				}
			}
		case map[string]any:
			keys := make([]string, 0, len(typed))
			for key := range typed {
				keys = append(keys, key)
			}
			// Stable output without pulling in a sort solely for this small map.
			for i := 0; i < len(keys); i++ {
				for j := i + 1; j < len(keys); j++ {
					if keys[j] < keys[i] {
						keys[i], keys[j] = keys[j], keys[i]
					}
				}
			}
			for _, key := range keys {
				item := typed[key]
				if pair, ok := tokenPairFromMap(item); ok {
					if pair.name == "" {
						pair.name = key
					}
					out = append(out, pair)
					continue
				}
				// Also accept contrastPairs: { light: { body: { fg, bg } } }.
				if nested, ok := item.(map[string]any); ok {
					for nestedKey, nestedValue := range nested {
						if pair, ok := tokenPairFromMap(nestedValue); ok {
							if pair.theme == "" {
								pair.theme = key
							}
							if pair.name == "" {
								pair.name = nestedKey
							}
							out = append(out, pair)
						}
					}
				}
			}
		}
	}
	return out
}

func tokenPairFromMap(value any) (tokenPair, bool) {
	object, ok := value.(map[string]any)
	if !ok {
		return tokenPair{}, false
	}
	foreground := stringValue(object["foreground"])
	if foreground == "" {
		foreground = stringValue(object["fg"])
	}
	background := stringValue(object["background"])
	if background == "" {
		background = stringValue(object["bg"])
	}
	if foreground == "" || background == "" {
		return tokenPair{}, false
	}
	return tokenPair{
		name: stringValue(object["name"]), theme: stringValue(object["theme"]),
		foreground: foreground, background: background, size: stringValue(object["size"]),
	}, true
}

func stringValue(value any) string {
	text, _ := value.(string)
	return strings.TrimSpace(text)
}

func lookupFold(object map[string]any, key string) map[string]any {
	for candidate, value := range object {
		if strings.EqualFold(candidate, key) {
			result, _ := value.(map[string]any)
			return result
		}
	}
	return nil
}

func resolveTokenColor(theme map[string]any, reference string) (rgb, error) {
	reference = strings.TrimSpace(reference)
	if color, err := parseColor(reference); err == nil {
		return color, nil
	}
	path := strings.TrimPrefix(reference, "$.")
	if strings.HasPrefix(path, "themes.") {
		parts := strings.Split(path, ".")
		if len(parts) >= 3 {
			path = strings.Join(parts[2:], ".")
		}
	}
	parts := strings.Split(path, ".")
	var current any = theme
	if parts[0] == "colors" {
		current = theme["colors"]
		parts = parts[1:]
	} else if parts[0] == "color" {
		current = theme["colors"]
		parts = parts[1:]
	}
	for _, part := range parts {
		object, ok := current.(map[string]any)
		if !ok {
			return rgb{}, fmt.Errorf("unresolved token path %q", reference)
		}
		current = object[part]
	}
	text, ok := current.(string)
	if !ok {
		return rgb{}, fmt.Errorf("token %q does not resolve to a color string", reference)
	}
	return parseColor(text)
}
