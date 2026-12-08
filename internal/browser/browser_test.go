package browser

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/artifact-studio/studio/internal/conformance"
	"github.com/artifact-studio/studio/internal/types"
)

func TestBrowserUnavailableIsTypedAndNeverPanics(t *testing.T) {
	controller, err := NewController(context.Background(), WithExecutablePath(filepath.Join(t.TempDir(), "missing-chrome")))
	if err == nil {
		controller.Close()
		t.Fatal("missing browser should fail")
	}
	if controller != nil {
		t.Error("failed launch returned a controller")
	}
	if !errors.Is(err, ErrBrowserUnavailable) {
		t.Errorf("error is not ErrBrowserUnavailable: %v", err)
	}
	var typed *BrowserUnavailableError
	if !errors.As(err, &typed) {
		t.Errorf("error is not *BrowserUnavailableError: %T", err)
	}
	if !strings.Contains(err.Error(), "CHROME_PATH") {
		t.Errorf("error lacks remediation: %v", err)
	}
}

func TestNilControllerOperationsFailCleanly(t *testing.T) {
	var controller *Controller
	if _, err := controller.Snapshot(context.Background(), "https://example.com", SnapshotOpts{}); !errors.Is(err, ErrBrowserUnavailable) {
		t.Errorf("Snapshot error: %v", err)
	}
	if _, err := controller.PrintPDF(context.Background(), "https://example.com", PDFOpts{}); !errors.Is(err, ErrBrowserUnavailable) {
		t.Errorf("PrintPDF error: %v", err)
	}
	if _, err := controller.CaptureFrames(context.Background(), "https://example.com", FrameOpts{}); err == nil {
		t.Error("CaptureFrames should require OutputDir")
	}
	if err := controller.Close(); err != nil {
		t.Errorf("nil Close: %v", err)
	}
}

func TestTargetURLValidation(t *testing.T) {
	for _, target := range []string{"javascript:alert(1)", "data:text/html,hello", "not a url", "https://"} {
		if _, err := (&Controller{}).TasteExtract(context.Background(), target); err == nil {
			t.Errorf("invalid URL %q was accepted", target)
		}
	}
}

func TestTasteToTokensProducesValidDesignSystem(t *testing.T) {
	profile := TasteProfile{
		URL: "https://example.com",
		Palette: []ColorSample{
			{Color: "rgb(255, 255, 255)", Count: 20, Role: "background"},
			{Color: "rgb(23, 23, 23)", Count: 15},
			{Color: "rgb(21, 94, 239)", Count: 4},
		},
		FontFamilies: []string{"Inter, sans-serif"},
		TypeScale:    []TypeSample{{Family: "Inter", Size: 16, Weight: 400, LineHeight: 1.5, Count: 10}},
		Radii:        []string{"4px", "8px"}, Shadows: []string{"0 1px 2px rgba(0,0,0,.1)"},
		Spacing: []float64{8, 16, 24}, Transitions: []TransitionSample{{Property: "opacity", Duration: 160}},
	}
	tokens := TasteToTokens(profile)
	data, err := json.MarshalIndent(tokens, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	project := filepath.Join(root, "project")
	if err := os.MkdirAll(project, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(project, "tokens.json"), data, 0o644); err != nil {
		t.Fatal(err)
	}
	diagnostics, err := conformance.CheckArtifact(root, types.TypeDesignSystem)
	if err != nil {
		t.Fatal(err)
	}
	for _, diagnostic := range diagnostics {
		t.Errorf("generated tokens failed conformance: %+v", diagnostic)
	}
	theme := tokens["themes"].(map[string]any)["light"].(map[string]any)
	colors := theme["colors"].(map[string]any)
	if colors["background"] != "#ffffff" || colors["foreground"] != "#171717" || colors["primary"] != "#155eef" {
		t.Errorf("semantic colors: %+v", colors)
	}
	if tokens["metadata"].(map[string]any)["sourceURL"] != profile.URL {
		t.Error("source URL missing from metadata")
	}
}

func TestTasteToTokensHandlesEmptyProfile(t *testing.T) {
	tokens := TasteToTokens(TasteProfile{})
	if tokens["themes"] == nil || tokens["contrastPairs"] == nil {
		t.Fatalf("empty profile produced incomplete tokens: %+v", tokens)
	}
}

func TestBrowserCandidatesIncludeMacOSApps(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("macOS application paths are only returned on darwin")
	}
	candidates := browserCandidates("")
	for _, want := range []string{
		"/Applications/ego lite.app/Contents/MacOS/ego lite",
		"/Applications/Arc.app/Contents/MacOS/Arc",
	} {
		if !containsCandidate(candidates, want) {
			t.Errorf("browser candidates missing %q: %v", want, candidates)
		}
	}
}

