package conformance

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/artifact-studio/studio/internal/registry"
	"github.com/artifact-studio/studio/internal/types"
)

func checkPage(rootDir string) ([]types.Diagnostic, error) {
	path := filepath.Join(rootDir, ".artifact.json")
	data, err := os.ReadFile(path)
	if err != nil {
		return []types.Diagnostic{{Code: "page.missing_manifest", Severity: "error", File: ".artifact.json", Message: "missing artifact manifest: " + err.Error(), Fix: "Create .artifact.json with a capabilities array."}}, nil
	}
	var manifest map[string]any
	if err := json.Unmarshal(data, &manifest); err != nil {
		return []types.Diagnostic{{Code: "page.invalid_manifest", Severity: "error", File: ".artifact.json", Message: "invalid .artifact.json: " + err.Error()}}, nil
	}
	if manifest == nil {
		return []types.Diagnostic{{Code: "page.invalid_manifest", Severity: "error", File: ".artifact.json", Message: ".artifact.json must contain an object"}}, nil
	}
	var diagnostics []types.Diagnostic
	capabilities, err := manifestCapabilities(manifest["capabilities"])
	if err != nil {
		diagnostics = append(diagnostics, types.Diagnostic{Code: "page.invalid_capabilities", Severity: "error", File: ".artifact.json", Message: err.Error(), Fix: "Declare capabilities as an array of names or an object with boolean values."})
		return diagnostics, nil
	}
	sort.Strings(capabilities)
	for _, capability := range capabilities {
		if !registry.IsAllowedCapability(capability) {
			diagnostics = append(diagnostics, types.Diagnostic{
				Code: "page.unknown_capability", Severity: "error", File: ".artifact.json",
				Message: fmt.Sprintf("unknown capability %q", capability),
				Fix:     "Use one of: " + strings.Join(registry.AllowedCapabilities, ", "),
			})
			continue
		}
		if capability == "local-storage" {
			diagnostics = append(diagnostics, types.Diagnostic{
				Code:     "page.local_storage",
				Severity: "warning",
				File:     ".artifact.json",
				Message:  `capability "local-storage" is unavailable in sandboxed opaque-origin previews`,
				Fix:      `Remove "local-storage" from .artifact.json and persist state in memory or via studio_data.`,
			})
		}
	}
	return diagnostics, nil
}

func manifestCapabilities(value any) ([]string, error) {
	if value == nil {
		return nil, nil
	}
	var out []string
	switch typed := value.(type) {
	case []any:
		for _, item := range typed {
			name, ok := item.(string)
			if !ok || strings.TrimSpace(name) == "" {
				return nil, fmt.Errorf("capability names must be non-empty strings")
			}
			out = append(out, name)
		}
	case map[string]any:
		for name, enabled := range typed {
			allowed, ok := enabled.(bool)
			if !ok {
				return nil, fmt.Errorf("capability %q must have a boolean value", name)
			}
			if allowed {
				out = append(out, name)
			}
		}
	default:
		return nil, fmt.Errorf("capabilities must be an array or object")
	}
	return out, nil
}
