package exporters

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"io/fs"
	"mime"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	xhtml "golang.org/x/net/html"
)

func readJSON(path string, dst any) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(data, dst); err != nil {
		return fmt.Errorf("parse %s: %w", path, err)
	}
	return nil
}

func writeJSON(path string, value any) error {
	data, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	return writeAtomic(path, data, 0o644)
}

func writeAtomic(path string, data []byte, mode fs.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".export-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if err := tmp.Chmod(mode); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return replaceFile(tmpName, path)
}

func replaceFile(tempPath, destination string) error {
	if err := os.Rename(tempPath, destination); err == nil {
		return nil
	}
	// Windows does not consistently replace an existing destination with
	// os.Rename. Remove it and retry while keeping the freshly written temp
	// file intact.
	if err := os.Remove(destination); err != nil && !os.IsNotExist(err) {
		return err
	}
	return os.Rename(tempPath, destination)
}

func firstExisting(paths ...string) string {
	for _, path := range paths {
		if info, err := os.Stat(path); err == nil && !info.IsDir() {
			return path
		}
	}
	return ""
}

func safeJoin(root, name string) (string, error) {
	if strings.TrimSpace(name) == "" {
		return "", errors.New("empty path")
	}
	if filepath.IsAbs(name) {
		return "", fmt.Errorf("absolute path %q is not allowed", name)
	}
	clean := filepath.Clean(name)
	if clean == ".." || strings.HasPrefix(clean, ".."+string(os.PathSeparator)) {
		return "", fmt.Errorf("path %q escapes artifact root", name)
	}
	joined := filepath.Join(root, clean)
	if !pathWithinRoot(root, joined) {
		return "", fmt.Errorf("path %q escapes artifact root", name)
	}
	return joined, nil
}

func zipDirectory(ctx context.Context, root, outputPath string) error {
	return zipDirectoryWithPolicy(ctx, root, outputPath, false)
}

func zipDirectoryIncludingManifest(ctx context.Context, root, outputPath string) error {
	return zipDirectoryWithPolicy(ctx, root, outputPath, true)
}

