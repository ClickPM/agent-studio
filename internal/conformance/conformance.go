// Package conformance provides deterministic artifact quality gates.
package conformance

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/artifact-studio/studio/internal/dc"
	"github.com/artifact-studio/studio/internal/registry"
	"github.com/artifact-studio/studio/internal/types"
)

// CheckArtifact validates an artifact root according to its registered type.
// Diagnostics use root-relative slash paths and are sorted for stable CLI/API
// output. Filesystem failures are returned separately from quality findings.
func CheckArtifact(rootDir string, typeID types.ArtifactTypeID) ([]types.Diagnostic, error) {
	info, err := os.Stat(rootDir)
	if err != nil {
		return nil, fmt.Errorf("conformance: stat artifact root: %w", err)
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("conformance: artifact root %s is not a directory", rootDir)
	}
	if _, ok := registry.NewRegistry().Get(typeID); !ok {
		// Custom types are file-oriented and receive the page manifest check.
		if typeID == "" {
			return nil, fmt.Errorf("conformance: empty artifact type")
		}
	}
	var diagnostics []types.Diagnostic
	switch typeID {
	case types.TypeDesign, types.TypeSlides:
		diagnostics, err = checkDCTemplates(rootDir)
		if err != nil {
			return nil, err
		}
		allow, allowDiagnostics := loadAllowlist(rootDir)
		diagnostics = append(diagnostics, allowDiagnostics...)
		if tokensInstalled(rootDir) {
			diagnostics = append(diagnostics, checkRawColors(rootDir, allow, isDCHTML)...)
			diagnostics = append(diagnostics, checkHTMLContrast(rootDir, isDCHTML)...)
		}
		diagnostics = append(diagnostics, checkBaseline(rootDir, allow)...)
		diagnostics = append(diagnostics, checkMissingAssets(rootDir, isDCHTML)...)
	case types.TypeDesignSystem:
		diagnostics, err = checkDesignSystem(rootDir)
	case types.TypePage:
		diagnostics, err = checkPage(rootDir)
		if err == nil && tokensInstalled(rootDir) {
			diagnostics = append(diagnostics, checkInstalledDSHTML(rootDir, isPageHTML)...)
		}
	case types.TypeData:
		diagnostics, err = checkDCTemplates(rootDir)
		if err == nil && tokensInstalled(rootDir) {
			diagnostics = append(diagnostics, checkInstalledDSHTML(rootDir, isDataHTML)...)
		}
	case types.TypeMotion:
		diagnostics, err = checkDCTemplates(rootDir)
		if err == nil && tokensInstalled(rootDir) {
			diagnostics = append(diagnostics, checkInstalledDSHTML(rootDir, isMotionHTML)...)
		}
	default:
		diagnostics, err = checkDCTemplates(rootDir)
	}
	if err != nil {
		return nil, fmt.Errorf("conformance: inspect artifact: %w", err)
	}
	sort.SliceStable(diagnostics, func(i, j int) bool {
		left, right := diagnostics[i], diagnostics[j]
		if left.File != right.File {
			return left.File < right.File
		}
		if left.Line != right.Line {
			return left.Line < right.Line
		}
		if left.Column != right.Column {
			return left.Column < right.Column
		}
		if left.Code != right.Code {
			return left.Code < right.Code
		}
		return left.Message < right.Message
	})
	return diagnostics, nil
}

func checkDCTemplates(rootDir string) ([]types.Diagnostic, error) {
	var diagnostics []types.Diagnostic
	err := filepath.WalkDir(rootDir, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() || entry.Type()&os.ModeSymlink != 0 || !strings.HasSuffix(strings.ToLower(entry.Name()), ".dc.html") {
			return nil
		}
		rel, err := filepath.Rel(rootDir, path)
		if err != nil {
			return err
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		fileDiagnostics := dc.Check(string(data), path)
		for index := range fileDiagnostics {
			fileDiagnostics[index].File = filepath.ToSlash(rel)
		}
		diagnostics = append(diagnostics, fileDiagnostics...)
		return nil
	})
	return diagnostics, err
}

type allowlist struct {
	Allow map[string][]string `json:"allow"`
}

func loadAllowlist(rootDir string) (allowlist, []types.Diagnostic) {
	var config allowlist
	var diagnostics []types.Diagnostic
	for _, candidate := range []string{filepath.Join(rootDir, "_ds_conformance.json"), filepath.Join(rootDir, "project", "_ds_conformance.json")} {
		data, err := os.ReadFile(candidate)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			diagnostics = append(diagnostics, types.Diagnostic{Code: "ds.allowlist_read", Severity: "error", File: relativeFile(rootDir, candidate), Message: err.Error()})
			return config, diagnostics
		}
		if err := json.Unmarshal(data, &config); err != nil {
			diagnostics = append(diagnostics, types.Diagnostic{Code: "ds.invalid_allowlist", Severity: "error", File: relativeFile(rootDir, candidate), Message: "invalid _ds_conformance.json: " + err.Error()})
		}
		return config, diagnostics
	}
	return config, diagnostics
}

func tokensInstalled(rootDir string) bool {
	for _, candidate := range []string{
		"project/tokens.css", "project/tokens.json",
		"project/design-system/tokens.css", "project/design-system/tokens.json",
	} {
		if info, err := os.Stat(filepath.Join(rootDir, filepath.FromSlash(candidate))); err == nil && !info.IsDir() {
			return true
		}
	}
	return false
}

func relativeFile(rootDir, path string) string {
	rel, err := filepath.Rel(rootDir, path)
	if err != nil {
		return filepath.ToSlash(path)
	}
	return filepath.ToSlash(rel)
}

func allowedColor(config allowlist, file, color string) bool {
	for _, candidate := range config.Allow[file] {
		if candidate == "*" || normalizeColorLiteral(candidate) == normalizeColorLiteral(color) {
			return true
		}
	}
	return false
}

func checkInstalledDSHTML(rootDir string, match func(rel string) bool) []types.Diagnostic {
	allow, diagnostics := loadAllowlist(rootDir)
	diagnostics = append(diagnostics, checkRawColors(rootDir, allow, match)...)
	diagnostics = append(diagnostics, checkHTMLContrast(rootDir, match)...)
	diagnostics = append(diagnostics, checkMissingAssets(rootDir, match)...)
	return diagnostics
}

func isDCHTML(rel string) bool {
	return strings.HasSuffix(strings.ToLower(rel), ".dc.html")
}

func isPageHTML(rel string) bool {
	return strings.HasSuffix(strings.ToLower(rel), ".html")
}

func isDataHTML(rel string) bool {
	return strings.HasPrefix(rel, "project/") && strings.HasSuffix(strings.ToLower(rel), ".html")
}

func isMotionHTML(rel string) bool {
	return strings.HasPrefix(rel, "project/scenes/") && strings.HasSuffix(strings.ToLower(rel), ".html")
}

func normalizeColorLiteral(value string) string {
	return strings.ToLower(strings.Join(strings.Fields(value), ""))
}
