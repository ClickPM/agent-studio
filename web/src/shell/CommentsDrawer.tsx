import { useMemo, useState, type FormEvent } from 'react';
import { Check, Copy, MessageSquare, Send } from 'lucide-react';
import { useStudioStore } from '../store/studioStore';
import type { CommentRecord } from '../editors/types';
import { copyTextToClipboard, formatCommentsForAgent } from './comments';
import { Badge, Button, Drawer, IconButton, cx } from './ui';

export function CommentsDrawer({ selectedCommentId, onClose }: { selectedCommentId: string | null; onClose: () => void }) {
  const store = useStudioStore();
  const [filter, setFilter] = useState<'open' | 'resolved' | 'all'>('open');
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
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : String(cause));
    } finally {
      setBusy(false);
    }
  };

  const copyPrompt = async () => {
    try {
      await copyTextToClipboard(prompt);
      setHandoffStatus('Agent prompt copied to clipboard.');
    } catch (cause) {
      setHandoffStatus(cause instanceof Error ? cause.message : String(cause));
    }
  };

  const sendPrompt = async () => {
    if (navigator.share) {
      try {
        await navigator.share({ title: `Review: ${store.activeArtifact?.title ?? 'artifact'}`, text: prompt });
        setHandoffStatus('Shared with the selected agent or app.');
        return;
      } catch (cause) {
        if (cause instanceof DOMException && cause.name === 'AbortError') return;
      }
    }
    await copyPrompt();
    setHandoffStatus('Sharing is unavailable here. The agent prompt was copied instead.');
  };

  const renderComment = (comment: CommentRecord, nested = false) => {
    const anchor = comment.anchor;
    return (
      <article key={comment.id} className={cx('comment-card', selectedCommentId === comment.id && 'is-selected', comment.status === 'resolved' && 'is-resolved', nested && 'is-reply')}>
        <header>
          <div className="comment-avatar" aria-hidden="true">{comment.author.slice(0, 1).toUpperCase()}</div>
          <div>
            <strong>{comment.author}</strong>
            <time dateTime={comment.createdAt}>{new Date(comment.createdAt).toLocaleString()}</time>
          </div>
          <Badge tone={comment.status === 'open' ? 'accent' : 'success'}>{comment.status}</Badge>
        </header>
        <p className="comment-body">{comment.body}</p>
        {anchor ? (
          <div className="comment-anchor">
            {anchor.artboard ? <span>{anchor.artboard}</span> : null}
            {anchor.selector ? <code>{anchor.selector}</code> : null}
            {anchor.cellRef ? <code>{anchor.cellRef}</code> : null}
            {typeof anchor.timeSec === 'number' ? <span>{anchor.timeSec.toFixed(2)}s</span> : null}
            {typeof anchor.x === 'number' && typeof anchor.y === 'number' ? <code>{Math.round(anchor.x)}, {Math.round(anchor.y)}</code> : null}
            {anchor.summary ? <span>{anchor.summary}</span> : null}
          </div>
        ) : null}
        {comment.status === 'open' ? (
          <div className="comment-actions">
            <Button variant="ghost" size="sm" onClick={() => void store.resolveComment(comment.id).catch((cause) => setError(String(cause)))}><Check size={13} aria-hidden="true" /> Resolve</Button>
          </div>
        ) : null}
        {!nested ? (
          <form className="comment-reply" onSubmit={(event) => void submitReply(event, comment.id)}>
            <input value={replyDrafts[comment.id] ?? ''} onChange={(event) => setReplyDrafts((drafts) => ({ ...drafts, [comment.id]: event.target.value }))} placeholder="Reply…" aria-label={`Reply to ${comment.author}`} />
            <IconButton label="Send reply" type="submit" disabled={busy || !replyDrafts[comment.id]?.trim()}><Send size={14} aria-hidden="true" /></IconButton>
          </form>
        ) : null}
      </article>
    );
  };

  return (
    <Drawer
      title="Comments"
      subtitle={`${openCount} open across this artifact`}
      onClose={onClose}
      className="comments-drawer"
      footer={(
        <div className="agent-handoff-actions">
          <Button variant="primary" onClick={() => void copyPrompt()} disabled={!openCount}><Copy size={15} aria-hidden="true" /> Copy for Agent</Button>
          <Button variant="secondary" onClick={() => void sendPrompt()} disabled={!openCount}><Send size={15} aria-hidden="true" /> Send to Agent</Button>
        </div>
      )}
    >
      <div className="segmented-control" aria-label="Comment status filter">
        {(['open', 'resolved', 'all'] as const).map((value) => (
          <button key={value} type="button" aria-pressed={filter === value} className={cx(filter === value && 'is-active')} onClick={() => setFilter(value)}>{value}</button>
        ))}
      </div>

      <form className="comment-compose" onSubmit={submitComment}>
        <MessageSquare size={16} aria-hidden="true" />
        <textarea value={body} onChange={(event) => setBody(event.target.value)} placeholder="Leave a clear, actionable review comment…" aria-label="New comment" rows={3} />
        <Button variant="primary" size="sm" type="submit" disabled={busy || !body.trim()}>Add comment</Button>
      </form>
      {error ? <div className="inline-error" role="alert">{error}</div> : null}

      <details className="agent-prompt-preview">
        <summary>Agent handoff preview</summary>
        <p>Open comments are formatted with spatial coordinates, selectors, timeline positions, and cell references.</p>
        <textarea value={prompt} readOnly aria-label="Agent handoff prompt" rows={10} />
      </details>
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
            <h3>No {filter === 'all' ? '' : filter} comments</h3>
            <p>{filter === 'open' ? 'The canvas comment tool pins feedback directly to the work.' : 'Resolved threads stay available for context.'}</p>
          </div>
        )}
      </div>
    </Drawer>
  );
}
