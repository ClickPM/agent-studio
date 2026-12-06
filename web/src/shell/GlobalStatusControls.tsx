import { Eye, EyeOff, LogOut, Moon, Sun, Wifi, WifiOff } from 'lucide-react';
import { useStudioStore } from '../store/studioStore';
import { Button, IconButton, cx } from './ui';

export function GlobalStatusControls({ onLogout }: { onLogout?: () => void }) {
  const store = useStudioStore();
  return (
    <div className="global-status-controls">
      <span
        data-testid="connection-status"
        data-connected={store.wsConnected ? 'true' : 'false'}
        className={cx('ws-status', store.wsConnected && 'is-live')}
        title={store.wsConnected ? 'Connected to live updates' : 'Disconnected from live updates'}
      >
        {store.wsConnected ? <Wifi size={12} aria-hidden="true" /> : <WifiOff size={12} aria-hidden="true" />}
        <span>{store.wsConnected ? 'Live' : 'Offline'}</span>
      </span>
      <Button
        data-testid="follow-toggle"
        variant="ghost"
        size="sm"
        aria-pressed={store.followAgent ? 'true' : 'false'}
        className={cx('follow-toggle-btn', store.followAgent && 'is-active')}
        onClick={store.toggleFollowAgent}
        title={store.followAgent ? 'Following agent navigation' : 'Not following agent navigation'}
      >
        {store.followAgent ? <Eye size={14} aria-hidden="true" /> : <EyeOff size={14} aria-hidden="true" />}
        <span>Follow</span>
      </Button>
      <IconButton
        label={`Switch to ${store.theme === 'dark' ? 'light' : 'dark'} theme`}
        onClick={store.toggleTheme}
      >
        {store.theme === 'dark' ? <Sun size={16} aria-hidden="true" /> : <Moon size={16} aria-hidden="true" />}
      </IconButton>
      {onLogout ? (
        <IconButton data-testid="logout" label="Sign out" onClick={onLogout}>
          <LogOut size={16} aria-hidden="true" />
        </IconButton>
      ) : null}
    </div>
  );
}
