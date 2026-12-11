import { useCallback, useEffect, useMemo, useState } from 'react';
import {
  buildContentFileUrl,
  createEditorAPI,
  setUnauthorizedHandler,
  studioClient,
} from './api/client';
import {
  setSocketNavigateHandler,
  useStudioStore,
} from './store/studioStore';
import {
  ARTIFACT_IFRAME_SANDBOX,
  type EditorProps,
  type VersionMetaRecord,
} from './editors/types';
import { DesignEditor } from './editors/design/DesignEditor';
import { DesignSystemEditor } from './editors/design-system/DesignSystemEditor';
import { WhiteboardEditor } from './editors/whiteboard/WhiteboardEditor';
import { SlidesEditor } from './editors/slides/SlidesEditor';
import { PageEditor } from './editors/page/PageEditor';
import { DocsEditor } from './editors/docs/DocsEditor';
import { SheetsEditor } from './editors/sheets/SheetsEditor';
import { DataEditor } from './editors/data/DataEditor';
import { MotionEditor } from './editors/motion/MotionEditor';
import { applyDocumentTheme } from './preferences';
import { HomeView } from './shell/HomeView';
import { ProjectView } from './shell/ProjectView';
import { LoginView } from './shell/LoginView';
import { WorkspaceTopBar } from './shell/WorkspaceTopBar';
import { HistoryDrawer } from './shell/HistoryDrawer';
import { CommentsDrawer } from './shell/CommentsDrawer';
import { ConformanceDrawer } from './shell/ConformanceDrawer';
import { ExportModal } from './shell/ExportModal';
import { ShareModal } from './shell/ShareModal';
import { SharedView } from './shell/SharedView';
import { PlayView } from './shell/PlayView';
import { PlayPreviewModal } from './shell/PlayPreviewModal';
import { Button, Spinner } from './shell/ui';
import {
  buildArtifactUrl,
  buildLoginUrl,
  buildProjectUrl,
  defaultArtifactViewPath,
  parseRoute,
  sanitizeNextPath,
  type AppRoute,
} from './router';

function readCurrentRoute(): AppRoute {
  return parseRoute(window.location.pathname, window.location.search);
}

export default function App() {
  const [route, setRoute] = useState<AppRoute>(readCurrentRoute);

  useEffect(() => {
    const onPopState = () => {
      const next = readCurrentRoute();
      setRoute(next);
      if (next.kind !== 'shared' && next.kind !== 'sharedPlay') {
        useStudioStore.getState().setCurrentPath(window.location.pathname + window.location.search);
      }
    };
    window.addEventListener('popstate', onPopState);
    return () => window.removeEventListener('popstate', onPopState);
  }, []);

  if (route.kind === 'shared') {
    return <SharedView token={route.token} />;
  }

  if (route.kind === 'sharedPlay') {
    return <PlayView mode="shared" token={route.token} initialScreen={route.screen} />;
  }

  return <WorkbenchApp route={route} setRoute={setRoute} />;
}

