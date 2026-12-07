import { useCallback, useEffect, useState, type FormEvent } from 'react';
import { Check, Copy, Link2, Trash2 } from 'lucide-react';
import { studioClient, type ShareRecord } from '../api/client';
import type { ArtifactRecord } from '../editors/types';
import { Badge, Button, Field, Modal, Spinner, formatRelativeDate } from './ui';

type ExpiryChoice = 'never' | '24' | '168' | '720';
type KindChoice = 'view' | 'agent';

function shareStatus(share: ShareRecord): { label: string; tone: 'success' | 'danger' | 'warning' } {
  if (share.active) return { label: 'Active', tone: 'success' };
  if (share.revokedAt) return { label: 'Revoked', tone: 'danger' };
  return { label: 'Expired', tone: 'warning' };
}

function formatExpiry(expiresAt: string | null): string {
  if (!expiresAt) return 'Never expires';
  const parsed = Date.parse(expiresAt);
  if (Number.isNaN(parsed)) return expiresAt;
  return `Expires ${new Date(parsed).toLocaleString()}`;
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
      setError('Could not copy URL automatically; select and copy it manually.');
    }
  };

  return (
    <Modal
      title={`Share ${artifact.title}`}
      description="View links open a read-only page without logging in. Agent pull links return a JSON manifest another agent can download files and exports from."
      onClose={onClose}
      className="share-modal"
    >
      <form onSubmit={(event) => void handleCreate(event)} className="modal-form">
        <div className="form-grid-two">
          <Field label="Type">
            <select
              aria-label="Share type"
              value={kind}
              onChange={(event) => setKind(event.target.value as KindChoice)}
            >
              <option value="view">View link (people)</option>
              <option value="agent">Agent pull link</option>
            </select>
          </Field>
          <Field label="Expiry">
            <select
              aria-label="Share expiry"
              value={expiry}
              onChange={(event) => setExpiry(event.target.value as ExpiryChoice)}
            >
              <option value="never">Never</option>
              <option value="24">24h</option>
              <option value="168">7d</option>
              <option value="720">30d</option>
            </select>
          </Field>
          <Field label="Label (optional)">
            <input
              type="text"
              maxLength={80}
              value={label}
              onChange={(event) => setLabel(event.target.value)}
              placeholder="e.g. Design review"
            />
          </Field>
        </div>

        <div className="share-create-row">
          <Button variant="primary" type="submit" disabled={creating}>
            {creating ? <Spinner label="Creating share link" /> : <Link2 size={15} aria-hidden="true" />}
            Create link
          </Button>
        </div>
      </form>

      {error ? <div className="inline-error" role="alert">{error}</div> : null}

      {createdUrl ? (
        <div className="share-created-box" role="status" data-testid="share-created-url">
          <div className="share-created-meta">
            <strong>{createdKind === 'agent' ? 'New agent pull link (shown once)' : 'New share link (shown once)'}</strong>
            <code>{createdUrl}</code>
            {createdKind === 'agent' ? (
              <span className="share-created-hint">
                Give this URL to a colleague's agent; fetching it returns download links for files, a zip archive and exports.
              </span>
            ) : null}
          </div>
          <Button variant="secondary" size="sm" onClick={() => void handleCopy()}>
            {copied ? <Check size={14} aria-hidden="true" /> : <Copy size={14} aria-hidden="true" />}
            {copied ? 'Copied' : 'Copy'}
          </Button>
        </div>
      ) : null}

      <div className="share-list-section">
        <h3>Existing links</h3>
        {loading ? (
          <div className="share-list-empty">
            <Spinner label="Loading share links" />
            <span>Loading links…</span>
          </div>
        ) : shares.length === 0 ? (
          <p className="share-list-empty">No share links yet.</p>
        ) : (
          <ul className="share-list">
            {shares.map((share) => {
              const status = shareStatus(share);
              return (
                <li key={share.id} className="share-row">
                  <div className="share-row-info">
                    <div className="share-row-title">
                      <strong>{share.label || 'Untitled link'}</strong>
                      <code>…{share.tokenHint}</code>
                      <Badge tone="neutral">{share.kind === 'agent' ? 'Agent' : 'View'}</Badge>
                      <Badge tone={status.tone}>{status.label}</Badge>
                    </div>
                    <div className="share-row-meta">
                      <span>Created {formatRelativeDate(share.createdAt)}</span>
                      <span>·</span>
                      <span>{formatExpiry(share.expiresAt)}</span>
                    </div>
                  </div>
                  <Button
                    variant="ghost"
                    size="sm"
                    disabled={!share.active || revokingId === share.id}
                    onClick={() => void handleRevoke(share.id)}
                  >
                    {revokingId === share.id ? <Spinner label="Revoking link" /> : <Trash2 size={14} aria-hidden="true" />}
                    Revoke
                  </Button>
                </li>
              );
            })}
          </ul>
        )}
      </div>

      <div className="modal-actions">
        <Button variant="ghost" type="button" onClick={onClose}>Close</Button>
      </div>
    </Modal>
  );
}
