// Package store provides the pure-Go SQLite index and confined structured JSON
// persistence used by Agent Studio artifacts.
package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/agent-studio/studio/internal/types"
	"github.com/google/uuid"
	_ "modernc.org/sqlite"
)

// Store owns a studio.db connection. It is safe for concurrent use.
type Store struct {
	mu      sync.RWMutex
	db      *sql.DB
	homeDir string
	closed  bool
}

// New opens (or creates) <homeDir>/studio.db with WAL and foreign keys enabled.
func New(homeDir string) (*Store, error) {
	if strings.TrimSpace(homeDir) == "" {
		return nil, errors.New("store: home directory is empty")
	}
	if err := mkdirAll(homeDir); err != nil {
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
	// A small pool avoids SQLite write-lock churn while still permitting
	// concurrent reads under WAL. busy_timeout handles short writer handoffs.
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
	store := &Store{db: db, homeDir: absolute}
	if err := store.migrate(); err != nil {
		_ = db.Close()
		return nil, err
	}
	return store, nil
}

// Open is an alias for New.
func Open(homeDir string) (*Store, error) { return New(homeDir) }

// HomeDir returns the absolute directory containing studio.db.
func (s *Store) HomeDir() string { return s.homeDir }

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

func (s *Store) migrate() error {
	const schema = `
CREATE TABLE IF NOT EXISTS artifacts (
    id TEXT PRIMARY KEY,
    type TEXT NOT NULL,
    title TEXT NOT NULL,
    root_dir TEXT NOT NULL,
    design_system_id TEXT NOT NULL DEFAULT '',
    session_id TEXT NOT NULL DEFAULT '',
    agent_name TEXT NOT NULL DEFAULT '',
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_artifacts_type_updated ON artifacts(type, updated_at DESC);
CREATE INDEX IF NOT EXISTS idx_artifacts_session ON artifacts(session_id);
CREATE INDEX IF NOT EXISTS idx_artifacts_design_system ON artifacts(design_system_id);
CREATE TABLE IF NOT EXISTS comments (
    id TEXT PRIMARY KEY,
    artifact_id TEXT NOT NULL REFERENCES artifacts(id) ON DELETE CASCADE,
    parent_id TEXT REFERENCES comments(id) ON DELETE CASCADE,
    author TEXT NOT NULL,
    body TEXT NOT NULL,
    status TEXT NOT NULL DEFAULT 'open',
    anchor_json TEXT,
    session_id TEXT NOT NULL DEFAULT '',
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_comments_artifact_created ON comments(artifact_id, created_at);
CREATE INDEX IF NOT EXISTS idx_comments_status_session ON comments(status, session_id);
CREATE INDEX IF NOT EXISTS idx_comments_parent ON comments(parent_id);
`
	if _, err := s.db.Exec(schema); err != nil {
		return fmt.Errorf("store: migrate schema: %w", err)
	}
	return nil
}

// Create inserts a new artifact. Empty IDs and timestamps are generated.
func (s *Store) Create(artifact *types.Artifact) error {
	if artifact == nil {
		return errors.New("store: artifact is nil")
	}
	if strings.TrimSpace(string(artifact.Type)) == "" {
		return errors.New("store: artifact type is empty")
	}
	if strings.TrimSpace(artifact.Title) == "" {
		return errors.New("store: artifact title is empty")
	}
	root, err := canonicalArtifactRoot(artifact.RootDir)
	if err != nil {
		return err
	}
	now := time.Now().UTC()
	if artifact.ID == "" {
		artifact.ID = uuid.NewString()
	}
	if artifact.CreatedAt.IsZero() {
		artifact.CreatedAt = now
	}
	if artifact.UpdatedAt.IsZero() {
		artifact.UpdatedAt = artifact.CreatedAt
	}
	artifact.RootDir = root
	_, err = s.db.Exec(`INSERT INTO artifacts
		(id,type,title,root_dir,design_system_id,session_id,agent_name,created_at,updated_at)
		VALUES(?,?,?,?,?,?,?,?,?)`,
		artifact.ID, string(artifact.Type), artifact.Title, artifact.RootDir, artifact.DesignSystemID,
		artifact.SessionID, artifact.AgentName, formatTime(artifact.CreatedAt), formatTime(artifact.UpdatedAt))
	if err != nil {
		return fmt.Errorf("store: create artifact: %w", err)
	}
	return nil
}

// Get retrieves one artifact by ID.
func (s *Store) Get(id string) (*types.Artifact, error) {
	artifact, err := scanArtifact(s.db.QueryRow(`SELECT id,type,title,root_dir,design_system_id,session_id,agent_name,created_at,updated_at FROM artifacts WHERE id=?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("store: artifact %q: %w", id, os.ErrNotExist)
	}
	return artifact, err
}

// ListFilter narrows List results. Zero values mean no constraint.
type ListFilter struct {
	Type           *types.ArtifactTypeID
	SessionID      string
	DesignSystemID string
	Query          string
	Limit          int
	Offset         int
}

// List returns artifacts newest-updated first. With no filter it returns all.
func (s *Store) List(filters ...ListFilter) ([]*types.Artifact, error) {
	var filter ListFilter
	if len(filters) > 1 {
		return nil, errors.New("store: at most one list filter is allowed")
	}
	if len(filters) == 1 {
		filter = filters[0]
	}
	query := `SELECT id,type,title,root_dir,design_system_id,session_id,agent_name,created_at,updated_at FROM artifacts`
	var where []string
	var args []any
	if filter.Type != nil {
		where = append(where, "type=?")
		args = append(args, string(*filter.Type))
	}
	if filter.SessionID != "" {
		where = append(where, "session_id=?")
		args = append(args, filter.SessionID)
	}
	if filter.DesignSystemID != "" {
		where = append(where, "design_system_id=?")
		args = append(args, filter.DesignSystemID)
	}
	if filter.Query != "" {
		where = append(where, `title LIKE ? ESCAPE '\'`)
		escaped := strings.ReplaceAll(filter.Query, `\`, `\\`)
		escaped = strings.ReplaceAll(escaped, "%", `\%`)
		escaped = strings.ReplaceAll(escaped, "_", `\_`)
		args = append(args, "%"+escaped+"%")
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
		artifact, err := scanArtifactRow(rows)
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

// Update persists all mutable artifact fields while retaining CreatedAt.
func (s *Store) Update(artifact *types.Artifact) error {
	if artifact == nil || artifact.ID == "" {
		return errors.New("store: artifact and ID are required")
	}
	if strings.TrimSpace(string(artifact.Type)) == "" || strings.TrimSpace(artifact.Title) == "" {
		return errors.New("store: artifact type and title are required")
	}
	root, err := canonicalArtifactRoot(artifact.RootDir)
	if err != nil {
		return err
	}
	artifact.RootDir = root
	artifact.UpdatedAt = time.Now().UTC()
	result, err := s.db.Exec(`UPDATE artifacts SET type=?,title=?,root_dir=?,design_system_id=?,session_id=?,agent_name=?,updated_at=? WHERE id=?`,
		string(artifact.Type), artifact.Title, artifact.RootDir, artifact.DesignSystemID,
		artifact.SessionID, artifact.AgentName, formatTime(artifact.UpdatedAt), artifact.ID)
	if err != nil {
		return fmt.Errorf("store: update artifact: %w", err)
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if affected == 0 {
		return sql.ErrNoRows
	}
	return nil
}

// Delete removes an artifact and its comments.
func (s *Store) Delete(id string) error {
	result, err := s.db.Exec(`DELETE FROM artifacts WHERE id=?`, id)
	if err != nil {
		return fmt.Errorf("store: delete artifact: %w", err)
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if affected == 0 {
		return sql.ErrNoRows
	}
	return nil
}

// AddComment attaches a comment to an existing artifact. The comment ID,
// timestamps, status, and session are populated by the store.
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
		(id,artifact_id,parent_id,author,body,status,anchor_json,session_id,created_at,updated_at)
		VALUES(?,?,?,?,?,?,?,?,?,?)`,
		comment.ID, comment.ArtifactID, parentID, comment.Author, comment.Body, comment.Status,
		nullableAnchor(comment.Anchor), artifact.SessionID, formatTime(now), formatTime(now)); err != nil {
		return nil, fmt.Errorf("store: add comment: %w", err)
	}
	return comment, nil
}

// ListComments returns comments oldest-first. Resolved comments are omitted
// unless includeResolved is explicitly true.
func (s *Store) ListComments(artifactID string, includeResolved ...bool) ([]*types.Comment, error) {
	query := `SELECT id,artifact_id,parent_id,author,body,status,anchor_json,created_at,updated_at FROM comments WHERE artifact_id=?`
	args := []any{artifactID}
	if len(includeResolved) == 0 || !includeResolved[0] {
		query += ` AND status='open'`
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
func (s *Store) ReplyComment(parentID, author, body string, anchor *types.CommentAnchor) (*types.Comment, error) {
	parent, err := s.GetComment(parentID)
	if err != nil {
		return nil, err
	}
	return s.AddComment(&types.Comment{ArtifactID: parent.ArtifactID, ParentID: parent.ID, Author: author, Body: body, Anchor: anchor})
}

// GetComment retrieves a comment regardless of status.
func (s *Store) GetComment(id string) (*types.Comment, error) {
	comment, err := scanComment(s.db.QueryRow(`SELECT id,artifact_id,parent_id,author,body,status,anchor_json,created_at,updated_at FROM comments WHERE id=?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("store: comment %q: %w", id, os.ErrNotExist)
	}
	return comment, err
}

// ResolveComment marks a comment resolved.
func (s *Store) ResolveComment(commentID string) error {
	result, err := s.db.Exec(`UPDATE comments SET status='resolved',updated_at=? WHERE id=?`, formatTime(time.Now().UTC()), commentID)
	if err != nil {
		return fmt.Errorf("store: resolve comment: %w", err)
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if affected == 0 {
		return sql.ErrNoRows
	}
	return nil
}

// PendingCommentsForSession returns all open comments attached to artifacts in
// a session. This is the agent notification queue; resolving removes an item.
func (s *Store) PendingCommentsForSession(sessionID string) ([]*types.Comment, error) {
	rows, err := s.db.Query(`SELECT c.id,c.artifact_id,c.parent_id,c.author,c.body,c.status,c.anchor_json,c.created_at,c.updated_at
		FROM comments c JOIN artifacts a ON a.id=c.artifact_id
		WHERE c.status='open' AND (c.session_id=? OR a.session_id=?) ORDER BY c.created_at ASC,c.id ASC`, sessionID, sessionID)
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

func scanArtifact(row rowScanner) (*types.Artifact, error) { return scanArtifactRow(row) }

func scanArtifactRow(row rowScanner) (*types.Artifact, error) {
	var artifact types.Artifact
	var typeID, designSystemID, sessionID, agentName, createdAt, updatedAt string
	if err := row.Scan(&artifact.ID, &typeID, &artifact.Title, &artifact.RootDir, &designSystemID, &sessionID, &agentName, &createdAt, &updatedAt); err != nil {
		return nil, err
	}
	artifact.Type = types.ArtifactTypeID(typeID)
	artifact.DesignSystemID, artifact.SessionID, artifact.AgentName = designSystemID, sessionID, agentName
	created, err := time.Parse(time.RFC3339Nano, createdAt)
	if err != nil {
		return nil, fmt.Errorf("store: invalid artifact created_at: %w", err)
	}
	updated, err := time.Parse(time.RFC3339Nano, updatedAt)
	if err != nil {
		return nil, fmt.Errorf("store: invalid artifact updated_at: %w", err)
	}
	artifact.CreatedAt, artifact.UpdatedAt = created, updated
	return &artifact, nil
}

func scanComment(row rowScanner) (*types.Comment, error) {
	var comment types.Comment
	var parentID, status, anchorJSON, createdAt, updatedAt sql.NullString
	if err := row.Scan(&comment.ID, &comment.ArtifactID, &parentID, &comment.Author, &comment.Body, &status, &anchorJSON, &createdAt, &updatedAt); err != nil {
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

func formatTime(value time.Time) string { return value.UTC().Format(time.RFC3339Nano) }

func canonicalArtifactRoot(root string) (string, error) {
	if strings.TrimSpace(root) == "" {
		return "", errors.New("store: artifact root is empty")
	}
	absolute, err := filepath.Abs(root)
	if err != nil {
		return "", fmt.Errorf("store: resolve artifact root: %w", err)
	}
	if err := mkdirAll(absolute); err != nil {
		return "", fmt.Errorf("store: create artifact root: %w", err)
	}
	resolved, err := filepath.EvalSymlinks(absolute)
	if err != nil {
		return "", fmt.Errorf("store: resolve artifact symlinks: %w", err)
	}
	return resolved, nil
}
