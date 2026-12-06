package daemon

import (
	"bytes"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"github.com/agent-studio/studio/internal/types"
	"github.com/agent-studio/studio/internal/webui"
	"github.com/go-chi/chi/v5"
)

func (s *Server) artifact(id string) (*types.Artifact, error) {
	if strings.TrimSpace(id) == "" {
		return nil, fmt.Errorf("%w: artifact id is required", errInvalidRequest)
	}
	artifact, err := s.store.Get(id)
	if err != nil {
		return nil, err
	}
	if artifact.RootDir == "" {
		return nil, fmt.Errorf("%w: artifact root is empty", errInvalidRequest)
	}
	return artifact, nil
}

func (s *Server) listFiles(w http.ResponseWriter, r *http.Request) {
	artifact, err := s.artifact(chi.URLParam(r, "id"))
	if err != nil {
		writeServiceError(w, err)
		return
	}
	files, err := relativeFiles(artifact.RootDir)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"files": files})
}

func (s *Server) getFile(w http.ResponseWriter, r *http.Request) {
	artifact, err := s.artifact(chi.URLParam(r, "id"))
	if err != nil {
		writeServiceError(w, err)
		return
	}
	rel, absolute, err := confinedFile(artifact.RootDir, r.URL.Query().Get("path"))
	if err != nil {
		writeServiceError(w, err)
		return
	}
	data, err := os.ReadFile(absolute)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"path": rel, "content": string(data)})
}

func (s *Server) putFile(w http.ResponseWriter, r *http.Request) {
	artifact, err := s.artifact(chi.URLParam(r, "id"))
	if err != nil {
		writeServiceError(w, err)
		return
	}
	rel, absolute, err := confinedFile(artifact.RootDir, r.URL.Query().Get("path"))
	if err != nil {
		writeServiceError(w, err)
		return
	}
	var body struct {
		Content *string `json:"content"`
	}
	if err := decodeJSON(r, &body); err != nil {
		writeServiceError(w, err)
		return
	}
	if body.Content == nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "content is required")
		return
	}
	data := []byte(*body.Content)
	if err := writeFileAtomic(absolute, data, 0o644); err != nil {
		writeServiceError(w, err)
		return
	}
	s.emit("files.changed", artifact.ID, map[string]any{"paths": []string{rel}})
	writeJSON(w, http.StatusOK, map[string]any{"path": rel, "bytes": len(data)})
}

func (s *Server) serveArtifactFile(w http.ResponseWriter, r *http.Request) {
	artifact, err := s.artifact(chi.URLParam(r, "id"))
	if err != nil {
		writeServiceError(w, err)
		return
	}
	rel := chi.URLParam(r, "*")
	if rel == "" {
		rel = defaultViewPath(artifact)
	}
	clean, absolute, err := confinedFile(artifact.RootDir, rel)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	data, err := os.ReadFile(absolute)
	if err != nil && os.IsNotExist(err) && (clean == "support.js" || strings.HasSuffix(clean, "/support.js")) {
		data = []byte(fallbackSupportJS)
		err = nil
	}
	if err != nil {
		writeServiceError(w, err)
		return
	}
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	http.ServeContent(w, r, clean, time.Time{}, bytes.NewReader(data))
}

