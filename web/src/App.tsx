import { useCallback, useEffect, useMemo, useState } from 'react';
import { BarChart3, Clapperboard, FileText, Table2 } from 'lucide-react';
import { createEditorAPI } from './api/client';
import { useStudioStore } from './store/studioStore';
import type { EditorProps, TypeSpecRecord } from './editors/types';
import { DesignEditor } from './editors/design/DesignEditor';
import { DesignSystemEditor } from './editors/design-system/DesignSystemEditor';
import { WhiteboardEditor } from './editors/whiteboard/WhiteboardEditor';
import { SlidesEditor } from './editors/slides/SlidesEditor';
import { PageEditor } from './editors/page/PageEditor';
import { LibraryView } from './shell/LibraryView';
import { WorkspaceTopBar } from './shell/WorkspaceTopBar';
import { CommentsDrawer } from './shell/CommentsDrawer';
import { ConformanceDrawer } from './shell/ConformanceDrawer';
import { ExportModal } from './shell/ExportModal';
import { Badge, Button, Spinner } from './shell/ui';

function readRoute(): string | null {
  const match = window.location.pathname.match(/^\/a\/([^/]+)\/?$/);
  if (!match) return null;
  try { return decodeURIComponent(match[1]); } catch { return null; }
}

function WaveThreeSlot({ type, spec }: { type: string; spec?: TypeSpecRecord }) {
  const content = {
    docs: { title: 'Documents', description: 'Multi-tab rich-text editing is being connected in Wave 3.', icon: FileText },
    sheets: { title: 'Spreadsheets', description: 'Formula grids and CSV import are being connected in Wave 3.', icon: Table2 },
    data: { title: 'Data dashboards', description: 'Datasets and interactive charts are being connected in Wave 3.', icon: BarChart3 },
    motion: { title: 'Motion', description: 'Timeline editing and playback are being connected in Wave 3.', icon: Clapperboard },
  }[type] ?? { title: spec?.name ?? type, description: 'This artifact type is ready for its editor integration.', icon: FileText };
  const Icon = content.icon;
  return (
    <main className="wave-slot">
      <div className="wave-slot-card">
        <div className="wave-slot-icon"><Icon size={30} aria-hidden="true" /></div>
        <Badge tone="accent">Wave 3 editor slot</Badge>
        <h1>{content.title}</h1>
        <p>{content.description}</p>
        <div className="wave-slot-contract">
          <strong>Editor contract ready</strong>
          <code>EditorProps · EditorAPI · {spec?.storage ?? 'files'} storage</code>
        </div>
      </div>
    </main>
  );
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
      case 'docs':
      case 'sheets':
      case 'data':
      case 'motion': return <WaveThreeSlot type={editorProps.artifact.type} spec={activeType} />;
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
