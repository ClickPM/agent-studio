package store

import (
	"context"
	"crypto/subtle"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/artifact-studio/studio/internal/types"
)

// Share kinds supported by the shares table.
const (
	ShareKindView  = "view"
	ShareKindAgent = "agent"
)

// ShareRow is a database row from the shares table.
type ShareRow struct {
	ID         string
	ArtifactID string
	TokenHash  string
	TokenHint  string
	Label      string
	CreatedBy  string
	CreatedAt  time.Time
	ExpiresAt  *time.Time
	RevokedAt  *time.Time
	Kind       string
}

// IsActive reports whether the share is neither revoked nor expired at now.
func (r ShareRow) IsActive(now time.Time) bool {
	if r.RevokedAt != nil {
		return false
	}
	if r.ExpiresAt != nil && !now.Before(*r.ExpiresAt) {
		return false
	}
	return true
}

// CreateShare inserts a new share link record.
func (s *Store) CreateShare(ctx context.Context, row ShareRow) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if strings.TrimSpace(row.ID) == "" {
		return errors.New("store: share id is required")
	}
	if strings.TrimSpace(row.ArtifactID) == "" {
		return errors.New("store: share artifact_id is required")
	}
	if strings.TrimSpace(row.TokenHash) == "" {
		return errors.New("store: share token_hash is required")
	}
	if strings.TrimSpace(row.Kind) == "" {
		row.Kind = ShareKindView
	}
	var expiresAt, revokedAt any
	if row.ExpiresAt != nil {
		expiresAt = formatTime(*row.ExpiresAt)
	}
	if row.RevokedAt != nil {
		revokedAt = formatTime(*row.RevokedAt)
	}
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO shares (id, artifact_id, token_hash, token_hint, label, created_by, created_at, expires_at, revoked_at, kind)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		row.ID, row.ArtifactID, row.TokenHash, row.TokenHint, row.Label, row.CreatedBy, formatTime(row.CreatedAt), expiresAt, revokedAt, row.Kind,
	)
	if err != nil {
		return fmt.Errorf("store: create share: %w", err)
	}
	return nil
}

// ListShares returns all share rows for artifactID ordered newest-first.
func (s *Store) ListShares(ctx context.Context, artifactID string) ([]ShareRow, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, artifact_id, token_hash, token_hint, label, created_by, created_at, expires_at, revoked_at, kind
		 FROM shares WHERE artifact_id = ?
		 ORDER BY created_at DESC, id ASC`, artifactID)
	if err != nil {
		return nil, fmt.Errorf("store: list shares: %w", err)
	}
	defer rows.Close()
	out := make([]ShareRow, 0)
	for rows.Next() {
		sr, err := scanShareRow(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, sr)
	}
	return out, rows.Err()
}

// GetShareByID retrieves one share row scoped to artifactID.
func (s *Store) GetShareByID(ctx context.Context, artifactID, shareID string) (*ShareRow, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	sr, err := scanShareRow(s.db.QueryRowContext(ctx,
		`SELECT id, artifact_id, token_hash, token_hint, label, created_by, created_at, expires_at, revoked_at, kind
		 FROM shares WHERE artifact_id = ? AND id = ?`, artifactID, shareID))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("store: share %q: %w", shareID, os.ErrNotExist)
	}
	if err != nil {
		return nil, err
	}
	return &sr, nil
}

// RevokeShare marks a share revoked idempotently. It returns the resulting row
// and whether this call transitioned it from unrevoked to revoked.
func (s *Store) RevokeShare(ctx context.Context, artifactID, shareID string, at time.Time) (*ShareRow, bool, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if at.IsZero() {
		at = time.Now().UTC()
	}
	var updated ShareRow
	newlyRevoked := false
	err := s.WithTx(ctx, func(tx *sql.Tx) error {
		sr, err := scanShareRow(tx.QueryRowContext(ctx,
			`SELECT id, artifact_id, token_hash, token_hint, label, created_by, created_at, expires_at, revoked_at, kind
			 FROM shares WHERE artifact_id = ? AND id = ?`, artifactID, shareID))
		if errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("store: share %q: %w", shareID, os.ErrNotExist)
		}
		if err != nil {
			return err
		}
		if sr.RevokedAt == nil {
			nowUTC := at.UTC()
			if _, err := tx.ExecContext(ctx,
				`UPDATE shares SET revoked_at = ? WHERE artifact_id = ? AND id = ? AND revoked_at IS NULL`,
				formatTime(nowUTC), artifactID, shareID,
			); err != nil {
				return fmt.Errorf("store: revoke share %q: %w", shareID, err)
			}
			sr.RevokedAt = &nowUTC
			newlyRevoked = true
		}
		updated = sr
		return nil
	})
	if err != nil {
		return nil, false, err
	}
	return &updated, newlyRevoked, nil
}

// ResolveShareByTokenHash resolves an active share token hash to its share row
// and live (non-soft-deleted) artifact. Any invalid, revoked, expired, or
// soft-deleted case returns os.ErrNotExist.
func (s *Store) ResolveShareByTokenHash(ctx context.Context, tokenHash string, now time.Time) (*ShareRow, *types.Artifact, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if tokenHash == "" {
		return nil, nil, os.ErrNotExist
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	sr, err := scanShareRow(s.db.QueryRowContext(ctx,
		`SELECT id, artifact_id, token_hash, token_hint, label, created_by, created_at, expires_at, revoked_at, kind
		 FROM shares WHERE token_hash = ?`, tokenHash))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil, os.ErrNotExist
	}
	if err != nil {
		return nil, nil, err
	}
	if subtle.ConstantTimeCompare([]byte(sr.TokenHash), []byte(tokenHash)) != 1 {
		return nil, nil, os.ErrNotExist
	}
	if !sr.IsActive(now) {
		return nil, nil, os.ErrNotExist
	}
	artifact, err := s.GetContext(ctx, sr.ArtifactID)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil, os.ErrNotExist
		}
		return nil, nil, err
	}
	return &sr, artifact, nil
}

func scanShareRow(row rowScanner) (ShareRow, error) {
	var sr ShareRow
	var createdStr string
	var expiresStr, revokedStr sql.NullString
	if err := row.Scan(
		&sr.ID, &sr.ArtifactID, &sr.TokenHash, &sr.TokenHint, &sr.Label,
		&sr.CreatedBy, &createdStr, &expiresStr, &revokedStr, &sr.Kind,
	); err != nil {
		return ShareRow{}, err
	}
	var err error
	if sr.CreatedAt, err = time.Parse(time.RFC3339Nano, createdStr); err != nil {
		return ShareRow{}, fmt.Errorf("store: invalid share created_at: %w", err)
	}
	if expiresStr.Valid && expiresStr.String != "" {
		t, err := time.Parse(time.RFC3339Nano, expiresStr.String)
		if err != nil {
			return ShareRow{}, fmt.Errorf("store: invalid share expires_at: %w", err)
		}
		sr.ExpiresAt = &t
	}
	if revokedStr.Valid && revokedStr.String != "" {
		t, err := time.Parse(time.RFC3339Nano, revokedStr.String)
		if err != nil {
			return ShareRow{}, fmt.Errorf("store: invalid share revoked_at: %w", err)
		}
		sr.RevokedAt = &t
	}
	return sr, nil
}
