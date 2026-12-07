package store

import (
	"context"
	"database/sql"
	"fmt"
	"time"
)

// BlobRow is a database row from the blobs table.
type BlobRow struct {
	SHA256    string
	Size      int64
	CreatedAt time.Time
}

// PurgeSoftDeletedArtifacts hard-deletes all artifacts whose deleted_at is
// non-null and at or before cutoff, cascading to versions, version_files, and
// comments, clearing project default DS links, and removing activity references.
// It returns the IDs of artifacts actually purged.
func (s *Store) PurgeSoftDeletedArtifacts(ctx context.Context, cutoff time.Time) ([]string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	cutoff = cutoff.UTC()
	var purged []string
	err := s.WithTx(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `SELECT id, deleted_at FROM artifacts WHERE deleted_at IS NOT NULL`)
		if err != nil {
			return fmt.Errorf("store: query soft-deleted artifacts: %w", err)
		}
		var candidates []string
		for rows.Next() {
			var id, deletedStr string
			if err := rows.Scan(&id, &deletedStr); err != nil {
				_ = rows.Close()
				return fmt.Errorf("store: scan soft-deleted artifact: %w", err)
			}
			deletedAt, err := time.Parse(time.RFC3339Nano, deletedStr)
			if err != nil {
				_ = rows.Close()
				return fmt.Errorf("store: parse deleted_at for %s: %w", id, err)
			}
			if !deletedAt.UTC().After(cutoff) {
				candidates = append(candidates, id)
			}
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return fmt.Errorf("store: iterate soft-deleted artifacts: %w", err)
		}
		if err := rows.Close(); err != nil {
			return fmt.Errorf("store: close soft-deleted artifact rows: %w", err)
		}

		for _, id := range candidates {
			if _, err := tx.ExecContext(ctx, `DELETE FROM activity WHERE artifact_id = ?`, id); err != nil {
				return fmt.Errorf("store: delete activity for artifact %s: %w", id, err)
			}
			res, err := tx.ExecContext(ctx, `DELETE FROM artifacts WHERE id = ? AND deleted_at IS NOT NULL`, id)
			if err != nil {
				return fmt.Errorf("store: purge artifact %s: %w", id, err)
			}
			affected, err := res.RowsAffected()
			if err != nil {
				return err
			}
			if affected > 0 {
				purged = append(purged, id)
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return purged, nil
}

// ListUnreferencedBlobs returns every blobs row not referenced by any
// version_files row.
func (s *Store) ListUnreferencedBlobs(ctx context.Context) ([]BlobRow, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	rows, err := s.db.QueryContext(ctx,
		`SELECT b.sha256, b.size, b.created_at
		 FROM blobs b
		 WHERE NOT EXISTS (
		   SELECT 1 FROM version_files vf WHERE vf.blob_sha256 = b.sha256
		 )
		 ORDER BY b.created_at ASC, b.sha256 ASC`)
	if err != nil {
		return nil, fmt.Errorf("store: list unreferenced blobs: %w", err)
	}
	defer rows.Close()
	var out []BlobRow
	for rows.Next() {
		var b BlobRow
		var createdStr string
		if err := rows.Scan(&b.SHA256, &b.Size, &createdStr); err != nil {
			return nil, fmt.Errorf("store: scan blob row: %w", err)
		}
		createdAt, err := time.Parse(time.RFC3339Nano, createdStr)
		if err != nil {
			return nil, fmt.Errorf("store: parse blob created_at for %s: %w", b.SHA256, err)
		}
		b.CreatedAt = createdAt.UTC()
		out = append(out, b)
	}
	return out, rows.Err()
}

// DeleteUnreferencedBlob removes a blobs row only if it is still unreferenced
// by any version_files row. Returns true when a row was deleted.
func (s *Store) DeleteUnreferencedBlob(ctx context.Context, sha256 string) (bool, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	res, err := s.db.ExecContext(ctx,
		`DELETE FROM blobs
		 WHERE sha256 = ?
		   AND NOT EXISTS (SELECT 1 FROM version_files vf WHERE vf.blob_sha256 = blobs.sha256)`,
		sha256,
	)
	if err != nil {
		return false, fmt.Errorf("store: delete unreferenced blob %s: %w", sha256, err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return false, err
	}
	return affected > 0, nil
}

// HasBlobRow reports whether sha256 is tracked in the blobs table or referenced
// by version_files.
func (s *Store) HasBlobRow(ctx context.Context, sha256 string) (bool, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	var found int
	err := s.db.QueryRowContext(ctx,
		`SELECT CASE
		   WHEN EXISTS (SELECT 1 FROM blobs WHERE sha256 = ?)
		     OR EXISTS (SELECT 1 FROM version_files WHERE blob_sha256 = ?)
		   THEN 1 ELSE 0 END`,
		sha256, sha256,
	).Scan(&found)
	if err != nil {
		return false, fmt.Errorf("store: check blob row %s: %w", sha256, err)
	}
	return found == 1, nil
}

// PurgeExpiredAuth deletes expired browser sessions and expired or already-used
// one-time login codes (§4.2).
func (s *Store) PurgeExpiredAuth(ctx context.Context, now time.Time) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	now = now.UTC()
	return s.WithTx(ctx, func(tx *sql.Tx) error {
		sessRows, err := tx.QueryContext(ctx, `SELECT id_sha256, expires_at FROM sessions`)
		if err != nil {
			return fmt.Errorf("store: query sessions for gc: %w", err)
		}
		var expiredSessions []string
		for sessRows.Next() {
			var id, expStr string
			if err := sessRows.Scan(&id, &expStr); err != nil {
				_ = sessRows.Close()
				return err
			}
			exp, err := time.Parse(time.RFC3339Nano, expStr)
			if err != nil || !now.Before(exp.UTC()) {
				expiredSessions = append(expiredSessions, id)
			}
		}
		if err := sessRows.Err(); err != nil {
			_ = sessRows.Close()
			return err
		}
		if err := sessRows.Close(); err != nil {
			return err
		}
		for _, id := range expiredSessions {
			if _, err := tx.ExecContext(ctx, `DELETE FROM sessions WHERE id_sha256 = ?`, id); err != nil {
				return fmt.Errorf("store: delete expired session: %w", err)
			}
		}

		if _, err := tx.ExecContext(ctx,
			`DELETE FROM login_codes
			 WHERE used_at IS NOT NULL
			    OR (CASE
			          WHEN substr(expires_at, 20, 1) = '.' THEN substr(substr(expires_at, 1, length(expires_at) - 1) || '000000000', 1, 29) || 'Z'
			          ELSE substr(expires_at, 1, 19) || '.000000000Z'
			        END) <= ?`,
			formatSortableTime(now),
		); err != nil {
			return fmt.Errorf("store: purge expired login codes: %w", err)
		}
		return nil
	})
}
