package daemon

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/artifact-studio/studio/internal/types"
	"github.com/artifact-studio/studio/internal/versioning"
	"github.com/artifact-studio/studio/internal/webui"
	"github.com/go-chi/chi/v5"
)

func (s *Server) artifact(id string) (*types.Artifact, error) {
	if strings.TrimSpace(id) == "" {
		return nil, fmt.Errorf("%w: artifact id is required", errInvalidRequest)
	}
	return s.store.Get(id)
}

func (s *Server) listFiles(w http.ResponseWriter, r *http.Request) {
	artifact, err := s.artifact(chi.URLParam(r, "id"))
	if err != nil {
		writeServiceError(w, err)
		return
	}
	version, err := parseOptionalVersionQuery(r, artifact.CurrentVersion)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	manifest, err := s.versioning.Manifest(r.Context(), artifact.ID, version)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"version": version,
		"files":   manifest,
	})
}

func (s *Server) getFile(w http.ResponseWriter, r *http.Request) {
	artifact, err := s.artifact(chi.URLParam(r, "id"))
	if err != nil {
		writeServiceError(w, err)
		return
	}
	version, err := parseOptionalVersionQuery(r, artifact.CurrentVersion)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	rawPath := r.URL.Query().Get("path")
	data, meta, err := s.versioning.ReadFile(r.Context(), artifact.ID, version, rawPath)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	encoding := "utf8"
	content := ""
	if utf8.Valid(data) && bytes.IndexByte(data, 0) < 0 {
		content = string(data)
	} else {
		encoding = "base64"
		content = base64.StdEncoding.EncodeToString(data)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"path":     meta.Path,
		"version":  version,
		"sha256":   meta.SHA256,
		"size":     meta.Size,
		"encoding": encoding,
		"content":  content,
	})
}

func (s *Server) putFile(w http.ResponseWriter, r *http.Request) {
	artifact, err := s.artifact(chi.URLParam(r, "id"))
	if err != nil {
		writeServiceError(w, err)
		return
	}
	rawPath := r.URL.Query().Get("path")
	if err := versioning.ValidatePath(rawPath); err != nil {
		writeServiceError(w, err)
		return
	}
	base, status, code, msg := resolveBaseVersion(r, nil, false)
	if status != 0 {
		writeError(w, status, code, msg)
		return
	}
	var body struct {
		Content *string `json:"content"`
	}
	if err := s.decodeJSON(r, &body); err != nil {
		writeServiceError(w, err)
		return
	}
	if body.Content == nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "content is required")
		return
	}
	data := []byte(*body.Content)
	res, err := s.versioning.Commit(r.Context(), versioning.CommitRequest{
		ArtifactID:  artifact.ID,
		BaseVersion: base,
		Kind:        "file",
		Principal:   versioningPrincipal(r, ""),
		Changes:     []versioning.Change{{Path: rawPath, Content: data}},
	})
	if err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"path":    rawPath,
		"bytes":   len(data),
		"version": res.Version.Number,
	})
}

// writeExportFileAtomic writes an export artifact under <home>/exports/<id>/.
// It is never used for artifact work trees under <home>/artifacts/<id>/.
func writeExportFileAtomic(destination string, data []byte, mode os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(destination), 0o755); err != nil {
		return err
	}
	file, err := os.CreateTemp(filepath.Dir(destination), ".studio-export-*")
	if err != nil {
		return err
	}
	temporary := file.Name()
	closed := false
	committed := false
	defer func() {
		if !closed {
			_ = file.Close()
		}
		if !committed {
			_ = os.Remove(temporary)
		}
	}()
	if err := file.Chmod(mode); err != nil {
		return err
	}
	if _, err := file.Write(data); err != nil {
		return err
	}
	if err := file.Sync(); err != nil {
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	closed = true
	if err := os.Rename(temporary, destination); err != nil {
		return err
	}
	committed = true
	return nil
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
		return "index.html"
	}
}

func isReservedAppPath(p string) bool {
	for _, prefix := range []string{"/api", "/files", "/c", "/__studio", "/ws", "/mcp", "/auth", "/dl"} {
		if p == prefix || strings.HasPrefix(p, prefix+"/") {
			return true
		}
	}
	return false
}

func (s *Server) serveSPAShell(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if isReservedAppPath(r.URL.Path) {
		writeError(w, http.StatusNotFound, "not_found", "route not found")
		return
	}
	if strings.HasPrefix(r.URL.Path, "/s/") {
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("X-Robots-Tag", "noindex")
	}
	dist, err := webui.DistFS()
	if err == nil {
		if index, readErr := fs.ReadFile(dist, "index.html"); readErr == nil && len(bytes.TrimSpace(index)) > 0 {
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
	_, _ = w.Write([]byte(`<!doctype html><html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>Artifact Studio</title></head><body><main><h1>Artifact Studio</h1><p>The daemon is running. The web workbench has not been built into this binary.</p><p>Use <code>studio serve --open</code> or run <code>./scripts/verify.sh</code> to embed the production UI.</p></main></body></html>`))
}

func (s *Server) serveUIAsset(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	cleaned := path.Clean(r.URL.Path)
	if !strings.HasPrefix(cleaned, "/assets/") {
		writeError(w, http.StatusNotFound, "not_found", "asset not found")
		return
	}
	name := strings.TrimPrefix(cleaned, "/")
	dist, err := webui.DistFS()
	if err != nil {
		writeError(w, http.StatusNotFound, "not_found", "asset not found")
		return
	}
	info, statErr := fs.Stat(dist, name)
	if statErr != nil || info.IsDir() {
		writeError(w, http.StatusNotFound, "not_found", "asset not found")
		return
	}
	data, readErr := fs.ReadFile(dist, name)
	if readErr != nil {
		writeError(w, http.StatusNotFound, "not_found", "asset not found")
		return
	}
	w.Header().Set("Cache-Control", "no-cache")
	http.ServeContent(w, r, name, time.Time{}, bytes.NewReader(data))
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
