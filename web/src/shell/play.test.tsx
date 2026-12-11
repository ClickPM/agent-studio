import { act } from 'react';
import { createRoot, type Root } from 'react-dom/client';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import {
  buildArtifactPlayUrl,
  buildSharedPlayUrl,
  buildSharedUrl,
  parseRoute,
} from '../router';
import { ARTIFACT_IFRAME_SANDBOX, type ArtifactRecord } from '../editors/types';
import { PlayView, buildPlayFrameUrl } from './PlayView';
import { PlayPreviewModal } from './PlayPreviewModal';
import { ShareModal } from './ShareModal';
import { SharedView } from './SharedView';

function jsonResponse(body: unknown, status = 200): Response {
  return new Response(JSON.stringify(body), {
    status,
    headers: { 'Content-Type': 'application/json' },
  });
}

async function flushMicrotasks(): Promise<void> {
  await act(async () => {
    await Promise.resolve();
    await Promise.resolve();
  });
}

describe('Play mode routes', () => {
  it('parses and builds /a/{id}/play and /s/{token}/play routes with query params', () => {
    expect(parseRoute('/a/art-1/play', '')).toEqual({
      kind: 'artifactPlay',
      id: 'art-1',
      screen: null,
      version: null,
    });
    expect(parseRoute('/a/art-1/play/', '?screen=S2&v=5')).toEqual({
      kind: 'artifactPlay',
      id: 'art-1',
      screen: 'S2',
      version: 5,
    });
    expect(parseRoute('/a/art-1/play', '?v=0&screen=')).toEqual({
      kind: 'artifactPlay',
      id: 'art-1',
      screen: null,
      version: null,
    });
    expect(parseRoute('/s/tok_abc-123/play', '')).toEqual({
      kind: 'sharedPlay',
      token: 'tok_abc-123',
      screen: null,
    });
    expect(parseRoute('/s/tok_abc-123/play/', '?screen=S3')).toEqual({
      kind: 'sharedPlay',
      token: 'tok_abc-123',
      screen: 'S3',
    });
    // Project route /p/{slug} remains unaffected.
    expect(parseRoute('/p/play', '')).toEqual({ kind: 'project', slug: 'play' });

    expect(buildArtifactPlayUrl('art-1')).toBe('/a/art-1/play');
    expect(buildArtifactPlayUrl('art-1', { screen: 'S2', v: 3 })).toBe('/a/art-1/play?screen=S2&v=3');
    expect(buildSharedPlayUrl('tok_1')).toBe('/s/tok_1/play');
    expect(buildSharedPlayUrl('tok_1', { screen: 'S1' })).toBe('/s/tok_1/play?screen=S1');
    expect(buildSharedUrl('tok_1')).toBe('/s/tok_1');

    expect(buildPlayFrameUrl('http://localhost:4811/c/cap/art/v1/screens/S1.html?play=1', true)).toBe(
      'http://localhost:4811/c/cap/art/v1/screens/S1.html?play=1&hideChrome=1',
    );
    expect(buildPlayFrameUrl('http://localhost:4811/c/cap/art/v1/screens/S1.html?play=1', false)).toBe(
      'http://localhost:4811/c/cap/art/v1/screens/S1.html?play=1&hideChrome=0',
    );
  });
});

