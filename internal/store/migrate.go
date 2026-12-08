package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/artifact-studio/studio/internal/blobstore"
	"github.com/google/uuid"
)

// MigrationError describes one skipped or problematic path encountered during
// automatic v1 → v2 migration.
type MigrationError struct {
	ArtifactID    string `json:"artifactId,omitempty"`
	Path          string `json:"path"`
	Reason        string `json:"reason"`
	QuarantinedTo string `json:"quarantinedTo,omitempty"`
}

// MigrationReport is persisted to <home>/migrations/v2-report.json after an
// automatic v1 → v2 migration.
type MigrationReport struct {
	Artifacts       int              `json:"artifacts"`
	Files           int              `json:"files"`
	Bytes           int64            `json:"bytes"`
	SkippedSymlinks []string         `json:"skippedSymlinks"`
	MissingRoots    []string         `json:"missingRoots"`
	Errors          []MigrationError `json:"errors"`
}

const schemaV2DDL = `
CREATE TABLE projects (
  id TEXT PRIMARY KEY,
  slug TEXT NOT NULL UNIQUE,
  name TEXT NOT NULL,
  description TEXT NOT NULL DEFAULT '',
  design_system_id TEXT REFERENCES artifacts(id) ON DELETE SET NULL,
  created_by TEXT NOT NULL,
  created_at TEXT NOT NULL,
  updated_at TEXT NOT NULL
);
CREATE TABLE artifacts (
  id TEXT PRIMARY KEY,
  project_id TEXT NOT NULL REFERENCES projects(id),
  type TEXT NOT NULL,
  title TEXT NOT NULL,
  current_version INTEGER NOT NULL,
  materialized_version INTEGER NOT NULL DEFAULT 0,
  design_system_id TEXT,
  design_system_version INTEGER,
  created_by TEXT NOT NULL,
  created_at TEXT NOT NULL,
  updated_at TEXT NOT NULL,
  deleted_at TEXT
);
CREATE INDEX idx_artifacts_project ON artifacts(project_id, deleted_at, updated_at DESC);
CREATE TABLE blobs (
  sha256 TEXT PRIMARY KEY,
  size INTEGER NOT NULL,
  created_at TEXT NOT NULL
);
CREATE TABLE versions (
  id TEXT PRIMARY KEY,
  artifact_id TEXT NOT NULL REFERENCES artifacts(id) ON DELETE CASCADE,
  number INTEGER NOT NULL,
  kind TEXT NOT NULL CHECK (kind IN ('create','publish','edit','rollback','file','dc_patch','data','csv_import','ds_generate','ds_install','taste','migrate')),
  message TEXT NOT NULL DEFAULT '',
  actor TEXT NOT NULL CHECK (actor IN ('agent','user','system')),
  token_name TEXT NOT NULL,
  agent_label TEXT NOT NULL DEFAULT '',
  mcp_session_id TEXT NOT NULL DEFAULT '',
  restored_from INTEGER,
  file_count INTEGER NOT NULL,
  total_bytes INTEGER NOT NULL,
  created_at TEXT NOT NULL,
  UNIQUE (artifact_id, number)
);
CREATE TABLE version_files (
  version_id TEXT NOT NULL REFERENCES versions(id) ON DELETE CASCADE,
  path TEXT NOT NULL,
  blob_sha256 TEXT NOT NULL REFERENCES blobs(sha256),
  size INTEGER NOT NULL,
  PRIMARY KEY (version_id, path)
);
CREATE TABLE comments (
  id TEXT PRIMARY KEY,
  artifact_id TEXT NOT NULL REFERENCES artifacts(id) ON DELETE CASCADE,
  version_number INTEGER NOT NULL,
  parent_id TEXT REFERENCES comments(id) ON DELETE CASCADE,
  actor TEXT NOT NULL,
  token_name TEXT NOT NULL,
  author TEXT NOT NULL,
  body TEXT NOT NULL,
  status TEXT NOT NULL DEFAULT 'open' CHECK (status IN ('open','resolved')),
  anchor_json TEXT,
  created_at TEXT NOT NULL,
  updated_at TEXT NOT NULL
);
CREATE INDEX idx_comments_artifact_created ON comments(artifact_id, created_at);
CREATE INDEX idx_comments_parent ON comments(parent_id);
CREATE TABLE tokens (
  id TEXT PRIMARY KEY,
  name TEXT NOT NULL,
  role TEXT NOT NULL CHECK (role IN ('admin','agent')),
  secret_sha256 TEXT NOT NULL UNIQUE,
  created_at TEXT NOT NULL,
  last_used_at TEXT,
  revoked_at TEXT
);
CREATE UNIQUE INDEX idx_tokens_active_name ON tokens(name) WHERE revoked_at IS NULL;
CREATE TABLE sessions (
  id_sha256 TEXT PRIMARY KEY,
  token_name TEXT NOT NULL,
  created_at TEXT NOT NULL,
  expires_at TEXT NOT NULL,
  last_seen_at TEXT NOT NULL
);
CREATE TABLE login_codes (
  code_sha256 TEXT PRIMARY KEY,
  token_name TEXT NOT NULL,
  next_path TEXT NOT NULL,
  expires_at TEXT NOT NULL,
  used_at TEXT
);
CREATE TABLE activity (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  ts TEXT NOT NULL,
  actor TEXT NOT NULL,
  token_name TEXT NOT NULL,
  agent_label TEXT NOT NULL DEFAULT '',
  project_id TEXT,
  artifact_id TEXT,
  action TEXT NOT NULL,
  version_number INTEGER
);
`

