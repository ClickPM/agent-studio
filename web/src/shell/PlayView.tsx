import { useCallback, useEffect, useMemo, useRef, useState, type CSSProperties } from 'react';
import {
  ArrowLeft,
  Check,
  ChevronLeft,
  ChevronRight,
  Eye,
  EyeOff,
  Layers,
  RotateCcw,
  SlidersHorizontal,
  Unlink,
  X,
} from 'lucide-react';
import {
  fetchSharedPlayManifest,
  StudioApiError,
  studioClient,
  type PlayManifestResult,
  type PlayScreen,
} from '../api/client';
import { ARTIFACT_IFRAME_SANDBOX } from '../editors/types';
import {
  buildArtifactPlayUrl,
  buildArtifactUrl,
  buildSharedPlayUrl,
  buildSharedUrl,
} from '../router';
import { PRODUCT_NAME } from './brand';
import { Button, Spinner, cx } from './ui';

const MOBILE_BREAKPOINT_PX = 540;

export type PlayViewProps =
  | {
      mode: 'artifact';
      artifactId: string;
      version?: number | null;
      initialScreen?: string | null;
      onBackToCanvas?: () => void;
    }
  | {
      mode: 'shared';
      token: string;
      initialScreen?: string | null;
      onBackToCanvas?: () => void;
    };

export function buildPlayFrameUrl(contentUrl: string, hideChrome: boolean): string {
  if (!contentUrl) return '';
  try {
    const base = typeof window !== 'undefined' && window.location?.origin ? window.location.origin : 'http://localhost';
    const parsed = new URL(contentUrl, base);
    parsed.searchParams.set('play', '1');
    parsed.searchParams.set('hideChrome', hideChrome ? '1' : '0');
    return parsed.toString();
  } catch {
    const sep = contentUrl.includes('?') ? '&' : '?';
    return `${contentUrl}${sep}hideChrome=${hideChrome ? '1' : '0'}`;
  }
}

function stripScreenExt(pathValue: string): string {
  const base = pathValue.split('/').pop() ?? pathValue;
  return base.replace(/\.dc\.html$/i, '').replace(/\.html?$/i, '');
}

function matchScreen(
  screens: PlayScreen[],
  hint: { screen?: string | null; path?: string | null; target?: string | null },
): PlayScreen | null {
  if (!screens.length) return null;
  const rawPath = hint.path?.trim();
  if (rawPath) {
    const normPath = rawPath.replace(/^\/+/, '');
    const exactPath = screens.find((s) => s.path === normPath);
    if (exactPath) return exactPath;
    const lowerPath = normPath.toLowerCase();
    const ciPath = screens.find((s) => s.path.toLowerCase() === lowerPath);
    if (ciPath) return ciPath;
  }
  const candidates = [hint.screen, hint.target, rawPath ? stripScreenExt(rawPath) : null]
    .map((v) => v?.trim())
    .filter((v): v is string => Boolean(v));
  for (const cand of candidates) {
    const exact = screens.find((s) => s.id === cand);
    if (exact) return exact;
    const lower = cand.toLowerCase();
    const fuzzy = screens.find(
      (s) =>
        s.id.toLowerCase() === lower ||
        stripScreenExt(s.path).toLowerCase() === lower ||
        s.title.toLowerCase() === lower,
    );
    if (fuzzy) return fuzzy;
  }
  return null;
}

function resolveScreenId(
  screens: PlayScreen[],
  candidate: string | null | undefined,
  defaultScreen: string,
): string | null {
  if (!screens.length) return null;
  if (candidate) {
    const matched = matchScreen(screens, { screen: candidate });
    if (matched) return matched.id;
  }
  if (defaultScreen && screens.some((s) => s.id === defaultScreen)) {
    return defaultScreen;
  }
  return screens[0].id;
}

function readViewportSize(): { width: number; height: number } {
  if (typeof window === 'undefined') return { width: 390, height: 844 };
  const vv = window.visualViewport;
  return {
    width: Math.max(1, Math.round(vv?.width || window.innerWidth || 390)),
    height: Math.max(1, Math.round(vv?.height || window.innerHeight || 844)),
  };
}

