package store

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/agent-studio/studio/internal/types"
)

// DataEntry describes one direct child returned by ListData.
type DataEntry struct {
	Path    string    `json:"path"`
	Name    string    `json:"name"`
	IsDir   bool      `json:"isDir"`
	Size    int64     `json:"size"`
	ModTime time.Time `json:"modTime"`
}

// DataOperation is one action in BatchData. Action is set, patch, or delete.
type DataOperation struct {
	Action string `json:"action"`
	Path   string `json:"path"`
	Value  any    `json:"value,omitempty"`
}

// GetData reads a JSON file confined to artifact.RootDir. Numbers use the
// standard encoding/json float64 representation for API consistency.
func (s *Store) GetData(artifact *types.Artifact, path string) (any, error) {
	resolved, err := resolveDataPath(artifact, path, false, true)
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(resolved)
	if err != nil {
		return nil, fmt.Errorf("store: read data %s: %w", path, err)
	}
	var value any
	if err := json.Unmarshal(data, &value); err != nil {
		return nil, fmt.Errorf("store: decode data %s: %w", path, err)
	}
	return value, nil
}

// ListData lists direct children of a confined directory. Paths are relative to
// the artifact root and always use forward slashes.
func (s *Store) ListData(artifact *types.Artifact, dir string) ([]DataEntry, error) {
	if dir == "" {
		dir = "."
	}
	resolved, err := resolveDataPath(artifact, dir, false, false)
	if err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(resolved)
	if err != nil {
		return nil, fmt.Errorf("store: list data %s: %w", dir, err)
	}
	out := make([]DataEntry, 0, len(entries))
	for _, entry := range entries {
		info, err := entry.Info()
		if err != nil {
			return nil, err
		}
		rel := filepath.ToSlash(filepath.Join(filepath.FromSlash(dir), entry.Name()))
		if dir == "." {
			rel = entry.Name()
		}
		out = append(out, DataEntry{Path: rel, Name: entry.Name(), IsDir: entry.IsDir(), Size: info.Size(), ModTime: info.ModTime()})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].IsDir != out[j].IsDir {
			return out[i].IsDir
		}
		return out[i].Name < out[j].Name
	})
	return out, nil
}

// SetData creates or atomically replaces a JSON file.
func (s *Store) SetData(artifact *types.Artifact, path string, value any) error {
	resolved, err := resolveDataPath(artifact, path, true, true)
	if err != nil {
		return err
	}
	data, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return fmt.Errorf("store: encode data %s: %w", path, err)
	}
	data = append(data, '\n')
	if err := atomicWriteFile(resolved, data, 0o644); err != nil {
		return fmt.Errorf("store: write data %s: %w", path, err)
	}
	return nil
}

// PatchData applies an RFC 7396 JSON merge patch to an existing JSON object.
// Null members delete keys; arrays and scalars replace the previous value.
func (s *Store) PatchData(artifact *types.Artifact, path string, patch map[string]any) error {
	resolved, err := resolveDataPath(artifact, path, false, true)
	if err != nil {
		return err
	}
	data, err := os.ReadFile(resolved)
	if err != nil {
		return fmt.Errorf("store: read data for patch %s: %w", path, err)
	}
	var current map[string]any
	if err := json.Unmarshal(data, &current); err != nil {
		return fmt.Errorf("store: patch target %s is not a JSON object: %w", path, err)
	}
	if current == nil {
		current = map[string]any{}
	}
	merged := mergePatch(current, patch).(map[string]any)
	encoded, err := json.MarshalIndent(merged, "", "  ")
	if err != nil {
		return fmt.Errorf("store: encode patched data: %w", err)
	}
	return atomicWriteFile(resolved, append(encoded, '\n'), 0o644)
}

// DeleteData removes a JSON file. The artifact root itself cannot be deleted.
func (s *Store) DeleteData(artifact *types.Artifact, path string) error {
	resolved, err := resolveDataPath(artifact, path, false, true)
	if err != nil {
		return err
	}
	if err := os.Remove(resolved); err != nil {
		return fmt.Errorf("store: delete data %s: %w", path, err)
	}
	return nil
}

