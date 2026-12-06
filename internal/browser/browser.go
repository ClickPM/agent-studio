// Package browser provides a small, panic-free go-rod controller for artifact
// rendering, taste extraction, and deterministic frame capture.
package browser

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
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
	cancel   context.CancelFunc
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
		// The launch context only bounds startup. Keep the connected browser on
		// an independent lifecycle context so returning from NewController (and
		// cancelling launchContext) cannot tear down its CDP connection.
		attemptCtx, attemptCancel := context.WithCancel(context.Background())
		stopCancel := context.AfterFunc(launchContext, attemptCancel)
		launch := launcher.New().
			Bin(candidate).
			Headless(config.headless).
			NoSandbox(config.noSandbox).
			Leakless(false).
			Context(attemptCtx)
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
			stopCancel()
			attemptCancel()
			cleanupFailedLaunch(launch)
			causes = append(causes, launchErr)
			continue
		}
		browser := rod.New().ControlURL(controlURL).Context(attemptCtx)
		if connectErr := browser.Connect(); connectErr != nil {
			stopCancel()
			attemptCancel()
			cleanupFailedLaunch(launch)
			causes = append(causes, connectErr)
			continue
		}
		if !stopCancel() && launchContext.Err() != nil {
			cleanupFailedLaunch(launch)
			return nil, launchContext.Err()
		}
		return &Controller{browser: browser, launcher: launch, cancel: attemptCancel}, nil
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
			if c.launcher != nil && c.launcher.PID() != 0 {
				c.launcher.Kill()
			}
		}
	}
	if c.cancel != nil {
		c.cancel()
	}
	if c.launcher != nil {
		c.launcher.Cleanup()
	}
	return errors.Join(errs...)
}

// cleanupFailedLaunch terminates a partially started attempt. Cleanup waits on
// the launcher exit channel, which is never closed when Launch fails before a
// process starts, so only call it once a PID exists.
func cleanupFailedLaunch(launch *launcher.Launcher) {
	if launch == nil || launch.PID() == 0 {
		return
	}
	launch.Kill()
	launch.Cleanup()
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
			"/Applications/ego lite.app/Contents/MacOS/ego lite",
			"/Applications/Ego.app/Contents/MacOS/ego-lite",
			"/Applications/Arc.app/Contents/MacOS/Arc",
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
	if home, err := os.UserHomeDir(); err == nil && strings.TrimSpace(home) != "" {
		var cacheDirs []string
		switch runtime.GOOS {
		case "darwin":
			cacheDirs = []string{
				filepath.Join(home, "Library", "Caches", "ms-playwright"),
				filepath.Join(home, "Library", "Caches", "ms-playwright-mcp"),
			}
		case "linux":
			cacheDirs = []string{
				filepath.Join(home, ".cache", "ms-playwright"),
				filepath.Join(home, ".cache", "ms-playwright-mcp"),
			}
		}
		for _, candidate := range playwrightBrowserCandidates(cacheDirs...) {
			add(candidate)
		}
	}
	return candidates
}

