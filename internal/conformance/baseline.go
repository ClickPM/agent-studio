package conformance

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/artifact-studio/studio/internal/types"
	"golang.org/x/net/html"
)

var (
	transitionPattern = regexp.MustCompile(`(?i)\btransition(?:-property)?\s*:\s*([^;{}]+)`)
	durationPattern   = regexp.MustCompile(`(?i)(?:^|[\s,])([0-9]*\.?[0-9]+)(ms|s)\b`)
	viewportPattern   = regexp.MustCompile(`(?i)\b100vh\b|\bh-screen\b`)
	layoutProperty    = regexp.MustCompile(`(?i)(?:^|[\s,])(?:width|height|top|left|right|bottom|margin(?:-[a-z]+)?|padding(?:-[a-z]+)?)(?:[\s,:;}]|$)`)
	keyframesPattern  = regexp.MustCompile(`(?i)@(?:-webkit-)?keyframes\s+[a-z0-9_-]+\s*\{`)
	colorInGradient   = regexp.MustCompile(`(?i)#[0-9a-f]{3,8}\b|\b(?:rgb|hsl)a?\([^)]*\)|\b(?:purple|rebeccapurple|violet|indigo|magenta|fuchsia|red|green|blue|white|black)\b`)
)

type tagRange struct {
	start, end  int
	intentional bool
}

func checkBaseline(rootDir string, config allowlist) []types.Diagnostic {
	var diagnostics []types.Diagnostic
	_ = filepath.WalkDir(rootDir, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil || entry.IsDir() || entry.Type()&os.ModeSymlink != 0 || !strings.HasSuffix(strings.ToLower(entry.Name()), ".dc.html") {
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return nil
		}
		rel := relativeFile(rootDir, path)
		source := string(data)
		ranges := collectTagRanges(source)
		diagnostics = append(diagnostics, checkCSS(source, rel, ranges, config)...)
		diagnostics = append(diagnostics, checkAccessibility(source, rel)...)
		return nil
	})
	return diagnostics
}

func collectTagRanges(source string) []tagRange {
	tokenizer := html.NewTokenizer(strings.NewReader(source))
	offset := 0
	var ranges []tagRange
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
		_, intentional := attr(token, "data-motion-intentional")
		ranges = append(ranges, tagRange{start: start, end: offset, intentional: intentional})
	}
	return ranges
}

func motionIntentional(ranges []tagRange, offset int, source string) bool {
	for _, candidate := range ranges {
		if candidate.start <= offset && offset < candidate.end {
			return candidate.intentional
		}
	}
	// A global stylesheet can opt in with an explicit comment. This is useful
	// for keyframe-driven motion that is intentionally attached to many nodes.
	lineStart := strings.LastIndex(source[:offset], "\n") + 1
	lineEnd := strings.IndexByte(source[offset:], '\n')
	if lineEnd < 0 {
		lineEnd = len(source)
	} else {
		lineEnd += offset
	}
	return strings.Contains(source[lineStart:lineEnd], "data-motion-intentional")
}

func checkCSS(source, file string, ranges []tagRange, config allowlist) []types.Diagnostic {
	var diagnostics []types.Diagnostic
	add := func(code string, offset int, message, fix string) {
		line, column := sourcePosition(source, offset)
		diagnostics = append(diagnostics, types.Diagnostic{Code: code, Severity: "warning", File: file, Line: line, Column: column, Message: message, Fix: fix})
	}
	for _, match := range transitionPattern.FindAllStringSubmatchIndex(source, -1) {
		declaration := source[match[2]:match[3]]
		if layoutProperty.MatchString(declaration) {
			add("baseline.layout_animation", match[0], "transition animates a layout property", "Animate transform or opacity instead of width, height, position, margin, or padding.")
		}
		for _, duration := range durationPattern.FindAllStringSubmatch(declaration, -1) {
			seconds, ok := durationSeconds(duration[1], duration[2])
			if ok && seconds > 0.2 && !motionIntentional(ranges, match[0], source) {
				add("baseline.slow_transition", match[0], fmt.Sprintf("interaction transition is %s%s, above the 200ms baseline", duration[1], duration[2]), "Keep transitions at or below 200ms, or add data-motion-intentional to the animated element.")
			}
		}
	}
	for _, match := range keyframesPattern.FindAllStringIndex(source, -1) {
		body, ok := bracedBody(source, match[1]-1)
		if ok && layoutProperty.MatchString(body) {
			add("baseline.layout_animation", match[0], "keyframes animate a layout property", "Prefer transform-based keyframes to avoid layout and paint on every frame.")
		}
	}
	for _, match := range gradientPattern.FindAllStringIndex(source, -1) {
		end := matchingParen(source, match[1]-1)
		if end < 0 {
			continue
		}
		gradient := source[match[0] : end+1]
		colors := colorInGradient.FindAllString(gradient, -1)
		distinct := map[string]bool{}
		purple := false
		for _, literal := range colors {
			distinct[normalizeColorLiteral(literal)] = true
			if strings.Contains(strings.ToLower(literal), "purple") || strings.Contains(strings.ToLower(literal), "violet") || strings.Contains(strings.ToLower(literal), "indigo") || strings.Contains(strings.ToLower(literal), "magenta") || strings.Contains(strings.ToLower(literal), "fuchsia") {
				purple = true
			} else if color, err := parseColor(literal); err == nil && isPurple(color) {
				purple = true
			}
		}
		if purple || len(distinct) >= 3 {
			allAllowed := len(colors) > 0
			for _, literal := range colors {
				if !allowedColor(config, file, literal) {
					allAllowed = false
					break
				}
			}
			if allAllowed {
				continue
			}
			add("baseline.unrequested_gradient", match[0], "purple or multicolor gradient is not backed by a design decision", "Use a restrained token-based surface, or explicitly allow every gradient color in _ds_conformance.json.")
		}
	}
	for _, match := range viewportPattern.FindAllStringIndex(source, -1) {
		add("baseline.fixed_viewport", match[0], "fixed 100vh/h-screen viewport can break mobile browser chrome", "Use 100dvh (or the dvh token) so the viewport follows dynamic browser UI.")
	}
	return diagnostics
}

