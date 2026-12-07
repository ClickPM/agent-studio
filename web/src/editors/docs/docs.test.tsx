import { act } from 'react';
import { createRoot, type Root } from 'react-dom/client';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import type { ArtifactRecord, EditorAPI } from '../types';
import { DocsEditor } from './DocsEditor';

function makeAPI(data: Record<string, unknown>): EditorAPI {
  return {
    readFile: vi.fn(async () => ''),
    writeFile: vi.fn(async () => undefined),
    listFiles: vi.fn(async () => Object.keys(data)),
    patchDC: vi.fn(async () => ''),
    getData: vi.fn(async (path: string) => {
      if (!(path in data)) throw new Error(`missing ${path}`);
      return structuredClone(data[path]);
    }) as EditorAPI['getData'],
    listData: vi.fn(async () => []),
    setData: vi.fn(async () => undefined),
    patchData: vi.fn(async () => undefined),
    deleteData: vi.fn(async () => undefined),
    evalSheets: vi.fn(async () => ({})),
    importCSV: vi.fn(async () => ({})),
    exportArtifact: vi.fn(async () => ({ path: '', format: 'html', mimeType: 'text/html', size: 0 })),
    fileUrl: (relPath = '') => `http://localhost:4810/c/sig/doc-1/v1/${relPath}`,
    addComment: vi.fn(async () => ({
      id: 'c-1',
      artifactId: 'doc-1',
      author: 'workbench',
      body: 'note',
      status: 'open' as const,
      createdAt: '2026-06-01T10:00:00Z',
      updatedAt: '2026-06-01T10:00:00Z',
    })),
  };
}

describe('DocsEditor persistence on unmount', () => {
  const artifact: ArtifactRecord = {
    id: 'doc-1',
    projectId: 'proj-1',
    type: 'docs',
    title: 'Launch Brief',
    currentVersion: 1,
    createdAt: '2026-06-01T10:00:00Z',
    updatedAt: '2026-06-01T10:00:00Z',
  };

  // Mimic Go's alphabetically-ordered JSON keys in scaffolded doc/tabs/main.json,
  // which differ in key order from TipTap's editor.getJSON().
  const goScaffoldData: Record<string, unknown> = {
    'doc/doc.json': { activeTab: 'main', name: 'Launch Brief', tabs: ['main'], version: 1 },
    'doc/tabs/main.json': {
      content: {
        content: [
          { attrs: { level: 1 }, content: [{ text: 'Launch Brief', type: 'text' }], type: 'heading' },
          { content: [{ text: 'Start writing here.', type: 'text' }], type: 'paragraph' },
        ],
        type: 'doc',
      },
      id: 'main',
      name: 'Main',
      version: 1,
    },
  };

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

  it('does not save when unmounting an unmodified document whose JSON key order differs from TipTap output', async () => {
    const api = makeAPI(goScaffoldData);

    await act(async () => {
      root.render(
        <DocsEditor
          artifact={artifact}
          comments={[]}
          diagnostics={[]}
          revision={1}
          theme="dark"
          api={api}
          onRunCheck={async () => undefined}
          onOpenExport={() => undefined}
        />,
      );
    });
    await act(async () => {
      await Promise.resolve();
      await Promise.resolve();
    });

    expect(container.querySelector('[aria-label="Document content"]')).not.toBeNull();

    await act(async () => {
      root.unmount();
    });

    expect(api.setData).not.toHaveBeenCalled();
  });

  it('flushes a pending user edit if unmounted before the debounce timer fires', async () => {
    const api = makeAPI(goScaffoldData);

    await act(async () => {
      root.render(
        <DocsEditor
          artifact={artifact}
          comments={[]}
          diagnostics={[]}
          revision={1}
          theme="dark"
          api={api}
          onRunCheck={async () => undefined}
          onOpenExport={() => undefined}
        />,
      );
    });
    await act(async () => {
      await Promise.resolve();
      await Promise.resolve();
    });

    // Trigger a real TipTap document update via the Heading 2 toolbar button.
    const h2Button = container.querySelector('button[aria-label="Heading 2"]') as HTMLButtonElement | null;
    expect(h2Button).not.toBeNull();

    await act(async () => {
      h2Button?.click();
    });

    // Unmount immediately before the 500ms debounce fires -> must flush the edit once.
    await act(async () => {
      root.unmount();
    });
    await act(async () => {
      await Promise.resolve();
    });

    expect(api.setData).toHaveBeenCalledTimes(1);
    expect(api.setData).toHaveBeenCalledWith(
      'doc/tabs/main.json',
      expect.objectContaining({ id: 'main' }),
    );
  });
});
