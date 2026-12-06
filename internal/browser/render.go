package browser

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/go-rod/rod/lib/proto"
)

// SnapshotOpts configures PNG capture.
type SnapshotOpts struct {
	Width    int
	Height   int
	FullPage bool
	Selector string
	Timeout  time.Duration
	WaitFor  time.Duration
	Scale    float64
}

// Snapshot returns PNG bytes for a page, element, or full document.
func (c *Controller) Snapshot(ctx context.Context, targetURL string, opts SnapshotOpts) ([]byte, error) {
	if err := validateTargetURL(targetURL); err != nil {
		return nil, err
	}
	if opts.Selector != "" && opts.FullPage {
		return nil, errors.New("browser: Selector and FullPage are mutually exclusive")
	}
	width, height := positiveDimension(opts.Width, 1440), positiveDimension(opts.Height, 900)
	ctx, cancel := operationContext(ctx, opts.Timeout)
	defer cancel()
	page, err := c.openPage(ctx, targetURL, width, height, opts.Timeout)
	if err != nil {
		return nil, err
	}
	defer closePage(page)
	if opts.WaitFor > 0 {
		timer := time.NewTimer(opts.WaitFor)
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil, ctx.Err()
		case <-timer.C:
		}
	}
	scale := opts.Scale
	if scale <= 0 {
		scale = 1
	}
	if err := page.SetViewport(&proto.EmulationSetDeviceMetricsOverride{Width: width, Height: height, DeviceScaleFactor: scale, Mobile: false}); err != nil {
		return nil, fmt.Errorf("browser: set screenshot scale: %w", err)
	}
	if opts.Selector != "" {
		element, err := page.Context(ctx).Element(opts.Selector)
		if err != nil {
			return nil, fmt.Errorf("browser: find snapshot selector: %w", err)
		}
		if err := element.WaitVisible(); err != nil {
			return nil, fmt.Errorf("browser: wait for snapshot selector: %w", err)
		}
		data, err := element.Screenshot(proto.PageCaptureScreenshotFormatPng, 100)
		if err != nil {
			return nil, fmt.Errorf("browser: capture element: %w", err)
		}
		return data, nil
	}
	data, err := page.Screenshot(opts.FullPage, &proto.PageCaptureScreenshot{Format: proto.PageCaptureScreenshotFormatPng, FromSurface: true})
	if err != nil {
		return nil, fmt.Errorf("browser: capture screenshot: %w", err)
	}
	if len(data) == 0 {
		return nil, errors.New("browser: screenshot returned no data")
	}
	return data, nil
}

// PDFOpts configures PrintPDF. Paper dimensions and margins are in inches.
type PDFOpts struct {
	Landscape         bool
	PrintBackground   bool
	Scale             float64
	PaperWidth        float64
	PaperHeight       float64
	MarginTop         float64
	MarginBottom      float64
	MarginLeft        float64
	MarginRight       float64
	PageRanges        string
	PreferCSSPageSize bool
	Timeout           time.Duration
	WaitFor           time.Duration
}

// PrintPDF returns a PDF rendered by Chromium's print pipeline.
func (c *Controller) PrintPDF(ctx context.Context, targetURL string, opts PDFOpts) ([]byte, error) {
	if err := validateTargetURL(targetURL); err != nil {
		return nil, err
	}
	ctx, cancel := operationContext(ctx, opts.Timeout)
	defer cancel()
	page, err := c.openPage(ctx, targetURL, 1200, 1600, opts.Timeout)
	if err != nil {
		return nil, err
	}
	defer closePage(page)
	if opts.WaitFor > 0 {
		timer := time.NewTimer(opts.WaitFor)
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil, ctx.Err()
		case <-timer.C:
		}
	}
	request := &proto.PagePrintToPDF{
		Landscape: opts.Landscape, PrintBackground: opts.PrintBackground,
		PageRanges: opts.PageRanges, PreferCSSPageSize: opts.PreferCSSPageSize,
	}
	if opts.Scale > 0 {
		request.Scale = floatPointer(opts.Scale)
	}
	if opts.PaperWidth > 0 {
		request.PaperWidth = floatPointer(opts.PaperWidth)
	}
	if opts.PaperHeight > 0 {
		request.PaperHeight = floatPointer(opts.PaperHeight)
	}
	if opts.MarginTop > 0 {
		request.MarginTop = floatPointer(opts.MarginTop)
	}
	if opts.MarginBottom > 0 {
		request.MarginBottom = floatPointer(opts.MarginBottom)
	}
	if opts.MarginLeft > 0 {
		request.MarginLeft = floatPointer(opts.MarginLeft)
	}
	if opts.MarginRight > 0 {
		request.MarginRight = floatPointer(opts.MarginRight)
	}
	stream, err := page.Context(ctx).PDF(request)
	if err != nil {
		return nil, fmt.Errorf("browser: print PDF: %w", err)
	}
	data, readErr := io.ReadAll(stream)
	closeErr := stream.Close()
	if readErr != nil {
		return nil, fmt.Errorf("browser: read PDF: %w", readErr)
	}
	if closeErr != nil {
		return nil, fmt.Errorf("browser: close PDF stream: %w", closeErr)
	}
	if !strings.HasPrefix(string(data), "%PDF-") {
		return nil, errors.New("browser: print pipeline returned invalid PDF data")
	}
	return data, nil
}

