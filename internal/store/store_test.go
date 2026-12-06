package store_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/agent-studio/studio/internal/registry"
	"github.com/agent-studio/studio/internal/store"
	"github.com/agent-studio/studio/internal/types"
)

func TestArtifactCRUDAndFilters(t *testing.T) {
	s := newStore(t)
	root := filepath.Join(t.TempDir(), "design")
	if err := registry.Scaffold(types.TypeDesign, root, "Design"); err != nil {
		t.Fatal(err)
	}
	artifact := &types.Artifact{Type: types.TypeDesign, Title: "Design", RootDir: root, SessionID: "session-a", AgentName: "pi"}
	if err := s.Create(artifact); err != nil {
		t.Fatal(err)
	}
	if artifact.ID == "" || artifact.CreatedAt.IsZero() {
		t.Fatalf("Create did not populate fields: %+v", artifact)
	}
	got, err := s.Get(artifact.ID)
	if err != nil {
		t.Fatal(err)
	}
	resolvedRoot, _ := filepath.EvalSymlinks(root)
	if got.Title != "Design" || got.RootDir != resolvedRoot || got.SessionID != "session-a" {
		t.Errorf("Get mismatch: %+v", got)
	}
	if _, err := s.Get("missing"); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("missing Get error = %v", err)
	}

	second := &types.Artifact{Type: types.TypeDocs, Title: "Document", RootDir: filepath.Join(t.TempDir(), "docs"), SessionID: "session-b"}
	if err := s.Create(second); err != nil {
		t.Fatal(err)
	}
	all, err := s.List()
	if err != nil || len(all) != 2 {
		t.Fatalf("List: %+v %v", all, err)
	}
	filtered, err := s.List(store.ListFilter{SessionID: "session-a"})
	if err != nil || len(filtered) != 1 || filtered[0].ID != artifact.ID {
		t.Errorf("session filter: %+v %v", filtered, err)
	}
	typeID := types.TypeDocs
	filtered, err = s.List(store.ListFilter{Type: &typeID})
	if err != nil || len(filtered) != 1 || filtered[0].ID != second.ID {
		t.Errorf("type filter: %+v %v", filtered, err)
	}

	artifact.Title = "Renamed"
	artifact.DesignSystemID = "ds-1"
	if err := s.Update(artifact); err != nil {
		t.Fatal(err)
	}
	got, _ = s.Get(artifact.ID)
	if got.Title != "Renamed" || got.DesignSystemID != "ds-1" {
		t.Errorf("Update not persisted: %+v", got)
	}
	if err := s.Delete(artifact.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Get(artifact.ID); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("deleted artifact still present: %v", err)
	}
}

func TestCommentsRepliesResolutionAndSessionQueue(t *testing.T) {
	s := newStore(t)
	artifact := createArtifact(t, s, types.TypeWhiteboard, "Board", "session-1")
	anchor := &types.CommentAnchor{Artboard: "home", X: 12.5, Y: 42, Width: 100, Height: 80}
	comment, err := s.AddComment(&types.Comment{ArtifactID: artifact.ID, Author: "user", Body: "Move this", Anchor: anchor})
	if err != nil {
		t.Fatal(err)
	}
	if comment.ID == "" || comment.Status != "open" {
		t.Fatalf("AddComment fields: %+v", comment)
	}
	loaded, err := s.GetComment(comment.ID)
	if err != nil {
		t.Fatal(err)
	}
	if loaded.Anchor == nil || loaded.Anchor.X != 12.5 || loaded.Anchor.Artboard != "home" {
		t.Errorf("anchor roundtrip: %+v", loaded.Anchor)
	}
	reply, err := s.ReplyComment(comment.ID, "pi", "On it", nil)
	if err != nil {
		t.Fatal(err)
	}
	if reply.ParentID != comment.ID {
		t.Errorf("reply parent: %+v", reply)
	}
	pending, err := s.PendingCommentsForSession("session-1")
	if err != nil || len(pending) != 2 {
		t.Fatalf("pending: %+v %v", pending, err)
	}
	if err := s.ResolveComment(comment.ID); err != nil {
		t.Fatal(err)
	}
	open, err := s.ListComments(artifact.ID)
	if err != nil || len(open) != 1 || open[0].ID != reply.ID {
		t.Errorf("open comments after resolve: %+v %v", open, err)
	}
	all, err := s.ListComments(artifact.ID, true)
	if err != nil || len(all) != 2 {
		t.Errorf("all comments: %+v %v", all, err)
	}
	pending, _ = s.PendingCommentsForSession("session-1")
	if len(pending) != 1 || pending[0].ID != reply.ID {
		t.Errorf("pending after resolve: %+v", pending)
	}
	if err := s.ResolveComment(reply.ID); err != nil {
		t.Fatal(err)
	}
	pending, _ = s.PendingCommentsForSession("session-1")
	if len(pending) != 0 {
		t.Errorf("queue not drained: %+v", pending)
	}
	if err := s.Delete(artifact.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.GetComment(comment.ID); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("comment did not cascade: %v", err)
	}
}

