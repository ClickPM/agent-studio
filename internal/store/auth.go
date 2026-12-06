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
)

// ErrTokenConflict indicates an active token already exists with the same name.
var ErrTokenConflict = errors.New("store: active token with this name already exists")

// ErrInvalidLoginCode indicates a login code does not exist, was already used,
// or has expired.
var ErrInvalidLoginCode = errors.New("store: invalid or expired login code")

// TokenRow is a row from the tokens table.
type TokenRow struct {
	ID           string
	Name         string
	Role         string
	SecretSHA256 string
	CreatedAt    time.Time
	LastUsedAt   *time.Time
	RevokedAt    *time.Time
}

// SessionRow is a row from the sessions table.
type SessionRow struct {
	IDSHA256   string
	TokenName  string
	CreatedAt  time.Time
	ExpiresAt  time.Time
	LastSeenAt time.Time
}

// LoginCodeRow is a row from the login_codes table.
type LoginCodeRow struct {
	CodeSHA256 string
	TokenName  string
	NextPath   string
	ExpiresAt  time.Time
	UsedAt     *time.Time
}

// CountTokens returns the total number of rows in the tokens table (active and revoked).
func (s *Store) CountTokens(ctx context.Context) (int, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	var count int
	if err := s.db.QueryRowContext(ctx, `SELECT count(*) FROM tokens`).Scan(&count); err != nil {
		return 0, fmt.Errorf("store: count tokens: %w", err)
	}
	return count, nil
}

// InsertToken inserts a new token record. Duplicate active names return ErrTokenConflict.
func (s *Store) InsertToken(ctx context.Context, row TokenRow) error {
	if ctx == nil {
		ctx = context.Background()
	}
	var lastUsed, revoked any
	if row.LastUsedAt != nil {
		lastUsed = formatTime(*row.LastUsedAt)
	}
	if row.RevokedAt != nil {
		revoked = formatTime(*row.RevokedAt)
	}
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO tokens (id, name, role, secret_sha256, created_at, last_used_at, revoked_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?)`,
		row.ID, row.Name, row.Role, row.SecretSHA256, formatTime(row.CreatedAt), lastUsed, revoked,
	)
	if err != nil {
		if isUniqueConstraintError(err) {
			return fmt.Errorf("%w: %s", ErrTokenConflict, row.Name)
		}
		return fmt.Errorf("store: insert token: %w", err)
	}
	return nil
}

// ListTokens returns token rows ordered by creation time. Revoked tokens are
// excluded unless includeRevoked is true.
func (s *Store) ListTokens(ctx context.Context, includeRevoked bool) ([]TokenRow, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	query := `SELECT id, name, role, secret_sha256, created_at, last_used_at, revoked_at FROM tokens`
	if !includeRevoked {
		query += ` WHERE revoked_at IS NULL`
	}
	query += ` ORDER BY created_at ASC, id ASC`
	rows, err := s.db.QueryContext(ctx, query)
	if err != nil {
		return nil, fmt.Errorf("store: list tokens: %w", err)
	}
	defer rows.Close()
	var out []TokenRow
	for rows.Next() {
		tr, err := scanTokenRow(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, tr)
	}
	return out, rows.Err()
}

// GetActiveTokenByName loads the active (non-revoked) token with the given name.
func (s *Store) GetActiveTokenByName(ctx context.Context, name string) (*TokenRow, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	tr, err := scanTokenRow(s.db.QueryRowContext(ctx,
		`SELECT id, name, role, secret_sha256, created_at, last_used_at, revoked_at
		 FROM tokens WHERE name = ? AND revoked_at IS NULL`, name))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("store: active token %q: %w", name, os.ErrNotExist)
	}
	if err != nil {
		return nil, err
	}
	return &tr, nil
}

// TouchTokenLastUsed updates last_used_at for the given token ID.
func (s *Store) TouchTokenLastUsed(ctx context.Context, id string, at time.Time) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if _, err := s.db.ExecContext(ctx, `UPDATE tokens SET last_used_at = ? WHERE id = ?`, formatTime(at), id); err != nil {
		return fmt.Errorf("store: touch token %s: %w", id, err)
	}
	return nil
}

// RevokeTokenByName marks the active token revoked and invalidates its sessions
// and unused login codes in a single transaction.
func (s *Store) RevokeTokenByName(ctx context.Context, name string, at time.Time) error {
	if ctx == nil {
		ctx = context.Background()
	}
	return s.WithTx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx,
			`UPDATE tokens SET revoked_at = ? WHERE name = ? AND revoked_at IS NULL`,
			formatTime(at), name,
		)
		if err != nil {
			return fmt.Errorf("store: revoke token %q: %w", name, err)
		}
		affected, err := res.RowsAffected()
		if err != nil {
			return err
		}
		if affected == 0 {
			return fmt.Errorf("store: active token %q: %w", name, os.ErrNotExist)
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM sessions WHERE token_name = ?`, name); err != nil {
			return fmt.Errorf("store: delete revoked token sessions: %w", err)
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM login_codes WHERE token_name = ? AND used_at IS NULL`, name); err != nil {
			return fmt.Errorf("store: delete revoked token login codes: %w", err)
		}
		return nil
	})
}

// InsertSession inserts a hashed browser session row.
func (s *Store) InsertSession(ctx context.Context, row SessionRow) error {
	if ctx == nil {
		ctx = context.Background()
	}
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO sessions (id_sha256, token_name, created_at, expires_at, last_seen_at)
		 VALUES (?, ?, ?, ?, ?)`,
		row.IDSHA256, row.TokenName, formatTime(row.CreatedAt), formatTime(row.ExpiresAt), formatTime(row.LastSeenAt),
	)
	if err != nil {
		return fmt.Errorf("store: insert session: %w", err)
	}
	return nil
}

