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
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/artifact-studio/studio/internal/blobstore"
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
		{relPath: "caf\u00e9.txt"},   // NFC: bytes c3 a9 (sorts after NFD 65 cc 81)
		{relPath: "cafe\u0301.txt"},  // NFD: bytes 65 cc 81 (kept first in byte order)
		{relPath: "STRASSE.txt"},     // bytes 53 ... (kept)
		{relPath: "stra\u00dfe.txt"}, // bytes 73 ... (skipped)
		{relPath: "\u212a.txt"},      // Kelvin: bytes e2 84 aa (skipped)
		{relPath: "k.txt"},           // ASCII k: bytes 6b (kept)
		{relPath: "e\u0301/x.txt"},   // NFD dir: bytes 65 cc 81 2f (kept)
		{relPath: "\u00e9"},          // NFC file colliding with NFD dir: bytes c3 a9 (skipped)
		{relPath: "ok.txt"},          // non-colliding (kept)
	}
	kept, errs := filterMigratedCandidateItems(candidates)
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
		if want, ok := wantErrs[e.relPath]; !ok || e.reason != want {
			t.Fatalf("unexpected error %+v, want reason %q", e, want)
		}
	}
}

func collectWorkTreeFiles(t *testing.T, root string) map[string][]byte {
	t.Helper()
	got := make(map[string][]byte)
	err := filepath.WalkDir(root, func(current string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if current == root || entry.IsDir() {
			return nil
		}
		rel, err := filepath.Rel(root, current)
		if err != nil {
			return err
		}
		data, err := os.ReadFile(current)
		if err != nil {
			return err
		}
		got[filepath.ToSlash(rel)] = data
		return nil
	})
	if err != nil {
		t.Fatalf("walk work tree %s: %v", root, err)
	}
	return got
}

func writeLegacyFile(t *testing.T, root, rel string, data []byte) string {
	t.Helper()
	full := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatalf("mkdir for %s: %v", rel, err)
	}
	if err := os.WriteFile(full, data, 0o644); err != nil {
		t.Fatalf("write %s: %v", rel, err)
	}
	return full
}

