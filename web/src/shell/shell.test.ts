import { beforeEach, describe, expect, it } from 'vitest';
import { buildContentFileUrl, updateContentBaseVersion } from '../api/client';
import { ARTIFACT_IFRAME_SANDBOX, type ArtifactRecord, type CommentRecord } from '../editors/types';
import { contrastRatio, evaluateContrast, parseColor } from './contrast';
import { formatCommentsForAgent } from './comments';
import { useStudioStore } from '../store/studioStore';

const artifact: ArtifactRecord = {
  id: 'design-1',
  type: 'design',
  title: 'Checkout concept',
  rootDir: '/tmp/checkout',
  createdAt: '2026-01-01T00:00:00Z',
  updatedAt: '2026-01-01T00:00:00Z',
};

const comment: CommentRecord = {
  id: 'comment-1',
  artifactId: artifact.id,
  author: 'Maya',
  body: 'Increase the primary button contrast.',
  status: 'open',
  anchor: { artboard: 'home', selector: '.hero > button', x: 120.5, y: 240, width: 180, height: 44 },
  createdAt: '2026-01-01T00:01:00Z',
  updatedAt: '2026-01-01T00:01:00Z',
};

describe('WCAG contrast helpers', () => {
  it('parses hex and rgb colors', () => {
    expect(parseColor('#fff')).toEqual({ r: 255, g: 255, b: 255 });
    expect(parseColor('rgb(0, 128, 0)')).toEqual({ r: 0, g: 128, b: 0 });
    expect(parseColor('not-a-color')).toBeNull();
  });

  it('computes the WCAG 2.1 contrast ratio', () => {
    expect(contrastRatio('#000000', '#ffffff')).toBeCloseTo(21, 5);
    expect(contrastRatio('#777777', '#ffffff')).toBeCloseTo(4.48, 2);
    expect(contrastRatio('#123456', '#123456')).toBe(1);
  });

  it('evaluates AA and AAA thresholds for normal and large text', () => {
    const normal = evaluateContrast('#000000', '#ffffff');
    expect(normal).toMatchObject({ aa: true, aaa: true, aaLarge: true, aaaLarge: true });
    const failing = evaluateContrast('#aaaaaa', '#ffffff');
    expect(failing).toMatchObject({ aa: false, aaa: false, aaLarge: false, aaaLarge: false });
  });
});

describe('comment-to-agent formatter', () => {
  it('includes only open comments and structured spatial anchors', () => {
    const resolved: CommentRecord = { ...comment, id: 'resolved', body: 'Already done', status: 'resolved' };
    const reply: CommentRecord = { ...comment, id: 'reply', parentId: comment.id, body: 'Use the semantic primary token.' };
    const prompt = formatCommentsForAgent(artifact, [comment, resolved, reply]);
    expect(prompt).toContain('# Review request: Checkout concept');
    expect(prompt).toContain('Increase the primary button contrast.');
    expect(prompt).toContain('artboard `home`');
    expect(prompt).toContain('selector `.hero > button`');
    expect(prompt).toContain('box [120.5, 240, 180, 44]');
    expect(prompt).toContain('Use the semantic primary token.');
    expect(prompt).not.toContain('Already done');
    expect(prompt).toContain('"artifactId": "design-1"');
  });

  it('formats timeline, tab, and cell anchors', () => {
    const timed = formatCommentsForAgent(artifact, [{
      ...comment,
      anchor: { timeSec: 12.5, tabId: 'overview', cellRef: 'D4', summary: 'Dashboard annotation' },
    }]);
    expect(timed).toContain('tab `overview`');
    expect(timed).toContain('cell `D4`');
    expect(timed).toContain('time 12.50s');
    expect(timed).toContain('Dashboard annotation');
  });
});

