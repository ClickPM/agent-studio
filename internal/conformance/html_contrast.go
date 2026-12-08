package conformance

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/artifact-studio/studio/internal/types"
	"golang.org/x/net/html"
)

var (
	cssCustomPropDeclPattern = regexp.MustCompile(`(--[a-zA-Z0-9_-]+)\s*:\s*([^;{}]+)`)
	cssVarCallPattern        = regexp.MustCompile(`^var\(\s*(--[a-zA-Z0-9_-]+)\s*(?:,\s*(.+))?\)$`)
	cssCommentPattern        = regexp.MustCompile(`/\*[\s\S]*?\*/`)
	styleBlockPattern        = regexp.MustCompile(`(?is)<style\b[^>]*>([\s\S]*?)</style>`)
)

// checkHTMLContrast evaluates foreground/background pairs declared together in
// CSS rule blocks or inline style attributes across matching HTML files,
// resolving installed design-system CSS variables when present.
func checkHTMLContrast(rootDir string, match func(rel string) bool) []types.Diagnostic {
	tokenVars := loadInstalledTokenVars(rootDir)
	var diagnostics []types.Diagnostic
	_ = filepath.WalkDir(rootDir, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil || entry.IsDir() || entry.Type()&os.ModeSymlink != 0 {
			return nil
		}
		rel := relativeFile(rootDir, path)
		if !match(rel) {
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return nil
		}
		source := string(data)
		diagnostics = append(diagnostics, checkStyleBlocksContrast(source, rel, tokenVars)...)
		diagnostics = append(diagnostics, checkInlineStylesContrast(source, rel, tokenVars)...)
		return nil
	})
	return diagnostics
}

func loadInstalledTokenVars(rootDir string) map[string]string {
	vars := make(map[string]string)
	for _, candidate := range []string{"project/design-system/tokens.css", "project/tokens.css"} {
		data, err := os.ReadFile(filepath.Join(rootDir, filepath.FromSlash(candidate)))
		if err != nil {
			continue
		}
		// Prefer the first :root / light declaration block so dark-mode overrides
		// do not clobber light-mode defaults during static analysis.
		css := cssCommentPattern.ReplaceAllString(string(data), "")
		rootScope := extractDefaultThemeCSS(css)
		for _, m := range cssCustomPropDeclPattern.FindAllStringSubmatch(rootScope, -1) {
			name := strings.TrimSpace(m[1])
			val := strings.TrimSpace(m[2])
			if _, exists := vars[name]; !exists {
				vars[name] = val
			}
		}
		if len(vars) > 0 {
			return vars
		}
	}
	return vars
}

func extractDefaultThemeCSS(css string) string {
	var b strings.Builder
	for i := 0; i < len(css); i++ {
		if css[i] != '{' {
			continue
		}
		end := matchingBrace(css, i, '{', '}')
		if end < 0 {
			break
		}
		headerStart := strings.LastIndexAny(css[:i], "};") + 1
		selector := strings.TrimSpace(css[headerStart:i])
		if strings.HasPrefix(selector, "@") {
			// Skip @media blocks (e.g. prefers-color-scheme: dark).
			i = end
			continue
		}
		if strings.Contains(selector, ":root") || strings.Contains(selector, `data-theme="light"`) {
			b.WriteString(css[i+1 : end])
			b.WriteByte('\n')
		}
		i = end
	}
	if b.Len() > 0 {
		return b.String()
	}
	return css
}

func checkStyleBlocksContrast(source, rel string, tokenVars map[string]string) []types.Diagnostic {
	var diagnostics []types.Diagnostic
	for _, match := range styleBlockPattern.FindAllStringSubmatchIndex(source, -1) {
		bodyStart, bodyEnd := match[2], match[3]
		css := source[bodyStart:bodyEnd]
		for i := 0; i < len(css); i++ {
			if css[i] != '{' {
				continue
			}
			end := matchingBrace(css, i, '{', '}')
			if end < 0 {
				break
			}
			headerStart := strings.LastIndexAny(css[:i], "};") + 1
			selector := strings.TrimSpace(css[headerStart:i])
			if strings.HasPrefix(selector, "@") {
				// Descend into nested rules inside @media/@supports instead of skipping.
				continue
			}
			block := css[i+1 : end]
			if diag, ok := evaluateDeclarationsContrast(block, source, bodyStart+i+1, rel, tokenVars); ok {
				diagnostics = append(diagnostics, diag)
			}
			i = end
		}
	}
	return diagnostics
}

