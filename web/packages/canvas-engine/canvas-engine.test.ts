import { getStroke } from 'perfect-freehand';
import { describe, expect, it, vi } from 'vitest';
import { CanvasController } from './controller';
import { getArrowGeometry, getArrowheadTriangle, getVectorBounds } from './geometry';
import { ImageResourceCache } from './imageCache';
import { computeArtboardLOD } from './lod';
import { computeSnap } from './snap';
import { SpatialIndex } from './spatial';
import type { ArrowNode, ArtboardNode, Rect } from './types';

interface Item {
  id: string;
  x: number;
  y: number;
  width: number;
  height: number;
  zIndex?: number;
}

const item = (id: string, x: number, y: number, width = 10, height = 10, zIndex?: number): Item => ({
  id,
  x,
  y,
  width,
  height,
  zIndex,
});

describe('SpatialIndex', () => {
  it('culls objects outside the viewport', () => {
    const index = new SpatialIndex<Item>([
      item('a', 0, 0),
      item('b', 100, 100),
      item('c', -20, -20),
    ]);
    expect(index.queryViewport({ x: -5, y: -5, width: 20, height: 20 }).map((entry) => entry.id)).toEqual(['a']);
    expect(index.queryViewport({ minX: 95, minY: 95, maxX: 110, maxY: 110 }).map((entry) => entry.id)).toEqual(['b']);
  });

  it('hit-tests the topmost object and supports marquee containment', () => {
    const index = new SpatialIndex<Item>([
      item('bottom', 0, 0, 100, 100, 0),
      item('top', 10, 10, 20, 20, 5),
      item('outside', 200, 200),
    ]);
    expect(index.hitTest({ x: 15, y: 15 })?.id).toBe('top');
    expect(index.hitTest({ x: 50, y: 50 })?.id).toBe('bottom');
    expect(index.hitTest({ x: 150, y: 150 })).toBeNull();
    expect(index.queryMarquee({ x: 5, y: 5, width: 30, height: 30 }, 'contains').map((entry) => entry.id)).toEqual(['top']);
  });
});

describe('computeSnap', () => {
  it('returns world deltas and edge guides for both axes', () => {
    const moving = { x: 96, y: 74, width: 20, height: 20 };
    const staticRect = { x: 100, y: 50, width: 100, height: 20 };
    const snap = computeSnap(moving, [staticRect], 6);
    expect(snap.dx).toBeCloseTo(4);
    expect(snap.dy).toBeCloseTo(-4);
    expect(snap.guides.map((guide) => guide.axis).sort()).toEqual(['x', 'y']);
  });

  it('snaps centers and ignores targets beyond the threshold', () => {
    const snap = computeSnap(
      { x: 38, y: 40, width: 20, height: 20 },
      [{ x: 28, y: 100, width: 40, height: 100 }],
      3,
    );
    expect(snap.dx).toBeCloseTo(0);
    expect(snap.dy).toBe(0);
    expect(snap.guides).toHaveLength(1);
    expect(snap.guides[0].kind).toBe('center');
  });
});

describe('computeArtboardLOD', () => {
  const artboards: ArtboardNode[] = [
    { id: 'a', kind: 'artboard', title: 'A', file: 'a.dc.html', x: 0, y: 0, width: 200, height: 100 },
    { id: 'b', kind: 'artboard', title: 'B', file: 'b.dc.html', x: 300, y: 0, width: 200, height: 100 },
    { id: 'c', kind: 'artboard', title: 'C', file: 'c.dc.html', x: 1000, y: 0, width: 200, height: 100 },
  ];
  const viewport = { x: -50, y: -50, width: 700, height: 300 };

  it('mounts visible artboards within the active budget', () => {
    const lod = computeArtboardLOD(artboards, viewport, 0.8, ['b'], 1);
    expect(lod.active.map((artboard) => artboard.id)).toEqual(['b']);
    expect(lod.dormant.map((artboard) => artboard.id)).toEqual(['a', 'c']);
  });

  it('keeps every artboard dormant below the live zoom threshold', () => {
    const lod = computeArtboardLOD(artboards, viewport, 0.34, ['a'], 3);
    expect(lod.active).toEqual([]);
    expect(lod.dormant).toHaveLength(3);
  });

  it('never mounts offscreen artboards', () => {
    const lod = computeArtboardLOD(artboards, viewport, 1, ['c'], 3);
    expect(lod.active.map((artboard) => artboard.id)).toEqual(['a', 'b']);
  });
});

