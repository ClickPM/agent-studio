// Package store provides the pure-Go SQLite v2 metadata store, automatic v1→v2
// migration, and pure structured-data / design-system computation helpers.
package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/artifact-studio/studio/internal/types"
	"github.com/google/uuid"
	"golang.org/x/text/cases"
	"golang.org/x/text/unicode/norm"
	_ "modernc.org/sqlite"
)

// SchemaVersion is the SQLite PRAGMA user_version for Platform v2+.
const SchemaVersion = 4

// DefaultProjectSlug is the slug of the built-in default project.
const DefaultProjectSlug = "default"

// MaxPathBytes and MaxPathDepth enforce the path limits in platform-v2 §5.3.
const (
	MaxPathBytes = 512
	MaxPathDepth = 16
)

// UnsafePathError reports a violation of the artifact path rules (§5.3).
type UnsafePathError struct {
	Path   string
	Reason string
}

func (e *UnsafePathError) Error() string {
	if e.Path == "" {
		return fmt.Sprintf("unsafe path: %s", e.Reason)
	}
	return fmt.Sprintf("unsafe path %q: %s", e.Path, e.Reason)
}

// ErrInvalidDataPath indicates a structurally safe path that violates a
// data-endpoint requirement (such as not ending in .json).
var ErrInvalidDataPath = errors.New("store: invalid data path")

// PathCollisionKey returns the canonical Unicode NFC + full case-folded key
// used to detect file and directory collisions across case- and
// normalization-insensitive filesystems (APFS, NTFS). Paths are always stored
// verbatim; this key is only used for collision detection.
func PathCollisionKey(p string) string {
	return cases.Fold().String(norm.NFC.String(p))
}

// ValidatePath checks the platform-v2 §5.3 path rules without normalizing.
func ValidatePath(p string) error {
	if p == "" {
		return &UnsafePathError{Path: p, Reason: "path is empty"}
	}
	if !utf8.ValidString(p) {
		return &UnsafePathError{Path: p, Reason: "path is not valid UTF-8"}
	}
	if len(p) > MaxPathBytes {
		return &UnsafePathError{Path: p, Reason: fmt.Sprintf("path exceeds %d bytes", MaxPathBytes)}
	}
	if strings.HasPrefix(p, "/") || filepath.IsAbs(p) {
		return &UnsafePathError{Path: p, Reason: "absolute paths are not allowed"}
	}
	if strings.HasSuffix(p, "/") {
		return &UnsafePathError{Path: p, Reason: "trailing slash is not allowed"}
	}
	if strings.ContainsRune(p, '\\') {
		return &UnsafePathError{Path: p, Reason: "backslash is not allowed"}
	}
	if strings.ContainsRune(p, ':') {
		return &UnsafePathError{Path: p, Reason: "colon is not allowed"}
	}
	for _, r := range p {
		if r == 0 || r < 0x20 || r == 0x7f || unicode.IsControl(r) {
			return &UnsafePathError{Path: p, Reason: "control characters are not allowed"}
		}
	}
	segments := strings.Split(p, "/")
	if len(segments) > MaxPathDepth {
		return &UnsafePathError{Path: p, Reason: fmt.Sprintf("path depth %d exceeds %d", len(segments), MaxPathDepth)}
	}
	for _, seg := range segments {
		if seg == "" {
			return &UnsafePathError{Path: p, Reason: "empty path segment"}
		}
		if seg == "." || seg == ".." {
			return &UnsafePathError{Path: p, Reason: "dot segments are not allowed"}
		}
	}
	if strings.HasPrefix(PathCollisionKey(p), ".studio") {
		return &UnsafePathError{Path: p, Reason: "paths starting with .studio are reserved"}
	}
	return nil
}

// VersionRow is a database row from the versions table.
type VersionRow struct {
	ID           string
	ArtifactID   string
	Number       int
	Kind         string
	Message      string
	Actor        string
	TokenName    string
	AgentLabel   string
	MCPSessionID string
	RestoredFrom *int
	FileCount    int
	TotalBytes   int64
	CreatedAt    time.Time
}

