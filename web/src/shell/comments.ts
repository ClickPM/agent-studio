import type { ArtifactRecord, CommentAnchor, CommentRecord } from '../editors/types';

function formatAnchor(anchor: CommentAnchor | undefined): string {
  if (!anchor) return 'unanchored';
  const parts: string[] = [];
  if (anchor.artboard) parts.push(`artboard \`${anchor.artboard}\``);
  if (anchor.selector) parts.push(`selector \`${anchor.selector}\``);
  if (anchor.tabId) parts.push(`tab \`${anchor.tabId}\``);
  if (anchor.cellRef) parts.push(`cell \`${anchor.cellRef}\``);
  if (anchor.summary) parts.push(anchor.summary);
  const coordinates = [anchor.x, anchor.y, anchor.width, anchor.height];
  if (coordinates.some((value) => typeof value === 'number')) {
    parts.push(`box [${coordinates.map((value) => (typeof value === 'number' ? Math.round(value * 100) / 100 : '—')).join(', ')}]`);
  }
  if (typeof anchor.timeSec === 'number') parts.push(`time ${anchor.timeSec.toFixed(2)}s`);
  return parts.length ? parts.join(' · ') : 'unanchored';
}

export function formatCommentsForAgent(artifact: ArtifactRecord, comments: CommentRecord[]): string {
  const open = comments
    .filter((comment) => comment.status === 'open')
    .slice()
    .sort((a, b) => a.createdAt.localeCompare(b.createdAt));
  const openIds = new Set(open.map((comment) => comment.id));
  const roots = open.filter((comment) => !comment.parentId || !openIds.has(comment.parentId));
  const lines = [
    `# Review request: ${artifact.title}`,
    '',
    `Artifact: \`${artifact.id}\` (${artifact.type})`,
    `Open comments: ${open.length}`,
    '',
    'Please address the following review comments. Preserve unrelated source bytes and report the files you changed.',
    '',
  ];

  if (!roots.length) lines.push('No open comments.');
  for (const comment of roots) {
    lines.push(`## ${comment.body}`, '', `- Author: ${comment.author}`, `- Anchor: ${formatAnchor(comment.anchor)}`, `- Comment ID: \`${comment.id}\``, '');
    const replies = open.filter((reply) => reply.parentId === comment.id);
    for (const reply of replies) {
      lines.push(`  - Reply by ${reply.author}: ${reply.body}`, `    Anchor: ${formatAnchor(reply.anchor)}`, '');
    }
  }

  lines.push('## Structured context', '', '```json', JSON.stringify({
    artifactId: artifact.id,
    artifactType: artifact.type,
    title: artifact.title,
    comments: open.map((comment) => ({
      id: comment.id,
      parentId: comment.parentId,
      author: comment.author,
      body: comment.body,
      anchor: comment.anchor,
    })),
  }, null, 2), '```', '');
  return lines.join('\n');
}

export async function copyTextToClipboard(text: string): Promise<void> {
  if (navigator.clipboard?.writeText) {
    await navigator.clipboard.writeText(text);
    return;
  }
  const textarea = document.createElement('textarea');
  textarea.value = text;
  textarea.style.position = 'fixed';
  textarea.style.opacity = '0';
  document.body.appendChild(textarea);
  textarea.select();
  const copied = document.execCommand('copy');
  textarea.remove();
  if (!copied) throw new Error('Clipboard access is unavailable');
}
