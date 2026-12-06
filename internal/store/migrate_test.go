package store

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/agent-studio/studio/internal/blobstore"
	_ "modernc.org/sqlite"
)

// Exact DDL from git show ccdb577:internal/store/store.go.
const legacyV1Schema = `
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

func TestMigrateV1ToV2Complete(t *testing.T) {
	home := t.TempDir()
	dbPath := filepath.Join(home, "studio.db")
	legacyDB, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := legacyDB.Exec(legacyV1Schema); err != nil {
		t.Fatal(err)
	}

	now := time.Now().UTC().Format(time.RFC3339Nano)

	// 1. Standard zero-copy artifact under <home>/artifacts/<id> with text + binary.
	designID := "legacy-design"
	designRoot := filepath.Join(home, "artifacts", designID)
	if err := os.MkdirAll(filepath.Join(designRoot, "project"), 0o755); err != nil {
		t.Fatal(err)
	}
	binData := make([]byte, 4096)
	if _, err := rand.Read(binData); err != nil {
		t.Fatal(err)
	}
	binPath := filepath.Join(designRoot, "project", "extra.bin")
	if err := os.WriteFile(binPath, binData, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(designRoot, "project", "home.dc.html"), []byte("<h1>Legacy</h1>"), 0o644); err != nil {
		t.Fatal(err)
	}
	past := time.Date(2021, 5, 6, 7, 8, 9, 0, time.UTC)
	if err := os.Chtimes(binPath, past, past); err != nil {
		t.Fatal(err)
	}
	binInfoBefore, err := os.Stat(binPath)
	if err != nil {
		t.Fatal(err)
	}

	// 2. Docs artifact under <home>/artifacts/<id> with a symlink to skip.
	docsID := "legacy-docs"
	docsRoot := filepath.Join(home, "artifacts", docsID)
	if err := os.MkdirAll(filepath.Join(docsRoot, "doc"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(docsRoot, "doc", "doc.json"), []byte(`{"title":"Docs"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("/etc/hosts", filepath.Join(docsRoot, "doc", "linked")); err != nil {
		t.Fatal(err)
	}

	// 3. External root artifact outside <home>/artifacts/<id>.
	extID := "legacy-external"
	extRoot := filepath.Join(t.TempDir(), "custom-location")
	if err := os.MkdirAll(extRoot, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(extRoot, "index.html"), []byte("<html>external</html>"), 0o644); err != nil {
		t.Fatal(err)
	}

	// 4. Artifact whose root_dir is missing on disk.
	goneID := "legacy-gone"
	goneRoot := filepath.Join(home, "artifacts", goneID)

	for _, row := range []struct{ id, typ, title, root string }{
		{designID, "design", "Legacy Design", designRoot},
		{docsID, "docs", "Legacy Docs", docsRoot},
		{extID, "page", "Legacy External", extRoot},
		{goneID, "page", "Legacy Missing", goneRoot},
	} {
		if _, err := legacyDB.Exec(
			`INSERT INTO artifacts (id, type, title, root_dir, design_system_id, session_id, agent_name, created_at, updated_at)
			 VALUES (?, ?, ?, ?, '', 'sess-legacy', 'claude', ?, ?)`,
			row.id, row.typ, row.title, row.root, now, now,
		); err != nil {
			t.Fatal(err)
		}
	}

	// Legacy comments with user, You, and agent authors plus a reply.
	if _, err := legacyDB.Exec(
		`INSERT INTO comments (id, artifact_id, parent_id, author, body, status, anchor_json, session_id, created_at, updated_at)
		 VALUES
		 ('c1', ?, NULL, 'user', 'From user', 'open', NULL, 'sess-legacy', ?, ?),
		 ('c2', ?, 'c1', 'You', 'From You', 'open', NULL, 'sess-legacy', ?, ?),
		 ('c3', ?, 'c1', 'pi', 'From agent', 'resolved', NULL, 'sess-legacy', ?, ?)`,
		designID, now, now, designID, now, now, designID, now, now,
	); err != nil {
		t.Fatal(err)
	}
	if err := legacyDB.Close(); err != nil {
		t.Fatal(err)
	}

	// Open with v2 store -> triggers automatic migration.
	s, err := New(home)
	if err != nil {
		t.Fatalf("migration open failed: %v", err)
	}

	// Verify backup exists and has 4 legacy rows.
	backups, err := filepath.Glob(filepath.Join(home, "backups", "studio-v1-*.db"))
	if err != nil || len(backups) != 1 {
		t.Fatalf("expected 1 backup, got %v (err=%v)", backups, err)
	}
	backupDB, err := sql.Open("sqlite", backups[0])
	if err != nil {
		t.Fatal(err)
	}
	var legacyCount int
	if err := backupDB.QueryRow(`SELECT count(*) FROM artifacts`).Scan(&legacyCount); err != nil {
		t.Fatal(err)
	}
	_ = backupDB.Close()
	if legacyCount != 4 {
		t.Fatalf("backup artifacts count = %d, want 4", legacyCount)
	}

	// Verify migration report.
	reportBytes, err := os.ReadFile(filepath.Join(home, "migrations", "v2-report.json"))
	if err != nil {
		t.Fatal(err)
	}
	var report MigrationReport
	if err := json.Unmarshal(reportBytes, &report); err != nil {
		t.Fatal(err)
	}
	if report.Artifacts != 4 || report.Files != 4 {
		t.Fatalf("report counts = %+v, want artifacts=4 files=4", report)
	}
	if len(report.MissingRoots) != 1 || !strings.Contains(report.MissingRoots[0], goneID) {
		t.Fatalf("missingRoots = %+v", report.MissingRoots)
	}
	if len(report.SkippedSymlinks) != 1 || !strings.Contains(report.SkippedSymlinks[0], "doc/linked") {
		t.Fatalf("skippedSymlinks = %+v", report.SkippedSymlinks)
	}
	if report.Errors == nil || len(report.Errors) != 0 {
		t.Fatalf("errors = %+v", report.Errors)
	}

	// Verify zero-copy left design work tree file untouched (same inode & mtime).
	binInfoAfter, err := os.Stat(binPath)
	if err != nil {
		t.Fatal(err)
	}
	if !os.SameFile(binInfoBefore, binInfoAfter) || !binInfoAfter.ModTime().Equal(binInfoBefore.ModTime()) {
		t.Fatal("zero-copy migration modified existing work tree file")
	}

	// Verify binary blob matches byte-for-byte.
	bs, err := blobstore.New(home)
	if err != nil {
		t.Fatal(err)
	}
	manifest, err := s.LoadVersionManifest(context.Background(), designID, 1)
	if err != nil {
		t.Fatal(err)
	}
	wantBinHash := sha256.Sum256(binData)
	wantBinHex := hex.EncodeToString(wantBinHash[:])
	foundBin := false
	for _, vf := range manifest {
		if vf.Path == "project/extra.bin" {
			foundBin = true
			if vf.BlobSHA256 != wantBinHex {
				t.Fatalf("binary hash = %s, want %s", vf.BlobSHA256, wantBinHex)
			}
			gotBytes, err := bs.ReadBytes(vf.BlobSHA256)
			if err != nil || !bytes.Equal(gotBytes, binData) {
				t.Fatalf("binary blob mismatch: err=%v", err)
			}
		}
	}
	if !foundBin {
		t.Fatal("project/extra.bin missing from migrated manifest")
	}

	// Verify external root materialized into <home>/artifacts/<id> leaving original untouched.
	extMat, err := os.ReadFile(filepath.Join(home, "artifacts", extID, "index.html"))
	if err != nil || string(extMat) != "<html>external</html>" {
		t.Fatalf("external root not materialized: %q %v", extMat, err)
	}
	extOrig, err := os.ReadFile(filepath.Join(extRoot, "index.html"))
	if err != nil || string(extOrig) != "<html>external</html>" {
		t.Fatalf("external original modified: %q %v", extOrig, err)
	}

	// Verify missing root created empty version 1 + empty work tree dir.
	goneManifest, err := s.LoadVersionManifest(context.Background(), goneID, 1)
	if err != nil || len(goneManifest) != 0 {
		t.Fatalf("gone manifest = %+v %v", goneManifest, err)
	}
	if info, err := os.Stat(filepath.Join(home, "artifacts", goneID)); err != nil || !info.IsDir() {
		t.Fatalf("missing root work dir not created: %v", err)
	}

	// Verify docs skipped symlink in manifest.
	docsManifest, err := s.LoadVersionManifest(context.Background(), docsID, 1)
	if err != nil || len(docsManifest) != 1 || docsManifest[0].Path != "doc/doc.json" {
		t.Fatalf("docs manifest = %+v %v", docsManifest, err)
	}

	// Verify comments migration actors and version_number=1.
	comments, err := s.ListComments(designID, true)
	if err != nil || len(comments) != 3 {
		t.Fatalf("migrated comments = %+v %v", comments, err)
	}
	wantActors := map[string]string{"c1": "user", "c2": "user", "c3": "agent"}
	for _, c := range comments {
		if c.VersionNumber != 1 {
			t.Errorf("comment %s version_number = %d, want 1", c.ID, c.VersionNumber)
		}
		if c.Actor != wantActors[c.ID] {
			t.Errorf("comment %s actor = %q, want %q", c.ID, c.Actor, wantActors[c.ID])
		}
		if c.TokenName != "system" {
			t.Errorf("comment %s token_name = %q, want system", c.ID, c.TokenName)
		}
	}

	// Verify sqlite_master DDL has no leftover *_new table references and FKs pass.
	var commentsDDL string
	if err := s.db.QueryRow(`SELECT sql FROM sqlite_master WHERE type='table' AND name='comments'`).Scan(&commentsDDL); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(commentsDDL, "comments_new") || strings.Contains(commentsDDL, "artifacts_new") {
		t.Fatalf("unexpected migrated comments DDL: %s", commentsDDL)
	}
	if !strings.Contains(commentsDDL, `REFERENCES "comments"(id)`) && !strings.Contains(commentsDDL, `REFERENCES comments(id)`) {
		t.Fatalf("migrated comments DDL missing self-reference: %s", commentsDDL)
	}

	// Verify second open does NOT migrate again.
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s2, err := New(home)
	if err != nil {
		t.Fatal(err)
	}
	defer s2.Close()

	backups2, _ := filepath.Glob(filepath.Join(home, "backups", "studio-v1-*.db"))
	if len(backups2) != 1 {
		t.Fatalf("second open created another backup: %v", backups2)
	}
	var versionCount int
	if err := s2.db.QueryRow(`SELECT count(*) FROM versions`).Scan(&versionCount); err != nil {
		t.Fatal(err)
	}
	if versionCount != 4 {
		t.Fatalf("versions count after reopen = %d, want 4", versionCount)
	}
}

