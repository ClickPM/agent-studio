package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io/fs"
	"math"
	"net/http"
	"net/url"
	"os"
	"path"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/artifact-studio/studio/internal/auth"
	"github.com/artifact-studio/studio/internal/store"
	"github.com/artifact-studio/studio/internal/types"
	"github.com/artifact-studio/studio/internal/versioning"
	"github.com/artifact-studio/studio/internal/webui"
	"github.com/go-chi/chi/v5"
)

const (
	defaultPlayScreenWidth  = 375
	defaultPlayScreenHeight = 812
)

type playManifestResponse struct {
	ArtifactID    string               `json:"artifactId"`
	Title         string               `json:"title"`
	Type          types.ArtifactTypeID `json:"type"`
	Version       int                  `json:"version"`
	DefaultScreen string               `json:"defaultScreen"`
	Screens       []playScreenEntry    `json:"screens"`
}

type playScreenEntry struct {
	ID         string `json:"id"`
	Title      string `json:"title"`
	Path       string `json:"path"`
	ContentURL string `json:"contentUrl"`
	Width      int    `json:"width"`
	Height     int    `json:"height"`
}

type playCanvasDocument struct {
	Title         string            `json:"title"`
	Name          string            `json:"name"`
	Width         float64           `json:"width"`
	Height        float64           `json:"height"`
	DefaultScreen string            `json:"defaultScreen"`
	Artboards     []playCanvasBoard `json:"artboards"`
}

type playCanvasBoard struct {
	ID            string  `json:"id"`
	Name          string  `json:"name"`
	Title         string  `json:"title"`
	Slug          string  `json:"slug"`
	Width         float64 `json:"width"`
	Height        float64 `json:"height"`
	Hidden        bool    `json:"hidden"`
	HTMLFile      string  `json:"htmlFile"`
	HTMLPath      string  `json:"htmlPath"`
	File          string  `json:"file"`
	Path          string  `json:"path"`
	Src           string  `json:"src"`
	Source        string  `json:"source"`
	Component     string  `json:"component"`
	ComponentFile string  `json:"componentFile"`
	ComponentPath string  `json:"componentPath"`
}

type pageArtifactConfig struct {
	Play *pagePlayConfig `json:"play"`
}

type pagePlayConfig struct {
	DefaultScreen string                 `json:"defaultScreen"`
	Screens       []pagePlayScreenConfig `json:"screens"`
}

type pagePlayScreenConfig struct {
	ID     string `json:"id"`
	Title  string `json:"title"`
	Name   string `json:"name"`
	Path   string `json:"path"`
	File   string `json:"file"`
	Width  int    `json:"width"`
	Height int    `json:"height"`
}

type webAppManifest struct {
	Name            string               `json:"name"`
	ShortName       string               `json:"short_name"`
	StartURL        string               `json:"start_url"`
	Scope           string               `json:"scope"`
	Display         string               `json:"display"`
	BackgroundColor string               `json:"background_color"`
	ThemeColor      string               `json:"theme_color"`
	Icons           []webAppManifestIcon `json:"icons"`
}

type webAppManifestIcon struct {
	Src     string `json:"src"`
	Sizes   string `json:"sizes"`
	Type    string `json:"type"`
	Purpose string `json:"purpose,omitempty"`
}

var (
	htmlTitleTagPattern    = regexp.MustCompile(`(?is)<title(?:\s[^>]*)?>(.*?)</title>`)
	metaViewportTagPattern = regexp.MustCompile(`(?is)<meta\b[^>]*\bname\s*=\s*(?:"viewport"|'viewport'|viewport)[^>]*>`)
	metaViewportWidthRe    = regexp.MustCompile(`(?i)\bwidth\s*=\s*(\d{3,4})\b`)
	cssContainerRuleRe     = regexp.MustCompile(`(?is)(?:#xstage|\.(?:phone|device|screen|frame|artboard|viewport|app|mobile|page|stage)|(?:^|[},;\s])body(?:\.top)?)\s*\{([^}]*)\}`)
	cssWidthPxRe           = regexp.MustCompile(`(?i)(?:^|[;\s"{])(?:max-)?width\s*:\s*(\d{3,4})\s*px\b`)
	cssHeightPxRe          = regexp.MustCompile(`(?i)(?:^|[;\s"{])(?:min-)?height\s*:\s*(\d{3,4})\s*px\b`)
	whitespaceCollapseRe   = regexp.MustCompile(`\s+`)
)