describe('CanvasController fallback', () => {
  it('initializes a safe Canvas 2D host when WebGL is unavailable', async () => {
    const host = document.createElement('div');
    document.body.appendChild(host);
    const contextSpy = vi.spyOn(HTMLCanvasElement.prototype, 'getContext').mockReturnValue(null);
    const controller = new CanvasController(host);
    try {
      await controller.init();
      expect(host.querySelector('canvas')).toBeInstanceOf(HTMLCanvasElement);
      controller.setCamera({ x: 10, y: 20, zoom: 2 });
      expect(controller.getCamera()).toEqual({ x: 10, y: 20, zoom: 2 });
    } finally {
      controller.destroy();
      contextSpy.mockRestore();
      host.remove();
    }
  });
});

describe('CanvasController wheel zoom', () => {
  it('caps the zoom step of a mouse-wheel notch while keeping small pinch deltas proportional', async () => {
    const host = document.createElement('div');
    Object.defineProperty(host, 'clientWidth', { value: 800, configurable: true });
    Object.defineProperty(host, 'clientHeight', { value: 600, configurable: true });
    host.getBoundingClientRect = () => ({
      left: 0,
      top: 0,
      right: 800,
      bottom: 600,
      width: 800,
      height: 600,
      x: 0,
      y: 0,
      toJSON: () => ({}),
    });
    document.body.appendChild(host);
    const contextSpy = vi.spyOn(HTMLCanvasElement.prototype, 'getContext').mockReturnValue(null);
    const controller = new CanvasController(host);
    const wheel = (init: WheelEventInit) => {
      host.dispatchEvent(new WheelEvent('wheel', { bubbles: true, cancelable: true, ctrlKey: true, clientX: 400, clientY: 300, ...init }));
    };
    try {
      await controller.init();
      controller.setCamera({ x: 0, y: 0, zoom: 1 });

      wheel({ deltaY: 100 });
      expect(controller.getCamera().zoom).toBeCloseTo(Math.exp(-0.1), 6);

      wheel({ deltaY: -100 });
      expect(controller.getCamera().zoom).toBeCloseTo(1, 6);

      wheel({ deltaY: -3, deltaMode: 1 });
      expect(controller.getCamera().zoom).toBeCloseTo(Math.exp(0.1), 6);

      controller.setCamera({ x: 0, y: 0, zoom: 1 });
      wheel({ deltaY: 2 });
      expect(controller.getCamera().zoom).toBeCloseTo(Math.exp(-0.02), 6);
    } finally {
      controller.destroy();
      contextSpy.mockRestore();
      host.remove();
    }
  });
});

describe('ImageResourceCache', () => {
  const deferred = <T,>() => {
    let resolve!: (value: T) => void;
    let reject!: (reason: unknown) => void;
    const promise = new Promise<T>((res, rej) => {
      resolve = res;
      reject = rej;
    });
    return { promise, resolve, reject };
  };

  it('loads each source once and serves the loaded resource afterwards', async () => {
    const load = deferred<string>();
    const loader = vi.fn(() => load.promise);
    const cache = new ImageResourceCache<string>(loader);
    const first = cache.request('a.png');
    const second = cache.request('a.png');
    expect(cache.get('a.png')).toBeUndefined();
    load.resolve('texture-a');
    await expect(first).resolves.toBe('texture-a');
    await expect(second).resolves.toBe('texture-a');
    await expect(cache.request('a.png')).resolves.toBe('texture-a');
    expect(cache.get('a.png')).toBe('texture-a');
    expect(loader).toHaveBeenCalledTimes(1);
  });

  it('remembers failures instead of retrying, and ignores empty sources', async () => {
    const loader = vi.fn(() => Promise.reject(new Error('404')));
    const cache = new ImageResourceCache<string>(loader);
    await expect(cache.request('missing.png')).resolves.toBeNull();
    await expect(cache.request('missing.png')).resolves.toBeNull();
    await expect(cache.request('')).resolves.toBeNull();
    expect(cache.hasFailed('missing.png')).toBe(true);
    expect(loader).toHaveBeenCalledTimes(1);
  });

  it('disposes loaded resources on clear and drops loads that finish afterwards', async () => {
    const late = deferred<string>();
    const dispose = vi.fn();
    const cache = new ImageResourceCache<string>(
      (src) => (src === 'late.png' ? late.promise : Promise.resolve(`texture-${src}`)),
      dispose,
    );
    await cache.request('early.png');
    const pending = cache.request('late.png');
    cache.clear();
    expect(dispose).toHaveBeenCalledWith('texture-early.png');
    late.resolve('texture-late');
    await expect(pending).resolves.toBeNull();
    expect(dispose).toHaveBeenCalledWith('texture-late');
    expect(cache.get('early.png')).toBeUndefined();
    expect(cache.get('late.png')).toBeUndefined();
  });
});

