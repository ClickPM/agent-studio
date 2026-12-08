import { useState, type FormEvent } from 'react';
import { AlertCircle, KeyRound } from 'lucide-react';
import { isUnauthorizedError } from '../api/client';
import { useStudioStore } from '../store/studioStore';
import { BrandMark, PRODUCT_NAME } from './brand';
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
      setError('请输入访问令牌。');
      return;
    }
    setBusy(true);
    setError(null);
    try {
      await store.loginWithToken(trimmed);
      setToken('');
      onSuccess();
    } catch (cause) {
      setError(
        isUnauthorizedError(cause)
          ? '令牌无效或已被吊销，请在终端运行 studio token create 重新签发。'
          : cause instanceof Error
            ? cause.message
            : '登录失败',
      );
    } finally {
      setBusy(false);
    }
  };

  return (
    <main className="login-view">
      <section className="login-card" aria-label={`登录 ${PRODUCT_NAME}`}>
        <div className="login-brand">
          <BrandMark size={34} />
          <span>{PRODUCT_NAME}</span>
        </div>
        <div className="login-heading">
          <h1>登录</h1>
          <p>
            粘贴访问令牌（<code>ast_…</code>），或直接打开 <code>studio login</code> 生成的登录链接。
          </p>
        </div>
        <form data-testid="login-form" className="login-form" onSubmit={(event) => void submit(event)}>
          <Field label="访问令牌" hint="单机安装时令牌保存在 ~/.artifact-studio/token">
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
            <div data-testid="login-error" className="inline-error has-icon" role="alert">
              <AlertCircle size={15} aria-hidden="true" />
              <span>{error}</span>
            </div>
          ) : null}
          <Button data-testid="login-submit" className="login-submit" variant="primary" type="submit" disabled={busy || !token.trim()}>
            {busy ? <Spinner label="正在登录" /> : <KeyRound size={15} aria-hidden="true" />}
            登录
          </Button>
        </form>
      </section>
      <p className="login-footnote">
        <span className="status-dot tone-ok" aria-hidden="true" />
        Artifact Studio 守护进程 <code>{window.location.host}</code>
      </p>
    </main>
  );
}
