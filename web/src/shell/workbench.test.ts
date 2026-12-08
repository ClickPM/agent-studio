import { beforeEach, describe, expect, it, vi } from 'vitest';
import { buildHelloMessage, buildStateMessage, studioClient } from '../api/client';
import type { ArtifactRecord, ProjectRecord, VersionMetaRecord } from '../editors/types';
import {
  buildArtifactUrl,
  buildLoginUrl,
  buildProjectUrl,
  defaultArtifactViewPath,
  parseRoute,
  sanitizeNextPath,
} from '../router';
import { setSocketNavigateHandler, useStudioStore } from '../store/studioStore';
import {
  buildInitialVersionFiles,
  computeLineDiff,
  flattenDiffFiles,
  groupVersions,
} from './historyUtils';
import { formatVersionBadgeText } from './WorkspaceTopBar';

function makeVersion(
  number: number,
  tokenName: string,
  agentLabel: string,
  createdAt: string,
  kind = 'publish',
): VersionMetaRecord {
  return {
    number,
    kind,
    message: `v${number} msg`,
    actor: 'agent',
    tokenName,
    agentLabel,
    createdAt,
    fileCount: 1,
    totalBytes: 100,
    changes: { added: [], modified: ['index.html'], deleted: [] },
  };
}

describe('workbench router and query-param state machine', () => {
  it('parses home, project, login, and artifact routes', () => {
    expect(parseRoute('/', '')).toEqual({ kind: 'home' });
    expect(parseRoute('/p/brand', '')).toEqual({ kind: 'project', slug: 'brand' });
    expect(parseRoute('/s/abc123_XYZ-9', '')).toEqual({ kind: 'shared', token: 'abc123_XYZ-9' });
    expect(parseRoute('/s/abc123/', '')).toEqual({ kind: 'shared', token: 'abc123' });
    expect(parseRoute('/login', '?next=%2Fa%2Fabc%3Fpanel%3Dhistory')).toEqual({
      kind: 'login',
      next: '/a/abc?panel=history',
    });
    expect(parseRoute('/a/page-1', '')).toEqual({
      kind: 'artifact',
      id: 'page-1',
      panel: null,
      historyVersion: null,
      compareFrom: null,
      compareTo: null,
      canvasVersion: null,
    });
  });

  it('distinguishes read-only canvas ?v=N from history drawer ?panel=history&v=N', () => {
    expect(parseRoute('/a/page-1', '?v=2')).toEqual({
      kind: 'artifact',
      id: 'page-1',
      panel: null,
      historyVersion: null,
      compareFrom: null,
      compareTo: null,
      canvasVersion: 2,
    });
    expect(parseRoute('/a/page-1', '?panel=history&v=2')).toEqual({
      kind: 'artifact',
      id: 'page-1',
      panel: 'history',
      historyVersion: 2,
      compareFrom: null,
      compareTo: null,
      canvasVersion: null,
    });
  });

  it('normalizes from/to order and enforces mutual exclusivity with v', () => {
    expect(parseRoute('/a/page-1', '?panel=history&from=4&to=1&v=2')).toEqual({
      kind: 'artifact',
      id: 'page-1',
      panel: 'history',
      historyVersion: null,
      compareFrom: 1,
      compareTo: 4,
      canvasVersion: null,
    });

    expect(buildArtifactUrl('page-1', { panel: 'history', v: 2 })).toBe('/a/page-1?panel=history&v=2');
    expect(buildArtifactUrl('page-1', { panel: 'history', from: 3, to: 1, v: 2 })).toBe(
      '/a/page-1?panel=history&from=1&to=3',
    );
    expect(buildArtifactUrl('page-1', { v: 1 })).toBe('/a/page-1?v=1');
    expect(buildArtifactUrl('page-1')).toBe('/a/page-1');
    expect(buildProjectUrl('field-notes')).toBe('/p/field-notes');
  });

  it('sanitizes next paths against open redirects', () => {
    expect(sanitizeNextPath('//evil.test/steal')).toBe('/');
    expect(sanitizeNextPath('/\\evil.test')).toBe('/');
    expect(sanitizeNextPath('https://evil.test')).toBe('/');
    expect(sanitizeNextPath('/login?next=/a/1')).toBe('/');
    expect(sanitizeNextPath('/a/abc?panel=history&v=2')).toBe('/a/abc?panel=history&v=2');
    expect(buildLoginUrl('/a/abc?v=1')).toBe('/login?next=%2Fa%2Fabc%3Fv%3D1');
    expect(buildLoginUrl('/')).toBe('/login');
  });

  it('resolves default view paths by artifact type', () => {
    expect(defaultArtifactViewPath('page')).toBe('index.html');
    expect(defaultArtifactViewPath('design')).toBe('project/home.dc.html');
    expect(defaultArtifactViewPath('slides')).toBe('project/slides/slide-01.dc.html');
    expect(defaultArtifactViewPath('data')).toBe('project/dashboard.html');
    expect(defaultArtifactViewPath('motion')).toBe('project/scenes/scene-01.html');
  });
});

