import { Smartphone, Unlink } from 'lucide-react';
import { useEffect, useMemo, useRef, useState } from 'react';
import {
  createSharedEditorAPI,
  fetchSharedArtifact,
  StudioApiError,
  type SharedArtifactResult,
} from '../api/client';
import {
  ARTIFACT_IFRAME_SANDBOX,
  type ArtifactRecord,
  type EditorProps,
} from '../editors/types';
import { DesignSystemEditor } from '../editors/design-system/DesignSystemEditor';
import { DocsEditor } from '../editors/docs/DocsEditor';
import { WhiteboardEditor } from '../editors/whiteboard/WhiteboardEditor';
import type { ThemeMode } from '../store/studioStore';
import { applyDocumentTheme, readPreference, writePreference } from '../preferences';
import { buildSharedPlayUrl } from '../router';
import { BrandMark, PRODUCT_NAME, typeLabel } from './brand';
import { Segmented, Spinner, formatRelativeDate } from './ui';

const POLL_INTERVAL_MS = 15_000;
// Content caps live 12 hours; take a fresh one well before that.
const CONTENT_URL_REFRESH_MS = 6 * 60 * 60 * 1000;


const HTML_ENTRY_TYPES = new Set(['page', 'design', 'slides', 'motion', 'design-system']);

/** The viewer's saved theme, or light: shared boards are mostly authored on a light canvas. */
function initialSharedTheme(): ThemeMode {
  return readPreference('theme') === 'dark' ? 'dark' : 'light';
}

const noopRunCheck = async (): Promise<void> => undefined;
const noopOpenExport = (): void => undefined;

