import { AlertTriangle, CheckCircle2, Info, RotateCcw } from 'lucide-react';
import { useStudioStore } from '../store/studioStore';
import type { DiagnosticRecord } from '../editors/types';
import { Badge, Button, Drawer, SeverityIcon, Spinner, cx } from './ui';

const ORDER: DiagnosticRecord['severity'][] = ['error', 'warning', 'info'];

export function ConformanceDrawer({ onClose }: { onClose: () => void }) {
  const store = useStudioStore();
  const grouped = ORDER.map((severity) => ({
    severity,
    items: store.diagnostics.filter((diagnostic) => diagnostic.severity === severity),
  })).filter((group) => group.items.length > 0);
  const errors = store.diagnostics.filter((diagnostic) => diagnostic.severity === 'error').length;
  const warnings = store.diagnostics.filter((diagnostic) => diagnostic.severity === 'warning').length;

  return (
    <Drawer
      title="Conformance check"
      subtitle="Deterministic validation for the active artifact"
      onClose={onClose}
      className="conformance-drawer"
      footer={(
        <div className="drawer-footer-row">
          <div className="conformance-summary">
            {errors ? <AlertTriangle size={16} aria-hidden="true" /> : <CheckCircle2 size={16} aria-hidden="true" />}
            <span>{errors} errors · {warnings} warnings</span>
          </div>
          <Button variant="primary" onClick={() => void store.runCheck().catch(() => undefined)} disabled={store.checking}>
            {store.checking ? <Spinner label="Running check" /> : <RotateCcw size={15} aria-hidden="true" />} Re-run
          </Button>
        </div>
      )}
    >
      {store.error ? <div className="inline-error" role="alert">{store.error}</div> : null}
      {!store.diagnostics.length && !store.checking ? (
        <div className="drawer-empty conformance-passed">
          <CheckCircle2 size={30} aria-hidden="true" />
          <h3>All checks passed</h3>
          <p>No errors, warnings, or informational findings were reported.</p>
        </div>
      ) : null}
      {grouped.map((group) => (
        <section key={group.severity} className={cx('diagnostic-group', `diagnostic-${group.severity}`)}>
          <header>
            <SeverityIcon severity={group.severity} />
            <h3>{group.severity}</h3>
            <Badge tone={group.severity === 'error' ? 'danger' : group.severity === 'warning' ? 'warning' : 'neutral'}>{group.items.length}</Badge>
          </header>
          <div className="diagnostic-list">
            {group.items.map((diagnostic, index) => (
              <article key={`${diagnostic.code}-${diagnostic.file}-${index}`} className="diagnostic-card">
                <div className="diagnostic-location">
                  <code>{diagnostic.file}{diagnostic.line ? `:${diagnostic.line}${diagnostic.column ? `:${diagnostic.column}` : ''}` : ''}</code>
                  <Badge>{diagnostic.code}</Badge>
                </div>
                <p>{diagnostic.message}</p>
                {diagnostic.fix ? (
                  <div className="diagnostic-fix">
                    {diagnostic.severity === 'info' ? <Info size={14} aria-hidden="true" /> : <AlertTriangle size={14} aria-hidden="true" />}
                    <span>{diagnostic.fix}</span>
                  </div>
                ) : null}
              </article>
            ))}
          </div>
        </section>
      ))}
    </Drawer>
  );
}