describe('version grouping', () => {
  it('folds adjacent same-author versions within 5 minutes and keeps others separate', () => {
    const versions = [
      makeVersion(6, 'local', 'pi 1', '2026-06-01T10:12:00Z'),
      makeVersion(5, 'local', 'pi 1', '2026-06-01T10:08:00Z'),
      makeVersion(4, 'local', 'pi 1', '2026-06-01T10:04:00Z'),
      // > 5 minutes earlier by same author -> breaks group
      makeVersion(3, 'local', 'pi 1', '2026-06-01T09:50:00Z'),
      // different agentLabel within 1 minute -> not grouped
      makeVersion(2, 'local', 'codex 7', '2026-06-01T09:49:30Z'),
      // different tokenName within 1 minute -> not grouped
      makeVersion(1, 'mac/agent', 'codex 7', '2026-06-01T09:49:00Z', 'create'),
    ];

    const grouped = groupVersions(versions);
    expect(grouped).toHaveLength(4);
    expect(grouped[0]).toMatchObject({
      kind: 'group',
      newestNumber: 6,
      oldestNumber: 4,
      tokenName: 'local',
      agentLabel: 'pi 1',
    });
    if (grouped[0].kind === 'group') {
      expect(grouped[0].versions.map((v) => v.number)).toEqual([6, 5, 4]);
    }
    expect(grouped[1]).toMatchObject({ kind: 'single', version: { number: 3 } });
    expect(grouped[2]).toMatchObject({ kind: 'single', version: { number: 2 } });
    expect(grouped[3]).toMatchObject({ kind: 'single', version: { number: 1 } });
  });

  it('formats version badge identity text cleanly', () => {
    const v = makeVersion(3, 'local', 'codex 7', new Date().toISOString());
    const text = formatVersionBadgeText(3, v);
    expect(text).toContain('v3');
    expect(text).toContain('local');
    expect(text).toContain('codex 7');
  });
});

describe('diff helpers and line diff rendering', () => {
  it('computes unified line diff with old and new line text and numbers', () => {
    const oldDoc = '<!doctype html>\n<h1>Hello v1</h1>\n<p>same</p>\n';
    const newDoc = '<!doctype html>\n<h1>Hello v3</h1>\n<p>same</p>\n';
    const rows = computeLineDiff(oldDoc, newDoc);

    expect(rows.some((r) => r.kind === 'removed' && r.text.includes('Hello v1') && r.oldLine === 2)).toBe(true);
    expect(rows.some((r) => r.kind === 'added' && r.text.includes('Hello v3') && r.newLine === 2)).toBe(true);
    expect(rows.some((r) => r.kind === 'context' && r.text === '<p>same</p>' && r.oldLine === 3 && r.newLine === 3)).toBe(true);
  });

  it('flattens diff API payloads and initial version files deterministically', () => {
    const flat = flattenDiffFiles({
      from: 1,
      to: 2,
      added: [{ path: 'notes.txt', size: 5, sha256: 'a', contentType: 'text/plain' }],
      deleted: [{ path: 'old.css', size: 10, sha256: 'b', contentType: 'text/css' }],
      modified: [
        {
          path: 'index.html',
          from: { path: 'index.html', size: 12, sha256: 'c', contentType: 'text/html' },
          to: { path: 'index.html', size: 14, sha256: 'd', contentType: 'text/html' },
        },
      ],
    });
    expect(flat.map((f) => `${f.path}:${f.status}`)).toEqual([
      'index.html:modified',
      'notes.txt:added',
      'old.css:deleted',
    ]);

    const v1 = makeVersion(1, 'local', 'codex 7', '2026-06-01T00:00:00Z', 'create');
    v1.changes = { added: ['b.txt', 'a.html'], modified: [], deleted: [] };
    expect(buildInitialVersionFiles(v1)).toEqual([
      { path: 'a.html', status: 'added' },
      { path: 'b.txt', status: 'added' },
    ]);
  });
});