func supportsPlayMode(typeID types.ArtifactTypeID) bool {
	return typeID == types.TypeDesign || typeID == types.TypePage
}

func parseOptionalPlayVersionQuery(r *http.Request, defaultVersion int) (int, error) {
	raw := strings.TrimSpace(r.URL.Query().Get("v"))
	if raw == "" {
		raw = strings.TrimSpace(r.URL.Query().Get("version"))
	}
	if raw == "" {
		return defaultVersion, nil
	}
	v, err := strconv.Atoi(raw)
	if err != nil || v < 1 {
		return 0, fmt.Errorf("%w: v must be a positive integer", errInvalidRequest)
	}
	return v, nil
}

func (s *Server) getPlayManifest(w http.ResponseWriter, r *http.Request) {
	artifact, err := s.artifact(chi.URLParam(r, "id"))
	if err != nil {
		writeServiceError(w, err)
		return
	}
	version, err := parseOptionalPlayVersionQuery(r, artifact.CurrentVersion)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	if _, err := s.store.LoadVersionMeta(r.Context(), artifact.ID, version); err != nil {
		writeServiceError(w, err)
		return
	}
	if !supportsPlayMode(artifact.Type) {
		writeError(w, http.StatusBadRequest, "unsupported_type", fmt.Sprintf("play mode only supports design and page artifacts (got %q)", artifact.Type))
		return
	}
	resp, err := s.buildPlayManifest(r.Context(), artifact, version)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	if r.Method == http.MethodHead {
		return
	}
	_ = json.NewEncoder(w).Encode(resp)
}

func (s *Server) getSharedPlayManifest(w http.ResponseWriter, r *http.Request) {
	_, artifact, ok := s.resolvePublicShare(w, r, store.ShareKindView)
	if !ok {
		return
	}
	if _, err := s.store.LoadVersionMeta(r.Context(), artifact.ID, artifact.CurrentVersion); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			writeInvalidShare(w, r)
			return
		}
		writeServiceError(w, err)
		return
	}
	if !supportsPlayMode(artifact.Type) {
		writePublicJSON(w, r, http.StatusBadRequest, apiError{
			Error: fmt.Sprintf("play mode only supports design and page artifacts (got %q)", artifact.Type),
			Code:  "unsupported_type",
		})
		return
	}
	resp, err := s.buildPlayManifest(r.Context(), artifact, artifact.CurrentVersion)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	writePublicJSON(w, r, http.StatusOK, resp)
}

func (s *Server) buildPlayManifest(ctx context.Context, artifact *types.Artifact, version int) (*playManifestResponse, error) {
	manifest, err := s.versioning.Manifest(ctx, artifact.ID, version)
	if err != nil {
		return nil, err
	}
	byPath := make(map[string]bool, len(manifest))
	for _, f := range manifest {
		byPath[f.Path] = true
	}

	var screens []playScreenEntry
	var defaultScreen string

	switch artifact.Type {
	case types.TypeDesign:
		screens, defaultScreen, err = s.discoverDesignScreens(ctx, artifact, version, manifest, byPath)
		if err != nil {
			return nil, err
		}
	case types.TypePage:
		screens, defaultScreen, err = s.discoverPageScreens(ctx, artifact, version, manifest, byPath)
		if err != nil {
			return nil, err
		}
	default:
		return nil, fmt.Errorf("%w: unsupported play artifact type %q", errInvalidRequest, artifact.Type)
	}

	capToken, _ := s.auth.SignContentCap(artifact.ID, auth.WorkbenchContentCapTTL)
	contentOrigin := strings.TrimRight(s.ContentOrigin(), "/")
	escapedArtifactID := url.PathEscape(artifact.ID)
	for i := range screens {
		screens[i].ContentURL = fmt.Sprintf(
			"%s/c/%s/%s/v%d/%s?play=1",
			contentOrigin,
			capToken,
			escapedArtifactID,
			version,
			escapeRelPath(screens[i].Path),
		)
	}

	if defaultScreen == "" && len(screens) > 0 {
		defaultScreen = screens[0].ID
	}

	return &playManifestResponse{
		ArtifactID:    artifact.ID,
		Title:         artifact.Title,
		Type:          artifact.Type,
		Version:       version,
		DefaultScreen: defaultScreen,
		Screens:       screens,
	}, nil
}

