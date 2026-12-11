import { useCallback, useEffect, useState } from 'react';
import { Check, Copy, ExternalLink, QrCode, RefreshCw, Smartphone } from 'lucide-react';
import { studioClient, type ShareRecord } from '../api/client';
import type { ArtifactRecord } from '../editors/types';
import { buildArtifactPlayUrl } from '../router';
import { QrCodeSvg } from './QrCodeSvg';
import {
  copyTextToClipboard,
  pruneAndFindActiveViewShareUrl,
  rememberViewShareUrl,
  toSharePlayUrl,
} from './shareTokenCache';
import { Button, Modal, Spinner } from './ui';

export function PlayPreviewModal({
  artifact,
  version,
  onClose,
}: {
  artifact: ArtifactRecord;
  version?: number | null;
  onClose: () => void;
}) {
  const [loading, setLoading] = useState(true);
  const [creating, setCreating] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [sharePlayUrl, setSharePlayUrl] = useState<string | null>(null);
  const [activeShare, setActiveShare] = useState<ShareRecord | null>(null);
  const [existingUncachedHint, setExistingUncachedHint] = useState<string | null>(null);
  const [copied, setCopied] = useState(false);

  const localPlayUrl = buildArtifactPlayUrl(artifact.id, { v: version ?? undefined });

  const loadShares = useCallback(async () => {
    setLoading(true);
    setError(null);
    setExistingUncachedHint(null);
    try {
      const res = await studioClient.listShares(artifact.id);
      const shares = res.shares ?? [];
      const cached = pruneAndFindActiveViewShareUrl(artifact.id, shares);
      if (cached) {
        setActiveShare(cached.share);
        setSharePlayUrl(toSharePlayUrl(cached.url));
      } else {
        setActiveShare(null);
        setSharePlayUrl(null);
        const uncachedView = shares.find((s) => s.kind === 'view' && s.active);
        if (uncachedView) {
          setExistingUncachedHint(uncachedView.tokenHint);
        }
      }
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : String(cause));
    } finally {
      setLoading(false);
    }
  }, [artifact.id]);

  useEffect(() => {
    void loadShares();
  }, [loadShares]);

  const handleCreateShare = async () => {
    setCreating(true);
    setError(null);
    setCopied(false);
    try {
      const res = await studioClient.createShare(artifact.id, {
        kind: 'view',
        label: '手机预览',
      });
      rememberViewShareUrl(res.share.id, artifact.id, res.url);
      setActiveShare(res.share);
      setSharePlayUrl(toSharePlayUrl(res.url));
      setExistingUncachedHint(null);
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : String(cause));
    } finally {
      setCreating(false);
    }
  };

  const handleCopy = async () => {
    if (!sharePlayUrl) return;
    try {
      await copyTextToClipboard(sharePlayUrl);
      setCopied(true);
    } catch {
      setError('无法自动复制，请手动选中链接复制。');
    }
  };

  return (
    <Modal
      title="手机预览"
      description={artifact.title}
      onClose={onClose}
      className="play-preview-modal"
    >
      <div className="play-preview-body">
        <section className="play-preview-card">
          <div className="play-preview-card-head">
            <div className="play-preview-card-title">
              <Smartphone size={15} aria-hidden="true" />
              <strong>本机快速预览</strong>
            </div>
            <a
              href={localPlayUrl}
              target="_blank"
              rel="noopener noreferrer"
              data-testid="play-open-local"
              className="ui-button ui-button-secondary ui-button-sm play-link-btn"
            >
              <ExternalLink size={14} aria-hidden="true" />
              新标签打开
            </a>
          </div>
          <code className="play-url-code">{localPlayUrl}</code>
        </section>

        <section className="play-preview-card">
          <div className="play-preview-card-head">
            <div className="play-preview-card-title">
              <QrCode size={15} aria-hidden="true" />
              <strong>真机 / 模拟器扫码</strong>
            </div>
            {sharePlayUrl ? (
              <Button
                variant="ghost"
                size="sm"
                onClick={() => void handleCreateShare()}
                disabled={creating}
                aria-label="重新生成扫码链接"
              >
                {creating ? <Spinner label="正在生成" /> : <RefreshCw size={13} aria-hidden="true" />}
                刷新
              </Button>
            ) : null}
          </div>

          {error ? (
            <div className="inline-error" role="alert">
              {error}
            </div>
          ) : null}

          {loading ? (
            <div className="play-qr-loading">
              <Spinner label="正在检查分享链接" />
              <span>正在检查可用链接…</span>
            </div>
          ) : sharePlayUrl ? (
            <div className="play-qr-ready" data-testid="play-qr-ready">
              <div className="play-qr-box">
                <QrCodeSvg value={sharePlayUrl} size={176} label="手机预览二维码" />
              </div>
              <div className="play-qr-url-row">
                <code className="play-url-code" data-testid="play-share-url">
                  {sharePlayUrl}
                </code>
                <Button
                  variant="primary"
                  size="sm"
                  data-testid="play-copy-share-url"
                  onClick={() => void handleCopy()}
                >
                  {copied ? <Check size={14} aria-hidden="true" /> : <Copy size={14} aria-hidden="true" />}
                  {copied ? '已复制' : '复制链接'}
                </Button>
              </div>
              {activeShare ? (
                <div className="play-qr-meta">
                  <span>复用查看链接 …{activeShare.tokenHint}</span>
                </div>
              ) : null}
            </div>
          ) : (
            <div className="play-qr-empty" data-testid="play-qr-empty">
              {existingUncachedHint ? (
                <p className="play-qr-note">
                  已有查看链接（…{existingUncachedHint}），本浏览器未缓存其完整密钥，可一键生成新的免登录扫码链接。
                </p>
              ) : (
                <p className="play-qr-note">生成免登录只读预览链接，手机扫码或模拟器直开。</p>
              )}
              <Button
                variant="primary"
                size="sm"
                data-testid="play-create-share"
                disabled={creating}
                onClick={() => void handleCreateShare()}
              >
                {creating ? <Spinner label="正在生成预览链接" /> : <QrCode size={14} aria-hidden="true" />}
                生成扫码预览链接
              </Button>
            </div>
          )}
        </section>
      </div>
    </Modal>
  );
}
