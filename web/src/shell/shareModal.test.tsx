import { act } from 'react';
import { createRoot, type Root } from 'react-dom/client';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { ShareModal } from './ShareModal';
import type { ArtifactRecord } from '../editors/types';

const artifact = {
  id: 'art-1',
  type: 'docs',
  title: 'Spec Doc',
  currentVersion: 3,
} as unknown as ArtifactRecord;

function jsonResponse(body: unknown, status = 200): Response {
  return new Response(JSON.stringify(body), {
    status,
    headers: { 'Content-Type': 'application/json' },
  });
}

describe('ShareModal', () => {
  let container: HTMLDivElement;
  let root: Root;

  beforeEach(() => {
    (globalThis as Record<string, unknown>).IS_REACT_ACT_ENVIRONMENT = true;
    container = document.createElement('div');
    document.body.appendChild(container);
    root = createRoot(container);
  });

  afterEach(async () => {
    vi.restoreAllMocks();
    await act(async () => {
      root.unmount();
    });
    container.remove();
    document.body.innerHTML = '';
  });

  it('creates an agent share with kind in the POST body and renders kind badges', async () => {
    const agentShare = {
      id: 'share-agent',
      kind: 'agent',
      label: '',
      tokenHint: 'wxyz',
      createdBy: 'local',
      createdAt: '2026-06-01T10:00:00Z',
      expiresAt: null,
      revokedAt: null,
      active: true,
    };
    const viewShare = {
      id: 'share-view',
      kind: 'view',
      label: 'People link',
      tokenHint: 'abcd',
      createdBy: 'local',
      createdAt: '2026-06-01T09:00:00Z',
      expiresAt: null,
      revokedAt: null,
      active: true,
    };
    const fetchMock = vi.spyOn(globalThis, 'fetch').mockImplementation(async (input, init) => {
      const url = String(input);
      if (init?.method === 'POST' || (init?.method ?? 'GET') === 'POST') {
        return jsonResponse({ share: agentShare, url: 'http://localhost:4810/api/share/tok-abc/pull' }, 201);
      }
      if (url.endsWith('/shares')) {
        return jsonResponse({ shares: [viewShare] });
      }
      return jsonResponse({ error: 'unexpected' }, 500);
    });

    await act(async () => {
      root.render(<ShareModal artifact={artifact} onClose={() => undefined} />);
    });
    await act(async () => {
      await Promise.resolve();
    });

    // List row for the existing view share carries the "View" kind badge.
    const rowsBefore = Array.from(document.body.querySelectorAll('.share-row'));
    const peopleRow = rowsBefore.find((row) => row.textContent?.includes('People link'));
    expect(peopleRow).toBeTruthy();
    const peopleBadges = Array.from(peopleRow!.querySelectorAll('.ui-badge')).map((b) => b.textContent);
    expect(peopleBadges).toContain('View');

    // Select the Agent type.
    const typeSelect = document.body.querySelector('select[aria-label="Share type"]') as HTMLSelectElement;
    expect(typeSelect).toBeTruthy();
    await act(async () => {
      typeSelect.value = 'agent';
      typeSelect.dispatchEvent(new Event('change', { bubbles: true }));
    });
    expect(typeSelect.value).toBe('agent');

    // Submit the create form.
    const form = document.body.querySelector('form') as HTMLFormElement;
    await act(async () => {
      form.dispatchEvent(new Event('submit', { bubbles: true, cancelable: true }));
      await Promise.resolve();
    });
    await act(async () => {
      await Promise.resolve();
    });

    const postCalls = fetchMock.mock.calls.filter(([, init]) => init?.method === 'POST');
    expect(postCalls.length).toBe(1);
    const body = JSON.parse(String(postCalls[0][1]?.body));
    expect(body.kind).toBe('agent');
    expect(String(postCalls[0][1]?.body)).toContain('"kind":"agent"');

    // Created agent URL and hint appear; a list row carries the "Agent" kind badge.
    expect(document.body.textContent).toContain('New agent pull link (shown once)');
    expect(document.body.textContent).toContain('http://localhost:4810/api/share/tok-abc/pull');
    const rowsAfter = Array.from(document.body.querySelectorAll('.share-row'));
    const agentRow = rowsAfter.find((row) =>
      Array.from(row.querySelectorAll('.ui-badge')).some((b) => b.textContent === 'Agent'),
    );
    expect(agentRow).toBeTruthy();
  });
});