describe('vector geometry', () => {
  it('generates a finite perfect-freehand polygon', () => {
    const outline = getStroke(
      [
        [0, 0, 0.2],
        [10, 5, 0.5],
        [20, 0, 0.8],
        [30, 10, 0.4],
      ],
      { size: 12, thinning: 0.5, smoothing: 0.5, streamline: 0.5 },
    );
    expect(outline.length).toBeGreaterThan(6);
    expect(outline.flat().every(Number.isFinite)).toBe(true);
  });

  it('resolves anchored arrow endpoints to target boundaries', () => {
    const arrow: ArrowNode = {
      id: 'arrow',
      kind: 'arrow',
      x: -50,
      y: 50,
      width: 400,
      height: 0,
      points: [
        { x: -50, y: 50 },
        { x: 350, y: 50 },
      ],
      startTargetId: 'a',
      endTargetId: 'b',
      stroke: '#111827',
      strokeWidth: 2,
    };
    const targets = new Map<string, Rect>([
      ['a', { x: 0, y: 0, width: 100, height: 100 }],
      ['b', { x: 200, y: 0, width: 100, height: 100 }],
    ]);
    const geometry = getArrowGeometry(arrow, (id) => targets.get(id));
    expect(geometry.start).toEqual({ x: 100, y: 50 });
    expect(geometry.end).toEqual({ x: 200, y: 50 });
  });

  it('routes orthogonal connectors and builds arrowhead triangles', () => {
    const arrow: ArrowNode = {
      id: 'arrow',
      kind: 'arrow',
      x: 0,
      y: 0,
      width: 100,
      height: 50,
      points: [
        { x: 0, y: 0 },
        { x: 100, y: 50 },
      ],
      routing: 'orthogonal',
      strokeWidth: 2,
    };
    expect(getArrowGeometry(arrow).points).toHaveLength(4);
    const triangle = getArrowheadTriangle({ x: 0, y: 0 }, { x: 100, y: 0 }, 12);
    expect(triangle[1]).toEqual({ x: 100, y: 0 });
    expect(triangle[0].x).toBeLessThan(100);
    expect(triangle[2].x).toBeLessThan(100);
  });

  it('computes freehand bounds from all sampled points', () => {
    const bounds = getVectorBounds({
      id: 'stroke',
      kind: 'freehand',
      x: 0,
      y: 0,
      width: 0,
      height: 0,
      size: 10,
      points: [
        [10, 20, 0.5],
        [30, 40, 0.5],
      ],
    });
    expect(bounds).toEqual({ x: 5, y: 15, width: 30, height: 30 });
  });
});

