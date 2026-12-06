package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeHomeToken(t *testing.T, home string) string {
	t.Helper()
	tok := "ast_test_" + filepath.Base(home)
	if err := os.WriteFile(filepath.Join(home, "token"), []byte(tok+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return tok
}

func TestRefreshDaemonURLDiscoversCustomPort(t *testing.T) {
	home := t.TempDir()
	tok := writeHomeToken(t, home)
	daemonServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/health" {
			http.NotFound(w, r)
			return
		}
		if r.Header.Get("Authorization") != "Bearer "+tok {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
	}))
	defer daemonServer.Close()

	metadata, err := json.Marshal(map[string]any{"url": daemonServer.URL})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, "daemon.json"), metadata, 0o644); err != nil {
		t.Fatal(err)
	}
	service, err := New(Config{HomeDir: home, Addr: "127.0.0.1:1", DaemonURL: "http://127.0.0.1:1"})
	if err != nil {
		t.Fatal(err)
	}
	defer service.Close()

	service.refreshDaemonURL()
	if got := service.DaemonURL(); got != daemonServer.URL {
		t.Fatalf("daemon URL = %q, want %q", got, daemonServer.URL)
	}
	if !service.daemonReachable(context.Background()) {
		t.Fatal("discovered daemon is not reachable")
	}
}

func newDaemonHealthServer(t *testing.T, home string) *httptest.Server {
	t.Helper()
	tok := writeHomeToken(t, home)
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/health" {
			http.NotFound(w, r)
			return
		}
		if r.Header.Get("Authorization") != "Bearer "+tok {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
	}))
}

func writeDaemonMetadata(t *testing.T, home, daemonURL string) {
	t.Helper()
	data, err := json.Marshal(map[string]any{"url": daemonURL})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, "daemon.json"), data, 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestDaemonReachableRejectsForeignHome(t *testing.T) {
	home := t.TempDir()
	writeHomeToken(t, home)
	foreign := newDaemonHealthServer(t, t.TempDir())
	defer foreign.Close()
	service, err := New(Config{HomeDir: home, Addr: "127.0.0.1:1", DaemonURL: foreign.URL})
	if err != nil {
		t.Fatal(err)
	}
	defer service.Close()
	if service.daemonReachable(context.Background()) {
		t.Fatal("daemon serving a different home was reported reachable")
	}
}

func TestSameCanonicalPathResolvesSymlinkedParents(t *testing.T) {
	base := t.TempDir()
	realHome := filepath.Join(base, "real-home")
	if err := os.MkdirAll(realHome, 0o755); err != nil {
		t.Fatal(err)
	}
	linkedHome := filepath.Join(base, "linked-home")
	if err := os.Symlink(realHome, linkedHome); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	if !sameCanonicalPath(realHome, linkedHome) {
		t.Fatal("symlinked home paths did not compare equal")
	}
	if !sameCanonicalPath(filepath.Join(realHome, "not-created", "nested"), filepath.Join(linkedHome, "not-created", "nested")) {
		t.Fatal("missing paths below a symlink did not compare equal")
	}
	if sameCanonicalPath(realHome, filepath.Join(base, "other-home")) {
		t.Fatal("different home paths compared equal")
	}
	if sameCanonicalPath("", realHome) || sameCanonicalPath(realHome, "  ") {
		t.Fatal("empty home paths compared equal")
	}
	if !sameCanonicalPath("  "+realHome+"  ", linkedHome) {
		t.Fatal("surrounding whitespace changed path equality")
	}
}

func TestRefreshDaemonURLSwitchesFromForeignDaemonToHomeDaemon(t *testing.T) {
	home := t.TempDir()
	foreign := newDaemonHealthServer(t, t.TempDir())
	defer foreign.Close()
	own := newDaemonHealthServer(t, home)
	defer own.Close()
	writeDaemonMetadata(t, home, own.URL)

	foreignAddr := strings.TrimPrefix(foreign.URL, "http://")
	service, err := New(Config{HomeDir: home, Addr: foreignAddr, DaemonURL: foreign.URL})
	if err != nil {
		t.Fatal(err)
	}
	defer service.Close()
	if service.daemonReachable(context.Background()) {
		t.Fatal("foreign daemon should not be reachable for this home")
	}
	service.refreshDaemonURL()
	if got := service.DaemonURL(); got != own.URL {
		t.Fatalf("daemon URL = %q, want home daemon %q", got, own.URL)
	}
	if !service.daemonReachable(context.Background()) {
		t.Fatal("home daemon was not reachable after refresh")
	}
}

func TestEnsureDaemonFallsBackWhenForeignDaemonOccupiesAddr(t *testing.T) {
	home := t.TempDir()
	foreign := newDaemonHealthServer(t, t.TempDir())
	defer foreign.Close()
	own := newDaemonHealthServer(t, home)
	defer own.Close()

	started := make(chan StartConfig, 1)
	metadataPath := filepath.Join(home, "daemon.json")
	service, err := New(Config{
		HomeDir: home, Addr: strings.TrimPrefix(foreign.URL, "http://"), DaemonURL: foreign.URL,
		DaemonStarter: func(_ context.Context, cfg StartConfig) error {
			if _, err := os.Stat(metadataPath); !os.IsNotExist(err) {
				return fmt.Errorf("stale daemon metadata was not removed before start")
			}
			data, err := json.Marshal(map[string]any{"url": own.URL})
			if err != nil {
				return err
			}
			if err := os.WriteFile(metadataPath, data, 0o644); err != nil {
				return err
			}
			started <- cfg
			return nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer service.Close()
	writeDaemonMetadata(t, home, foreign.URL)

	if err := service.ensureDaemon(context.Background()); err != nil {
		t.Fatal(err)
	}
	cfg := <-started
	if cfg.Addr != "127.0.0.1:0" || cfg.URL != "http://127.0.0.1:0" {
		t.Fatalf("start config = %#v, want ephemeral loopback fallback", cfg)
	}
	if cfg.HomeDir != home {
		t.Fatalf("start home = %q, want %q", cfg.HomeDir, home)
	}
	if got := service.DaemonURL(); got != own.URL {
		t.Fatalf("daemon URL = %q, want discovered home daemon %q", got, own.URL)
	}
	if !service.daemonReachable(context.Background()) {
		t.Fatal("newly discovered daemon is not reachable")
	}
}

func TestEnsureDaemonPreservesUnoccupiedAddrForInjectedStarter(t *testing.T) {
	home := t.TempDir()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := listener.Addr().String()
	own := newDaemonHealthServer(t, home)
	defer own.Close()
	if err := listener.Close(); err != nil {
		t.Fatal(err)
	}
	started := make(chan StartConfig, 1)
	service, err := New(Config{
		HomeDir: home, Addr: addr, DaemonURL: "http://" + addr,
		DaemonStarter: func(_ context.Context, cfg StartConfig) error {
			writeDaemonMetadata(t, home, own.URL)
			started <- cfg
			return nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer service.Close()
	if err := service.ensureDaemon(context.Background()); err != nil {
		t.Fatal(err)
	}
	cfg := <-started
	if cfg.Addr != addr || cfg.URL != "http://"+addr {
		t.Fatalf("start config = %#v, want unoccupied configured address %q", cfg, addr)
	}
}
