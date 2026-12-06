package daemon

import (
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
)

// compatibleSheetRoot adapts the registry/frontend sparse top-level `cells`
// representation to the exporter's canonical per-sheet representation. The
// artifact itself is never rewritten: exports and formula evaluation operate on
// a temporary disk view containing the same real data.
func compatibleSheetRoot(root string) (string, func(), error) {
	noop := func() {}
	source := filepath.Join(root, "sheet", "sheet.json")
	data, err := os.ReadFile(source)
	if err != nil {
		return root, noop, err
	}
	var workbook map[string]json.RawMessage
	if err := json.Unmarshal(data, &workbook); err != nil {
		return root, noop, err
	}
	topCells, hasTopCells := workbook["cells"]
	if !hasTopCells {
		return root, noop, nil
	}
	var sheets []map[string]json.RawMessage
	if json.Unmarshal(workbook["sheets"], &sheets) == nil {
		for _, sheet := range sheets {
			if _, ok := sheet["cells"]; ok {
				return root, noop, nil
			}
			if _, ok := sheet["rows"]; ok {
				return root, noop, nil
			}
		}
	}
	var sheetMeta []struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	}
	_ = json.Unmarshal(workbook["sheets"], &sheetMeta)
	id, name := "sheet-01", "Sheet 1"
	if len(sheetMeta) > 0 {
		if sheetMeta[0].ID != "" {
			id = sheetMeta[0].ID
		}
		if sheetMeta[0].Name != "" {
			name = sheetMeta[0].Name
		}
	}
	var active string
	_ = json.Unmarshal(workbook["activeSheet"], &active)
	if active != "" {
		name = active
	}
	canonicalSheets, err := json.Marshal([]any{map[string]any{"id": id, "name": name, "cells": topCells}})
	if err != nil {
		return root, noop, err
	}
	workbook["sheets"] = canonicalSheets
	workbook["activeSheet"], _ = json.Marshal(name)
	normalized, err := json.MarshalIndent(workbook, "", "  ")
	if err != nil {
		return root, noop, err
	}
	temporary, err := os.MkdirTemp("", "studio-sheet-*")
	if err != nil {
		return root, noop, err
	}
	cleanup := func() { _ = os.RemoveAll(temporary) }
	destination := filepath.Join(temporary, "sheet", "sheet.json")
	if err := os.MkdirAll(filepath.Dir(destination), 0o755); err != nil {
		cleanup()
		return root, noop, err
	}
	if err := os.WriteFile(destination, append(normalized, '\n'), 0o644); err != nil {
		cleanup()
		return root, noop, err
	}
	return temporary, cleanup, nil
}

// compatibleDocsRoot adapts doc.json tabs expressed as IDs (the registry and
// workbench representation) to the exporter's tab-object representation. It
// copies the document to a temporary root and leaves authored source untouched.
func compatibleDocsRoot(root string) (string, func(), error) {
	noop := func() {}
	source := filepath.Join(root, "doc", "doc.json")
	data, err := os.ReadFile(source)
	if err != nil {
		return root, noop, err
	}
	var document map[string]any
	if err := json.Unmarshal(data, &document); err != nil {
		return root, noop, err
	}
	tabs, ok := document["tabs"].([]any)
	if !ok || len(tabs) == 0 {
		return root, noop, nil
	}
	changed := false
	canonical := make([]any, 0, len(tabs))
	for _, value := range tabs {
		if id, ok := value.(string); ok {
			changed = true
			canonical = append(canonical, map[string]any{"id": id, "file": filepath.ToSlash(filepath.Join("tabs", id+".json"))})
			continue
		}
		canonical = append(canonical, value)
	}
	if !changed {
		return root, noop, nil
	}
	document["tabs"] = canonical
	normalized, err := json.MarshalIndent(document, "", "  ")
	if err != nil {
		return root, noop, err
	}
	temporary, err := os.MkdirTemp("", "studio-doc-*")
	if err != nil {
		return root, noop, err
	}
	cleanup := func() { _ = os.RemoveAll(temporary) }
	if err := copyDirectory(filepath.Join(root, "doc"), filepath.Join(temporary, "doc")); err != nil {
		cleanup()
		return root, noop, err
	}
	if err := os.WriteFile(filepath.Join(temporary, "doc", "doc.json"), append(normalized, '\n'), 0o644); err != nil {
		cleanup()
		return root, noop, err
	}
	return temporary, cleanup, nil
}

func copyDirectory(source, destination string) error {
	return filepath.WalkDir(source, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		relative, err := filepath.Rel(source, path)
		if err != nil {
			return err
		}
		target := filepath.Join(destination, relative)
		if entry.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		if entry.Type()&os.ModeSymlink != 0 {
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return err
		}
		return os.WriteFile(target, data, 0o644)
	})
}