func TestFailedMigrationRollsBackToV1(t *testing.T) {
	home := t.TempDir()
	dbPath := filepath.Join(home, "studio.db")
	legacyDB, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := legacyDB.Exec(legacyV1Schema); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	artRoot := filepath.Join(home, "artifacts", "a1")
	if err := os.MkdirAll(artRoot, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(artRoot, "index.html"), []byte("hi"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := legacyDB.Exec(
		`INSERT INTO artifacts (id, type, title, root_dir, design_system_id, session_id, agent_name, created_at, updated_at)
		 VALUES ('a1', 'page', 'A1', ?, '', '', '', ?, ?)`, artRoot, now, now,
	); err != nil {
		t.Fatal(err)
	}
	if err := legacyDB.Close(); err != nil {
		t.Fatal(err)
	}

	injectedErr := errors.New("injected migration failure")
	if _, err := openWithHooks(home, func(*sql.Tx) error { return injectedErr }); !errors.Is(err, injectedErr) {
		t.Fatalf("openWithHooks err = %v, want injectedErr", err)
	}

	// Verify DB is still v1: user_version == 0, artifacts has root_dir and no project_id, no versions table.
	checkDB, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer checkDB.Close()

	var uv int
	if err := checkDB.QueryRow(`PRAGMA user_version`).Scan(&uv); err != nil {
		t.Fatal(err)
	}
	if uv != 0 {
		t.Fatalf("after failed migration user_version = %d, want 0", uv)
	}
	var rootDir string
	if err := checkDB.QueryRow(`SELECT root_dir FROM artifacts WHERE id = 'a1'`).Scan(&rootDir); err != nil {
		t.Fatalf("legacy artifact table damaged after failed migration: %v", err)
	}
	if rootDir != artRoot {
		t.Fatalf("legacy root_dir = %q, want %q", rootDir, artRoot)
	}
	var versionsTable int
	if err := checkDB.QueryRow(`SELECT count(*) FROM sqlite_master WHERE type='table' AND name='versions'`).Scan(&versionsTable); err != nil {
		t.Fatal(err)
	}
	if versionsTable != 0 {
		t.Fatal("versions table exists after rolled-back migration")
	}
	if _, err := os.Stat(filepath.Join(home, "migrations", "v2-report.json")); !os.IsNotExist(err) {
		t.Fatal("v2-report.json was written despite failed migration")
	}
}

func TestMigrateV1ToV2CollidingPaths(t *testing.T) {
	cases := []struct {
		name   string
		first  string
		second string
	}{
		{"ligature_fi", "fi.txt", "\ufb01.txt"},
		{"full_fold_strasse", "STRASSE.txt", "stra\u00dfe.txt"},
		{"nfc_vs_nfd", "caf\u00e9.txt", "cafe\u0301.txt"},
		{"ascii_case", "Notes.txt", "notes.txt"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
			dbPath := filepath.Join(home, "studio.db")
			legacyDB, err := sql.Open("sqlite", dbPath)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := legacyDB.Exec(legacyV1Schema); err != nil {
				t.Fatal(err)
			}

			artID := "legacy-collision"
			artRoot := filepath.Join(home, "artifacts", artID)
			if err := os.MkdirAll(artRoot, 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(artRoot, tc.first), []byte("content-first"), 0o644); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(artRoot, tc.second), []byte("content-second"), 0o644); err != nil {
				t.Fatal(err)
			}

			entries, err := os.ReadDir(artRoot)
			if err != nil {
				t.Fatal(err)
			}
			if len(entries) != 2 {
				_ = legacyDB.Close()
				t.Skipf("filesystem merged colliding filenames %q and %q into %d entry", tc.first, tc.second, len(entries))
			}

			now := time.Now().UTC().Format(time.RFC3339Nano)
			if _, err := legacyDB.Exec(
				`INSERT INTO artifacts (id, type, title, root_dir, design_system_id, session_id, agent_name, created_at, updated_at)
				 VALUES (?, 'page', 'Colliding Legacy', ?, '', '', '', ?, ?)`,
				artID, artRoot, now, now,
			); err != nil {
				t.Fatal(err)
			}
			if err := legacyDB.Close(); err != nil {
				t.Fatal(err)
			}

			s, err := New(home)
			if err != nil {
				t.Fatalf("migration failed on colliding legacy names: %v", err)
			}
			defer s.Close()

			// Determine expected kept/skipped by byte order of actual directory entries.
			kept, skipped := tc.first, tc.second
			if skipped < kept {
				kept, skipped = skipped, kept
			}

			manifest, err := s.LoadVersionManifest(context.Background(), artID, 1)
			if err != nil {
				t.Fatal(err)
			}
			if len(manifest) != 1 || manifest[0].Path != kept {
				t.Fatalf("migrated manifest = %+v, want single kept path %q", manifest, kept)
			}

			reportBytes, err := os.ReadFile(filepath.Join(home, "migrations", "v2-report.json"))
			if err != nil {
				t.Fatal(err)
			}
			var report MigrationReport
			if err := json.Unmarshal(reportBytes, &report); err != nil {
				t.Fatal(err)
			}
			if report.Files != 1 {
				t.Fatalf("report.Files = %d, want 1", report.Files)
			}
			wantReason := "collides with " + kept
			if len(report.Errors) != 1 || report.Errors[0].Path != skipped || report.Errors[0].Reason != wantReason {
				t.Fatalf("report.Errors = %+v, want [{Path:%q Reason:%q}]", report.Errors, skipped, wantReason)
			}
		})
	}
}

