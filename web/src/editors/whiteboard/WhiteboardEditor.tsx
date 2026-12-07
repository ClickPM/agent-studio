import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { Download, Maximize, Redo2, Trash2, Undo2 } from 'lucide-react';
import { CanvasViewport, type CanvasCommitPatch, type CanvasScene, type CanvasTool, type CanvasViewportHandle, type VectorNode } from '../../../packages/canvas-engine';
import { useStudioStore } from '../../store/studioStore';
import type { EditorProps } from '../types';
import { CanvasToolbar, STICKY_COLORS } from '../../shell/CanvasToolbar';
import { Button, IconButton, Spinner, cx } from '../../shell/ui';

const ITEMS_PATH = 'db/board/items.json';
const META_PATH = 'db/board/meta.json';

interface BoardItem {
  id: string;
  type: string;
  name?: string;
  x?: number;
  y?: number;
  width?: number;
  height?: number;
  cx?: number;
  cy?: number;
  rx?: number;
  ry?: number;
  x1?: number;
  y1?: number;
  x2?: number;
  y2?: number;
  rotation?: number;
  opacity?: number;
  fill?: string;
  stroke?: string;
  strokeWidth?: number;
  text?: string;
  fontSize?: number;
  fontFamily?: string;
  fontWeight?: number;
  color?: string;
  points?: unknown;
  href?: string;
  backgroundColor?: string;
  strokeColor?: string;
  textColor?: string;
  [key: string]: unknown;
}

interface BoardDocument {
  version?: number;
  name?: string;
  width?: number;
  height?: number;
  items: BoardItem[];
  [key: string]: unknown;
}

function number(value: unknown, fallback = 0): number {
  return typeof value === 'number' && Number.isFinite(value) ? value : fallback;
}

function kindFor(type: string): VectorNode['kind'] {
  switch (type.toLowerCase()) {
    case 'rect':
    case 'rectangle': return 'rect';
    case 'ellipse': return 'ellipse';
    case 'polygon': return 'polygon';
    case 'line': return 'line';
    case 'arrow': return 'arrow';
    case 'freehand':
    case 'draw': return 'freehand';
    case 'sticky':
    case 'sticky-note':
    case 'note': return 'sticky';
    case 'text':
    case 'label': return 'text';
    case 'frame': return 'frame';
    case 'image': return 'image';
    default: return 'rect';
  }
}

function normalizePoints(value: unknown): Array<{ x: number; y: number }> {
  if (!Array.isArray(value)) return [];
  return value.flatMap((point) => {
    if (Array.isArray(point) && point.length >= 2) return [{ x: number(point[0]), y: number(point[1]) }];
    if (point && typeof point === 'object') return [{ x: number((point as { x?: unknown }).x), y: number((point as { y?: unknown }).y) }];
    return [];
  });
}

function toVector(item: BoardItem, index: number): VectorNode {
  const kind = kindFor(item.type);
  const x = number(item.x, number(item.cx) - number(item.rx, number(item.width, 100) / 2));
  const y = number(item.y, number(item.cy) - number(item.ry, number(item.height, 100) / 2));
  const width = number(item.width, number(item.rx, 100) * 2);
  const height = number(item.height, number(item.ry, 100) * 2);
  const base = {
    id: item.id || `board-item-${index}`,
    x,
    y,
    width,
    height,
    rotation: item.rotation,
    opacity: item.opacity,
    zIndex: index,
    name: item.name,
    props: { __board: item },
  };
  const stroke = item.stroke ?? item.strokeColor;
  const fill = item.fill ?? item.backgroundColor;
  const points = Array.isArray(item.points) ? item.points : [];
  switch (kind) {
    case 'rect': return { ...base, kind, fill, stroke, strokeWidth: item.strokeWidth, radius: 8 };
    case 'ellipse': return { ...base, kind, fill, stroke, strokeWidth: item.strokeWidth };
    case 'polygon': return { ...base, kind, fill, stroke, strokeWidth: item.strokeWidth, points: normalizePoints(points) };
    case 'line':
    case 'arrow': return {
      ...base,
      kind,
      stroke,
      strokeWidth: item.strokeWidth,
      x1: number(item.x1, x),
      y1: number(item.y1, y),
      x2: number(item.x2, x + width),
      y2: number(item.y2, y + height),
      points: [{ x: number(item.x1, x), y: number(item.y1, y) }, { x: number(item.x2, x + width), y: number(item.y2, y + height) }],
      ...(kind === 'arrow' ? { endArrowhead: true, arrowheadSize: 12 } : {}),
    };
    case 'freehand': return { ...base, kind, fill: item.fill ?? '#172033', size: number(item.strokeWidth, 3), points: points as Array<{ x: number; y: number; pressure?: number }> };
    case 'sticky': return { ...base, kind, content: item.text ?? '', text: item.text, paperColor: fill ?? '#fef08a', color: fill, textColor: item.textColor ?? item.color, fontSize: item.fontSize };
    case 'text': return { ...base, kind, content: item.text ?? '', fontSize: number(item.fontSize, 18), fontWeight: item.fontWeight ?? 400, color: item.textColor ?? item.color ?? fill ?? '#172033', fontFamily: item.fontFamily };
    case 'frame': return { ...base, kind, title: item.name ?? item.text, children: [], fill, stroke, strokeWidth: item.strokeWidth };
    case 'image': return { ...base, kind, src: item.href ?? '' };
  }
}