const schemaV3SharesDDL = `
CREATE TABLE IF NOT EXISTS shares (
  id TEXT PRIMARY KEY,
  artifact_id TEXT NOT NULL REFERENCES artifacts(id) ON DELETE CASCADE,
  token_hash TEXT NOT NULL UNIQUE,
  token_hint TEXT NOT NULL,
  label TEXT NOT NULL DEFAULT '',
  created_by TEXT NOT NULL,
  created_at TEXT NOT NULL,
  expires_at TEXT,
  revoked_at TEXT
);
CREATE INDEX IF NOT EXISTS idx_shares_artifact_created ON shares(artifact_id, created_at DESC);
`

const schemaV4ShareKindDDL = `ALTER TABLE shares ADD COLUMN kind TEXT NOT NULL DEFAULT 'view' CHECK (kind IN ('view','agent'));`

func (s *Store) initOrMigrate(beforeMigrationCommit func(*sql.Tx) error) error {
	var userVersion int
	if err := s.db.QueryRow(`PRAGMA user_version`).Scan(&userVersion); err != nil {
		return fmt.Errorf("store: read user_version: %w", err)
	}
	if userVersion == SchemaVersion {
		return nil
	}
	if userVersion > SchemaVersion {
		return fmt.Errorf("store: unsupported database schema version %d (binary supports up to %d)", userVersion, SchemaVersion)
	}

	var artifactsTableCount int
	if err := s.db.QueryRow(`SELECT count(*) FROM sqlite_master WHERE type = 'table' AND name = 'artifacts'`).Scan(&artifactsTableCount); err != nil {
		return fmt.Errorf("store: inspect schema: %w", err)
	}
	if artifactsTableCount == 0 {
		return s.initFreshV2()
	}

	if userVersion < 2 {
		hasProjectID, err := s.tableHasColumn("artifacts", "project_id")
		if err != nil {
			return err
		}
		if hasProjectID {
			return fmt.Errorf("store: inconsistent schema state (artifacts has project_id but user_version=%d)", userVersion)
		}
		if err := s.migrateV1ToV2(beforeMigrationCommit); err != nil {
			return err
		}
		userVersion = 2
	}

	if userVersion == 2 {
		if err := s.migrateV2ToV3(); err != nil {
			return err
		}
		userVersion = 3
	}
	if userVersion == 3 {
		if err := s.migrateV3ToV4(); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) tableHasColumn(table, column string) (bool, error) {
	rows, err := s.db.Query(`PRAGMA table_info(` + table + `)`)
	if err != nil {
		return false, fmt.Errorf("store: inspect table %s: %w", table, err)
	}
	defer rows.Close()
	for rows.Next() {
		var cid int
		var name, colType string
		var notNull, pk int
		var dflt sql.NullString
		if err := rows.Scan(&cid, &name, &colType, &notNull, &dflt, &pk); err != nil {
			return false, err
		}
		if name == column {
			return true, nil
		}
	}
	return false, rows.Err()
}

func (s *Store) initFreshV2() error {
	tx, err := s.db.Begin()
	if err != nil {
		return fmt.Errorf("store: begin fresh schema tx: %w", err)
	}
	defer func() {
		if tx != nil {
			_ = tx.Rollback()
		}
	}()
	if _, err := tx.Exec(schemaV2DDL); err != nil {
		return fmt.Errorf("store: create v2 schema: %w", err)
	}
	if _, err := tx.Exec(schemaV3SharesDDL); err != nil {
		return fmt.Errorf("store: create v3 shares schema: %w", err)
	}
	if _, err := tx.Exec(schemaV4ShareKindDDL); err != nil {
		return fmt.Errorf("store: create v4 share kind schema: %w", err)
	}
	now := formatTime(time.Now().UTC())
	if _, err := tx.Exec(
		`INSERT INTO projects (id, slug, name, description, design_system_id, created_by, created_at, updated_at)
		 VALUES (?, ?, ?, '', NULL, 'system', ?, ?)`,
		uuid.NewString(), DefaultProjectSlug, "Default", now, now,
	); err != nil {
		return fmt.Errorf("store: insert default project: %w", err)
	}
	if _, err := tx.Exec(fmt.Sprintf(`PRAGMA user_version = %d`, SchemaVersion)); err != nil {
		return fmt.Errorf("store: set user_version: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("store: commit fresh schema: %w", err)
	}
	tx = nil
	return nil
}

func (s *Store) migrateV2ToV3() error {
	tx, err := s.db.Begin()
	if err != nil {
		return fmt.Errorf("store: begin v2->v3 migration tx: %w", err)
	}
	defer func() {
		if tx != nil {
			_ = tx.Rollback()
		}
	}()
	if _, err := tx.Exec(schemaV3SharesDDL); err != nil {
		return fmt.Errorf("store: migrate v2->v3 create shares table: %w", err)
	}
	fkRows, err := tx.Query(`PRAGMA foreign_key_check`)
	if err != nil {
		return fmt.Errorf("store: migrate v2->v3 foreign_key_check: %w", err)
	}
	if fkRows.Next() {
		var tbl, parent string
		var rowid, fkid any
		_ = fkRows.Scan(&tbl, &rowid, &parent, &fkid)
		_ = fkRows.Close()
		return fmt.Errorf("store: migrate v2->v3 foreign key violation in table %q referencing %q", tbl, parent)
	}
	if err := fkRows.Err(); err != nil {
		_ = fkRows.Close()
		return fmt.Errorf("store: migrate v2->v3 foreign_key_check: %w", err)
	}
	if err := fkRows.Close(); err != nil {
		return fmt.Errorf("store: migrate v2->v3 close foreign_key_check: %w", err)
	}
	if _, err := tx.Exec(`PRAGMA user_version = 3`); err != nil {
		return fmt.Errorf("store: migrate v2->v3 set user_version: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("store: migrate v2->v3 commit: %w", err)
	}
	tx = nil
	return nil
}

func (s *Store) migrateV3ToV4() error {
	tx, err := s.db.Begin()
	if err != nil {
		return fmt.Errorf("store: begin v3->v4 migration tx: %w", err)
	}
	defer func() {
		if tx != nil {
			_ = tx.Rollback()
		}
	}()
	if _, err := tx.Exec(schemaV4ShareKindDDL); err != nil {
		return fmt.Errorf("store: migrate v3->v4 add share kind column: %w", err)
	}
	fkRows, err := tx.Query(`PRAGMA foreign_key_check`)
	if err != nil {
		return fmt.Errorf("store: migrate v3->v4 foreign_key_check: %w", err)
	}
	if fkRows.Next() {
		var tbl, parent string
		var rowid, fkid any
		_ = fkRows.Scan(&tbl, &rowid, &parent, &fkid)
		_ = fkRows.Close()
		return fmt.Errorf("store: migrate v3->v4 foreign key violation in table %q referencing %q", tbl, parent)
	}
	if err := fkRows.Err(); err != nil {
		_ = fkRows.Close()
		return fmt.Errorf("store: migrate v3->v4 foreign_key_check: %w", err)
	}
	if err := fkRows.Close(); err != nil {
		return fmt.Errorf("store: migrate v3->v4 close foreign_key_check: %w", err)
	}
	if _, err := tx.Exec(`PRAGMA user_version = 4`); err != nil {
		return fmt.Errorf("store: migrate v3->v4 set user_version: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("store: migrate v3->v4 commit: %w", err)
	}
	tx = nil
	return nil
}

type legacyArtifactRow struct {
	ID             string
	Type           string
	Title          string
	RootDir        string
	DesignSystemID string
	SessionID      string
	AgentName      string
	CreatedAt      string
	UpdatedAt      string
}

type legacyCommentRow struct {
	ID         string
	ArtifactID string
	ParentID   sql.NullString
	Author     string
	Body       string
	Status     string
	AnchorJSON sql.NullString
	CreatedAt  string
	UpdatedAt  string
}

type migratedFile struct {
	Path       string
	BlobSHA256 string
	Size       int64
}

type migrationCandidate struct {
	relPath  string
	diskPath string
}

type quarantineCandidate struct {
	relPath       string
	diskPath      string
	reason        string
	quarantinedTo string
}

type postCommitCleanup struct {
	artifactID string
	rootDir    string
	items      []quarantineCandidate
}

var v1TempFilePrefixes = []string{
	".studio-write-",
	".studio-mcp-",
	".studio-tmp-",
	".studio-stage-",
	".studio-frame-",
}

func isV1TempFile(relSlash string) bool {
	base := path.Base(relSlash)
	for _, prefix := range v1TempFilePrefixes {
		if strings.HasPrefix(base, prefix) {
			return true
		}
	}
	return false
}

func classifyMigratedPath(relSlash string) string {
	if isV1TempFile(relSlash) {
		return "v1 temporary file"
	}
	if err := ValidatePath(relSlash); err != nil {
		var unsafe *UnsafePathError
		if errors.As(err, &unsafe) && unsafe.Reason != "" {
			return unsafe.Reason
		}
		return err.Error()
	}
	return ""
}

func filterMigratedCandidateItems(candidates []migrationCandidate) (kept []migrationCandidate, dropped []quarantineCandidate) {
	sorted := make([]migrationCandidate, len(candidates))
	copy(sorted, candidates)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].relPath < sorted[j].relPath })

	type dirOwner struct {
		rawPrefix string
		fullPath  string
	}
	keptFiles := make(map[string]string, len(sorted))
	keptDirs := make(map[string]dirOwner)

	for _, c := range sorted {
		key := PathCollisionKey(c.relPath)
		if existing, exists := keptFiles[key]; exists {
			dropped = append(dropped, quarantineCandidate{
				relPath:  c.relPath,
				diskPath: c.diskPath,
				reason:   fmt.Sprintf("collides with %s", existing),
			})
			continue
		}
		if owner, isDir := keptDirs[key]; isDir {
			dropped = append(dropped, quarantineCandidate{
				relPath:  c.relPath,
				diskPath: c.diskPath,
				reason:   fmt.Sprintf("collides with %s", owner.fullPath),
			})
			continue
		}

		var ancestorConflict string
		type prefixEntry struct {
			rawPrefix  string
			foldPrefix string
		}
		var prefixes []prefixEntry
		for idx := strings.IndexByte(c.relPath, '/'); idx >= 0; {
			rawPrefix := c.relPath[:idx]
			foldPrefix := PathCollisionKey(rawPrefix)
			if existing, isFile := keptFiles[foldPrefix]; isFile {
				ancestorConflict = existing
				break
			}
			if owner, exists := keptDirs[foldPrefix]; exists && owner.rawPrefix != rawPrefix {
				ancestorConflict = owner.fullPath
				break
			}
			prefixes = append(prefixes, prefixEntry{rawPrefix: rawPrefix, foldPrefix: foldPrefix})
			next := strings.IndexByte(c.relPath[idx+1:], '/')
			if next < 0 {
				break
			}
			idx += 1 + next
		}
		if ancestorConflict != "" {
			dropped = append(dropped, quarantineCandidate{
				relPath:  c.relPath,
				diskPath: c.diskPath,
				reason:   fmt.Sprintf("collides with %s", ancestorConflict),
			})
			continue
		}

		keptFiles[key] = c.relPath
		for _, pe := range prefixes {
			if _, exists := keptDirs[pe.foldPrefix]; !exists {
				keptDirs[pe.foldPrefix] = dirOwner{rawPrefix: pe.rawPrefix, fullPath: c.relPath}
			}
		}
		kept = append(kept, c)
	}
	return kept, dropped
}

func partitionAndQuarantineCandidates(
	homeDir string,
	artifactID string,
	regularFiles []migrationCandidate,
) (kept []migrationCandidate, quarantined []quarantineCandidate, errs []MigrationError, err error) {
	validCandidates := make([]migrationCandidate, 0, len(regularFiles))
	var toQuarantine []quarantineCandidate
	for _, c := range regularFiles {
		if reason := classifyMigratedPath(c.relPath); reason != "" {
			toQuarantine = append(toQuarantine, quarantineCandidate{
				relPath:  c.relPath,
				diskPath: c.diskPath,
				reason:   reason,
			})
			continue
		}
		validCandidates = append(validCandidates, c)
	}

	kept, dropped := filterMigratedCandidateItems(validCandidates)
	toQuarantine = append(toQuarantine, dropped...)
	if len(toQuarantine) == 0 {
		return kept, nil, nil, nil
	}

	sort.Slice(toQuarantine, func(i, j int) bool { return toQuarantine[i].relPath < toQuarantine[j].relPath })
	errs = make([]MigrationError, 0, len(toQuarantine))
	for i := range toQuarantine {
		dest, qErr := quarantineFile(homeDir, artifactID, toQuarantine[i].relPath, toQuarantine[i].diskPath)
		if qErr != nil {
			return nil, nil, nil, qErr
		}
		toQuarantine[i].quarantinedTo = dest
		errs = append(errs, MigrationError{
			ArtifactID:    artifactID,
			Path:          toQuarantine[i].relPath,
			Reason:        toQuarantine[i].reason,
			QuarantinedTo: dest,
		})
	}
	return kept, toQuarantine, errs, nil
}

func quarantineFile(homeDir, artifactID, relSlash, diskPath string) (string, error) {
	if relSlash == "" {
		return "", fmt.Errorf("store: quarantine empty path for artifact %s", artifactID)
	}
	absHome := homeDir
	if !filepath.IsAbs(absHome) {
		var err error
		absHome, err = filepath.Abs(homeDir)
		if err != nil {
			return "", fmt.Errorf("store: resolve quarantine home %q: %w", homeDir, err)
		}
	}
	baseDir := filepath.Join(absHome, "migrations", "v2-quarantine", artifactID)
	dest := filepath.Join(baseDir, filepath.FromSlash(relSlash))
	relCheck, err := filepath.Rel(baseDir, dest)
	if err != nil || relCheck == "." || relCheck == ".." || strings.HasPrefix(relCheck, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("store: quarantine path %q escapes quarantine directory", relSlash)
	}
	if err := copyFileAtomic(diskPath, dest); err != nil {
		return "", fmt.Errorf("store: quarantine %s/%s: %w", artifactID, relSlash, err)
	}
	return dest, nil
}

func copyFileAtomic(srcPath, destPath string) error {
	src, err := os.Open(srcPath)
	if err != nil {
		return err
	}
	defer src.Close()

	destDir := filepath.Dir(destPath)
	if err := os.MkdirAll(destDir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(destDir, ".studio-quarantine-*")
	if err != nil {
		return err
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
	if err := tmp.Chmod(0o644); err != nil {
		return err
	}
	if _, err := io.Copy(tmp, src); err != nil {
		return err
	}
	if err := tmp.Sync(); err != nil {
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	closed = true
	if err := os.Rename(tmpPath, destPath); err != nil {
		return err
	}
	committed = true
	return nil
}

func pruneEmptyParents(root, dir string) {
	cleanRoot := filepath.Clean(root)
	cur := filepath.Clean(dir)
	for cur != cleanRoot && strings.HasPrefix(cur, cleanRoot+string(filepath.Separator)) {
		if err := os.Remove(cur); err != nil {
			return
		}
		cur = filepath.Dir(cur)
	}
}

func (s *Store) migrateV1ToV2(beforeCommit func(*sql.Tx) error) (retErr error) {
	// 1. Pre-migration full backup via VACUUM INTO (must run outside any tx).
	backupsDir := filepath.Join(s.homeDir, "backups")
	if err := os.MkdirAll(backupsDir, 0o755); err != nil {
		return fmt.Errorf("store: migrate create backups dir: %w", err)
	}
	backupName := fmt.Sprintf("studio-v1-%s.db", time.Now().UTC().Format("20060102-150405.000000000"))
	backupPath := filepath.Join(backupsDir, backupName)
	escapedBackup := strings.ReplaceAll(backupPath, "'", "''")
	if _, err := s.db.Exec(fmt.Sprintf(`VACUUM INTO '%s'`, escapedBackup)); err != nil {
		return fmt.Errorf("store: migrate backup database: %w", err)
	}

	blobs, err := blobstore.New(s.homeDir)
	if err != nil {
		return fmt.Errorf("store: migrate open blobstore: %w", err)
	}

	// 2. Follow SQLite's create-copy-drop-rename procedure with foreign_keys OFF
	// during the swap and PRAGMA foreign_key_check before COMMIT.
	if _, err := s.db.Exec(`PRAGMA foreign_keys = OFF`); err != nil {
		return fmt.Errorf("store: migrate disable foreign_keys: %w", err)
	}
	defer func() {
		if _, err := s.db.Exec(`PRAGMA foreign_keys = ON`); err != nil && retErr == nil {
			retErr = fmt.Errorf("store: migrate re-enable foreign_keys: %w", err)
		}
	}()

	tx, err := s.db.Begin()
	if err != nil {
		return fmt.Errorf("store: migrate begin tx: %w", err)
	}
	defer func() {
		if tx != nil {
			_ = tx.Rollback()
		}
	}()

	legacyArtifacts, err := loadLegacyArtifacts(tx)
	if err != nil {
		return err
	}
	legacyComments, err := loadLegacyComments(tx)
	if err != nil {
		return err
	}

	legacySet := make(map[string]bool, len(legacyArtifacts))
	for _, a := range legacyArtifacts {
		legacySet[a.ID] = true
	}

	report := MigrationReport{
		Artifacts:       len(legacyArtifacts),
		SkippedSymlinks: make([]string, 0),
		MissingRoots:    make([]string, 0),
		Errors:          make([]MigrationError, 0),
	}
	migratedFiles := make(map[string][]migratedFile, len(legacyArtifacts))
	zeroCopy := make(map[string]bool, len(legacyArtifacts))
	var needsCleanup []postCommitCleanup
	var needsMaterialize []string

	for _, a := range legacyArtifacts {
		expectedWorkDir := s.ArtifactWorkDir(a.ID)
		info, statErr := os.Stat(a.RootDir)
		if os.IsNotExist(statErr) || (statErr == nil && !info.IsDir()) {
			report.MissingRoots = append(report.MissingRoots, a.ID)
			migratedFiles[a.ID] = nil
			needsMaterialize = append(needsMaterialize, a.ID)
			continue
		}
		if statErr != nil {
			return fmt.Errorf("store: migrate stat artifact %s root %q: %w", a.ID, a.RootDir, statErr)
		}

		var regularFiles []migrationCandidate
		walkErr := filepath.WalkDir(a.RootDir, func(current string, entry fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if current == a.RootDir {
				return nil
			}
			rel, err := filepath.Rel(a.RootDir, current)
			if err != nil {
				return err
			}
			relSlash := filepath.ToSlash(rel)
			if entry.Type()&os.ModeSymlink != 0 {
				report.SkippedSymlinks = append(report.SkippedSymlinks, fmt.Sprintf("%s:%s", a.ID, relSlash))
				return nil
			}
			if entry.IsDir() {
				return nil
			}
			if !entry.Type().IsRegular() {
				report.Errors = append(report.Errors, MigrationError{
					ArtifactID: a.ID,
					Path:       relSlash,
					Reason:     "skipped non-regular file",
				})
				return nil
			}
			regularFiles = append(regularFiles, migrationCandidate{relPath: relSlash, diskPath: current})
			return nil
		})
		if walkErr != nil {
			return fmt.Errorf("store: migrate walk artifact %s: %w", a.ID, walkErr)
		}

		keptCandidates, quarantinedItems, quarantineErrs, qErr := partitionAndQuarantineCandidates(s.homeDir, a.ID, regularFiles)
		if qErr != nil {
			return qErr
		}
		report.Errors = append(report.Errors, quarantineErrs...)

		files := make([]migratedFile, 0, len(keptCandidates))
		for _, c := range keptCandidates {
			f, err := os.Open(c.diskPath)
			if err != nil {
				return fmt.Errorf("open %s: %w", c.diskPath, err)
			}
			sha, size, putErr := blobs.Put(f)
			closeErr := f.Close()
			if putErr != nil {
				return fmt.Errorf("store blob for %s: %w", c.diskPath, putErr)
			}
			if closeErr != nil {
				return fmt.Errorf("close %s: %w", c.diskPath, closeErr)
			}
			files = append(files, migratedFile{Path: c.relPath, BlobSHA256: sha, Size: size})
			report.Files++
			report.Bytes += size
		}
		migratedFiles[a.ID] = files

		if sameCanonicalPath(a.RootDir, expectedWorkDir) {
			if len(quarantinedItems) == 0 {
				zeroCopy[a.ID] = true
			} else {
				needsCleanup = append(needsCleanup, postCommitCleanup{
					artifactID: a.ID,
					rootDir:    a.RootDir,
					items:      quarantinedItems,
				})
			}
		} else {
			needsMaterialize = append(needsMaterialize, a.ID)
		}
	}

	nowStr := formatTime(time.Now().UTC())
	defaultProjectID := uuid.NewString()

	const newCoreTables = `
CREATE TABLE projects (
  id TEXT PRIMARY KEY,
  slug TEXT NOT NULL UNIQUE,
  name TEXT NOT NULL,
  description TEXT NOT NULL DEFAULT '',
  design_system_id TEXT REFERENCES artifacts(id) ON DELETE SET NULL,
  created_by TEXT NOT NULL,
  created_at TEXT NOT NULL,
  updated_at TEXT NOT NULL
);
CREATE TABLE blobs (
  sha256 TEXT PRIMARY KEY,
  size INTEGER NOT NULL,
  created_at TEXT NOT NULL
);
CREATE TABLE tokens (
  id TEXT PRIMARY KEY,
  name TEXT NOT NULL,
  role TEXT NOT NULL CHECK (role IN ('admin','agent')),
  secret_sha256 TEXT NOT NULL UNIQUE,
  created_at TEXT NOT NULL,
  last_used_at TEXT,
  revoked_at TEXT
);
CREATE UNIQUE INDEX idx_tokens_active_name ON tokens(name) WHERE revoked_at IS NULL;
CREATE TABLE sessions (
  id_sha256 TEXT PRIMARY KEY,
  token_name TEXT NOT NULL,
  created_at TEXT NOT NULL,
  expires_at TEXT NOT NULL,
  last_seen_at TEXT NOT NULL
);
CREATE TABLE login_codes (
  code_sha256 TEXT PRIMARY KEY,
  token_name TEXT NOT NULL,
  next_path TEXT NOT NULL,
  expires_at TEXT NOT NULL,
  used_at TEXT
);
CREATE TABLE activity (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  ts TEXT NOT NULL,
  actor TEXT NOT NULL,
  token_name TEXT NOT NULL,
  agent_label TEXT NOT NULL DEFAULT '',
  project_id TEXT,
  artifact_id TEXT,
  action TEXT NOT NULL,
  version_number INTEGER
);
CREATE TABLE artifacts_new (
  id TEXT PRIMARY KEY,
  project_id TEXT NOT NULL REFERENCES projects(id),
  type TEXT NOT NULL,
  title TEXT NOT NULL,
  current_version INTEGER NOT NULL,
  materialized_version INTEGER NOT NULL DEFAULT 0,
  design_system_id TEXT,
  design_system_version INTEGER,
  created_by TEXT NOT NULL,
  created_at TEXT NOT NULL,
  updated_at TEXT NOT NULL,
  deleted_at TEXT
);
`
	if _, err := tx.Exec(newCoreTables); err != nil {
		return fmt.Errorf("store: migrate create new tables: %w", err)
	}
	if _, err := tx.Exec(
		`INSERT INTO projects (id, slug, name, description, design_system_id, created_by, created_at, updated_at)
		 VALUES (?, ?, ?, '', NULL, 'system', ?, ?)`,
		defaultProjectID, DefaultProjectSlug, "Default", nowStr, nowStr,
	); err != nil {
		return fmt.Errorf("store: migrate insert default project: %w", err)
	}

	for _, a := range legacyArtifacts {
		matVer := 0
		if zeroCopy[a.ID] {
			matVer = 1
		}
		var dsVer any
		if a.DesignSystemID != "" && legacySet[a.DesignSystemID] {
			dsVer = 1
		}
		if _, err := tx.Exec(
			`INSERT INTO artifacts_new
			 (id, project_id, type, title, current_version, materialized_version, design_system_id, design_system_version, created_by, created_at, updated_at, deleted_at)
			 VALUES (?, ?, ?, ?, 1, ?, ?, ?, 'system', ?, ?, NULL)`,
			a.ID, defaultProjectID, a.Type, a.Title, matVer,
			nullableString(a.DesignSystemID), dsVer, a.CreatedAt, a.UpdatedAt,
		); err != nil {
			return fmt.Errorf("store: migrate insert artifact %s: %w", a.ID, err)
		}
	}

	// Drop legacy tables, swap artifacts_new -> artifacts, then create-copy-rename comments_new -> comments.
	if _, err := tx.Exec(`DROP TABLE IF EXISTS comments`); err != nil {
		return fmt.Errorf("store: migrate drop legacy comments: %w", err)
	}
	if _, err := tx.Exec(`DROP TABLE artifacts`); err != nil {
		return fmt.Errorf("store: migrate drop legacy artifacts: %w", err)
	}
	if _, err := tx.Exec(`ALTER TABLE artifacts_new RENAME TO artifacts`); err != nil {
		return fmt.Errorf("store: migrate rename artifacts: %w", err)
	}
	if _, err := tx.Exec(`CREATE INDEX idx_artifacts_project ON artifacts(project_id, deleted_at, updated_at DESC)`); err != nil {
		return fmt.Errorf("store: migrate create artifacts index: %w", err)
	}

	const commentsAndVersionsDDL = `
CREATE TABLE comments_new (
  id TEXT PRIMARY KEY,
  artifact_id TEXT NOT NULL REFERENCES artifacts(id) ON DELETE CASCADE,
  version_number INTEGER NOT NULL,
  parent_id TEXT REFERENCES comments_new(id) ON DELETE CASCADE,
  actor TEXT NOT NULL,
  token_name TEXT NOT NULL,
  author TEXT NOT NULL,
  body TEXT NOT NULL,
  status TEXT NOT NULL DEFAULT 'open' CHECK (status IN ('open','resolved')),
  anchor_json TEXT,
  created_at TEXT NOT NULL,
  updated_at TEXT NOT NULL
);
CREATE TABLE versions (
  id TEXT PRIMARY KEY,
  artifact_id TEXT NOT NULL REFERENCES artifacts(id) ON DELETE CASCADE,
  number INTEGER NOT NULL,
  kind TEXT NOT NULL CHECK (kind IN ('create','publish','edit','rollback','file','dc_patch','data','csv_import','ds_generate','ds_install','taste','migrate')),
  message TEXT NOT NULL DEFAULT '',
  actor TEXT NOT NULL CHECK (actor IN ('agent','user','system')),
  token_name TEXT NOT NULL,
  agent_label TEXT NOT NULL DEFAULT '',
  mcp_session_id TEXT NOT NULL DEFAULT '',
  restored_from INTEGER,
  file_count INTEGER NOT NULL,
  total_bytes INTEGER NOT NULL,
  created_at TEXT NOT NULL,
  UNIQUE (artifact_id, number)
);
CREATE TABLE version_files (
  version_id TEXT NOT NULL REFERENCES versions(id) ON DELETE CASCADE,
  path TEXT NOT NULL,
  blob_sha256 TEXT NOT NULL REFERENCES blobs(sha256),
  size INTEGER NOT NULL,
  PRIMARY KEY (version_id, path)
);
`
	if _, err := tx.Exec(commentsAndVersionsDDL); err != nil {
		return fmt.Errorf("store: migrate create comments and versions tables: %w", err)
	}

	for _, c := range legacyComments {
		actor := "agent"
		if c.Author == "user" || c.Author == "You" {
			actor = "user"
		}
		status := c.Status
		if status != "open" && status != "resolved" {
			status = "open"
		}
		var parentID any
		if c.ParentID.Valid && c.ParentID.String != "" {
			parentID = c.ParentID.String
		}
		var anchor any
		if c.AnchorJSON.Valid && c.AnchorJSON.String != "" {
			anchor = c.AnchorJSON.String
		}
		if _, err := tx.Exec(
			`INSERT INTO comments_new
			 (id, artifact_id, version_number, parent_id, actor, token_name, author, body, status, anchor_json, created_at, updated_at)
			 VALUES (?, ?, 1, ?, ?, 'system', ?, ?, ?, ?, ?, ?)`,
			c.ID, c.ArtifactID, parentID, actor, c.Author, c.Body, status, anchor, c.CreatedAt, c.UpdatedAt,
		); err != nil {
			return fmt.Errorf("store: migrate insert comment %s: %w", c.ID, err)
		}
	}
	if _, err := tx.Exec(`ALTER TABLE comments_new RENAME TO comments`); err != nil {
		return fmt.Errorf("store: migrate rename comments: %w", err)
	}
	if _, err := tx.Exec(`CREATE INDEX idx_comments_artifact_created ON comments(artifact_id, created_at)`); err != nil {
		return fmt.Errorf("store: migrate create comments index: %w", err)
	}
	if _, err := tx.Exec(`CREATE INDEX idx_comments_parent ON comments(parent_id)`); err != nil {
		return fmt.Errorf("store: migrate create comments parent index: %w", err)
	}

	for _, a := range legacyArtifacts {
		files := migratedFiles[a.ID]
		var totalBytes int64
		for _, f := range files {
			if _, err := tx.Exec(`INSERT OR IGNORE INTO blobs (sha256, size, created_at) VALUES (?, ?, ?)`, f.BlobSHA256, f.Size, nowStr); err != nil {
				return fmt.Errorf("store: migrate insert blob %s: %w", f.BlobSHA256, err)
			}
			totalBytes += f.Size
		}
		versionID := uuid.NewString()
		if _, err := tx.Exec(
			`INSERT INTO versions
			 (id, artifact_id, number, kind, message, actor, token_name, agent_label, mcp_session_id, restored_from, file_count, total_bytes, created_at)
			 VALUES (?, ?, 1, 'migrate', 'Imported from Agent Studio v1', 'system', 'system', '', ?, NULL, ?, ?, ?)`,
			versionID, a.ID, a.SessionID, len(files), totalBytes, nowStr,
		); err != nil {
			return fmt.Errorf("store: migrate insert version for %s: %w", a.ID, err)
		}
		for _, f := range files {
			if _, err := tx.Exec(
				`INSERT INTO version_files (version_id, path, blob_sha256, size) VALUES (?, ?, ?, ?)`,
				versionID, f.Path, f.BlobSHA256, f.Size,
			); err != nil {
				return fmt.Errorf("store: migrate insert version_file %s/%s: %w", a.ID, f.Path, err)
			}
		}
		if _, err := tx.Exec(
			`INSERT INTO activity (ts, actor, token_name, agent_label, project_id, artifact_id, action, version_number)
			 VALUES (?, 'system', 'system', '', ?, ?, 'migrate', 1)`,
			nowStr, defaultProjectID, a.ID,
		); err != nil {
			return fmt.Errorf("store: migrate insert activity for %s: %w", a.ID, err)
		}
	}

	// Verify foreign key integrity across the migrated schema before committing.
	fkRows, err := tx.Query(`PRAGMA foreign_key_check`)
	if err != nil {
		return fmt.Errorf("store: migrate foreign_key_check: %w", err)
	}
	if fkRows.Next() {
		var tbl, parent string
		var rowid, fkid any
		_ = fkRows.Scan(&tbl, &rowid, &parent, &fkid)
		_ = fkRows.Close()
		return fmt.Errorf("store: migrate foreign key violation in table %q referencing %q", tbl, parent)
	}
	if err := fkRows.Err(); err != nil {
		_ = fkRows.Close()
		return fmt.Errorf("store: migrate foreign_key_check: %w", err)
	}
	if err := fkRows.Close(); err != nil {
		return fmt.Errorf("store: migrate close foreign_key_check: %w", err)
	}

	if beforeCommit != nil {
		if err := beforeCommit(tx); err != nil {
			return err
		}
	}

	if _, err := tx.Exec(`PRAGMA user_version = 2`); err != nil {
		return fmt.Errorf("store: migrate set user_version: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("store: migrate commit: %w", err)
	}
	tx = nil

	// 3. Post-commit work-tree cleanup and materialization. Failures here never
	// abort or skip the migration report: they are recorded in report.Errors and
	// leave the affected artifact at materialized_version = 0 for RepairAll.
	for _, plan := range needsCleanup {
		allRemoved := true
		for _, item := range plan.items {
			if err := os.Remove(item.diskPath); err != nil && !os.IsNotExist(err) {
				allRemoved = false
				report.Errors = append(report.Errors, MigrationError{
					ArtifactID: plan.artifactID,
					Path:       item.relPath,
					Reason:     fmt.Sprintf("remove quarantined original: %v", err),
				})
				continue
			}
			pruneEmptyParents(plan.rootDir, filepath.Dir(item.diskPath))
		}
		if allRemoved {
			if _, err := s.db.Exec(`UPDATE artifacts SET materialized_version = 1 WHERE id = ?`, plan.artifactID); err != nil {
				report.Errors = append(report.Errors, MigrationError{
					ArtifactID: plan.artifactID,
					Path:       "",
					Reason:     fmt.Sprintf("mark materialized_version=1: %v", err),
				})
			}
		}
	}

	for _, id := range needsMaterialize {
		workDir := s.ArtifactWorkDir(id)
		if err := materializeMigratedArtifact(workDir, blobs, migratedFiles[id]); err != nil {
			report.Errors = append(report.Errors, MigrationError{
				ArtifactID: id,
				Path:       "",
				Reason:     fmt.Sprintf("materialize artifact: %v", err),
			})
			continue
		}
		if _, err := s.db.Exec(`UPDATE artifacts SET materialized_version = 1 WHERE id = ?`, id); err != nil {
			report.Errors = append(report.Errors, MigrationError{
				ArtifactID: id,
				Path:       "",
				Reason:     fmt.Sprintf("mark materialized_version=1: %v", err),
			})
		}
	}

	// 4. Persist migration report atomically.
	migrationsDir := filepath.Join(s.homeDir, "migrations")
	if err := os.MkdirAll(migrationsDir, 0o755); err != nil {
		return fmt.Errorf("store: migrate create migrations dir: %w", err)
	}
	reportBytes, err := json.MarshalIndent(report, "", "  ")
	if err != nil {
		return fmt.Errorf("store: migrate marshal report: %w", err)
	}
	if err := atomicWriteTempFile(filepath.Join(migrationsDir, "v2-report.json"), append(reportBytes, '\n'), 0o644); err != nil {
		return fmt.Errorf("store: migrate write report: %w", err)
	}
	return nil
}

func loadLegacyArtifacts(tx *sql.Tx) ([]legacyArtifactRow, error) {
	rows, err := tx.Query(`SELECT id, type, title, root_dir, design_system_id, session_id, agent_name, created_at, updated_at FROM artifacts ORDER BY created_at ASC, id ASC`)
	if err != nil {
		return nil, fmt.Errorf("store: migrate read legacy artifacts: %w", err)
	}
	defer rows.Close()
	var out []legacyArtifactRow
	for rows.Next() {
		var row legacyArtifactRow
		if err := rows.Scan(&row.ID, &row.Type, &row.Title, &row.RootDir, &row.DesignSystemID, &row.SessionID, &row.AgentName, &row.CreatedAt, &row.UpdatedAt); err != nil {
			return nil, fmt.Errorf("store: migrate scan legacy artifact: %w", err)
		}
		out = append(out, row)
	}
	return out, rows.Err()
}

func loadLegacyComments(tx *sql.Tx) ([]legacyCommentRow, error) {
	var count int
	if err := tx.QueryRow(`SELECT count(*) FROM sqlite_master WHERE type = 'table' AND name = 'comments'`).Scan(&count); err != nil {
		return nil, fmt.Errorf("store: migrate inspect comments table: %w", err)
	}
	if count == 0 {
		return nil, nil
	}
	rows, err := tx.Query(`SELECT id, artifact_id, parent_id, author, body, status, anchor_json, created_at, updated_at FROM comments ORDER BY created_at ASC, id ASC`)
	if err != nil {
		return nil, fmt.Errorf("store: migrate read legacy comments: %w", err)
	}
	defer rows.Close()
	var out []legacyCommentRow
	for rows.Next() {
		var row legacyCommentRow
		if err := rows.Scan(&row.ID, &row.ArtifactID, &row.ParentID, &row.Author, &row.Body, &row.Status, &row.AnchorJSON, &row.CreatedAt, &row.UpdatedAt); err != nil {
			return nil, fmt.Errorf("store: migrate scan legacy comment: %w", err)
		}
		out = append(out, row)
	}
	return out, rows.Err()
}

func materializeMigratedArtifact(workDir string, blobs *blobstore.Store, files []migratedFile) error {
	if err := os.MkdirAll(workDir, 0o755); err != nil {
		return err
	}
	for _, f := range files {
		data, err := blobs.ReadBytes(f.BlobSHA256)
		if err != nil {
			return fmt.Errorf("read blob %s for %s: %w", f.BlobSHA256, f.Path, err)
		}
		dest := filepath.Join(workDir, filepath.FromSlash(f.Path))
		if err := atomicWriteTempFile(dest, data, 0o644); err != nil {
			return fmt.Errorf("write %s: %w", f.Path, err)
		}
	}
	return nil
}

func atomicWriteTempFile(dest string, data []byte, mode os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(dest), ".studio-tmp-*")
	if err != nil {
		return err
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
	if err := tmp.Chmod(mode); err != nil {
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		return err
	}
	if err := tmp.Sync(); err != nil {
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	closed = true
	if err := os.Rename(tmpPath, dest); err != nil {
		return err
	}
	committed = true
	return nil
}

func sameCanonicalPath(a, b string) bool {
	a = strings.TrimSpace(a)
	b = strings.TrimSpace(b)
	if a == "" || b == "" {
		return false
	}
	return canonicalPath(a) == canonicalPath(b)
}

func canonicalPath(p string) string {
	abs, err := filepath.Abs(filepath.Clean(p))
	if err != nil {
		return filepath.Clean(p)
	}
	if resolved, err := filepath.EvalSymlinks(abs); err == nil {
		return filepath.Clean(resolved)
	}
	for parent := filepath.Dir(abs); ; parent = filepath.Dir(parent) {
		if resolved, err := filepath.EvalSymlinks(parent); err == nil {
			if rel, relErr := filepath.Rel(parent, abs); relErr == nil {
				return filepath.Clean(filepath.Join(resolved, rel))
			}
			return abs
		}
		if filepath.Dir(parent) == parent {
			return abs
		}
	}
}