describe('CanvasController readOnly mode', () => {
  it('pans on drag, emits no commit, and ignores delete shortcuts in readOnly mode', async () => {
    const host = document.createElement('div');
    Object.defineProperty(host, 'clientWidth', { value: 800, configurable: true });
    Object.defineProperty(host, 'clientHeight', { value: 600, configurable: true });
    host.getBoundingClientRect = () => ({
      left: 0,
      top: 0,
      right: 800,
      bottom: 600,
      width: 800,
      height: 600,
      x: 0,
      y: 0,
      toJSON: () => ({}),
    });
    document.body.appendChild(host);
    const contextSpy = vi.spyOn(HTMLCanvasElement.prototype, 'getContext').mockReturnValue(null);
    const onCommit = vi.fn();
    const onSelectionChange = vi.fn();

    const controller = new CanvasController(host, {
      readOnly: true,
      tool: 'select',
      scene: {
        pages: [{ id: 'board', name: 'Board' }],
        activePageId: 'board',
        artboards: [],
        vectors: [
          { id: 'box-1', kind: 'rect', x: 50, y: 50, width: 120, height: 80, fill: '#dbeafe' },
        ],
        comments: [],
      },
      onCommit,
      onSelectionChange,
    });

    const firePointer = (type: string, x: number, y: number) => {
      const event = new MouseEvent(type, {
        bubbles: true,
        cancelable: true,
        button: 0,
        clientX: x,
        clientY: y,
      });
      Object.defineProperty(event, 'pointerId', { value: 1 });
      host.dispatchEvent(event);
    };

    try {
      await controller.init();
      const beforeCamera = controller.getCamera();

      // Drag directly over the rectangle node: should pan camera, never drag/select/commit.
      firePointer('pointerdown', 80, 80);
      firePointer('pointermove', 140, 120);
      firePointer('pointerup', 140, 120);

      expect(onCommit).not.toHaveBeenCalled();
      expect(onSelectionChange).not.toHaveBeenCalled();
      expect(controller.getSelection()).toEqual([]);
      expect(controller.getCamera().x).toBe(beforeCamera.x + 60);
      expect(controller.getCamera().y).toBe(beforeCamera.y + 40);
      expect(controller.getScene().vectors[0].x).toBe(50);
      expect(controller.getScene().vectors[0].y).toBe(50);

      // Delete/Backspace must not mutate or emit commits.
      window.dispatchEvent(new KeyboardEvent('keydown', { key: 'Delete', bubbles: true }));
      window.dispatchEvent(new KeyboardEvent('keydown', { key: 'Backspace', bubbles: true }));
      expect(onCommit).not.toHaveBeenCalled();
      expect(controller.getScene().vectors).toHaveLength(1);
    } finally {
      controller.destroy();
      contextSpy.mockRestore();
      host.remove();
    }
  });
});

