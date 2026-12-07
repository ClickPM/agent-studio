// Package opener launches URLs via STUDIO_OPENER (without a shell) or the
// platform browser opener without blocking callers on long-running processes.
package opener

import (
	"errors"
	"os"
	"os/exec"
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
// and never blocks the caller indefinitely.
func Open(target string) error {
	target = strings.TrimSpace(target)
	if target == "" {
		return errors.New("opener: empty URL")
	}
	cmd := buildCommand(target)
	if err := cmd.Start(); err != nil {
		return err
	}
	done := make(chan error, 1)
	go func() {
		done <- cmd.Wait()
	}()
	timer := time.NewTimer(waitGraceWindow)
	defer timer.Stop()
	select {
	case err := <-done:
		return err
	case <-timer.C:
		return nil
	}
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
