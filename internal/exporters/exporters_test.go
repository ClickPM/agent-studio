package exporters

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/artifact-studio/studio/internal/types"
	"github.com/xuri/excelize/v2"
)

func writeTestFile(t *testing.T, root, relative, content string) {
	t.Helper()
	path := filepath.Join(root, relative)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func exportTestArtifact(t *testing.T, artifactType types.ArtifactTypeID, format, root, output string) *ExportResult {
	t.Helper()
	manager := NewManager(nil)
	result, err := manager.Export(context.Background(), ExportRequest{
		ArtifactType: artifactType,
		Format:       format,
		RootDir:      root,
		OutputPath:   output,
	})
	if err != nil {
		t.Fatalf("export %s/%s: %v", artifactType, format, err)
	}
	return result
}

func openTestZip(t *testing.T, path string) *zip.ReadCloser {
	t.Helper()
	reader, err := zip.OpenReader(path)
	if err != nil {
		t.Fatalf("open zip %s: %v", path, err)
	}
	t.Cleanup(func() { reader.Close() })
	return reader
}

func zipEntry(t *testing.T, reader *zip.ReadCloser, name string) []byte {
	t.Helper()
	for _, file := range reader.File {
		if file.Name != name {
			continue
		}
		reader, err := file.Open()
		if err != nil {
			t.Fatal(err)
		}
		defer reader.Close()
		data, err := io.ReadAll(reader)
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	t.Fatalf("zip entry %s not found", name)
	return nil
}

func assertValidXML(t *testing.T, name string, data []byte) {
	t.Helper()
	decoder := xml.NewDecoder(bytes.NewReader(data))
	for {
		_, err := decoder.Token()
		if err == io.EOF {
			return
		}
		if err != nil {
			t.Fatalf("invalid XML in %s: %v", name, err)
		}
	}
}

func TestPPTXExportCreatesValidOOXML(t *testing.T) {
	root := t.TempDir()
	writeTestFile(t, root, "project/deck.json", `{
		"title":"Launch deck",
		"slides":[
			{"id":"one","title":"Welcome","html":"<h1>Hello</h1><p>First slide body</p>","speakerNotes":"Remember the opening"},
			{"id":"two","title":"Details","htmlFile":"slides/two.dc.html","notes":"Second slide notes"}
		]
	}`)
	writeTestFile(t, root, "project/slides/two.dc.html", `<!doctype html><html><head><style>.x{color:red}</style></head><body><x-dc><h1>Details</h1><ul><li>Alpha</li><li>Beta</li></ul></x-dc></body></html>`)
	output := filepath.Join(t.TempDir(), "deck.pptx")
	exportTestArtifact(t, types.TypeSlides, "pptx", root, output)

	reader := openTestZip(t, output)
	required := []string{
		"[Content_Types].xml",
		"_rels/.rels",
		"ppt/presentation.xml",
		"ppt/_rels/presentation.xml.rels",
		"ppt/slideMasters/slideMaster1.xml",
		"ppt/slideLayouts/slideLayout1.xml",
		"ppt/slides/slide1.xml",
		"ppt/slides/slide2.xml",
		"ppt/notesSlides/notesSlide1.xml",
		"ppt/notesSlides/notesSlide2.xml",
	}
	for _, name := range required {
		data := zipEntry(t, reader, name)
		assertValidXML(t, name, data)
	}
	slide1 := string(zipEntry(t, reader, "ppt/slides/slide1.xml"))
	if !strings.Contains(slide1, "Welcome") || !strings.Contains(slide1, "First slide body") {
		t.Fatalf("slide 1 did not contain extracted text: %s", slide1)
	}
	notes1 := string(zipEntry(t, reader, "ppt/notesSlides/notesSlide1.xml"))
	if !strings.Contains(notes1, "Remember the opening") {
		t.Fatalf("speaker notes missing from notes slide: %s", notes1)
	}
	presentation := string(zipEntry(t, reader, "ppt/presentation.xml"))
	if !strings.Contains(presentation, `id="256"`) || !strings.Contains(presentation, `id="257"`) {
		t.Fatalf("presentation does not reference both slides: %s", presentation)
	}
}

func TestDOCXExportCreatesValidOOXML(t *testing.T) {
	root := t.TempDir()
	writeTestFile(t, root, "doc/doc.json", `{
		"title":"Operations guide",
		"tabs":[{
			"id":"intro","title":"Introduction",
			"content":{"type":"doc","content":[
				{"type":"heading","attrs":{"level":2},"content":[{"type":"text","text":"Getting started"}]},
				{"type":"paragraph","content":[{"type":"text","text":"Follow the checklist."}]},
				{"type":"bulletList","content":[{"type":"listItem","content":[{"type":"paragraph","content":[{"type":"text","text":"First item"}]}]}]},
				{"type":"orderedList","content":[{"type":"listItem","content":[{"type":"paragraph","content":[{"type":"text","text":"Second item"}]}]}]},
				{"type":"table","content":[
					{"type":"tableRow","content":[{"type":"tableHeader","content":[{"type":"paragraph","content":[{"type":"text","text":"Name"}]}]},{"type":"tableHeader","content":[{"type":"paragraph","content":[{"type":"text","text":"Value"}]}]}]},
					{"type":"tableRow","content":[{"type":"tableCell","content":[{"type":"paragraph","content":[{"type":"text","text":"Rate"}]}]},{"type":"tableCell","content":[{"type":"paragraph","content":[{"type":"text","text":"60"}]}]}]}
				]}
			]}
		}]
	}`)
	output := filepath.Join(t.TempDir(), "guide.docx")
	exportTestArtifact(t, types.TypeDocs, "docx", root, output)

	reader := openTestZip(t, output)
	for _, name := range []string{"[Content_Types].xml", "_rels/.rels", "word/document.xml", "word/styles.xml", "word/numbering.xml", "word/_rels/document.xml.rels"} {
		data := zipEntry(t, reader, name)
		assertValidXML(t, name, data)
	}
	document := string(zipEntry(t, reader, "word/document.xml"))
	for _, expected := range []string{"Operations guide", "Introduction", "Getting started", "First item", "Second item", "<w:tbl>", "Rate", "60"} {
		if !strings.Contains(document, expected) {
			t.Fatalf("DOCX document missing %q", expected)
		}
	}
	if !strings.Contains(document, `<w:numId w:val="1"/>`) || !strings.Contains(document, `<w:numId w:val="2"/>`) {
		t.Fatal("DOCX lists do not reference numbering definitions")
	}
}

func TestEvalWorkbookXLSXAndCSV(t *testing.T) {
	root := t.TempDir()
	writeTestFile(t, root, "sheet/sheet.json", `{
		"activeSheet":"Data",
		"sheets":[{
			"name":"Data","header":false,
			"rows":[[10],[20],[30],[{"formula":"=SUM(A1:A3)"}],[{"formula":"=A4*2"}]],
			"columnWidths":[18]
		}]
	}`)
	sheetPath := filepath.Join(root, "sheet", "sheet.json")
	values, err := EvalWorkbook(sheetPath)
	if err != nil {
		t.Fatal(err)
	}
	if got := values["Data"][3][0]; got != "60" {
		t.Fatalf("formula result = %q, want 60", got)
	}
	if got := values["Data"][4][0]; got != "120" {
		t.Fatalf("dependent formula result = %q, want 120", got)
	}

	xlsxPath := filepath.Join(t.TempDir(), "workbook.xlsx")
	exportTestArtifact(t, types.TypeSheets, "xlsx", root, xlsxPath)
	file, err := excelize.OpenFile(xlsxPath)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	if got, err := file.GetCellValue("Data", "A1"); err != nil || got != "10" {
		t.Fatalf("A1 = %q, %v; want 10", got, err)
	}
	if got, err := file.GetCellFormula("Data", "A4"); err != nil || got != "=SUM(A1:A3)" {
		t.Fatalf("A4 formula = %q, %v", got, err)
	}
	if got, err := file.GetColWidth("Data", "A"); err != nil || got < 17.9 || got > 18.1 {
		t.Fatalf("column A width = %v, %v; want 18", got, err)
	}

	csvPath := filepath.Join(t.TempDir(), "workbook.csv")
	exportTestArtifact(t, types.TypeSheets, "csv", root, csvPath)
	csvData, err := os.ReadFile(csvPath)
	if err != nil {
		t.Fatal(err)
	}
	rows, err := csv.NewReader(bytes.NewReader(csvData)).ReadAll()
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 5 || rows[3][0] != "60" || rows[4][0] != "120" {
		t.Fatalf("unexpected CSV values: %#v", rows)
	}

	imported, err := ImportCSV([]byte("name,value\nAlpha,1\nBeta,2\n"), "Imported")
	if err != nil {
		t.Fatal(err)
	}
	var workbook sheetWorkbook
	if err := json.Unmarshal(imported, &workbook); err != nil {
		t.Fatal(err)
	}
	if len(workbook.Sheets) != 1 || workbook.Sheets[0].Name != "Imported" {
		t.Fatalf("unexpected imported workbook: %#v", workbook)
	}
	if got := stringValue(workbook.Sheets[0].Rows[1][1].Value); got != "1" {
		t.Fatalf("imported B2 = %q, want 1", got)
	}
}

func TestWhiteboardSVGContainsRealVectorShapes(t *testing.T) {
	root := t.TempDir()
	writeTestFile(t, root, "db/board/items.json", `{
		"width":640,"height":480,
		"items":[
			{"id":"r1","type":"rect","x":20,"y":20,"width":120,"height":80,"fill":"#dbeafe"},
			{"id":"e1","type":"ellipse","x":180,"y":20,"width":80,"height":50,"fill":"#dcfce7"},
			{"id":"p1","type":"polygon","points":[{"x":20,"y":110},{"x":70,"y":70},{"x":120,"y":110}],"fill":"#fef3c7"},
			{"id":"a1","type":"arrow","x1":20,"y1":140,"x2":220,"y2":140,"stroke":"#dc2626"},
			{"id":"f1","type":"freehand","points":[{"x":30,"y":220},{"x":60,"y":200},{"x":90,"y":240},{"x":120,"y":215}],"stroke":"#2563eb"},
			{"id":"s1","type":"sticky","x":260,"y":40,"width":220,"height":150,"text":"Remember to wrap this sticky note across several lines"},
			{"id":"t1","type":"text","x":260,"y":230,"width":220,"text":"Plain text"},
			{"id":"fr1","type":"frame","x":20,"y":300,"width":500,"height":120,"name":"Section"}
		]
	}`)
	output := filepath.Join(t.TempDir(), "board.svg")
	exportTestArtifact(t, types.TypeWhiteboard, "svg", root, output)
	data, err := os.ReadFile(output)
	if err != nil {
		t.Fatal(err)
	}
	assertValidXML(t, "board.svg", data)
	svg := string(data)
	for _, expected := range []string{"<rect", "<ellipse", "<polygon", "<line", `marker-end="url(#arrowhead)"`, "<path", "<tspan", "Remember to wrap", "Section"} {
		if !strings.Contains(svg, expected) {
			t.Fatalf("SVG missing %q", expected)
		}
	}
}

func TestDesignFigmaHTMLAndZipExcludeDotFiles(t *testing.T) {
	root := t.TempDir()
	writeTestFile(t, root, "project/canvas.json", `{"title":"Marketing site","artboards":[{"id":"a","name":"Home","width":800,"height":600,"htmlFile":"a.dc.html"},{"id":"b","name":"About","width":800,"height":600,"html":"<x-dc><h1>About board</h1></x-dc>"}]}`)
	writeTestFile(t, root, "project/a.dc.html", `<!doctype html><html><head><link rel="stylesheet" href="a.css"></head><body><x-dc><h1>Home board</h1><p>Hello</p></x-dc></body></html>`)
	writeTestFile(t, root, "project/a.css", `.home{color:rgb(37, 99, 235)}`)
	writeTestFile(t, root, "project/tokens.css", `:root{--brand:rgb(37, 99, 235)}`)
	writeTestFile(t, root, "project/assets/logo.txt", "asset")
	writeTestFile(t, root, "project/.secret", "do not package")
	writeTestFile(t, root, "project/assets/.hidden", "do not package")
	writeTestFile(t, root, "project/.hidden-dir/file.txt", "do not package")

	htmlPath := filepath.Join(t.TempDir(), "figma.html")
	exportTestArtifact(t, types.TypeDesign, "figma-html", root, htmlPath)
	htmlData, err := os.ReadFile(htmlPath)
	if err != nil {
		t.Fatal(err)
	}
	html := string(htmlData)
	for _, expected := range []string{"Home board", "About board", ".home{color:rgb(37, 99, 235)}", "--brand:rgb(37, 99, 235)"} {
		if !strings.Contains(html, expected) {
			t.Fatalf("figma HTML missing %q", expected)
		}
	}
	if strings.Contains(strings.ToLower(html), "<iframe") {
		t.Fatal("figma HTML must not contain nested iframes")
	}
	if strings.Contains(strings.ToLower(html), "rel=\"stylesheet\"") {
		t.Fatal("figma HTML still references an external stylesheet")
	}

	zipPath := filepath.Join(t.TempDir(), "design.zip")
	exportTestArtifact(t, types.TypeDesign, "zip", root, zipPath)
	reader := openTestZip(t, zipPath)
	zipEntry(t, reader, "project/canvas.json")
	zipEntry(t, reader, "project/assets/logo.txt")
	for _, file := range reader.File {
		if strings.HasPrefix(file.Name, "project/.") || strings.Contains(file.Name, "/.") {
			t.Fatalf("zip included hidden dot-file: %s", file.Name)
		}
	}
}

func TestDesignHTMLPreservesRawStyleCSS(t *testing.T) {
	root := t.TempDir()
	writeTestFile(t, root, "project/canvas.json", `{"artboards":[{"id":"a","htmlFile":"a.dc.html"}]}`)
	writeTestFile(t, root, "project/a.dc.html", `<!doctype html><html><head><style>[data-theme="dark"] .a > .b { font-family: 'JetBrains Mono', monospace; }</style></head><body><x-dc><div class="a">Raw CSS</div></x-dc></body></html>`)

	for _, format := range []string{"html", "figma-html"} {
		t.Run(format, func(t *testing.T) {
			output := filepath.Join(t.TempDir(), "design.html")
			exportTestArtifact(t, types.TypeDesign, format, root, output)
			data, err := os.ReadFile(output)
			if err != nil {
				t.Fatal(err)
			}
			html := string(data)
			const wantCSS = `[data-theme="dark"] .a > .b { font-family: 'JetBrains Mono', monospace; }`
			if !strings.Contains(html, wantCSS) {
				t.Fatalf("exported HTML does not preserve raw CSS: %s", html)
			}
			for _, escaped := range []string{"&#34;", "&#39;", "&gt;"} {
				if strings.Contains(html, escaped) {
					t.Fatalf("exported HTML contains escaped CSS %q: %s", escaped, html)
				}
			}
		})
	}
}

func TestDesignHTMLUsesDesignSystemTokensPath(t *testing.T) {
	root := t.TempDir()
	writeTestFile(t, root, "project/canvas.json", `{"artboards":[{"id":"a","html":"<x-dc><h1>Tokens</h1></x-dc>"}]}`)
	writeTestFile(t, root, "project/design-system/tokens.css", `:root{--design-system-only:#123456}`)
	output := filepath.Join(t.TempDir(), "design.html")
	exportTestArtifact(t, types.TypeDesign, "html", root, output)
	data, err := os.ReadFile(output)
	if err != nil {
		t.Fatal(err)
	}
	html := string(data)
	if !strings.Contains(html, `<style data-studio-tokens>:root{--design-system-only:#123456}</style>`) {
		t.Fatalf("design HTML did not inline project/design-system/tokens.css: %s", html)
	}
}

func TestDesignHTMLMergesDocumentAndCanvasProps(t *testing.T) {
	const documentHTML = `<!doctype html><html><head></head><body><x-dc><h1>{{ title }}</h1><p>{{ shared }} / {{ docOnly }}</p></x-dc><script type="text/x-dc" data-dc-script data-props='{"title":"Document title","shared":"document","docOnly":"document only"}'></script></body></html>`
	tests := []struct {
		name      string
		propsJSON string
		want      []string
	}{
		{name: "document props without canvas props", want: []string{"Document title", "document / document only"}},
		{name: "canvas props override document props", propsJSON: `,"props":{"title":"Canvas title","shared":"canvas"}`, want: []string{"Canvas title", "canvas / document only"}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			root := t.TempDir()
			writeTestFile(t, root, "project/canvas.json", `{"artboards":[{"id":"a","htmlFile":"a.dc.html"`+test.propsJSON+`}]}`)
			writeTestFile(t, root, "project/a.dc.html", documentHTML)
			output := filepath.Join(t.TempDir(), "design.html")
			exportTestArtifact(t, types.TypeDesign, "html", root, output)
			data, err := os.ReadFile(output)
			if err != nil {
				t.Fatal(err)
			}
			html := string(data)
			for _, want := range test.want {
				if !strings.Contains(html, want) {
					t.Fatalf("design HTML missing interpolated props %q: %s", want, html)
				}
			}
			if strings.Contains(html, "{{ title }}") || strings.Contains(html, "{{ shared }}") || strings.Contains(html, "{{ docOnly }}") {
				t.Fatalf("design HTML retained unresolved props: %s", html)
			}
		})
	}
}

func TestDesignHTMLInteractiveScriptOnlyForHTML(t *testing.T) {
	root := t.TempDir()
	writeTestFile(t, root, "project/canvas.json", `{"artboards":[{"id":"a","html":"<x-dc><button data-goto=\"details\">Details</button><section data-artboard=\"home\">Home</section><section data-artboard=\"details\">Details</section><script>window.sourceScript=true;</script></x-dc>"}]}`)
	for _, format := range []string{"html", "figma-html"} {
		t.Run(format, func(t *testing.T) {
			output := filepath.Join(t.TempDir(), "design.html")
			exportTestArtifact(t, types.TypeDesign, format, root, output)
			data, err := os.ReadFile(output)
			if err != nil {
				t.Fatal(err)
			}
			html := string(data)
			if !strings.Contains(html, `[hidden]{display:none`) {
				t.Fatalf("%s export is missing the hidden rule: %s", format, html)
			}
			if format == "html" {
				if !strings.Contains(html, "<script>") || !strings.Contains(html, "closest('.artboard')") || !strings.Contains(html, "data-goto") || !strings.Contains(html, "data-artboard") {
					t.Fatalf("HTML export is missing interactive navigation: %s", html)
				}
			} else if strings.Contains(strings.ToLower(html), "<script") {
				t.Fatalf("figma HTML must remain script-free: %s", html)
			}
		})
	}
}

func TestBrowserRendererRequirementAndDelegation(t *testing.T) {
	root := t.TempDir()
	writeTestFile(t, root, "project/canvas.json", `{"artboards":[{"id":"a","html":"<h1>A</h1>"}]}`)
	manager := NewManager(nil)
	_, err := manager.Export(context.Background(), ExportRequest{ArtifactType: types.TypeDesign, Format: "png", RootDir: root, OutputPath: filepath.Join(t.TempDir(), "a.png"), URL: "http://127.0.0.1:1"})
	if err == nil || !strings.Contains(err.Error(), "browser renderer is unavailable") {
		t.Fatalf("nil renderer error = %v", err)
	}

	renderer := &fakeBrowserRenderer{png: []byte("png-data"), pdf: []byte("pdf-data")}
	manager = NewManager(renderer)
	pngResult, err := manager.Export(context.Background(), ExportRequest{ArtifactType: types.TypeDesign, Format: "png", RootDir: root, OutputPath: filepath.Join(t.TempDir(), "a.png"), URL: "http://example.test/a", Width: 800, Height: 600, Theme: "dark"})
	if err != nil {
		t.Fatal(err)
	}
	if string(pngResult.Data) != "png-data" || renderer.width != 800 || renderer.height != 600 || renderer.theme != "dark" {
		t.Fatalf("snapshot delegation mismatch: %#v", renderer)
	}
	pdfResult, err := manager.Export(context.Background(), ExportRequest{ArtifactType: types.TypeSlides, Format: "pdf", RootDir: root, OutputPath: filepath.Join(t.TempDir(), "a.pdf"), URL: "http://example.test/a", Landscape: true})
	if err != nil {
		t.Fatal(err)
	}
	if string(pdfResult.Data) != "pdf-data" || !renderer.landscape {
		t.Fatal("PDF delegation mismatch")
	}
}

type fakeBrowserRenderer struct {
	png       []byte
	pdf       []byte
	width     int
	height    int
	theme     string
	landscape bool
}

func (f *fakeBrowserRenderer) Snapshot(_ context.Context, _ string, width, height int, theme string) ([]byte, error) {
	f.width, f.height, f.theme = width, height, theme
	return f.png, nil
}

func (f *fakeBrowserRenderer) PrintPDF(_ context.Context, _ string, landscape bool) ([]byte, error) {
	f.landscape = landscape
	return f.pdf, nil
}

func (f *fakeBrowserRenderer) CaptureFrames(_ context.Context, _ string, _, _, _ int, _ float64, _ string) ([]string, error) {
	return nil, nil
}

func TestFFmpegEncodesRealMP4AndGIF(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg is not installed")
	}
	frameDir := t.TempDir()
	palette := []color.Color{color.RGBA{R: 220, G: 38, B: 38, A: 255}, color.RGBA{R: 37, G: 99, B: 235, A: 255}, color.RGBA{R: 22, G: 163, B: 74, A: 255}}
	for index := 0; index < 4; index++ {
		img := image.NewRGBA(image.Rect(0, 0, 64, 48))
		for y := 0; y < 48; y++ {
			for x := 0; x < 64; x++ {
				img.Set(x, y, palette[index%len(palette)])
			}
		}
		// A moving square makes the sequence visibly animated rather than four
		// identical frames.
		for y := 12; y < 28; y++ {
			for x := 4 + index*10; x < 16+index*10; x++ {
				img.Set(x, y, color.Black)
			}
		}
		file, err := os.Create(filepath.Join(frameDir, fmt.Sprintf("frame-%04d.png", index)))
		if err != nil {
			t.Fatal(err)
		}
		if err := png.Encode(file, img); err != nil {
			file.Close()
			t.Fatal(err)
		}
		if err := file.Close(); err != nil {
			t.Fatal(err)
		}
	}

	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	mp4Path := filepath.Join(t.TempDir(), "animation.mp4")
	if err := EncodeFramesToMP4(ctx, frameDir, mp4Path, 6); err != nil {
		t.Fatalf("encode MP4: %v", err)
	}
	mp4, err := os.ReadFile(mp4Path)
	if err != nil {
		t.Fatal(err)
	}
	if len(mp4) < 1000 || string(mp4[4:8]) != "ftyp" {
		t.Fatalf("invalid MP4 output (%d bytes)", len(mp4))
	}

	gifPath := filepath.Join(t.TempDir(), "animation.gif")
	if err := EncodeFramesToGIF(ctx, frameDir, gifPath, 6); err != nil {
		t.Fatalf("encode GIF: %v", err)
	}
	gif, err := os.ReadFile(gifPath)
	if err != nil {
		t.Fatal(err)
	}
	if len(gif) < 100 || !bytes.HasPrefix(gif, []byte("GIF87a")) && !bytes.HasPrefix(gif, []byte("GIF89a")) {
		t.Fatalf("invalid GIF output (%d bytes)", len(gif))
	}
}