// BatchData applies structured operations as one rollback-capable unit. If any
// action fails, all earlier file changes in the batch are restored.
func (s *Store) BatchData(artifact *types.Artifact, operations []DataOperation) error {
	if len(operations) == 0 {
		return nil
	}
	type snapshot struct {
		path   string
		data   []byte
		mode   os.FileMode
		exists bool
	}
	seen := map[string]bool{}
	snapshotIndex := map[string]int{}
	var snapshots []snapshot
	for _, operation := range operations {
		switch operation.Action {
		case "set", "patch", "delete":
		default:
			return fmt.Errorf("store: unsupported batch action %q", operation.Action)
		}
		resolved, err := resolveDataPath(artifact, operation.Path, false, true)
		if err != nil {
			return err
		}
		if seen[resolved] {
			continue
		}
		seen[resolved] = true
		info, err := os.Stat(resolved)
		if err == nil {
			data, readErr := os.ReadFile(resolved)
			if readErr != nil {
				return readErr
			}
			snapshotIndex[resolved] = len(snapshots)
			snapshots = append(snapshots, snapshot{path: resolved, data: data, mode: info.Mode().Perm(), exists: true})
		} else if os.IsNotExist(err) {
			snapshotIndex[resolved] = len(snapshots)
			snapshots = append(snapshots, snapshot{path: resolved})
		} else {
			return err
		}
	}
	apply := func(operation DataOperation) error {
		switch operation.Action {
		case "set":
			return s.SetData(artifact, operation.Path, operation.Value)
		case "patch":
			patch, ok := operation.Value.(map[string]any)
			if !ok {
				return fmt.Errorf("store: patch batch value must be an object")
			}
			return s.PatchData(artifact, operation.Path, patch)
		case "delete":
			return s.DeleteData(artifact, operation.Path)
		}
		return nil
	}
	var applied []string
	appliedSet := map[string]bool{}
	for _, operation := range operations {
		resolved, _ := resolveDataPath(artifact, operation.Path, false, true)
		if err := apply(operation); err != nil {
			rollbackErrors := []error{err}
			for index := len(applied) - 1; index >= 0; index-- {
				original := snapshots[snapshotIndex[applied[index]]]
				if !original.exists {
					if removeErr := os.Remove(original.path); removeErr != nil && !os.IsNotExist(removeErr) {
						rollbackErrors = append(rollbackErrors, removeErr)
					}
				} else if writeErr := atomicWriteFile(original.path, original.data, original.mode); writeErr != nil {
					rollbackErrors = append(rollbackErrors, writeErr)
				}
			}
			return errors.Join(rollbackErrors...)
		}
		if !appliedSet[resolved] {
			appliedSet[resolved] = true
			applied = append(applied, resolved)
		}
	}
	return nil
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

// resolveDataPath rejects absolute paths, traversal, backslashes, non-JSON file
// targets, and every symlink component. Symlinks are rejected even when they
// point inside the artifact: a write must never be able to escape after a
// concurrent link swap.
func resolveDataPath(artifact *types.Artifact, path string, createParent, requireFile bool) (string, error) {
	if artifact == nil || strings.TrimSpace(artifact.RootDir) == "" {
		return "", errors.New("store: artifact root is empty")
	}
	if strings.TrimSpace(path) == "" {
		return "", errors.New("store: data path is empty")
	}
	if filepath.IsAbs(path) || strings.Contains(path, `\`) || strings.Contains(path, ":") {
		return "", fmt.Errorf("store: unsafe data path %q", path)
	}
	clean := filepath.ToSlash(filepath.Clean(filepath.FromSlash(path)))
	if clean == ".." || strings.HasPrefix(clean, "../") {
		return "", fmt.Errorf("store: data path escapes artifact root: %q", path)
	}
	if requireFile {
		if clean == "." {
			return "", errors.New("store: data path must name a JSON file")
		}
		if !strings.HasSuffix(strings.ToLower(clean), ".json") {
			return "", fmt.Errorf("store: data path must end in .json: %q", path)
		}
	}
	root, err := filepath.Abs(artifact.RootDir)
	if err != nil {
		return "", err
	}
	root, err = filepath.EvalSymlinks(root)
	if err != nil {
		return "", fmt.Errorf("store: resolve artifact root: %w", err)
	}
	rootInfo, err := os.Stat(root)
	if err != nil || !rootInfo.IsDir() {
		return "", errors.New("store: artifact root is not a directory")
	}
	parts := strings.Split(clean, "/")
	if clean == "." {
		parts = nil
	}
	current := root
	for index, part := range parts {
		current = filepath.Join(current, part)
		info, err := os.Lstat(current)
		if os.IsNotExist(err) {
			if createParent && index < len(parts)-1 {
				if err := os.Mkdir(current, 0o755); err != nil && !os.IsExist(err) {
					return "", fmt.Errorf("store: create data directory: %w", err)
				}
				info, err = os.Lstat(current)
			} else {
				continue
			}
		}
		if err != nil {
			return "", fmt.Errorf("store: inspect data path: %w", err)
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return "", fmt.Errorf("store: symlink components are not allowed in data paths")
		}
		if index < len(parts)-1 && !info.IsDir() {
			return "", fmt.Errorf("store: data path component %q is not a directory", part)
		}
	}
	// Re-evaluate after directory creation to close the check/use gap as far as
	// the host filesystem permits.
	resolved, err := filepath.EvalSymlinks(current)
	if err != nil && !os.IsNotExist(err) {
		return "", err
	}
	if err == nil && !withinRoot(root, resolved) {
		return "", errors.New("store: resolved data path escapes artifact root")
	}
	return current, nil
}

func withinRoot(root, target string) bool {
	rel, err := filepath.Rel(root, target)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel)
}

func mkdirAll(path string) error { return os.MkdirAll(path, 0o755) }

func atomicWriteFile(path string, data []byte, mode os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	file, err := os.CreateTemp(filepath.Dir(path), ".studio-tmp-*")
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
	return os.Rename(temporary, path)
}
