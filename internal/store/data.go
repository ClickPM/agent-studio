package store

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"sort"
	"strings"
	"time"
)

// FileChange describes one pure file mutation returned by store computation
// helpers before being passed into versioning.Commit.
type FileChange struct {
	Path    string
	Delete  bool
	Content []byte
}

// ManifestFile is the minimal metadata needed to list structured data entries
// directly from an artifact version manifest.
type ManifestFile struct {
	Path string
	Size int64
}

// DataEntry describes one direct child returned by ListDataFromManifest.
type DataEntry struct {
	Path    string    `json:"path"`
	Name    string    `json:"name"`
	IsDir   bool      `json:"isDir"`
	Size    int64     `json:"size"`
	ModTime time.Time `json:"modTime"`
}

// DataOperation is one action in ComputeBatchData. Action is set, patch, or delete.
type DataOperation struct {
	Action string `json:"action"`
	Path   string `json:"path"`
	Value  any    `json:"value,omitempty"`
}

// ValidateDataPath enforces §5.3 path rules and (when requireJSONFile is true)
// requires a .json suffix.
func ValidateDataPath(path string, requireJSONFile bool) error {
	if err := ValidatePath(path); err != nil {
		return err
	}
	if requireJSONFile && !strings.HasSuffix(strings.ToLower(path), ".json") {
		return fmt.Errorf("%w: data path must end in .json: %q", ErrInvalidDataPath, path)
	}
	return nil
}

// DecodeData parses JSON data bytes into standard Go JSON values.
func DecodeData(data []byte) (any, error) {
	var value any
	if err := json.Unmarshal(data, &value); err != nil {
		return nil, fmt.Errorf("store: decode data: %w", err)
	}
	return value, nil
}

// ListDataFromManifest returns the direct children (files and immediate
// subdirectories) of dir within a version manifest, sorted dirs-first then by
// name.
func ListDataFromManifest(files []ManifestFile, dir string) ([]DataEntry, error) {
	prefix := ""
	if dir != "" && dir != "." {
		trimmed := strings.TrimSuffix(dir, "/")
		if err := ValidatePath(trimmed); err != nil {
			return nil, err
		}
		prefix = trimmed + "/"
	}

	dirs := make(map[string]struct{})
	out := make([]DataEntry, 0)
	matched := false
	for _, f := range files {
		if prefix != "" && !strings.HasPrefix(f.Path, prefix) {
			continue
		}
		matched = true
		rest := strings.TrimPrefix(f.Path, prefix)
		if rest == "" {
			continue
		}
		if slash := strings.IndexByte(rest, '/'); slash >= 0 {
			name := rest[:slash]
			if _, seen := dirs[name]; !seen {
				dirs[name] = struct{}{}
				out = append(out, DataEntry{
					Path:  prefix + name,
					Name:  name,
					IsDir: true,
				})
			}
			continue
		}
		out = append(out, DataEntry{
			Path:  f.Path,
			Name:  rest,
			IsDir: false,
			Size:  f.Size,
		})
	}
	if prefix != "" && !matched {
		return nil, fmt.Errorf("store: list data %s: %w", dir, os.ErrNotExist)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].IsDir != out[j].IsDir {
			return out[i].IsDir
		}
		return out[i].Name < out[j].Name
	})
	return out, nil
}

// ComputeSetData encodes value as indented JSON and returns a FileChange.
func ComputeSetData(path string, value any) (FileChange, error) {
	if err := ValidateDataPath(path, true); err != nil {
		return FileChange{}, err
	}
	data, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return FileChange{}, fmt.Errorf("store: encode data %s: %w", path, err)
	}
	data = append(data, '\n')
	return FileChange{Path: path, Content: data}, nil
}