// VersionFileRow is a database row from the version_files table.
type VersionFileRow struct {
	VersionID  string
	Path       string
	BlobSHA256 string
	Size       int64
}

// Store owns a studio.db connection. It is safe for concurrent use.
type Store struct {
	mu      sync.RWMutex
	db      *sql.DB
	homeDir string
	closed  bool
}

// New opens (or creates) <homeDir>/studio.db with WAL and foreign keys enabled,
// initializing schema v2 on fresh homes or migrating legacy v1 homes.
func New(homeDir string) (*Store, error) {
	return openWithHooks(homeDir, nil)
}

// Open is an alias for New.
func Open(homeDir string) (*Store, error) { return New(homeDir) }

func openWithHooks(homeDir string, beforeMigrationCommit func(*sql.Tx) error) (*Store, error) {
	if strings.TrimSpace(homeDir) == "" {
		return nil, errors.New("store: home directory is empty")
	}
	if err := os.MkdirAll(homeDir, 0o755); err != nil {
		return nil, fmt.Errorf("store: create home directory: %w", err)
	}
	absolute, err := filepath.Abs(homeDir)
	if err != nil {
		return nil, fmt.Errorf("store: resolve home directory: %w", err)
	}
	db, err := sql.Open("sqlite", filepath.Join(absolute, "studio.db"))
	if err != nil {
		return nil, fmt.Errorf("store: open SQLite: %w", err)
	}
	// SQLite has one writer. A single connection also guarantees connection-
	// scoped PRAGMAs (foreign_keys, busy_timeout) apply to every operation.
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	db.SetConnMaxLifetime(0)
	for _, pragma := range []string{
		"PRAGMA journal_mode=WAL",
		"PRAGMA synchronous=NORMAL",
		"PRAGMA foreign_keys=ON",
		"PRAGMA busy_timeout=5000",
	} {
		if _, err := db.Exec(pragma); err != nil {
			_ = db.Close()
			return nil, fmt.Errorf("store: %s: %w", pragma, err)
		}
	}
	s := &Store{db: db, homeDir: absolute}
	if err := s.initOrMigrate(beforeMigrationCommit); err != nil {
		_ = db.Close()
		return nil, err
	}
	return s, nil
}

// HomeDir returns the absolute directory containing studio.db.
func (s *Store) HomeDir() string { return s.homeDir }

// ArtifactWorkDir returns the canonical materialized work tree directory for id.
func (s *Store) ArtifactWorkDir(id string) string {
	return filepath.Join(s.homeDir, "artifacts", id)
}

// Close releases SQLite resources. Repeated calls are harmless.
func (s *Store) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil
	}
	s.closed = true
	return s.db.Close()
}

// WithTx executes fn inside a single SQLite transaction, rolling back on error.
func (s *Store) WithTx(ctx context.Context, fn func(tx *sql.Tx) error) error {
	if ctx == nil {
		ctx = context.Background()
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("store: begin tx: %w", err)
	}
	defer func() {
		if tx != nil {
			_ = tx.Rollback()
		}
	}()
	if err := fn(tx); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("store: commit tx: %w", err)
	}
	tx = nil
	return nil
}

// EnsureBlob inserts a blob metadata row if not already present.
func (s *Store) EnsureBlob(ctx context.Context, sha256 string, size int64, createdAt time.Time) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if _, err := s.db.ExecContext(ctx, `INSERT OR IGNORE INTO blobs (sha256, size, created_at) VALUES (?, ?, ?)`,
		sha256, size, formatTime(createdAt)); err != nil {
		return fmt.Errorf("store: ensure blob %s: %w", sha256, err)
	}
	return nil
}

