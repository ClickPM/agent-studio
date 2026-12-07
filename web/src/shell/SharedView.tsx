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
import { Badge, Spinner, formatRelativeDate } from './ui';

const POLL_INTERVAL_MS = 15_000;

const TYPE_LABELS: Record<string, string> = {
  design: 'Design',
  'design-system': 'Design System',
  slides: 'Slides',
  whiteboard: 'Whiteboard',
  docs: 'Docs',
  sheets: 'Sheets',
  data: 'Data',
  motion: 'Motion',
  page: 'Page',
};

const HTML_ENTRY_TYPES = new Set(['page', 'design', 'slides', 'motion', 'design-system']);

const noopRunCheck = async (): Promise<void> => undefined;
const noopOpenExport = (): void => undefined;

export function SharedView({ token }: { token: string }) {
  const [data, setData] = useState<SharedArtifactResult | null>(null);
  const [status, setStatus] = useState<'loading' | 'ready' | 'invalid' | 'error'>('loading');
  const [errorMessage, setErrorMessage] = useState('');
  const [revision, setRevision] = useState(0);
  const versionRef = useRef<number | null>(null);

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
        setData(res);
        setStatus('ready');

        timer = setInterval(() => {
          void fetchSharedArtifact(token)
            .then((next) => {
              if (cancelled) return;
              const prevVersion = versionRef.current;
              setData(next);
              if (prevVersion !== null && next.artifact.currentVersion > prevVersion) {
                versionRef.current = next.artifact.currentVersion;
                setRevision((rev) => rev + 1);
              }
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
      theme: 'dark',
      api,
      readOnly: true,
      fitWidthOnLoad: true,
      onOpenExport: noopOpenExport,
      onRunCheck: noopRunCheck,
    };
  }, [artifactRecord, revision, api]);

  if (status === 'loading') {
    return (
      <div className="app-shell workspace-shell">
        <main className="workspace-loading">
          <Spinner label="Loading shared artifact" />
          <span>Loading shared artifact…</span>
        </main>
      </div>
    );
  }

  if (status === 'invalid') {
    return (
      <div className="app-shell workspace-shell">
        <main className="workspace-error shared-invalid" data-testid="shared-invalid">
          <h1>Link unavailable</h1>
          <p>This link is invalid or has been revoked.</p>
        </main>
      </div>
    );
  }

  if (status === 'error' || !data || !editorProps) {
    return (
      <div className="app-shell workspace-shell">
        <main className="workspace-error">
          <h1>Unable to load shared artifact</h1>
          <p>{errorMessage || 'Please try again later.'}</p>
        </main>
      </div>
    );
  }

  const typeLabel = TYPE_LABELS[data.artifact.type] ?? data.artifact.type;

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
          <p>Preview for this artifact type isn&apos;t supported in shared links yet.</p>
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
        <p>Preview for this artifact type isn&apos;t supported in shared links yet.</p>
      </main>
    );
  };

  return (
    <div className="app-shell workspace-shell shared-shell" data-testid="shared-view">
      <header className="workspace-topbar shared-topbar">
        <div className="workspace-topbar-left shared-topbar-left">
          <h1 className="shared-title">{data.artifact.title}</h1>
          <Badge tone="accent">{typeLabel}</Badge>
          <Badge>Read-only</Badge>
        </div>
        <div className="workspace-topbar-actions shared-topbar-meta">
          <span className="shared-updated">Updated {formatRelativeDate(data.artifact.updatedAt)}</span>
        </div>
      </header>
      <div className="workspace-body">
        <div className="workspace-editor">{renderBody()}</div>
      </div>
    </div>
  );
}