func (s *Server) discoverDesignScreens(
	ctx context.Context,
	artifact *types.Artifact,
	version int,
	manifest []versioning.FileMeta,
	byPath map[string]bool,
) ([]playScreenEntry, string, error) {
	screens := make([]playScreenEntry, 0)
	var defaultScreen string

	if byPath["project/canvas.json"] {
		raw, _, err := s.versioning.ReadFile(ctx, artifact.ID, version, "project/canvas.json")
		if err != nil {
			return nil, "", err
		}
		var doc playCanvasDocument
		if err := json.Unmarshal(raw, &doc); err == nil && len(doc.Artboards) > 0 {
			hasVisible := false
			for _, b := range doc.Artboards {
				if !b.Hidden {
					hasVisible = true
					break
				}
			}
			usedIDs := make(map[string]bool, len(doc.Artboards))
			for idx, board := range doc.Artboards {
				if hasVisible && board.Hidden {
					continue
				}
				rawFile := firstNonEmptyString(
					board.HTMLFile,
					board.HTMLPath,
					board.File,
					board.Path,
					board.Src,
					board.Source,
					board.Component,
					board.ComponentFile,
					board.ComponentPath,
				)
				resolvedPath, ok := resolveDesignBoardPath(rawFile, byPath)
				if !ok {
					continue
				}
				idBase := firstNonEmptyString(board.ID, board.Slug, screenIDFromPath(resolvedPath), fmt.Sprintf("screen-%d", idx+1))
				id := ensureUniqueID(idBase, usedIDs)

				title := firstNonEmptyString(board.Title, board.Name, board.Slug)
				width := roundedPositive(board.Width)
				if width <= 0 {
					width = roundedPositive(doc.Width)
				}
				height := roundedPositive(board.Height)
				if height <= 0 {
					height = roundedPositive(doc.Height)
				}

				if title == "" || width <= 0 || height <= 0 {
					if htmlBytes, _, readErr := s.versioning.ReadFile(ctx, artifact.ID, version, resolvedPath); readErr == nil {
						if title == "" {
							title = extractHTMLTitle(htmlBytes)
						}
						inferredW, inferredH := inferHTMLDimensions(htmlBytes)
						if width <= 0 {
							width = inferredW
						}
						if height <= 0 {
							height = inferredH
						}
					}
				}
				if title == "" {
					title = id
				}
				if width <= 0 {
					width = defaultPlayScreenWidth
				}
				if height <= 0 {
					height = defaultPlayScreenHeight
				}
				screens = append(screens, playScreenEntry{
					ID:     id,
					Title:  title,
					Path:   resolvedPath,
					Width:  width,
					Height: height,
				})
			}
			if doc.DefaultScreen != "" && hasScreenID(screens, doc.DefaultScreen) {
				defaultScreen = doc.DefaultScreen
			}
		}
	}

	if len(screens) == 0 {
		// Fallback when canvas.json is absent or lists no resolvable files.
		candidates := make([]string, 0)
		defPath := defaultViewPath(artifact)
		if byPath[defPath] && isHTMLFile(defPath) {
			candidates = append(candidates, defPath)
		} else {
			for _, f := range manifest {
				if isHTMLFile(f.Path) {
					candidates = append(candidates, f.Path)
				}
			}
			sort.Slice(candidates, func(i, j int) bool {
				return naturalLess(candidates[i], candidates[j])
			})
		}
		usedIDs := make(map[string]bool, len(candidates))
		for _, p := range candidates {
			entry := s.screenEntryFromHTMLFile(ctx, artifact.ID, version, p, "", "", 0, 0, usedIDs)
			screens = append(screens, entry)
		}
	}

	if defaultScreen == "" && len(screens) > 0 {
		defaultScreen = screens[0].ID
	}
	return screens, defaultScreen, nil
}

