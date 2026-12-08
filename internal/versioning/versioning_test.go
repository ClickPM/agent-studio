package versioning_test

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/artifact-studio/studio/internal/blobstore"
	"github.com/artifact-studio/studio/internal/store"
	"github.com/artifact-studio/studio/internal/types"
	"github.com/artifact-studio/studio/internal/versioning"
	_ "modernc.org/sqlite"
)

var testPrincipal = versioning.Principal{
	TokenName:  "local",
	Actor:      "user",
	AgentLabel: "test-agent/1.0",
}

func newTestService(t *testing.T, limits versioning.Limits) (*versioning.Service, *store.Store, string) {
	t.Helper()
	home := t.TempDir()
	s, err := store.New(home)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	bs, err := blobstore.New(home)
	if err != nil {
		t.Fatal(err)
	}
	svc, err := versioning.New(versioning.Config{Store: s, Blobs: bs, Limits: limits})
	if err != nil {
		t.Fatal(err)
	}
	return svc, s, home
}

func TestValidatePathTable(t *testing.T) {
	seg16 := strings.Repeat("a/", 15) + "f.txt"
	seg17 := strings.Repeat("a/", 16) + "f.txt"
	bytes512 := strings.Repeat("x", 512)
	bytes513 := strings.Repeat("x", 513)

	cases := []struct {
		name string
		path string
		ok   bool
	}{
		{"simple", "project/home.dc.html", true},
		{"dotfile_allowed", ".artifact.json", true},
		{"depth_16", seg16, true},
		{"len_512", bytes512, true},
		{"empty", "", false},
		{"leading_slash", "/etc/passwd", false},
		{"trailing_slash", "project/", false},
		{"dot_segment", "project/./dot.txt", false},
		{"dot_only", ".", false},
		{"dotdot_root", "../escape.txt", false},
		{"dotdot_nested", "project/../../escape.txt", false},
		{"empty_segment", "project//double.txt", false},
		{"backslash", `project\evil.txt`, false},
		{"colon_drive", "C:evil.txt", false},
		{"colon_stream", "project/file:stream", false},
		{"nul_char", "project/a\x00b.txt", false},
		{"newline_char", "project/a\nb.txt", false},
		{"tab_char", "project/a\tb.txt", false},
		{"del_char", "project/a\x7fb.txt", false},
		{"reserved_studio_dir", ".studio/x", false},
		{"reserved_studio_root", ".studio", false},
		{"reserved_studio_upper", ".STUDIO/secret", false},
		{"depth_17", seg17, false},
		{"len_513", bytes513, false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := versioning.ValidatePath(tc.path)
			if tc.ok && err != nil {
				t.Fatalf("ValidatePath(%q) = %v, want nil", tc.path, err)
			}
			if !tc.ok {
				var unsafe *versioning.UnsafePathError
				if !errors.As(err, &unsafe) {
					t.Fatalf("ValidatePath(%q) = %v, want *UnsafePathError", tc.path, err)
				}
			}
		})
	}
}

func TestCaseCollisionAndFileDirCollision(t *testing.T) {
	svc, _, _ := newTestService(t, versioning.Limits{})
	ctx := context.Background()

	created, err := svc.Commit(ctx, versioning.CommitRequest{
		Kind:      "create",
		Principal: testPrincipal,
		Create:    &versioning.CreateSpec{Type: types.TypePage, Title: "Collision Test"},
		Changes:   []versioning.Change{{Path: "project/notes.txt", Content: []byte("hello")}},
	})
	if err != nil {
		t.Fatal(err)
	}
	id := created.Artifact.ID

	// Case-folding collision against existing manifest entry.
	_, err = svc.Commit(ctx, versioning.CommitRequest{
		ArtifactID: id,
		Kind:       "file",
		Principal:  testPrincipal,
		Changes:    []versioning.Change{{Path: "project/NOTES.txt", Content: []byte("clash")}},
	})
	var unsafe *versioning.UnsafePathError
	if !errors.As(err, &unsafe) {
		t.Fatalf("case collision err = %v, want *UnsafePathError", err)
	}

	// Case-folding collision within the same commit.
	_, err = svc.Commit(ctx, versioning.CommitRequest{
		ArtifactID: id,
		Kind:       "file",
		Principal:  testPrincipal,
		Changes: []versioning.Change{
			{Path: "a/One.txt", Content: []byte("1")},
			{Path: "a/one.txt", Content: []byte("2")},
		},
	})
	if !errors.As(err, &unsafe) {
		t.Fatalf("intra-commit case collision err = %v, want *UnsafePathError", err)
	}

	// File vs directory prefix collision.
	_, err = svc.Commit(ctx, versioning.CommitRequest{
		ArtifactID: id,
		Kind:       "file",
		Principal:  testPrincipal,
		Changes:    []versioning.Change{{Path: "project/notes.txt/child.txt", Content: []byte("clash")}},
	})
	if !errors.As(err, &unsafe) {
		t.Fatalf("file/dir collision err = %v, want *UnsafePathError", err)
	}

	// Simultaneous delete + add (case-only rename) succeeds cleanly.
	renamed, err := svc.Commit(ctx, versioning.CommitRequest{
		ArtifactID: id,
		Kind:       "file",
		Principal:  testPrincipal,
		Changes: []versioning.Change{
			{Path: "project/notes.txt", Delete: true},
			{Path: "project/NOTES.txt", Content: []byte("renamed")},
		},
	})
	if err != nil {
		t.Fatalf("case-only rename failed: %v", err)
	}
	if renamed.Version.Number != 2 {
		t.Fatalf("renamed version = %d, want 2", renamed.Version.Number)
	}
	data, _, err := svc.ReadFile(ctx, id, 0, "project/NOTES.txt")
	if err != nil || string(data) != "renamed" {
		t.Fatalf("ReadFile after rename = (%q, %v)", data, err)
	}
}

