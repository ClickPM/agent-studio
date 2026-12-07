import { act } from 'react';
import { createRoot, type Root } from 'react-dom/client';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { createSharedEditorAPI } from '../api/client';
import { SharedView } from './SharedView';

describe('createSharedEditorAPI', () => {
  it('rejects every write and disallowed method with Read-only share', async () => {
    const api = createSharedEditorAPI('tok-123', 'http://localhost:4810/c/cap/art-1/v1/index.html');

    await expect(api.writeFile('index.html', '<p>nope</p>')).rejects.toThrow('Read-only share');
    await expect(api.patchDC({ path: 'project/home.dc.html', mode: 'text', oldText: 'a', newText: 'b' })).rejects.toThrow('Read-only share');
    await expect(api.setData('db/board/items.json', { items: [] })).rejects.toThrow('Read-only share');
    await expect(api.patchData('db/board/items.json', { items: [] })).rejects.toThrow('Read-only share');
    await expect(api.deleteData('db/board/items.json')).rejects.toThrow('Read-only share');
    await expect(api.exportArtifact('svg')).rejects.toThrow('Read-only share');
    await expect(api.addComment('hello')).rejects.toThrow('Read-only share');
    await expect(api.evalSheets('sheet/sheet.json')).rejects.toThrow('Read-only share');
    await expect(api.importCSV('a,b\n1,2')).rejects.toThrow('Read-only share');

    expect(api.fileUrl('index.html')).toBe('http://localhost:4810/c/cap/art-1/v1/index.html');
  });
});

describe('SharedView', () => {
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
  });

  it('renders the invalid-link state on a mocked 404 without calling auth endpoints', async () => {
    const fetchMock = vi.spyOn(globalThis, 'fetch').mockResolvedValue(
      new Response(JSON.stringify({ error: 'share link is invalid or has been revoked', code: 'not_found' }), {
        status: 404,
        headers: { 'Content-Type': 'application/json' },
      }),
    );

    await act(async () => {
      root.render(<SharedView token="revoked-token" />);
    });

    // Wait for async fetch state update to settle.
    await act(async () => {
      await Promise.resolve();
    });

    expect(container.textContent).toContain('This link is invalid or has been revoked.');
    expect(fetchMock).toHaveBeenCalledTimes(1);
    expect(String(fetchMock.mock.calls[0][0])).toBe('/api/share/revoked-token');
    expect(fetchMock.mock.calls[0][1]?.credentials).toBe('omit');
  });
});
