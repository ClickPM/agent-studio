// Package registry owns Artifact Studio's artifact type catalogue and the
// filesystem scaffolding for each supported type.
package registry

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"

	"github.com/artifact-studio/studio/internal/types"
)

// Registry is safe for concurrent readers. Custom types can be reloaded while
// callers are resolving type specifications.
type Registry struct {
	mu       sync.RWMutex
	homeDir  string
	specs    map[types.ArtifactTypeID]*types.TypeSpec
	builtins map[types.ArtifactTypeID]struct{}
}

// NewRegistry returns a registry containing all nine built-in artifact types.
func NewRegistry() *Registry {
	r := &Registry{specs: make(map[types.ArtifactTypeID]*types.TypeSpec), builtins: make(map[types.ArtifactTypeID]struct{})}
	for _, spec := range builtinSpecs() {
		r.specs[spec.ID] = cloneSpec(spec)
		r.builtins[spec.ID] = struct{}{}
	}
	return r
}

// New is an alias for NewRegistry.
func New() *Registry { return NewRegistry() }

func builtinSpecs() []*types.TypeSpec {
	return []*types.TypeSpec{
		{ID: types.TypeDesign, Name: "Design", Description: "Canvas artboards and byte-preserving .dc.html components", Storage: types.StorageFiles, MarkerFile: "project/canvas.json", Exports: []string{"png", "pdf", "html", "figma-html", "zip"}, SupportsDS: true, Capabilities: []string{"dom", "javascript"}, DefaultWidth: 1440, DefaultHeight: 900},
		{ID: types.TypeDesignSystem, Name: "Design System", Description: "Reusable design tokens, generated CSS, and DESIGN.md guidance", Storage: types.StorageFiles, MarkerFile: "project/design-system.json", Exports: []string{"css", "design-md", "json", "zip"}, SupportsDS: false, Capabilities: []string{"dom"}, DefaultWidth: 1440, DefaultHeight: 900},
		{ID: types.TypeSlides, Name: "Slides", Description: "Presentation decks with independent .dc.html slides", Storage: types.StorageFiles, MarkerFile: "project/deck.json", Exports: []string{"pdf", "pptx", "html", "png", "zip"}, SupportsDS: true, Capabilities: []string{"dom", "javascript"}, DefaultWidth: 1280, DefaultHeight: 720},
		{ID: types.TypeWhiteboard, Name: "Whiteboard", Description: "Freeform vector board with structured JSON persistence", Storage: types.StorageJSON, MarkerFile: "db/board/meta.json", Exports: []string{"svg", "png", "zip"}, SupportsDS: false, Capabilities: []string{"canvas"}, DefaultWidth: 1600, DefaultHeight: 1000},
		{ID: types.TypeDocs, Name: "Docs", Description: "Multi-tab rich-text documents", Storage: types.StorageJSON, MarkerFile: "doc/doc.json", Exports: []string{"md", "html", "docx", "pdf", "zip"}, SupportsDS: false, Capabilities: []string{"rich-text"}, DefaultWidth: 900, DefaultHeight: 1100},
		{ID: types.TypeSheets, Name: "Sheets", Description: "Spreadsheet grid with formulas and structured data", Storage: types.StorageJSON, MarkerFile: "sheet/sheet.json", Exports: []string{"xlsx", "csv", "zip"}, SupportsDS: false, Capabilities: []string{"formulas"}, DefaultWidth: 1200, DefaultHeight: 800},
		{ID: types.TypeData, Name: "Data", Description: "Datasets and interactive HTML dashboards", Storage: types.StorageJSON, MarkerFile: "db/dash/meta.json", Exports: []string{"json", "html", "pdf", "zip"}, SupportsDS: true, Capabilities: []string{"charts", "datasets"}, DefaultWidth: 1440, DefaultHeight: 900},
		{ID: types.TypeMotion, Name: "Motion", Description: "Deterministic timeline and animated HTML scenes", Storage: types.StorageJSON, MarkerFile: "db/film/meta.json", Exports: []string{"mp4", "gif", "html", "zip"}, SupportsDS: true, Capabilities: []string{"animation", "timeline"}, DefaultWidth: 1920, DefaultHeight: 1080},
		{ID: types.TypePage, Name: "Page", Description: "Sandboxed standalone HTML with an explicit capability manifest", Storage: types.StorageFiles, MarkerFile: ".artifact.json", Exports: []string{"html", "png", "pdf", "zip"}, SupportsDS: true, Capabilities: []string{"dom", "javascript"}, DefaultWidth: 1440, DefaultHeight: 900},
	}
}

// AllowedCapabilities is the closed vocabulary understood by page manifests.
// Custom type import may only emit names from this list.
var AllowedCapabilities = []string{
	"dom", "javascript", "local-storage", "network", "clipboard", "downloads",
	"camera", "microphone", "geolocation", "canvas", "charts", "datasets",
	"rich-text", "formulas", "animation", "timeline",
}

var allowedCapabilitySet = func() map[string]bool {
	m := make(map[string]bool, len(AllowedCapabilities))
	for _, c := range AllowedCapabilities {
		m[c] = true
	}
	return m
}()

