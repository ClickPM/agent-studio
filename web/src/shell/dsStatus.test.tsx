import { act } from 'react';
import { createRoot, type Root } from 'react-dom/client';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { studioClient } from '../api/client';
import type { ArtifactRecord, DSStatusRecord, ProjectRecord, VersionMetaRecord } from '../editors/types';
import { useStudioStore } from '../store/studioStore';
import { WorkspaceTopBar } from './WorkspaceTopBar';

function makeVersion(number: number, kind = 'publish', actor = 'agent'): VersionMetaRecord {
  return {
    number,
    kind,
    message: `v${number}`,
    actor,
    tokenName: 'local',
    agentLabel: actor === 'user' ? 'workbench' : 'agent-1',
    createdAt: '2026-06-01T10:00:00Z',
    fileCount: 3,
    totalBytes: 512,
    changes: { added: [], modified: ['project/design-system/tokens.css'], deleted: [] },
  };
}

describe('WorkspaceTopBar ds-status and ds-sync', () => {
  const project: ProjectRecord = {
    id: 'proj-1',
    slug: 'branded',
    name: 'Branded',
    description: '',
    designSystemId: 'ds-1',
    artifactCount: 2,
    createdAt: '2026-06-01T09:00:00Z',
    updatedAt: '2026-06-01T09:00:00Z',
  };

  const artifact: ArtifactRecord = {
    id: 'des-1',
    projectId: 'proj-1',
    type: 'design',
    title: 'Branded Design',
    currentVersion: 1,
    designSystemId: 'ds-1',
    designSystemVersion: 1,
    createdAt: '2026-06-01T09:00:00Z',
    updatedAt: '2026-06-01T09:00:00Z',
  };

  let container: HTMLDivElement;
  let root: Root;

  beforeEach(() => {
    (globalThis as Record<string, unknown>).IS_REACT_ACT_ENVIRONMENT = true;
    container = document.createElement('div');
    document.body.appendChild(container);
    root = createRoot(container);

    useStudioStore.setState({
      projects: [project],
      types: [
        {
          id: 'design',
          name: 'Design',
          description: '',
          storage: 'files',
          markerFile: 'project/canvas.json',
          exports: ['png'],
          supportsDesignSystem: true,
        },
      ],
      artifacts: [artifact],
      activeArtifactId: artifact.id,
      activeArtifact: artifact,
      activeVersion: makeVersion(1, 'create'),
      activeVersions: [makeVersion(1, 'create')],
      activeDesignSystem: {
        designSystemId: 'ds-1',
        installedVersion: 1,
        latestVersion: 3,
        outdated: true,
      },
      contentBaseUrl: 'http://localhost:4810/c/1900000000.sig/des-1/v1/',
      contentVersion: 1,
      contentExpiresAt: Date.now() + 10 * 60 * 60 * 1000,
      comments: [],
      diagnostics: [],
      revision: 0,
      error: null,
    });
  });

  afterEach(async () => {
    vi.restoreAllMocks();
    await act(async () => {
      root.unmount();
    });
    container.remove();
  });

  function renderTopBar() {
    const state = useStudioStore.getState();
    return (
      <WorkspaceTopBar
        onOpenProject={() => undefined}
        onToggleHistory={() => undefined}
        historyOpen={false}
        displayedVersionNumber={state.activeArtifact?.currentVersion ?? 1}
        displayedVersionMeta={state.activeVersion}
      />
    );
  }

  it('shows ds-status with data-outdated=true and ds-sync button when outdated, and hides ds-sync when up to date', async () => {
    await act(async () => {
      root.render(renderTopBar());
    });

    const pill = container.querySelector('[data-testid="ds-status"]');
    expect(pill).not.toBeNull();
    expect(pill?.getAttribute('data-outdated')).toBe('true');
    expect(pill?.textContent).toContain('v1');
    expect(pill?.textContent).toContain('v3');
    expect(container.querySelector('[data-testid="ds-sync"]')).not.toBeNull();

    // Update to up-to-date DSStatus -> data-outdated=false and no ds-sync button.
    const syncedDS: DSStatusRecord = {
      designSystemId: 'ds-1',
      installedVersion: 3,
      latestVersion: 3,
      outdated: false,
    };
    await act(async () => {
      useStudioStore.setState({ activeDesignSystem: syncedDS });
    });

    const updatedPill = container.querySelector('[data-testid="ds-status"]');
    expect(updatedPill?.getAttribute('data-outdated')).toBe('false');
    expect(updatedPill?.textContent).toContain('v3');
    expect(container.querySelector('[data-testid="ds-sync"]')).toBeNull();

    // No DS installed -> ds-status is not rendered.
    await act(async () => {
      useStudioStore.setState({ activeDesignSystem: null });
    });
    expect(container.querySelector('[data-testid="ds-status"]')).toBeNull();
  });

  it('clicking ds-sync calls installDesignSystem with baseVersion and updates ds-status and version-badge', async () => {
    const updatedArtifact: ArtifactRecord = {
      ...artifact,
      currentVersion: 2,
      designSystemVersion: 3,
    };
    const v2 = makeVersion(2, 'ds_install', 'user');
    const syncedDS: DSStatusRecord = {
      designSystemId: 'ds-1',
      installedVersion: 3,
      latestVersion: 3,
      outdated: false,
    };

    const installSpy = vi.spyOn(studioClient, 'installDesignSystem').mockResolvedValue({
      artifact: updatedArtifact,
      version: v2,
      unchanged: false,
      viewUrl: 'http://127.0.0.1:4810/a/des-1',
      presented: { mode: 'already_visible', clientCount: 1, viewUrl: 'http://127.0.0.1:4810/a/des-1' },
    });
    vi.spyOn(studioClient, 'getArtifact').mockResolvedValue({
      artifact: updatedArtifact,
      typeSpec: useStudioStore.getState().types[0],
      version: v2,
      files: [],
      designSystem: syncedDS,
    });

    await act(async () => {
      root.render(renderTopBar());
    });

    const syncBtn = container.querySelector('[data-testid="ds-sync"]') as HTMLButtonElement | null;
    expect(syncBtn).not.toBeNull();

    await act(async () => {
      syncBtn?.click();
    });

    expect(installSpy).toHaveBeenCalledWith('des-1', { baseVersion: 1 });
    expect(useStudioStore.getState().activeDesignSystem).toEqual(syncedDS);
    expect(useStudioStore.getState().activeVersion?.number).toBe(2);

    await act(async () => {
      root.render(renderTopBar());
    });
    expect(container.querySelector('[data-testid="ds-status"]')?.getAttribute('data-outdated')).toBe('false');
    expect(container.querySelector('[data-testid="ds-sync"]')).toBeNull();
    expect(container.querySelector('[data-testid="version-badge"]')?.getAttribute('data-version')).toBe('2');
  });

  it('updates ds-status and version-badge live from version.created WebSocket events', () => {
    useStudioStore.setState({
      activeDesignSystem: {
        designSystemId: 'ds-1',
        installedVersion: 1,
        latestVersion: 1,
        outdated: false,
      },
    });

    // 1. Design system itself gets a new version -> dependent artifact becomes outdated live.
    useStudioStore.getState().applySocketEvent({
      type: 'version.created',
      artifactId: 'ds-1',
      payload: {
        artifact: {
          id: 'ds-1',
          projectId: 'proj-1',
          type: 'design-system',
          title: 'Brand DS',
          currentVersion: 3,
          createdAt: '2026-06-01T09:00:00Z',
          updatedAt: '2026-06-01T10:00:00Z',
        },
        version: makeVersion(3, 'ds_generate'),
      },
      timestamp: Date.now(),
    });
    expect(useStudioStore.getState().activeDesignSystem).toEqual({
      designSystemId: 'ds-1',
      installedVersion: 1,
      latestVersion: 3,
      outdated: true,
    });

    // 2. Active artifact receives ds_install version.created -> outdated clears and version advances live.
    useStudioStore.getState().applySocketEvent({
      type: 'version.created',
      artifactId: 'des-1',
      payload: {
        artifact: { ...artifact, currentVersion: 2, designSystemVersion: 3 },
        version: makeVersion(2, 'ds_install', 'user'),
      },
      timestamp: Date.now(),
    });
    expect(useStudioStore.getState().activeDesignSystem).toEqual({
      designSystemId: 'ds-1',
      installedVersion: 3,
      latestVersion: 3,
      outdated: false,
    });
    expect(useStudioStore.getState().activeVersion?.number).toBe(2);
    expect(useStudioStore.getState().contentBaseUrl).toContain('/des-1/v2/');
  });
});
