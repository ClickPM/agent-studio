import { useEffect, useState } from 'react';
import {
  AlertTriangle,
  CheckCircle2,
  Download,
  History,
  MessageSquare,
  RefreshCw,
  Share2,
  Smartphone,
} from 'lucide-react';
import { isUnauthorizedError } from '../api/client';
import { useStudioStore } from '../store/studioStore';
import type { VersionMetaRecord } from '../editors/types';
import { BrandMark, typeLabel } from './brand';
import { GlobalStatusControls } from './GlobalStatusControls';
import { Button, Spinner, cx, formatRelativeDate } from './ui';

export function formatVersionBadgeText(versionNumber: number, meta: VersionMetaRecord | null): string {
  const parts = [`v${versionNumber}`];
  if (meta?.tokenName) parts.push(meta.tokenName);
  if (meta?.agentLabel) parts.push(meta.agentLabel);
  if (meta?.createdAt) parts.push(formatRelativeDate(meta.createdAt));
  return parts.join(' · ');
}

export function WorkspaceTopBar({
  onOpenProject,
  onOpenHome,
  onToggleHistory,
  onOpenPlayPreview,
  onOpenShare,
  historyOpen,
  displayedVersionNumber,
  displayedVersionMeta,
  readOnly,
  onLogout,
}: {
  onOpenProject: (slug: string) => void;
  onOpenHome?: () => void;
  onToggleHistory: () => void;
  onOpenPlayPreview?: () => void;
  onOpenShare?: () => void;
  historyOpen: boolean;
  displayedVersionNumber: number;
  displayedVersionMeta: VersionMetaRecord | null;
  readOnly?: boolean;
  onLogout?: () => void;
}) {
  const store = useStudioStore();
  const artifact = store.activeArtifact;
  const [title, setTitle] = useState(artifact?.title ?? '');
  const [syncingDS, setSyncingDS] = useState(false);

  useEffect(() => setTitle(artifact?.title ?? ''), [artifact?.id, artifact?.title]);

  if (!artifact) return null;
  const spec = store.types.find((type) => type.id === artifact.type);
  const project = store.projects.find((p) => p.id === artifact.projectId) ?? null;
  const errors = store.diagnostics.filter((diagnostic) => diagnostic.severity === 'error').length;
  const warnings = store.diagnostics.filter((diagnostic) => diagnostic.severity === 'warning').length;
  const openComments = store.comments.filter((comment) => comment.status === 'open').length;
  const ds = store.activeDesignSystem;

  const saveTitle = async () => {
    if (readOnly) return;
    const next = title.trim();
    if (!next || next === artifact.title) {
      setTitle(artifact.title);
      return;
    }
    try {
      await store.renameArtifact(artifact.id, next);
    } catch (cause) {
      setTitle(artifact.title);
      if (!isUnauthorizedError(cause)) {
        store.setError(cause instanceof Error ? cause.message : String(cause));
      }
    }
  };

  const handleSyncDS = async () => {
    setSyncingDS(true);
    try {
      await store.syncActiveDesignSystem();
    } catch (cause) {
      store.setError(cause instanceof Error ? cause.message : String(cause));
    } finally {
      setSyncingDS(false);
    }
  };

  return (
    <header className="workspace-topbar">
      <div className="workspace-topbar-left">
        {onOpenHome ? (
          <button type="button" className="workspace-home" onClick={onOpenHome} aria-label="返回项目首页" title="返回项目首页">
            <BrandMark size={28} />
          </button>
        ) : (
          <BrandMark size={28} />
        )}
        <Button
          data-testid="breadcrumb-project"
          variant="ghost"
          size="sm"
          className="breadcrumb-project-btn"
          onClick={() => onOpenProject(project?.slug ?? 'default')}
        >
          {project?.name ?? '默认项目'}
        </Button>
        <span className="breadcrumb-sep" aria-hidden="true">/</span>
        <input
          className="workspace-title"
          aria-label="产物标题"
          value={title}
          readOnly={readOnly}
          onChange={(event) => setTitle(event.target.value)}
          onBlur={() => void saveTitle()}
          onKeyDown={(event) => {
            if (event.key === 'Enter') event.currentTarget.blur();
            if (event.key === 'Escape') {
              setTitle(artifact.title);
              event.currentTarget.blur();
            }
          }}
        />
        <div className="workspace-meta">
          <span className="type-pill">{typeLabel(artifact.type, spec?.name)}</span>
          <span
            data-testid="version-badge"
            data-version={String(displayedVersionNumber)}
            className="version-badge"
          >
            {formatVersionBadgeText(displayedVersionNumber, displayedVersionMeta)}
          </span>
          {ds ? (
            <span
              data-testid="ds-status"
              data-outdated={ds.outdated ? 'true' : 'false'}
              className={cx('ds-status-pill', ds.outdated && 'is-outdated')}
            >
              <span>
                设计系统 v{ds.installedVersion}
                {ds.outdated ? ` → v${ds.latestVersion}` : ` / v${ds.latestVersion}`}
              </span>
              {ds.outdated ? (
                <button
                  type="button"
                  data-testid="ds-sync"
                  className="ds-sync-button"
                  disabled={syncingDS || readOnly}
                  onClick={() => void handleSyncDS()}
                >
                  {syncingDS ? <Spinner label="正在同步设计系统" /> : <RefreshCw size={12} aria-hidden="true" />}
                  同步
                </button>
              ) : null}
            </span>
          ) : null}
        </div>
      </div>
      <div className="workspace-topbar-actions">
        <div className="segmented-control workspace-panels" role="group" aria-label="面板">
          <button
            type="button"
            data-testid="history-toggle"
            className={cx(historyOpen && 'is-active')}
            aria-pressed={historyOpen ? 'true' : 'false'}
            onClick={onToggleHistory}
          >
            <History size={14} aria-hidden="true" />
            <span className="panel-label">版本历史</span>
          </button>
          <button
            type="button"
            className={cx(store.checkOpen && 'is-active')}
            aria-pressed={store.checkOpen ? 'true' : 'false'}
            onClick={() =>
              void store.runCheck().catch((cause) => {
                if (!isUnauthorizedError(cause)) {
                  store.setError(cause instanceof Error ? cause.message : String(cause));
                }
              })
            }
            disabled={store.checking}
            aria-label={`运行合规检查${errors ? `，${errors} 个错误` : ''}${warnings ? `，${warnings} 个警告` : ''}`}
          >
            {store.checking ? (
              <Spinner label="正在检查" />
            ) : errors ? (
              <AlertTriangle size={14} aria-hidden="true" />
            ) : (
              <CheckCircle2 size={14} aria-hidden="true" />
            )}
            <span className="panel-label">检查</span>
            {errors + warnings > 0 ? (
              <span className={cx('count-badge', errors ? 'is-error' : 'is-warning')}>{errors + warnings}</span>
            ) : null}
          </button>
          <button
            type="button"
            className={cx(store.commentsOpen && 'is-active')}
            aria-pressed={store.commentsOpen ? 'true' : 'false'}
            onClick={() => store.setDrawer('comments', !store.commentsOpen)}
            aria-label={`评论，${openComments} 条待处理`}
          >
            <MessageSquare size={14} aria-hidden="true" />
            <span className="panel-label">评论</span>
            {openComments ? <span className="count-badge is-accent">{openComments}</span> : null}
          </button>
        </div>
        {onOpenPlayPreview && (artifact.type === 'design' || artifact.type === 'page') ? (
          <Button
            data-testid="play-preview-button"
            variant="secondary"
            size="sm"
            onClick={onOpenPlayPreview}
            aria-label="手机预览"
          >
            <Smartphone size={14} aria-hidden="true" />
            <span className="panel-label">手机预览</span>
          </Button>
        ) : null}
        <Button variant="secondary" size="sm" onClick={() => store.setDrawer('export', true)}>
          <Download size={14} aria-hidden="true" />
          <span className="panel-label">导出</span>
        </Button>
        {onOpenShare ? (
          <Button data-testid="share-button" variant="primary" size="sm" onClick={onOpenShare}>
            <Share2 size={14} aria-hidden="true" />
            <span className="panel-label">分享</span>
          </Button>
        ) : null}
        <span className="topbar-divider" aria-hidden="true" />
        <GlobalStatusControls onLogout={onLogout} showConnection />
      </div>
    </header>
  );
}