function WorkbenchApp({
  route,
  setRoute,
}: {
  route: Exclude<AppRoute, { kind: 'shared' | 'sharedPlay' }>;
  setRoute: (route: AppRoute) => void;
}) {
  const store = useStudioStore();
  const [exportFormat, setExportFormat] = useState<string | undefined>();
  const [shareOpen, setShareOpen] = useState(false);
  const [playPreviewOpen, setPlayPreviewOpen] = useState(false);
  const [selectedCommentId, setSelectedCommentId] = useState<string | null>(null);

  // Read-only canvas preview (?v=N without ?panel=history)
  const [readonlyContentUrl, setReadonlyContentUrl] = useState<string>('');
  const [readonlyVersionMeta, setReadonlyVersionMeta] = useState<VersionMetaRecord | null>(null);
  const [readonlyLoading, setReadonlyLoading] = useState(false);

  const navigate = useCallback((path: string, replace = false) => {
    const current = window.location.pathname + window.location.search;
    if (current !== path) {
      if (replace) {
        window.history.replaceState({}, '', path);
      } else {
        window.history.pushState({}, '', path);
      }
    }
    const next = readCurrentRoute();
    setRoute(next);
    if (next.kind !== 'shared' && next.kind !== 'sharedPlay') {
      useStudioStore.getState().setCurrentPath(path);
    }
  }, [setRoute]);

  const redirectToLogin = useCallback(() => {
    const current = window.location.pathname + window.location.search;
    if (window.location.pathname === '/login' || window.location.pathname === '/login/') {
      setRoute(readCurrentRoute());
      return;
    }
    navigate(buildLoginUrl(current), true);
  }, [navigate, setRoute]);

  useEffect(() => {
    setSocketNavigateHandler((path) => {
      navigate(path, false);
    });
    return () => setSocketNavigateHandler(null);
  }, [navigate]);

  useEffect(() => {
    const onVisibility = () => {
      const visible = document.visibilityState !== 'hidden';
      useStudioStore.getState().sendClientState({
        visible,
        focused: visible && (typeof document.hasFocus === 'function' ? document.hasFocus() : true),
      });
    };
    const onFocus = () => {
      useStudioStore.getState().sendClientState({ focused: true, visible: true });
    };
    const onBlur = () => {
      useStudioStore.getState().sendClientState({ focused: false });
    };
    document.addEventListener('visibilitychange', onVisibility);
    window.addEventListener('focus', onFocus);
    window.addEventListener('blur', onBlur);
    return () => {
      document.removeEventListener('visibilitychange', onVisibility);
      window.removeEventListener('focus', onFocus);
      window.removeEventListener('blur', onBlur);
    };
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
    useStudioStore.getState().setCurrentPath(window.location.pathname + window.location.search);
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
    applyDocumentTheme(store.theme);
  }, [store.theme]);

  const routeId = route.kind === 'artifact' ? route.id : null;
  const canvasVersion = route.kind === 'artifact' ? route.canvasVersion : null;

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

  // Load read-only version preview URL and metadata when /a/{id}?v=N is open.
  useEffect(() => {
    if (store.authState !== 'authenticated' || !routeId || canvasVersion === null) {
      setReadonlyContentUrl('');
      setReadonlyVersionMeta(null);
      setReadonlyLoading(false);
      return;
    }
    let cancelled = false;
    setReadonlyLoading(true);
    setReadonlyContentUrl('');
    setReadonlyVersionMeta(null);
    void Promise.all([
      studioClient.getContentUrl(routeId, canvasVersion),
      studioClient.getVersion(routeId, canvasVersion),
    ])
      .then(([contentRes, verRes]) => {
        if (cancelled) return;
        setReadonlyContentUrl(contentRes.baseUrl);
        setReadonlyVersionMeta(verRes.version);
      })
      .catch((cause) => {
        if (!cancelled) store.setError(cause instanceof Error ? cause.message : String(cause));
      })
      .finally(() => {
        if (!cancelled) setReadonlyLoading(false);
      });
    return () => {
      cancelled = true;
    };
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [store.authState, routeId, canvasVersion]);

  const handleLoginSuccess = useCallback(() => {
    const target = route.kind === 'login' ? route.next : '/';
    navigate(target, true);
    void store
      .initialize()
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

  const isReadOnlyCanvas = canvasVersion !== null;
  const effectiveContentBaseUrl = isReadOnlyCanvas ? readonlyContentUrl : store.contentBaseUrl;
  const displayedVersionNumber = isReadOnlyCanvas
    ? canvasVersion
    : (store.activeVersion?.number ?? store.activeArtifact?.currentVersion ?? 1);
  const displayedVersionMeta = isReadOnlyCanvas ? readonlyVersionMeta : store.activeVersion;

  const api = useMemo(
    () =>
      store.activeArtifact
        ? createEditorAPI(
            store.activeArtifact.id,
            effectiveContentBaseUrl,
            (version) => {
              store.advanceContentVersion(store.activeArtifact!.id, version);
            },
            canvasVersion,
          )
        : null,
    [store.activeArtifact?.id, effectiveContentBaseUrl, store.advanceContentVersion, canvasVersion],
  );
  const activeType = store.types.find((type) => type.id === store.activeArtifact?.type);

  const openExport = useCallback(
    (defaultFormat?: string) => {
      setExportFormat(defaultFormat);
      store.setDrawer('export', true);
    },
    [store],
  );

  const editorProps: EditorProps | null = useMemo(() => {
    if (!store.activeArtifact || !api) return null;
    return {
      artifact: store.activeArtifact,
      comments: store.comments,
      diagnostics: store.diagnostics,
      revision: isReadOnlyCanvas ? 0 : store.revision,
      theme: store.theme,
      api,
      readOnly: isReadOnlyCanvas,
      onOpenExport: openExport,
      onRunCheck: store.runCheck,
      onSelectComment: (commentId) => {
        setSelectedCommentId(commentId);
        store.setDrawer('comments', true);
      },
    };
  }, [
    store.activeArtifact,
    store.comments,
    store.diagnostics,
    store.revision,
    store.theme,
    api,
    isReadOnlyCanvas,
    openExport,
    store.runCheck,
  ]);

  const renderEditor = () => {
    if (!editorProps) return null;
    if (isReadOnlyCanvas && readonlyLoading) {
      return (
        <main className="workspace-loading">
          <Spinner label="正在加载版本预览" />
          <span>正在加载 v{canvasVersion}…</span>
        </main>
      );
    }
    if (isReadOnlyCanvas && editorProps.artifact.type === 'design' && effectiveContentBaseUrl) {
      const viewUrl = buildContentFileUrl(
        effectiveContentBaseUrl,
        defaultArtifactViewPath(editorProps.artifact.type),
      );
      return (
        <div className="readonly-preview-stage">
          <iframe
            data-testid="canvas-frame"
            title={`v${canvasVersion} 预览`}
            src={viewUrl}
            sandbox={ARTIFACT_IFRAME_SANDBOX}
          />
        </div>
      );
    }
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
        <main className="workspace-loading">
          <Spinner label="正在检查登录状态" />
          <span>正在检查登录状态…</span>
        </main>
      </div>
    );
  }

  if (route.kind === 'home') {
    return (
      <div className="app-shell">
        <HomeView
          onOpenHome={() => navigate('/')}
          onOpenProject={(slug) => navigate(buildProjectUrl(slug))}
          onOpenArtifact={(id) => navigate(buildArtifactUrl(id))}
          onLogout={() => void handleLogout()}
        />
      </div>
    );
  }

  if (route.kind === 'project') {
    return (
      <div className="app-shell">
        <ProjectView
          slug={route.slug}
          onOpenHome={() => navigate('/')}
          onOpenProject={(slug) => navigate(buildProjectUrl(slug))}
          onOpenArtifact={(id) => navigate(buildArtifactUrl(id))}
          onLogout={() => void handleLogout()}
        />
      </div>
    );
  }

  if (route.kind === 'artifactPlay') {
    return (
      <PlayView
        mode="artifact"
        artifactId={route.id}
        version={route.version}
        initialScreen={route.screen}
        onBackToCanvas={() =>
          navigate(buildArtifactUrl(route.id, route.version ? { v: route.version } : undefined))
        }
      />
    );
  }

  const historyOpen = route.panel === 'history';

  return (
    <div className="app-shell workspace-shell">
      <WorkspaceTopBar
        onOpenHome={() => navigate('/')}
        onOpenProject={(slug) => navigate(buildProjectUrl(slug))}
        onToggleHistory={() =>
          navigate(
            historyOpen
              ? buildArtifactUrl(route.id)
              : buildArtifactUrl(route.id, { panel: 'history' }),
          )
        }
        onOpenPlayPreview={() => setPlayPreviewOpen(true)}
        onOpenShare={() => setShareOpen(true)}
        historyOpen={historyOpen}
        displayedVersionNumber={displayedVersionNumber}
        displayedVersionMeta={displayedVersionMeta}
        readOnly={isReadOnlyCanvas}
        onLogout={() => void handleLogout()}
      />
      {isReadOnlyCanvas ? (
        <div data-testid="readonly-banner" className="readonly-banner" role="status">
          <span>
            正在以只读方式查看 <strong>v{canvasVersion}</strong>。
          </span>
          <div className="readonly-banner-actions">
            <Button
              variant="secondary"
              size="sm"
              onClick={() => navigate(buildArtifactUrl(route.id, { panel: 'history', v: canvasVersion }))}
            >
              在版本历史中查看
            </Button>
            <Button variant="primary" size="sm" onClick={() => navigate(buildArtifactUrl(route.id))}>
              回到最新版本（v{store.activeArtifact?.currentVersion ?? displayedVersionNumber}）
            </Button>
          </div>
        </div>
      ) : null}
      {store.error && store.activeArtifact ? (
        <div className="inline-error workspace-inline-error" role="alert">
          <span>{store.error}</span>
          <Button variant="ghost" size="sm" onClick={() => store.setError(null)}>
            关闭
          </Button>
        </div>
      ) : null}
      <div className="workspace-body">
        {store.loading ? (
          <main className="workspace-loading">
            <Spinner label="正在打开产物" />
            <span>正在打开产物…</span>
          </main>
        ) : store.error && !store.activeArtifact ? (
          <main className="workspace-error">
            <h1>无法打开这个产物</h1>
            <p>{store.error}</p>
            <Button variant="primary" onClick={() => navigate('/')}>
              返回项目
            </Button>
          </main>
        ) : editorProps ? (
          <div className="workspace-editor">{renderEditor()}</div>
        ) : null}

        {historyOpen && store.activeArtifact ? (
          <HistoryDrawer
            artifact={store.activeArtifact}
            selectedVersion={route.historyVersion}
            compareFrom={route.compareFrom}
            compareTo={route.compareTo}
            onSelectVersion={(version) =>
              navigate(buildArtifactUrl(route.id, { panel: 'history', v: version }))
            }
            onCompareVersions={(from, to) =>
              navigate(buildArtifactUrl(route.id, { panel: 'history', from, to }))
            }
            onClearSelection={() =>
              navigate(buildArtifactUrl(route.id, { panel: 'history' }))
            }
            onClose={() => navigate(buildArtifactUrl(route.id))}
          />
        ) : null}
      </div>
      {store.commentsOpen ? (
        <CommentsDrawer
          selectedCommentId={selectedCommentId}
          onClose={() => store.setDrawer('comments', false)}
        />
      ) : null}
      {store.checkOpen ? (
        <ConformanceDrawer onClose={() => store.setDrawer('check', false)} />
      ) : null}
      {store.exportOpen && store.activeArtifact ? (
        <ExportModal
          artifact={store.activeArtifact}
          typeSpec={activeType}
          defaultFormat={exportFormat}
          onClose={() => store.setDrawer('export', false)}
        />
      ) : null}
      {shareOpen && store.activeArtifact ? (
        <ShareModal
          artifact={store.activeArtifact}
          onClose={() => setShareOpen(false)}
        />
      ) : null}
      {playPreviewOpen && store.activeArtifact ? (
        <PlayPreviewModal
          artifact={store.activeArtifact}
          version={canvasVersion}
          onClose={() => setPlayPreviewOpen(false)}
        />
      ) : null}
    </div>
  );
}