func TestBrowserCandidatesExplicitPathIsPinned(t *testing.T) {
	explicit := filepath.Join(t.TempDir(), "pinned-chrome")
	candidates := browserCandidates(explicit)
	if len(candidates) != 1 || candidates[0] != explicit {
		t.Errorf("explicit path was not pinned: %v", candidates)
	}
}

func TestPlaywrightBrowserCandidates(t *testing.T) {
	cacheDir := t.TempDir()
	mcpCacheDir := t.TempDir()
	missingCacheDir := filepath.Join(t.TempDir(), "missing")

	macChromium := filepath.Join(cacheDir, "chromium-1200", "chrome-mac-arm64", "Chromium.app", "Contents", "MacOS", "Chromium")
	macChrome := filepath.Join(cacheDir, "chromium-1194", "chrome-mac-x64", "Google Chrome for Testing.app", "Contents", "MacOS", "Google Chrome for Testing")
	headlessShell := filepath.Join(cacheDir, "chromium_headless_shell-1201", "chrome-mac-arm64", "headless_shell")
	linuxChrome := filepath.Join(cacheDir, "chromium-1194", "chrome-linux", "chrome")
	linuxHeadless := filepath.Join(cacheDir, "chromium_headless_shell-1194", "chrome-linux", "chrome-headless-shell")
	mcpChromium := filepath.Join(mcpCacheDir, "mcp-chrome-alpha", "chrome-mac-arm64", "Chromium.app", "Contents", "MacOS", "Chromium")
	newestMCPChrome := filepath.Join(mcpCacheDir, "mcp-chrome-beta", "browsers", "chromium-1202", "chrome-mac", "Google Chrome for Testing.app", "Contents", "MacOS", "Google Chrome for Testing")
	nonExecutable := filepath.Join(cacheDir, "chromium-9999", "chrome-mac", "Chromium.app", "Contents", "MacOS", "Chromium")

	for _, path := range []string{macChromium, macChrome, headlessShell, linuxChrome, linuxHeadless, mcpChromium, newestMCPChrome} {
		writeExecutable(t, path)
	}
	writeNonExecutable(t, nonExecutable)

	candidates := playwrightBrowserCandidates(cacheDir, mcpCacheDir, missingCacheDir)
	for _, want := range []string{macChromium, macChrome, headlessShell, linuxChrome, linuxHeadless, mcpChromium, newestMCPChrome} {
		if !containsCandidate(candidates, want) {
			t.Errorf("Playwright candidates missing %q: %v", want, candidates)
		}
	}
	if containsCandidate(candidates, nonExecutable) {
		t.Errorf("non-executable file was discovered: %v", candidates)
	}
	seen := make(map[string]struct{}, len(candidates))
	for _, candidate := range candidates {
		if _, exists := seen[candidate]; exists {
			t.Errorf("duplicate Playwright candidate %q", candidate)
		}
		seen[candidate] = struct{}{}
	}
	if again := playwrightBrowserCandidates(mcpCacheDir, cacheDir, missingCacheDir); !reflect.DeepEqual(candidates, again) {
		t.Errorf("candidate order depends on cache directory order: %v vs %v", candidates, again)
	}
	if len(candidates) > 0 && candidates[0] != newestMCPChrome {
		t.Errorf("newest Playwright revision was not first: %v", candidates)
	}
}

