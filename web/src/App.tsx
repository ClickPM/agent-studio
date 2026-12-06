import { useCallback, useEffect, useMemo, useState } from 'react';
import { createEditorAPI, setUnauthorizedHandler } from './api/client';
import { useStudioStore } from './store/studioStore';
import type { EditorProps } from './editors/types';
import { DesignEditor } from './editors/design/DesignEditor';
import { DesignSystemEditor } from './editors/design-system/DesignSystemEditor';
import { WhiteboardEditor } from './editors/whiteboard/WhiteboardEditor';
import { SlidesEditor } from './editors/slides/SlidesEditor';
import { PageEditor } from './editors/page/PageEditor';
import { DocsEditor } from './editors/docs/DocsEditor';
import { SheetsEditor } from './editors/sheets/SheetsEditor';
import { DataEditor } from './editors/data/DataEditor';
import { MotionEditor } from './editors/motion/MotionEditor';
import { LibraryView } from './shell/LibraryView';
import { LoginView } from './shell/LoginView';
import { WorkspaceTopBar } from './shell/WorkspaceTopBar';
import { CommentsDrawer } from './shell/CommentsDrawer';
import { ConformanceDrawer } from './shell/ConformanceDrawer';
import { ExportModal } from './shell/ExportModal';
import { Button, Spinner } from './shell/ui';

type AppRoute =
  | { kind: 'login'; next: string }
  | { kind: 'artifact'; id: string }
  | { kind: 'library' };

function sanitizeNextPath(raw: string | null): string {
  if (!raw || !raw.startsWith('/') || raw.startsWith('//') || raw.startsWith('/\\')) return '/';
  if (raw === '/login' || raw.startsWith('/login?')) return '/';
  return raw;
}

function readRoute(): AppRoute {
  const pathname = window.location.pathname;
  if (pathname === '/login' || pathname === '/login/') {
    const params = new URLSearchParams(window.location.search);
    return { kind: 'login', next: sanitizeNextPath(params.get('next')) };
  }
  const match = pathname.match(/^\/a\/([^/]+)\/?$/);
  if (match) {
    try {
      return { kind: 'artifact', id: decodeURIComponent(match[1]) };
    } catch {
      return { kind: 'library' };
    }
  }
  return { kind: 'library' };
}