func (s *Server) discoverPageScreens(
	ctx context.Context,
	artifact *types.Artifact,
	version int,
	manifest []versioning.FileMeta,
	byPath map[string]bool,
) ([]playScreenEntry, string, error) {
	// 1. Explicit configuration in .artifact.json (`play.screens`).
	if byPath[".artifact.json"] {
		raw, _, err := s.versioning.ReadFile(ctx, artifact.ID, version, ".artifact.json")
		if err == nil {
			var cfg pageArtifactConfig
			if json.Unmarshal(raw, &cfg) == nil && cfg.Play != nil && len(cfg.Play.Screens) > 0 {
				screens := make([]playScreenEntry, 0, len(cfg.Play.Screens))
				usedIDs := make(map[string]bool, len(cfg.Play.Screens))
				for _, item := range cfg.Play.Screens {
					rawPath := firstNonEmptyString(item.Path, item.File)
					resolvedPath, ok := resolveStrictArtifactPath(rawPath, byPath)
					if !ok {
						continue
					}
					entry := s.screenEntryFromHTMLFile(
						ctx,
						artifact.ID,
						version,
						resolvedPath,
						strings.TrimSpace(item.ID),
						firstNonEmptyString(item.Title, item.Name),
						item.Width,
						item.Height,
						usedIDs,
					)
					screens = append(screens, entry)
				}
				if len(screens) > 0 {
					defaultScreen := screens[0].ID
					if cfg.Play.DefaultScreen != "" && hasScreenID(screens, cfg.Play.DefaultScreen) {
						defaultScreen = cfg.Play.DefaultScreen
					}
					return screens, defaultScreen, nil
				}
			}
		}
	}

	// 2. Auto-scan screens/*.html in natural order.
	screenPaths := make([]string, 0)
	for _, f := range manifest {
		if strings.HasPrefix(f.Path, "screens/") && isHTMLFile(f.Path) {
			screenPaths = append(screenPaths, f.Path)
		}
	}
	if len(screenPaths) > 0 {
		sort.Slice(screenPaths, func(i, j int) bool {
			return naturalLess(screenPaths[i], screenPaths[j])
		})
		screens := make([]playScreenEntry, 0, len(screenPaths))
		usedIDs := make(map[string]bool, len(screenPaths))
		for _, p := range screenPaths {
			entry := s.screenEntryFromHTMLFile(ctx, artifact.ID, version, p, "", "", 0, 0, usedIDs)
			screens = append(screens, entry)
		}
		return screens, screens[0].ID, nil
	}

	// 3. Fallback to single-screen index.html (or first HTML file).
	usedIDs := make(map[string]bool, 1)
	if byPath["index.html"] {
		entry := s.screenEntryFromHTMLFile(ctx, artifact.ID, version, "index.html", "index", "", 0, 0, usedIDs)
		if entry.Title == "index" && strings.TrimSpace(artifact.Title) != "" {
			entry.Title = artifact.Title
		}
		return []playScreenEntry{entry}, entry.ID, nil
	}
	htmlPaths := make([]string, 0)
	for _, f := range manifest {
		if isHTMLFile(f.Path) {
			htmlPaths = append(htmlPaths, f.Path)
		}
	}
	sort.Slice(htmlPaths, func(i, j int) bool {
		return naturalLess(htmlPaths[i], htmlPaths[j])
	})
	if len(htmlPaths) > 0 {
		entry := s.screenEntryFromHTMLFile(ctx, artifact.ID, version, htmlPaths[0], "", "", 0, 0, usedIDs)
		return []playScreenEntry{entry}, entry.ID, nil
	}
	return []playScreenEntry{}, "", nil
}

