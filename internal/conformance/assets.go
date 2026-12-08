package conformance

import (
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/artifact-studio/studio/internal/types"
	"golang.org/x/net/html"
)

// checkMissingAssets reports local stylesheet, script, and media references that
// cannot be resolved to a regular file inside the artifact root. External URLs
// and the renderer-provided support.js fallback are intentionally ignored.
func checkMissingAssets(rootDir string, match func(rel string) bool) []types.Diagnostic {
	absoluteRoot, err := filepath.Abs(rootDir)
	if err != nil {
		absoluteRoot = rootDir
	}

	var diagnostics []types.Diagnostic
	_ = filepath.WalkDir(absoluteRoot, func(htmlPath string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil || entry.IsDir() || entry.Type()&os.ModeSymlink != 0 {
			return nil
		}
		rel := relativeFile(absoluteRoot, htmlPath)
		if !match(rel) {
			return nil
		}
		data, err := os.ReadFile(htmlPath)
		if err != nil {
			return nil
		}

		source := string(data)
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
			var attributes []string
			switch strings.ToLower(token.Data) {
			case "link":
				attributes = []string{"href"}
			case "script", "img", "source", "audio":
				attributes = []string{"src"}
			case "video":
				attributes = []string{"src", "poster"}
			default:
				continue
			}
			for _, attribute := range attributes {
				ref, ok := assetAttribute(token, attribute)
				if !ok {
					continue
				}
				ref = strings.TrimSpace(ref)
				if ignoredAssetReference(ref) {
					continue
				}
				clean := stripAssetQueryAndFragment(ref)
				if clean == "" || path.Base(clean) == "support.js" {
					continue
				}

				resolved := resolveLocalAsset(absoluteRoot, htmlPath, clean)
				if assetWithinRoot(absoluteRoot, resolved) {
					if info, err := os.Stat(resolved); err == nil && info.Mode().IsRegular() {
						continue
					}
				}
				line, column := sourcePosition(source, start)
				diagnostics = append(diagnostics, types.Diagnostic{
					Code:     "design.missing_asset",
					Severity: "warning",
					File:     rel,
					Line:     line,
					Column:   column,
					Message:  fmt.Sprintf("referenced local asset %q does not exist", ref),
					Fix:      "Create the referenced asset, install a design system, or update the asset path.",
				})
			}
		}
		return nil
	})
	return diagnostics
}

func assetAttribute(token html.Token, name string) (string, bool) {
	for _, attribute := range token.Attr {
		if strings.EqualFold(attribute.Key, name) {
			return attribute.Val, true
		}
	}
	return "", false
}

func ignoredAssetReference(ref string) bool {
	if ref == "" || strings.HasPrefix(ref, "#") {
		return true
	}
	lower := strings.ToLower(ref)
	for _, prefix := range []string{
		"http://", "https://", "//", "data:", "blob:", "mailto:", "tel:", "javascript:",
	} {
		if strings.HasPrefix(lower, prefix) {
			return true
		}
	}
	return false
}

func stripAssetQueryAndFragment(ref string) string {
	if index := strings.IndexAny(ref, "?#"); index >= 0 {
		return ref[:index]
	}
	return ref
}

func resolveLocalAsset(rootDir, dcPath, ref string) string {
	localPath := filepath.FromSlash(ref)
	if strings.HasPrefix(ref, "/") {
		return filepath.Clean(filepath.Join(rootDir, filepath.FromSlash(strings.TrimLeft(ref, "/"))))
	}
	return filepath.Clean(filepath.Join(filepath.Dir(dcPath), localPath))
}

func assetWithinRoot(rootDir, resolved string) bool {
	rel, err := filepath.Rel(rootDir, resolved)
	if err != nil || filepath.IsAbs(rel) {
		return false
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}
