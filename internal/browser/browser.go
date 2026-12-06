// Package browser provides a small, panic-free go-rod controller for artifact
// rendering, taste extraction, and deterministic frame capture.
package browser

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/go-rod/rod"
	"github.com/go-rod/rod/lib/launcher"
)

// ErrBrowserUnavailable is returned when no usable local Chromium binary can
// be launched. Callers can use errors.Is without inspecting platform strings.
var ErrBrowserUnavailable = errors.New("headless browser unavailable")

// BrowserUnavailableError is the typed launch failure returned by NewController.
type BrowserUnavailableError struct {
	Attempts []string
	Cause    error
}

func (e *BrowserUnavailableError) Error() string {
	if e == nil {
		return ErrBrowserUnavailable.Error()
	}
	if e.Cause != nil {
		return fmt.Sprintf("%s: %v (set CHROME_PATH to a Chrome/Chromium executable)", ErrBrowserUnavailable, e.Cause)
	}
	return fmt.Sprintf("%s: no Chrome/Chromium/Edge/Brave/ego-lite executable found (set CHROME_PATH)", ErrBrowserUnavailable)
}

// Unwrap makes errors.Is(err, ErrBrowserUnavailable) reliable while preserving
// the human-readable platform cause in Error().
func (e *BrowserUnavailableError) Unwrap() error { return ErrBrowserUnavailable }

// Controller owns one browser process and its temporary profile.
type Controller struct {
	mu       sync.Mutex
	browser  *rod.Browser
	launcher *launcher.Launcher
	closed   bool
}

type controllerConfig struct {
	executable  string
	headless    bool
	noSandbox   bool
	userDataDir string
}

// Option configures NewController.
type Option func(*controllerConfig)

// WithExecutablePath pins the browser binary. An invalid pinned path produces a
// typed BrowserUnavailableError instead of triggering rod's browser download.
func WithExecutablePath(path string) Option { return func(c *controllerConfig) { c.executable = path } }

// WithHeadless controls headless mode. The default is true.
func WithHeadless(headless bool) Option { return func(c *controllerConfig) { c.headless = headless } }

// WithNoSandbox controls Chromium's no-sandbox flag. It defaults to true for
// local artifact rendering on CI/container hosts.
func WithNoSandbox(noSandbox bool) Option {
	return func(c *controllerConfig) { c.noSandbox = noSandbox }
}

// WithUserDataDir pins Chromium's profile directory.
func WithUserDataDir(dir string) Option { return func(c *controllerConfig) { c.userDataDir = dir } }