func (s *Server) screenEntryFromHTMLFile(
	ctx context.Context,
	artifactID string,
	version int,
	relPath string,
	explicitID string,
	explicitTitle string,
	explicitWidth int,
	explicitHeight int,
	usedIDs map[string]bool,
) playScreenEntry {
	idBase := firstNonEmptyString(explicitID, screenIDFromPath(relPath), "screen")
	id := ensureUniqueID(idBase, usedIDs)

	title := strings.TrimSpace(explicitTitle)
	width := explicitWidth
	height := explicitHeight

	if title == "" || width <= 0 || height <= 0 {
		if htmlBytes, _, err := s.versioning.ReadFile(ctx, artifactID, version, relPath); err == nil {
			if title == "" {
				title = extractHTMLTitle(htmlBytes)
			}
			inferredW, inferredH := inferHTMLDimensions(htmlBytes)
			if width <= 0 {
				width = inferredW
			}
			if height <= 0 {
				height = inferredH
			}
		}
	}
	if title == "" {
		title = id
	}
	if width <= 0 {
		width = defaultPlayScreenWidth
	}
	if height <= 0 {
		height = defaultPlayScreenHeight
	}
	return playScreenEntry{
		ID:     id,
		Title:  title,
		Path:   relPath,
		Width:  width,
		Height: height,
	}
}

func resolveStrictArtifactPath(raw string, byPath map[string]bool) (string, bool) {
	cleaned := strings.TrimSpace(raw)
	if cleaned == "" {
		return "", false
	}
	cleaned = strings.TrimPrefix(cleaned, "./")
	if err := versioning.ValidatePath(cleaned); err != nil {
		return "", false
	}
	if !byPath[cleaned] {
		return "", false
	}
	return cleaned, true
}

func resolveDesignBoardPath(raw string, byPath map[string]bool) (string, bool) {
	cleaned := strings.TrimSpace(raw)
	if cleaned == "" {
		return "", false
	}
	cleaned = strings.TrimPrefix(cleaned, "./")
	if err := versioning.ValidatePath(cleaned); err != nil {
		return "", false
	}
	if byPath[cleaned] {
		return cleaned, true
	}
	if !strings.HasPrefix(cleaned, "project/") {
		prefixed := "project/" + cleaned
		if err := versioning.ValidatePath(prefixed); err == nil && byPath[prefixed] {
			return prefixed, true
		}
	}
	return "", false
}

func screenIDFromPath(relPath string) string {
	trimmed := strings.TrimPrefix(relPath, "screens/")
	trimmed = strings.TrimPrefix(trimmed, "project/")
	base := path.Base(trimmed)
	lower := strings.ToLower(base)
	switch {
	case strings.HasSuffix(lower, ".dc.html"):
		base = base[:len(base)-len(".dc.html")]
	case strings.HasSuffix(lower, ".html"):
		base = base[:len(base)-len(".html")]
	case strings.HasSuffix(lower, ".htm"):
		base = base[:len(base)-len(".htm")]
	}
	if strings.Contains(trimmed, "/") {
		dir := path.Dir(trimmed)
		if dir != "." && dir != "" {
			return dir + "/" + base
		}
	}
	return base
}

func ensureUniqueID(base string, used map[string]bool) string {
	candidate := base
	if candidate == "" {
		candidate = "screen"
	}
	if !used[candidate] {
		used[candidate] = true
		return candidate
	}
	for n := 2; ; n++ {
		next := fmt.Sprintf("%s-%d", candidate, n)
		if !used[next] {
			used[next] = true
			return next
		}
	}
}

func hasScreenID(screens []playScreenEntry, id string) bool {
	for _, sc := range screens {
		if sc.ID == id {
			return true
		}
	}
	return false
}

func firstNonEmptyString(values ...string) string {
	for _, v := range values {
		if trimmed := strings.TrimSpace(v); trimmed != "" {
			return trimmed
		}
	}
	return ""
}

func roundedPositive(v float64) int {
	if v <= 0 || math.IsNaN(v) || math.IsInf(v, 0) {
		return 0
	}
	return int(math.Round(v))
}

func extractHTMLTitle(doc []byte) string {
	match := htmlTitleTagPattern.FindSubmatch(doc)
	if len(match) < 2 {
		return ""
	}
	text := html.UnescapeString(string(match[1]))
	text = whitespaceCollapseRe.ReplaceAllString(strings.TrimSpace(text), " ")
	return text
}

