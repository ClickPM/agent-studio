import { useState, type FormEvent } from 'react';
import { KeyRound } from 'lucide-react';
import { useStudioStore } from '../store/studioStore';
import { Button, Field, Spinner } from './ui';

export function LoginView({ onSuccess }: { onSuccess: () => void }) {
  const store = useStudioStore();
  const [token, setToken] = useState('');
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);

  const submit = async (event: FormEvent) => {
    event.preventDefault();
    const trimmed = token.trim();
    if (!trimmed) {
      setError('Enter a bearer token.');
      return;
    }
    setBusy(true);
    setError(null);
    try {
      await store.loginWithToken(trimmed);
      setToken('');
      onSuccess();
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : 'Sign-in failed');
    } finally {
      setBusy(false);
    }
  };

  return (
    <main className="login-view">
      <section className="login-card" aria-label="Sign in to Agent Studio">
        <div className="login-brand">
          <div className="library-brand-mark" aria-hidden="true"><span /><span /><span /></div>
          <div>
            <div className="library-eyebrow">Agent Studio</div>
            <h1>Sign in</h1>
            <p>Paste an Agent Studio token (<code>ast_…</code>) or open a link from <code>studio login</code>.</p>
          </div>
        </div>
        <form data-testid="login-form" className="modal-form" onSubmit={(event) => void submit(event)}>
          <Field label="Bearer token" hint="Stored locally in ~/.agent-studio/token on single-machine installs.">
            <input
              data-testid="token-input"
              type="password"
              autoComplete="current-password"
              autoFocus
              value={token}
              onChange={(event) => setToken(event.target.value)}
              placeholder="ast_…"
              required
            />
          </Field>
          {error ? (
            <div data-testid="login-error" className="inline-error" role="alert">
              {error}
            </div>
          ) : null}
          <div className="modal-actions">
            <Button data-testid="login-submit" variant="primary" type="submit" disabled={busy || !token.trim()}>
              {busy ? <Spinner label="Signing in" /> : <KeyRound size={15} aria-hidden="true" />}
              Sign in
            </Button>
          </div>
        </form>
      </section>
    </main>
  );
}