func TestStructuredDataCRUDAndMergePatch(t *testing.T) {
	s := newStore(t)
	artifact := createArtifact(t, s, types.TypeWhiteboard, "Data", "")
	if err := s.SetData(artifact, "db/board/items.json", map[string]any{"items": []any{map[string]any{"id": "a"}}, "keep": true}); err != nil {
		t.Fatal(err)
	}
	value, err := s.GetData(artifact, "db/board/items.json")
	if err != nil {
		t.Fatal(err)
	}
	object := value.(map[string]any)
	if object["keep"] != true {
		t.Errorf("GetData: %#v", object)
	}
	if err := s.PatchData(artifact, "db/board/items.json", map[string]any{"keep": nil, "meta": map[string]any{"version": 2}}); err != nil {
		t.Fatal(err)
	}
	value, _ = s.GetData(artifact, "db/board/items.json")
	object = value.(map[string]any)
	if _, exists := object["keep"]; exists {
		t.Error("merge patch did not delete null member")
	}
	if object["meta"].(map[string]any)["version"] != float64(2) {
		t.Errorf("nested merge patch: %#v", object)
	}
	entries, err := s.ListData(artifact, "db/board")
	if err != nil || len(entries) != 1 || entries[0].Path != "db/board/items.json" {
		t.Errorf("ListData: %+v %v", entries, err)
	}
	if err := s.DeleteData(artifact, "db/board/items.json"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.GetData(artifact, "db/board/items.json"); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("deleted data still present: %v", err)
	}
}

func TestDataPathConfinement(t *testing.T) {
	s := newStore(t)
	artifact := createArtifact(t, s, types.TypeWhiteboard, "Safe", "")
	for _, path := range []string{"../escape.json", "db/../../escape.json", "/tmp/escape.json", `db\escape.json`, "db/file.txt", "."} {
		if err := s.SetData(artifact, path, map[string]any{"bad": true}); err == nil {
			t.Errorf("unsafe path %q was accepted", path)
		}
	}
	outside := filepath.Join(t.TempDir(), "outside.json")
	if err := os.WriteFile(outside, []byte(`{"safe":true}`), 0o644); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(artifact.RootDir, "link.json")
	if err := os.Symlink(outside, link); err == nil {
		if _, err := s.GetData(artifact, "link.json"); err == nil {
			t.Error("symlink escape was accepted")
		}
		if err := s.SetData(artifact, "link.json", map[string]any{"bad": true}); err == nil {
			t.Error("symlink write was accepted")
		}
		data, _ := os.ReadFile(outside)
		if string(data) != `{"safe":true}` {
			t.Error("outside file was modified")
		}
	}
}

func TestBatchDataRollback(t *testing.T) {
	s := newStore(t)
	artifact := createArtifact(t, s, types.TypeWhiteboard, "Batch", "")
	if err := s.SetData(artifact, "a.json", map[string]any{"v": 1}); err != nil {
		t.Fatal(err)
	}
	err := s.BatchData(artifact, []store.DataOperation{
		{Action: "set", Path: "a.json", Value: map[string]any{"v": 2}},
		{Action: "set", Path: "new.json", Value: map[string]any{"ok": true}},
		{Action: "delete", Path: "missing.json"},
	})
	if err == nil {
		t.Fatal("failing batch must return an error")
	}
	value, err := s.GetData(artifact, "a.json")
	if err != nil || value.(map[string]any)["v"] != float64(1) {
		t.Errorf("batch did not restore original: %#v %v", value, err)
	}
	if _, err := s.GetData(artifact, "new.json"); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("batch did not remove newly-created file: %v", err)
	}
	if err := s.BatchData(artifact, []store.DataOperation{
		{Action: "set", Path: "a.json", Value: map[string]any{"v": 3}},
		{Action: "patch", Path: "a.json", Value: map[string]any{"extra": true}},
	}); err != nil {
		t.Fatal(err)
	}
	value, _ = s.GetData(artifact, "a.json")
	object := value.(map[string]any)
	if object["v"] != float64(3) || object["extra"] != true {
		t.Errorf("successful batch: %#v", object)
	}
}