// FrameOpts configures deterministic frame capture. If Times is non-empty it
// takes precedence over StartTime/EndTime/FPS.
type FrameOpts struct {
	OutputDir string
	Prefix    string
	FPS       int
	StartTime float64
	EndTime   float64
	Times     []float64
	Width     int
	Height    int
	Timeout   time.Duration
}

// CaptureFrames advances window.__STUDIO_SET_TIME__(t), waits for rendering,
// and writes numbered PNG files. It returns the written paths in frame order.
func (c *Controller) CaptureFrames(ctx context.Context, targetURL string, opts FrameOpts) ([]string, error) {
	if err := validateTargetURL(targetURL); err != nil {
		return nil, err
	}
	if strings.TrimSpace(opts.OutputDir) == "" {
		return nil, errors.New("browser: frame OutputDir is required")
	}
	times := append([]float64(nil), opts.Times...)
	if len(times) == 0 {
		fps := opts.FPS
		if fps <= 0 {
			fps = 30
		}
		if fps > 240 {
			return nil, errors.New("browser: frame FPS must not exceed 240")
		}
		start, end := opts.StartTime, opts.EndTime
		if end <= start {
			end = start + 1
		}
		if start < 0 || end-start > 3600 {
			return nil, errors.New("browser: invalid frame time range")
		}
		count := int(math.Round((end - start) * float64(fps)))
		if count < 1 {
			count = 1
		}
		if count > 36000 {
			return nil, errors.New("browser: frame count exceeds 36000")
		}
		times = make([]float64, count)
		for index := range times {
			times[index] = start + float64(index)/float64(fps)
		}
	}
	for _, time := range times {
		if math.IsNaN(time) || math.IsInf(time, 0) || time < 0 {
			return nil, errors.New("browser: frame times must be finite and non-negative")
		}
	}
	if err := os.MkdirAll(opts.OutputDir, 0o755); err != nil {
		return nil, fmt.Errorf("browser: create frame directory: %w", err)
	}
	width, height := positiveDimension(opts.Width, 1920), positiveDimension(opts.Height, 1080)
	ctx, cancel := operationContext(ctx, opts.Timeout)
	defer cancel()
	page, err := c.openPage(ctx, targetURL, width, height, opts.Timeout)
	if err != nil {
		return nil, err
	}
	defer closePage(page)
	prefix := opts.Prefix
	if prefix == "" {
		prefix = "frame"
	}
	if strings.ContainsAny(prefix, `/\\`) {
		return nil, errors.New("browser: frame Prefix must not contain path separators")
	}
	paths := make([]string, 0, len(times))
	for index, time := range times {
		expression := `(async () => {
          if (typeof window.__STUDIO_SET_TIME__ !== 'function') throw new Error('window.__STUDIO_SET_TIME__ is not defined');
          window.__STUDIO_SET_TIME__(` + strconvFormatFloat(time) + `);
          await new Promise((resolve) => requestAnimationFrame(() => requestAnimationFrame(() => resolve(true))));
          return true;
        })()`
		if _, err := page.Context(ctx).Eval(expression); err != nil {
			return nil, fmt.Errorf("browser: set frame time %g: %w", time, err)
		}
		data, err := page.Screenshot(false, &proto.PageCaptureScreenshot{Format: proto.PageCaptureScreenshotFormatPng, FromSurface: true})
		if err != nil {
			return nil, fmt.Errorf("browser: capture frame %d: %w", index+1, err)
		}
		path := filepath.Join(opts.OutputDir, fmt.Sprintf("%s-%05d.png", prefix, index+1))
		if err := atomicWriteBytes(path, data, 0o644); err != nil {
			return nil, fmt.Errorf("browser: write frame %d: %w", index+1, err)
		}
		paths = append(paths, path)
	}
	return paths, nil
}

func positiveDimension(value, fallback int) int {
	if value <= 0 {
		return fallback
	}
	return value
}
func floatPointer(value float64) *float64     { return &value }
func strconvFormatFloat(value float64) string { return strconv.FormatFloat(value, 'f', -1, 64) }

func atomicWriteBytes(path string, data []byte, mode os.FileMode) error {
	file, err := os.CreateTemp(filepath.Dir(path), ".studio-frame-*")
	if err != nil {
		return err
	}
	temporary := file.Name()
	defer os.Remove(temporary)
	if err := file.Chmod(mode); err != nil {
		_ = file.Close()
		return err
	}
	if _, err := file.Write(data); err != nil {
		_ = file.Close()
		return err
	}
	if err := file.Sync(); err != nil {
		_ = file.Close()
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	return os.Rename(temporary, path)
}