func TestCommitUnchangedConflictRollbackAndDiff(t *testing.T) {
	svc, _, home := newTestService(t, versioning.Limits{})
	ctx := context.Background()

	var events []*versioning.CommitResult
	svc.SetOnCommit(func(res *versioning.CommitResult) {
		events = append(events, res)
	})

	// v1: create
	v1, err := svc.Commit(ctx, versioning.CommitRequest{
		Kind:      "create",
		Principal: testPrincipal,
		Create:    &versioning.CreateSpec{Type: types.TypePage, Title: "History Test"},
		Changes: []versioning.Change{
			{Path: "index.html", Content: []byte("<h1>v1</h1>")},
			{Path: "assets/logo.txt", Content: []byte("logo-v1")},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	id := v1.Artifact.ID
	if v1.Unchanged || v1.Version.Number != 1 || len(events) != 1 {
		t.Fatalf("v1 = %+v events=%d", v1, len(events))
	}

	// Unchanged commit creates no version and fires no event.
	unchanged, err := svc.Commit(ctx, versioning.CommitRequest{
		ArtifactID: id,
		Kind:       "file",
		Principal:  testPrincipal,
		Changes:    []versioning.Change{{Path: "index.html", Content: []byte("<h1>v1</h1>")}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !unchanged.Unchanged || unchanged.Version.Number != 1 || len(events) != 1 {
		t.Fatalf("unchanged = %+v events=%d", unchanged, len(events))
	}

	// BaseVersion conflict returns typed ConflictError carrying current version.
	stale := 0
	_, err = svc.Commit(ctx, versioning.CommitRequest{
		ArtifactID:  id,
		BaseVersion: &stale,
		Kind:        "file",
		Principal:   testPrincipal,
		Changes:     []versioning.Change{{Path: "index.html", Content: []byte("<h1>stale</h1>")}},
	})
	var conflict *versioning.ConflictError
	if !errors.As(err, &conflict) || conflict.Current != 1 {
		t.Fatalf("conflict err = %v, want ConflictError{Current:1}", err)
	}

	// Missing blob reference returns typed BlobMissingError.
	_, err = svc.Commit(ctx, versioning.CommitRequest{
		ArtifactID: id,
		Kind:       "file",
		Principal:  testPrincipal,
		Changes:    []versioning.Change{{Path: "missing.bin", BlobSHA256: strings.Repeat("0", 64)}},
	})
	var blobMissing *versioning.BlobMissingError
	if !errors.As(err, &blobMissing) {
		t.Fatalf("missing blob err = %v, want *BlobMissingError", err)
	}

	// v2: modify index.html, delete assets/logo.txt (pruning empty assets dir), add sub/note.md.
	base1 := 1
	v2, err := svc.Commit(ctx, versioning.CommitRequest{
		ArtifactID:  id,
		BaseVersion: &base1,
		Kind:        "file",
		Principal:   testPrincipal,
		Changes: []versioning.Change{
			{Path: "index.html", Content: []byte("<h1>v2</h1>")},
			{Path: "assets/logo.txt", Delete: true},
			{Path: "sub/note.md", Content: []byte("added")},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if v2.Unchanged || v2.Version.Number != 2 {
		t.Fatalf("v2 = %+v", v2)
	}
	// Empty assets directory should have been pruned by incremental materializer.
	if _, err := os.Stat(filepath.Join(home, "artifacts", id, "assets")); !os.IsNotExist(err) {
		t.Fatalf("empty directory assets was not pruned: %v", err)
	}

	// Diff v1 -> v2.
	diff, err := svc.Diff(ctx, id, 1, 2)
	if err != nil {
		t.Fatal(err)
	}
	if len(diff.Added) != 1 || diff.Added[0].Path != "sub/note.md" {
		t.Fatalf("diff.Added = %+v", diff.Added)
	}
	if len(diff.Deleted) != 1 || diff.Deleted[0].Path != "assets/logo.txt" {
		t.Fatalf("diff.Deleted = %+v", diff.Deleted)
	}
	if len(diff.Modified) != 1 || diff.Modified[0].Path != "index.html" {
		t.Fatalf("diff.Modified = %+v", diff.Modified)
	}

	// Rollback to v1 creates v3 with restored_from=1 and manifest equal to v1.
	base2 := 2
	v3, err := svc.Rollback(ctx, id, 1, &base2, testPrincipal, "restore initial")
	if err != nil {
		t.Fatal(err)
	}
	if v3.Unchanged || v3.Version.Number != 3 || v3.Version.Kind != "rollback" {
		t.Fatalf("v3 = %+v", v3)
	}
	if v3.Version.RestoredFrom == nil || *v3.Version.RestoredFrom != 1 {
		t.Fatalf("v3.RestoredFrom = %v, want 1", v3.Version.RestoredFrom)
	}
	m1, err := svc.Manifest(ctx, id, 1)
	if err != nil {
		t.Fatal(err)
	}
	m3, err := svc.Manifest(ctx, id, 3)
	if err != nil {
		t.Fatal(err)
	}
	if len(m1) != len(m3) || m1[0] != m3[0] || m1[1] != m3[1] {
		t.Fatalf("v3 manifest %+v != v1 manifest %+v", m3, m1)
	}
	diskHTML, err := os.ReadFile(filepath.Join(home, "artifacts", id, "index.html"))
	if err != nil || string(diskHTML) != "<h1>v1</h1>" {
		t.Fatalf("work tree after rollback = (%q, %v)", diskHTML, err)
	}
	if _, err := os.Stat(filepath.Join(home, "artifacts", id, "sub", "note.md")); !os.IsNotExist(err) {
		t.Fatal("deleted file sub/note.md still on disk after rollback")
	}

	// Historical ReadFile still serves v2 bytes from blobs.
	v2HTML, _, err := svc.ReadFile(ctx, id, 2, "index.html")
	if err != nil || string(v2HTML) != "<h1>v2</h1>" {
		t.Fatalf("historical ReadFile(v2) = (%q, %v)", v2HTML, err)
	}
}

func TestFullRebuildMaterializationAndEmptyVersionDir(t *testing.T) {
	svc, s, home := newTestService(t, versioning.Limits{})
	ctx := context.Background()

	// Empty artifact must still materialize an existing empty directory.
	empty, err := svc.Commit(ctx, versioning.CommitRequest{
		Kind:      "create",
		Principal: testPrincipal,
		Create:    &versioning.CreateSpec{Type: types.TypePage, Title: "Empty"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(filepath.Join(home, "artifacts", empty.Artifact.ID)); err != nil || !info.IsDir() {
		t.Fatalf("empty artifact work dir missing: %v", err)
	}

	// Create populated artifact, corrupt work tree, mark materialized_version=0, run RepairAll.
	created, err := svc.Commit(ctx, versioning.CommitRequest{
		Kind:      "create",
		Principal: testPrincipal,
		Create:    &versioning.CreateSpec{Type: types.TypePage, Title: "Repair"},
		Changes: []versioning.Change{
			{Path: "index.html", Content: []byte("<h1>good</h1>")},
			{Path: "nested/a.txt", Content: []byte("alpha")},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	workDir := filepath.Join(home, "artifacts", created.Artifact.ID)
	if err := os.Remove(filepath.Join(workDir, "index.html")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(workDir, "nested", "a.txt"), []byte("corrupted"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(workDir, "stray.txt"), []byte("junk"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(workDir, "straydir"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(workDir, "straydir", "junk.txt"), []byte("junk"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := s.UpdateMaterializedVersion(ctx, created.Artifact.ID, 0); err != nil {
		t.Fatal(err)
	}

	if err := svc.RepairAll(ctx); err != nil {
		t.Fatal(err)
	}
	gotIndex, err := os.ReadFile(filepath.Join(workDir, "index.html"))
	if err != nil || string(gotIndex) != "<h1>good</h1>" {
		t.Fatalf("repaired index.html = (%q, %v)", gotIndex, err)
	}
	gotNested, err := os.ReadFile(filepath.Join(workDir, "nested", "a.txt"))
	if err != nil || string(gotNested) != "alpha" {
		t.Fatalf("repaired nested/a.txt = (%q, %v)", gotNested, err)
	}
	if _, err := os.Stat(filepath.Join(workDir, "stray.txt")); !os.IsNotExist(err) {
		t.Fatal("stray.txt remained after full rebuild")
	}
	if _, err := os.Stat(filepath.Join(workDir, "straydir")); !os.IsNotExist(err) {
		t.Fatal("straydir remained after full rebuild")
	}
	reloaded, err := s.Get(created.Artifact.ID)
	if err != nil || reloaded.MaterializedVersion != 1 {
		t.Fatalf("reloaded materialized_version = %+v %v", reloaded, err)
	}
}

func TestVersionLimitsEnforced(t *testing.T) {
	svc, _, _ := newTestService(t, versioning.Limits{MaxVersionFiles: 2, MaxVersionBytes: 10})
	ctx := context.Background()

	var tooLarge *versioning.TooLargeError
	_, err := svc.Commit(ctx, versioning.CommitRequest{
		Kind:      "create",
		Principal: testPrincipal,
		Create:    &versioning.CreateSpec{Type: types.TypePage, Title: "Too Many Files"},
		Changes: []versioning.Change{
			{Path: "a.txt", Content: []byte("1")},
			{Path: "b.txt", Content: []byte("2")},
			{Path: "c.txt", Content: []byte("3")},
		},
	})
	if !errors.As(err, &tooLarge) {
		t.Fatalf("too many files err = %v, want *TooLargeError", err)
	}

	_, err = svc.Commit(ctx, versioning.CommitRequest{
		Kind:      "create",
		Principal: testPrincipal,
		Create:    &versioning.CreateSpec{Type: types.TypePage, Title: "Too Many Bytes"},
		Changes: []versioning.Change{
			{Path: "a.txt", Content: bytes.Repeat([]byte("a"), 6)},
			{Path: "b.txt", Content: bytes.Repeat([]byte("b"), 6)},
		},
	})
	if !errors.As(err, &tooLarge) {
		t.Fatalf("too many bytes err = %v, want *TooLargeError", err)
	}
}

func TestConcurrentCommitsNoLostUpdates(t *testing.T) {
	svc, s, home := newTestService(t, versioning.Limits{})
	ctx := context.Background()

	created, err := svc.Commit(ctx, versioning.CommitRequest{
		Kind:      "create",
		Principal: testPrincipal,
		Create:    &versioning.CreateSpec{Type: types.TypePage, Title: "Concurrent"},
		Changes:   []versioning.Change{{Path: "index.html", Content: []byte("base")}},
	})
	if err != nil {
		t.Fatal(err)
	}
	id := created.Artifact.ID

	const workers = 24
	var wg sync.WaitGroup
	errs := make(chan error, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(n int) {
			defer wg.Done()
			_, err := svc.Commit(ctx, versioning.CommitRequest{
				ArtifactID: id,
				Kind:       "file",
				Principal:  testPrincipal,
				Changes: []versioning.Change{
					{Path: fmt.Sprintf("par/%02d.txt", n), Content: []byte(fmt.Sprintf("worker-%02d", n))},
				},
			})
			if err != nil {
				errs <- err
			}
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}

	artifact, err := s.Get(id)
	if err != nil {
		t.Fatal(err)
	}
	wantHead := 1 + workers
	if artifact.CurrentVersion != wantHead || artifact.MaterializedVersion != wantHead {
		t.Fatalf("head=%d materialized=%d, want %d", artifact.CurrentVersion, artifact.MaterializedVersion, wantHead)
	}

	versions, err := s.ListVersions(ctx, id, 0, 0)
	if err != nil || len(versions) != wantHead {
		t.Fatalf("versions count = %d (err=%v), want %d", len(versions), err, wantHead)
	}
	for idx, vr := range versions {
		wantNum := wantHead - idx
		if vr.Number != wantNum {
			t.Fatalf("non-contiguous version at idx %d: got %d, want %d", idx, vr.Number, wantNum)
		}
	}

	manifest, err := svc.Manifest(ctx, id, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(manifest) != 1+workers {
		t.Fatalf("HEAD manifest has %d files, want %d", len(manifest), 1+workers)
	}
	for i := 0; i < workers; i++ {
		rel := fmt.Sprintf("par/%02d.txt", i)
		disk, err := os.ReadFile(filepath.Join(home, "artifacts", id, filepath.FromSlash(rel)))
		if err != nil || string(disk) != fmt.Sprintf("worker-%02d", i) {
			t.Fatalf("disk %s = (%q, %v)", rel, disk, err)
		}
	}
}

func TestUnicodeNormalizationAndCaseFoldingCollisions(t *testing.T) {
	const (
		cafeNFC = "caf\u00e9.txt"
		cafeNFD = "cafe\u0301.txt"
		eNFC    = "\u00e9"
		eNFD    = "e\u0301"
	)
	cases := []struct {
		name     string
		initial  string
		conflict string
	}{
		{"nfc_then_nfd", cafeNFC, cafeNFD},
		{"nfd_then_nfc", cafeNFD, cafeNFC},
		{"kelvin_vs_k", "\u212a.txt", "k.txt"},
		{"k_vs_kelvin", "k.txt", "\u212a.txt"},
		{"strasse_upper_vs_eszett", "STRASSE.txt", "stra\u00dfe.txt"},
		{"eszett_vs_strasse_upper", "stra\u00dfe.txt", "STRASSE.txt"},
		{"dir_nfc_vs_file_nfd", eNFC + "/x.txt", eNFD},
		{"file_nfd_vs_dir_nfc", eNFD, eNFC + "/x.txt"},
		{"ancestor_dir_nfc_vs_nfd", eNFC + "/a.txt", eNFD + "/b.txt"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			svc, s, _ := newTestService(t, versioning.Limits{})
			ctx := context.Background()

			created, err := svc.Commit(ctx, versioning.CommitRequest{
				Kind:      "create",
				Principal: testPrincipal,
				Create:    &versioning.CreateSpec{Type: types.TypePage, Title: "Unicode Collision " + tc.name},
				Changes:   []versioning.Change{{Path: tc.initial, Content: []byte("first")}},
			})
			if err != nil {
				t.Fatalf("initial commit(%q) failed: %v", tc.initial, err)
			}
			id := created.Artifact.ID

			// Verify original path was stored verbatim without rewriting.
			manifest, err := svc.Manifest(ctx, id, 1)
			if err != nil {
				t.Fatal(err)
			}
			if len(manifest) != 1 || manifest[0].Path != tc.initial {
				t.Fatalf("stored path = %+v, want verbatim %q", manifest, tc.initial)
			}

			_, err = svc.Commit(ctx, versioning.CommitRequest{
				ArtifactID: id,
				Kind:       "file",
				Principal:  testPrincipal,
				Changes:    []versioning.Change{{Path: tc.conflict, Content: []byte("second")}},
			})
			var unsafe *versioning.UnsafePathError
			if !errors.As(err, &unsafe) {
				t.Fatalf("colliding commit(%q vs %q) err = %v, want *UnsafePathError", tc.conflict, tc.initial, err)
			}
			msg := unsafe.Error()
			if !strings.Contains(msg, fmt.Sprintf("%q", tc.initial)) || !strings.Contains(msg, fmt.Sprintf("%q", tc.conflict)) {
				t.Fatalf("error %q should name both colliding paths %q and %q", msg, tc.initial, tc.conflict)
			}

			// Verify no new version was created.
			art, err := s.Get(id)
			if err != nil {
				t.Fatal(err)
			}
			if art.CurrentVersion != 1 {
				t.Fatalf("current_version = %d after rejected commit, want 1", art.CurrentVersion)
			}
		})
	}
}

func TestCommitSucceedsWhenMaterializationFails(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("skipping chmod 0500 materialization failure test when running as root")
	}

	svc, s, home := newTestService(t, versioning.Limits{})
	ctx := context.Background()

	var events []*versioning.CommitResult
	svc.SetOnCommit(func(res *versioning.CommitResult) {
		events = append(events, res)
	})

	v1, err := svc.Commit(ctx, versioning.CommitRequest{
		Kind:      "create",
		Principal: testPrincipal,
		Create:    &versioning.CreateSpec{Type: types.TypePage, Title: "Materialize Failure"},
		Changes:   []versioning.Change{{Path: "index.html", Content: []byte("<h1>v1</h1>")}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if v1.MaterializeErr != nil {
		t.Fatalf("v1 MaterializeErr = %v, want nil", v1.MaterializeErr)
	}
	id := v1.Artifact.ID
	workDir := filepath.Join(home, "artifacts", id)

	if err := os.Chmod(workDir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(workDir, 0o755) })

	// Commit v2 while workDir is read-only: SQLite commit succeeds, materialization fails.
	v2, err := svc.Commit(ctx, versioning.CommitRequest{
		ArtifactID: id,
		Kind:       "file",
		Principal:  testPrincipal,
		Changes:    []versioning.Change{{Path: "notes.txt", Content: []byte("v2-body")}},
	})
	if err != nil {
		t.Fatalf("Commit returned err=%v after SQLite commit; want nil error with MaterializeErr set", err)
	}
	if v2 == nil || v2.Unchanged || v2.Version == nil || v2.Version.Number != 2 {
		t.Fatalf("unexpected v2 result: %+v", v2)
	}
	if v2.MaterializeErr == nil {
		t.Fatal("v2.MaterializeErr = nil, want non-nil materialization error")
	}
	if v2.Artifact.MaterializedVersion != 1 {
		t.Fatalf("v2.Artifact.MaterializedVersion = %d, want stale 1", v2.Artifact.MaterializedVersion)
	}
	if len(events) != 2 || events[1].Version.Number != 2 {
		t.Fatalf("onCommit events = %d (last=%+v), want 2 with v2", len(events), events)
	}

	// Verify version 2 row exists in SQLite and materialized_version stayed stale at 1.
	vr, err := s.LoadVersionMeta(ctx, id, 2)
	if err != nil || vr.Number != 2 {
		t.Fatalf("LoadVersionMeta(v2) = (%+v, %v), want v2 row", vr, err)
	}
	reloaded, err := s.Get(id)
	if err != nil {
		t.Fatal(err)
	}
	if reloaded.CurrentVersion != 2 || reloaded.MaterializedVersion != 1 {
		t.Fatalf("reloaded versions = (current=%d, materialized=%d), want (2, 1)", reloaded.CurrentVersion, reloaded.MaterializedVersion)
	}

	// Restore directory permissions and verify EnsureMaterialized catches up.
	if err := os.Chmod(workDir, 0o755); err != nil {
		t.Fatal(err)
	}
	rebuiltDir, err := svc.EnsureMaterialized(ctx, id)
	if err != nil {
		t.Fatalf("EnsureMaterialized failed after restoring permissions: %v", err)
	}
	if rebuiltDir != workDir {
		t.Fatalf("EnsureMaterialized dir = %q, want %q", rebuiltDir, workDir)
	}
	gotNotes, err := os.ReadFile(filepath.Join(workDir, "notes.txt"))
	if err != nil || string(gotNotes) != "v2-body" {
		t.Fatalf("rebuilt notes.txt = (%q, %v), want %q", gotNotes, err, "v2-body")
	}
	repaired, err := s.Get(id)
	if err != nil {
		t.Fatal(err)
	}
	if repaired.MaterializedVersion != 2 {
		t.Fatalf("repaired MaterializedVersion = %d, want 2", repaired.MaterializedVersion)
	}
}

const legacyV1MigrationSchema = `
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
`

func seedLegacyV1Home(t *testing.T, artID, artType string, files map[string][]byte) (home, artRoot string) {
	t.Helper()
	home = t.TempDir()
	artRoot = filepath.Join(home, "artifacts", artID)
	for rel, content := range files {
		full := filepath.Join(artRoot, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, content, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	legacyDB, err := sql.Open("sqlite", filepath.Join(home, "studio.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer legacyDB.Close()
	if _, err := legacyDB.Exec(legacyV1MigrationSchema); err != nil {
		t.Fatal(err)
	}
	if _, err := legacyDB.Exec(`PRAGMA user_version = 1`); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	if _, err := legacyDB.Exec(
		`INSERT INTO artifacts (id, type, title, root_dir, design_system_id, session_id, agent_name, created_at, updated_at)
		 VALUES (?, ?, 'Legacy Migrated', ?, '', 'sess-v1', 'claude', ?, ?)`,
		artID, artType, artRoot, now, now,
	); err != nil {
		t.Fatal(err)
	}
	return home, artRoot
}

func walkWorkTreeFiles(t *testing.T, root string) map[string][]byte {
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

func TestMigratedRemovalFailureRepairedByRepairAll(t *testing.T) {
	artID := "legacy-repair-after-remove-fail"
	home, artRoot := seedLegacyV1Home(t, artID, "design", map[string][]byte{
		"project/home.dc.html":          []byte("<main>v1</main>"),
		"project/locked/keep.txt":       []byte("keep-me"),
		"project/locked/.studio-tmp-42": []byte("leftover-bytes"),
	})

	lockedDir := filepath.Join(artRoot, "project", "locked")
	if err := os.Chmod(lockedDir, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(lockedDir, 0o755) })

	s, err := store.New(home)
	if err != nil {
		t.Fatalf("migration failed on post-commit removal error: %v", err)
	}
	t.Cleanup(func() { _ = s.Close() })

	art, err := s.Get(artID)
	if err != nil {
		t.Fatal(err)
	}
	if art.CurrentVersion != 1 || art.MaterializedVersion != 0 {
		t.Fatalf("versions after removal failure = (current=%d, materialized=%d), want (1, 0)", art.CurrentVersion, art.MaterializedVersion)
	}
	qPath := filepath.Join(home, "migrations", "v2-quarantine", artID, "project", "locked", ".studio-tmp-42")
	if got, err := os.ReadFile(qPath); err != nil || !bytes.Equal(got, []byte("leftover-bytes")) {
		t.Fatalf("quarantine copy = (%q, %v), want leftover-bytes", got, err)
	}
	reportBytes, err := os.ReadFile(filepath.Join(home, "migrations", "v2-report.json"))
	if err != nil {
		t.Fatal(err)
	}
	var report store.MigrationReport
	if err := json.Unmarshal(reportBytes, &report); err != nil {
		t.Fatal(err)
	}
	var sawRemovalFailure bool
	for _, e := range report.Errors {
		if e.ArtifactID == artID && e.Path == "project/locked/.studio-tmp-42" && strings.Contains(e.Reason, "remove quarantined original") {
			sawRemovalFailure = true
		}
	}
	if !sawRemovalFailure {
		t.Fatalf("report.Errors missing removal failure: %+v", report.Errors)
	}

	// Restore permissions and run startup RepairAll: work tree must match manifest cleanly.
	if err := os.Chmod(lockedDir, 0o755); err != nil {
		t.Fatal(err)
	}
	bs, err := blobstore.New(home)
	if err != nil {
		t.Fatal(err)
	}
	svc, err := versioning.New(versioning.Config{Store: s, Blobs: bs})
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.RepairAll(context.Background()); err != nil {
		t.Fatalf("RepairAll failed: %v", err)
	}

	repaired, err := s.Get(artID)
	if err != nil {
		t.Fatal(err)
	}
	if repaired.MaterializedVersion != 1 {
		t.Fatalf("repaired materialized_version = %d, want 1", repaired.MaterializedVersion)
	}
	workFiles := walkWorkTreeFiles(t, artRoot)
	if len(workFiles) != 2 || !bytes.Equal(workFiles["project/home.dc.html"], []byte("<main>v1</main>")) || !bytes.Equal(workFiles["project/locked/keep.txt"], []byte("keep-me")) {
		t.Fatalf("work tree after RepairAll = %v, want exact v1 manifest", workFiles)
	}
	if got, err := os.ReadFile(qPath); err != nil || !bytes.Equal(got, []byte("leftover-bytes")) {
		t.Fatalf("quarantine copy damaged after RepairAll: (%q, %v)", got, err)
	}
}

func TestMigratedHomeWithLeftoversCommitAndRollback(t *testing.T) {
	artID := "legacy-rollback-after-quarantine"
	home, artRoot := seedLegacyV1Home(t, artID, "design", map[string][]byte{
		"project/home.dc.html":    []byte("<main>v1</main>"),
		"project/notes.txt":       []byte("initial-notes"),
		".studio-write-123":       []byte("top-leftover"),
		"project/.studio-tmp-456": []byte("nested-leftover"),
		"project/odd:name.txt":    []byte("colon-invalid"),
		".studio-x":               []byte("reserved-prefix"),
	})

	s, err := store.New(home)
	if err != nil {
		t.Fatalf("migration failed: %v", err)
	}
	t.Cleanup(func() { _ = s.Close() })
	bs, err := blobstore.New(home)
	if err != nil {
		t.Fatal(err)
	}
	svc, err := versioning.New(versioning.Config{Store: s, Blobs: bs})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()

	// Commit v2 on the migrated artifact.
	base1 := 1
	v2, err := svc.Commit(ctx, versioning.CommitRequest{
		ArtifactID:  artID,
		BaseVersion: &base1,
		Kind:        "file",
		Principal:   testPrincipal,
		Changes: []versioning.Change{
			{Path: "project/home.dc.html", Content: []byte("<main>v2</main>")},
			{Path: "project/added.txt", Content: []byte("added-in-v2")},
		},
	})
	if err != nil {
		t.Fatalf("Commit v2 failed: %v", err)
	}
	if v2.Version.Number != 2 {
		t.Fatalf("v2 version = %d, want 2", v2.Version.Number)
	}

	// Rollback to migrated v1 must succeed because invalid/temp paths were quarantined, not imported.
	base2 := 2
	v3, err := svc.Rollback(ctx, artID, 1, &base2, testPrincipal, "rollback to migrated v1")
	if err != nil {
		t.Fatalf("Rollback to migrated v1 failed: %v", err)
	}
	if v3.Version.Number != 3 || v3.Version.Kind != "rollback" || v3.Version.RestoredFrom == nil || *v3.Version.RestoredFrom != 1 {
		t.Fatalf("unexpected rollback version: %+v", v3.Version)
	}

	m1, err := svc.Manifest(ctx, artID, 1)
	if err != nil {
		t.Fatal(err)
	}
	m3, err := svc.Manifest(ctx, artID, 3)
	if err != nil {
		t.Fatal(err)
	}
	if len(m1) != len(m3) || len(m1) != 2 {
		t.Fatalf("manifest lengths v1=%d v3=%d, want 2 (%+v vs %+v)", len(m1), len(m3), m1, m3)
	}
	for i := range m1 {
		if m1[i] != m3[i] {
			t.Fatalf("v3 manifest[%d]=%+v != v1 manifest[%d]=%+v", i, m3[i], i, m1[i])
		}
	}

	workFiles := walkWorkTreeFiles(t, artRoot)
	if len(workFiles) != 2 || !bytes.Equal(workFiles["project/home.dc.html"], []byte("<main>v1</main>")) || !bytes.Equal(workFiles["project/notes.txt"], []byte("initial-notes")) {
		t.Fatalf("work tree after rollback = %v, want exact v1 files", workFiles)
	}
}

func TestWithVersionDirWorkTreeHistoricalAndStale(t *testing.T) {
	svc, s, home := newTestService(t, versioning.Limits{})
	ctx := context.Background()

	v1, err := svc.Commit(ctx, versioning.CommitRequest{
		Kind:      "create",
		Principal: testPrincipal,
		Create:    &versioning.CreateSpec{Type: types.TypePage, Title: "VersionDir"},
		Changes:   []versioning.Change{{Path: "index.html", Content: []byte("v1-body")}},
	})
	if err != nil {
		t.Fatal(err)
	}
	id := v1.Artifact.ID
	workDir := filepath.Join(home, "artifacts", id)

	base1 := 1
	if _, err := svc.Commit(ctx, versioning.CommitRequest{
		ArtifactID:  id,
		BaseVersion: &base1,
		Kind:        "publish",
		Principal:   testPrincipal,
		Changes: []versioning.Change{
			{Path: "index.html", Content: []byte("v2-body")},
			{Path: "extra.txt", Content: []byte("only-in-v2")},
		},
	}); err != nil {
		t.Fatal(err)
	}

	// Common path: materialized == requested == HEAD uses workDir directly (no temp dir)
	// and holds the per-artifact lock so a concurrent commit cannot mutate workDir mid-read.
	entered := make(chan struct{})
	release := make(chan struct{})
	commitDone := make(chan error, 1)
	var seenDir string
	var seenV2 []byte
	go func() {
		<-entered
		base2 := 2
		_, commitErr := svc.Commit(ctx, versioning.CommitRequest{
			ArtifactID:  id,
			BaseVersion: &base2,
			Kind:        "publish",
			Principal:   testPrincipal,
			Changes:     []versioning.Change{{Path: "index.html", Content: []byte("v3-body")}},
		})
		commitDone <- commitErr
	}()

	err = svc.WithVersionDir(ctx, id, 2, func(dir string) error {
		seenDir = dir
		close(entered)
		// Give the concurrent Commit goroutine a chance to contend on the per-artifact lock.
		select {
		case err := <-commitDone:
			return fmt.Errorf("concurrent commit finished while WithVersionDir held lock: %v", err)
		case <-time.After(30 * time.Millisecond):
		}
		var readErr error
		seenV2, readErr = os.ReadFile(filepath.Join(dir, "index.html"))
		close(release)
		return readErr
	})
	if err != nil {
		t.Fatalf("WithVersionDir(v2): %v", err)
	}
	<-release
	if commitErr := <-commitDone; commitErr != nil {
		t.Fatalf("concurrent v3 commit failed: %v", commitErr)
	}
	if seenDir != workDir {
		t.Fatalf("HEAD WithVersionDir used %q, want workDir %q", seenDir, workDir)
	}
	if string(seenV2) != "v2-body" {
		t.Fatalf("HEAD WithVersionDir read %q, want v2-body", seenV2)
	}

	// Historical version (v1 while HEAD is v3) uses an isolated temp dir that is removed on return.
	var histDir string
	if err := svc.WithVersionDir(ctx, id, 1, func(dir string) error {
		histDir = dir
		data, err := os.ReadFile(filepath.Join(dir, "index.html"))
		if err != nil {
			return err
		}
		if string(data) != "v1-body" {
			return fmt.Errorf("historical v1 index.html = %q, want v1-body", data)
		}
		if _, err := os.Stat(filepath.Join(dir, "extra.txt")); !os.IsNotExist(err) {
			return fmt.Errorf("historical v1 unexpectedly contained extra.txt: %v", err)
		}
		return nil
	}); err != nil {
		t.Fatalf("WithVersionDir(v1): %v", err)
	}
	if histDir == "" || histDir == workDir {
		t.Fatalf("historical WithVersionDir dir = %q, want temp dir distinct from %q", histDir, workDir)
	}
	if _, err := os.Stat(histDir); !os.IsNotExist(err) {
		t.Fatalf("historical temp dir %q was not cleaned up: %v", histDir, err)
	}

	// Stale work tree: materialized_version lags behind HEAD and disk contains stale bytes.
	if err := s.UpdateMaterializedVersion(ctx, id, 1); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(workDir, "index.html"), []byte("stale-disk"), 0o644); err != nil {
		t.Fatal(err)
	}
	// Requesting historical v1 while materialized_version == 1 but HEAD == 3 must still use a temp dir
	// (never trusting a potentially dirty work tree).
	var histWhileStaleDir string
	if err := svc.WithVersionDir(ctx, id, 1, func(dir string) error {
		histWhileStaleDir = dir
		data, err := os.ReadFile(filepath.Join(dir, "index.html"))
		if err != nil {
			return err
		}
		if string(data) != "v1-body" {
			return fmt.Errorf("v1 with stale tree got %q, want v1-body", data)
		}
		return nil
	}); err != nil {
		t.Fatalf("WithVersionDir(v1, stale): %v", err)
	}
	if histWhileStaleDir == workDir {
		t.Fatalf("historical v1 check must not trust workDir when HEAD != v1")
	}

	// Requesting HEAD (v3) while stale rebuilds the work tree and runs against workDir.
	var rebuiltDir string
	if err := svc.WithVersionDir(ctx, id, 3, func(dir string) error {
		rebuiltDir = dir
		data, err := os.ReadFile(filepath.Join(dir, "index.html"))
		if err != nil {
			return err
		}
		if string(data) != "v3-body" {
			return fmt.Errorf("rebuilt HEAD index.html = %q, want v3-body", data)
		}
		return nil
	}); err != nil {
		t.Fatalf("WithVersionDir(v3, stale): %v", err)
	}
	if rebuiltDir != workDir {
		t.Fatalf("rebuilt HEAD WithVersionDir used %q, want workDir %q", rebuiltDir, workDir)
	}
	art, err := s.Get(id)
	if err != nil {
		t.Fatal(err)
	}
	if art.MaterializedVersion != 3 {
		t.Fatalf("MaterializedVersion after stale HEAD check = %d, want 3", art.MaterializedVersion)
	}

	// Nonexistent version returns os.ErrNotExist.
	if err := svc.WithVersionDir(ctx, id, 999, func(string) error { return nil }); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("WithVersionDir(999) err = %v, want os.ErrNotExist", err)
	}
}

func TestGCCannotDeleteBlobDuringInFlightCommit(t *testing.T) {
	ctx := context.Background()

	type gcResult struct {
		freed   int64
		deleted bool
		err     error
	}

	commitWithGC := func(t *testing.T, svc *versioning.Service, content []byte, gc func(sha string) gcResult) (string, string, gcResult) {
		t.Helper()
		sha, size, err := svc.Blobs().PutBytes(content)
		if err != nil {
			t.Fatal(err)
		}
		if size != int64(len(content)) {
			t.Fatalf("PutBytes size = %d, want %d", size, len(content))
		}

		ch := make(chan gcResult, 1)
		var once sync.Once
		restore := versioning.SetTestHookBeforeCommitTx(func() {
			once.Do(func() {
				go func() {
					ch <- gc(sha)
				}()
				time.Sleep(150 * time.Millisecond)
			})
		})
		defer restore()

		created, err := svc.Commit(ctx, versioning.CommitRequest{
			Kind:      "create",
			Principal: testPrincipal,
			Create:    &versioning.CreateSpec{Type: types.TypePage, Title: "GC Race Test"},
			Changes:   []versioning.Change{{Path: "index.html", Content: content}},
		})
		if err != nil {
			t.Fatal(err)
		}
		return created.Artifact.ID, sha, <-ch
	}

	assertBlobIntact := func(t *testing.T, svc *versioning.Service, st *store.Store, id, sha string, content []byte) {
		t.Helper()
		if !svc.Blobs().Has(sha) {
			t.Fatalf("blob %s file missing after commit", sha)
		}
		tracked, err := st.HasBlobRow(ctx, sha)
		if err != nil {
			t.Fatal(err)
		}
		if !tracked {
			t.Fatalf("blob %s row missing after commit", sha)
		}
		data, _, err := svc.ReadFile(ctx, id, 1, "index.html")
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(data, content) {
			t.Fatalf("ReadFile = %q, want %q", data, content)
		}
	}

	t.Run("unreferenced_row", func(t *testing.T) {
		svc, st, _ := newTestService(t, versioning.Limits{})
		content := []byte("gc-race-row-content")

		// Pre-seed sha as an unreferenced row+file, old enough for GC.
		sha0, size0, err := svc.Blobs().PutBytes(content)
		if err != nil {
			t.Fatal(err)
		}
		if err := st.EnsureBlob(ctx, sha0, size0, time.Now().Add(-48*time.Hour)); err != nil {
			t.Fatal(err)
		}

		id, sha, res := commitWithGC(t, svc, content, func(sha string) gcResult {
			freed, deleted, err := svc.DeleteUnreferencedBlob(ctx, sha)
			return gcResult{freed: freed, deleted: deleted, err: err}
		})
		if res.err != nil {
			t.Fatalf("DeleteUnreferencedBlob err = %v", res.err)
		}
		if res.deleted {
			t.Fatalf("DeleteUnreferencedBlob deleted in-flight commit blob (freed=%d)", res.freed)
		}
		assertBlobIntact(t, svc, st, id, sha, content)
	})

	t.Run("untracked_file", func(t *testing.T) {
		svc, st, _ := newTestService(t, versioning.Limits{})
		content := []byte("gc-race-untracked-content")

		// Pre-seed sha as a stray file only (no blobs row).
		if _, _, err := svc.Blobs().PutBytes(content); err != nil {
			t.Fatal(err)
		}

		id, sha, res := commitWithGC(t, svc, content, func(sha string) gcResult {
			freed, deleted, err := svc.DeleteUntrackedBlobFile(ctx, sha)
			return gcResult{freed: freed, deleted: deleted, err: err}
		})
		if res.err != nil {
			t.Fatalf("DeleteUntrackedBlobFile err = %v", res.err)
		}
		if res.deleted {
			t.Fatalf("DeleteUntrackedBlobFile deleted in-flight commit blob (freed=%d)", res.freed)
		}
		assertBlobIntact(t, svc, st, id, sha, content)
	})

	t.Run("positive_control", func(t *testing.T) {
		svc, st, _ := newTestService(t, versioning.Limits{})

		// A fresh orphan blob (row, no references) IS deleted by DeleteUnreferencedBlob.
		orphan := []byte("orphan-row-content")
		osha, osize, err := svc.Blobs().PutBytes(orphan)
		if err != nil {
			t.Fatal(err)
		}
		if err := st.EnsureBlob(ctx, osha, osize, time.Now().Add(-48*time.Hour)); err != nil {
			t.Fatal(err)
		}
		freed, deleted, err := svc.DeleteUnreferencedBlob(ctx, osha)
		if err != nil {
			t.Fatal(err)
		}
		if !deleted {
			t.Fatal("DeleteUnreferencedBlob did not delete fresh orphan blob")
		}
		if freed != int64(len(orphan)) {
			t.Fatalf("freed = %d, want %d", freed, len(orphan))
		}
		if svc.Blobs().Has(osha) {
			t.Fatal("orphan blob file still present after delete")
		}
		tracked, err := st.HasBlobRow(ctx, osha)
		if err != nil {
			t.Fatal(err)
		}
		if tracked {
			t.Fatal("orphan blob row still present after delete")
		}

		// An untracked stray file IS deleted by DeleteUntrackedBlobFile.
		stray := []byte("stray-file-content")
		sha2, _, err := svc.Blobs().PutBytes(stray)
		if err != nil {
			t.Fatal(err)
		}
		freed, deleted, err = svc.DeleteUntrackedBlobFile(ctx, sha2)
		if err != nil {
			t.Fatal(err)
		}
		if !deleted {
			t.Fatal("DeleteUntrackedBlobFile did not delete stray file")
		}
		if freed != int64(len(stray)) {
			t.Fatalf("freed = %d, want %d", freed, len(stray))
		}
		if svc.Blobs().Has(sha2) {
			t.Fatal("stray blob file still present after delete")
		}
	})
}
