import { LogOut, Moon, Sun } from 'lucide-react';
import { useStudioStore } from '../store/studioStore';
import { IconButton, cx } from './ui';

/** Live-connection indicator. Pages render exactly one of these. */
export function ConnectionStatus({ detail, className }: { detail?: string; className?: string }) {
  const connected = useStudioStore((state) => state.wsConnected);
  return (
    <span
      data-testid="connection-status"
      data-connected={connected ? 'true' : 'false'}
      className={cx('ws-status', connected && 'is-live', className)}
      title={connected ? '已连接实时更新' : '实时更新已断开'}
    >
      <span className="ws-status-dot" aria-hidden="true" />
      <span className="ws-status-label">{connected ? '实时连接' : '离线'}</span>
      {detail ? <span className="ws-status-detail">{detail}</span> : null}
    </span>
  );
}

/** Follow-agent switch drawn as a two-segment control; one button toggles it. */
export function FollowToggle({ compact = false }: { compact?: boolean }) {
  const followAgent = useStudioStore((state) => state.followAgent);
  const toggleFollowAgent = useStudioStore((state) => state.toggleFollowAgent);
  return (
    <button
      type="button"
      data-testid="follow-toggle"
      aria-pressed={followAgent ? 'true' : 'false'}
      className={cx('follow-switch', compact && 'is-compact', followAgent && 'is-on')}
      onClick={toggleFollowAgent}
      title={followAgent ? '正在跟随 Agent 的导航，点击切换为手动' : '手动浏览，点击开始跟随 Agent'}
    >
      <span className={cx('follow-switch-seg', followAgent && 'is-active')}>{compact ? '跟随' : '跟随 Agent'}</span>
      <span className={cx('follow-switch-seg', !followAgent && 'is-active')}>手动</span>
    </button>
  );
}

export function GlobalStatusControls({ onLogout, showConnection = false }: { onLogout?: () => void; showConnection?: boolean }) {
  const theme = useStudioStore((state) => state.theme);
  const toggleTheme = useStudioStore((state) => state.toggleTheme);
  return (
    <div className="global-status-controls">
      {showConnection ? <ConnectionStatus /> : null}
      <FollowToggle compact={showConnection} />
      <IconButton className="topbar-icon-button" label={theme === 'dark' ? '切换到浅色主题' : '切换到深色主题'} onClick={toggleTheme}>
        {theme === 'dark' ? <Sun size={16} aria-hidden="true" /> : <Moon size={16} aria-hidden="true" />}
      </IconButton>
      {onLogout ? (
        <IconButton className="topbar-icon-button" data-testid="logout" label="退出登录" onClick={onLogout}>
          <LogOut size={16} aria-hidden="true" />
        </IconButton>
      ) : null}
    </div>
  );
}
