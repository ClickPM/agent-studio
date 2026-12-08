import { useCallback, useEffect, useState, type FormEvent } from 'react';
import { Check, Copy, Link2, Trash2 } from 'lucide-react';
import { studioClient, type ShareRecord } from '../api/client';
import type { ArtifactRecord } from '../editors/types';
import { Badge, Button, Field, Modal, Segmented, Spinner, cx, formatCalendarDate, formatRelativeDate } from './ui';

type ExpiryChoice = 'never' | '24' | '168' | '720';
type KindChoice = 'view' | 'agent';

const KIND_OPTIONS: { value: KindChoice; title: string; description: string }[] = [
  { value: 'view', title: '查看链接', description: '给同事在浏览器中只读查看' },
  { value: 'agent', title: 'Agent 拉取链接', description: '给对方的 Agent 下载文件、压缩包与导出' },
];

function shareStatus(share: ShareRecord): { label: string; tone: 'success' | 'danger' | 'warning' } {
  if (share.active) return { label: '有效', tone: 'success' };
  if (share.revokedAt) return { label: '已吊销', tone: 'danger' };
  return { label: '已过期', tone: 'warning' };
}

function formatExpiry(expiresAt: string | null): string {
  if (!expiresAt) return '永久有效';
  const parsed = Date.parse(expiresAt);
  if (Number.isNaN(parsed)) return expiresAt;
  const date = new Date(parsed);
  return date.getTime() > Date.now() ? `${formatRelativeDate(expiresAt)}过期` : `${formatCalendarDate(date)}过期`;
}

