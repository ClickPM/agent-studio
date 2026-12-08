import { useEffect, type ButtonHTMLAttributes, type ReactNode } from 'react';
import { createPortal } from 'react-dom';
import { AlertTriangle, CheckCircle2, Info, LoaderCircle, X } from 'lucide-react';
import clsx from 'clsx';

export const cx = clsx;

export function Button({
  className,
  variant = 'secondary',
  size = 'md',
  type = 'button',
  ...props
}: ButtonHTMLAttributes<HTMLButtonElement> & {
  variant?: 'primary' | 'secondary' | 'ghost' | 'danger';
  size?: 'sm' | 'md';
}) {
  return <button type={type} className={cx('ui-button', `ui-button-${variant}`, `ui-button-${size}`, className)} {...props} />;
}

export function IconButton({
  label,
  className,
  type = 'button',
  ...props
}: ButtonHTMLAttributes<HTMLButtonElement> & { label: string }) {
  return (
    <button
      type={type}
      aria-label={label}
      title={label}
      className={cx('ui-icon-button', className)}
      {...props}
    />
  );
}

export function Badge({ children, tone = 'neutral', className }: { children: ReactNode; tone?: 'neutral' | 'accent' | 'success' | 'warning' | 'danger'; className?: string }) {
  return <span className={cx('ui-badge', `ui-badge-${tone}`, className)}>{children}</span>;
}

export function Spinner({ label = '加载中' }: { label?: string }) {
  return <span className="ui-spinner" role="status" aria-label={label}><LoaderCircle size={15} aria-hidden="true" /></span>;
}

export function Modal({
  title,
  description,
  children,
  onClose,
  className,
  wide = false,
}: {
  title: string;
  description?: string;
  children: ReactNode;
  onClose: () => void;
  className?: string;
  wide?: boolean;
}) {
  useEffect(() => {
    const onKeyDown = (event: KeyboardEvent) => {
      if (event.key === 'Escape') onClose();
    };
    window.addEventListener('keydown', onKeyDown);
    return () => window.removeEventListener('keydown', onKeyDown);
  }, [onClose]);

  return createPortal(
    <div className="ui-modal-backdrop" role="presentation" onMouseDown={(event) => { if (event.target === event.currentTarget) onClose(); }}>
      <section className={cx('ui-modal', wide && 'ui-modal-wide', className)} role="dialog" aria-modal="true" aria-label={title}>
        <header className="ui-modal-header">
          <div>
            <h2>{title}</h2>
            {description ? <p>{description}</p> : null}
          </div>
          <IconButton label="关闭" className="ui-modal-close" onClick={onClose}><X size={17} aria-hidden="true" /></IconButton>
        </header>
        {children}
      </section>
    </div>,
    document.body,
  );
}

export function Drawer({
  title,
  subtitle,
  children,
  onClose,
  footer,
  className,
}: {
  title: string;
  subtitle?: string;
  children: ReactNode;
  onClose: () => void;
  footer?: ReactNode;
  className?: string;
}) {
  useEffect(() => {
    const onKeyDown = (event: KeyboardEvent) => {
      if (event.key === 'Escape') onClose();
    };
    window.addEventListener('keydown', onKeyDown);
    return () => window.removeEventListener('keydown', onKeyDown);
  }, [onClose]);

  return createPortal(
    <div className="ui-drawer-backdrop" role="presentation" onMouseDown={(event) => { if (event.target === event.currentTarget) onClose(); }}>
      <aside className={cx('ui-drawer', className)} role="dialog" aria-modal="true" aria-label={title}>
        <header className="ui-drawer-header">
          <div>
            <h2>{title}</h2>
            {subtitle ? <p>{subtitle}</p> : null}
          </div>
          <IconButton label="关闭" className="ui-modal-close" onClick={onClose}><X size={17} aria-hidden="true" /></IconButton>
        </header>
        <div className="ui-drawer-body">{children}</div>
        {footer ? <footer className="ui-drawer-footer">{footer}</footer> : null}
      </aside>
    </div>,
    document.body,
  );
}

export function SeverityIcon({ severity }: { severity: 'error' | 'warning' | 'info' }) {
  if (severity === 'error') return <AlertTriangle size={15} aria-hidden="true" />;
  if (severity === 'warning') return <AlertTriangle size={15} aria-hidden="true" />;
  return <Info size={15} aria-hidden="true" />;
}

export function StatusIcon({ ok }: { ok: boolean }) {
  return ok ? <CheckCircle2 size={14} aria-hidden="true" /> : <AlertTriangle size={14} aria-hidden="true" />;
}

export function Field({ label, children, hint }: { label: string; children: ReactNode; hint?: string }) {
  return (
    <label className="ui-field">
      <span className="ui-field-label">{label}</span>
      {children}
      {hint ? <span className="ui-field-hint">{hint}</span> : null}
    </label>
  );
}

export function formatBytes(bytes: number): string {
  if (bytes < 1024) return `${bytes} B`;
  if (bytes < 1024 * 1024) return `${(bytes / 1024).toFixed(1)} KB`;
  return `${(bytes / (1024 * 1024)).toFixed(1)} MB`;
}

export function formatRelativeDate(value: string): string {
  const date = new Date(value);
  if (Number.isNaN(date.getTime())) return '未知';
  const seconds = Math.round((date.getTime() - Date.now()) / 1000);
  const future = seconds > 0;
  const abs = Math.abs(seconds);
  const suffix = future ? '后' : '前';
  if (abs < 60) return future ? '即将' : '刚刚';
  if (abs < 3600) return `${Math.round(abs / 60)} 分钟${suffix}`;
  if (abs < 86400) return `${Math.round(abs / 3600)} 小时${suffix}`;
  const days = Math.round(abs / 86400);
  if (days === 1) return future ? '明天' : '昨天';
  if (days < 7) return `${days} 天${suffix}`;
  return formatCalendarDate(date);
}

/** "11 月 28 日", with the year when it differs from the current one. */
export function formatCalendarDate(date: Date): string {
  const monthDay = `${date.getMonth() + 1} 月 ${date.getDate()} 日`;
  return date.getFullYear() === new Date().getFullYear() ? monthDay : `${date.getFullYear()} 年 ${monthDay}`;
}

export function Segmented<T extends string>({
  value,
  options,
  onChange,
  label,
  className,
  testId,
}: {
  value: T;
  options: { value: T; label: ReactNode; testValue?: string }[];
  onChange: (value: T) => void;
  label: string;
  className?: string;
  testId?: string;
}) {
  return (
    <div className={cx('segmented-control', className)} role="group" aria-label={label} data-testid={testId}>
      {options.map((option) => (
        <button
          key={option.value}
          type="button"
          data-value={option.testValue ?? option.value}
          aria-pressed={value === option.value}
          className={cx(value === option.value && 'is-active')}
          onClick={() => onChange(option.value)}
        >
          {option.label}
        </button>
      ))}
    </div>
  );
}
