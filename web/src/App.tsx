import { useCallback, useEffect, useMemo, useState } from 'react';
import { createEditorAPI } from './api/client';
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
import { WorkspaceTopBar } from './shell/WorkspaceTopBar';
import { CommentsDrawer } from './shell/CommentsDrawer';
import { ConformanceDrawer } from './shell/ConformanceDrawer';
import { ExportModal } from './shell/ExportModal';
import { Button, Spinner } from './shell/ui';

function readRoute(): string | null {
  const match = window.location.pathname.match(/^\/a\/([^/]+)\/?$/);
  if (!match) return null;
  try { return decodeURIComponent(match[1]); } catch { return null; }
}

export default function App() {
  const store = useStudioStore();
  const [routeId, setRouteId] = useState<string | null>(readRoute);
  const [exportFormat, setExportFormat] = useState<string | undefined>();
  const [selectedCommentId, setSelectedCommentId] = useState<string | null>(null);

  const navigate = useCallback((path: string) => {
    window.history.pushState({}, '', path);
    setRouteId(readRoute());
  }, []);

  useEffect(() => {
    const onPopState = () => setRouteId(readRoute());
    window.addEventListener('popstate', onPopState);
    return () => window.removeEventListener('popstate', onPopState);
  }, []);

  useEffect(() => {
    void store.initialize().catch((cause: unknown) => store.setError(cause instanceof Error ? cause.message : String(cause)));
    store.connectWS();
    return () => store.disconnectWS();
    // The store connection is process-wide and intentionally established once.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);

  useEffect(() => {
    document.documentElement.classList.toggle('theme-light', store.theme === 'light');
    document.documentElement.style.colorScheme = store.theme;
  }, [store.theme]);

  useEffect(() => {
    if (!store.ready) return;
    if (routeId) {
      setSelectedCommentId(null);
      void store.openArtifact(routeId);
    } else {
      store.closeArtifact();
    }
    // Route changes, not every store update, drive artifact navigation.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [routeId, store.ready]);

  const api = useMemo(() => store.activeArtifact ? createEditorAPI(store.activeArtifact.id) : null, [store.activeArtifact?.id]);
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

  if (!routeId) {
    return (
      <div className="app-shell">
        <LibraryView onOpen={(id) => navigate(`/a/${encodeURIComponent(id)}`)} />
      </div>
    );
  }

  return (
    <div className="app-shell workspace-shell">
      <WorkspaceTopBar onBack={() => navigate('/')} />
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
