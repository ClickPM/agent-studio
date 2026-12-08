package exporters

import (
	"context"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/artifact-studio/studio/internal/types"
)

// pageCapturingRenderer records the target URL of each render and, for
// file:// targets, the page content as it existed when the browser loaded it.
type pageCapturingRenderer struct {
	target string
	page   string
	width  int
	height int
}

func (r *pageCapturingRenderer) capture(target string) error {
	r.target = target
	parsed, err := url.Parse(target)
	if err != nil {
		return err
	}
	if parsed.Scheme == "file" {
		data, err := os.ReadFile(filepath.FromSlash(parsed.Path))
		if err != nil {
			return err
		}
		r.page = string(data)
	}
	return nil
}

func (r *pageCapturingRenderer) Snapshot(_ context.Context, target string, width, height int, _ string) ([]byte, error) {
	r.width, r.height = width, height
	return []byte("png-data"), r.capture(target)
}

func (r *pageCapturingRenderer) PrintPDF(_ context.Context, target string, _ bool) ([]byte, error) {
	return []byte("pdf-data"), r.capture(target)
}

func (r *pageCapturingRenderer) CaptureFrames(context.Context, string, int, int, int, float64, string) ([]string, error) {
	return nil, nil
}

func assertRenderedFromFile(t *testing.T, renderer *pageCapturingRenderer) {
	t.Helper()
	if !strings.HasPrefix(renderer.target, "file://") {
		t.Fatalf("browser target = %q, want a file:// page rendered from the stored JSON", renderer.target)
	}
	parsed, _ := url.Parse(renderer.target)
	if _, err := os.Stat(filepath.FromSlash(parsed.Path)); !os.IsNotExist(err) {
		t.Fatalf("render page %s was not removed after export (stat err %v)", parsed.Path, err)
	}
}

func TestDocsPDFRendersTheDocumentNotTheContentURL(t *testing.T) {
	root := t.TempDir()
	writeTestFile(t, root, "doc/doc.json", `{"title":"Handbook","tabs":[{"id":"a","title":"Alpha","content":{"type":"doc","content":[{"type":"paragraph","content":[{"type":"text","text":"Alpha body"}]},{"type":"image","attrs":{"src":"assets/pic.png","alt":"pic"}}]}},{"id":"b","title":"Beta","content":{"type":"doc","content":[{"type":"paragraph","content":[{"type":"text","text":"Beta body"}]}]}}]}`)
	writeTestFile(t, root, "assets/pic.png", "\x89PNG\r\n\x1a\nfake")
	renderer := &pageCapturingRenderer{}
	result, err := NewManager(renderer).Export(context.Background(), ExportRequest{
		ArtifactType: types.TypeDocs, Format: "pdf", RootDir: root,
		OutputPath: filepath.Join(t.TempDir(), "handbook.pdf"),
		// Docs have no index.html; the content URL must not be what is printed.
		TargetURL: "http://127.0.0.1:1/c/cap/doc/v1/index.html",
	})
	if err != nil {
		t.Fatal(err)
	}
	if string(result.Data) != "pdf-data" {
		t.Fatalf("pdf data = %q", result.Data)
	}
	assertRenderedFromFile(t, renderer)
	for _, want := range []string{"<h1>Handbook</h1>", "Alpha body", "Beta body", `src="data:image/png;base64,`, `http-equiv="Content-Security-Policy"`, "default-src &#39;none&#39;"} {
		if !strings.Contains(renderer.page, want) {
			t.Fatalf("printed page missing %q:\n%s", want, renderer.page)
		}
	}
	assertNoFileAccess(t, renderer.page)
}

// assertNoFileAccess checks that a page rendered from a local file cannot
// reach other local files: no <base>, and a CSP that never allows file:.
func assertNoFileAccess(t *testing.T, page string) {
	t.Helper()
	if strings.Contains(page, "<base") {
		t.Fatalf("render page sets a <base>:\n%s", page)
	}
	start := strings.Index(page, `http-equiv="Content-Security-Policy" content="`)
	if start < 0 {
		t.Fatalf("render page has no CSP:\n%s", page)
	}
	policy := page[start+len(`http-equiv="Content-Security-Policy" content="`):]
	policy = policy[:strings.Index(policy, `"`)]
	if strings.Contains(policy, "file:") || strings.Contains(policy, "'unsafe-eval'") || strings.Contains(policy, "script-src") {
		t.Fatalf("render page CSP allows local files or scripts: %s", policy)
	}
}

func TestWhiteboardPNGRendersTheBoard(t *testing.T) {
	root := t.TempDir()
	writeTestFile(t, root, "db/board/items.json", `{"width":640,"height":480,"items":[
		{"id":"r1","type":"rect","x":20,"y":20,"width":120,"height":80,"fill":"#dbeafe"},
		{"id":"t1","type":"text","x":260,"y":230,"width":220,"text":"Board caption"}
	]}`)
	renderer := &pageCapturingRenderer{}
	result, err := NewManager(renderer).Export(context.Background(), ExportRequest{
		ArtifactType: types.TypeWhiteboard, Format: "png", RootDir: root,
		OutputPath: filepath.Join(t.TempDir(), "board.png"),
		TargetURL:  "http://127.0.0.1:1/c/cap/board/v1/index.html",
	})
	if err != nil {
		t.Fatal(err)
	}
	if string(result.Data) != "png-data" {
		t.Fatalf("png data = %q", result.Data)
	}
	assertRenderedFromFile(t, renderer)
	if !strings.Contains(renderer.page, "<svg") || !strings.Contains(renderer.page, "Board caption") || strings.Contains(renderer.page, "<?xml") {
		t.Fatalf("snapshot page does not inline the board SVG:\n%s", renderer.page)
	}
	assertNoFileAccess(t, renderer.page)
	if renderer.width != 640 || renderer.height != 480 {
		t.Fatalf("snapshot size = %dx%d, want the board's 640x480", renderer.width, renderer.height)
	}
}

func TestWhiteboardPNGSize(t *testing.T) {
	cases := []struct {
		name                  string
		reqW, reqH            int
		svgW, svgH            float64
		wantWidth, wantHeight int
	}{
		{"explicit", 800, 600, 4000, 1000, 800, 600},
		{"width only keeps aspect", 1000, 0, 4000, 1000, 1000, 250},
		{"height only keeps aspect", 0, 500, 4000, 1000, 2000, 500},
		{"small board kept", 0, 0, 640, 480, 640, 480},
		{"large board capped", 0, 0, 4800, 1200, 2400, 600},
		{"degenerate board", 0, 0, 0, 0, 1, 1},
	}
	for _, tc := range cases {
		gotW, gotH := whiteboardPNGSize(tc.reqW, tc.reqH, tc.svgW, tc.svgH)
		if gotW != tc.wantWidth || gotH != tc.wantHeight {
			t.Errorf("%s: size = %dx%d, want %dx%d", tc.name, gotW, gotH, tc.wantWidth, tc.wantHeight)
		}
	}
}