function fromVector(vector: VectorNode, index: number): BoardItem {
  const original = (vector.props?.__board && typeof vector.props.__board === 'object' ? vector.props.__board : {}) as BoardItem;
  const item: BoardItem = {
    ...original,
    id: vector.id,
    type: vector.kind,
    name: vector.name ?? original.name,
    x: vector.x,
    y: vector.y,
    width: vector.width,
    height: vector.height,
    rotation: vector.rotation,
    opacity: vector.opacity,
  };
  if ('fill' in vector) item.fill = vector.fill;
  if ('stroke' in vector) item.stroke = vector.stroke;
  if ('strokeWidth' in vector) item.strokeWidth = vector.strokeWidth;
  if ('points' in vector && vector.points) item.points = vector.points;
  if (vector.kind === 'line' || vector.kind === 'arrow') {
    const points = vector.points ?? [{ x: vector.x, y: vector.y }, { x: vector.x + vector.width, y: vector.y + vector.height }];
    item.x1 = points[0].x;
    item.y1 = points[0].y;
    item.x2 = points[1].x;
    item.y2 = points[1].y;
  }
  if (vector.kind === 'ellipse') {
    item.cx = vector.x + vector.width / 2;
    item.cy = vector.y + vector.height / 2;
    item.rx = vector.width / 2;
    item.ry = vector.height / 2;
  }
  if (vector.kind === 'sticky') {
    item.text = vector.content ?? vector.text;
    item.backgroundColor = vector.paperColor ?? vector.color;
    item.textColor = vector.textColor;
    item.fontSize = vector.fontSize;
  }
  if (vector.kind === 'text') {
    item.text = vector.content;
    item.fontSize = vector.fontSize;
    item.fontWeight = Number(vector.fontWeight);
    item.fontFamily = vector.fontFamily;
    item.textColor = vector.color;
  }
  if (vector.kind === 'frame') item.name = vector.title ?? item.name;
  if (vector.kind === 'image') item.href = vector.src;
  void index;
  return item;
}