func TestGenerateAndInstallDesignSystem(t *testing.T) {
	s := newStore(t)
	dsRoot := filepath.Join(t.TempDir(), "ds")
	if err := registry.Scaffold(types.TypeDesignSystem, dsRoot, "Acme DS"); err != nil {
		t.Fatal(err)
	}
	ds := &types.Artifact{Type: types.TypeDesignSystem, Title: "Acme DS", RootDir: dsRoot}
	if err := s.Create(ds); err != nil {
		t.Fatal(err)
	}
	if err := s.GenerateDesignSystem(dsRoot); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"tokens.css", "manifest.json", "DESIGN.md"} {
		data, err := os.ReadFile(filepath.Join(dsRoot, "project", name))
		if err != nil || len(data) == 0 {
			t.Errorf("generated %s: %v", name, err)
		}
	}
	css, _ := os.ReadFile(filepath.Join(dsRoot, "project", "tokens.css"))
	for _, want := range []string{"--color-background", `[data-theme="dark"]`, "--font-family", "prefers-color-scheme"} {
		if !strings.Contains(string(css), want) {
			t.Errorf("tokens.css missing %q", want)
		}
	}
	designMD, _ := os.ReadFile(filepath.Join(dsRoot, "project", "DESIGN.md"))
	for _, heading := range []string{"## Brand & Style", "## Colors", "## Typography", "## Layout & Spacing", "## Elevation & Depth", "## Shapes", "## Components", "## Usage"} {
		if !strings.Contains(string(designMD), heading) {
			t.Errorf("DESIGN.md missing %s", heading)
		}
	}
	var manifest map[string]any
	data, _ := os.ReadFile(filepath.Join(dsRoot, "project", "manifest.json"))
	if err := json.Unmarshal(data, &manifest); err != nil {
		t.Fatal(err)
	}
	if manifest["tokensSha256"] == "" || len(manifest["themes"].([]any)) != 2 {
		t.Errorf("manifest: %+v", manifest)
	}

	targetRoot := filepath.Join(t.TempDir(), "target")
	if err := registry.Scaffold(types.TypeDesign, targetRoot, "Target"); err != nil {
		t.Fatal(err)
	}
	target := &types.Artifact{Type: types.TypeDesign, Title: "Target", RootDir: targetRoot}
	if err := s.Create(target); err != nil {
		t.Fatal(err)
	}
	if err := s.InstallDesignSystem(ds, target); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"tokens.css", "manifest.json"} {
		if _, err := os.Stat(filepath.Join(targetRoot, "project", "design-system", name)); err != nil {
			t.Errorf("installed %s: %v", name, err)
		}
	}
	installedCSS, err := os.ReadFile(filepath.Join(targetRoot, "project", "design-system", "tokens.css"))
	if err != nil {
		t.Fatal(err)
	}
	rootCSS, err := os.ReadFile(filepath.Join(targetRoot, "project", "tokens.css"))
	if err != nil {
		t.Fatalf("read project/tokens.css: %v", err)
	}
	if !bytes.Equal(rootCSS, installedCSS) {
		t.Error("project/tokens.css does not match project/design-system/tokens.css byte-for-byte")
	}
	got, _ := s.Get(target.ID)
	if got.DesignSystemID != ds.ID || target.DesignSystemID != ds.ID {
		t.Errorf("installation not recorded: db=%+v ptr=%+v", got, target)
	}
}

func TestStoreReopenAndConcurrentCreates(t *testing.T) {
	home := t.TempDir()
	s, err := store.New(home)
	if err != nil {
		t.Fatal(err)
	}
	const count = 8
	var wait sync.WaitGroup
	errorsCh := make(chan error, count)
	for index := 0; index < count; index++ {
		wait.Add(1)
		go func(index int) {
			defer wait.Done()
			artifact := &types.Artifact{Type: types.TypePage, Title: fmt.Sprintf("Page %d", index), RootDir: filepath.Join(home, "artifacts", fmt.Sprint(index))}
			if err := s.Create(artifact); err != nil {
				errorsCh <- err
				return
			}
			if _, err := s.Get(artifact.ID); err != nil {
				errorsCh <- err
			}
		}(index)
	}
	wait.Wait()
	close(errorsCh)
	for err := range errorsCh {
		t.Error(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := store.New(home)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	artifacts, err := reopened.List()
	if err != nil || len(artifacts) != count {
		t.Errorf("reopened List: %d %v", len(artifacts), err)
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

func createArtifact(t *testing.T, s *store.Store, typeID types.ArtifactTypeID, title, session string) *types.Artifact {
	t.Helper()
	artifact := &types.Artifact{Type: typeID, Title: title, RootDir: filepath.Join(t.TempDir(), "artifact"), SessionID: session}
	if err := s.Create(artifact); err != nil {
		t.Fatal(err)
	}
	return artifact
}