func TestControllerSnapshotSurvivesLaunchCancellation(t *testing.T) {
	launchCtx, cancelLaunch := context.WithCancel(context.Background())
	controller, err := NewController(launchCtx)
	cancelLaunch()
	if err != nil {
		if errors.Is(err, ErrBrowserUnavailable) {
			t.Skipf("no local browser available: %v", err)
		}
		t.Fatalf("NewController: %v", err)
	}
	if controller == nil {
		t.Fatal("NewController returned a nil controller")
	}
	t.Cleanup(func() {
		if err := controller.Close(); err != nil {
			t.Errorf("Close: %v", err)
		}
	})

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte(`<!doctype html><html><body style="background:#155eef;color:white;display:grid;place-items:center;min-height:100vh;margin:0"><h1>Snapshot lifecycle</h1></body></html>`))
	}))
	defer server.Close()

	snapshotCtx, cancelSnapshot := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancelSnapshot()
	png, err := controller.Snapshot(snapshotCtx, server.URL, SnapshotOpts{Width: 640, Height: 480, Timeout: 20 * time.Second})
	if err != nil {
		t.Fatalf("Snapshot after launch context cancellation: %v", err)
	}
	if !bytes.HasPrefix(png, []byte("\x89PNG\r\n\x1a\n")) {
		t.Fatal("Snapshot did not return PNG bytes")
	}
}

func TestOptionalBrowserIntegration(t *testing.T) {
	if os.Getenv("STUDIO_BROWSER_INTEGRATION") != "1" {
		t.Skip("set STUDIO_BROWSER_INTEGRATION=1 to exercise real Chromium")
	}
	controller, err := NewController(context.Background())
	if err != nil {
		t.Skipf("no local browser: %v", err)
	}
	defer controller.Close()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte(`<!doctype html><html><head><style>
			:root { font-family: Inter, sans-serif; background: #ffffff; color: #171717; }
			body { margin: 0; min-height: 100dvh; display: grid; place-items: center; }
			main { padding: 32px; border-radius: 12px; background: #ffffff; box-shadow: 0 2px 8px rgb(0 0 0 / 0.12); }
			button { background: #155eef; color: white; border: 0; padding: 12px 20px; border-radius: 8px; transition: opacity 160ms; }
			</style></head><body><main><h1>Browser integration</h1><button>Continue</button></main>
			<script>window.__STUDIO_SET_TIME__ = (t) => { document.querySelector('h1').style.opacity = String(Math.min(1, t + 0.1)); };</script>
			</body></html>`))
	}))
	defer server.Close()
	ctx := context.Background()
	profile, err := controller.TasteExtract(ctx, server.URL)
	if err != nil {
		t.Fatal(err)
	}
	if len(profile.Palette) == 0 || len(profile.FontFamilies) == 0 || len(profile.TypeScale) == 0 {
		t.Errorf("incomplete taste profile: %+v", profile)
	}
	png, err := controller.Snapshot(ctx, server.URL, SnapshotOpts{Width: 800, Height: 600})
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.HasPrefix(png, []byte("\x89PNG\r\n\x1a\n")) {
		t.Error("Snapshot did not return PNG bytes")
	}
	pdf, err := controller.PrintPDF(ctx, server.URL, PDFOpts{PrintBackground: true})
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.HasPrefix(pdf, []byte("%PDF-")) {
		t.Error("PrintPDF did not return PDF bytes")
	}
	frames, err := controller.CaptureFrames(ctx, server.URL, FrameOpts{OutputDir: t.TempDir(), FPS: 2, EndTime: 1, Width: 640, Height: 480})
	if err != nil {
		t.Fatal(err)
	}
	if len(frames) != 2 {
		t.Fatalf("got %d frames", len(frames))
	}
	for _, frame := range frames {
		if _, err := os.Stat(frame); err != nil {
			t.Error(err)
		}
	}
}

func containsCandidate(candidates []string, want string) bool {
	for _, candidate := range candidates {
		if candidate == want {
			return true
		}
	}
	return false
}

func writeExecutable(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0o755); err != nil {
		t.Fatal(err)
	}
}

func writeNonExecutable(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("not executable\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0o644); err != nil {
		t.Fatal(err)
	}
}
