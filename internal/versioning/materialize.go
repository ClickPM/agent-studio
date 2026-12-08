package versioning

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/artifact-studio/studio/internal/types"
)

// EnsureMaterialized guarantees that <home>/artifacts/<artifactID>/ matches
// HEAD on disk, performing a full rebuild whenever materialized_version is out
// of date or the work tree directory is missing.
func (s *Service) EnsureMaterialized(ctx context.Context, artifactID string) (string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	unlock := s.lockArtifact(artifactID)
	defer unlock()

	artifact, err := s.store.GetContext(ctx, artifactID)
	if err != nil {
		return "", err
	}
	return s.ensureMaterializedLocked(ctx, artifact)
}

func (s *Service) ensureMaterializedLocked(ctx context.Context, artifact *types.Artifact) (string, error) {
	workDir := s.store.ArtifactWorkDir(artifact.ID)
	if artifact.MaterializedVersion == artifact.CurrentVersion && isDirectory(workDir) {
		return workDir, nil
	}

	rows, err := s.store.LoadVersionManifest(ctx, artifact.ID, artifact.CurrentVersion)
	if err != nil {
		return "", err
	}
	manifest := make(map[string]manifestEntry, len(rows))
	for _, row := range rows {
		manifest[row.Path] = manifestEntry{
			Path:       row.Path,
			BlobSHA256: row.BlobSHA256,
			Size:       row.Size,
		}
	}
	if err := s.materializeFullRebuild(workDir, manifest); err != nil {
		return "", fmt.Errorf("versioning: rebuild work tree for %s: %w", artifact.ID, err)
	}
	if err := s.store.UpdateMaterializedVersion(ctx, artifact.ID, artifact.CurrentVersion); err != nil {
		return "", err
	}
	return workDir, nil
}

// WithVersionDir invokes fn against a directory containing the exact immutable
// files of version (or HEAD when version <= 0). When the requested version is
// HEAD, it holds the per-artifact lock, materializes HEAD if the work tree is
// stale or missing, and runs fn directly against the work tree (no temp copy)
// only when materialized_version matches the requested version. For historical
// versions, it releases the per-artifact lock, materializes that version into
// a temporary directory via MaterializeVersionToDir, and runs fn there.
func (s *Service) WithVersionDir(ctx context.Context, artifactID string, version int, fn func(dir string) error) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if fn == nil {
		return errors.New("versioning: WithVersionDir callback is required")
	}

	unlock := s.lockArtifact(artifactID)
	locked := true
	release := func() {
		if locked {
			locked = false
			unlock()
		}
	}
	defer release()

	artifact, err := s.store.GetContext(ctx, artifactID)
	if err != nil {
		return err
	}
	if version <= 0 {
		version = artifact.CurrentVersion
	}
	if version == artifact.CurrentVersion {
		workDir, err := s.ensureMaterializedLocked(ctx, artifact)
		if err != nil {
			return err
		}
		return fn(workDir)
	}
	release()

	tmpDir, err := os.MkdirTemp("", "studio-version-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(tmpDir) }()
	if err := s.MaterializeVersionToDir(ctx, artifactID, version, tmpDir); err != nil {
		return err
	}
	return fn(tmpDir)
}

// MaterializeVersionToDir materializes a specific immutable version manifest
// into targetDir (typically a temporary directory for historical checks).
func (s *Service) MaterializeVersionToDir(ctx context.Context, artifactID string, version int, targetDir string) error {
	if ctx == nil {
		ctx = context.Background()
	}
	rows, err := s.store.LoadVersionManifest(ctx, artifactID, version)
	if err != nil {
		return err
	}
	manifest := make(map[string]manifestEntry, len(rows))
	for _, row := range rows {
		manifest[row.Path] = manifestEntry{
			Path:       row.Path,
			BlobSHA256: row.BlobSHA256,
			Size:       row.Size,
		}
	}
	return s.materializeFullRebuild(targetDir, manifest)
}

// RepairAll checks every live artifact on startup and rebuilds any work tree
// whose materialized_version differs from current_version or is missing on disk.
func (s *Service) RepairAll(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	artifacts, err := s.store.ListLiveArtifacts(ctx)
	if err != nil {
		return err
	}
	for _, artifact := range artifacts {
		workDir := s.store.ArtifactWorkDir(artifact.ID)
		if artifact.MaterializedVersion != artifact.CurrentVersion || !isDirectory(workDir) {
			if _, err := s.EnsureMaterialized(ctx, artifact.ID); err != nil {
				return fmt.Errorf("versioning: repair artifact %s: %w", artifact.ID, err)
			}
		}
	}
	return nil
}

