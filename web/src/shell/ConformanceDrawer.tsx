import { CheckCircle2, RotateCcw } from 'lucide-react';
import { useStudioStore } from '../store/studioStore';
import type { DiagnosticRecord } from '../editors/types';
import { Button, Drawer, Spinner, cx } from './ui';

const ORDER: DiagnosticRecord['severity'][] = ['error', 'warning', 'info'];
const SEVERITY_LABELS: Record<DiagnosticRecord['severity'], string> = {
  error: '错误',
  warning: '警告',
  info: '提示',
};

export function ConformanceDrawer({ onClose }: { onClose: () => void }) {
  const store = useStudioStore();
  const counts = Object.fromEntries(
    ORDER.map((severity) => [severity, store.diagnostics.filter((diagnostic) => diagnostic.severity === severity).length]),
  ) as Record<DiagnosticRecord['severity'], number>;
  const sorted = ORDER.flatMap((severity) => store.diagnostics.filter((diagnostic) => diagnostic.severity === severity));
  const version = store.activeVersion?.number ?? store.activeArtifact?.currentVersion;

  return (
    <Drawer
      title="合规检查"
      subtitle="对当前产物做确定性校验"
      onClose={onClose}
      className="conformance-drawer"
      footer={(
        <div className="drawer-footer-row">
          <span className="conformance-summary">
            {store.checking ? '正在检查…' : `检查结果${version ? ` · v${version}` : ''}`}
          </span>
          <Button variant="secondary" onClick={() => void store.runCheck().catch(() => undefined)} disabled={store.checking}>
            {store.checking ? <Spinner label="正在检查" /> : <RotateCcw size={15} aria-hidden="true" />} 重新检查
          </Button>
        </div>
      )}
    >
      <div className="severity-tiles">
        {ORDER.map((severity) => (
          <div key={severity} className={cx('severity-tile', `is-${severity}`, counts[severity] === 0 && 'is-zero')}>
            <span>{SEVERITY_LABELS[severity]}</span>
            <strong>{counts[severity]}</strong>
          </div>
        ))}
      </div>
      {store.error ? <div className="inline-error" role="alert">{store.error}</div> : null}
      {!store.diagnostics.length && !store.checking ? (
        <div className="drawer-empty conformance-passed">
          <CheckCircle2 size={30} aria-hidden="true" />
          <h3>全部检查通过</h3>
          <p>没有错误、警告或提示。</p>
        </div>
      ) : null}
      <div className="diagnostic-list">
        {sorted.map((diagnostic, index) => (
          <article key={`${diagnostic.code}-${diagnostic.file}-${index}`} className={cx('diagnostic-card', `diagnostic-${diagnostic.severity}`)}>
            <div className="diagnostic-location">
              <span className="diagnostic-dot" aria-label={SEVERITY_LABELS[diagnostic.severity]} />
              <code>{diagnostic.file}{diagnostic.line ? `:${diagnostic.line}${diagnostic.column ? `:${diagnostic.column}` : ''}` : ''}</code>
              <span className="diagnostic-code">{diagnostic.code}</span>
            </div>
            <p>{diagnostic.message}</p>
            {diagnostic.fix ? <div className="diagnostic-fix">建议：{diagnostic.fix}</div> : null}
          </article>
        ))}
      </div>
    </Drawer>
  );
}
