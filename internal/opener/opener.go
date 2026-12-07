// Package opener launches URLs via STUDIO_OPENER (without a shell) or the
// platform browser opener without blocking callers on long-running processes.
package opener

import (
	"errors"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// waitGraceWindow is how long Open waits for a fast opener (such as a short
// STUDIO_OPENER script or macOS `open`) to finish before returning while a
// background goroutine continues reaping a long-running browser process.
var waitGraceWindow = 500 * time.Millisecond

// Open starts $STUDIO_OPENER <target> (without a shell) when STUDIO_OPENER is
// non-empty, otherwise invokes the OS browser opener (`open`, `xdg-open`, or
// `rundll32 url.dll,FileProtocolHandler`). The child process is always reaped
// and never blocks the caller indefinitely; if it exits with a non-zero status
// after the grace window, the failure is logged with the opener name (never the
// URL, which may carry a one-time login code).
func Open(target string) error {
	target = strings.TrimSpace(target)
	if target == "" {
		return errors.New("opener: empty URL")
	}
	cmd := buildCommand(target)
	if err := cmd.Start(); err != nil {
		return err
	}
	openerName := openerLabel(cmd)
	done := make(chan error)
	timedOut := make(chan struct{})
	go func() {
		err := cmd.Wait()
		select {
		case done <- err:
		case <-timedOut:
			if err != nil {
				log.Printf("opener: %s exited with error: %v", openerName, err)
			}
		}
	}()
	timer := time.NewTimer(waitGraceWindow)
	defer timer.Stop()
	select {
	case err := <-done:
		return err
	case <-timer.C:
		close(timedOut)
		return nil
	}
}

func openerLabel(cmd *exec.Cmd) string {
	if cmd == nil {
		return "opener"
	}
	raw := cmd.Path
	if raw == "" && len(cmd.Args) > 0 {
		raw = cmd.Args[0]
	}
	base := filepath.Base(raw)
	if base == "" || base == "." || base == string(filepath.Separator) {
		return "opener"
	}
	return base
}

func buildCommand(target string) *exec.Cmd {
	if custom := strings.TrimSpace(os.Getenv("STUDIO_OPENER")); custom != "" {
		return exec.Command(custom, target)
	}
	switch runtime.GOOS {
	case "darwin":
		return exec.Command("open", target)
	case "windows":
		return exec.Command("rundll32", "url.dll,FileProtocolHandler", target)
	default:
		return exec.Command("xdg-open", target)
	}
}
