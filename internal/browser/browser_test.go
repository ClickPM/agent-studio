package browser_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/agent-studio/studio/internal/browser"
	"github.com/agent-studio/studio/internal/conformance"
	"github.com/agent-studio/studio/internal/types"
)

func TestBrowserUnavailableIsTypedAndNeverPanics(t *testing.T) {
	controller, err := browser.NewController(context.Background(), browser.WithExecutablePath(filepath.Join(t.TempDir(), "missing-chrome")))
	if err == nil {
		controller.Close()
		t.Fatal("missing browser should fail")
	}
	if controller != nil {
		t.Error("failed launch returned a controller")
	}
	if !errors.Is(err, browser.ErrBrowserUnavailable) {
		t.Errorf("error is not ErrBrowserUnavailable: %v", err)
	}
	var typed *browser.BrowserUnavailableError
	if !errors.As(err, &typed) {
		t.Errorf("error is not *BrowserUnavailableError: %T", err)
	}
	if !strings.Contains(err.Error(), "CHROME_PATH") {
		t.Errorf("error lacks remediation: %v", err)
	}
}

func TestNilControllerOperationsFailCleanly(t *testing.T) {
	var controller *browser.Controller
	if _, err := controller.Snapshot(context.Background(), "https://example.com", browser.SnapshotOpts{}); !errors.Is(err, browser.ErrBrowserUnavailable) {
		t.Errorf("Snapshot error: %v", err)
	}
	if _, err := controller.PrintPDF(context.Background(), "https://example.com", browser.PDFOpts{}); !errors.Is(err, browser.ErrBrowserUnavailable) {
		t.Errorf("PrintPDF error: %v", err)
	}
	if _, err := controller.CaptureFrames(context.Background(), "https://example.com", browser.FrameOpts{}); err == nil {
		t.Error("CaptureFrames should require OutputDir")
	}
	if err := controller.Close(); err != nil {
		t.Errorf("nil Close: %v", err)
	}
}

func TestTargetURLValidation(t *testing.T) {
	for _, target := range []string{"javascript:alert(1)", "data:text/html,hello", "not a url", "https://"} {
		if _, err := (&browser.Controller{}).TasteExtract(context.Background(), target); err == nil {
			t.Errorf("invalid URL %q was accepted", target)
		}
	}
}

func TestTasteToTokensProducesValidDesignSystem(t *testing.T) {
	profile := browser.TasteProfile{
		URL: "https://example.com",
		Palette: []browser.ColorSample{
			{Color: "rgb(255, 255, 255)", Count: 20, Role: "background"},
			{Color: "rgb(23, 23, 23)", Count: 15},
			{Color: "rgb(21, 94, 239)", Count: 4},
		},
		FontFamilies: []string{"Inter, sans-serif"},
		TypeScale:    []browser.TypeSample{{Family: "Inter", Size: 16, Weight: 400, LineHeight: 1.5, Count: 10}},
		Radii:        []string{"4px", "8px"}, Shadows: []string{"0 1px 2px rgba(0,0,0,.1)"},
		Spacing: []float64{8, 16, 24}, Transitions: []browser.TransitionSample{{Property: "opacity", Duration: 160}},
	}
	tokens := browser.TasteToTokens(profile)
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
	tokens := browser.TasteToTokens(browser.TasteProfile{})
	if tokens["themes"] == nil || tokens["contrastPairs"] == nil {
		t.Fatalf("empty profile produced incomplete tokens: %+v", tokens)
	}
}

func TestOptionalBrowserIntegration(t *testing.T) {
	if os.Getenv("STUDIO_BROWSER_INTEGRATION") != "1" {
		t.Skip("set STUDIO_BROWSER_INTEGRATION=1 to exercise real Chromium")
	}
	controller, err := browser.NewController(context.Background())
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
	png, err := controller.Snapshot(ctx, server.URL, browser.SnapshotOpts{Width: 800, Height: 600})
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.HasPrefix(png, []byte("\x89PNG\r\n\x1a\n")) {
		t.Error("Snapshot did not return PNG bytes")
	}
	pdf, err := controller.PrintPDF(ctx, server.URL, browser.PDFOpts{PrintBackground: true})
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.HasPrefix(pdf, []byte("%PDF-")) {
		t.Error("PrintPDF did not return PDF bytes")
	}
	frames, err := controller.CaptureFrames(ctx, server.URL, browser.FrameOpts{OutputDir: t.TempDir(), FPS: 2, EndTime: 1, Width: 640, Height: 480})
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
