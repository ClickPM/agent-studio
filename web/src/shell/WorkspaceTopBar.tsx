import { useEffect, useState } from 'react';
import {
  AlertTriangle,
  CheckCircle2,
  Download,
  History,
  MessageSquare,
  RefreshCw,
  Share2,
} from 'lucide-react';
import { isUnauthorizedError } from '../api/client';
import { useStudioStore } from '../store/studioStore';
import type { VersionMetaRecord } from '../editors/types';
import { GlobalStatusControls } from './GlobalStatusControls';
import { Badge, Button, Spinner, cx, formatRelativeDate } from './ui';

export function formatVersionBadgeText(versionNumber: number, meta: VersionMetaRecord | null): string {
  const parts = [`v${versionNumber}`];
  if (meta?.tokenName) parts.push(meta.tokenName);
  if (meta?.agentLabel) parts.push(meta.agentLabel);
  if (meta?.createdAt) parts.push(formatRelativeDate(meta.createdAt));
  return parts.join(' · ');
}

export function WorkspaceTopBar({
  onOpenProject,
  onToggleHistory,
  onOpenShare,
  historyOpen,
  displayedVersionNumber,
  displayedVersionMeta,
  readOnly,
  onLogout,
}: {
  onOpenProject: (slug: string) => void;
  onToggleHistory: () => void;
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
        <Button
          data-testid="breadcrumb-project"
          variant="ghost"
          size="sm"
          className="breadcrumb-project-btn"
          onClick={() => onOpenProject(project?.slug ?? 'default')}
        >
          {project?.name ?? 'Default'}
        </Button>
        <span className="topbar-sep" aria-hidden="true">/</span>
        <div className="workspace-title-wrap">
          <input
            className="workspace-title"
            aria-label="Artifact title"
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
          <div className="workspace-subtitle">
            <Badge tone="accent">{spec?.name ?? artifact.type}</Badge>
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
                  DS v{ds.installedVersion}
                  {ds.outdated ? ` → v${ds.latestVersion}` : ` / v${ds.latestVersion}`}
                </span>
                {ds.outdated ? (
                  <Button
                    data-testid="ds-sync"
                    variant="secondary"
                    size="sm"
                    disabled={syncingDS || readOnly}
                    onClick={() => void handleSyncDS()}
                  >
                    {syncingDS ? <Spinner label="Syncing design system" /> : <RefreshCw size={12} aria-hidden="true" />}
                    Sync
                  </Button>
                ) : null}
              </span>
            ) : null}
          </div>
        </div>
      </div>
      <div className="workspace-topbar-actions">
        <Button
          data-testid="history-toggle"
          variant="ghost"
          size="sm"
          className={cx(historyOpen && 'is-active')}
          aria-pressed={historyOpen ? 'true' : 'false'}
          onClick={onToggleHistory}
        >
          <History size={15} aria-hidden="true" />
          <span>History</span>
        </Button>
        <Button
          variant="ghost"
          size="sm"
          className={cx(store.checkOpen && 'is-active')}
          onClick={() =>
            void store.runCheck().catch((cause) => {
              if (!isUnauthorizedError(cause)) {
                store.setError(cause instanceof Error ? cause.message : String(cause));
              }
            })
          }
          disabled={store.checking}
          aria-label={`Run conformance check${errors ? `, ${errors} errors` : ''}${warnings ? `, ${warnings} warnings` : ''}`}
        >
          {store.checking ? (
            <Spinner label="Checking" />
          ) : errors ? (
            <AlertTriangle size={15} aria-hidden="true" />
          ) : (
            <CheckCircle2 size={15} aria-hidden="true" />
          )}
          <span>Check</span>
          {errors + warnings > 0 ? (
            <span className={cx('count-badge', errors ? 'is-error' : 'is-warning')}>{errors + warnings}</span>
          ) : null}
        </Button>
        <Button
          variant="ghost"
          size="sm"
          className={cx(store.commentsOpen && 'is-active')}
          onClick={() => store.setDrawer('comments', !store.commentsOpen)}
          aria-label={`Toggle comments, ${openComments} open`}
        >
          <MessageSquare size={15} aria-hidden="true" />
          <span>Comments</span>
          {openComments ? <span className="count-badge">{openComments}</span> : null}
        </Button>
        <Button variant="secondary" size="sm" onClick={() => store.setDrawer('export', true)}>
          <Download size={15} aria-hidden="true" /> Export
        </Button>
        {onOpenShare ? (
          <Button data-testid="share-button" variant="secondary" size="sm" onClick={onOpenShare}>
            <Share2 size={15} aria-hidden="true" />
            <span>Share</span>
          </Button>
        ) : null}
        <GlobalStatusControls onLogout={onLogout} />
      </div>
    </header>
  );
}
