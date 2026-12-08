package daemon

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"html"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/artifact-studio/studio/internal/auth"
	"github.com/artifact-studio/studio/internal/versioning"
)

var headOpenTagPattern = regexp.MustCompile(`(?i)<head(?:\s[^>]*)?>`)

func (s *Server) contentRoutes() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/__studio/bridge.js" {
			s.serveBridgeJS(w, r)
			return
		}
		if strings.HasPrefix(r.URL.Path, "/c/") {
			s.serveSignedContent(w, r)
			return
		}
		http.NotFound(w, r)
	})
}

func (s *Server) serveBridgeJS(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	w.Header().Set("Content-Type", "application/javascript; charset=utf-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("Cache-Control", "public, max-age=3600")
	http.ServeContent(w, r, "bridge.js", time.Time{}, bytes.NewReader([]byte(studioBridgeJS)))
}

func (s *Server) serveSignedContent(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	rawPath := r.URL.RawPath
	if rawPath == "" {
		rawPath = r.URL.Path
	}
	if !strings.HasPrefix(rawPath, "/c/") {
		http.NotFound(w, r)
		return
	}
	rest := strings.TrimPrefix(rawPath, "/c/")
	parts := strings.SplitN(rest, "/", 4)
	if len(parts) < 3 {
		http.NotFound(w, r)
		return
	}
	capToken, err := url.PathUnescape(parts[0])
	if err != nil || capToken == "" || strings.ContainsRune(capToken, '/') {
		http.NotFound(w, r)
		return
	}
	artifactID, err := url.PathUnescape(parts[1])
	if err != nil || artifactID == "" || strings.ContainsRune(artifactID, '/') {
		http.NotFound(w, r)
		return
	}
	version, ok := parseVersionSegment(parts[2])
	if !ok {
		http.NotFound(w, r)
		return
	}
	if !s.auth.VerifyContentCap(capToken, artifactID) {
		http.NotFound(w, r)
		return
	}

	artifact, err := s.store.GetContext(r.Context(), artifactID)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	if _, err := s.store.LoadVersionMeta(r.Context(), artifact.ID, version); err != nil {
		http.NotFound(w, r)
		return
	}

	rawRel := ""
	if len(parts) == 4 {
		rawRel = parts[3]
	}

	var relPath string
	if rawRel == "" {
		relPath = defaultViewPath(artifact)
	} else {
		// Reject encoded path separators, backslashes, or NUL bytes before unescaping.
		lowerRaw := strings.ToLower(rawRel)
		if strings.Contains(lowerRaw, "%2f") || strings.Contains(lowerRaw, "%5c") || strings.Contains(lowerRaw, "%00") {
			writeError(w, http.StatusBadRequest, "unsafe_path", "unsafe content path")
			return
		}
		unescaped, err := url.PathUnescape(rawRel)
		if err != nil {
			writeError(w, http.StatusBadRequest, "unsafe_path", "invalid path encoding")
			return
		}
		if err := versioning.ValidatePath(unescaped); err != nil {
			writeServiceError(w, err)
			return
		}
		relPath = unescaped
	}

	data, meta, err := s.versioning.ReadFile(r.Context(), artifact.ID, version, relPath)
	if errors.Is(err, os.ErrNotExist) && (relPath == "support.js" || strings.HasSuffix(relPath, "/support.js")) {
		data = []byte(fallbackSupportJS)
		sum := sha256.Sum256(data)
		meta = versioning.FileMeta{
			Path:   relPath,
			Size:   int64(len(data)),
			SHA256: hex.EncodeToString(sum[:]),
		}
		err = nil
	}
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			http.NotFound(w, r)
			return
		}
		writeServiceError(w, err)
		return
	}

	publicOrigin := s.PublicOrigin()
	contentType := detectServedContentType(relPath, data)
	servedBytes := data
	etag := `"` + meta.SHA256 + `"`

	if r.URL.Query().Get("studio_bridge") == "1" && strings.HasPrefix(strings.ToLower(contentType), "text/html") {
		servedBytes = injectStudioBridge(data, publicOrigin)
		etag = `"` + meta.SHA256 + `-bridge"`
	}

	w.Header().Set("Content-Security-Policy",
		fmt.Sprintf("sandbox allow-scripts allow-forms allow-modals allow-popups allow-downloads; frame-ancestors %s", publicOrigin))
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("Cache-Control", "private, max-age=31536000, immutable")
	w.Header().Set("ETag", etag)
	w.Header().Set("Content-Type", contentType)
	http.ServeContent(w, r, relPath, time.Time{}, bytes.NewReader(servedBytes))
}

func parseVersionSegment(seg string) (int, bool) {
	if len(seg) < 2 || seg[0] != 'v' {
		return 0, false
	}
	digits := seg[1:]
	if digits[0] == '0' {
		return 0, false
	}
	for i := 0; i < len(digits); i++ {
		if digits[i] < '0' || digits[i] > '9' {
			return 0, false
		}
	}
	n, err := strconv.Atoi(digits)
	if err != nil || n < 1 {
		return 0, false
	}
	return n, true
}