// EnsureBlobTx inserts a blob metadata row if not already present.
func (s *Store) EnsureBlobTx(ctx context.Context, tx *sql.Tx, sha256 string, size int64, createdAt time.Time) error {
	if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO blobs (sha256, size, created_at) VALUES (?, ?, ?)`,
		sha256, size, formatTime(createdAt)); err != nil {
		return fmt.Errorf("store: ensure blob %s: %w", sha256, err)
	}
	return nil
}

// DefaultProject returns the built-in default project (slug='default').
func (s *Store) DefaultProject(ctx context.Context) (*types.Project, error) {
	return s.GetProject(ctx, DefaultProjectSlug)
}

// GetProject retrieves a project by ID or slug, including its live artifact count.
func (s *Store) GetProject(ctx context.Context, idOrSlug string) (*types.Project, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	row := s.db.QueryRowContext(ctx,
		`SELECT p.id, p.slug, p.name, p.description, p.design_system_id,
		        (SELECT COUNT(*) FROM artifacts a WHERE a.project_id = p.id AND a.deleted_at IS NULL) AS artifact_count,
		        p.created_by, p.created_at, p.updated_at
		 FROM projects p WHERE p.id = ? OR p.slug = ?`, idOrSlug, idOrSlug)
	project, err := scanProject(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("store: project %q: %w", idOrSlug, os.ErrNotExist)
	}
	return project, err
}

// Get retrieves one live (non-deleted) artifact by ID.
func (s *Store) Get(id string) (*types.Artifact, error) {
	return s.GetContext(context.Background(), id)
}

// GetContext retrieves one live (non-deleted) artifact by ID.
func (s *Store) GetContext(ctx context.Context, id string) (*types.Artifact, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	artifact, err := s.scanArtifact(s.db.QueryRowContext(ctx,
		`SELECT id, project_id, type, title, current_version, materialized_version,
		        design_system_id, design_system_version, created_by, created_at, updated_at, deleted_at
		 FROM artifacts WHERE id = ? AND deleted_at IS NULL`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("store: artifact %q: %w", id, os.ErrNotExist)
	}
	return artifact, err
}

// GetTx retrieves one live (non-deleted) artifact inside an active transaction.
func (s *Store) GetTx(ctx context.Context, tx *sql.Tx, id string) (*types.Artifact, error) {
	artifact, err := s.scanArtifact(tx.QueryRowContext(ctx,
		`SELECT id, project_id, type, title, current_version, materialized_version,
		        design_system_id, design_system_version, created_by, created_at, updated_at, deleted_at
		 FROM artifacts WHERE id = ? AND deleted_at IS NULL`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("store: artifact %q: %w", id, os.ErrNotExist)
	}
	return artifact, err
}

// GetIncludingDeleted retrieves an artifact by ID regardless of soft-delete state.
func (s *Store) GetIncludingDeleted(ctx context.Context, id string) (*types.Artifact, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	artifact, err := s.scanArtifact(s.db.QueryRowContext(ctx,
		`SELECT id, project_id, type, title, current_version, materialized_version,
		        design_system_id, design_system_version, created_by, created_at, updated_at, deleted_at
		 FROM artifacts WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("store: artifact %q: %w", id, os.ErrNotExist)
	}
	return artifact, err
}

// ListFilter narrows List results. Zero values mean no constraint.
type ListFilter struct {
	ProjectID       string
	Type            *types.ArtifactTypeID
	DesignSystemID  string
	Query           string
	IncludeDeleted  bool
	Limit           int
	Offset          int
	CursorUpdatedAt string
	CursorID        string
}