// GetSessionByHash loads a session by its SHA-256 hex digest.
func (s *Store) GetSessionByHash(ctx context.Context, idSHA256 string) (*SessionRow, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	row, err := scanSessionRow(s.db.QueryRowContext(ctx,
		`SELECT id_sha256, token_name, created_at, expires_at, last_seen_at
		 FROM sessions WHERE id_sha256 = ?`, idSHA256))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, os.ErrNotExist
	}
	if err != nil {
		return nil, err
	}
	if subtle.ConstantTimeCompare([]byte(row.IDSHA256), []byte(idSHA256)) != 1 {
		return nil, os.ErrNotExist
	}
	return &row, nil
}

// TouchSession updates a session's last_seen_at and sliding expires_at.
func (s *Store) TouchSession(ctx context.Context, idSHA256 string, lastSeenAt, expiresAt time.Time) error {
	if ctx == nil {
		ctx = context.Background()
	}
	_, err := s.db.ExecContext(ctx,
		`UPDATE sessions SET last_seen_at = ?, expires_at = ? WHERE id_sha256 = ?`,
		formatTime(lastSeenAt), formatTime(expiresAt), idSHA256,
	)
	if err != nil {
		return fmt.Errorf("store: touch session: %w", err)
	}
	return nil
}

// DeleteSession removes a session row by its SHA-256 hex digest.
func (s *Store) DeleteSession(ctx context.Context, idSHA256 string) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if _, err := s.db.ExecContext(ctx, `DELETE FROM sessions WHERE id_sha256 = ?`, idSHA256); err != nil {
		return fmt.Errorf("store: delete session: %w", err)
	}
	return nil
}

const sortableRFC3339Nano = "2006-01-02T15:04:05.000000000Z"

func formatSortableTime(value time.Time) string {
	return value.UTC().Format(sortableRFC3339Nano)
}

