package store_test

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/artifact-studio/studio/internal/store"
	"github.com/google/uuid"
	_ "modernc.org/sqlite"
)

func insertTestArtifact(t *testing.T, s *store.Store, home, id string) {
	t.Helper()
	proj, err := s.DefaultProject(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	err = s.WithTx(context.Background(), func(tx *sql.Tx) error {
		_, err := tx.Exec(
			`INSERT INTO artifacts (id, project_id, type, title, current_version, materialized_version, created_by, created_at, updated_at)
			 VALUES (?, ?, 'whiteboard', 'Shared Board', 1, 1, 'admin', ?, ?)`,
			id, proj.ID, now, now,
		)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	_ = home
}

func sha256Hex(raw string) string {
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])
}

func TestShareCRUDAndResolve(t *testing.T) {
	home := t.TempDir()
	s, err := store.New(home)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	ctx := context.Background()
	insertTestArtifact(t, s, home, "art-1")

	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	exp := now.Add(24 * time.Hour)

	share1 := store.ShareRow{
		ID:         uuid.NewString(),
		ArtifactID: "art-1",
		TokenHash:  sha256Hex("tok-1"),
		TokenHint:  "ok-1",
		Label:      "External review",
		CreatedBy:  "admin",
		CreatedAt:  now,
		ExpiresAt:  &exp,
	}
	if err := s.CreateShare(ctx, share1); err != nil {
		t.Fatalf("CreateShare: %v", err)
	}

	// Duplicate token_hash is rejected by UNIQUE constraint.
	dup := share1
	dup.ID = uuid.NewString()
	if err := s.CreateShare(ctx, dup); err == nil {
		t.Fatal("expected duplicate token_hash error")
	}

	share2 := store.ShareRow{
		ID:         uuid.NewString(),
		ArtifactID: "art-1",
		TokenHash:  sha256Hex("tok-2"),
		TokenHint:  "ok-2",
		Label:      "Permanent",
		CreatedBy:  "agent-1",
		CreatedAt:  now.Add(time.Minute),
		Kind:       store.ShareKindAgent,
	}
	if err := s.CreateShare(ctx, share2); err != nil {
		t.Fatalf("CreateShare 2: %v", err)
	}

	// ListShares returns newest-first.
	list, err := s.ListShares(ctx, "art-1")
	if err != nil {
		t.Fatalf("ListShares: %v", err)
	}
	if len(list) != 2 || list[0].ID != share2.ID || list[1].ID != share1.ID {
		t.Fatalf("unexpected ListShares order/count: %+v", list)
	}
	// Empty kind defaults to view; explicit agent kind round-trips.
	if list[1].Kind != store.ShareKindView {
		t.Fatalf("share1 kind = %q, want %q", list[1].Kind, store.ShareKindView)
	}
	if list[0].Kind != store.ShareKindAgent {
		t.Fatalf("share2 kind = %q, want %q", list[0].Kind, store.ShareKindAgent)
	}
	gotByID, err := s.GetShareByID(ctx, "art-1", share2.ID)
	if err != nil {
		t.Fatalf("GetShareByID: %v", err)
	}
	if gotByID.Kind != store.ShareKindAgent {
		t.Fatalf("GetShareByID kind = %q, want %q", gotByID.Kind, store.ShareKindAgent)
	}

	// Resolve valid token before expiry.
	resolved, art, err := s.ResolveShareByTokenHash(ctx, share1.TokenHash, now.Add(time.Hour))
	if err != nil {
		t.Fatalf("ResolveShareByTokenHash valid: %v", err)
	}
	if resolved.ID != share1.ID || art.ID != "art-1" {
		t.Fatalf("unexpected resolve result: share=%+v art=%+v", resolved, art)
	}
	if resolved.Kind != store.ShareKindView {
		t.Fatalf("resolved kind = %q, want %q", resolved.Kind, store.ShareKindView)
	}
	resolvedAgent, _, err := s.ResolveShareByTokenHash(ctx, share2.TokenHash, now.Add(time.Hour))
	if err != nil {
		t.Fatalf("ResolveShareByTokenHash agent share: %v", err)
	}
	if resolvedAgent.Kind != store.ShareKindAgent {
		t.Fatalf("resolved agent kind = %q, want %q", resolvedAgent.Kind, store.ShareKindAgent)
	}

	// Expired token fails with os.ErrNotExist.
	if _, _, err := s.ResolveShareByTokenHash(ctx, share1.TokenHash, exp); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expired token err = %v, want os.ErrNotExist", err)
	}

	// Unknown token fails with os.ErrNotExist.
	if _, _, err := s.ResolveShareByTokenHash(ctx, sha256Hex("missing"), now); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("unknown token err = %v, want os.ErrNotExist", err)
	}

	// Revoke is idempotent.
	revokeAt := now.Add(2 * time.Hour)
	revoked, newly, err := s.RevokeShare(ctx, "art-1", share2.ID, revokeAt)
	if err != nil {
		t.Fatalf("RevokeShare first: %v", err)
	}
	if !newly || revoked.RevokedAt == nil || !revoked.RevokedAt.Equal(revokeAt) {
		t.Fatalf("unexpected first revoke: newly=%v row=%+v", newly, revoked)
	}
	revokedAgain, newly2, err := s.RevokeShare(ctx, "art-1", share2.ID, revokeAt.Add(time.Hour))
	if err != nil {
		t.Fatalf("RevokeShare second: %v", err)
	}
	if newly2 || revokedAgain.RevokedAt == nil || !revokedAgain.RevokedAt.Equal(revokeAt) {
		t.Fatalf("unexpected idempotent revoke: newly=%v row=%+v", newly2, revokedAgain)
	}

	// Revoked token fails resolution.
	if _, _, err := s.ResolveShareByTokenHash(ctx, share2.TokenHash, now.Add(3*time.Hour)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("revoked token err = %v, want os.ErrNotExist", err)
	}

	// Soft-deleted artifact invalidates otherwise-active shares.
	db, err := sql.Open("sqlite", filepath.Join(home, "studio.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`UPDATE artifacts SET deleted_at = ? WHERE id = 'art-1'`, now.Format(time.RFC3339Nano)); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.ResolveShareByTokenHash(ctx, share1.TokenHash, now.Add(time.Minute)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("soft-deleted artifact share err = %v, want os.ErrNotExist", err)
	}
}