describe('WS protocol messages and live event handling', () => {
  const project: ProjectRecord = {
    id: 'proj-1',
    slug: 'brand',
    name: 'Brand Site',
    description: '',
    designSystemId: null,
    artifactCount: 1,
    createdAt: '2026-06-01T00:00:00Z',
    updatedAt: '2026-06-01T00:00:00Z',
  };
  const art: ArtifactRecord = {
    id: 'art-1',
    projectId: 'proj-1',
    type: 'page',
    title: 'Landing',
    currentVersion: 1,
    createdAt: '2026-06-01T00:00:00Z',
    updatedAt: '2026-06-01T00:00:00Z',
  };

  beforeEach(() => {
    setSocketNavigateHandler(null);
    useStudioStore.setState({
      projects: [project],
      activeProject: project,
      activeProjectSlug: 'brand',
      projectArtifacts: [art],
      artifacts: [art],
      activity: [],
      activeArtifactId: art.id,
      activeArtifact: art,
      activeVersion: makeVersion(1, 'local', 'codex 7', '2026-06-01T00:00:00Z', 'create'),
      activeVersions: [makeVersion(1, 'local', 'codex 7', '2026-06-01T00:00:00Z', 'create')],
      contentBaseUrl: 'http://localhost:4810/c/1900000000.sig/art-1/v1/',
      contentVersion: 1,
      contentExpiresAt: Date.now() + 10 * 60 * 60 * 1000,
      revision: 0,
      followAgent: true,
      currentPath: '/a/art-1',
    });
  });

  it('builds §8 hello and state client protocol payloads', () => {
    expect(buildHelloMessage('wb-1', true, '/p/brand')).toEqual({
      type: 'hello',
      clientId: 'wb-1',
      follow: true,
      path: '/p/brand',
    });
    expect(buildStateMessage(false, '/a/art-1', true, false)).toEqual({
      type: 'state',
      follow: false,
      path: '/a/art-1',
      visible: true,
      focused: false,
    });
  });

  it('handles workbench.navigate in-app, respects followAgent, preserves query on same path, and rejects unsafe URLs', () => {
    const nav = vi.fn();
    setSocketNavigateHandler(nav);

    useStudioStore.getState().applySocketEvent({
      type: 'workbench.navigate',
      payload: { path: '/a/art-2', reason: 'agent_publish' },
      timestamp: Date.now(),
    });
    expect(nav).toHaveBeenCalledWith('/a/art-2');

    // Already on /a/art-1?panel=history -> do not navigate to /a/art-1 (keep query params).
    nav.mockClear();
    useStudioStore.setState({ currentPath: '/a/art-1?panel=history&v=1', followAgent: true });
    useStudioStore.getState().applySocketEvent({
      type: 'workbench.navigate',
      payload: { path: '/a/art-1', reason: 'publish' },
      timestamp: Date.now(),
    });
    expect(nav).not.toHaveBeenCalled();

    // Non-following tab ignores workbench.navigate.
    nav.mockClear();
    useStudioStore.setState({ currentPath: '/', followAgent: false });
    useStudioStore.getState().applySocketEvent({
      type: 'workbench.navigate',
      payload: { path: '/a/art-2', reason: 'publish' },
      timestamp: Date.now(),
    });
    expect(nav).not.toHaveBeenCalled();

    // Unsafe URL is rejected even when following.
    nav.mockClear();
    useStudioStore.setState({ currentPath: '/', followAgent: true });
    useStudioStore.getState().applySocketEvent({
      type: 'workbench.navigate',
      payload: { path: '//evil.test/pwn' },
      timestamp: Date.now(),
    });
    expect(nav).not.toHaveBeenCalled();
  });

  it('handles agent.activity, version.created, artifact.deleted with server deletedAt, and artifact.restored live', () => {
    const v2 = makeVersion(2, 'local', 'pi 1', '2026-06-01T00:01:00Z', 'publish');
    useStudioStore.getState().applySocketEvent({
      type: 'version.created',
      projectId: 'proj-1',
      artifactId: 'art-1',
      payload: { artifact: { ...art, currentVersion: 2 }, version: v2 },
      timestamp: Date.now(),
    });
    expect(useStudioStore.getState().activeVersion?.number).toBe(2);
    expect(useStudioStore.getState().activeVersions.map((v) => v.number)).toEqual([2, 1]);
    expect(useStudioStore.getState().contentBaseUrl).toContain('/art-1/v2/');

    useStudioStore.getState().applySocketEvent({
      type: 'agent.activity',
      projectId: 'proj-1',
      artifactId: 'art-1',
      actor: { actor: 'agent', tokenName: 'local', agentLabel: 'pi 1' },
      payload: { action: 'publish', projectId: 'proj-1', artifactId: 'art-1', artifactTitle: 'Landing', versionNumber: 2 },
      timestamp: Date.now(),
    });
    expect(useStudioStore.getState().activity[0]).toMatchObject({
      artifactId: 'art-1',
      artifactTitle: 'Landing',
      agentLabel: 'pi 1',
      action: 'publish',
      versionNumber: 2,
    });

    const serverDeletedAt = '2026-06-01T00:02:34.567Z';
    useStudioStore.getState().applySocketEvent({
      type: 'artifact.deleted',
      artifactId: 'art-1',
      payload: { id: 'art-1', artifact: { ...art, deletedAt: serverDeletedAt } },
      timestamp: Date.now(),
    });
    expect(useStudioStore.getState().projectArtifacts[0].deletedAt).toBe(serverDeletedAt);

    useStudioStore.getState().applySocketEvent({
      type: 'artifact.restored',
      artifactId: 'art-1',
      payload: { artifact: { ...art, currentVersion: 2 } },
      timestamp: Date.now(),
    });
    expect(useStudioStore.getState().projectArtifacts[0].deletedAt).toBeUndefined();
  });

  it('uses server artifactTitle in refreshActivity and follows nextCursor across artifact pages', async () => {
    const actSpy = vi.spyOn(studioClient, 'listActivity').mockResolvedValueOnce({
      activity: [
        {
          id: 99,
          ts: '2026-06-01T01:00:00Z',
          actor: 'agent',
          tokenName: 'local',
          agentLabel: 'codex 7',
          projectId: 'proj-1',
          artifactId: 'older-art-500',
          artifactTitle: 'Older Archived Page',
          action: 'publish',
          versionNumber: 4,
        },
      ],
    });
    useStudioStore.setState({ artifacts: [], projectArtifacts: [] });
    await useStudioStore.getState().refreshActivity();
    expect(useStudioStore.getState().activity[0].artifactTitle).toBe('Older Archived Page');
    actSpy.mockRestore();

    const page1: ArtifactRecord = { ...art, id: 'art-p1', title: 'Page 1' };
    const page2: ArtifactRecord = { ...art, id: 'art-p2', title: 'Page 2' };
    const listSpy = vi
      .spyOn(studioClient, 'listArtifacts')
      .mockResolvedValueOnce({ artifacts: [page1], nextCursor: 'cur-2' })
      .mockResolvedValueOnce({ artifacts: [page2], nextCursor: null });

    await useStudioStore.getState().refreshArtifacts();
    expect(listSpy).toHaveBeenCalledTimes(2);
    expect(listSpy).toHaveBeenNthCalledWith(1, { includeDeleted: false, limit: 200, cursor: undefined });
    expect(listSpy).toHaveBeenNthCalledWith(2, { includeDeleted: false, limit: 200, cursor: 'cur-2' });
    expect(useStudioStore.getState().artifacts.map((a) => a.id)).toEqual(['art-p1', 'art-p2']);
    listSpy.mockRestore();
  });

  it('persists followAgent preference in localStorage', () => {
    useStudioStore.getState().setFollowAgent(false);
    expect(useStudioStore.getState().followAgent).toBe(false);
    expect(localStorage.getItem('artifact-studio-follow')).toBe('false');
    useStudioStore.getState().toggleFollowAgent();
    expect(useStudioStore.getState().followAgent).toBe(true);
    expect(localStorage.getItem('artifact-studio-follow')).toBe('true');
  });
});