func TestFilterMigratedCandidatesCollisions(t *testing.T) {
	candidates := []migrationCandidate{
		{relPath: "caf\u00e9.txt"},    // NFC: bytes c3 a9 (sorts after NFD 65 cc 81)
		{relPath: "cafe\u0301.txt"},   // NFD: bytes 65 cc 81 (kept first in byte order)
		{relPath: "STRASSE.txt"},      // bytes 53 ... (kept)
		{relPath: "stra\u00dfe.txt"},  // bytes 73 ... (skipped)
		{relPath: "\u212a.txt"},       // Kelvin: bytes e2 84 aa (skipped)
		{relPath: "k.txt"},            // ASCII k: bytes 6b (kept)
		{relPath: "e\u0301/x.txt"},    // NFD dir: bytes 65 cc 81 2f (kept)
		{relPath: "\u00e9"},           // NFC file colliding with NFD dir: bytes c3 a9 (skipped)
		{relPath: "ok.txt"},           // non-colliding (kept)
	}
	kept, errs := filterMigratedCandidates("art-1", candidates)
	gotKept := make([]string, len(kept))
	for i, c := range kept {
		gotKept[i] = c.relPath
	}
	wantKept := []string{"STRASSE.txt", "cafe\u0301.txt", "e\u0301/x.txt", "k.txt", "ok.txt"}
	if strings.Join(gotKept, "|") != strings.Join(wantKept, "|") {
		t.Fatalf("kept = %q, want %q", gotKept, wantKept)
	}
	wantErrs := map[string]string{
		"caf\u00e9.txt":   "collides with cafe\u0301.txt",
		"stra\u00dfe.txt": "collides with STRASSE.txt",
		"\u212a.txt":      "collides with k.txt",
		"\u00e9":          "collides with e\u0301/x.txt",
	}
	if len(errs) != len(wantErrs) {
		t.Fatalf("errs = %+v, want %d errors", errs, len(wantErrs))
	}
	for _, e := range errs {
		if want, ok := wantErrs[e.Path]; !ok || e.Reason != want {
			t.Fatalf("unexpected error %+v, want reason %q", e, want)
		}
	}
}