describe('CanvasController text editing', () => {
  const setupHost = () => {
    const host = document.createElement('div');
    Object.defineProperty(host, 'clientWidth', { value: 800, configurable: true });
    Object.defineProperty(host, 'clientHeight', { value: 600, configurable: true });
    host.getBoundingClientRect = () => ({
      left: 0,
      top: 0,
      right: 800,
      bottom: 600,
      width: 800,
      height: 600,
      x: 0,
      y: 0,
      toJSON: () => ({}),
    });
    document.body.appendChild(host);
    return host;
  };

  const firePointer = (host: HTMLElement, type: string, x: number, y: number) => {
    const event = new MouseEvent(type, {
      bubbles: true,
      cancelable: true,
      button: 0,
      clientX: x,
      clientY: y,
    });
    Object.defineProperty(event, 'pointerId', { value: 1 });
    host.dispatchEvent(event);
  };

  const fireEscape = (element: HTMLTextAreaElement, init: KeyboardEventInit = {}) => {
    element.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true, cancelable: true, ...init }));
  };

  const editorIn = (host: HTMLElement): HTMLTextAreaElement | null =>
    host.querySelector('textarea.canvas-engine-text-editor');

  it('edits the topmost text node on double-click and commits on Escape', async () => {
    const host = setupHost();
    const contextSpy = vi.spyOn(HTMLCanvasElement.prototype, 'getContext').mockReturnValue(null);
    const onCommit = vi.fn();
    const controller = new CanvasController(host, {
      tool: 'select',
      scene: {
        pages: [{ id: 'board', name: 'Board' }],
        activePageId: 'board',
        artboards: [],
        vectors: [
          { id: 'rect-1', kind: 'rect', x: 90, y: 90, width: 220, height: 120, zIndex: 0, fill: '#dbeafe' },
          { id: 'text-1', kind: 'text', x: 100, y: 100, width: 200, height: 40, zIndex: 1, content: 'Original', fontSize: 24, fontWeight: 500, color: '#111827' },
        ],
        comments: [],
      },
      onCommit,
    });
    try {
      await controller.init();
      host.dispatchEvent(new MouseEvent('dblclick', { bubbles: true, cancelable: true, clientX: 150, clientY: 120 }));
      const editor = editorIn(host);
      expect(editor).toBeInstanceOf(HTMLTextAreaElement);
      expect(editor?.value).toBe('Original');

      editor!.value = 'Hello 世界';
      fireEscape(editor!);
      expect(editorIn(host)).toBeNull();
      expect(onCommit).toHaveBeenCalledTimes(1);
      expect(onCommit).toHaveBeenCalledWith({ vectors: [expect.objectContaining({ id: 'text-1', content: 'Hello 世界' })] });
      const node = controller.getScene().vectors.find((vector) => vector.id === 'text-1');
      expect(node && 'content' in node ? node.content : undefined).toBe('Hello 世界');
    } finally {
      controller.destroy();
      contextSpy.mockRestore();
      host.remove();
    }
  });

  it('commits sticky content and its text alias when clicking elsewhere', async () => {
    const host = setupHost();
    const contextSpy = vi.spyOn(HTMLCanvasElement.prototype, 'getContext').mockReturnValue(null);
    const onCommit = vi.fn();
    const controller = new CanvasController(host, {
      tool: 'select',
      scene: {
        pages: [{ id: 'board', name: 'Board' }],
        activePageId: 'board',
        artboards: [],
        vectors: [
          { id: 'sticky-1', kind: 'sticky', x: 100, y: 100, width: 180, height: 140, content: 'old', text: 'old', paperColor: '#fde68a' },
        ],
        comments: [],
      },
      onCommit,
    });
    try {
      await controller.init();
      host.dispatchEvent(new MouseEvent('dblclick', { bubbles: true, cancelable: true, clientX: 150, clientY: 150 }));
      const editor = editorIn(host);
      expect(editor?.value).toBe('old');
      editor!.value = 'new note';
      firePointer(host, 'pointerdown', 500, 400);
      expect(editorIn(host)).toBeNull();
      expect(onCommit).toHaveBeenCalledTimes(1);
      expect(onCommit).toHaveBeenCalledWith({ vectors: [expect.objectContaining({ id: 'sticky-1', content: 'new note', text: 'new note' })] });
    } finally {
      controller.destroy();
      contextSpy.mockRestore();
      host.remove();
    }
  });

  it('emits no commit when the value is unchanged', async () => {
    const host = setupHost();
    const contextSpy = vi.spyOn(HTMLCanvasElement.prototype, 'getContext').mockReturnValue(null);
    const onCommit = vi.fn();
    const controller = new CanvasController(host, {
      tool: 'select',
      scene: {
        pages: [{ id: 'board', name: 'Board' }],
        activePageId: 'board',
        artboards: [],
        vectors: [
          { id: 'text-1', kind: 'text', x: 100, y: 100, width: 200, height: 40, content: 'same', fontSize: 24, fontWeight: 500, color: '#111827' },
        ],
        comments: [],
      },
      onCommit,
    });
    try {
      await controller.init();
      host.dispatchEvent(new MouseEvent('dblclick', { bubbles: true, cancelable: true, clientX: 150, clientY: 120 }));
      const editor = editorIn(host);
      expect(editor).toBeInstanceOf(HTMLTextAreaElement);
      fireEscape(editor!);
      expect(editorIn(host)).toBeNull();
      expect(onCommit).not.toHaveBeenCalled();
    } finally {
      controller.destroy();
      contextSpy.mockRestore();
      host.remove();
    }
  });

  it('does not open the editor in readOnly mode', async () => {
    const host = setupHost();
    const contextSpy = vi.spyOn(HTMLCanvasElement.prototype, 'getContext').mockReturnValue(null);
    const controller = new CanvasController(host, {
      readOnly: true,
      tool: 'select',
      scene: {
        pages: [{ id: 'board', name: 'Board' }],
        activePageId: 'board',
        artboards: [],
        vectors: [
          { id: 'text-1', kind: 'text', x: 100, y: 100, width: 200, height: 40, content: 'locked', fontSize: 24, fontWeight: 500, color: '#111827' },
        ],
        comments: [],
      },
    });
    try {
      await controller.init();
      host.dispatchEvent(new MouseEvent('dblclick', { bubbles: true, cancelable: true, clientX: 150, clientY: 120 }));
      expect(editorIn(host)).toBeNull();
    } finally {
      controller.destroy();
      contextSpy.mockRestore();
      host.remove();
    }
  });

  it('deletes a text node whose content is cleared', async () => {
    const host = setupHost();
    const contextSpy = vi.spyOn(HTMLCanvasElement.prototype, 'getContext').mockReturnValue(null);
    const onCommit = vi.fn();
    const controller = new CanvasController(host, {
      tool: 'select',
      scene: {
        pages: [{ id: 'board', name: 'Board' }],
        activePageId: 'board',
        artboards: [],
        vectors: [
          { id: 'text-1', kind: 'text', x: 100, y: 100, width: 200, height: 40, content: 'bye', fontSize: 24, fontWeight: 500, color: '#111827' },
        ],
        comments: [],
      },
      onCommit,
    });
    try {
      await controller.init();
      host.dispatchEvent(new MouseEvent('dblclick', { bubbles: true, cancelable: true, clientX: 150, clientY: 120 }));
      const editor = editorIn(host)!;
      editor.value = '   ';
      fireEscape(editor);
      expect(onCommit).toHaveBeenCalledTimes(1);
      expect(onCommit).toHaveBeenCalledWith({ deletedVectorIds: ['text-1'] });
      expect(controller.getScene().vectors.find((vector) => vector.id === 'text-1')).toBeUndefined();
    } finally {
      controller.destroy();
      contextSpy.mockRestore();
      host.remove();
    }
  });

  it('ignores Escape while an IME composition is active', async () => {
    const host = setupHost();
    const contextSpy = vi.spyOn(HTMLCanvasElement.prototype, 'getContext').mockReturnValue(null);
    const onCommit = vi.fn();
    const controller = new CanvasController(host, {
      tool: 'select',
      scene: {
        pages: [{ id: 'board', name: 'Board' }],
        activePageId: 'board',
        artboards: [],
        vectors: [
          { id: 'text-1', kind: 'text', x: 100, y: 100, width: 200, height: 40, content: 'ime', fontSize: 24, fontWeight: 500, color: '#111827' },
        ],
        comments: [],
      },
      onCommit,
    });
    try {
      await controller.init();
      host.dispatchEvent(new MouseEvent('dblclick', { bubbles: true, cancelable: true, clientX: 150, clientY: 120 }));
      const editor = editorIn(host)!;
      const event = new KeyboardEvent('keydown', { key: 'Escape', bubbles: true, cancelable: true });
      Object.defineProperty(event, 'isComposing', { value: true });
      editor.dispatchEvent(event);
      expect(editorIn(host)).not.toBeNull();
      expect(onCommit).not.toHaveBeenCalled();
    } finally {
      controller.destroy();
      contextSpy.mockRestore();
      host.remove();
    }
  });

  it('opens the editor automatically after drawing a sticky', async () => {
    const host = setupHost();
    const contextSpy = vi.spyOn(HTMLCanvasElement.prototype, 'getContext').mockReturnValue(null);
    const onCommit = vi.fn();
    const controller = new CanvasController(host, {
      tool: 'sticky',
      scene: { pages: [{ id: 'board', name: 'Board' }], activePageId: 'board', artboards: [], vectors: [], comments: [] },
      onCommit,
    });
    try {
      await controller.init();
      firePointer(host, 'pointerdown', 300, 300);
      firePointer(host, 'pointerup', 300, 300);
      const editor = editorIn(host);
      expect(editor).toBeInstanceOf(HTMLTextAreaElement);
      editor!.value = 'fresh note';
      fireEscape(editor!);
      expect(onCommit).toHaveBeenCalledTimes(2);
      const created = onCommit.mock.calls[0][0].vectors[0];
      expect(created.kind).toBe('sticky');
      expect(onCommit.mock.calls[1][0]).toEqual({ vectors: [expect.objectContaining({ id: created.id, content: 'fresh note' })] });
    } finally {
      controller.destroy();
      contextSpy.mockRestore();
      host.remove();
    }
  });

  it('closes the editor without committing when setScene drops the node', async () => {
    const host = setupHost();
    const contextSpy = vi.spyOn(HTMLCanvasElement.prototype, 'getContext').mockReturnValue(null);
    const onCommit = vi.fn();
    const controller = new CanvasController(host, {
      tool: 'select',
      scene: {
        pages: [{ id: 'board', name: 'Board' }],
        activePageId: 'board',
        artboards: [],
        vectors: [
          { id: 'text-1', kind: 'text', x: 100, y: 100, width: 200, height: 40, content: 'gone', fontSize: 24, fontWeight: 500, color: '#111827' },
        ],
        comments: [],
      },
      onCommit,
    });
    try {
      await controller.init();
      host.dispatchEvent(new MouseEvent('dblclick', { bubbles: true, cancelable: true, clientX: 150, clientY: 120 }));
      const editor = editorIn(host)!;
      editor.value = 'unsaved';
      controller.setScene({ pages: [{ id: 'board', name: 'Board' }], activePageId: 'board', artboards: [], vectors: [], comments: [] });
      expect(editorIn(host)).toBeNull();
      expect(onCommit).not.toHaveBeenCalled();
    } finally {
      controller.destroy();
      contextSpy.mockRestore();
      host.remove();
    }
  });
});
