package opener

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestOpenUsesStudioOpenerSingleArgWithoutShell(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell script test")
	}
	dir := t.TempDir()
	outFile := filepath.Join(dir, "args.log")
	script := filepath.Join(dir, "opener.sh")
	body := "#!/bin/sh\nprintf '%d|%s\\n' \"$#\" \"$1\" > " + outFile + "\n"
	if err := os.WriteFile(script, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("STUDIO_OPENER", script)

	// URL containing shell metacharacters (&, ;, $) must be passed verbatim as a single arg.
	wantURL := "http://127.0.0.1:4810/auth/login?code=abc&next=%2Fa%2F1;$HOME"
	if err := Open(wantURL); err != nil {
		t.Fatalf("Open: %v", err)
	}
	data, err := os.ReadFile(outFile)
	if err != nil {
		t.Fatalf("read opener output: %v", err)
	}
	if got := strings.TrimSpace(string(data)); got != "1|"+wantURL {
		t.Fatalf("opener got %q, want %q", got, "1|"+wantURL)
	}
}

func TestOpenDoesNotBlockOnLongRunningOpener(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell script test")
	}
	prev := waitGraceWindow
	waitGraceWindow = 120 * time.Millisecond
	t.Cleanup(func() { waitGraceWindow = prev })

	dir := t.TempDir()
	script := filepath.Join(dir, "slow-opener.sh")
	// Sleeps 2s; Open must return after ~120ms without blocking and reap it in the background.
	body := "#!/bin/sh\nsleep 2\n"
	if err := os.WriteFile(script, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("STUDIO_OPENER", script)

	start := time.Now()
	if err := Open("http://127.0.0.1:4810/a/test"); err != nil {
		t.Fatalf("Open slow opener: %v", err)
	}
	elapsed := time.Since(start)
	if elapsed >= time.Second {
		t.Fatalf("Open blocked for %v on long-running opener (expected < 1s)", elapsed)
	}
}

func TestOpenRejectsEmptyAndMissingExecutable(t *testing.T) {
	if err := Open("   "); err == nil {
		t.Fatal("expected error for empty URL")
	}
	t.Setenv("STUDIO_OPENER", filepath.Join(t.TempDir(), "does-not-exist"))
	if err := Open("http://127.0.0.1:4810/"); err == nil {
		t.Fatal("expected error for missing STUDIO_OPENER executable")
	}
}
