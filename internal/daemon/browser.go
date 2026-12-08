package daemon

import (
	"context"
	"sync"

	"github.com/artifact-studio/studio/internal/browser"
)

type controllerBrowser struct{ controller *browser.Controller }

func (c *controllerBrowser) Snapshot(ctx context.Context, targetURL string, width, height int, theme string) ([]byte, error) {
	return c.controller.Snapshot(ctx, targetURL, browser.SnapshotOpts{Width: width, Height: height, FullPage: true})
}

func (c *controllerBrowser) PrintPDF(ctx context.Context, targetURL string, landscape bool) ([]byte, error) {
	return c.controller.PrintPDF(ctx, targetURL, browser.PDFOpts{Landscape: landscape, PrintBackground: true, PreferCSSPageSize: true})
}

func (c *controllerBrowser) CaptureFrames(ctx context.Context, targetURL string, width, height, fps int, durationSec float64, outDir string) ([]string, error) {
	return c.controller.CaptureFrames(ctx, targetURL, browser.FrameOpts{OutputDir: outDir, FPS: fps, StartTime: 0, EndTime: durationSec, Width: width, Height: height})
}

func (c *controllerBrowser) TasteExtract(ctx context.Context, targetURL string) (browser.TasteProfile, error) {
	return c.controller.TasteExtract(ctx, targetURL)
}

func (c *controllerBrowser) Close() error { return c.controller.Close() }

// lazyBrowser is the production BrowserRenderer. Constructing it is cheap;
// NewController is called exactly once, on the first browser-backed action.
type lazyBrowser struct {
	mu         sync.Mutex
	factory    func(context.Context) (Browser, error)
	controller Browser
	closed     bool
}

func (b *lazyBrowser) get(ctx context.Context) (Browser, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return nil, browser.ErrBrowserUnavailable
	}
	if b.controller != nil {
		return b.controller, nil
	}
	factory := b.factory
	if factory == nil {
		factory = func(ctx context.Context) (Browser, error) {
			controller, err := browser.NewController(ctx)
			if err != nil {
				return nil, err
			}
			return &controllerBrowser{controller: controller}, nil
		}
	}
	controller, err := factory(ctx)
	if err != nil {
		return nil, err
	}
	if controller == nil {
		return nil, browser.ErrBrowserUnavailable
	}
	b.controller = controller
	return controller, nil
}

func (b *lazyBrowser) Snapshot(ctx context.Context, targetURL string, width, height int, theme string) ([]byte, error) {
	controller, err := b.get(ctx)
	if err != nil {
		return nil, err
	}
	return controller.Snapshot(ctx, targetURL, width, height, theme)
}

func (b *lazyBrowser) PrintPDF(ctx context.Context, targetURL string, landscape bool) ([]byte, error) {
	controller, err := b.get(ctx)
	if err != nil {
		return nil, err
	}
	return controller.PrintPDF(ctx, targetURL, landscape)
}

func (b *lazyBrowser) CaptureFrames(ctx context.Context, targetURL string, width, height, fps int, durationSec float64, outDir string) ([]string, error) {
	controller, err := b.get(ctx)
	if err != nil {
		return nil, err
	}
	return controller.CaptureFrames(ctx, targetURL, width, height, fps, durationSec, outDir)
}

func (b *lazyBrowser) TasteExtract(ctx context.Context, targetURL string) (browser.TasteProfile, error) {
	controller, err := b.get(ctx)
	if err != nil {
		return browser.TasteProfile{}, err
	}
	return controller.TasteExtract(ctx, targetURL)
}

func (b *lazyBrowser) Close() error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return nil
	}
	b.closed = true
	if closer, ok := b.controller.(interface{ Close() error }); ok {
		return closer.Close()
	}
	return nil
}