func relativeFiles(root string) ([]string, error) {
	files := make([]string, 0)
	err := filepath.WalkDir(root, func(filePath string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.Type()&os.ModeSymlink != 0 {
			if entry.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if entry.IsDir() {
			return nil
		}
		rel, err := filepath.Rel(root, filePath)
		if err != nil {
			return err
		}
		files = append(files, filepath.ToSlash(rel))
		return nil
	})
	if err != nil {
		return nil, err
	}
	return files, nil
}

// confinedFile validates a slash-separated relative path and rejects every
// symlink component. This prevents both lexical traversal and link-swap style
// escapes for reads and writes.
func confinedFile(root, relative string) (string, string, error) {
	if relative == "" || strings.ContainsRune(relative, '\x00') || strings.Contains(relative, `\`) || strings.Contains(relative, ":") || path.IsAbs(relative) || filepath.IsAbs(relative) {
		return "", "", unsafePath("unsafe file path %q", relative)
	}
	clean := path.Clean(relative)
	if clean == "." || clean == ".." || strings.HasPrefix(clean, "../") {
		return "", "", unsafePath("file path escapes artifact root: %q", relative)
	}
	canonicalRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		return "", "", err
	}
	info, err := os.Stat(canonicalRoot)
	if err != nil {
		return "", "", err
	}
	if !info.IsDir() {
		return "", "", unsafePath("artifact root is not a directory")
	}
	current := canonicalRoot
	parts := strings.Split(clean, "/")
	for index, part := range parts {
		current = filepath.Join(current, part)
		info, err := os.Lstat(current)
		if os.IsNotExist(err) {
			for _, remaining := range parts[index+1:] {
				current = filepath.Join(current, remaining)
			}
			break
		}
		if err != nil {
			return "", "", err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return "", "", unsafePath("symlink components are not allowed: %q", relative)
		}
		if index < len(parts)-1 && !info.IsDir() {
			return "", "", unsafePath("path component %q is not a directory", part)
		}
	}
	if resolved, err := filepath.EvalSymlinks(current); err == nil {
		if !pathWithin(canonicalRoot, resolved) {
			return "", "", unsafePath("resolved file path escapes artifact root")
		}
		if info, statErr := os.Stat(resolved); statErr == nil && info.IsDir() {
			return "", "", unsafePath("file path names a directory")
		}
	} else if !os.IsNotExist(err) {
		return "", "", err
	}
	return clean, current, nil
}

func pathWithin(root, target string) bool {
	rel, err := filepath.Rel(root, target)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel)
}

func writeFileAtomic(destination string, data []byte, mode os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(destination), 0o755); err != nil {
		return err
	}
	file, err := os.CreateTemp(filepath.Dir(destination), ".studio-write-*")
	if err != nil {
		return err
	}
	temporary := file.Name()
	defer os.Remove(temporary)
	if err := file.Chmod(mode); err != nil {
		_ = file.Close()
		return err
	}
	if _, err := file.Write(data); err != nil {
		_ = file.Close()
		return err
	}
	if err := file.Sync(); err != nil {
		_ = file.Close()
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	return os.Rename(temporary, destination)
}

func defaultViewPath(artifact *types.Artifact) string {
	switch artifact.Type {
	case types.TypeDesign:
		return "project/home.dc.html"
	case types.TypeSlides:
		return "project/slides/slide-01.dc.html"
	case types.TypeData:
		return "project/dashboard.html"
	case types.TypeMotion:
		return "project/scenes/scene-01.html"
	default:
		if _, err := os.Stat(filepath.Join(artifact.RootDir, "index.html")); err == nil {
			return "index.html"
		}
		return "index.html"
	}
}

func (s *Server) serveUI(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if r.URL.Path == "/api" || strings.HasPrefix(r.URL.Path, "/api/") || r.URL.Path == "/files" || strings.HasPrefix(r.URL.Path, "/files/") || r.URL.Path == "/ws" {
		writeError(w, http.StatusNotFound, "not_found", "API route not found")
		return
	}
	dist, err := webui.DistFS()
	if err == nil {
		if index, readErr := fs.ReadFile(dist, "index.html"); readErr == nil && !bytes.Equal(bytes.TrimSpace(index), []byte("")) {
			name := strings.TrimPrefix(path.Clean(r.URL.Path), "/")
			if name == "" || name == "." {
				name = "index.html"
			}
			if name != "index.html" {
				if info, statErr := fs.Stat(dist, name); statErr == nil && !info.IsDir() {
					data, readErr := fs.ReadFile(dist, name)
					if readErr == nil {
						w.Header().Set("Cache-Control", "no-cache")
						http.ServeContent(w, r, name, time.Time{}, bytes.NewReader(data))
						return
					}
				}
			}
			w.Header().Set("Cache-Control", "no-cache")
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			if r.Method != http.MethodHead {
				_, _ = w.Write(index)
			}
			return
		}
	}
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if r.Method == http.MethodHead {
		return
	}
	_, _ = w.Write([]byte(`<!doctype html><html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>Agent Studio</title></head><body><main><h1>Agent Studio</h1><p>The daemon is running. The web workbench has not been built into this binary.</p><p>Use <code>studio serve --open</code> or run <code>./scripts/verify.sh</code> to embed the production UI.</p></main></body></html>`))
}

// fallbackSupportJS is byte-for-byte the runtime emitted by registry.Scaffold.
// daemon_test.go compares it with a freshly scaffolded design artifact so the
// embedded fallback cannot silently drift.
const fallbackSupportJS = `(() => {
  'use strict';
  const literal = (expr) => {
    if (expr === 'true') return true;
    if (expr === 'false') return false;
    if (expr === 'null') return null;
    if (expr === 'undefined') return undefined;
    if ((expr.startsWith('"') && expr.endsWith('"')) || (expr.startsWith("'") && expr.endsWith("'"))) {
      try { return JSON.parse(expr.startsWith("'") ? '"' + expr.slice(1, -1).replace(/"/g, '\\"') + '"' : expr); } catch { return expr.slice(1, -1); }
    }
    if (/^-?(?:\d+\.?\d*|\.\d+)(?:e[+-]?\d+)?$/i.test(expr)) return Number(expr);
    return undefined;
  };
  const resolve = (expr, props) => {
    if (/^[A-Za-z_$][\w$]*(?:\.[A-Za-z_$][\w$]*)*$/.test(expr)) {
      return expr.split('.').reduce((value, key) => value == null ? undefined : value[key], props);
    }
    return literal(expr);
  };
  const render = (root, props) => {
    const walker = document.createTreeWalker(root, NodeFilter.SHOW_TEXT);
    const nodes = [];
    while (walker.nextNode()) nodes.push(walker.currentNode);
    for (const node of nodes) {
      node.textContent = node.textContent.replace(/\{\{\s*([^{}]*?)\s*\}\}/g, (_, expr) => {
        const value = resolve(expr.trim(), props);
        return value == null ? '' : String(value);
      });
    }
  };
  const parseProps = (node) => {
    try {
      const value = JSON.parse(node.getAttribute('data-props') || '{}');
      return value && typeof value === 'object' && !Array.isArray(value) ? value : {};
    } catch {
      return {};
    }
  };
  const collectProps = () => {
    let props = {};
    document.querySelectorAll('x-dc[data-props]').forEach((node) => {
      props = Object.assign(props, parseProps(node));
    });
    document.querySelectorAll('script[type="text/x-dc"][data-dc-script]').forEach((node) => {
      props = Object.assign(props, parseProps(node));
    });
    return props;
  };
  class DesignComponent extends HTMLElement {
    connectedCallback() {
      if (this.dataset.ready) return;
      if (!this.dataset.dcBound) {
        this.dataset.dcBound = 'true';
        this.addEventListener('click', (event) => {
          const target = event.target instanceof Element ? event.target.closest('[data-goto]') : null;
          if (!target) return;
          const slug = target.getAttribute('data-goto');
          this.querySelectorAll('[data-artboard]').forEach((node) => { node.hidden = node.dataset.artboard !== slug; });
        });
      }
      const run = () => {
        if (this.dataset.ready) return;
        render(this, collectProps());
        this.dataset.ready = 'true';
      };
      if (document.readyState === 'loading') {
        if (this.dataset.dcQueued) return;
        this.dataset.dcQueued = 'true';
        document.addEventListener('DOMContentLoaded', run, { once: true });
      } else {
        run();
      }
    }
  }
  if (!customElements.get('x-dc')) customElements.define('x-dc', DesignComponent);
})();
`
