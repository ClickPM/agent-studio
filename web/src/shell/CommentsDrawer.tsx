import { useMemo, useState, type FormEvent } from 'react';
import { Check, Copy, MessageSquare, Send } from 'lucide-react';
import { useStudioStore } from '../store/studioStore';
import type { CommentRecord } from '../editors/types';
import { copyTextToClipboard, formatCommentsForAgent } from './comments';
import { Button, Drawer, IconButton, Segmented, cx, formatRelativeDate } from './ui';

type CommentFilter = 'open' | 'resolved' | 'all';

export function CommentsDrawer({ selectedCommentId, onClose }: { selectedCommentId: string | null; onClose: () => void }) {
  const store = useStudioStore();
  const [filter, setFilter] = useState<CommentFilter>('open');
  const [replyingId, setReplyingId] = useState<string | null>(null);
  const [body, setBody] = useState('');
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [handoffStatus, setHandoffStatus] = useState<string | null>(null);
  const [replyDrafts, setReplyDrafts] = useState<Record<string, string>>({});

  const roots = useMemo(() => {
    return store.comments
      .filter((comment) => !comment.parentId)
      .filter((comment) => filter === 'all' || comment.status === filter)
      .slice()
      .sort((a, b) => a.createdAt.localeCompare(b.createdAt));
  }, [store.comments, filter]);
  const prompt = store.activeArtifact ? formatCommentsForAgent(store.activeArtifact, store.comments) : '';
  const openCount = store.comments.filter((comment) => comment.status === 'open').length;
  const resolvedCount = store.comments.filter((comment) => !comment.parentId && comment.status === 'resolved').length;

  const submitComment = async (event: FormEvent) => {
    event.preventDefault();
    if (!body.trim()) return;
    setBusy(true);
    setError(null);
    try {
      await store.addComment(body.trim());
      setBody('');
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : String(cause));
    } finally {
      setBusy(false);
    }
  };

  const submitReply = async (event: FormEvent, commentId: string) => {
    event.preventDefault();
    const text = replyDrafts[commentId]?.trim();
    if (!text) return;
    setBusy(true);
    setError(null);
    try {
      await store.replyToComment(commentId, text);
      setReplyDrafts((drafts) => ({ ...drafts, [commentId]: '' }));
      setReplyingId(null);
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : String(cause));
    } finally {
      setBusy(false);
    }
  };

  const copyPrompt = async () => {
    try {
      await copyTextToClipboard(prompt);
      setHandoffStatus('已复制给 Agent 的评审提示。');
    } catch (cause) {
      setHandoffStatus(cause instanceof Error ? cause.message : String(cause));
    }
  };

  const sendPrompt = async () => {
    if (navigator.share) {
      try {
        await navigator.share({ title: `评审：${store.activeArtifact?.title ?? '产物'}`, text: prompt });
        setHandoffStatus('已发送到所选的 Agent 或应用。');
        return;
      } catch (cause) {
        if (cause instanceof DOMException && cause.name === 'AbortError') return;
      }
    }
    await copyPrompt();
    setHandoffStatus('当前环境不支持系统分享，已改为复制评审提示。');
  };

  const renderComment = (comment: CommentRecord, nested = false) => {
    const anchor = comment.anchor;
    const anchorParts: string[] = [];
    if (anchor?.artboard) anchorParts.push(anchor.artboard);
    if (anchor?.cellRef) anchorParts.push(anchor.cellRef);
    if (typeof anchor?.timeSec === 'number') anchorParts.push(`${anchor.timeSec.toFixed(2)}s`);
    if (typeof anchor?.x === 'number' && typeof anchor?.y === 'number') anchorParts.push(`${Math.round(anchor.x)}, ${Math.round(anchor.y)}`);
    return (
      <article key={comment.id} className={cx('comment-card', selectedCommentId === comment.id && 'is-selected', comment.status === 'resolved' && 'is-resolved', nested && 'is-reply')}>
        <header>
          <div className="comment-avatar" aria-hidden="true">{comment.author.slice(0, 1).toUpperCase()}</div>
          <strong>{comment.author}</strong>
          <time dateTime={comment.createdAt} title={new Date(comment.createdAt).toLocaleString()}>{formatRelativeDate(comment.createdAt)}</time>
          {anchorParts.length ? <span className="comment-anchor-pill">{anchorParts.join(' · ')}</span> : null}
        </header>
        <p className="comment-body">{comment.body}</p>
        {anchor?.selector || anchor?.summary ? (
          <div className="comment-anchor">
            {anchor.selector ? <code>{anchor.selector}</code> : null}
            {anchor.summary ? <span>{anchor.summary}</span> : null}
          </div>
        ) : null}
        {!nested ? (
          <div className="comment-actions">
            {comment.status === 'open' ? (
              <Button variant="secondary" size="sm" onClick={() => void store.resolveComment(comment.id).catch((cause) => setError(String(cause)))}>
                <Check size={13} aria-hidden="true" /> 标记已解决
              </Button>
            ) : (
              <span className="comment-resolved-label">已解决</span>
            )}
            <Button variant="ghost" size="sm" onClick={() => setReplyingId(replyingId === comment.id ? null : comment.id)}>回复</Button>
          </div>
        ) : null}
        {!nested && replyingId === comment.id ? (
          <form className="comment-reply" onSubmit={(event) => void submitReply(event, comment.id)}>
            <input
              autoFocus
              value={replyDrafts[comment.id] ?? ''}
              onChange={(event) => setReplyDrafts((drafts) => ({ ...drafts, [comment.id]: event.target.value }))}
              placeholder="回复…"
              aria-label={`回复 ${comment.author}`}
            />
            <IconButton label="发送回复" type="submit" disabled={busy || !replyDrafts[comment.id]?.trim()}><Send size={14} aria-hidden="true" /></IconButton>
          </form>
        ) : null}
      </article>
    );
  };

  return (
    <Drawer
      title="评论"
      subtitle={`本产物有 ${openCount} 条待处理`}
      onClose={onClose}
      className="comments-drawer"
      footer={(
        <div className="agent-handoff">
          <p>待处理评论会连同坐标、选择器和时间轴位置一起交给 Agent。</p>
          <div className="agent-handoff-actions">
            <Button variant="primary" onClick={() => void copyPrompt()} disabled={!openCount}><Copy size={15} aria-hidden="true" /> 复制给 Agent</Button>
            <Button variant="secondary" onClick={() => void sendPrompt()} disabled={!openCount}><Send size={15} aria-hidden="true" /> 发送给 Agent</Button>
          </div>
        </div>
      )}
    >
      <Segmented
        label="评论状态筛选"
        value={filter}
        onChange={setFilter}
        options={[
          { value: 'open', label: <>待处理 <span className="tab-count">{openCount}</span></> },
          { value: 'resolved', label: <>已解决 <span className="tab-count">{resolvedCount}</span></> },
          { value: 'all', label: '全部' },
        ]}
      />

      <form className="comment-compose" onSubmit={submitComment}>
        <textarea value={body} onChange={(event) => setBody(event.target.value)} placeholder="写一条清晰、可执行的评审意见…" aria-label="新评论" rows={3} />
        <Button variant="primary" size="sm" type="submit" disabled={busy || !body.trim()}>添加评论</Button>
      </form>
      {error ? <div className="inline-error" role="alert">{error}</div> : null}
      {handoffStatus ? <div className="inline-success" role="status">{handoffStatus}</div> : null}

      <div className="comment-list">
        {roots.length ? roots.map((comment) => (
          <div key={comment.id} className="comment-thread">
            {renderComment(comment)}
            {store.comments.filter((reply) => reply.parentId === comment.id).map((reply) => renderComment(reply, true))}
          </div>
        )) : (
          <div className="drawer-empty">
            <MessageSquare size={24} aria-hidden="true" />
            <h3>{filter === 'open' ? '没有待处理的评论' : filter === 'resolved' ? '没有已解决的评论' : '还没有评论'}</h3>
            <p>{filter === 'open' ? '用画布上的评论工具，把意见直接钉在作品上。' : '已解决的讨论会保留，方便回看。'}</p>
          </div>
        )}
      </div>

      <details className="agent-prompt-preview">
        <summary>预览交给 Agent 的内容</summary>
        <textarea value={prompt} readOnly aria-label="交给 Agent 的评审提示" rows={10} />
      </details>
    </Drawer>
  );
}