// ComputePatchData applies an RFC 7396 JSON merge patch to currentData and
// returns the resulting FileChange.
func ComputePatchData(path string, currentData []byte, patch map[string]any) (FileChange, error) {
	if err := ValidateDataPath(path, true); err != nil {
		return FileChange{}, err
	}
	if patch == nil {
		return FileChange{}, errors.New("store: patch must be a JSON object")
	}
	var current map[string]any
	if err := json.Unmarshal(currentData, &current); err != nil {
		return FileChange{}, fmt.Errorf("store: patch target %s is not a JSON object: %w", path, err)
	}
	if current == nil {
		current = map[string]any{}
	}
	merged := mergePatch(current, patch).(map[string]any)
	encoded, err := json.MarshalIndent(merged, "", "  ")
	if err != nil {
		return FileChange{}, fmt.Errorf("store: encode patched data: %w", err)
	}
	return FileChange{Path: path, Content: append(encoded, '\n')}, nil
}

// ComputeDeleteData validates path and verifies the target currently exists.
func ComputeDeleteData(path string, exists bool) (FileChange, error) {
	if err := ValidateDataPath(path, true); err != nil {
		return FileChange{}, err
	}
	if !exists {
		return FileChange{}, fmt.Errorf("store: delete data %s: %w", path, os.ErrNotExist)
	}
	return FileChange{Path: path, Delete: true}, nil
}

// ComputeBatchData applies structured data operations purely in memory against
// readCurrent and returns the consolidated slice of FileChanges. If any
// operation fails, an error is returned with no changes produced.
func ComputeBatchData(operations []DataOperation, readCurrent func(path string) ([]byte, bool, error)) ([]FileChange, error) {
	if len(operations) == 0 {
		return nil, nil
	}
	type overlayEntry struct {
		exists bool
		data   []byte
	}
	overlay := make(map[string]overlayEntry, len(operations))
	order := make([]string, 0, len(operations))
	seenOrder := make(map[string]bool, len(operations))

	load := func(path string) ([]byte, bool, error) {
		if entry, ok := overlay[path]; ok {
			return entry.data, entry.exists, nil
		}
		if readCurrent == nil {
			return nil, false, nil
		}
		return readCurrent(path)
	}
	record := func(path string, entry overlayEntry) {
		overlay[path] = entry
		if !seenOrder[path] {
			seenOrder[path] = true
			order = append(order, path)
		}
	}

	for _, op := range operations {
		if err := ValidateDataPath(op.Path, true); err != nil {
			return nil, err
		}
		switch op.Action {
		case "set":
			ch, err := ComputeSetData(op.Path, op.Value)
			if err != nil {
				return nil, err
			}
			record(op.Path, overlayEntry{exists: true, data: ch.Content})
		case "patch":
			patch, ok := op.Value.(map[string]any)
			if !ok {
				return nil, fmt.Errorf("store: patch batch value must be an object")
			}
			current, exists, err := load(op.Path)
			if err != nil {
				return nil, err
			}
			if !exists {
				return nil, fmt.Errorf("store: read data for patch %s: %w", op.Path, os.ErrNotExist)
			}
			ch, err := ComputePatchData(op.Path, current, patch)
			if err != nil {
				return nil, err
			}
			record(op.Path, overlayEntry{exists: true, data: ch.Content})
		case "delete":
			_, exists, err := load(op.Path)
			if err != nil {
				return nil, err
			}
			if _, err := ComputeDeleteData(op.Path, exists); err != nil {
				return nil, err
			}
			record(op.Path, overlayEntry{exists: false})
		default:
			return nil, fmt.Errorf("store: unsupported batch action %q", op.Action)
		}
	}

	changes := make([]FileChange, 0, len(order))
	for _, path := range order {
		entry := overlay[path]
		if !entry.exists {
			changes = append(changes, FileChange{Path: path, Delete: true})
		} else {
			changes = append(changes, FileChange{Path: path, Content: entry.data})
		}
	}
	return changes, nil
}

func mergePatch(current, patch any) any {
	patchObject, ok := patch.(map[string]any)
	if !ok {
		return patch
	}
	currentObject, ok := current.(map[string]any)
	if !ok {
		currentObject = map[string]any{}
	}
	result := make(map[string]any, len(currentObject)+len(patchObject))
	for key, value := range currentObject {
		result[key] = value
	}
	for key, value := range patchObject {
		if value == nil {
			delete(result, key)
			continue
		}
		result[key] = mergePatch(result[key], value)
	}
	return result
}
