package opener

import (
	"bytes"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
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
	var data []byte
	var err error
	deadline := time.Now().Add(5 * time.Second)
	for {
		data, err = os.ReadFile(outFile)
		if err == nil && strings.HasSuffix(string(data), "\n") {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("read opener output: %v (content=%q)", err, string(data))
		}
		time.Sleep(20 * time.Millisecond)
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

type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func TestOpenLogsLateNonZeroExitWithoutURL(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell script test")
	}
	prevGrace := waitGraceWindow
	waitGraceWindow = 80 * time.Millisecond
	t.Cleanup(func() { waitGraceWindow = prevGrace })

	dir := t.TempDir()
	script := filepath.Join(dir, "late-fail-opener.sh")
	body := "#!/bin/sh\nsleep 0.25\nexit 7\n"
	if err := os.WriteFile(script, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("STUDIO_OPENER", script)

	var logBuf syncBuffer
	prevOut := log.Writer()
	log.SetOutput(&logBuf)
	t.Cleanup(func() { log.SetOutput(prevOut) })

	secretCode := "secret-one-time-login-code-999"
	targetURL := "http://127.0.0.1:4810/auth/login?code=" + secretCode + "&next=%2Fa%2F1"
	if err := Open(targetURL); err != nil {
		t.Fatalf("Open returned unexpected immediate error: %v", err)
	}

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if strings.Contains(logBuf.String(), "late-fail-opener.sh") {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	logged := logBuf.String()
	if !strings.Contains(logged, "late-fail-opener.sh") || !strings.Contains(logged, "exit status 7") {
		t.Fatalf("expected late exit log with opener name and exit status, got %q", logged)
	}
	if strings.Contains(logged, secretCode) || strings.Contains(logged, "/auth/login") {
		t.Fatalf("late exit log leaked URL or login code: %q", logged)
	}
}