func (s *Service) materializeIncremental(workDir string, changes VersionChanges, nextManifest map[string]manifestEntry) error {
	if err := os.MkdirAll(workDir, 0o755); err != nil {
		return err
	}
	// Perform deletes before writes so case-only renames and file<->dir swaps succeed cleanly.
	for _, rel := range changes.Deleted {
		target := filepath.Join(workDir, filepath.FromSlash(rel))
		if err := os.Remove(target); err != nil && !os.IsNotExist(err) {
			return fmt.Errorf("remove %q: %w", rel, err)
		}
		pruneEmptyParents(workDir, filepath.Dir(target))
	}
	toWrite := make([]string, 0, len(changes.Added)+len(changes.Modified))
	toWrite = append(toWrite, changes.Added...)
	toWrite = append(toWrite, changes.Modified...)
	sort.Strings(toWrite)
	for _, rel := range toWrite {
		entry := nextManifest[rel]
		if err := s.writeBlobToWorkTree(workDir, rel, entry.BlobSHA256); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) materializeFullRebuild(workDir string, manifest map[string]manifestEntry) error {
	if err := os.MkdirAll(workDir, 0o755); err != nil {
		return err
	}
	neededDirs := make(map[string]bool)
	for rel := range manifest {
		for dir := filepath.ToSlash(filepath.Dir(filepath.FromSlash(rel))); dir != "." && dir != "" && dir != "/"; dir = filepath.ToSlash(filepath.Dir(filepath.FromSlash(dir))) {
			neededDirs[dir] = true
		}
	}

	// Pass 1: remove stray files, symlinks, and conflicting directories.
	if err := filepath.WalkDir(workDir, func(current string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if current == workDir {
			return nil
		}
		rel, err := filepath.Rel(workDir, current)
		if err != nil {
			return err
		}
		relSlash := filepath.ToSlash(rel)
		if entry.Type()&os.ModeSymlink != 0 {
			return os.Remove(current)
		}
		if entry.IsDir() {
			if _, isWantedFile := manifest[relSlash]; isWantedFile || !neededDirs[relSlash] {
				if err := os.RemoveAll(current); err != nil {
					return err
				}
				return filepath.SkipDir
			}
			return nil
		}
		if _, isWantedFile := manifest[relSlash]; !isWantedFile {
			return os.Remove(current)
		}
		return nil
	}); err != nil {
		return err
	}

	// Pass 2: materialize every missing or mismatched file from blobs.
	sortedPaths := make([]string, 0, len(manifest))
	for rel := range manifest {
		sortedPaths = append(sortedPaths, rel)
	}
	sort.Strings(sortedPaths)
	for _, rel := range sortedPaths {
		entry := manifest[rel]
		dest := filepath.Join(workDir, filepath.FromSlash(rel))
		if fileMatchesBlob(dest, entry.BlobSHA256, entry.Size) {
			continue
		}
		if err := s.writeBlobToWorkTree(workDir, rel, entry.BlobSHA256); err != nil {
			return err
		}
	}

	// Pass 3: prune any remaining empty subdirectories (keeping workDir itself).
	return pruneAllEmptyDirs(workDir)
}

func (s *Service) writeBlobToWorkTree(workDir, rel, blobSHA string) error {
	dest := filepath.Join(workDir, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
		return fmt.Errorf("mkdir for %q: %w", rel, err)
	}
	src, err := s.blobs.Open(blobSHA)
	if err != nil {
		return fmt.Errorf("open blob %s for %q: %w", blobSHA, rel, err)
	}
	defer src.Close()

	tmp, err := os.CreateTemp(filepath.Dir(dest), ".studio-mat-*")
	if err != nil {
		return fmt.Errorf("create temp for %q: %w", rel, err)
	}
	tmpPath := tmp.Name()
	closed := false
	committed := false
	defer func() {
		if !closed {
			_ = tmp.Close()
		}
		if !committed {
			_ = os.Remove(tmpPath)
		}
	}()
	if _, err := io.Copy(tmp, src); err != nil {
		return fmt.Errorf("copy blob for %q: %w", rel, err)
	}
	if err := tmp.Chmod(0o644); err != nil {
		return fmt.Errorf("chmod temp for %q: %w", rel, err)
	}
	if err := tmp.Sync(); err != nil {
		return fmt.Errorf("sync temp for %q: %w", rel, err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close temp for %q: %w", rel, err)
	}
	closed = true
	if err := os.Rename(tmpPath, dest); err != nil {
		return fmt.Errorf("rename %q: %w", rel, err)
	}
	committed = true
	return nil
}

func fileMatchesBlob(path, wantSHA string, wantSize int64) bool {
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() != wantSize {
		return false
	}
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	hasher := sha256.New()
	if _, err := io.Copy(hasher, f); err != nil {
		return false
	}
	return hex.EncodeToString(hasher.Sum(nil)) == wantSHA
}

func pruneEmptyParents(root, dir string) {
	cleanRoot := filepath.Clean(root)
	cur := filepath.Clean(dir)
	for cur != cleanRoot && strings.HasPrefix(cur, cleanRoot+string(filepath.Separator)) {
		if err := os.Remove(cur); err != nil {
			// Directory not empty or already absent.
			return
		}
		cur = filepath.Dir(cur)
	}
}

func pruneAllEmptyDirs(root string) error {
	var dirs []string
	if err := filepath.WalkDir(root, func(current string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() && current != root {
			dirs = append(dirs, current)
		}
		return nil
	}); err != nil {
		return err
	}
	// Sort deepest first so nested empty directories collapse cleanly.
	sort.Slice(dirs, func(i, j int) bool { return len(dirs[i]) > len(dirs[j]) })
	for _, dir := range dirs {
		_ = os.Remove(dir)
	}
	return nil
}

func isDirectory(p string) bool {
	info, err := os.Stat(p)
	return err == nil && info.IsDir()
}