export function WhiteboardEditor({ artifact, comments, revision, api, readOnly = false, fitWidthOnLoad = false }: EditorProps) {
  const store = useStudioStore();
  const viewportRef = useRef<CanvasViewportHandle>(null);
  const documentRef = useRef<BoardDocument>({ items: [] });
  const sceneRef = useRef<CanvasScene>({ pages: [{ id: 'board', name: 'Board' }], activePageId: 'board', artboards: [], vectors: [], comments: [] });
  const historyRef = useRef<{ past: VectorNode[][]; future: VectorNode[][] }>({ past: [], future: [] });
  const didInitialFitRef = useRef<string | null>(null);
  const [scene, setScene] = useState(sceneRef.current);
  const [tool, setTool] = useState<CanvasTool>('select');
  const [stickyColor, setStickyColor] = useState(STICKY_COLORS[0]);
  const [selectedIds, setSelectedIds] = useState<string[]>([]);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState<string | null>(null);
  const [historyVersion, setHistoryVersion] = useState(0);
  const [boardName, setBoardName] = useState('Whiteboard');

  const visibleScene = useMemo(() => ({
    ...scene,
    comments: comments.map((comment) => ({
      id: comment.id,
      x: comment.anchor?.x ?? 40,
      y: comment.anchor?.y ?? 40,
      width: comment.anchor?.width,
      height: comment.anchor?.height,
      status: comment.status,
      body: comment.body,
      author: comment.author,
      pageId: 'board',
      selector: comment.anchor?.selector,
    })),
  }), [scene, comments]);

  const load = useCallback(async () => {
    setLoading(true);
    setError(null);
    try {
      const [metaSource, itemsSource] = await Promise.all([api.readFile(META_PATH), api.readFile(ITEMS_PATH)]);
      const meta = JSON.parse(metaSource) as { name?: string; width?: number; height?: number };
      const parsed = JSON.parse(itemsSource) as BoardDocument | BoardItem[];
      const doc: BoardDocument = Array.isArray(parsed) ? { items: parsed } : parsed;
      const vectors = (doc.items ?? []).map(toVector);
      const nextItems = vectors.map(fromVector);
      const unchanged = JSON.stringify(nextItems) === JSON.stringify(sceneRef.current.vectors.map(fromVector));
      documentRef.current = { ...doc, width: doc.width ?? meta.width, height: doc.height ?? meta.height, items: doc.items ?? [] };
      const nextScene: CanvasScene = { pages: [{ id: 'board', name: meta.name ?? 'Board' }], activePageId: 'board', artboards: [], vectors, comments: [] };
      setBoardName(meta.name ?? doc.name ?? 'Whiteboard');
      if (!unchanged) {
        sceneRef.current = nextScene;
        setScene(nextScene);
        setSelectedIds([]);
        historyRef.current = { past: [], future: [] };
        setHistoryVersion((version) => version + 1);
      }
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : String(cause));
    } finally {
      setLoading(false);
    }
  }, [api]);

  useEffect(() => { void load(); }, [load, artifact.id, revision]);
  useEffect(() => { sceneRef.current = scene; }, [scene]);
  useEffect(() => {
    if (!fitWidthOnLoad || loading || scene.vectors.length === 0) return;
    if (didInitialFitRef.current === artifact.id) return;
    didInitialFitRef.current = artifact.id;
    const handle = requestAnimationFrame(() => {
      viewportRef.current?.zoomToFitWidth(48);
    });
    return () => cancelAnimationFrame(handle);
  }, [fitWidthOnLoad, loading, scene.vectors.length, artifact.id]);

  const persist = async (vectors: VectorNode[]) => {
    if (readOnly) return;
    const nextDocument = { ...documentRef.current, items: vectors.map(fromVector) };
    documentRef.current = nextDocument;
    await api.setData(ITEMS_PATH, nextDocument);
  };

  const applyVectors = async (nextVectors: VectorNode[], recordHistory = true) => {
    if (readOnly) return;
    if (recordHistory) {
      historyRef.current.past.push(sceneRef.current.vectors.map((vector) => structuredClone(vector)));
      if (historyRef.current.past.length > 100) historyRef.current.past.shift();
      historyRef.current.future = [];
    }
    const nextScene = { ...sceneRef.current, vectors: nextVectors };
    sceneRef.current = nextScene;
    setScene(nextScene);
    setHistoryVersion((version) => version + 1);
    try {
      await persist(nextVectors);
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : String(cause));
    }
  };

  const commit = async (patch: CanvasCommitPatch) => {
    if (readOnly) return;
    if (patch.comments?.length) {
      for (const pin of patch.comments) {
        const body = window.prompt('Comment', 'New note')?.trim() || 'New note';
        try {
          await api.addComment(body, { x: pin.x, y: pin.y, summary: pin.selector });
          await store.refreshComments();
          store.setDrawer('comments', true);
        } catch (cause) {
          setError(cause instanceof Error ? cause.message : String(cause));
        }
      }
      return;
    }
    let vectors = sceneRef.current.vectors.map((vector) => patch.vectors?.find((item) => item.id === vector.id) ?? vector);
    for (const vector of patch.vectors ?? []) {
      if (!vectors.some((item) => item.id === vector.id)) {
        vectors.push(vector.kind === 'sticky' ? { ...vector, paperColor: stickyColor, color: stickyColor } : vector);
      }
    }
    if (patch.deletedVectorIds?.length) vectors = vectors.filter((vector) => !patch.deletedVectorIds?.includes(vector.id));
    await applyVectors(vectors);
  };

  const undo = async () => {
    if (readOnly) return;
    const previous = historyRef.current.past.pop();
    if (!previous) return;
    historyRef.current.future.push(sceneRef.current.vectors.map((vector) => structuredClone(vector)));
    await applyVectors(previous, false);
  };

  const redo = async () => {
    if (readOnly) return;
    const next = historyRef.current.future.pop();
    if (!next) return;
    historyRef.current.past.push(sceneRef.current.vectors.map((vector) => structuredClone(vector)));
    await applyVectors(next, false);
  };

  const deleteSelected = async () => {
    if (readOnly || !selectedIds.length) return;
    const vectors = sceneRef.current.vectors.filter((vector) => !selectedIds.includes(vector.id));
    setSelectedIds([]);
    viewportRef.current?.setSelection([]);
    await applyVectors(vectors);
  };

  return (
    <div className="editor-layout whiteboard-editor">
      <div className="editor-canvas-region">
        <div className="whiteboard-label"><span className="status-dot" /><strong>{boardName}</strong><span>{scene.vectors.length} objects</span></div>
        {readOnly ? (
          <div className="canvas-toolbar canvas-toolbar-readonly" role="toolbar" aria-label="View controls">
            <div className="canvas-toolbar-group">
              <IconButton label="Zoom to fit" onClick={() => viewportRef.current?.zoomToFit(64)}><Maximize size={17} aria-hidden="true" /></IconButton>
            </div>
          </div>
        ) : (
          <CanvasToolbar
            tool={tool}
            onToolChange={setTool}
            onZoomToFit={() => viewportRef.current?.zoomToFit(64)}
            stickyColor={stickyColor}
            onStickyColorChange={setStickyColor}
            actions={(
              <>
                <IconButton label="Undo" onClick={() => void undo()} disabled={!historyRef.current.past.length}><Undo2 size={17} aria-hidden="true" /></IconButton>
                <IconButton label="Redo" onClick={() => void redo()} disabled={!historyRef.current.future.length}><Redo2 size={17} aria-hidden="true" /></IconButton>
                <IconButton label="Delete selected" onClick={() => void deleteSelected()} disabled={!selectedIds.length}><Trash2 size={16} aria-hidden="true" /></IconButton>
                <IconButton label="Export SVG" onClick={() => void api.exportArtifact('svg').then((result) => { if (result.downloadUrl) window.location.href = result.downloadUrl; }).catch((cause: unknown) => setError(String(cause)))}><Download size={16} aria-hidden="true" /></IconButton>
              </>
            )}
          />
        )}
        <span className="history-counter" aria-hidden="true">{historyVersion}</span>
        {loading ? <div className="canvas-loading"><Spinner label="Loading whiteboard" /></div> : null}
        {error ? <div className="canvas-error" role="alert">{error}</div> : null}
        <CanvasViewport
          ref={viewportRef}
          scene={visibleScene}
          tool={readOnly ? 'pan' : tool}
          readOnly={readOnly}
          gridSize={24}
          onSelectionChange={readOnly ? undefined : setSelectedIds}
          onCommit={readOnly ? undefined : (patch) => { void commit(patch); }}
          onCommentClick={readOnly ? undefined : () => { store.setDrawer('comments', true); }}
        />
        {!readOnly ? <div className="canvas-hint">Every gesture is committed to <code>db/board/items.json</code> · Double-click text to edit · Delete removes selection</div> : null}
      </div>
      {!readOnly ? (
        <aside className="whiteboard-export-rail">
          <Button variant="secondary" size="sm" onClick={() => void api.exportArtifact('png').then((result) => { if (result.downloadUrl) window.location.href = result.downloadUrl; }).catch((cause: unknown) => setError(String(cause)))}>PNG</Button>
          <Button variant="ghost" size="sm" className={cx(tool === 'select' && 'is-active')} onClick={() => setTool('select')}>Select</Button>
        </aside>
      ) : null}
    </div>
  );
}