func inferHTMLDimensions(doc []byte) (int, int) {
	width := 0
	height := 0
	text := string(doc)

	// 1. Check <meta name="viewport" content="width=375...">
	if meta := metaViewportTagPattern.FindString(text); meta != "" {
		if m := metaViewportWidthRe.FindStringSubmatch(meta); len(m) == 2 {
			if parsed, err := strconv.Atoi(m[1]); err == nil && parsed >= 280 && parsed <= 600 {
				width = parsed
			}
		}
	}

	// 2. Check common mobile stage/container CSS blocks.
	for _, m := range cssContainerRuleRe.FindAllStringSubmatch(text, -1) {
		if len(m) < 2 {
			continue
		}
		block := m[1]
		if width == 0 {
			for _, wm := range cssWidthPxRe.FindAllStringSubmatch(block, -1) {
				if parsed, err := strconv.Atoi(wm[1]); err == nil && parsed >= 280 && parsed <= 600 {
					width = parsed
					break
				}
			}
		}
		if height == 0 {
			for _, hm := range cssHeightPxRe.FindAllStringSubmatch(block, -1) {
				if parsed, err := strconv.Atoi(hm[1]); err == nil && parsed >= 500 && parsed <= 1200 {
					height = parsed
					break
				}
			}
		}
		if width > 0 && height > 0 {
			break
		}
	}

	// 3. Fallback: scan inline or general CSS declarations in mobile width range.
	if width == 0 {
		for _, wm := range cssWidthPxRe.FindAllStringSubmatch(text, -1) {
			if parsed, err := strconv.Atoi(wm[1]); err == nil && parsed >= 320 && parsed <= 540 {
				width = parsed
				break
			}
		}
	}
	if height == 0 {
		for _, hm := range cssHeightPxRe.FindAllStringSubmatch(text, -1) {
			if parsed, err := strconv.Atoi(hm[1]); err == nil && parsed >= 568 && parsed <= 1024 {
				height = parsed
				break
			}
		}
	}

	if width <= 0 {
		width = defaultPlayScreenWidth
	}
	if height <= 0 {
		height = defaultPlayScreenHeight
	}
	return width, height
}

// naturalLess compares strings so numeric chunks sort numerically (S2 before S10).
func naturalLess(a, b string) bool {
	ia, ib := 0, 0
	for ia < len(a) && ib < len(b) {
		da := isASCIIByteDigit(a[ia])
		db := isASCIIByteDigit(b[ib])
		if da && db {
			ea := ia
			for ea < len(a) && isASCIIByteDigit(a[ea]) {
				ea++
			}
			eb := ib
			for eb < len(b) && isASCIIByteDigit(b[eb]) {
				eb++
			}
			na := strings.TrimLeft(a[ia:ea], "0")
			nb := strings.TrimLeft(b[ib:eb], "0")
			if len(na) != len(nb) {
				return len(na) < len(nb)
			}
			if na != nb {
				return na < nb
			}
			if (ea - ia) != (eb - ib) {
				return (ea - ia) < (eb - ib)
			}
			ia, ib = ea, eb
			continue
		}
		ca := toLowerASCII(a[ia])
		cb := toLowerASCII(b[ib])
		if ca != cb {
			return ca < cb
		}
		ia++
		ib++
	}
	if len(a) != len(b) {
		return len(a) < len(b)
	}
	return a < b
}

func isASCIIByteDigit(b byte) bool {
	return b >= '0' && b <= '9'
}

func toLowerASCII(b byte) byte {
	if b >= 'A' && b <= 'Z' {
		return b + ('a' - 'A')
	}
	return b
}

func (s *Server) brandIconPath() string {
	dist, err := webui.DistFS()
	if err == nil {
		if entries, readErr := fs.ReadDir(dist, "assets"); readErr == nil {
			for _, entry := range entries {
				name := entry.Name()
				if !entry.IsDir() && strings.HasPrefix(name, "brand-mark") && strings.HasSuffix(name, ".png") {
					return "/assets/" + name
				}
			}
		}
	}
	return "/assets/brand-mark.png"
}