// List returns artifacts newest-updated first. With no filter it returns all live artifacts.
func (s *Store) List(filters ...ListFilter) ([]*types.Artifact, error) {
	var filter ListFilter
	if len(filters) > 1 {
		return nil, errors.New("store: at most one list filter is allowed")
	}
	if len(filters) == 1 {
		filter = filters[0]
	}
	query := `SELECT id, project_id, type, title, current_version, materialized_version,
	                 design_system_id, design_system_version, created_by, created_at, updated_at, deleted_at
	          FROM artifacts`
	var where []string
	var args []any
	if !filter.IncludeDeleted {
		where = append(where, "deleted_at IS NULL")
	}
	if filter.ProjectID != "" {
		where = append(where, "project_id = ?")
		args = append(args, filter.ProjectID)
	}
	if filter.Type != nil {
		where = append(where, "type = ?")
		args = append(args, string(*filter.Type))
	}
	if filter.DesignSystemID != "" {
		where = append(where, "design_system_id = ?")
		args = append(args, filter.DesignSystemID)
	}
	if filter.Query != "" {
		where = append(where, `title LIKE ? ESCAPE '\'`)
		escaped := strings.ReplaceAll(filter.Query, `\`, `\\`)
		escaped = strings.ReplaceAll(escaped, "%", `\%`)
		escaped = strings.ReplaceAll(escaped, "_", `\_`)
		args = append(args, "%"+escaped+"%")
	}
	if filter.CursorUpdatedAt != "" && filter.CursorID != "" {
		where = append(where, `(updated_at < ? OR (updated_at = ? AND id > ?))`)
		args = append(args, filter.CursorUpdatedAt, filter.CursorUpdatedAt, filter.CursorID)
	}
	if len(where) > 0 {
		query += " WHERE " + strings.Join(where, " AND ")
	}
	query += " ORDER BY updated_at DESC, id ASC"
	if filter.Limit > 0 {
		query += " LIMIT ?"
		args = append(args, filter.Limit)
	}
	if filter.Offset > 0 {
		if filter.Limit <= 0 {
			query += " LIMIT -1"
		}
		query += " OFFSET ?"
		args = append(args, filter.Offset)
	}
	rows, err := s.db.Query(query, args...)
	if err != nil {
		return nil, fmt.Errorf("store: list artifacts: %w", err)
	}
	defer rows.Close()
	var artifacts []*types.Artifact
	for rows.Next() {
		artifact, err := s.scanArtifact(rows)
		if err != nil {
			return nil, err
		}
		artifacts = append(artifacts, artifact)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: list artifacts: %w", err)
	}
	return artifacts, nil
}

// ListLiveArtifacts returns every non-deleted artifact.
func (s *Store) ListLiveArtifacts(ctx context.Context) ([]*types.Artifact, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, project_id, type, title, current_version, materialized_version,
		        design_system_id, design_system_version, created_by, created_at, updated_at, deleted_at
		 FROM artifacts WHERE deleted_at IS NULL ORDER BY id ASC`)
	if err != nil {
		return nil, fmt.Errorf("store: list live artifacts: %w", err)
	}
	defer rows.Close()
	var artifacts []*types.Artifact
	for rows.Next() {
		artifact, err := s.scanArtifact(rows)
		if err != nil {
			return nil, err
		}
		artifacts = append(artifacts, artifact)
	}
	return artifacts, rows.Err()
}

// UpdateMetadata updates non-versioned artifact metadata (title, project, or clearing DS link).
func (s *Store) UpdateMetadata(id string, title *string, projectID *string, clearDS bool) (*types.Artifact, error) {
	if strings.TrimSpace(id) == "" {
		return nil, errors.New("store: artifact ID is required")
	}
	var setClauses []string
	var args []any
	if title != nil {
		trimmed := strings.TrimSpace(*title)
		if trimmed == "" {
			return nil, errors.New("store: artifact title cannot be empty")
		}
		setClauses = append(setClauses, "title = ?")
		args = append(args, trimmed)
	}
	if projectID != nil {
		setClauses = append(setClauses, "project_id = ?")
		args = append(args, *projectID)
	}
	if clearDS {
		setClauses = append(setClauses, "design_system_id = NULL", "design_system_version = NULL")
	}
	if len(setClauses) == 0 {
		return s.Get(id)
	}
	setClauses = append(setClauses, "updated_at = ?")
	args = append(args, formatTime(time.Now().UTC()), id)
	res, err := s.db.Exec(`UPDATE artifacts SET `+strings.Join(setClauses, ", ")+` WHERE id = ? AND deleted_at IS NULL`, args...)
	if err != nil {
		return nil, fmt.Errorf("store: update artifact metadata: %w", err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return nil, err
	}
	if affected == 0 {
		return nil, fmt.Errorf("store: artifact %q: %w", id, os.ErrNotExist)
	}
	return s.Get(id)
}

// UpdateMaterializedVersion records the version currently materialized on disk.
func (s *Store) UpdateMaterializedVersion(ctx context.Context, artifactID string, version int) error {
	if ctx == nil {
		ctx = context.Background()
	}
	res, err := s.db.ExecContext(ctx, `UPDATE artifacts SET materialized_version = ? WHERE id = ?`, version, artifactID)
	if err != nil {
		return fmt.Errorf("store: update materialized_version: %w", err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if affected == 0 {
		return fmt.Errorf("store: artifact %q: %w", artifactID, os.ErrNotExist)
	}
	return nil
}

// Delete removes an artifact and cascades to versions, version_files, and comments.
func (s *Store) Delete(id string) error {
	result, err := s.db.Exec(`DELETE FROM artifacts WHERE id = ?`, id)
	if err != nil {
		return fmt.Errorf("store: delete artifact: %w", err)
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if affected == 0 {
		return fmt.Errorf("store: artifact %q: %w", id, os.ErrNotExist)
	}
	return nil
}

// LoadVersionMeta returns the versions row for (artifactID, version). If
// version <= 0, the artifact's current_version is loaded.
func (s *Store) LoadVersionMeta(ctx context.Context, artifactID string, version int) (*VersionRow, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if version <= 0 {
		artifact, err := s.GetContext(ctx, artifactID)
		if err != nil {
			return nil, err
		}
		version = artifact.CurrentVersion
	}
	row := s.db.QueryRowContext(ctx,
		`SELECT id, artifact_id, number, kind, message, actor, token_name, agent_label,
		        mcp_session_id, restored_from, file_count, total_bytes, created_at
		 FROM versions WHERE artifact_id = ? AND number = ?`, artifactID, version)
	vr, err := scanVersionRow(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("store: artifact %q version %d: %w", artifactID, version, os.ErrNotExist)
	}
	return vr, err
}

// LoadVersionManifest returns all version_files entries for (artifactID, version)
// ordered by path. If version <= 0, the artifact's current_version is used.
func (s *Store) LoadVersionManifest(ctx context.Context, artifactID string, version int) ([]VersionFileRow, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	vr, err := s.LoadVersionMeta(ctx, artifactID, version)
	if err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx,
		`SELECT version_id, path, blob_sha256, size
		 FROM version_files WHERE version_id = ? ORDER BY path ASC`, vr.ID)
	if err != nil {
		return nil, fmt.Errorf("store: load manifest: %w", err)
	}
	defer rows.Close()
	out := make([]VersionFileRow, 0, vr.FileCount)
	for rows.Next() {
		var vf VersionFileRow
		if err := rows.Scan(&vf.VersionID, &vf.Path, &vf.BlobSHA256, &vf.Size); err != nil {
			return nil, err
		}
		out = append(out, vf)
	}
	return out, rows.Err()
}

// ListVersions returns versions for artifactID newest-first.
func (s *Store) ListVersions(ctx context.Context, artifactID string, limit, before int) ([]*VersionRow, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	query := `SELECT id, artifact_id, number, kind, message, actor, token_name, agent_label,
	                 mcp_session_id, restored_from, file_count, total_bytes, created_at
	          FROM versions WHERE artifact_id = ?`
	args := []any{artifactID}
	if before > 0 {
		query += ` AND number < ?`
		args = append(args, before)
	}
	query += ` ORDER BY number DESC`
	if limit > 0 {
		query += ` LIMIT ?`
		args = append(args, limit)
	}
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("store: list versions: %w", err)
	}
	defer rows.Close()
	var out []*VersionRow
	for rows.Next() {
		vr, err := scanVersionRow(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, vr)
	}
	return out, rows.Err()
}

// AddComment attaches a comment to an existing live artifact, pinning
// version_number to the artifact's current version when not explicitly set.
func (s *Store) AddComment(comment *types.Comment) (*types.Comment, error) {
	if comment == nil {
		return nil, errors.New("store: comment is nil")
	}
	if strings.TrimSpace(comment.Author) == "" {
		return nil, errors.New("store: comment author is empty")
	}
	if strings.TrimSpace(comment.Body) == "" {
		return nil, errors.New("store: comment body is empty")
	}
	artifact, err := s.Get(comment.ArtifactID)
	if err != nil {
		return nil, fmt.Errorf("store: comment artifact: %w", err)
	}
	now := time.Now().UTC()
	if comment.ID == "" {
		comment.ID = uuid.NewString()
	}
	if comment.VersionNumber <= 0 {
		comment.VersionNumber = artifact.CurrentVersion
	}
	if comment.Actor == "" {
		if comment.Author == "user" || comment.Author == "You" {
			comment.Actor = "user"
		} else {
			comment.Actor = "agent"
		}
	}
	if strings.TrimSpace(comment.TokenName) == "" {
		return nil, errors.New("store: comment token_name is required")
	}
	if comment.Status == "" {
		comment.Status = "open"
	}
	if comment.Status != "open" && comment.Status != "resolved" {
		return nil, fmt.Errorf("store: invalid comment status %q", comment.Status)
	}
	comment.CreatedAt, comment.UpdatedAt = now, now
	var parentID any
	if comment.ParentID != "" {
		parentID = comment.ParentID
	}
	if _, err := s.db.Exec(`INSERT INTO comments
		(id, artifact_id, version_number, parent_id, actor, token_name, author, body, status, anchor_json, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		comment.ID, comment.ArtifactID, comment.VersionNumber, parentID, comment.Actor, comment.TokenName,
		comment.Author, comment.Body, comment.Status, nullableAnchor(comment.Anchor), formatTime(now), formatTime(now)); err != nil {
		return nil, fmt.Errorf("store: add comment: %w", err)
	}
	return comment, nil
}

// ListComments returns comments oldest-first. Resolved comments are omitted
// unless includeResolved is explicitly true.
func (s *Store) ListComments(artifactID string, includeResolved ...bool) ([]*types.Comment, error) {
	query := `SELECT id, artifact_id, version_number, parent_id, actor, token_name, author, body, status, anchor_json, created_at, updated_at
	          FROM comments WHERE artifact_id = ?`
	args := []any{artifactID}
	if len(includeResolved) == 0 || !includeResolved[0] {
		query += ` AND status = 'open'`
	}
	query += ` ORDER BY created_at ASC, id ASC`
	rows, err := s.db.Query(query, args...)
	if err != nil {
		return nil, fmt.Errorf("store: list comments: %w", err)
	}
	defer rows.Close()
	var comments []*types.Comment
	for rows.Next() {
		comment, err := scanComment(rows)
		if err != nil {
			return nil, err
		}
		comments = append(comments, comment)
	}
	return comments, rows.Err()
}

// ReplyComment creates an open reply to an existing comment.
func (s *Store) ReplyComment(parentID, author, body string, anchor *types.CommentAnchor, actor, tokenName string) (*types.Comment, error) {
	parent, err := s.GetComment(parentID)
	if err != nil {
		return nil, err
	}
	return s.AddComment(&types.Comment{
		ArtifactID: parent.ArtifactID,
		ParentID:   parent.ID,
		Actor:      actor,
		TokenName:  tokenName,
		Author:     author,
		Body:       body,
		Anchor:     anchor,
	})
}

// GetComment retrieves a comment regardless of status.
func (s *Store) GetComment(id string) (*types.Comment, error) {
	comment, err := scanComment(s.db.QueryRow(
		`SELECT id, artifact_id, version_number, parent_id, actor, token_name, author, body, status, anchor_json, created_at, updated_at
		 FROM comments WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("store: comment %q: %w", id, os.ErrNotExist)
	}
	return comment, err
}

// ResolveComment marks a comment resolved.
func (s *Store) ResolveComment(commentID string) error {
	result, err := s.db.Exec(`UPDATE comments SET status = 'resolved', updated_at = ? WHERE id = ?`, formatTime(time.Now().UTC()), commentID)
	if err != nil {
		return fmt.Errorf("store: resolve comment: %w", err)
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if affected == 0 {
		return fmt.Errorf("store: comment %q: %w", commentID, os.ErrNotExist)
	}
	return nil
}

// PendingCommentsFilter filters open review comments across artifacts.
type PendingCommentsFilter struct {
	Project    string
	ArtifactID string
	SessionID  string
}

// PendingComments returns all open comments matching the filter on live artifacts.
func (s *Store) PendingComments(filter PendingCommentsFilter) ([]*types.Comment, error) {
	query := `SELECT c.id, c.artifact_id, c.version_number, c.parent_id, c.actor, c.token_name,
	                 c.author, c.body, c.status, c.anchor_json, c.created_at, c.updated_at
	          FROM comments c
	          JOIN artifacts a ON a.id = c.artifact_id
	          JOIN projects p ON p.id = a.project_id
	          WHERE c.status = 'open' AND a.deleted_at IS NULL`
	var args []any
	if filter.ArtifactID != "" {
		query += ` AND c.artifact_id = ?`
		args = append(args, filter.ArtifactID)
	}
	if filter.Project != "" {
		query += ` AND (a.project_id = ? OR p.slug = ?)`
		args = append(args, filter.Project, filter.Project)
	}
	if filter.SessionID != "" {
		query += ` AND EXISTS (SELECT 1 FROM versions v WHERE v.artifact_id = c.artifact_id AND v.mcp_session_id = ?)`
		args = append(args, filter.SessionID)
	}
	query += ` ORDER BY c.created_at ASC, c.id ASC`
	rows, err := s.db.Query(query, args...)
	if err != nil {
		return nil, fmt.Errorf("store: pending comments: %w", err)
	}
	defer rows.Close()
	var comments []*types.Comment
	for rows.Next() {
		comment, err := scanComment(rows)
		if err != nil {
			return nil, err
		}
		comments = append(comments, comment)
	}
	return comments, rows.Err()
}

type rowScanner interface{ Scan(...any) error }

func scanProject(row rowScanner) (*types.Project, error) {
	var p types.Project
	var dsID sql.NullString
	var createdAt, updatedAt string
	if err := row.Scan(&p.ID, &p.Slug, &p.Name, &p.Description, &dsID, &p.ArtifactCount, &p.CreatedBy, &createdAt, &updatedAt); err != nil {
		return nil, err
	}
	if dsID.Valid && dsID.String != "" {
		v := dsID.String
		p.DesignSystemID = &v
	}
	var err error
	if p.CreatedAt, err = time.Parse(time.RFC3339Nano, createdAt); err != nil {
		return nil, fmt.Errorf("store: invalid project created_at: %w", err)
	}
	if p.UpdatedAt, err = time.Parse(time.RFC3339Nano, updatedAt); err != nil {
		return nil, fmt.Errorf("store: invalid project updated_at: %w", err)
	}
	return &p, nil
}

func (s *Store) scanArtifact(row rowScanner) (*types.Artifact, error) {
	var artifact types.Artifact
	var typeID, createdAt, updatedAt string
	var dsID, deletedAt sql.NullString
	var dsVer sql.NullInt64
	if err := row.Scan(
		&artifact.ID, &artifact.ProjectID, &typeID, &artifact.Title,
		&artifact.CurrentVersion, &artifact.MaterializedVersion,
		&dsID, &dsVer, &artifact.CreatedBy, &createdAt, &updatedAt, &deletedAt,
	); err != nil {
		return nil, err
	}
	artifact.Type = types.ArtifactTypeID(typeID)
	artifact.RootDir = s.ArtifactWorkDir(artifact.ID)
	if dsID.Valid {
		artifact.DesignSystemID = dsID.String
	}
	if dsVer.Valid {
		artifact.DesignSystemVersion = int(dsVer.Int64)
	}
	created, err := time.Parse(time.RFC3339Nano, createdAt)
	if err != nil {
		return nil, fmt.Errorf("store: invalid artifact created_at: %w", err)
	}
	updated, err := time.Parse(time.RFC3339Nano, updatedAt)
	if err != nil {
		return nil, fmt.Errorf("store: invalid artifact updated_at: %w", err)
	}
	artifact.CreatedAt, artifact.UpdatedAt = created, updated
	if deletedAt.Valid && deletedAt.String != "" {
		del, err := time.Parse(time.RFC3339Nano, deletedAt.String)
		if err != nil {
			return nil, fmt.Errorf("store: invalid artifact deleted_at: %w", err)
		}
		artifact.DeletedAt = &del
	}
	return &artifact, nil
}

func scanVersionRow(row rowScanner) (*VersionRow, error) {
	var v VersionRow
	var restoredFrom sql.NullInt64
	var createdAt string
	if err := row.Scan(
		&v.ID, &v.ArtifactID, &v.Number, &v.Kind, &v.Message,
		&v.Actor, &v.TokenName, &v.AgentLabel, &v.MCPSessionID,
		&restoredFrom, &v.FileCount, &v.TotalBytes, &createdAt,
	); err != nil {
		return nil, err
	}
	if restoredFrom.Valid {
		n := int(restoredFrom.Int64)
		v.RestoredFrom = &n
	}
	ts, err := time.Parse(time.RFC3339Nano, createdAt)
	if err != nil {
		return nil, fmt.Errorf("store: invalid version created_at: %w", err)
	}
	v.CreatedAt = ts
	return &v, nil
}

func scanComment(row rowScanner) (*types.Comment, error) {
	var comment types.Comment
	var parentID, status, anchorJSON, createdAt, updatedAt sql.NullString
	if err := row.Scan(
		&comment.ID, &comment.ArtifactID, &comment.VersionNumber, &parentID,
		&comment.Actor, &comment.TokenName, &comment.Author, &comment.Body,
		&status, &anchorJSON, &createdAt, &updatedAt,
	); err != nil {
		return nil, err
	}
	comment.ParentID, comment.Status = parentID.String, status.String
	if anchorJSON.Valid && anchorJSON.String != "" {
		var anchor types.CommentAnchor
		if err := json.Unmarshal([]byte(anchorJSON.String), &anchor); err != nil {
			return nil, fmt.Errorf("store: invalid comment anchor: %w", err)
		}
		comment.Anchor = &anchor
	}
	created, err := time.Parse(time.RFC3339Nano, createdAt.String)
	if err != nil {
		return nil, err
	}
	updated, err := time.Parse(time.RFC3339Nano, updatedAt.String)
	if err != nil {
		return nil, err
	}
	comment.CreatedAt, comment.UpdatedAt = created, updated
	return &comment, nil
}

func nullableAnchor(anchor *types.CommentAnchor) any {
	if anchor == nil {
		return nil
	}
	data, err := json.Marshal(anchor)
	if err != nil {
		return nil
	}
	return string(data)
}

func nullableString(value string) any {
	if value == "" {
		return nil
	}
	return value
}

func formatTime(value time.Time) string { return value.UTC().Format(time.RFC3339Nano) }