func createLegacyV1DB(t *testing.T, home string, userVersion int, rows []struct{ id, typ, title, root string }) {
	t.Helper()
	dbPath := filepath.Join(home, "studio.db")
	legacyDB, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer legacyDB.Close()
	if _, err := legacyDB.Exec(legacyV1Schema); err != nil {
		t.Fatal(err)
	}
	if userVersion > 0 {
		if _, err := legacyDB.Exec("PRAGMA user_version = 1"); err != nil {
			t.Fatal(err)
		}
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	for _, row := range rows {
		if _, err := legacyDB.Exec(
			`INSERT INTO artifacts (id, type, title, root_dir, design_system_id, session_id, agent_name, created_at, updated_at)
			 VALUES (?, ?, ?, ?, '', 'sess-legacy', 'claude', ?, ?)`,
			row.id, row.typ, row.title, row.root, now, now,
		); err != nil {
			t.Fatal(err)
		}
	}
}

func TestMigrateV1ToV2QuarantinesTempAndInvalidPaths(t *testing.T) {
	home := t.TempDir()
	artID := "legacy-dirty"
	artRoot := filepath.Join(home, "artifacts", artID)
	extID := "legacy-ext-dirty"
	extRoot := filepath.Join(t.TempDir(), "external-root")

	validFiles := map[string][]byte{
		"index.html":            []byte("<h1>clean</h1>"),
		"project/home.dc.html":  []byte("<main>ok</main>"),
		"project/assets/a.json": []byte(`{"ok":true}`),
	}
	for rel, content := range validFiles {
		writeLegacyFile(t, artRoot, rel, content)
	}
	keepInfoBefore, err := os.Stat(filepath.Join(artRoot, "index.html"))
	if err != nil {
		t.Fatal(err)
	}

	depth17 := strings.Repeat("d/", 16) + "deep.txt"
	quarantinedSpec := map[string]struct {
		content    []byte
		wantReason string
	}{
		".studio-write-123":               {[]byte("partial-write"), "v1 temporary file"},
		"project/.studio-tmp-456":         {[]byte("partial-tmp"), "v1 temporary file"},
		"project/.studio-mcp-789":         {[]byte("partial-mcp"), "v1 temporary file"},
		"nested/sub/.studio-stage-1":      {[]byte("partial-stage"), "v1 temporary file"},
		"frames/.studio-frame-2":          {[]byte("partial-frame"), "v1 temporary file"},
		"project/odd:name.txt":            {[]byte("colon-bytes"), "colon is not allowed"},
		`project/bad\name.txt`:            {[]byte("backslash-bytes"), "backslash is not allowed"},
		"project/ctrl\tname.txt":          {[]byte("control-bytes"), "control characters are not allowed"},
		depth17:                           {[]byte("too-deep-bytes"), "path depth 17 exceeds 16"},
		".studio-x":                       {[]byte("top-level-studio"), "paths starting with .studio are reserved"},
		".studio-dir/inside-reserved.txt": {[]byte("dir-studio"), "paths starting with .studio are reserved"},
	}
	for rel, spec := range quarantinedSpec {
		writeLegacyFile(t, artRoot, rel, spec.content)
	}

	// External root artifact with a leftover file: original directory must stay untouched.
	writeLegacyFile(t, extRoot, "index.html", []byte("<h1>ext</h1>"))
	extLeftoverPath := writeLegacyFile(t, extRoot, ".studio-write-ext", []byte("ext-leftover"))

	createLegacyV1DB(t, home, 1, []struct{ id, typ, title, root string }{
		{artID, "design", "Dirty Design", artRoot},
		{extID, "page", "Dirty External", extRoot},
	})

	s, err := New(home)
	if err != nil {
		t.Fatalf("migration failed: %v", err)
	}
	defer s.Close()

	// Zero-copy artifact must have materialized_version = 1 and preserve valid files untouched.
	art, err := s.Get(artID)
	if err != nil {
		t.Fatal(err)
	}
	if art.CurrentVersion != 1 || art.MaterializedVersion != 1 {
		t.Fatalf("artifact versions = (current=%d, materialized=%d), want (1, 1)", art.CurrentVersion, art.MaterializedVersion)
	}
	keepInfoAfter, err := os.Stat(filepath.Join(artRoot, "index.html"))
	if err != nil {
		t.Fatal(err)
	}
	if !os.SameFile(keepInfoBefore, keepInfoAfter) {
		t.Fatal("zero-copy valid file was rewritten instead of kept in place")
	}

	// Verify v1 manifest contains ONLY the valid files.
	manifest, err := s.LoadVersionManifest(context.Background(), artID, 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(manifest) != len(validFiles) {
		t.Fatalf("manifest has %d files (%+v), want %d", len(manifest), manifest, len(validFiles))
	}
	for _, vf := range manifest {
		if _, ok := validFiles[vf.Path]; !ok {
			t.Fatalf("unexpected path in manifest: %q", vf.Path)
		}
	}

	// Verify work tree strictly matches manifest (all quarantined originals removed).
	workFiles := collectWorkTreeFiles(t, artRoot)
	if len(workFiles) != len(validFiles) {
		t.Fatalf("work tree has %d files, want %d: %v", len(workFiles), len(validFiles), workFiles)
	}
	for rel, wantBytes := range validFiles {
		if !bytes.Equal(workFiles[rel], wantBytes) {
			t.Fatalf("work tree %q = %q, want %q", rel, workFiles[rel], wantBytes)
		}
	}
	// Empty directories left behind by quarantined files should be pruned.
	for _, prunedDir := range []string{"nested", "frames", ".studio-dir", "d"} {
		if _, err := os.Stat(filepath.Join(artRoot, prunedDir)); !os.IsNotExist(err) {
			t.Fatalf("empty dir %q was not pruned: err=%v", prunedDir, err)
		}
	}

	// Verify report entries and quarantine files byte-for-byte.
	reportBytes, err := os.ReadFile(filepath.Join(home, "migrations", "v2-report.json"))
	if err != nil {
		t.Fatal(err)
	}
	var report MigrationReport
	if err := json.Unmarshal(reportBytes, &report); err != nil {
		t.Fatal(err)
	}
	if report.Files != len(validFiles)+1 {
		t.Fatalf("report.Files = %d, want %d", report.Files, len(validFiles)+1)
	}
	errByKey := make(map[string]MigrationError, len(report.Errors))
	for _, e := range report.Errors {
		key := e.ArtifactID + ":" + e.Path
		if _, dup := errByKey[key]; dup {
			t.Fatalf("duplicate report error for %s", key)
		}
		errByKey[key] = e
	}
	if len(report.Errors) != len(quarantinedSpec)+1 {
		t.Fatalf("len(report.Errors) = %d, want %d: %+v", len(report.Errors), len(quarantinedSpec)+1, report.Errors)
	}
	absHome, err := filepath.Abs(home)
	if err != nil {
		t.Fatal(err)
	}
	for rel, spec := range quarantinedSpec {
		e, ok := errByKey[artID+":"+rel]
		if !ok {
			t.Fatalf("missing report error for %s", rel)
		}
		if e.Reason != spec.wantReason {
			t.Fatalf("error reason for %q = %q, want %q", rel, e.Reason, spec.wantReason)
		}
		wantQPath := filepath.Join(absHome, "migrations", "v2-quarantine", artID, filepath.FromSlash(rel))
		if !filepath.IsAbs(e.QuarantinedTo) || e.QuarantinedTo != wantQPath {
			t.Fatalf("quarantinedTo for %q = %q, want %q", rel, e.QuarantinedTo, wantQPath)
		}
		gotBytes, err := os.ReadFile(e.QuarantinedTo)
		if err != nil || !bytes.Equal(gotBytes, spec.content) {
			t.Fatalf("quarantined bytes for %q = (%q, %v), want %q", rel, gotBytes, err, spec.content)
		}
	}

	// Verify external root artifact: original leftover untouched, quarantine copy made, materialized work tree clean.
	extErr, ok := errByKey[extID+":.studio-write-ext"]
	if !ok || extErr.Reason != "v1 temporary file" || extErr.QuarantinedTo == "" {
		t.Fatalf("external leftover error = %+v (ok=%v)", extErr, ok)
	}
	if got, err := os.ReadFile(extErr.QuarantinedTo); err != nil || !bytes.Equal(got, []byte("ext-leftover")) {
		t.Fatalf("external quarantine bytes = (%q, %v)", got, err)
	}
	if got, err := os.ReadFile(extLeftoverPath); err != nil || !bytes.Equal(got, []byte("ext-leftover")) {
		t.Fatalf("external original directory was modified: (%q, %v)", got, err)
	}
	extWorkFiles := collectWorkTreeFiles(t, filepath.Join(home, "artifacts", extID))
	if len(extWorkFiles) != 1 || !bytes.Equal(extWorkFiles["index.html"], []byte("<h1>ext</h1>")) {
		t.Fatalf("external materialized work tree = %v", extWorkFiles)
	}

	// Verify quarantine overwrite on re-run replaces existing copy cleanly.
	overwriteSrc := filepath.Join(t.TempDir(), "updated.bin")
	if err := os.WriteFile(overwriteSrc, []byte("updated-bytes"), 0o644); err != nil {
		t.Fatal(err)
	}
	dest, err := quarantineFile(home, artID, ".studio-write-123", overwriteSrc)
	if err != nil {
		t.Fatalf("quarantineFile overwrite failed: %v", err)
	}
	if got, err := os.ReadFile(dest); err != nil || !bytes.Equal(got, []byte("updated-bytes")) {
		t.Fatalf("overwritten quarantine copy = (%q, %v), want updated-bytes", got, err)
	}
}

func TestMigrateV1ToV2CollisionQuarantine(t *testing.T) {
	// Exercise collision quarantine through partitionAndQuarantineCandidates — the
	// exact helper migrateV1ToV2 calls — using distinct real on-disk files with
	// synthetic colliding relPaths so every collision class runs on macOS APFS
	// without skipping.
	home := t.TempDir()
	srcDir := t.TempDir()
	artID := "art-collision-quarantine"

	mkSrc := func(name, content string) string {
		p := filepath.Join(srcDir, name)
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
		return p
	}

	regularFiles := []migrationCandidate{
		{relPath: "cafe\u0301.txt", diskPath: mkSrc("f1", "kept-nfd")},
		{relPath: "caf\u00e9.txt", diskPath: mkSrc("f2", "dropped-nfc-bytes")},
		{relPath: "Notes.txt", diskPath: mkSrc("f3", "kept-upper")},
		{relPath: "notes.txt", diskPath: mkSrc("f4", "dropped-lower-bytes")},
		{relPath: "STRASSE.txt", diskPath: mkSrc("f5", "kept-strasse")},
		{relPath: "stra\u00dfe.txt", diskPath: mkSrc("f6", "dropped-eszett-bytes")},
		{relPath: "fi.txt", diskPath: mkSrc("f7", "kept-fi")},
		{relPath: "\ufb01.txt", diskPath: mkSrc("f8", "dropped-ligature-bytes")},
		{relPath: "e\u0301/x.txt", diskPath: mkSrc("f9", "kept-dir-child")},
		{relPath: "\u00e9", diskPath: mkSrc("f10", "dropped-file-vs-dir")},
		// Invalid/temp paths must be classified before collision filtering.
		{relPath: "project/.studio-tmp-1", diskPath: mkSrc("f11", "temp-leftover-bytes")},
	}

	kept, quarantined, errs, err := partitionAndQuarantineCandidates(home, artID, regularFiles)
	if err != nil {
		t.Fatalf("partitionAndQuarantineCandidates failed: %v", err)
	}
	gotKept := make([]string, len(kept))
	for i, c := range kept {
		gotKept[i] = c.relPath
	}
	sort.Strings(gotKept)
	wantKept := []string{"Notes.txt", "STRASSE.txt", "cafe\u0301.txt", "e\u0301/x.txt", "fi.txt"}
	if strings.Join(gotKept, "|") != strings.Join(wantKept, "|") {
		t.Fatalf("kept = %v, want %v", gotKept, wantKept)
	}

	wantQuarantined := map[string]struct {
		reason string
		bytes  []byte
	}{
		"caf\u00e9.txt":         {"collides with cafe\u0301.txt", []byte("dropped-nfc-bytes")},
		"notes.txt":             {"collides with Notes.txt", []byte("dropped-lower-bytes")},
		"stra\u00dfe.txt":       {"collides with STRASSE.txt", []byte("dropped-eszett-bytes")},
		"\ufb01.txt":            {"collides with fi.txt", []byte("dropped-ligature-bytes")},
		"\u00e9":                {"collides with e\u0301/x.txt", []byte("dropped-file-vs-dir")},
		"project/.studio-tmp-1": {"v1 temporary file", []byte("temp-leftover-bytes")},
	}
	if len(quarantined) != len(wantQuarantined) || len(errs) != len(wantQuarantined) {
		t.Fatalf("quarantined=%d errs=%d, want %d (%+v)", len(quarantined), len(errs), len(wantQuarantined), errs)
	}
	absHome, err := filepath.Abs(home)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range errs {
		want, ok := wantQuarantined[e.Path]
		if !ok {
			t.Fatalf("unexpected error %+v", e)
		}
		wantDest := filepath.Join(absHome, "migrations", "v2-quarantine", artID, filepath.FromSlash(e.Path))
		if e.ArtifactID != artID || e.Reason != want.reason || !filepath.IsAbs(e.QuarantinedTo) || e.QuarantinedTo != wantDest {
			t.Fatalf("error = %+v, want artifact=%s reason=%q quarantinedTo=%q", e, artID, want.reason, wantDest)
		}
		gotBytes, err := os.ReadFile(e.QuarantinedTo)
		if err != nil || !bytes.Equal(gotBytes, want.bytes) {
			t.Fatalf("quarantined %q = (%q, %v), want %q", e.Path, gotBytes, err, want.bytes)
		}
	}

	// Re-run with updated bytes on a colliding file must overwrite the quarantine copy cleanly.
	if err := os.WriteFile(filepath.Join(srcDir, "f4"), []byte("dropped-lower-v2"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := partitionAndQuarantineCandidates(home, artID, regularFiles); err != nil {
		t.Fatalf("re-run partitionAndQuarantineCandidates failed: %v", err)
	}
	gotUpdated, err := os.ReadFile(filepath.Join(absHome, "migrations", "v2-quarantine", artID, "notes.txt"))
	if err != nil || !bytes.Equal(gotUpdated, []byte("dropped-lower-v2")) {
		t.Fatalf("re-run quarantined notes.txt = (%q, %v), want dropped-lower-v2", gotUpdated, err)
	}
}

func TestMigrateV1ToV2QuarantineCopyFailureAborts(t *testing.T) {
	home := t.TempDir()
	artID := "legacy-abort"
	artRoot := filepath.Join(home, "artifacts", artID)
	validPath := writeLegacyFile(t, artRoot, "index.html", []byte("<h1>stay-intact</h1>"))
	leftoverPath := writeLegacyFile(t, artRoot, ".studio-write-abort", []byte("must-stay-untouched"))

	createLegacyV1DB(t, home, 1, []struct{ id, typ, title, root string }{
		{artID, "page", "Abort On Quarantine Failure", artRoot},
	})

	// Block quarantine directory creation by pre-creating <home>/migrations/v2-quarantine as a regular file.
	migrationsDir := filepath.Join(home, "migrations")
	if err := os.MkdirAll(migrationsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	blocker := filepath.Join(migrationsDir, "v2-quarantine")
	if err := os.WriteFile(blocker, []byte("not-a-directory"), 0o644); err != nil {
		t.Fatal(err)
	}

	if _, err := New(home); err == nil {
		t.Fatal("New(home) succeeded despite blocked quarantine directory; want error")
	}

	// Verify DB rolled back and stayed at user_version = 1 with legacy schema intact.
	checkDB, err := sql.Open("sqlite", filepath.Join(home, "studio.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer checkDB.Close()

	var uv int
	if err := checkDB.QueryRow(`PRAGMA user_version`).Scan(&uv); err != nil {
		t.Fatal(err)
	}
	if uv != 1 {
		t.Fatalf("PRAGMA user_version after quarantine failure = %d, want 1", uv)
	}
	var rootDir string
	if err := checkDB.QueryRow(`SELECT root_dir FROM artifacts WHERE id = ?`, artID).Scan(&rootDir); err != nil {
		t.Fatalf("legacy artifacts table damaged: %v", err)
	}
	if rootDir != artRoot {
		t.Fatalf("legacy root_dir = %q, want %q", rootDir, artRoot)
	}
	var versionsTable int
	if err := checkDB.QueryRow(`SELECT count(*) FROM sqlite_master WHERE type='table' AND name='versions'`).Scan(&versionsTable); err != nil {
		t.Fatal(err)
	}
	if versionsTable != 0 {
		t.Fatal("versions table exists after aborted migration")
	}
	if _, err := os.Stat(filepath.Join(migrationsDir, "v2-report.json")); !os.IsNotExist(err) {
		t.Fatal("v2-report.json was written despite aborted migration")
	}

	// Verify all originals are untouched byte-for-byte.
	if got, err := os.ReadFile(validPath); err != nil || !bytes.Equal(got, []byte("<h1>stay-intact</h1>")) {
		t.Fatalf("valid original modified: (%q, %v)", got, err)
	}
	if got, err := os.ReadFile(leftoverPath); err != nil || !bytes.Equal(got, []byte("must-stay-untouched")) {
		t.Fatalf("leftover original modified: (%q, %v)", got, err)
	}

	// Removing the blocker allows a subsequent migration retry to succeed cleanly.
	_ = checkDB.Close()
	if err := os.Remove(blocker); err != nil {
		t.Fatal(err)
	}
	s, err := New(home)
	if err != nil {
		t.Fatalf("retry migration after removing blocker failed: %v", err)
	}
	defer s.Close()
	if got, err := os.ReadFile(filepath.Join(home, "migrations", "v2-quarantine", artID, ".studio-write-abort")); err != nil || !bytes.Equal(got, []byte("must-stay-untouched")) {
		t.Fatalf("retried quarantine copy = (%q, %v)", got, err)
	}
}

func TestMigrateV1ToV2RemovalFailureLeavesRepairPending(t *testing.T) {
	home := t.TempDir()
	artID := "legacy-readonly-parent"
	artRoot := filepath.Join(home, "artifacts", artID)
	writeLegacyFile(t, artRoot, "index.html", []byte("<h1>ok</h1>"))
	lockedFile := writeLegacyFile(t, artRoot, "locked/.studio-tmp-999", []byte("stuck-temp-bytes"))
	lockedDir := filepath.Dir(lockedFile)

	createLegacyV1DB(t, home, 1, []struct{ id, typ, title, root string }{
		{artID, "page", "Readonly Parent", artRoot},
	})

	if err := os.Chmod(lockedDir, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(lockedDir, 0o755) })

	s, err := New(home)
	if err != nil {
		t.Fatalf("migration should succeed despite post-commit removal failure: %v", err)
	}
	defer s.Close()

	// Artifact must remain at materialized_version = 0 so startup RepairAll rebuilds it.
	art, err := s.Get(artID)
	if err != nil {
		t.Fatal(err)
	}
	if art.CurrentVersion != 1 || art.MaterializedVersion != 0 {
		t.Fatalf("artifact versions = (current=%d, materialized=%d), want (1, 0)", art.CurrentVersion, art.MaterializedVersion)
	}

	// Quarantine copy must be present byte-for-byte.
	qPath := filepath.Join(home, "migrations", "v2-quarantine", artID, "locked", ".studio-tmp-999")
	if got, err := os.ReadFile(qPath); err != nil || !bytes.Equal(got, []byte("stuck-temp-bytes")) {
		t.Fatalf("quarantine copy = (%q, %v), want stuck-temp-bytes", got, err)
	}

	// Report must be written and contain both the quarantine entry and the removal failure.
	reportBytes, err := os.ReadFile(filepath.Join(home, "migrations", "v2-report.json"))
	if err != nil {
		t.Fatalf("v2-report.json not written: %v", err)
	}
	var report MigrationReport
	if err := json.Unmarshal(reportBytes, &report); err != nil {
		t.Fatal(err)
	}
	var sawQuarantine, sawRemovalErr bool
	for _, e := range report.Errors {
		if e.ArtifactID == artID && e.Path == "locked/.studio-tmp-999" {
			if e.QuarantinedTo != "" && e.Reason == "v1 temporary file" {
				sawQuarantine = true
			}
			if e.QuarantinedTo == "" && strings.Contains(e.Reason, "remove quarantined original") {
				sawRemovalErr = true
			}
		}
	}
	if !sawQuarantine || !sawRemovalErr {
		t.Fatalf("report.Errors missing expected entries (quarantine=%v removal=%v): %+v", sawQuarantine, sawRemovalErr, report.Errors)
	}
}

func TestMigrateV1ToV2PostCommitMaterializeFailureWritesReport(t *testing.T) {
	home := t.TempDir()
	extID := "legacy-ext-blocked-workdir"
	extRoot := filepath.Join(t.TempDir(), "external-src")
	writeLegacyFile(t, extRoot, "index.html", []byte("<h1>external</h1>"))

	// Block post-commit materialization by placing a regular file where <home>/artifacts/<extID> must be created.
	if err := os.MkdirAll(filepath.Join(home, "artifacts"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, "artifacts", extID), []byte("blocker"), 0o644); err != nil {
		t.Fatal(err)
	}

	createLegacyV1DB(t, home, 1, []struct{ id, typ, title, root string }{
		{extID, "page", "Blocked External Materialize", extRoot},
	})

	s, err := New(home)
	if err != nil {
		t.Fatalf("migration must not fail after commit when post-commit materialization fails: %v", err)
	}
	defer s.Close()

	art, err := s.Get(extID)
	if err != nil {
		t.Fatal(err)
	}
	if art.CurrentVersion != 1 || art.MaterializedVersion != 0 {
		t.Fatalf("artifact versions = (current=%d, materialized=%d), want (1, 0)", art.CurrentVersion, art.MaterializedVersion)
	}

	reportBytes, err := os.ReadFile(filepath.Join(home, "migrations", "v2-report.json"))
	if err != nil {
		t.Fatalf("v2-report.json not written: %v", err)
	}
	var report MigrationReport
	if err := json.Unmarshal(reportBytes, &report); err != nil {
		t.Fatal(err)
	}
	var sawMatErr bool
	for _, e := range report.Errors {
		if e.ArtifactID == extID && strings.Contains(e.Reason, "materialize artifact") {
			sawMatErr = true
		}
	}
	if !sawMatErr {
		t.Fatalf("report.Errors missing materialization failure: %+v", report.Errors)
	}
}

func TestMigrateV2ToV3SharesTable(t *testing.T) {
	home := t.TempDir()
	dbPath := filepath.Join(home, "studio.db")
	v2DB, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := v2DB.Exec(schemaV2DDL); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	if _, err := v2DB.Exec(
		`INSERT INTO projects (id, slug, name, description, design_system_id, created_by, created_at, updated_at)
		 VALUES ('p1', 'default', 'Default', '', NULL, 'system', ?, ?)`, now, now,
	); err != nil {
		t.Fatal(err)
	}
	if _, err := v2DB.Exec(
		`INSERT INTO artifacts (id, project_id, type, title, current_version, materialized_version, created_by, created_at, updated_at)
		 VALUES ('art-v2', 'p1', 'whiteboard', 'V2 Board', 1, 1, 'admin', ?, ?)`, now, now,
	); err != nil {
		t.Fatal(err)
	}
	if _, err := v2DB.Exec(`PRAGMA user_version = 2`); err != nil {
		t.Fatal(err)
	}
	if err := v2DB.Close(); err != nil {
		t.Fatal(err)
	}

	s, err := New(home)
	if err != nil {
		t.Fatalf("migrate v2->v3 failed: %v", err)
	}
	defer s.Close()

	var uv int
	if err := s.db.QueryRow(`PRAGMA user_version`).Scan(&uv); err != nil {
		t.Fatal(err)
	}
	if uv != SchemaVersion {
		t.Fatalf("user_version after v2->v3 migration = %d, want %d", uv, SchemaVersion)
	}

	// Existing v2 artifact is preserved.
	art, err := s.Get("art-v2")
	if err != nil {
		t.Fatalf("existing artifact lost after v2->v3 migration: %v", err)
	}
	if art.Title != "V2 Board" {
		t.Fatalf("artifact title = %q, want V2 Board", art.Title)
	}

	// Shares table exists with all required columns and works for inserts.
	for _, col := range []string{"id", "artifact_id", "token_hash", "token_hint", "label", "created_by", "created_at", "expires_at", "revoked_at", "kind"} {
		has, err := s.tableHasColumn("shares", col)
		if err != nil {
			t.Fatal(err)
		}
		if !has {
			t.Fatalf("shares table missing column %q", col)
		}
	}

	sum := sha256.Sum256([]byte("migrated-token"))
	err = s.CreateShare(context.Background(), ShareRow{
		ID:         "share-1",
		ArtifactID: "art-v2",
		TokenHash:  hex.EncodeToString(sum[:]),
		TokenHint:  "oken",
		Label:      "Review",
		CreatedBy:  "admin",
		CreatedAt:  time.Now().UTC(),
	})
	if err != nil {
		t.Fatalf("CreateShare after v2->v3 migration failed: %v", err)
	}

	// Reopening is idempotent.
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s2, err := New(home)
	if err != nil {
		t.Fatalf("reopen v3 store failed: %v", err)
	}
	defer s2.Close()
	shares, err := s2.ListShares(context.Background(), "art-v2")
	if err != nil || len(shares) != 1 || shares[0].ID != "share-1" {
		t.Fatalf("ListShares after reopen = %+v, err=%v", shares, err)
	}
	if shares[0].Kind != ShareKindView {
		t.Fatalf("share kind after v2->v4 migration = %q, want %q", shares[0].Kind, ShareKindView)
	}
}

func TestMigrateV3ToV4ShareKindColumn(t *testing.T) {
	home := t.TempDir()
	dbPath := filepath.Join(home, "studio.db")
	v3DB, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := v3DB.Exec(schemaV2DDL); err != nil {
		t.Fatal(err)
	}
	if _, err := v3DB.Exec(schemaV3SharesDDL); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	if _, err := v3DB.Exec(
		`INSERT INTO projects (id, slug, name, description, design_system_id, created_by, created_at, updated_at)
		 VALUES ('p1', 'default', 'Default', '', NULL, 'system', ?, ?)`, now, now,
	); err != nil {
		t.Fatal(err)
	}
	if _, err := v3DB.Exec(
		`INSERT INTO artifacts (id, project_id, type, title, current_version, materialized_version, created_by, created_at, updated_at)
		 VALUES ('art-v3', 'p1', 'whiteboard', 'V3 Board', 1, 1, 'admin', ?, ?)`, now, now,
	); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256([]byte("v3-token"))
	if _, err := v3DB.Exec(
		`INSERT INTO shares (id, artifact_id, token_hash, token_hint, label, created_by, created_at)
		 VALUES ('share-v3', 'art-v3', ?, 'oken', 'Legacy', 'admin', ?)`,
		hex.EncodeToString(sum[:]), now,
	); err != nil {
		t.Fatal(err)
	}
	if _, err := v3DB.Exec(`PRAGMA user_version = 3`); err != nil {
		t.Fatal(err)
	}
	if err := v3DB.Close(); err != nil {
		t.Fatal(err)
	}

	s, err := New(home)
	if err != nil {
		t.Fatalf("migrate v3->v4 failed: %v", err)
	}
	defer s.Close()

	var uv int
	if err := s.db.QueryRow(`PRAGMA user_version`).Scan(&uv); err != nil {
		t.Fatal(err)
	}
	if uv != 4 {
		t.Fatalf("user_version after v3->v4 migration = %d, want 4", uv)
	}

	shares, err := s.ListShares(context.Background(), "art-v3")
	if err != nil || len(shares) != 1 {
		t.Fatalf("ListShares after v3->v4 migration = %+v, err=%v", shares, err)
	}
	if shares[0].Kind != ShareKindView {
		t.Fatalf("pre-migration share kind = %q, want default %q", shares[0].Kind, ShareKindView)
	}

	// The CHECK constraint rejects kinds outside the closed vocabulary.
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(
		`INSERT INTO shares (id, artifact_id, token_hash, token_hint, label, created_by, created_at, kind)
		 VALUES ('share-bogus', 'art-v3', 'x', 'x', '', 'admin', ?, 'bogus')`, now,
	); err == nil {
		t.Fatal("expected CHECK constraint to reject kind 'bogus'")
	}
}