export function PlayView(props: PlayViewProps) {
  const { mode, initialScreen, onBackToCanvas } = props;
  const artifactId = mode === 'artifact' ? props.artifactId : null;
  const version = mode === 'artifact' ? (props.version ?? null) : null;
  const token = mode === 'shared' ? props.token : null;

  const [manifest, setManifest] = useState<PlayManifestResult | null>(null);
  const [status, setStatus] = useState<'loading' | 'ready' | 'invalid' | 'error'>('loading');
  const [errorMessage, setErrorMessage] = useState('');
  const [activeScreenId, setActiveScreenId] = useState<string | null>(initialScreen ?? null);
  const [hideChrome, setHideChrome] = useState(true);
  const [menuOpen, setMenuOpen] = useState(false);
  const [viewport, setViewport] = useState(readViewportSize);

  const iframeRef = useRef<HTMLIFrameElement>(null);
  const fabRegionRef = useRef<HTMLDivElement>(null);
  const activeScreenIdRef = useRef<string | null>(activeScreenId);
  activeScreenIdRef.current = activeScreenId;

  const buildUrlForScreen = useCallback(
    (screenId: string): string => {
      if (mode === 'artifact' && artifactId) {
        return buildArtifactPlayUrl(artifactId, { screen: screenId, v: version });
      }
      if (mode === 'shared' && token) {
        return buildSharedPlayUrl(token, { screen: screenId });
      }
      return window.location.pathname + window.location.search;
    },
    [mode, artifactId, version, token],
  );

  const canvasBackHref = useMemo(() => {
    if (mode === 'artifact' && artifactId) {
      return buildArtifactUrl(artifactId, version ? { v: version } : undefined);
    }
    if (mode === 'shared' && token) {
      return buildSharedUrl(token);
    }
    return '/';
  }, [mode, artifactId, version, token]);

  // Fetch play manifest.
  useEffect(() => {
    let cancelled = false;
    setStatus('loading');
    setManifest(null);
    setErrorMessage('');
    setMenuOpen(false);

    const load = async () => {
      try {
        const res =
          mode === 'shared' && token
            ? await fetchSharedPlayManifest(token)
            : await studioClient.getPlayManifest(artifactId!, version ?? undefined);
        if (cancelled) return;
        const screens = Array.isArray(res.screens) ? res.screens : [];
        const normalized: PlayManifestResult = { ...res, screens };
        setManifest(normalized);
        if (screens.length === 0) {
          setErrorMessage('该产物中没有可播放的画板或页面。');
          setStatus('error');
          return;
        }
        const urlScreen = new URLSearchParams(window.location.search).get('screen') || initialScreen;
        const nextId = resolveScreenId(screens, urlScreen, normalized.defaultScreen);
        setActiveScreenId(nextId);
        setStatus('ready');
      } catch (cause: unknown) {
        if (cancelled) return;
        if (mode === 'shared' && cause instanceof StudioApiError && cause.status === 404) {
          setStatus('invalid');
          return;
        }
        setErrorMessage(cause instanceof Error ? cause.message : String(cause));
        setStatus('error');
      }
    };

    void load();
    return () => {
      cancelled = true;
    };
    // Initial screen is synchronized separately so switching screens does not refetch manifest.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [mode, artifactId, version, token]);

  // Update document title while playing.
  useEffect(() => {
    if (!manifest?.title) return;
    const prevTitle = document.title;
    document.title = manifest.title;
    return () => {
      document.title = prevTitle;
    };
  }, [manifest?.title]);

  // Track viewport size for responsive mobile fullscreen vs desktop device frame.
  useEffect(() => {
    const update = () => setViewport(readViewportSize());
    window.addEventListener('resize', update);
    window.visualViewport?.addEventListener('resize', update);
    return () => {
      window.removeEventListener('resize', update);
      window.visualViewport?.removeEventListener('resize', update);
    };
  }, []);

  const selectScreen = useCallback(
    (nextId: string, pushHistory: boolean) => {
      if (!manifest || !manifest.screens.some((s) => s.id === nextId)) return;
      if (activeScreenIdRef.current === nextId) return;
      setActiveScreenId(nextId);
      if (pushHistory) {
        const nextUrl = buildUrlForScreen(nextId);
        const current = window.location.pathname + window.location.search;
        if (current !== nextUrl) {
          window.history.pushState({ screen: nextId }, '', nextUrl);
        }
      }
    },
    [manifest, buildUrlForScreen],
  );

  // Sync from route prop changes (e.g. parent App popstate) without pushing history.
  useEffect(() => {
    if (!manifest || !manifest.screens.length) return;
    const resolved = resolveScreenId(manifest.screens, initialScreen, manifest.defaultScreen);
    if (resolved && resolved !== activeScreenIdRef.current) {
      setActiveScreenId(resolved);
    }
  }, [initialScreen, manifest]);

  // Direct popstate listener so back/forward gestures work both standalone and mounted in App.
  useEffect(() => {
    if (!manifest || !manifest.screens.length) return;
    const onPopState = () => {
      const qsScreen = new URLSearchParams(window.location.search).get('screen');
      const resolved = resolveScreenId(manifest.screens, qsScreen, manifest.defaultScreen);
      if (resolved) {
        setActiveScreenId(resolved);
      }
    };
    window.addEventListener('popstate', onPopState);
    return () => window.removeEventListener('popstate', onPopState);
  }, [manifest]);

  // Listen to postMessage navigation events from the sandboxed content iframe.
  useEffect(() => {
    if (!manifest || !manifest.screens.length) return;
    const onMessage = (event: MessageEvent) => {
      const frameWindow = iframeRef.current?.contentWindow;
      if (!frameWindow || event.source !== frameWindow) return;
      const data = event.data as
        | { type?: string; path?: string; screen?: string; target?: string; href?: string }
        | null
        | undefined;
      if (!data || typeof data !== 'object') return;
      if (data.type === 'as-navigate' || data.type === 'dc:goto') {
        const matched = matchScreen(manifest.screens, {
          path: data.path,
          screen: data.screen,
          target: data.target,
        });
        if (matched) {
          selectScreen(matched.id, true);
        }
      }
    };
    window.addEventListener('message', onMessage);
    return () => window.removeEventListener('message', onMessage);
  }, [manifest, selectScreen]);

  // Close floating menu on outside pointerdown or Escape.
  useEffect(() => {
    if (!menuOpen) return;
    const onKeyDown = (event: KeyboardEvent) => {
      if (event.key === 'Escape') setMenuOpen(false);
    };
    const onPointerDown = (event: MouseEvent) => {
      if (fabRegionRef.current && !fabRegionRef.current.contains(event.target as Node)) {
        setMenuOpen(false);
      }
    };
    window.addEventListener('keydown', onKeyDown);
    document.addEventListener('mousedown', onPointerDown);
    return () => {
      window.removeEventListener('keydown', onKeyDown);
      document.removeEventListener('mousedown', onPointerDown);
    };
  }, [menuOpen]);

  const handleReplay = useCallback(() => {
    // Sandboxed iframes without allow-same-origin have opaque origin "null", so targetOrigin must be '*'.
    iframeRef.current?.contentWindow?.postMessage({ type: 'as-replay' }, '*');
    setMenuOpen(false);
  }, []);

  const handleBackToCanvas = useCallback(() => {
    setMenuOpen(false);
    if (onBackToCanvas) {
      onBackToCanvas();
      return;
    }
    window.location.assign(canvasBackHref);
  }, [onBackToCanvas, canvasBackHref]);

  const activeScreen = useMemo(() => {
    if (!manifest?.screens.length) return null;
    return (
      manifest.screens.find((s) => s.id === activeScreenId) ??
      manifest.screens.find((s) => s.id === manifest.defaultScreen) ??
      manifest.screens[0]
    );
  }, [manifest, activeScreenId]);

  const activeIndex = useMemo(() => {
    if (!manifest || !activeScreen) return 0;
    const idx = manifest.screens.findIndex((s) => s.id === activeScreen.id);
    return idx >= 0 ? idx : 0;
  }, [manifest, activeScreen]);

  const frameUrl = useMemo(
    () => (activeScreen ? buildPlayFrameUrl(activeScreen.contentUrl, hideChrome) : ''),
    [activeScreen, hideChrome],
  );

  if (status === 'loading') {
    return (
      <div className="play-shell play-state-shell" data-testid="play-loading">
        <main className="workspace-loading">
          <Spinner label="正在加载播放视图" />
          <span>正在加载…</span>
        </main>
      </div>
    );
  }

  if (status === 'invalid') {
    return (
      <div className="play-shell play-state-shell">
        <main className="link-invalid" data-testid="play-invalid">
          <div className="link-invalid-icon" aria-hidden="true">
            <Unlink size={22} />
          </div>
          <h1>链接已失效</h1>
          <p>这个分享链接已经过期或被分享者吊销。如需继续体验，请联系分享者重新生成链接。</p>
          {token ? <code className="slug-pill">/s/…{token.slice(-3)}/play</code> : null}
          <span className="link-invalid-brand">{PRODUCT_NAME}</span>
        </main>
      </div>
    );
  }

  if (status === 'error' || !manifest || !activeScreen) {
    return (
      <div className="play-shell play-state-shell">
        <main className="workspace-error" data-testid="play-error">
          <h1>无法播放此产物</h1>
          <p>{errorMessage || '请稍后再试。'}</p>
          {mode === 'artifact' ? (
            <Button variant="primary" onClick={handleBackToCanvas}>
              返回完整画布
            </Button>
          ) : null}
        </main>
      </div>
    );
  }

  const isMobile = viewport.width <= MOBILE_BREAKPOINT_PX;
  const designWidth = Math.max(1, activeScreen.width || 375);
  const designHeight = Math.max(1, activeScreen.height || 812);

  let mobileIframeStyle: CSSProperties | undefined;
  let desktopFrameStyle: CSSProperties | undefined;
  let desktopIframeStyle: CSSProperties | undefined;
  const isPhoneAspect = designWidth <= MOBILE_BREAKPOINT_PX;

  if (isMobile) {
    const scale = viewport.width / designWidth;
    if (Math.abs(scale - 1) < 0.001) {
      mobileIframeStyle = { width: '100%', height: '100%' };
    } else {
      mobileIframeStyle = {
        width: `${designWidth}px`,
        height: `calc(100dvh / ${scale})`,
        transform: `scale(${scale})`,
        transformOrigin: '0 0',
      };
    }
  } else {
    const availW = Math.max(260, viewport.width - 64);
    const availH = Math.max(400, viewport.height - 64);
    const fitScale = Math.min(1, availW / designWidth, availH / designHeight);
    desktopFrameStyle = {
      width: `${Math.round(designWidth * fitScale)}px`,
      height: `${Math.round(designHeight * fitScale)}px`,
    };
    desktopIframeStyle =
      fitScale < 0.999
        ? {
            width: `${designWidth}px`,
            height: `${designHeight}px`,
            transform: `scale(${fitScale})`,
            transformOrigin: '0 0',
          }
        : {
            width: '100%',
            height: '100%',
          };
  }

  const hasMultipleScreens = manifest.screens.length > 1;
  const stepScreen = (delta: number) => {
    if (!hasMultipleScreens) return;
    const total = manifest.screens.length;
    const nextIdx = (activeIndex + delta + total) % total;
    selectScreen(manifest.screens[nextIdx].id, true);
  };

  return (
    <div
      className={cx('play-shell', isMobile ? 'is-mobile' : 'is-desktop')}
      data-testid="play-view"
      data-layout={isMobile ? 'mobile' : 'desktop'}
    >
      <main className="play-stage" data-testid="play-stage">
        {isMobile ? (
          <div className="play-mobile-viewport">
            <iframe
              ref={iframeRef}
              data-testid="play-frame"
              className="play-iframe"
              title={activeScreen.title}
              src={frameUrl}
              sandbox={ARTIFACT_IFRAME_SANDBOX}
              style={mobileIframeStyle}
            />
          </div>
        ) : (
          <div
            className={cx('play-device-frame', isPhoneAspect && 'is-phone')}
            data-testid="play-device-frame"
            style={desktopFrameStyle}
          >
            <iframe
              ref={iframeRef}
              data-testid="play-frame"
              className="play-iframe"
              title={activeScreen.title}
              src={frameUrl}
              sandbox={ARTIFACT_IFRAME_SANDBOX}
              style={desktopIframeStyle}
            />
          </div>
        )}
      </main>

      <div ref={fabRegionRef} className="play-fab-region">
        {menuOpen ? (
          <section className="play-menu" data-testid="play-menu" aria-label="播放控制菜单">
            <header className="play-menu-header">
              <div className="play-menu-title">
                <strong>{manifest.title}</strong>
                {hasMultipleScreens ? (
                  <span className="play-menu-counter">
                    {activeIndex + 1} / {manifest.screens.length}
                  </span>
                ) : null}
              </div>
              <button
                type="button"
                className="play-menu-close"
                aria-label="收起菜单"
                onClick={() => setMenuOpen(false)}
              >
                <X size={14} aria-hidden="true" />
              </button>
            </header>

            {hasMultipleScreens ? (
              <div className="play-menu-section">
                <div className="play-menu-section-head">
                  <span className="play-menu-label">
                    <Layers size={12} aria-hidden="true" />
                    画板
                  </span>
                  <div className="play-menu-steppers">
                    <button
                      type="button"
                      className="play-step-btn"
                      aria-label="上一屏"
                      onClick={() => stepScreen(-1)}
                    >
                      <ChevronLeft size={14} aria-hidden="true" />
                    </button>
                    <button
                      type="button"
                      className="play-step-btn"
                      aria-label="下一屏"
                      onClick={() => stepScreen(1)}
                    >
                      <ChevronRight size={14} aria-hidden="true" />
                    </button>
                  </div>
                </div>
                <ul className="play-screen-list" data-testid="play-screen-list">
                  {manifest.screens.map((screen) => {
                    const isActive = screen.id === activeScreen.id;
                    return (
                      <li key={screen.id}>
                        <button
                          type="button"
                          data-testid="play-screen-item"
                          data-screen-id={screen.id}
                          aria-current={isActive ? 'page' : undefined}
                          className={cx('play-screen-item', isActive && 'is-active')}
                          onClick={() => {
                            selectScreen(screen.id, true);
                            setMenuOpen(false);
                          }}
                        >
                          <span className="play-screen-item-name">{screen.title}</span>
                          {isActive ? <Check size={14} aria-hidden="true" /> : null}
                        </button>
                      </li>
                    );
                  })}
                </ul>
              </div>
            ) : null}

            <div className="play-menu-actions">
              <button
                type="button"
                data-testid="play-replay"
                className="play-action-btn"
                onClick={handleReplay}
              >
                <RotateCcw size={14} aria-hidden="true" />
                <span>重播动效</span>
              </button>
              <button
                type="button"
                data-testid="play-toggle-chrome"
                className="play-action-btn"
                aria-pressed={hideChrome}
                onClick={() => setHideChrome((v) => !v)}
              >
                {hideChrome ? <Eye size={14} aria-hidden="true" /> : <EyeOff size={14} aria-hidden="true" />}
                <span>{hideChrome ? '显示模拟状态栏' : '隐藏模拟状态栏'}</span>
              </button>
              <button
                type="button"
                data-testid="play-back-canvas"
                className="play-action-btn"
                onClick={handleBackToCanvas}
              >
                <ArrowLeft size={14} aria-hidden="true" />
                <span>返回完整画布</span>
              </button>
            </div>
          </section>
        ) : null}

        <button
          type="button"
          data-testid="play-fab"
          className={cx('play-fab', menuOpen && 'is-open')}
          aria-label="播放控制"
          aria-expanded={menuOpen}
          onClick={() => setMenuOpen((open) => !open)}
        >
          {menuOpen ? <X size={16} aria-hidden="true" /> : <SlidersHorizontal size={16} aria-hidden="true" />}
        </button>
      </div>
    </div>
  );
}
