package client

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestClientTokenPrecedence(t *testing.T) {
	home := t.TempDir()
	homeTok := "ast_home_token"
	fileTok := "ast_file_token"
	envTok := "ast_env_token"
	flagTok := "ast_flag_token"

	if err := os.WriteFile(filepath.Join(home, "token"), []byte(homeTok+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	tokFile := filepath.Join(t.TempDir(), "custom.token")
	if err := os.WriteFile(tokFile, []byte(fileTok+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	// 1. Only <home>/token
	t.Setenv("STUDIO_TOKEN", "")
	c, err := New(Config{HomeDir: home})
	if err != nil {
		t.Fatal(err)
	}
	if got, err := c.ResolveToken(); err != nil || got != homeTok {
		t.Fatalf("home token = (%q, %v), want %q", got, err, homeTok)
	}

	// 2. --token-file beats <home>/token
	c, _ = New(Config{HomeDir: home, TokenFile: tokFile})
	if got, err := c.ResolveToken(); err != nil || got != fileTok {
		t.Fatalf("token-file = (%q, %v), want %q", got, err, fileTok)
	}

	// 3. Explicit missing --token-file fails without falling back to <home>/token
	c, _ = New(Config{HomeDir: home, TokenFile: filepath.Join(home, "does-not-exist")})
	if _, err := c.ResolveToken(); err == nil {
		t.Fatal("missing --token-file unexpectedly fell back to <home>/token")
	}

	// 4. STUDIO_TOKEN beats --token-file and <home>/token
	t.Setenv("STUDIO_TOKEN", envTok)
	c, _ = New(Config{HomeDir: home, TokenFile: tokFile})
	if got, err := c.ResolveToken(); err != nil || got != envTok {
		t.Fatalf("env token = (%q, %v), want %q", got, err, envTok)
	}

	// 5. --token beats STUDIO_TOKEN, --token-file, and <home>/token
	c, _ = New(Config{HomeDir: home, TokenFile: tokFile, Token: flagTok})
	if got, err := c.ResolveToken(); err != nil || got != flagTok {
		t.Fatalf("flag token = (%q, %v), want %q", got, err, flagTok)
	}
}

func TestClientOpenSystemBrowserHonorsStudioOpener(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell opener script test is POSIX-only")
	}
	dir := t.TempDir()
	outLog := filepath.Join(dir, "opened.txt")
	opener := filepath.Join(dir, "opener.sh")
	script := "#!/bin/sh\nprintf '%s\\n' \"$1\" > " + outLog + "\n"
	if err := os.WriteFile(opener, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("STUDIO_OPENER", opener)
	want := "http://127.0.0.1:4810/auth/login?code=abc&next=%2Fa%2F1"
	if err := OpenSystemBrowser(want); err != nil {
		t.Fatalf("OpenSystemBrowser: %v", err)
	}
	got, err := os.ReadFile(outLog)
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(string(got)) != want {
		t.Fatalf("opener received %q, want %q", strings.TrimSpace(string(got)), want)
	}
}

func TestClientServerModeNeverAutoStartsOrTouchesHome(t *testing.T) {
	var sawAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sawAuth = r.Header.Get("Authorization")
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"projects": []any{}})
	}))
	defer srv.Close()

	emptyHome := t.TempDir()
	starterCalled := false
	c, err := New(Config{
		HomeDir:   emptyHome,
		ServerURL: srv.URL,
		Token:     "ast_remote",
		DaemonStarter: func(_ context.Context, _ StartConfig) (<-chan error, error) {
			starterCalled = true
			return nil, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.ListProjects(context.Background()); err != nil {
		t.Fatal(err)
	}
	if starterCalled {
		t.Fatal("explicit --server unexpectedly called DaemonStarter")
	}
	if sawAuth != "Bearer ast_remote" {
		t.Fatalf("Authorization header = %q", sawAuth)
	}
	entries, err := os.ReadDir(emptyHome)
	if err != nil || len(entries) != 0 {
		t.Fatalf("explicit --server touched empty home: entries=%d err=%v", len(entries), err)
	}
}

func TestClientRemoteModeDoesNotReadLocalHomeToken(t *testing.T) {
	t.Setenv("STUDIO_TOKEN", "")
	localHome := t.TempDir()
	if err := os.WriteFile(filepath.Join(localHome, "token"), []byte("ast_local_only\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	c, err := New(Config{
		HomeDir:   localHome,
		ServerURL: "http://127.0.0.1:4810",
	})
	if err != nil {
		t.Fatal(err)
	}
	_, err = c.ResolveToken()
	if err == nil {
		t.Fatal("remote client unexpectedly read local <home>/token")
	}
	if !strings.Contains(strings.ToLower(err.Error()), "token") {
		t.Fatalf("missing remote token error %q does not mention token", err.Error())
	}
}