// playwrightBrowserCandidates discovers Chromium executables in the bounded
// directory layouts used by Playwright and Playwright MCP. It deliberately
// avoids a recursive scan of each cache: standard installations are matched by
// fixed-depth globs, and MCP's variable app-bundle layout is walked with a small
// depth limit. WalkDir does not follow symlinks, so cache links cannot loop.
func playwrightBrowserCandidates(cacheDirs ...string) []string {
	found := make(map[string]struct{})
	patterns := []string{
		"chromium-*/chrome-mac*/Google Chrome for Testing.app/Contents/MacOS/Google Chrome for Testing",
		"chromium-*/chrome-mac*/Chromium.app/Contents/MacOS/Chromium",
		"chromium_headless_shell-*/chrome-*/headless_shell",
		"chromium_headless_shell-*/chrome-*/chrome-headless-shell",
		"chromium-*/chrome-linux/chrome",
		"chromium_headless_shell-*/chrome-linux/headless_shell",
		"chromium_headless_shell-*/chrome-linux/chrome-headless-shell",
		"chromium-*/chrome-win*/chrome.exe",
		"chromium_headless_shell-*/chrome-win*/headless_shell.exe",
		"chromium_headless_shell-*/chrome-win*/chrome-headless-shell.exe",
	}
	for _, cacheDir := range cacheDirs {
		cacheDir = strings.TrimSpace(cacheDir)
		if cacheDir == "" {
			continue
		}
		info, err := os.Stat(cacheDir)
		if err != nil || !info.IsDir() {
			continue
		}
		for _, pattern := range patterns {
			matches, err := filepath.Glob(filepath.Join(cacheDir, filepath.FromSlash(pattern)))
			if err != nil {
				continue
			}
			for _, match := range matches {
				addExecutableCandidate(found, match)
			}
		}

		mcpDirs, err := filepath.Glob(filepath.Join(cacheDir, "mcp-chrome-*"))
		if err != nil {
			continue
		}
		for _, mcpDir := range mcpDirs {
			info, err := os.Stat(mcpDir)
			if err != nil || !info.IsDir() {
				continue
			}
			collectPlaywrightExecutables(mcpDir, 8, found)
		}
	}

	candidates := make([]string, 0, len(found))
	for candidate := range found {
		candidates = append(candidates, candidate)
	}
	sort.Slice(candidates, func(i, j int) bool {
		leftRevision, leftOK := playwrightRevision(candidates[i])
		rightRevision, rightOK := playwrightRevision(candidates[j])
		if leftOK != rightOK {
			return leftOK
		}
		if leftOK && leftRevision != rightRevision {
			return leftRevision > rightRevision
		}
		return candidates[i] > candidates[j]
	})
	return candidates
}

func collectPlaywrightExecutables(rootDir string, maxDepth int, found map[string]struct{}) {
	_ = filepath.WalkDir(rootDir, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil || entry.Type()&os.ModeSymlink != 0 {
			if entry != nil && entry.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		rel, err := filepath.Rel(rootDir, path)
		if err != nil {
			return nil
		}
		depth := 0
		if rel != "." {
			depth = strings.Count(rel, string(filepath.Separator)) + 1
		}
		if entry.IsDir() {
			if depth >= maxDepth {
				return filepath.SkipDir
			}
			return nil
		}
		if depth <= maxDepth && isPlaywrightExecutableName(entry.Name()) {
			addExecutableCandidate(found, path)
		}
		return nil
	})
}

func addExecutableCandidate(found map[string]struct{}, path string) {
	if !isExecutableFile(path) {
		return
	}
	absolute, err := filepath.Abs(path)
	if err == nil {
		path = absolute
	}
	found[filepath.Clean(path)] = struct{}{}
}

func isExecutableFile(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular() && info.Mode().Perm()&0o111 != 0
}

func isPlaywrightExecutableName(name string) bool {
	switch strings.ToLower(name) {
	case "chrome", "chrome.exe", "chromium", "chromium.exe", "chromium-browser",
		"headless_shell", "headless_shell.exe", "chrome-headless-shell", "chrome-headless-shell.exe",
		"google chrome", "google chrome.exe", "google chrome for testing", "google chrome for testing.exe":
		return true
	default:
		return false
	}
}

func playwrightRevision(candidate string) (int64, bool) {
	for _, component := range strings.Split(filepath.ToSlash(candidate), "/") {
		lower := strings.ToLower(component)
		for _, prefix := range []string{"chromium_headless_shell-", "chromium-"} {
			if !strings.HasPrefix(lower, prefix) {
				continue
			}
			digits := lower[len(prefix):]
			end := 0
			for end < len(digits) && digits[end] >= '0' && digits[end] <= '9' {
				end++
			}
			if end == 0 {
				continue
			}
			revision, err := strconv.ParseInt(digits[:end], 10, 64)
			if err == nil {
				return revision, true
			}
		}
	}
	return 0, false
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
