package store_test

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/artifact-studio/studio/internal/registry"
	"github.com/artifact-studio/studio/internal/store"
	"github.com/artifact-studio/studio/internal/types"
	"github.com/google/uuid"
	_ "modernc.org/sqlite"
)

func TestFreshStoreSchemaV2AndDefaultProject(t *testing.T) {
	home := t.TempDir()
	s, err := store.New(home)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })

	proj, err := s.DefaultProject(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if proj.Slug != "default" || proj.ID == "" {
		t.Fatalf("unexpected default project: %+v", proj)
	}

	// Verify PRAGMA user_version = SchemaVersion and all required tables exist.
	db, err := sql.Open("sqlite", filepath.Join(home, "studio.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	var uv int
	if err := db.QueryRow(`PRAGMA user_version`).Scan(&uv); err != nil {
		t.Fatal(err)
	}
	if uv != store.SchemaVersion {
		t.Fatalf("user_version = %d, want %d", uv, store.SchemaVersion)
	}

	wantTables := []string{
		"projects", "artifacts", "blobs", "versions", "version_files",
		"comments", "tokens", "sessions", "login_codes", "activity", "shares",
	}
	for _, tbl := range wantTables {
		var count int
		if err := db.QueryRow(`SELECT count(*) FROM sqlite_master WHERE type='table' AND name=?`, tbl).Scan(&count); err != nil {
			t.Fatal(err)
		}
		if count != 1 {
			t.Fatalf("missing required table %q", tbl)
		}
	}

	// Reopening is idempotent and preserves default project ID.
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s2, err := store.New(home)
	if err != nil {
		t.Fatal(err)
	}
	defer s2.Close()
	proj2, err := s2.DefaultProject(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if proj2.ID != proj.ID {
		t.Fatalf("reopen changed default project ID: %s vs %s", proj2.ID, proj.ID)
	}
}

func TestStoreArtifactMetadataCommentsAndPending(t *testing.T) {
	s := newStore(t)
	ctx := context.Background()
	proj, err := s.DefaultProject(ctx)
	if err != nil {
		t.Fatal(err)
	}

	artID := seedArtifact(t, s, proj.ID, types.TypeWhiteboard, "Board", "session-1")
	art2ID := seedArtifact(t, s, proj.ID, types.TypeDocs, "Document", "session-2")

	got, err := s.Get(artID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Title != "Board" || got.ProjectID != proj.ID || got.CurrentVersion != 1 || got.RootDir != s.ArtifactWorkDir(artID) {
		t.Fatalf("Get mismatch: %+v", got)
	}
	if _, err := s.Get("missing"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("missing Get error = %v", err)
	}

	all, err := s.List()
	if err != nil || len(all) != 2 {
		t.Fatalf("List: %+v %v", all, err)
	}
	typeID := types.TypeDocs
	filtered, err := s.List(store.ListFilter{Type: &typeID})
	if err != nil || len(filtered) != 1 || filtered[0].ID != art2ID {
		t.Fatalf("type filter: %+v %v", filtered, err)
	}

	newTitle := "Renamed Board"
	updated, err := s.UpdateMetadata(artID, &newTitle, nil, false)
	if err != nil || updated.Title != newTitle {
		t.Fatalf("UpdateMetadata: %+v %v", updated, err)
	}

	anchor := &types.CommentAnchor{Artboard: "home", X: 12.5, Y: 42, Width: 100, Height: 80}
	comment, err := s.AddComment(&types.Comment{
		ArtifactID: artID,
		Author:     "user",
		Actor:      "user",
		TokenName:  "local",
		Body:       "Move this",
		Anchor:     anchor,
	})
	if err != nil {
		t.Fatal(err)
	}
	if comment.ID == "" || comment.Status != "open" || comment.VersionNumber != 1 || comment.Actor != "user" {
		t.Fatalf("AddComment fields: %+v", comment)
	}
	loaded, err := s.GetComment(comment.ID)
	if err != nil {
		t.Fatal(err)
	}
	if loaded.Anchor == nil || loaded.Anchor.X != 12.5 || loaded.Anchor.Artboard != "home" {
		t.Fatalf("anchor roundtrip: %+v", loaded.Anchor)
	}

	reply, err := s.ReplyComment(comment.ID, "pi", "On it", nil, "user", "local")
	if err != nil {
		t.Fatal(err)
	}
	if reply.ParentID != comment.ID || reply.VersionNumber != 1 {
		t.Fatalf("reply fields: %+v", reply)
	}

	pending, err := s.PendingComments(store.PendingCommentsFilter{SessionID: "session-1"})
	if err != nil || len(pending) != 2 {
		t.Fatalf("pending by session: %+v %v", pending, err)
	}
	pendingByArt, err := s.PendingComments(store.PendingCommentsFilter{ArtifactID: artID})
	if err != nil || len(pendingByArt) != 2 {
		t.Fatalf("pending by artifact: %+v %v", pendingByArt, err)
	}
	pendingByProj, err := s.PendingComments(store.PendingCommentsFilter{Project: "default"})
	if err != nil || len(pendingByProj) != 2 {
		t.Fatalf("pending by project: %+v %v", pendingByProj, err)
	}

	if err := s.ResolveComment(comment.ID); err != nil {
		t.Fatal(err)
	}
	open, err := s.ListComments(artID)
	if err != nil || len(open) != 1 || open[0].ID != reply.ID {
		t.Fatalf("open comments after resolve: %+v %v", open, err)
	}
	allComments, err := s.ListComments(artID, true)
	if err != nil || len(allComments) != 2 {
		t.Fatalf("all comments: %+v %v", allComments, err)
	}
	if err := s.ResolveComment(reply.ID); err != nil {
		t.Fatal(err)
	}
	pending, _ = s.PendingComments(store.PendingCommentsFilter{SessionID: "session-1"})
	if len(pending) != 0 {
		t.Fatalf("queue not drained: %+v", pending)
	}

	if err := s.Delete(artID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Get(artID); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("deleted artifact still present: %v", err)
	}
	if _, err := s.GetComment(comment.ID); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("comment did not cascade: %v", err)
	}
}

func TestPureStructuredDataAndBatchComputation(t *testing.T) {
	ch, err := store.ComputeSetData("db/board/items.json", map[string]any{
		"items": []any{map[string]any{"id": "a"}},
		"keep":  true,
	})
	if err != nil {
		t.Fatal(err)
	}
	val, err := store.DecodeData(ch.Content)
	if err != nil {
		t.Fatal(err)
	}
	if val.(map[string]any)["keep"] != true {
		t.Fatalf("DecodeData: %#v", val)
	}

	patched, err := store.ComputePatchData("db/board/items.json", ch.Content, map[string]any{
		"keep": nil,
		"meta": map[string]any{"version": 2},
	})
	if err != nil {
		t.Fatal(err)
	}
	val, err = store.DecodeData(patched.Content)
	if err != nil {
		t.Fatal(err)
	}
	obj := val.(map[string]any)
	if _, exists := obj["keep"]; exists {
		t.Fatal("merge patch did not delete null member")
	}
	if obj["meta"].(map[string]any)["version"] != float64(2) {
		t.Fatalf("nested merge patch: %#v", obj)
	}

	entries, err := store.ListDataFromManifest([]store.ManifestFile{
		{Path: "db/board/items.json", Size: int64(len(patched.Content))},
		{Path: "db/board/sub/extra.json", Size: 12},
	}, "db/board")
	if err != nil || len(entries) != 2 || !entries[0].IsDir || entries[0].Name != "sub" || entries[1].Path != "db/board/items.json" {
		t.Fatalf("ListDataFromManifest: %+v %v", entries, err)
	}

	// Pure batch failure produces zero changes.
	files := map[string][]byte{"a.json": []byte("{\"v\":1}\n")}
	readCurrent := func(p string) ([]byte, bool, error) {
		b, ok := files[p]
		return b, ok, nil
	}
	if _, err := store.ComputeBatchData([]store.DataOperation{
		{Action: "set", Path: "a.json", Value: map[string]any{"v": 2}},
		{Action: "set", Path: "new.json", Value: map[string]any{"ok": true}},
		{Action: "delete", Path: "missing.json"},
	}, readCurrent); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("failing batch err = %v, want os.ErrNotExist", err)
	}

	// Sequential set + patch on the same key folds into one final change.
	batchChanges, err := store.ComputeBatchData([]store.DataOperation{
		{Action: "set", Path: "a.json", Value: map[string]any{"v": 3}},
		{Action: "patch", Path: "a.json", Value: map[string]any{"extra": true}},
		{Action: "set", Path: "b.json", Value: map[string]any{"temp": true}},
		{Action: "delete", Path: "b.json"},
	}, readCurrent)
	if err != nil {
		t.Fatal(err)
	}
	if len(batchChanges) != 2 || batchChanges[0].Path != "a.json" || !batchChanges[1].Delete || batchChanges[1].Path != "b.json" {
		t.Fatalf("unexpected batch changes: %+v", batchChanges)
	}
	decoded, err := store.DecodeData(batchChanges[0].Content)
	if err != nil {
		t.Fatal(err)
	}
	m := decoded.(map[string]any)
	if m["v"] != float64(3) || m["extra"] != true {
		t.Fatalf("folded batch content: %#v", m)
	}
}

func TestPureDataPathValidation(t *testing.T) {
	for _, p := range []string{"../escape.json", "db/../../escape.json", "/tmp/escape.json", `db\escape.json`, "C:evil.json", ".studio/x.json", "db//a.json", "db/./a.json", "."} {
		err := store.ValidateDataPath(p, true)
		var unsafe *store.UnsafePathError
		if !errors.As(err, &unsafe) {
			t.Errorf("ValidateDataPath(%q) err = %v, want *UnsafePathError", p, err)
		}
	}
	if err := store.ValidateDataPath("db/file.txt", true); !errors.Is(err, store.ErrInvalidDataPath) {
		t.Errorf("non-json path err = %v, want ErrInvalidDataPath", err)
	}
}

func TestPureDesignSystemGenerationAndInstall(t *testing.T) {
	tmp := t.TempDir()
	if err := registry.Scaffold(types.TypeDesignSystem, tmp, "Acme DS"); err != nil {
		t.Fatal(err)
	}
	tokensJSON, err := os.ReadFile(filepath.Join(tmp, "project", "tokens.json"))
	if err != nil {
		t.Fatal(err)
	}
	generated, err := store.ComputeDesignSystemFiles(tokensJSON)
	if err != nil {
		t.Fatal(err)
	}
	byPath := map[string][]byte{}
	for _, ch := range generated {
		byPath[ch.Path] = ch.Content
	}
	for _, wantPath := range []string{"project/tokens.css", "project/manifest.json", "project/DESIGN.md"} {
		if len(byPath[wantPath]) == 0 {
			t.Fatalf("missing generated file %s", wantPath)
		}
	}
	css := string(byPath["project/tokens.css"])
	for _, want := range []string{"--color-background", `[data-theme="dark"]`, "--font-family", "prefers-color-scheme"} {
		if !strings.Contains(css, want) {
			t.Errorf("tokens.css missing %q", want)
		}
	}
	designMD := string(byPath["project/DESIGN.md"])
	for _, heading := range []string{"## Brand & Style", "## Colors", "## Typography", "## Layout & Spacing", "## Elevation & Depth", "## Shapes", "## Components", "## Usage"} {
		if !strings.Contains(designMD, heading) {
			t.Errorf("DESIGN.md missing %s", heading)
		}
	}
	var manifest map[string]any
	if err := json.Unmarshal(byPath["project/manifest.json"], &manifest); err != nil {
		t.Fatal(err)
	}
	if manifest["tokensSha256"] == "" || len(manifest["themes"].([]any)) != 2 {
		t.Fatalf("manifest: %+v", manifest)
	}

	installed, err := store.ComputeInstallDesignSystemFiles(byPath["project/tokens.css"], byPath["project/manifest.json"])
	if err != nil {
		t.Fatal(err)
	}
	installedByPath := map[string][]byte{}
	for _, ch := range installed {
		installedByPath[ch.Path] = ch.Content
	}
	if !bytes.Equal(installedByPath["project/tokens.css"], installedByPath["project/design-system/tokens.css"]) {
		t.Fatal("project/tokens.css does not match project/design-system/tokens.css byte-for-byte")
	}
	if !bytes.Equal(installedByPath["project/design-system/manifest.json"], byPath["project/manifest.json"]) {
		t.Fatal("installed manifest.json does not match source")
	}
}

func newStore(t *testing.T) *store.Store {
	t.Helper()
	s, err := store.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Error(err)
		}
	})
	return s
}

func seedArtifact(t *testing.T, s *store.Store, projectID string, typeID types.ArtifactTypeID, title, sessionID string) string {
	t.Helper()
	id := uuid.NewString()
	now := time.Now().UTC().Format(time.RFC3339Nano)
	err := s.WithTx(context.Background(), func(tx *sql.Tx) error {
		if _, err := tx.Exec(
			`INSERT INTO artifacts (id, project_id, type, title, current_version, materialized_version, created_by, created_at, updated_at)
			 VALUES (?, ?, ?, ?, 1, 1, 'local', ?, ?)`,
			id, projectID, string(typeID), title, now, now,
		); err != nil {
			return err
		}
		_, err := tx.Exec(
			`INSERT INTO versions (id, artifact_id, number, kind, message, actor, token_name, agent_label, mcp_session_id, file_count, total_bytes, created_at)
			 VALUES (?, ?, 1, 'create', '', 'user', 'local', '', ?, 0, 0, ?)`,
			uuid.NewString(), id, sessionID, now,
		)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return id
}
