import { useEffect, useState } from 'react';
import { AlertTriangle, CheckCircle2, ChevronLeft, Download, LogOut, MessageSquare, Moon, Sun, Wifi, WifiOff } from 'lucide-react';
import { useStudioStore } from '../store/studioStore';
import { Badge, Button, IconButton, Spinner, cx } from './ui';

export function WorkspaceTopBar({ onBack, onLogout }: { onBack: () => void; onLogout?: () => void }) {
  const store = useStudioStore();
  const artifact = store.activeArtifact;
  const [title, setTitle] = useState(artifact?.title ?? '');

  useEffect(() => setTitle(artifact?.title ?? ''), [artifact?.id, artifact?.title]);

  if (!artifact) return null;
  const spec = store.types.find((type) => type.id === artifact.type);
  const errors = store.diagnostics.filter((diagnostic) => diagnostic.severity === 'error').length;
  const warnings = store.diagnostics.filter((diagnostic) => diagnostic.severity === 'warning').length;
  const openComments = store.comments.filter((comment) => comment.status === 'open').length;

  const saveTitle = async () => {
    const next = title.trim();
    if (!next || next === artifact.title) {
      setTitle(artifact.title);
      return;
    }
    try {
      await store.renameArtifact(artifact.id, next);
    } catch {
      setTitle(artifact.title);
    }
  };

  return (
    <header className="workspace-topbar">
      <div className="workspace-topbar-left">
        <IconButton label="Back to library" onClick={onBack}><ChevronLeft size={18} aria-hidden="true" /></IconButton>
        <div className="workspace-title-wrap">
          <input
            className="workspace-title"
            aria-label="Artifact title"
            value={title}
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
            <span className={cx('ws-status', store.wsConnected && 'is-live')}>
              {store.wsConnected ? <Wifi size={12} aria-hidden="true" /> : <WifiOff size={12} aria-hidden="true" />}
              {store.wsConnected ? 'Live' : 'Offline'}
            </span>
          </div>
        </div>
      </div>
      <div className="workspace-topbar-actions">
        <Button
          variant="ghost"
          size="sm"
          className={cx(store.checkOpen && 'is-active')}
          onClick={() => void store.runCheck().catch(() => undefined)}
          disabled={store.checking}
          aria-label={`Run conformance check${errors ? `, ${errors} errors` : ''}${warnings ? `, ${warnings} warnings` : ''}`}
        >
          {store.checking ? <Spinner label="Checking" /> : errors ? <AlertTriangle size={15} aria-hidden="true" /> : <CheckCircle2 size={15} aria-hidden="true" />}
          <span>Check</span>
          {errors + warnings > 0 ? <span className={cx('count-badge', errors ? 'is-error' : 'is-warning')}>{errors + warnings}</span> : null}
        </Button>
        <Button variant="ghost" size="sm" className={cx(store.commentsOpen && 'is-active')} onClick={() => store.setDrawer('comments', !store.commentsOpen)} aria-label={`Toggle comments, ${openComments} open`}>
          <MessageSquare size={15} aria-hidden="true" />
          <span>Comments</span>
          {openComments ? <span className="count-badge">{openComments}</span> : null}
        </Button>
        <Button variant="secondary" size="sm" onClick={() => store.setDrawer('export', true)}><Download size={15} aria-hidden="true" /> Export</Button>
        <IconButton label={`Switch to ${store.theme === 'dark' ? 'light' : 'dark'} theme`} onClick={store.toggleTheme}>
          {store.theme === 'dark' ? <Sun size={17} aria-hidden="true" /> : <Moon size={17} aria-hidden="true" />}
        </IconButton>
        {onLogout ? (
          <IconButton data-testid="logout" label="Sign out" onClick={onLogout}>
            <LogOut size={16} aria-hidden="true" />
          </IconButton>
        ) : null}
      </div>
    </header>
  );
}