func zipDirectoryWithPolicy(ctx context.Context, root, outputPath string, includeArtifactManifest bool) error {
	if err := os.MkdirAll(filepath.Dir(outputPath), 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(outputPath), ".zip-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)

	zw := zip.NewWriter(tmp)
	outputAbs, _ := filepath.Abs(outputPath)
	err = filepath.WalkDir(root, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if path == root {
			return nil
		}
		if entry.IsDir() {
			if strings.HasPrefix(entry.Name(), ".") || path == filepath.Join(root, "exports") {
				return filepath.SkipDir
			}
			return nil
		}
		if strings.HasPrefix(entry.Name(), ".") && !(includeArtifactManifest && entry.Name() == ".artifact.json") {
			return nil
		}
		abs, _ := filepath.Abs(path)
		if abs == outputAbs {
			return nil
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			// Never follow symlinks: archives must not capture files outside the
			// artifact root.
			return nil
		}
		if !info.Mode().IsRegular() {
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		header, err := zip.FileInfoHeader(info)
		if err != nil {
			return err
		}
		header.Name = filepath.ToSlash(rel)
		header.Method = zip.Deflate
		writer, err := zw.CreateHeader(header)
		if err != nil {
			return err
		}
		file, err := os.Open(path)
		if err != nil {
			return err
		}
		_, copyErr := io.Copy(writer, file)
		closeErr := file.Close()
		if copyErr != nil {
			return copyErr
		}
		return closeErr
	})
	if err != nil {
		zw.Close()
		tmp.Close()
		return err
	}
	if err := zw.Close(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return replaceFile(tmpName, outputPath)
}

var cssURLPattern = regexp.MustCompile(`url\(\s*['"]?([^'")]+)['"]?\s*\)`)
var styleClosePattern = regexp.MustCompile(`(?i)</style`)

func protectStyleText(css string) string {
	return styleClosePattern.ReplaceAllString(css, `<\/style`)
}

func styleTextContent(node *xhtml.Node) string {
	var b strings.Builder
	for child := node.FirstChild; child != nil; child = child.NextSibling {
		if child.Type == xhtml.TextNode {
			b.WriteString(protectStyleText(child.Data))
		}
	}
	return b.String()
}

// inlineStandaloneHTML inlines local stylesheets, scripts, images, and CSS
// url() assets. Remote and data URLs are left intact.
func inlineStandaloneHTML(root, sourceDir string, input []byte) ([]byte, error) {
	doc, err := xhtml.Parse(bytes.NewReader(input))
	if err != nil {
		return nil, err
	}
	if err := inlineHTMLNode(doc, root, sourceDir); err != nil {
		return nil, err
	}
	var out bytes.Buffer
	if err := xhtml.Render(&out, doc); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

func inlineHTMLNode(node *xhtml.Node, root, sourceDir string) error {
	for child := node.FirstChild; child != nil; {
		next := child.NextSibling
		if child.Type == xhtml.ElementNode {
			switch strings.ToLower(child.Data) {
			case "link":
				if isStylesheetLink(child) {
					href := strings.TrimSpace(getAttr(child, "href"))
					if path, ok := resolveLocalAsset(root, sourceDir, href); ok {
						data, err := os.ReadFile(path)
						if err != nil {
							return fmt.Errorf("inline stylesheet %s: %w", href, err)
						}
						css, err := inlineCSS(root, filepath.Dir(path), string(data))
						if err != nil {
							return err
						}
						style := &xhtml.Node{Type: xhtml.ElementNode, Data: "style", Attr: []xhtml.Attribute{{Key: "data-source", Val: href}}}
						style.AppendChild(&xhtml.Node{Type: xhtml.TextNode, Data: protectStyleText(css)})
						replaceHTMLNode(child, style)
					}
				}
			case "script":
				if src := strings.TrimSpace(getAttr(child, "src")); src != "" {
					if path, ok := resolveLocalAsset(root, sourceDir, src); ok {
						data, err := os.ReadFile(path)
						if err != nil {
							return fmt.Errorf("inline script %s: %w", src, err)
						}
						removeAttr(child, "src")
						removeChildren(child)
						child.AppendChild(&xhtml.Node{Type: xhtml.TextNode, Data: string(data)})
					}
				}
			case "img", "source", "video", "audio":
				for _, attr := range []string{"src", "poster"} {
					if value := strings.TrimSpace(getAttr(child, attr)); value != "" {
						if path, ok := resolveLocalAsset(root, sourceDir, value); ok {
							data, err := os.ReadFile(path)
							if err != nil {
								return fmt.Errorf("inline asset %s: %w", value, err)
							}
							setAttr(child, attr, dataURI(path, data))
						}
					}
				}
			case "style":
				if child.FirstChild != nil {
					css, err := inlineCSS(root, sourceDir, styleTextContent(child))
					if err != nil {
						return err
					}
					removeChildren(child)
					child.AppendChild(&xhtml.Node{Type: xhtml.TextNode, Data: protectStyleText(css)})
				}
			}
		}
		if err := inlineHTMLNode(child, root, sourceDir); err != nil {
			return err
		}
		child = next
	}
	return nil
}

func inlineCSS(root, sourceDir string, css string) (string, error) {
	var inlineErr error
	out := cssURLPattern.ReplaceAllStringFunc(css, func(match string) string {
		parts := cssURLPattern.FindStringSubmatch(match)
		if len(parts) != 2 {
			return match
		}
		raw := strings.TrimSpace(parts[1])
		if raw == "" || strings.HasPrefix(raw, "#") || strings.HasPrefix(raw, "data:") || strings.Contains(raw, "://") {
			return match
		}
		path, ok := resolveLocalAsset(root, sourceDir, raw)
		if !ok {
			return match
		}
		data, err := os.ReadFile(path)
		if err != nil {
			inlineErr = err
			return match
		}
		return "url(\"" + dataURI(path, data) + "\")"
	})
	if inlineErr != nil {
		return "", inlineErr
	}
	return out, nil
}

func resolveLocalAsset(root, sourceDir, ref string) (string, bool) {
	ref = strings.TrimSpace(ref)
	if ref == "" || strings.HasPrefix(ref, "#") || strings.HasPrefix(ref, "data:") || strings.HasPrefix(ref, "http://") || strings.HasPrefix(ref, "https://") || strings.HasPrefix(ref, "//") {
		return "", false
	}
	absoluteFileRef := false
	if strings.HasPrefix(ref, "file://") {
		if u, err := url.Parse(ref); err == nil {
			ref = u.Path
			absoluteFileRef = true
		}
	}
	ref = strings.SplitN(ref, "?", 2)[0]
	ref = strings.SplitN(ref, "#", 2)[0]
	candidates := []string{}
	if absoluteFileRef && filepath.IsAbs(ref) {
		candidates = append(candidates, filepath.Clean(ref))
	} else if strings.HasPrefix(ref, "/") || strings.HasPrefix(ref, `\`) {
		// Root-relative URLs in exported artifacts refer to the artifact root,
		// not the host filesystem root.
		candidates = append(candidates, filepath.Join(root, strings.TrimLeft(ref, `/\`)))
	} else if filepath.IsAbs(ref) {
		candidates = append(candidates, filepath.Clean(ref))
	} else {
		candidates = append(candidates, filepath.Join(sourceDir, ref), filepath.Join(root, ref))
	}
	for _, candidate := range candidates {
		if info, err := os.Stat(candidate); err == nil && info.Mode().IsRegular() {
			if !pathWithinRoot(root, candidate) {
				continue
			}
			resolved, err := filepath.EvalSymlinks(candidate)
			if err != nil {
				continue
			}
			abs, err := filepath.Abs(resolved)
			if err != nil {
				continue
			}
			return abs, true
		}
	}
	return "", false
}

func pathWithinRoot(root, path string) bool {
	absRoot, err := filepath.Abs(root)
	if err != nil {
		return false
	}
	absPath, err := filepath.Abs(path)
	if err != nil {
		return false
	}
	lexicallyWithin := pathIsWithin(absRoot, absPath)
	resolvedRoot, rootErr := filepath.EvalSymlinks(absRoot)
	resolvedPath, pathErr := filepath.EvalSymlinks(absPath)
	if rootErr == nil && pathErr == nil {
		// Existing symlinks must not escape the artifact root. Comparing the
		// resolved pair also handles canonical paths under a symlinked root.
		return pathIsWithin(resolvedRoot, resolvedPath)
	}
	// Nonexistent destinations are checked lexically and may be created later.
	return lexicallyWithin
}

func pathIsWithin(root, path string) bool {
	rel, err := filepath.Rel(root, path)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(os.PathSeparator)) && !filepath.IsAbs(rel)
}

func dataURI(path string, data []byte) string {
	mtype := mime.TypeByExtension(strings.ToLower(filepath.Ext(path)))
	if mtype == "" {
		mtype = "application/octet-stream"
	}
	return "data:" + mtype + ";base64," + base64.StdEncoding.EncodeToString(data)
}

func isStylesheetLink(node *xhtml.Node) bool {
	rel := strings.ToLower(getAttr(node, "rel"))
	return strings.Contains(rel, "stylesheet")
}

func getAttr(node *xhtml.Node, key string) string {
	for _, attr := range node.Attr {
		if strings.EqualFold(attr.Key, key) {
			return attr.Val
		}
	}
	return ""
}

func setAttr(node *xhtml.Node, key, value string) {
	for i := range node.Attr {
		if strings.EqualFold(node.Attr[i].Key, key) {
			node.Attr[i].Val = value
			return
		}
	}
	node.Attr = append(node.Attr, xhtml.Attribute{Key: key, Val: value})
}

func removeAttr(node *xhtml.Node, key string) {
	attrs := node.Attr[:0]
	for _, attr := range node.Attr {
		if !strings.EqualFold(attr.Key, key) {
			attrs = append(attrs, attr)
		}
	}
	node.Attr = attrs
}

func removeChildren(node *xhtml.Node) {
	for node.FirstChild != nil {
		node.RemoveChild(node.FirstChild)
	}
}

func replaceHTMLNode(oldNode, newNode *xhtml.Node) {
	parent := oldNode.Parent
	if parent == nil {
		return
	}
	parent.InsertBefore(newNode, oldNode)
	parent.RemoveChild(oldNode)
}

func renderChildren(node *xhtml.Node) (string, error) {
	var b bytes.Buffer
	for child := node.FirstChild; child != nil; child = child.NextSibling {
		if err := xhtml.Render(&b, child); err != nil {
			return "", err
		}
	}
	return b.String(), nil
}

func findFirstElement(node *xhtml.Node, tag string) *xhtml.Node {
	if node.Type == xhtml.ElementNode && strings.EqualFold(node.Data, tag) {
		return node
	}
	for child := node.FirstChild; child != nil; child = child.NextSibling {
		if found := findFirstElement(child, tag); found != nil {
			return found
		}
	}
	return nil
}

// extractFragmentHTML turns a complete .dc.html document into styles plus a
// body fragment suitable for embedding without an iframe.
func extractFragmentHTML(root, sourceDir string, data []byte) (string, string, error) {
	inlined, err := inlineStandaloneHTML(root, sourceDir, data)
	if err != nil {
		return "", "", err
	}
	doc, err := xhtml.Parse(bytes.NewReader(inlined))
	if err != nil {
		return "", "", err
	}
	var styles strings.Builder
	var collectStyles func(*xhtml.Node)
	collectStyles = func(node *xhtml.Node) {
		if node.Type == xhtml.ElementNode && strings.EqualFold(node.Data, "style") {
			styles.WriteString(styleTextContent(node))
			styles.WriteString("\n")
		}
		for child := node.FirstChild; child != nil; child = child.NextSibling {
			collectStyles(child)
		}
	}
	collectStyles(doc)

	fragmentNode := findFirstElement(doc, "x-dc")
	if fragmentNode == nil {
		fragmentNode = findFirstElement(doc, "body")
	}
	if fragmentNode == nil {
		fragmentNode = doc
	}
	fragment, err := renderChildren(fragmentNode)
	if err != nil {
		return "", "", err
	}
	return styles.String(), fragment, nil
}

func escapeHTML(s string) string { return html.EscapeString(s) }

func scriptJSON(value any) string {
	data, err := json.Marshal(value)
	if err != nil {
		return "null"
	}
	// Prevent an embedded JSON string from terminating its script element.
	return strings.ReplaceAll(strings.ReplaceAll(strings.ReplaceAll(string(data), "<", "\\u003c"), ">", "\\u003e"), "&", "\\u0026")
}

func shortHash(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:8])
}

func sortedFiles(dir, pattern string) ([]string, error) {
	matches, err := filepath.Glob(filepath.Join(dir, pattern))
	if err != nil {
		return nil, err
	}
	sort.Strings(matches)
	return matches, nil
}
