package conformance

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/artifact-studio/studio/internal/types"
)

var (
	colorLiteralPattern = regexp.MustCompile(`(?i)#[0-9a-f]{3,8}\b|\b(?:rgb|hsl)a?\([^)]*\)`)
	gradientPattern     = regexp.MustCompile(`(?i)(?:linear|radial|conic)-gradient\s*\(`)
)

func checkRawColors(rootDir string, config allowlist, match func(rel string) bool) []types.Diagnostic {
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
		for _, match := range colorLiteralPattern.FindAllStringIndex(source, -1) {
			if match[0] > 0 && source[match[0]] == '#' && !isColorPrefix(source[match[0]-1]) {
				continue
			}
			color := source[match[0]:match[1]]
			if allowedColor(config, rel, color) {
				continue
			}
			line, column := sourcePosition(source, match[0])
			diagnostics = append(diagnostics, types.Diagnostic{
				Code: "ds.raw_color", Severity: "warning", File: rel, Line: line, Column: column,
				Message: fmt.Sprintf("raw color %s bypasses installed design-system tokens", color),
				Fix:     "Replace it with a token CSS variable, or add an explicit file-scoped entry to _ds_conformance.json.",
			})
		}
		return nil
	})
	return diagnostics
}

func isColorPrefix(char byte) bool {
	return strings.ContainsRune(":,( \t\r\n", rune(char))
}

func sourcePosition(source string, offset int) (int, int) {
	if offset < 0 {
		offset = 0
	}
	if offset > len(source) {
		offset = len(source)
	}
	line := strings.Count(source[:offset], "\n") + 1
	last := strings.LastIndex(source[:offset], "\n")
	return line, offset - last
}
