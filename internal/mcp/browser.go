package mcp

import (
	"context"
	"sync"

	"github.com/agent-studio/studio/internal/browser"
)

type controllerMCPBrowser struct{ controller *browser.Controller }

func (b *controllerMCPBrowser) TasteExtract(ctx context.Context, targetURL string) (browser.TasteProfile, error) {
	return b.controller.TasteExtract(ctx, targetURL)
}
func (b *controllerMCPBrowser) Close() error { return b.controller.Close() }

type lazyMCPBrowser struct {
	mu         sync.Mutex
	factory    func(context.Context) (Browser, error)
	controller Browser
	closed     bool
}

func (b *lazyMCPBrowser) get(ctx context.Context) (Browser, error) {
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
			return &controllerMCPBrowser{controller: controller}, nil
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

func (b *lazyMCPBrowser) TasteExtract(ctx context.Context, targetURL string) (browser.TasteProfile, error) {
	controller, err := b.get(ctx)
	if err != nil {
		return browser.TasteProfile{}, err
	}
	return controller.TasteExtract(ctx, targetURL)
}

func (b *lazyMCPBrowser) Close() error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return nil
	}
	b.closed = true
	if b.controller != nil {
		return b.controller.Close()
	}
	return nil
}