export function SharedView({ token }: { token: string }) {
  const [data, setData] = useState<SharedArtifactResult | null>(null);
  const [status, setStatus] = useState<'loading' | 'ready' | 'invalid' | 'error'>('loading');
  const [errorMessage, setErrorMessage] = useState('');
  const [revision, setRevision] = useState(0);
  const versionRef = useRef<number | null>(null);
  const contentUrlAtRef = useRef(0);
  const [theme, setTheme] = useState<ThemeMode>(initialSharedTheme);

  useEffect(() => {
    applyDocumentTheme(theme);
  }, [theme]);

  const chooseTheme = (next: ThemeMode) => {
    setTheme(next);
    writePreference('theme', next);
  };

  useEffect(() => {
    let cancelled = false;
    let timer: ReturnType<typeof setInterval> | null = null;

    const stopPolling = () => {
      if (timer !== null) {
        clearInterval(timer);
        timer = null;
      }
    };

    setStatus('loading');
    setData(null);
    setErrorMessage('');
    setRevision(0);
    versionRef.current = null;

    const loadInitial = async () => {
      try {
        const res = await fetchSharedArtifact(token);
        if (cancelled) return;
        versionRef.current = res.artifact.currentVersion;
        contentUrlAtRef.current = Date.now();
        setData(res);
        setStatus('ready');

        timer = setInterval(() => {
          void fetchSharedArtifact(token)
            .then((next) => {
              if (cancelled) return;
              const versionChanged = next.artifact.currentVersion !== versionRef.current;
              const capStale = Date.now() - contentUrlAtRef.current > CONTENT_URL_REFRESH_MS;
              if (versionChanged || capStale) {
                // A new version, or a content cap close to expiry: adopt the fresh response.
                contentUrlAtRef.current = Date.now();
                setData(next);
                if (versionChanged) {
                  versionRef.current = next.artifact.currentVersion;
                  setRevision((rev) => rev + 1);
                }
                return;
              }
              // Same version: keep the current contentUrl so the editors and iframes stay mounted.
              setData((prev) => {
                if (!prev) return next;
                if (prev.artifact.title === next.artifact.title && prev.artifact.updatedAt === next.artifact.updatedAt) {
                  return prev;
                }
                return { ...prev, artifact: { ...prev.artifact, title: next.artifact.title, updatedAt: next.artifact.updatedAt } };
              });
            })
            .catch((cause: unknown) => {
              if (cancelled) return;
              if (cause instanceof StudioApiError && cause.status === 404) {
                stopPolling();
                setData(null);
                setStatus('invalid');
              }
            });
        }, POLL_INTERVAL_MS);
      } catch (cause: unknown) {
        if (cancelled) return;
        if (cause instanceof StudioApiError && cause.status === 404) {
          setStatus('invalid');
          return;
        }
        setErrorMessage(cause instanceof Error ? cause.message : String(cause));
        setStatus('error');
      }
    };

    void loadInitial();

    return () => {
      cancelled = true;
      stopPolling();
    };
  }, [token]);

  const api = useMemo(
    () => createSharedEditorAPI(token, data?.contentUrl ?? ''),
    [token, data?.contentUrl],
  );

  const artifactRecord: ArtifactRecord | null = useMemo(() => {
    if (!data) return null;
    return {
      id: data.artifact.id,
      type: data.artifact.type,
      title: data.artifact.title,
      currentVersion: data.artifact.currentVersion,
      createdAt: data.version.createdAt,
      updatedAt: data.artifact.updatedAt,
    };
  }, [data]);

  const editorProps: EditorProps | null = useMemo(() => {
    if (!artifactRecord) return null;
    return {
      artifact: artifactRecord,
      comments: [],
      diagnostics: [],
      revision,
      theme,
      api,
      readOnly: true,
      fitWidthOnLoad: true,
      onOpenExport: noopOpenExport,
      onRunCheck: noopRunCheck,
    };
  }, [artifactRecord, revision, api, theme]);

  if (status === 'loading') {
    return (
      <div className="app-shell workspace-shell">
        <main className="workspace-loading">
          <Spinner label="正在加载分享内容" />
          <span>正在加载分享内容…</span>
        </main>
      </div>
    );
  }

  if (status === 'invalid') {
    return (
      <div className="app-shell workspace-shell">
        <main className="link-invalid" data-testid="shared-invalid">
          <div className="link-invalid-icon" aria-hidden="true">
            <Unlink size={22} />
          </div>
          <h1>链接已失效</h1>
          <p>这个分享链接已经过期或被分享者吊销。如需继续查看，请联系分享者重新生成链接。</p>
          <code className="slug-pill">/s/…{token.slice(-3)}</code>
          <span className="link-invalid-brand">{PRODUCT_NAME}</span>
        </main>
      </div>
    );
  }

  if (status === 'error' || !data || !editorProps) {
    return (
      <div className="app-shell workspace-shell">
        <main className="workspace-error">
          <h1>无法加载分享内容</h1>
          <p>{errorMessage || '请稍后再试。'}</p>
        </main>
      </div>
    );
  }

  const renderBody = () => {
    if (data.artifact.type === 'whiteboard') {
      return <WhiteboardEditor {...editorProps} readOnly fitWidthOnLoad />;
    }
    if (data.artifact.type === 'docs') {
      return <DocsEditor {...editorProps} readOnly />;
    }
    if (data.artifact.type === 'sheets' || data.artifact.type === 'data') {
      return (
        <main className="workspace-error shared-unsupported" data-testid="shared-unsupported">
          <p>分享链接暂不支持预览这种产物类型。</p>
        </main>
      );
    }
    if (HTML_ENTRY_TYPES.has(data.artifact.type) && data.contentUrl) {
      return (
        <div className="readonly-preview-stage">
          <iframe
            data-testid="canvas-frame"
            key={`${data.contentUrl}-${revision}`}
            title={data.artifact.title}
            src={data.contentUrl}
            sandbox={ARTIFACT_IFRAME_SANDBOX}
          />
        </div>
      );
    }
    if (data.artifact.type === 'design-system') {
      return <DesignSystemEditor {...editorProps} readOnly />;
    }
    if (data.contentUrl) {
      return (
        <div className="readonly-preview-stage">
          <iframe
            data-testid="canvas-frame"
            key={`${data.contentUrl}-${revision}`}
            title={data.artifact.title}
            src={data.contentUrl}
            sandbox={ARTIFACT_IFRAME_SANDBOX}
          />
        </div>
      );
    }
    return (
      <main className="workspace-error shared-unsupported" data-testid="shared-unsupported">
        <p>分享链接暂不支持预览这种产物类型。</p>
      </main>
    );
  };

  return (
    <div className="app-shell workspace-shell shared-shell" data-testid="shared-view">
      <header className="workspace-topbar shared-topbar">
        <div className="workspace-topbar-left shared-topbar-left">
          <BrandMark size={28} />
          <h1 className="shared-title">{data.artifact.title}</h1>
          <span className="type-pill">{typeLabel(data.artifact.type)}</span>
          <span className="version-badge">只读 · v{data.version.number}</span>
          <span className="shared-updated">更新于 {formatRelativeDate(data.artifact.updatedAt)}</span>
        </div>
        <div className="workspace-topbar-actions shared-topbar-meta">
          {data.artifact.type === 'design' || data.artifact.type === 'page' ? (
            <a
              href={buildSharedPlayUrl(token)}
              data-testid="shared-play-link"
              className="ui-button ui-button-secondary ui-button-sm shared-play-link"
            >
              <Smartphone size={14} aria-hidden="true" />
              <span>手机全屏</span>
            </a>
          ) : null}
          <Segmented
            testId="shared-theme-toggle"
            label="主题"
            value={theme}
            onChange={chooseTheme}
            options={[
              { value: 'light', label: '浅色' },
              { value: 'dark', label: '深色' },
            ]}
          />
        </div>
      </header>
      <div className="workspace-body">
        <div className="workspace-editor">{renderBody()}</div>
      </div>
      <footer className="shared-footer">
        <span>通过 {PRODUCT_NAME} 分享</span>
        <span>内容由分享者维护，你看到的是发布时的版本</span>
      </footer>
    </div>
  );
}