describe('studio store transitions', () => {
  beforeEach(() => {
    useStudioStore.setState({
      artifacts: [],
      activeArtifactId: null,
      activeArtifact: null,
      comments: [],
      diagnostics: [],
      revision: 0,
      commentsOpen: false,
      checkOpen: false,
      exportOpen: false,
      wsConnected: false,
      error: null,
    });
  });

  it('opens and closes drawers independently', () => {
    useStudioStore.getState().setDrawer('comments', true);
    useStudioStore.getState().setDrawer('export', true);
    expect(useStudioStore.getState()).toMatchObject({ commentsOpen: true, exportOpen: true, checkOpen: false });
    useStudioStore.getState().setDrawer('comments', false);
    expect(useStudioStore.getState()).toMatchObject({ commentsOpen: false, exportOpen: true });
  });

  it('applies artifact WebSocket events and revision updates', () => {
    useStudioStore.setState({ activeArtifactId: artifact.id, activeArtifact: artifact, revision: 2 });
    useStudioStore.getState().applySocketEvent({ type: 'artifact.updated', artifactId: artifact.id, payload: { artifact: { ...artifact, title: 'Updated' } }, timestamp: 1 });
    expect(useStudioStore.getState().artifacts[0].title).toBe('Updated');
    expect(useStudioStore.getState().activeArtifact?.title).toBe('Updated');
    expect(useStudioStore.getState().revision).toBe(3);
    useStudioStore.getState().applySocketEvent({ type: 'files.changed', artifactId: artifact.id, timestamp: 2 });
    expect(useStudioStore.getState().revision).toBe(4);
  });

  it('removes deleted artifacts and clears the active selection', () => {
    useStudioStore.setState({ artifacts: [artifact], activeArtifactId: artifact.id, activeArtifact: artifact, comments: [comment] });
    useStudioStore.getState().applySocketEvent({ type: 'artifact.deleted', artifactId: artifact.id, timestamp: 1 });
    expect(useStudioStore.getState().artifacts).toEqual([]);
    expect(useStudioStore.getState().activeArtifact).toBeNull();
    expect(useStudioStore.getState().comments).toEqual([]);
  });

  it('switches theme and persists the document theme', () => {
    useStudioStore.getState().setTheme('light');
    expect(useStudioStore.getState().theme).toBe('light');
    expect(document.documentElement.classList.contains('theme-light')).toBe(true);
    useStudioStore.getState().toggleTheme();
    expect(useStudioStore.getState().theme).toBe('dark');
  });

  it('builds isolated content URLs and advances version URLs on version.created', () => {
    expect(ARTIFACT_IFRAME_SANDBOX).not.toContain('allow-same-origin');
    expect(ARTIFACT_IFRAME_SANDBOX).toContain('allow-scripts');

    const base = 'http://localhost:4810/c/1900000000.abcdef0123456789abcdef0123456789/design-1/v1/';
    expect(buildContentFileUrl(base, 'project/home.dc.html')).toBe(`${base}project/home.dc.html`);
    expect(buildContentFileUrl(base, 'project/home.dc.html', { bridge: true })).toBe(`${base}project/home.dc.html?studio_bridge=1`);
    expect(buildContentFileUrl('', 'index.html')).toBe('');
    expect(updateContentBaseVersion(base, 4)).toBe('http://localhost:4810/c/1900000000.abcdef0123456789abcdef0123456789/design-1/v4/');

    useStudioStore.setState({
      activeArtifactId: artifact.id,
      activeArtifact: { ...artifact, currentVersion: 1 },
      contentBaseUrl: base,
      contentVersion: 1,
      contentExpiresAt: Date.now() + 10 * 60 * 60 * 1000,
      revision: 0,
    });
    useStudioStore.getState().applySocketEvent({
      type: 'version.created',
      artifactId: artifact.id,
      payload: {
        artifact: { ...artifact, currentVersion: 2 },
        version: { number: 2 },
      },
      timestamp: 10,
    });
    expect(useStudioStore.getState().contentBaseUrl).toContain('/design-1/v2/');
    expect(useStudioStore.getState().contentVersion).toBe(2);
    expect(useStudioStore.getState().revision).toBe(1);
  });
});