// NewController discovers and launches a local browser. It never uses rod's
// Must* helpers and never panics on launch failure.
func NewController(ctx context.Context, options ...Option) (controller *Controller, err error) {
	config := controllerConfig{headless: true, noSandbox: true}
	for _, option := range options {
		if option != nil {
			option(&config)
		}
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if config.executable == "" {
		config.executable = os.Getenv("CHROME_PATH")
	}
	candidates := browserCandidates(config.executable)
	var attempts []string
	var causes []error
	defer func() {
		if recovered := recover(); recovered != nil {
			controller = nil
			err = &BrowserUnavailableError{Attempts: attempts, Cause: fmt.Errorf("browser launcher panic: %v", recovered)}
		}
	}()
	launchContext := ctx
	if _, hasDeadline := ctx.Deadline(); !hasDeadline {
		var cancel context.CancelFunc
		launchContext, cancel = context.WithTimeout(ctx, 15*time.Second)
		defer cancel()
	}
	for _, candidate := range candidates {
		if err := launchContext.Err(); err != nil {
			return nil, err
		}
		attempts = append(attempts, candidate)
		launch := launcher.New().
			Bin(candidate).
			Headless(config.headless).
			NoSandbox(config.noSandbox).
			Leakless(false).
			Context(launchContext)
		if config.headless {
			launch.HeadlessNew(true)
		}
		if config.userDataDir != "" {
			launch.UserDataDir(config.userDataDir)
		}
		launch.Set("disable-dev-shm-usage")
		launch.Set("disable-background-networking")
		controlURL, launchErr := launch.Launch()
		if launchErr != nil {
			// Cleanup waits for launcher process state that is never initialized
			// when Launch itself fails (for example for a missing binary).
			causes = append(causes, launchErr)
			continue
		}
		browser := rod.New().ControlURL(controlURL)
		if connectErr := browser.Context(launchContext).Connect(); connectErr != nil {
			causes = append(causes, connectErr)
			_ = browser.Close()
			launch.Cleanup()
			continue
		}
		return &Controller{browser: browser, launcher: launch}, nil
	}
	cause := errors.Join(causes...)
	if cause == nil {
		cause = fmt.Errorf("no candidate executable existed")
	}
	return nil, &BrowserUnavailableError{Attempts: attempts, Cause: cause}
}

// New is an alias for NewController.
func New(ctx context.Context, options ...Option) (*Controller, error) {
	return NewController(ctx, options...)
}

// Browser exposes the underlying rod browser for advanced read-only CDP work.
func (c *Controller) Browser() *rod.Browser { return c.browser }

// Close terminates the browser and removes its temporary profile.
func (c *Controller) Close() error {
	if c == nil {
		return nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return nil
	}
	c.closed = true
	var errs []error
	if c.browser != nil {
		if err := c.browser.Close(); err != nil {
			errs = append(errs, err)
		}
	}
	if c.launcher != nil {
		c.launcher.Cleanup()
	}
	return errors.Join(errs...)
}

func browserCandidates(explicit string) []string {
	var candidates []string
	add := func(path string) {
		if strings.TrimSpace(path) == "" {
			return
		}
		absolute, err := filepath.Abs(path)
		if err == nil {
			path = absolute
		}
		for _, existing := range candidates {
			if existing == path {
				return
			}
		}
		candidates = append(candidates, path)
	}
	if explicit != "" {
		// An explicit path is a pin, not a hint. Silently falling back to a
		// different browser makes CI and user configuration surprising.
		add(explicit)
		return candidates
	}
	for _, name := range []string{
		"google-chrome", "google-chrome-stable", "chromium", "chromium-browser", "chrome", "msedge", "brave-browser", "ego-lite",
	} {
		if path, err := exec.LookPath(name); err == nil {
			add(path)
		}
	}
	switch runtime.GOOS {
	case "darwin":
		for _, path := range []string{
			"/Applications/Google Chrome.app/Contents/MacOS/Google Chrome",
			"/Applications/Chromium.app/Contents/MacOS/Chromium",
			"/Applications/Microsoft Edge.app/Contents/MacOS/Microsoft Edge",
			"/Applications/Brave Browser.app/Contents/MacOS/Brave Browser",
			"/Applications/ego-lite.app/Contents/MacOS/ego-lite",
			"/Applications/Ego.app/Contents/MacOS/ego-lite",
		} {
			add(path)
		}
	case "linux":
		for _, path := range []string{
			"/usr/bin/google-chrome", "/usr/bin/chromium", "/usr/bin/chromium-browser",
			"/usr/bin/microsoft-edge", "/usr/bin/brave-browser", "/usr/bin/ego-lite",
			"/opt/google/chrome/chrome",
		} {
			add(path)
		}
	case "windows":
		for _, path := range []string{
			`C:\Program Files\Google\Chrome\Application\chrome.exe`,
			`C:\Program Files (x86)\Google\Chrome\Application\chrome.exe`,
			`C:\Program Files\Chromium\Application\chrome.exe`,
			`C:\Program Files (x86)\Microsoft\Edge\Application\msedge.exe`,
			`C:\Program Files\BraveSoftware\Brave-Browser\Application\brave.exe`,
		} {
			add(path)
		}
	}
	return candidates
}

func operationContext(ctx context.Context, timeout time.Duration) (context.Context, context.CancelFunc) {
	if ctx == nil {
		ctx = context.Background()
	}
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	return context.WithTimeout(ctx, timeout)
}