export function ShareModal({
  artifact,
  onClose,
}: {
  artifact: ArtifactRecord;
  onClose: () => void;
}) {
  const [shares, setShares] = useState<ShareRecord[]>([]);
  const [loading, setLoading] = useState(true);
  const [creating, setCreating] = useState(false);
  const [revokingId, setRevokingId] = useState<string | null>(null);
  const [expiry, setExpiry] = useState<ExpiryChoice>('never');
  const [kind, setKind] = useState<KindChoice>('view');
  const [label, setLabel] = useState('');
  const [createdUrl, setCreatedUrl] = useState<string | null>(null);
  const [createdKind, setCreatedKind] = useState<KindChoice>('view');
  const [copied, setCopied] = useState(false);
  const [error, setError] = useState<string | null>(null);

  const loadShares = useCallback(async () => {
    setLoading(true);
    setError(null);
    try {
      const res = await studioClient.listShares(artifact.id);
      setShares(res.shares ?? []);
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : String(cause));
    } finally {
      setLoading(false);
    }
  }, [artifact.id]);

  useEffect(() => {
    void loadShares();
  }, [loadShares]);

  const handleCreate = async (event: FormEvent) => {
    event.preventDefault();
    setCreating(true);
    setError(null);
    setCopied(false);
    try {
      const input: { expiresInHours?: number; label?: string; kind?: 'view' | 'agent' } = {};
      if (expiry !== 'never') input.expiresInHours = Number(expiry);
      if (label.trim()) input.label = label.trim();
      if (kind === 'agent') input.kind = 'agent';
      const res = await studioClient.createShare(artifact.id, input);
      setCreatedUrl(res.url);
      setCreatedKind(res.share.kind ?? 'view');
      setLabel('');
      setShares((current) => [res.share, ...current]);
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : String(cause));
    } finally {
      setCreating(false);
    }
  };

  const handleRevoke = async (shareId: string) => {
    setRevokingId(shareId);
    setError(null);
    try {
      const res = await studioClient.revokeShare(artifact.id, shareId);
      setShares((current) => current.map((item) => (item.id === shareId ? res.share : item)));
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : String(cause));
    } finally {
      setRevokingId(null);
    }
  };

  const handleCopy = async () => {
    if (!createdUrl) return;
    try {
      if (navigator.clipboard?.writeText) {
        await navigator.clipboard.writeText(createdUrl);
      } else {
        const input = document.createElement('textarea');
        input.value = createdUrl;
        document.body.appendChild(input);
        input.select();
        document.execCommand('copy');
        input.remove();
      }
      setCopied(true);
    } catch {
      setError('无法自动复制，请手动选中链接复制。');
    }
  };

  return (
    <Modal
      title={`分享「${artifact.title}」`}
      description="链接只读，随时可以吊销。完整链接只在创建时显示一次。"
      onClose={onClose}
      className="share-modal"
      wide
    >
      <form onSubmit={(event) => void handleCreate(event)} className="modal-form">
        <div className="share-kind-grid" role="radiogroup" aria-label="分享类型">
          {KIND_OPTIONS.map((option) => (
            <button
              key={option.value}
              type="button"
              role="radio"
              aria-checked={kind === option.value}
              data-value={option.value}
              className={cx('choice-card', kind === option.value && 'is-active')}
              onClick={() => setKind(option.value)}
            >
              <strong>{option.title}</strong>
              <span>{option.description}</span>
            </button>
          ))}
        </div>

        <div className="share-create-row">
          <div className="ui-field">
            <span className="ui-field-label">有效期</span>
            <Segmented
              label="有效期"
              value={expiry}
              onChange={setExpiry}
              options={[
                { value: 'never', label: '永久' },
                { value: '24', label: '24 小时' },
                { value: '168', label: '7 天' },
                { value: '720', label: '30 天' },
              ]}
            />
          </div>
          <Field label="备注（可选）">
            <input
              type="text"
              maxLength={80}
              value={label}
              onChange={(event) => setLabel(event.target.value)}
              placeholder="例如：设计评审"
            />
          </Field>
          <Button variant="primary" type="submit" disabled={creating}>
            {creating ? <Spinner label="正在创建链接" /> : <Link2 size={15} aria-hidden="true" />}
            创建链接
          </Button>
        </div>
      </form>

      {error ? <div className="inline-error modal-inline" role="alert">{error}</div> : null}

      {createdUrl ? (
        <div className="share-created-box" role="status" data-testid="share-created-url">
          <div className="share-created-meta">
            <strong>{createdKind === 'agent' ? '新的 Agent 拉取链接（仅显示这一次）' : '新的查看链接（仅显示这一次）'}</strong>
            <code>{createdUrl}</code>
            {createdKind === 'agent' ? (
              <span className="share-created-hint">
                把链接交给对方的 Agent，请求它会返回文件、压缩包与导出的下载地址。
              </span>
            ) : null}
          </div>
          <Button variant="secondary" size="sm" onClick={() => void handleCopy()}>
            {copied ? <Check size={14} aria-hidden="true" /> : <Copy size={14} aria-hidden="true" />}
            {copied ? '已复制' : '复制'}
          </Button>
        </div>
      ) : null}

      <div className="share-list-section">
        <h3>已创建的链接</h3>
        {loading ? (
          <div className="share-list-empty">
            <Spinner label="正在加载分享链接" />
            <span>正在加载…</span>
          </div>
        ) : shares.length === 0 ? (
          <p className="share-list-empty">还没有分享链接。</p>
        ) : (
          <ul className="share-list">
            {shares.map((share) => {
              const status = shareStatus(share);
              return (
                <li key={share.id} className="share-row">
                  <div className="share-row-info">
                    <div className="share-row-title">
                      <strong>{share.label || '未命名链接'}</strong>
                      <code>…{share.tokenHint}</code>
                      <Badge tone="neutral">{share.kind === 'agent' ? 'Agent' : '查看'}</Badge>
                      <Badge tone={status.tone}>{status.label}</Badge>
                    </div>
                    <div className="share-row-meta">
                      <span>{formatRelativeDate(share.createdAt)}创建</span>
                      <span>·</span>
                      <span>{formatExpiry(share.expiresAt)}</span>
                    </div>
                  </div>
                  <Button
                    variant="ghost"
                    size="sm"
                    className="share-revoke"
                    disabled={!share.active || revokingId === share.id}
                    onClick={() => void handleRevoke(share.id)}
                  >
                    {revokingId === share.id ? <Spinner label="正在吊销" /> : <Trash2 size={14} aria-hidden="true" />}
                    吊销
                  </Button>
                </li>
              );
            })}
          </ul>
        )}
      </div>
    </Modal>
  );
}