describe('PlayView', () => {
  let container: HTMLDivElement;
  let root: Root;

  const multiManifest = {
    artifactId: 'art-mobile',
    title: '国际机票改版',
    type: 'page',
    version: 3,
    defaultScreen: 'S1',
    screens: [
      {
        id: 'S1',
        title: '国际舱位 · 限时立减',
        path: 'screens/S1.html',
        contentUrl: 'http://localhost:4811/c/cap1/art-mobile/v3/screens/S1.html?play=1',
        width: 375,
        height: 812,
      },
      {
        id: 'S2',
        title: '订单确认',
        path: 'screens/S2.html',
        contentUrl: 'http://localhost:4811/c/cap1/art-mobile/v3/screens/S2.html?play=1',
        width: 390,
        height: 844,
      },
    ],
  };

  beforeEach(() => {
    (globalThis as Record<string, unknown>).IS_REACT_ACT_ENVIRONMENT = true;
    localStorage.clear();
    window.history.replaceState({}, '', '/s/live-tok/play');
    Object.defineProperty(window, 'innerWidth', { configurable: true, writable: true, value: 1280 });
    Object.defineProperty(window, 'innerHeight', { configurable: true, writable: true, value: 900 });
    container = document.createElement('div');
    document.body.appendChild(container);
    root = createRoot(container);
  });

  afterEach(async () => {
    vi.restoreAllMocks();
    await act(async () => {
      root.unmount();
    });
    container.remove();
    document.body.innerHTML = '';
  });

  it('renders multi-screen PlayView, switches screens with history sync, replays, toggles chrome, and handles iframe navigation', async () => {
    const fetchMock = vi.spyOn(globalThis, 'fetch').mockResolvedValue(jsonResponse(multiManifest));
    const onBack = vi.fn();

    await act(async () => {
      root.render(<PlayView mode="shared" token="live-tok" onBackToCanvas={onBack} />);
    });
    await flushMicrotasks();

    expect(fetchMock).toHaveBeenCalledTimes(1);
    expect(String(fetchMock.mock.calls[0][0])).toBe('/api/share/live-tok/play-manifest');
    expect(fetchMock.mock.calls[0][1]?.credentials).toBe('omit');

    const view = container.querySelector('[data-testid="play-view"]');
    expect(view?.getAttribute('data-layout')).toBe('desktop');
    const iframe = container.querySelector('[data-testid="play-frame"]') as HTMLIFrameElement;
    expect(iframe).toBeTruthy();
    expect(iframe.getAttribute('sandbox')).toBe(ARTIFACT_IFRAME_SANDBOX);
    expect(iframe.getAttribute('src')).toBe(
      'http://localhost:4811/c/cap1/art-mobile/v3/screens/S1.html?play=1&hideChrome=1',
    );

    // Menu is collapsed by default.
    expect(container.querySelector('[data-testid="play-menu"]')).toBeNull();

    // Open FAB menu and switch to S2.
    const fab = container.querySelector('[data-testid="play-fab"]') as HTMLButtonElement;
    await act(async () => {
      fab.click();
    });
    expect(container.querySelector('[data-testid="play-screen-list"]')).toBeTruthy();
    const s2Button = container.querySelector('[data-screen-id="S2"]') as HTMLButtonElement;
    await act(async () => {
      s2Button.click();
    });

    expect(window.location.search).toBe('?screen=S2');
    expect(iframe.getAttribute('src')).toBe(
      'http://localhost:4811/c/cap1/art-mobile/v3/screens/S2.html?play=1&hideChrome=1',
    );

    // Toggle simulated chrome visibility.
    await act(async () => {
      fab.click();
    });
    const chromeBtn = container.querySelector('[data-testid="play-toggle-chrome"]') as HTMLButtonElement;
    await act(async () => {
      chromeBtn.click();
    });
    expect(iframe.getAttribute('src')).toBe(
      'http://localhost:4811/c/cap1/art-mobile/v3/screens/S2.html?play=1&hideChrome=0',
    );

    // Replay animation posts { type: 'as-replay' } to iframe.
    const postMessageSpy = vi.fn();
    Object.defineProperty(iframe, 'contentWindow', {
      configurable: true,
      value: { postMessage: postMessageSpy },
    });
    const replayBtn = container.querySelector('[data-testid="play-replay"]') as HTMLButtonElement;
    await act(async () => {
      replayBtn.click();
    });
    expect(postMessageSpy).toHaveBeenCalledWith({ type: 'as-replay' }, '*');

    // Browser back (popstate) returns to S1.
    window.history.replaceState({}, '', '/s/live-tok/play');
    await act(async () => {
      window.dispatchEvent(new PopStateEvent('popstate'));
    });
    expect(iframe.getAttribute('src')).toBe(
      'http://localhost:4811/c/cap1/art-mobile/v3/screens/S1.html?play=1&hideChrome=0',
    );

    // Relative navigation message from iframe contentWindow switches to S2; foreign source is ignored.
    await act(async () => {
      window.dispatchEvent(
        new MessageEvent('message', {
          source: window,
          data: { type: 'as-navigate', path: 'screens/S2.html', screen: 'S2' },
        }),
      );
    });
    expect(window.location.search).toBe('');

    await act(async () => {
      window.dispatchEvent(
        new MessageEvent('message', {
          source: iframe.contentWindow as unknown as Window,
          data: { type: 'as-navigate', path: 'screens/S2.html', screen: 'S2' },
        }),
      );
    });
    expect(window.location.search).toBe('?screen=S2');

    // Back to canvas button invokes callback.
    await act(async () => {
      fab.click();
    });
    const backBtn = container.querySelector('[data-testid="play-back-canvas"]') as HTMLButtonElement;
    await act(async () => {
      backBtn.click();
    });
    expect(onBack).toHaveBeenCalledTimes(1);
  });

  it('uses mobile edge-to-edge scaling without device frame when viewport <= 540px', async () => {
    Object.defineProperty(window, 'innerWidth', { configurable: true, writable: true, value: 393 });
    Object.defineProperty(window, 'innerHeight', { configurable: true, writable: true, value: 852 });
    vi.spyOn(globalThis, 'fetch').mockResolvedValue(jsonResponse(multiManifest));

    await act(async () => {
      root.render(<PlayView mode="artifact" artifactId="art-mobile" version={3} />);
    });
    await flushMicrotasks();

    expect(container.querySelector('[data-testid="play-view"]')?.getAttribute('data-layout')).toBe('mobile');
    expect(container.querySelector('[data-testid="play-device-frame"]')).toBeNull();
    const iframe = container.querySelector('[data-testid="play-frame"]') as HTMLIFrameElement;
    expect(iframe.style.width).toBe('375px');
    expect(iframe.style.transform).toContain('scale(');
  });

  it('hides screen list for single-screen fallback and renders error when screens are empty', async () => {
    const singleManifest = {
      artifactId: 'art-single',
      title: '单屏页面',
      type: 'page',
      version: 1,
      defaultScreen: 'index',
      screens: [
        {
          id: 'index',
          title: '单屏页面',
          path: 'index.html',
          contentUrl: 'http://localhost:4811/c/cap/art-single/v1/index.html?play=1',
          width: 375,
          height: 812,
        },
      ],
    };
    const fetchMock = vi
      .spyOn(globalThis, 'fetch')
      .mockResolvedValueOnce(jsonResponse(singleManifest))
      .mockResolvedValueOnce(jsonResponse({ ...singleManifest, screens: [] }));

    window.history.replaceState({}, '', '/a/art-single/play');
    await act(async () => {
      root.render(<PlayView mode="artifact" artifactId="art-single" />);
    });
    await flushMicrotasks();

    const fab = container.querySelector('[data-testid="play-fab"]') as HTMLButtonElement;
    await act(async () => {
      fab.click();
    });
    expect(container.querySelector('[data-testid="play-screen-list"]')).toBeNull();
    expect(container.querySelector('[data-testid="play-replay"]')).toBeTruthy();

    // Empty screens renders clean error state.
    await act(async () => {
      root.render(<PlayView mode="artifact" artifactId="art-empty" />);
    });
    await flushMicrotasks();
    expect(fetchMock).toHaveBeenCalledTimes(2);
    expect(container.querySelector('[data-testid="play-error"]')).toBeTruthy();
  });

  it('shows invalid/expired state on shared 404 without calling auth endpoints', async () => {
    const fetchMock = vi.spyOn(globalThis, 'fetch').mockResolvedValue(
      jsonResponse({ error: 'share link is invalid or has been revoked', code: 'not_found' }, 404),
    );

    await act(async () => {
      root.render(<PlayView mode="shared" token="expired-tok" />);
    });
    await flushMicrotasks();

    expect(container.querySelector('[data-testid="play-invalid"]')).toBeTruthy();
    expect(container.textContent).toContain('链接已失效');
    expect(fetchMock).toHaveBeenCalledTimes(1);
    expect(String(fetchMock.mock.calls[0][0])).toBe('/api/share/expired-tok/play-manifest');
  });
});