export default function App() {
  const store = useStudioStore();
  const [route, setRoute] = useState<AppRoute>(readRoute);
  const [exportFormat, setExportFormat] = useState<string | undefined>();
  const [selectedCommentId, setSelectedCommentId] = useState<string | null>(null);

  const navigate = useCallback((path: string, replace = false) => {
    if (replace) {
      window.history.replaceState({}, '', path);
    } else {
      window.history.pushState({}, '', path);
    }
    setRoute(readRoute());
  }, []);

  const redirectToLogin = useCallback(() => {
    const current = window.location.pathname + window.location.search;
    if (window.location.pathname === '/login' || window.location.pathname === '/login/') {
      setRoute(readRoute());
      return;
    }
    const next = sanitizeNextPath(current);
    const target = next === '/' ? '/login' : `/login?next=${encodeURIComponent(next)}`;
    navigate(target, true);
  }, [navigate]);

  useEffect(() => {
    const onPopState = () => setRoute(readRoute());
    window.addEventListener('popstate', onPopState);
    return () => window.removeEventListener('popstate', onPopState);
  }, []);

  useEffect(() => {
    setUnauthorizedHandler(() => {
      useStudioStore.getState().markUnauthenticated();
      redirectToLogin();
    });
    return () => setUnauthorizedHandler(null);
  }, [redirectToLogin]);

  useEffect(() => {
    let cancelled = false;
    void (async () => {
      const authed = await store.checkAuth();
      if (cancelled) return;
      if (!authed) {
        redirectToLogin();
        return;
      }
      if (window.location.pathname === '/login' || window.location.pathname === '/login/') {
        const params = new URLSearchParams(window.location.search);
        navigate(sanitizeNextPath(params.get('next')), true);
      }
      try {
        await store.initialize();
      } catch (cause: unknown) {
        if (!cancelled) store.setError(cause instanceof Error ? cause.message : String(cause));
      }
      if (!cancelled && useStudioStore.getState().authState === 'authenticated') {
        store.connectWS();
      }
    })();
    return () => {
      cancelled = true;
      store.disconnectWS();
    };
    // Session bootstrap runs once on mount.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);

  useEffect(() => {
    document.documentElement.classList.toggle('theme-light', store.theme === 'light');
    document.documentElement.style.colorScheme = store.theme;
  }, [store.theme]);

  const routeId = route.kind === 'artifact' ? route.id : null;

  useEffect(() => {
    if (store.authState !== 'authenticated' || !store.ready) return;
    if (routeId) {
      setSelectedCommentId(null);
      void store.openArtifact(routeId);
    } else {
      store.closeArtifact();
    }
    // Route changes, not every store update, drive artifact navigation.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [routeId, store.ready, store.authState]);

  const handleLoginSuccess = useCallback(() => {
    const target = route.kind === 'login' ? route.next : '/';
    navigate(target, true);
    void store.initialize()
      .then(() => {
        if (useStudioStore.getState().authState === 'authenticated') {
          store.connectWS();
        }
      })
      .catch((cause: unknown) => store.setError(cause instanceof Error ? cause.message : String(cause)));
  }, [navigate, route, store]);

  const handleLogout = useCallback(async () => {
    await store.logout();
    navigate('/login', true);
  }, [navigate, store]);

  const api = useMemo(
    () =>
      store.activeArtifact
        ? createEditorAPI(store.activeArtifact.id, store.contentBaseUrl, (version) => {
            store.advanceContentVersion(store.activeArtifact!.id, version);
          })
        : null,
    [store.activeArtifact?.id, store.contentBaseUrl, store.advanceContentVersion],
  );
  const activeType = store.types.find((type) => type.id === store.activeArtifact?.type);

  const openExport = useCallback((defaultFormat?: string) => {
    setExportFormat(defaultFormat);
    store.setDrawer('export', true);
  }, [store]);

  const editorProps: EditorProps | null = useMemo(() => {
    if (!store.activeArtifact || !api) return null;
    return {
      artifact: store.activeArtifact,
      comments: store.comments,
      diagnostics: store.diagnostics,
      revision: store.revision,
      theme: store.theme,
      api,
      onOpenExport: openExport,
      onRunCheck: store.runCheck,
      onSelectComment: (commentId) => {
        setSelectedCommentId(commentId);
        store.setDrawer('comments', true);
      },
    };
  }, [store.activeArtifact, store.comments, store.diagnostics, store.revision, store.theme, api, openExport, store.runCheck]);

  const renderEditor = () => {
    if (!editorProps) return null;
    switch (editorProps.artifact.type) {
      case 'design': return <DesignEditor {...editorProps} />;
      case 'design-system': return <DesignSystemEditor {...editorProps} />;
      case 'whiteboard': return <WhiteboardEditor {...editorProps} />;
      case 'slides': return <SlidesEditor {...editorProps} />;
      case 'page': return <PageEditor {...editorProps} />;
      case 'docs': return <DocsEditor {...editorProps} />;
      case 'sheets': return <SheetsEditor {...editorProps} />;
      case 'data': return <DataEditor {...editorProps} />;
      case 'motion': return <MotionEditor {...editorProps} />;
      default: return <PageEditor {...editorProps} />;
    }
  };

  if (route.kind === 'login' || store.authState === 'unauthenticated') {
    return (
      <div className="app-shell">
        <LoginView onSuccess={handleLoginSuccess} />
      </div>
    );
  }

  if (store.authState === 'unknown') {
    return (
      <div className="app-shell">
        <main className="workspace-loading"><Spinner label="Checking session" /><span>Checking session…</span></main>
      </div>
    );
  }

  if (!routeId) {
    return (
      <div className="app-shell">
        <LibraryView onOpen={(id) => navigate(`/a/${encodeURIComponent(id)}`)} onLogout={() => void handleLogout()} />
      </div>
    );
  }

  return (
    <div className="app-shell workspace-shell">
      <WorkspaceTopBar onBack={() => navigate('/')} onLogout={() => void handleLogout()} />
      {store.loading ? (
        <main className="workspace-loading"><Spinner label="Opening artifact" /><span>Opening artifact…</span></main>
      ) : store.error && !store.activeArtifact ? (
        <main className="workspace-error">
          <h1>Couldn’t open this artifact</h1>
          <p>{store.error}</p>
          <Button variant="primary" onClick={() => navigate('/')}>Back to Library</Button>
        </main>
      ) : editorProps ? (
        <div className="workspace-editor">{renderEditor()}</div>
      ) : null}
      {store.commentsOpen ? <CommentsDrawer selectedCommentId={selectedCommentId} onClose={() => store.setDrawer('comments', false)} /> : null}
      {store.checkOpen ? <ConformanceDrawer onClose={() => store.setDrawer('check', false)} /> : null}
      {store.exportOpen && store.activeArtifact ? (
        <ExportModal artifact={store.activeArtifact} typeSpec={activeType} defaultFormat={exportFormat} onClose={() => store.setDrawer('export', false)} />
      ) : null}
    </div>
  );
}