func (s *Server) getSharedWebManifest(w http.ResponseWriter, r *http.Request) {
	_, artifact, ok := s.resolvePublicShare(w, r, store.ShareKindView)
	if !ok {
		return
	}
	rawToken := strings.TrimSpace(chi.URLParam(r, "token"))
	escapedToken := url.PathEscape(rawToken)
	title := strings.TrimSpace(artifact.Title)
	if title == "" {
		title = "Artifact Studio"
	}
	manifest := webAppManifest{
		Name:            title,
		ShortName:       title,
		StartURL:        "/s/" + escapedToken + "/play",
		Scope:           "/s/" + escapedToken + "/",
		Display:         "standalone",
		BackgroundColor: "#ffffff",
		ThemeColor:      "#ffffff",
		Icons: []webAppManifestIcon{
			{
				Src:     s.brandIconPath(),
				Sizes:   "256x256",
				Type:    "image/png",
				Purpose: "any",
			},
		},
	}
	w.Header().Set("Content-Type", "application/manifest+json; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	if r.Method == http.MethodHead {
		return
	}
	_ = json.NewEncoder(w).Encode(manifest)
}

func (s *Server) serveSharedPlayShell(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	setPublicShareHeaders(w)
	rawToken := strings.TrimSpace(chi.URLParam(r, "token"))
	shellBytes := s.loadSPAShellHTML()

	if rawToken == "" {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(http.StatusNotFound)
		if r.Method != http.MethodHead {
			_, _ = w.Write(shellBytes)
		}
		return
	}
	share, artifact, err := s.store.ResolveShareByTokenHash(r.Context(), hashShareToken(rawToken), s.nowTime())
	if err != nil || share == nil || artifact == nil || share.Kind != store.ShareKindView {
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			writeServiceError(w, err)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(http.StatusNotFound)
		if r.Method != http.MethodHead {
			_, _ = w.Write(shellBytes)
		}
		return
	}

	title := strings.TrimSpace(artifact.Title)
	if title == "" {
		title = "Artifact Studio"
	}
	injected := injectSharedPlayShellMeta(shellBytes, rawToken, title, s.brandIconPath())
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	if r.Method != http.MethodHead {
		_, _ = w.Write(injected)
	}
}

func injectSharedPlayShellMeta(shell []byte, rawToken, title, iconURL string) []byte {
	escapedToken := url.PathEscape(rawToken)
	escapedTitle := html.EscapeString(title)
	escapedIcon := html.EscapeString(iconURL)

	viewportTag := `<meta name="viewport" content="width=device-width, initial-scale=1, maximum-scale=1, user-scalable=no, viewport-fit=cover">`
	titleTag := `<title>` + escapedTitle + `</title>`

	doc := string(shell)
	replacedViewport := false
	if metaViewportTagPattern.MatchString(doc) {
		doc = metaViewportTagPattern.ReplaceAllLiteralString(doc, viewportTag)
		replacedViewport = true
	}
	replacedTitle := false
	if htmlTitleTagPattern.MatchString(doc) {
		doc = htmlTitleTagPattern.ReplaceAllLiteralString(doc, titleTag)
		replacedTitle = true
	}

	var extra strings.Builder
	if !replacedViewport {
		extra.WriteString(viewportTag)
	}
	if !replacedTitle {
		extra.WriteString(titleTag)
	}
	extra.WriteString(`<link rel="manifest" href="/s/` + escapedToken + `/manifest.webmanifest">`)
	extra.WriteString(`<meta name="apple-mobile-web-app-capable" content="yes">`)
	extra.WriteString(`<meta name="mobile-web-app-capable" content="yes">`)
	extra.WriteString(`<meta name="apple-mobile-web-app-status-bar-style" content="default">`)
	extra.WriteString(`<meta name="apple-mobile-web-app-title" content="` + escapedTitle + `">`)
	if escapedIcon != "" {
		extra.WriteString(`<link rel="apple-touch-icon" href="` + escapedIcon + `">`)
	}
	snippet := extra.String()

	if loc := headCloseTagPattern.FindStringIndex(doc); loc != nil {
		return []byte(doc[:loc[0]] + snippet + doc[loc[0]:])
	}
	if loc := headOpenTagPattern.FindStringIndex(doc); loc != nil {
		return []byte(doc[:loc[1]] + snippet + doc[loc[1]:])
	}
	return []byte(snippet + doc)
}