func checkInlineStylesContrast(source, rel string, tokenVars map[string]string) []types.Diagnostic {
	var diagnostics []types.Diagnostic
	tokenizer := html.NewTokenizer(strings.NewReader(source))
	offset := 0
	for {
		tokenType := tokenizer.Next()
		raw := tokenizer.Raw()
		start := offset
		offset += len(raw)
		if tokenType == html.ErrorToken {
			break
		}
		if tokenType != html.StartTagToken && tokenType != html.SelfClosingTagToken {
			continue
		}
		token := tokenizer.Token()
		styleVal, ok := attr(token, "style")
		if !ok || strings.TrimSpace(styleVal) == "" {
			continue
		}
		if diag, found := evaluateDeclarationsContrast(styleVal, source, start, rel, tokenVars); found {
			diagnostics = append(diagnostics, diag)
		}
	}
	return diagnostics
}

func evaluateDeclarationsContrast(decls, fullSource string, sourceOffset int, rel string, tokenVars map[string]string) (types.Diagnostic, bool) {
	cleaned := cssCommentPattern.ReplaceAllString(decls, "")
	var fgRaw, bgRaw, fontSizeRaw, fontWeightRaw string
	for _, part := range strings.Split(cleaned, ";") {
		colon := strings.IndexByte(part, ':')
		if colon < 0 {
			continue
		}
		prop := strings.ToLower(strings.TrimSpace(part[:colon]))
		val := strings.TrimSpace(part[colon+1:])
		val = strings.TrimSpace(strings.TrimSuffix(val, "!important"))
		switch prop {
		case "color":
			fgRaw = val
		case "background-color":
			bgRaw = val
		case "background":
			if bgRaw == "" {
				bgRaw = val
			}
		case "font-size":
			fontSizeRaw = val
		case "font-weight":
			fontWeightRaw = val
		}
	}
	if fgRaw == "" || bgRaw == "" {
		return types.Diagnostic{}, false
	}
	fg, ok := resolveCSSColor(fgRaw, tokenVars, 0)
	if !ok {
		return types.Diagnostic{}, false
	}
	bg, ok := resolveCSSColor(bgRaw, tokenVars, 0)
	if !ok {
		return types.Diagnostic{}, false
	}
	threshold := 4.5
	sizeLabel := "normal"
	if isLargeText(fontSizeRaw, fontWeightRaw) {
		threshold = 3.0
		sizeLabel = "large"
	}
	ratio := contrastRatio(fg, bg)
	if ratio >= threshold {
		return types.Diagnostic{}, false
	}
	line, column := sourcePosition(fullSource, sourceOffset)
	return types.Diagnostic{
		Code:     "contrast.below_aa",
		Severity: "warning",
		File:     rel,
		Line:     line,
		Column:   column,
		Message:  fmt.Sprintf("contrast ratio %.2f:1 (%s on %s) is below the %.1f:1 %s-text WCAG AA threshold", ratio, fgRaw, bgRaw, threshold, sizeLabel),
		Fix:      "Use higher-contrast design-system foreground and background tokens that meet WCAG 2.1 AA.",
	}, true
}

func resolveCSSColor(value string, tokenVars map[string]string, depth int) (rgb, bool) {
	if depth > 4 {
		return rgb{}, false
	}
	value = strings.TrimSpace(value)
	lower := strings.ToLower(value)
	if value == "" || strings.Contains(lower, "gradient(") || strings.Contains(lower, "url(") || lower == "transparent" || lower == "inherit" || lower == "currentcolor" {
		return rgb{}, false
	}
	if m := cssVarCallPattern.FindStringSubmatch(value); m != nil {
		if resolved, ok := tokenVars[m[1]]; ok && resolved != "" {
			if c, ok := resolveCSSColor(resolved, tokenVars, depth+1); ok {
				return c, true
			}
		}
		if len(m) > 2 && strings.TrimSpace(m[2]) != "" {
			return resolveCSSColor(strings.TrimSpace(m[2]), tokenVars, depth+1)
		}
		return rgb{}, false
	}
	c, err := parseColor(value)
	if err != nil {
		return rgb{}, false
	}
	return c, true
}

func isLargeText(fontSize, fontWeight string) bool {
	px, ok := parseFontSizePx(fontSize)
	if !ok {
		return false
	}
	if px >= 24 {
		return true
	}
	bold := strings.EqualFold(strings.TrimSpace(fontWeight), "bold")
	if !bold {
		if w, err := strconv.Atoi(strings.TrimSpace(fontWeight)); err == nil && w >= 700 {
			bold = true
		}
	}
	return bold && px >= 18.66
}

func parseFontSizePx(raw string) (float64, bool) {
	raw = strings.ToLower(strings.TrimSpace(raw))
	switch {
	case strings.HasSuffix(raw, "px"):
		v, err := strconv.ParseFloat(strings.TrimSuffix(raw, "px"), 64)
		return v, err == nil
	case strings.HasSuffix(raw, "rem"):
		v, err := strconv.ParseFloat(strings.TrimSuffix(raw, "rem"), 64)
		return v * 16, err == nil
	case strings.HasSuffix(raw, "pt"):
		v, err := strconv.ParseFloat(strings.TrimSuffix(raw, "pt"), 64)
		return v * 96 / 72, err == nil
	default:
		return 0, false
	}
}