func durationSeconds(number, unit string) (float64, bool) {
	var value float64
	if _, err := fmt.Sscanf(number, "%f", &value); err != nil {
		return 0, false
	}
	if strings.EqualFold(unit, "ms") {
		value /= 1000
	}
	return value, true
}

func bracedBody(source string, open int) (string, bool) {
	close := matchingBrace(source, open, '{', '}')
	if close < 0 {
		return "", false
	}
	return source[open+1 : close], true
}

func matchingBrace(source string, open int, left, right byte) int {
	if open < 0 || open >= len(source) || source[open] != left {
		return -1
	}
	depth := 0
	var quote byte
	for i := open; i < len(source); i++ {
		char := source[i]
		if quote != 0 {
			if char == '\\' {
				i++
				continue
			}
			if char == quote {
				quote = 0
			}
			continue
		}
		if char == '\'' || char == '"' {
			quote = char
			continue
		}
		if char == left {
			depth++
		}
		if char == right {
			depth--
			if depth == 0 {
				return i
			}
		}
	}
	return -1
}

func matchingParen(source string, open int) int { return matchingBrace(source, open, '(', ')') }

type buttonState struct {
	start int
	label bool
	text  strings.Builder
}

func checkAccessibility(source, file string) []types.Diagnostic {
	var diagnostics []types.Diagnostic
	tokenizer := html.NewTokenizer(strings.NewReader(source))
	offset := 0
	var buttons []*buttonState
	for {
		tokenType := tokenizer.Next()
		raw := tokenizer.Raw()
		start := offset
		offset += len(raw)
		if tokenType == html.ErrorToken {
			break
		}
		token := tokenizer.Token()
		switch tokenType {
		case html.StartTagToken, html.SelfClosingTagToken:
			name := strings.ToLower(token.Data)
			if name == "button" {
				_, ariaLabel := attr(token, "aria-label")
				_, labelledBy := attr(token, "aria-labelledby")
				buttons = append(buttons, &buttonState{start: start, label: (ariaLabel && strings.TrimSpace(attrValue(token, "aria-label")) != "") || (labelledBy && strings.TrimSpace(attrValue(token, "aria-labelledby")) != "")})
			}
			if name == "img" {
				if _, ok := attr(token, "alt"); !ok {
					line, column := sourcePosition(source, start)
					diagnostics = append(diagnostics, types.Diagnostic{Code: "baseline.img_alt", Severity: "error", File: file, Line: line, Column: column, Message: "<img> is missing an alt attribute", Fix: "Provide descriptive alt text, or alt=\"\" for a decorative image."})
				}
			}
		case html.EndTagToken:
			if strings.EqualFold(token.Data, "button") && len(buttons) > 0 {
				button := buttons[len(buttons)-1]
				buttons = buttons[:len(buttons)-1]
				if !button.label && strings.TrimSpace(button.text.String()) == "" {
					line, column := sourcePosition(source, button.start)
					diagnostics = append(diagnostics, types.Diagnostic{Code: "baseline.button_label", Severity: "error", File: file, Line: line, Column: column, Message: "icon-only <button> is missing an accessible label", Fix: "Add aria-label (or aria-labelledby) describing the action."})
				}
			}
		case html.TextToken:
			if len(buttons) > 0 {
				buttons[len(buttons)-1].text.WriteString(token.Data)
			}
		}
	}
	return diagnostics
}

func attr(token html.Token, name string) (string, bool) {
	for _, attribute := range token.Attr {
		if strings.EqualFold(attribute.Key, name) {
			return attribute.Val, true
		}
	}
	return "", false
}

func attrValue(token html.Token, name string) string { value, _ := attr(token, name); return value }