func TestAdditionalDiskExporters(t *testing.T) {
	t.Run("design-system", func(t *testing.T) {
		root := t.TempDir()
		writeTestFile(t, root, "project/tokens.json", `{"name":"Core","tokens":{"colors":{"primary":"#2563eb"},"spacing":{"sm":"4px"}}}`)
		cssPath := filepath.Join(t.TempDir(), "tokens.css")
		exportTestArtifact(t, types.TypeDesignSystem, "css", root, cssPath)
		css, _ := os.ReadFile(cssPath)
		if !strings.Contains(string(css), "--colors-primary: #2563eb") {
			t.Fatalf("generated CSS missing token: %s", css)
		}
		mdPath := filepath.Join(t.TempDir(), "DESIGN.md")
		exportTestArtifact(t, types.TypeDesignSystem, "design-md", root, mdPath)
		md, _ := os.ReadFile(mdPath)
		if !strings.Contains(string(md), "# Core") || !strings.Contains(string(md), "colors.primary") {
			t.Fatalf("generated DESIGN.md incomplete: %s", md)
		}
		jsonPath := filepath.Join(t.TempDir(), "manifest.json")
		exportTestArtifact(t, types.TypeDesignSystem, "json", root, jsonPath)
		var manifest map[string]any
		if err := json.Unmarshal(mustReadTestFile(t, jsonPath), &manifest); err != nil {
			t.Fatal(err)
		}
		if manifest["type"] != "design-system" || manifest["name"] != "Core" {
			t.Fatalf("unexpected manifest: %#v", manifest)
		}
	})

	t.Run("docs-markdown-html", func(t *testing.T) {
		root := t.TempDir()
		writeTestFile(t, root, "doc/doc.json", `{"title":"Handbook","tabs":[{"id":"a","title":"Alpha","content":{"type":"doc","content":[{"type":"paragraph","content":[{"type":"text","text":"Alpha body"}]}]}},{"id":"b","title":"Beta","content":{"type":"doc","content":[{"type":"paragraph","content":[{"type":"text","text":"Beta body"}]}]}}]}`)
		mdPath := filepath.Join(t.TempDir(), "handbook.md")
		exportTestArtifact(t, types.TypeDocs, "md", root, mdPath)
		md := string(mustReadTestFile(t, mdPath))
		for _, expected := range []string{"# Handbook", "## Alpha", "Alpha body", "## Beta", "Beta body"} {
			if !strings.Contains(md, expected) {
				t.Fatalf("markdown missing %q: %s", expected, md)
			}
		}
		htmlPath := filepath.Join(t.TempDir(), "handbook.html")
		exportTestArtifact(t, types.TypeDocs, "html", root, htmlPath)
		html := string(mustReadTestFile(t, htmlPath))
		if !strings.Contains(html, "<h1>Handbook</h1>") || !strings.Contains(html, "Beta body") {
			t.Fatalf("rendered document HTML incomplete: %s", html)
		}
	})

	t.Run("slides-html", func(t *testing.T) {
		root := t.TempDir()
		writeTestFile(t, root, "project/deck.json", `{"title":"Talk","slides":[{"title":"One","html":"<h1>First</h1>"},{"title":"Two","html":"<h1>Second</h1>"}]}`)
		path := filepath.Join(t.TempDir(), "slides.html")
		exportTestArtifact(t, types.TypeSlides, "html", root, path)
		html := string(mustReadTestFile(t, path))
		if !strings.Contains(html, "First") || !strings.Contains(html, "Second") || !strings.Contains(html, "ArrowRight") || strings.Contains(html, "<iframe") {
			t.Fatalf("presentation HTML incomplete: %s", html)
		}
	})

	t.Run("data", func(t *testing.T) {
		root := t.TempDir()
		writeTestFile(t, root, "db/dash/meta.json", `{"title":"Sales"}`)
		writeTestFile(t, root, "db/dash/datasets/orders.json", `{"name":"orders","rows":[{"id":1,"amount":60},{"id":2,"amount":40}]}`)
		jsonPath := filepath.Join(t.TempDir(), "data.json")
		exportTestArtifact(t, types.TypeData, "json", root, jsonPath)
		var exported dashboardExport
		if err := json.Unmarshal(mustReadTestFile(t, jsonPath), &exported); err != nil {
			t.Fatal(err)
		}
		if exported.Title != "Sales" || exported.Datasets["orders"] == nil {
			t.Fatalf("unexpected data export: %#v", exported)
		}
		htmlPath := filepath.Join(t.TempDir(), "dashboard.html")
		exportTestArtifact(t, types.TypeData, "html", root, htmlPath)
		html := string(mustReadTestFile(t, htmlPath))
		if !strings.Contains(html, `id="studio-datasets"`) || !strings.Contains(html, "__STUDIO_DATASETS__") || !strings.Contains(html, "orders") {
			t.Fatalf("dashboard HTML missing embedded datasets: %s", html)
		}
	})

	t.Run("motion-html", func(t *testing.T) {
		root := t.TempDir()
		writeTestFile(t, root, "project/scenes/a.html", `<html><head><style>.a{color:red}</style></head><body><h1>Scene A</h1></body></html>`)
		writeTestFile(t, root, "project/scenes/b.dc.html", `<html><body><x-dc><h1>Scene B</h1></x-dc></body></html>`)
		path := filepath.Join(t.TempDir(), "motion.html")
		exportTestArtifact(t, types.TypeMotion, "html", root, path)
		html := string(mustReadTestFile(t, path))
		if !strings.Contains(html, "Scene A") || !strings.Contains(html, "Scene B") || !strings.Contains(html, "__STUDIO_TIME__") {
			t.Fatalf("motion player incomplete: %s", html)
		}
	})

	t.Run("page", func(t *testing.T) {
		root := t.TempDir()
		writeTestFile(t, root, "index.html", `<!doctype html><html><head><link rel="stylesheet" href="style.css"></head><body><h1>Landing</h1><img src="dot.png" alt="dot"></body></html>`)
		writeTestFile(t, root, "style.css", `body{color:rgb(1,2,3)}`)
		writeTestFile(t, root, ".artifact.json", `{"id":"page-1","type":"page"}`)
		dot := []byte{137, 80, 78, 71, 13, 10, 26, 10}
		if err := os.WriteFile(filepath.Join(root, "dot.png"), dot, 0o644); err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(t.TempDir(), "index.html")
		exportTestArtifact(t, types.TypePage, "html", root, path)
		html := string(mustReadTestFile(t, path))
		if !strings.Contains(html, "Landing") || !strings.Contains(html, "body{color:rgb(1,2,3)}") || !strings.Contains(html, "data:image/png;base64,") {
			t.Fatalf("standalone page incomplete: %s", html)
		}
		zipPath := filepath.Join(t.TempDir(), "page.zip")
		exportTestArtifact(t, types.TypePage, "zip", root, zipPath)
		zipEntry(t, openTestZip(t, zipPath), ".artifact.json")
	})
}

func mustReadTestFile(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return data
}