// InsertLoginCode purges expired or already-used login codes and inserts the
// new hashed one-time login code in a single transaction (§4.2).
func (s *Store) InsertLoginCode(ctx context.Context, row LoginCodeRow, now time.Time) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	var used any
	if row.UsedAt != nil {
		used = formatTime(*row.UsedAt)
	}
	return s.WithTx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx,
			`DELETE FROM login_codes
			 WHERE used_at IS NOT NULL
			    OR (CASE
			          WHEN substr(expires_at, 20, 1) = '.' THEN substr(substr(expires_at, 1, length(expires_at) - 1) || '000000000', 1, 29) || 'Z'
			          ELSE substr(expires_at, 1, 19) || '.000000000Z'
			        END) <= ?`,
			formatSortableTime(now),
		); err != nil {
			return fmt.Errorf("store: purge login codes: %w", err)
		}
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO login_codes (code_sha256, token_name, next_path, expires_at, used_at)
			 VALUES (?, ?, ?, ?, ?)`,
			row.CodeSHA256, row.TokenName, row.NextPath, formatSortableTime(row.ExpiresAt), used,
		); err != nil {
			return fmt.Errorf("store: insert login code: %w", err)
		}
		return nil
	})
}

// ConsumeLoginCode atomically validates and marks a one-time login code used.
// Nonexistent, already-used, or expired codes return ErrInvalidLoginCode.
func (s *Store) ConsumeLoginCode(ctx context.Context, codeSHA256 string, now time.Time) (*LoginCodeRow, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	var consumed LoginCodeRow
	err := s.WithTx(ctx, func(tx *sql.Tx) error {
		row, err := scanLoginCodeRow(tx.QueryRowContext(ctx,
			`SELECT code_sha256, token_name, next_path, expires_at, used_at
			 FROM login_codes WHERE code_sha256 = ?`, codeSHA256))
		if errors.Is(err, sql.ErrNoRows) {
			return ErrInvalidLoginCode
		}
		if err != nil {
			return err
		}
		if subtle.ConstantTimeCompare([]byte(row.CodeSHA256), []byte(codeSHA256)) != 1 {
			return ErrInvalidLoginCode
		}
		if row.UsedAt != nil || !now.Before(row.ExpiresAt) {
			return ErrInvalidLoginCode
		}
		res, err := tx.ExecContext(ctx,
			`UPDATE login_codes SET used_at = ? WHERE code_sha256 = ? AND used_at IS NULL`,
			formatTime(now), codeSHA256,
		)
		if err != nil {
			return fmt.Errorf("store: mark login code used: %w", err)
		}
		affected, err := res.RowsAffected()
		if err != nil {
			return err
		}
		if affected != 1 {
			return ErrInvalidLoginCode
		}
		usedCopy := now.UTC()
		row.UsedAt = &usedCopy
		consumed = row
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &consumed, nil
}

func scanTokenRow(row rowScanner) (TokenRow, error) {
	var tr TokenRow
	var createdStr string
	var lastUsedStr, revokedStr sql.NullString
	if err := row.Scan(&tr.ID, &tr.Name, &tr.Role, &tr.SecretSHA256, &createdStr, &lastUsedStr, &revokedStr); err != nil {
		return TokenRow{}, err
	}
	var err error
	if tr.CreatedAt, err = time.Parse(time.RFC3339Nano, createdStr); err != nil {
		return TokenRow{}, fmt.Errorf("store: invalid token created_at: %w", err)
	}
	if lastUsedStr.Valid && lastUsedStr.String != "" {
		t, err := time.Parse(time.RFC3339Nano, lastUsedStr.String)
		if err != nil {
			return TokenRow{}, fmt.Errorf("store: invalid token last_used_at: %w", err)
		}
		tr.LastUsedAt = &t
	}
	if revokedStr.Valid && revokedStr.String != "" {
		t, err := time.Parse(time.RFC3339Nano, revokedStr.String)
		if err != nil {
			return TokenRow{}, fmt.Errorf("store: invalid token revoked_at: %w", err)
		}
		tr.RevokedAt = &t
	}
	return tr, nil
}

func scanSessionRow(row rowScanner) (SessionRow, error) {
	var sr SessionRow
	var createdStr, expiresStr, lastSeenStr string
	if err := row.Scan(&sr.IDSHA256, &sr.TokenName, &createdStr, &expiresStr, &lastSeenStr); err != nil {
		return SessionRow{}, err
	}
	var err error
	if sr.CreatedAt, err = time.Parse(time.RFC3339Nano, createdStr); err != nil {
		return SessionRow{}, fmt.Errorf("store: invalid session created_at: %w", err)
	}
	if sr.ExpiresAt, err = time.Parse(time.RFC3339Nano, expiresStr); err != nil {
		return SessionRow{}, fmt.Errorf("store: invalid session expires_at: %w", err)
	}
	if sr.LastSeenAt, err = time.Parse(time.RFC3339Nano, lastSeenStr); err != nil {
		return SessionRow{}, fmt.Errorf("store: invalid session last_seen_at: %w", err)
	}
	return sr, nil
}

func scanLoginCodeRow(row rowScanner) (LoginCodeRow, error) {
	var lr LoginCodeRow
	var expiresStr string
	var usedStr sql.NullString
	if err := row.Scan(&lr.CodeSHA256, &lr.TokenName, &lr.NextPath, &expiresStr, &usedStr); err != nil {
		return LoginCodeRow{}, err
	}
	var err error
	if lr.ExpiresAt, err = time.Parse(time.RFC3339Nano, expiresStr); err != nil {
		return LoginCodeRow{}, fmt.Errorf("store: invalid login_code expires_at: %w", err)
	}
	if usedStr.Valid && usedStr.String != "" {
		t, err := time.Parse(time.RFC3339Nano, usedStr.String)
		if err != nil {
			return LoginCodeRow{}, fmt.Errorf("store: invalid login_code used_at: %w", err)
		}
		lr.UsedAt = &t
	}
	return lr, nil
}

func isUniqueConstraintError(err error) bool {
	if err == nil {
		return false
	}
	msg := err.Error()
	return strings.Contains(msg, "UNIQUE constraint failed") || strings.Contains(msg, "constraint failed: UNIQUE")
}