describe('Play entry points (PlayPreviewModal, ShareModal, SharedView)', () => {
  let container: HTMLDivElement;
  let root: Root;

  const pageArtifact = {
    id: 'art-page-1',
    type: 'page',
    title: 'Mobile Checkout',
    currentVersion: 2,
    createdAt: '2026-06-01T00:00:00Z',
    updatedAt: '2026-06-01T00:00:00Z',
  } as ArtifactRecord;

  beforeEach(() => {
    (globalThis as Record<string, unknown>).IS_REACT_ACT_ENVIRONMENT = true;
    localStorage.clear();
    container = document.createElement('div');
    document.body.appendChild(container);
    root = createRoot(container);
  });

  afterEach(async () => {
    vi.restoreAllMocks();
    await act(async () => {
      root.unmount();
    });
    container.remove();
    document.body.innerHTML = '';
  });

  it('PlayPreviewModal creates a view share once and reuses it with an offline SVG QR code', async () => {
    const createdShare = {
      id: 'sh-play-1',
      kind: 'view',
      label: '手机预览',
      tokenHint: '9999',
      createdBy: 'local',
      createdAt: '2026-06-01T10:00:00Z',
      expiresAt: null,
      revokedAt: null,
      active: true,
    };
    let created = false;
    const fetchMock = vi.spyOn(globalThis, 'fetch').mockImplementation(async (input, init) => {
      const url = String(input);
      if (init?.method === 'POST' && url.endsWith('/shares')) {
        created = true;
        return jsonResponse({ share: createdShare, url: 'http://127.0.0.1:4810/s/tokPlay9999' }, 201);
      }
      if (url.endsWith('/shares')) {
        return jsonResponse({ shares: created ? [createdShare] : [] });
      }
      return jsonResponse({ error: 'unexpected' }, 500);
    });

    await act(async () => {
      root.render(<PlayPreviewModal artifact={pageArtifact} onClose={() => undefined} />);
    });
    await flushMicrotasks();

    const localLink = document.body.querySelector('[data-testid="play-open-local"]') as HTMLAnchorElement;
    expect(localLink?.getAttribute('href')).toBe('/a/art-page-1/play');

    const createBtn = document.body.querySelector('[data-testid="play-create-share"]') as HTMLButtonElement;
    expect(createBtn).toBeTruthy();
    await act(async () => {
      createBtn.click();
    });
    await flushMicrotasks();

    expect(document.body.querySelector('[data-testid="play-share-url"]')?.textContent).toBe(
      'http://127.0.0.1:4810/s/tokPlay9999/play',
    );
    expect(document.body.querySelector('[data-testid="play-qr-ready"] svg[role="img"]')).toBeTruthy();

    // Remounting reuses the existing active view share without issuing another POST.
    await act(async () => {
      root.unmount();
      root = createRoot(container);
      root.render(<PlayPreviewModal artifact={pageArtifact} onClose={() => undefined} />);
    });
    await flushMicrotasks();

    expect(document.body.querySelector('[data-testid="play-share-url"]')?.textContent).toBe(
      'http://127.0.0.1:4810/s/tokPlay9999/play',
    );
    const postCalls = fetchMock.mock.calls.filter(([, init]) => init?.method === 'POST');
    expect(postCalls.length).toBe(1);
  });

  it('ShareModal exposes /play copy and offline QR toggle for page/design view shares', async () => {
    const viewShare = {
      id: 'sh-view-1',
      kind: 'view',
      label: 'Design review',
      tokenHint: 'abcd',
      createdBy: 'local',
      createdAt: '2026-06-01T10:00:00Z',
      expiresAt: null,
      revokedAt: null,
      active: true,
    };
    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input, init) => {
      const url = String(input);
      if (init?.method === 'POST' && url.endsWith('/shares')) {
        return jsonResponse({ share: viewShare, url: 'http://127.0.0.1:4810/s/tokViewabcd' }, 201);
      }
      if (url.endsWith('/shares')) {
        return jsonResponse({ shares: [] });
      }
      return jsonResponse({ error: 'unexpected' }, 500);
    });

    await act(async () => {
      root.render(<ShareModal artifact={pageArtifact} onClose={() => undefined} />);
    });
    await flushMicrotasks();

    const form = document.body.querySelector('form') as HTMLFormElement;
    await act(async () => {
      form.dispatchEvent(new Event('submit', { bubbles: true, cancelable: true }));
    });
    await flushMicrotasks();

    expect(document.body.querySelector('[data-testid="share-created-copy-play"]')).toBeTruthy();
    const qrToggle = document.body.querySelector('[data-testid="share-created-qr-toggle"]') as HTMLButtonElement;
    expect(qrToggle).toBeTruthy();
    await act(async () => {
      qrToggle.click();
    });
    expect(document.body.querySelector('[data-testid="share-created-qr"] svg[role="img"]')).toBeTruthy();
    expect(document.body.querySelector('[data-testid="share-row-copy-play"]')).toBeTruthy();
  });

  it('SharedView renders mobile fullscreen Play link for page/design artifacts', async () => {
    vi.spyOn(globalThis, 'fetch').mockResolvedValue(
      jsonResponse({
        artifact: {
          id: 'art-page-1',
          type: 'page',
          title: 'Mobile Checkout',
          currentVersion: 2,
          updatedAt: '2026-06-01T00:00:00Z',
        },
        version: { number: 2, createdAt: '2026-06-01T00:00:00Z' },
        contentUrl: 'http://localhost:4811/c/cap/art-page-1/v2/index.html',
      }),
    );

    await act(async () => {
      root.render(<SharedView token="tok-shared-1" />);
    });
    await flushMicrotasks();

    const playLink = container.querySelector('[data-testid="shared-play-link"]') as HTMLAnchorElement;
    expect(playLink).toBeTruthy();
    expect(playLink.getAttribute('href')).toBe('/s/tok-shared-1/play');
    expect(playLink.textContent).toContain('手机全屏');
  });
});