// IsAllowedCapability reports whether name is part of the page capability
// vocabulary. Names are intentionally case-sensitive and stable in manifests.
func IsAllowedCapability(name string) bool { return allowedCapabilitySet[name] }

var customIDPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]*$`)

// LoadCustomTypes loads custom type specifications from
// <homeDir>/custom-types/*/artifact-type.json. A missing custom-types directory
// is not an error. Invalid manifests fail the load rather than being silently
// registered under a different identity.
func LoadCustomTypes(homeDir string) ([]*types.TypeSpec, error) {
	if strings.TrimSpace(homeDir) == "" {
		return nil, fmt.Errorf("registry: home directory is empty")
	}
	dir := filepath.Join(homeDir, "custom-types")
	entries, err := os.ReadDir(dir)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("registry: read custom types: %w", err)
	}
	var specs []*types.TypeSpec
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		path := filepath.Join(dir, entry.Name(), "artifact-type.json")
		data, err := os.ReadFile(path)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("registry: read %s: %w", path, err)
		}
		var spec types.TypeSpec
		if err := json.Unmarshal(data, &spec); err != nil {
			return nil, fmt.Errorf("registry: parse %s: %w", path, err)
		}
		if !customIDPattern.MatchString(string(spec.ID)) || string(spec.ID) != entry.Name() {
			return nil, fmt.Errorf("registry: %s: id %q must match directory %q and be lowercase kebab-case", path, spec.ID, entry.Name())
		}
		if isBuiltinID(spec.ID) {
			return nil, fmt.Errorf("registry: custom type %q shadows a built-in", spec.ID)
		}
		if spec.Storage == "" {
			spec.Storage = types.StorageFiles
		}
		if spec.Storage != types.StorageFiles && spec.Storage != types.StorageJSON {
			return nil, fmt.Errorf("registry: %s: invalid storage kind %q", path, spec.Storage)
		}
		if spec.MarkerFile == "" || !safeRelativePath(spec.MarkerFile) {
			return nil, fmt.Errorf("registry: %s: markerFile must be a safe relative path", path)
		}
		if len(spec.Capabilities) > 0 && spec.Storage == types.StorageFiles {
			for _, capability := range spec.Capabilities {
				if !IsAllowedCapability(capability) {
					return nil, fmt.Errorf("registry: %s: unsupported capability %q", path, capability)
				}
			}
		}
		if spec.Name == "" {
			spec.Name = string(spec.ID)
		}
		if len(spec.Exports) == 0 {
			spec.Exports = []string{"html", "zip"}
		}
		spec.Custom = true
		spec.CustomDir = filepath.Join(dir, entry.Name())
		specs = append(specs, &spec)
	}
	sort.Slice(specs, func(i, j int) bool { return specs[i].ID < specs[j].ID })
	return specs, nil
}

// LoadCustomTypes replaces custom registrations atomically and retains all
// built-ins. The method form is convenient for daemon startup.
func (r *Registry) LoadCustomTypes(homeDir string) error {
	specs, err := LoadCustomTypes(homeDir)
	if err != nil {
		return err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	for id := range r.specs {
		if _, builtin := r.builtins[id]; !builtin {
			delete(r.specs, id)
		}
	}
	for _, spec := range specs {
		r.specs[spec.ID] = cloneSpec(spec)
	}
	r.homeDir = homeDir
	return nil
}

// Get returns an isolated copy of a type specification.
func (r *Registry) Get(id types.ArtifactTypeID) (*types.TypeSpec, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	spec, ok := r.specs[id]
	if !ok {
		return nil, false
	}
	return cloneSpec(spec), true
}

// Type is an alias for Get.
func (r *Registry) Type(id types.ArtifactTypeID) (*types.TypeSpec, bool) { return r.Get(id) }

// Types returns every registered type, ordered by ID.
func (r *Registry) Types() []*types.TypeSpec {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]*types.TypeSpec, 0, len(r.specs))
	for _, spec := range r.specs {
		out = append(out, cloneSpec(spec))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// Builtins returns the nine immutable built-in specifications.
func (r *Registry) Builtins() []*types.TypeSpec {
	out := make([]*types.TypeSpec, 0, len(r.builtins))
	for _, spec := range builtinSpecs() {
		out = append(out, cloneSpec(spec))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

func cloneSpec(in *types.TypeSpec) *types.TypeSpec {
	if in == nil {
		return nil
	}
	out := *in
	out.Exports = append([]string(nil), in.Exports...)
	out.Capabilities = append([]string(nil), in.Capabilities...)
	return &out
}

func isBuiltinID(id types.ArtifactTypeID) bool {
	for _, spec := range builtinSpecs() {
		if spec.ID == id {
			return true
		}
	}
	return false
}

func safeRelativePath(path string) bool {
	if path == "" || filepath.IsAbs(path) || strings.Contains(path, `\`) {
		return false
	}
	clean := filepath.ToSlash(filepath.Clean(path))
	return clean != "." && clean != ".." && !strings.HasPrefix(clean, "../")
}