func detectServedContentType(relPath string, data []byte) string {
	lower := strings.ToLower(relPath)
	switch {
	case strings.HasSuffix(lower, ".dc.html"), strings.HasSuffix(lower, ".html"), strings.HasSuffix(lower, ".htm"):
		return "text/html; charset=utf-8"
	case strings.HasSuffix(lower, ".js"), strings.HasSuffix(lower, ".mjs"):
		return "application/javascript; charset=utf-8"
	case strings.HasSuffix(lower, ".css"):
		return "text/css; charset=utf-8"
	case strings.HasSuffix(lower, ".json"):
		return "application/json; charset=utf-8"
	case strings.HasSuffix(lower, ".svg"):
		return "image/svg+xml"
	case strings.HasSuffix(lower, ".md"):
		return "text/markdown; charset=utf-8"
	case strings.HasSuffix(lower, ".txt"):
		return "text/plain; charset=utf-8"
	}
	if byExt := mime.TypeByExtension(path.Ext(lower)); byExt != "" {
		return byExt
	}
	if len(data) > 0 {
		return http.DetectContentType(data)
	}
	return "application/octet-stream"
}

// injectStudioBridge injects the opt-in bridge script tag immediately after the
// first <head...> opening tag (or at offset 0 if absent), always returning a
// fresh byte slice without modifying stored bytes.
func injectStudioBridge(doc []byte, parentOrigin string) []byte {
	tag := []byte(`<script src="/__studio/bridge.js" data-parent-origin="` + html.EscapeString(parentOrigin) + `"></script>`)
	loc := headOpenTagPattern.FindIndex(doc)
	out := make([]byte, 0, len(doc)+len(tag))
	if loc != nil {
		out = append(out, doc[:loc[1]]...)
		out = append(out, tag...)
		out = append(out, doc[loc[1]:]...)
		return out
	}
	out = append(out, tag...)
	out = append(out, doc...)
	return out
}

// internalContentURL signs a 15-minute capability URL targeting the internal
// 127.0.0.1:0 render listener (never r.Host) for server-side Chromium rendering.
func (s *Server) internalContentURL(artifactID string, version int, relPath, theme string) (string, error) {
	renderAddr, err := s.ensureRenderListener()
	if err != nil {
		return "", err
	}
	capToken, _ := s.auth.SignContentCap(artifactID, auth.RenderContentCapTTL)
	cleanRel := strings.TrimLeft(relPath, "/")
	escapedParts := make([]string, 0)
	for _, seg := range strings.Split(cleanRel, "/") {
		if seg != "" {
			escapedParts = append(escapedParts, url.PathEscape(seg))
		}
	}
	u := &url.URL{
		Scheme: "http",
		Host:   renderAddr,
		Path:   fmt.Sprintf("/c/%s/%s/v%d/%s", capToken, url.PathEscape(artifactID), version, strings.Join(escapedParts, "/")),
	}
	if theme != "" {
		q := u.Query()
		q.Set("theme", theme)
		u.RawQuery = q.Encode()
	}
	return u.String(), nil
}

// studioBridgeJS is served at /__studio/bridge.js on the content origin. It
// bridges studio:time and studio:goto messages from the workbench parent window
// into opaque-origin sandboxed artifact documents (§4.4).
const studioBridgeJS = `(() => {
  'use strict';
  const script = document.currentScript;
  const parentOrigin = script ? (script.getAttribute('data-parent-origin') || '') : '';
  if (!parentOrigin) return;

  function handleTime(data) {
    const time = typeof data.time === 'number' ? data.time : 0;
    const frame = typeof data.frame === 'number' ? data.frame : 0;
    const fps = typeof data.fps === 'number' ? data.fps : 30;
    window.__STUDIO_TIME__ = time;
    window.dispatchEvent(new CustomEvent('studio:time', { detail: { time, frame, fps } }));
    if (typeof window.__STUDIO_RENDER__ === 'function') {
      window.__STUDIO_RENDER__(time);
    } else if (typeof window.__STUDIO_SET_TIME__ === 'function') {
      window.__STUDIO_SET_TIME__(time);
    }
  }

  function handleGoto(target) {
    if (typeof target !== 'string' || !target) return;
    const candidates = Array.prototype.slice.call(document.querySelectorAll('[data-artboard], [id]'));
    let match = null;
    for (let i = 0; i < candidates.length; i += 1) {
      const el = candidates[i];
      if (el.getAttribute('data-artboard') === target || el.id === target) {
        match = el;
        break;
      }
    }
    if (match) {
      const boards = document.querySelectorAll('[data-artboard]');
      for (let i = 0; i < boards.length; i += 1) {
        if (boards[i] !== match) boards[i].hidden = true;
      }
      match.hidden = false;
      match.style.display = '';
      if (typeof match.scrollIntoView === 'function') {
        match.scrollIntoView({ block: 'start', behavior: 'smooth' });
      }
      return;
    }
    if (window.parent && window.parent !== window) {
      window.parent.postMessage({ type: 'dc:goto', target, fromBridge: true }, parentOrigin);
    }
  }

  window.addEventListener('message', (event) => {
    if (event.source !== window.parent || event.origin !== parentOrigin) return;
    const data = event.data;
    if (!data || typeof data !== 'object') return;
    if (data.type === 'studio:time') {
      handleTime(data);
    } else if (data.type === 'studio:goto') {
      handleGoto(data.target);
    }
  });
})();
`
