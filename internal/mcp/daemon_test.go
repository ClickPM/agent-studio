package mcp

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func TestRefreshDaemonURLDiscoversCustomPort(t *testing.T) {
	daemonServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/health" {
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
	}))
	defer daemonServer.Close()

	home := t.TempDir()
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
