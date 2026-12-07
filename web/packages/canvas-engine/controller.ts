import { Application, Container, Graphics, Sprite, Text, Texture, type TextStyleFontWeight } from 'pixi.js';
import { getStroke } from 'perfect-freehand';
import {
  applyResizeHandle,
  getArrowGeometry,
  getArrowheadTriangle,
  getLineEndpoints,
  getNodeBounds,
  getVectorBounds,
  nodeContainsPoint,
  normalizeFreehandPoint,
  normalizeRect,
  rectContainsPoint,
  rectFromPoints,
  resizeHandleAt,
  resizeVectorNode,
  unionRects,
} from './geometry';
import { ImageResourceCache } from './imageCache';
import { computeSnap } from './snap';
import { SpatialIndex } from './spatial';
import type {
  ArrowNode,
  ArtboardNode,
  CameraState,
  CanvasCommitPatch,
  CanvasControllerCallbacks,
  CanvasGesture,
  CanvasScene,
  CanvasTool,
  CommentPin,
  FrameNode,
  FreehandNode,
  ImageNode,
  LineNode,
  Point,
  PolygonNode,
  Rect,
  ResizeHandle,
  SceneNode,
  SnapGuide,
  StickyNode,
  TextNode,
  VectorNode,
} from './types';

const MIN_ZOOM = 0.05;
const MAX_ZOOM = 8;
const WHEEL_ZOOM_SPEED = 0.01;
// A mouse-wheel notch reports ~100px while a trackpad pinch reports a few px per event,
// so each event is capped to keep one notch at ~10% without slowing pinches.
const MAX_WHEEL_ZOOM_DELTA = 10;
const DEFAULT_GRID_SIZE = 32;

interface CanvasControllerOptions extends CanvasControllerCallbacks {
  scene?: CanvasScene;
  tool?: CanvasTool;
  camera?: CameraState;
  gridSize?: number;
  snapThreshold?: number;
  readOnly?: boolean;
}

interface SpatialSceneEntry {
  id: string;
  nodeId: string;
  kind: 'artboard' | 'vector';
  node: SceneNode;
  zIndex?: number;
}

interface DisplayRecord {
  node: SceneNode;
  kind: 'artboard' | 'vector';
  container: Container;
}

type GestureState =
  | { type: 'pan'; pointerId: number; startScreen: Point; startCamera: CameraState }
  | {
      type: 'marquee';
      pointerId: number;
      startWorld: Point;
      currentWorld: Point;
      baseSelection: Set<string>;
    }
  | {
      type: 'drag';
      pointerId: number;
      startWorld: Point;
      originals: Map<string, { node: SceneNode; x: number; y: number }>;
      primaryOriginal: Rect;
      changed: boolean;
    }
  | {
      type: 'resize';
      pointerId: number;
      startWorld: Point;
      nodeId: string;
      kind: 'artboard' | 'vector';
      handle: ResizeHandle;
      original: Rect;
      originalNode: SceneNode;
      changed: boolean;
    }
  | {
      type: 'draw';
      pointerId: number;
      tool: CanvasTool;
      startWorld: Point;
      currentWorld: Point;
      pressure: number;
      preview: VectorNode | null;
    }
  | { type: 'comment'; pointerId: number; world: Point };

interface ParsedColor {
  color: number;
  alpha: number;
}

function clamp(value: number, min: number, max: number): number {
  return Math.max(min, Math.min(max, value));
}

function parseColor(value: string | undefined, fallback = 0x111827): ParsedColor {
  if (!value) return { color: fallback, alpha: 1 };
  const input = value.trim().toLowerCase();
  if (input.startsWith('#')) {
    const hex = input.slice(1);
    if (hex.length === 3 || hex.length === 4) {
      const expanded = hex
        .split('')
        .map((character) => character + character)
        .join('');
      return {
        color: Number.parseInt(expanded.slice(0, 6), 16),
        alpha: expanded.length === 8 ? Number.parseInt(expanded.slice(6, 8), 16) / 255 : 1,
      };
    }
    if (hex.length === 6 || hex.length === 8) {
      return {
        color: Number.parseInt(hex.slice(0, 6), 16),
        alpha: hex.length === 8 ? Number.parseInt(hex.slice(6, 8), 16) / 255 : 1,
      };
    }
  }
  const rgb = input.match(/^rgba?\(([^)]+)\)$/);
  if (rgb) {
    const parts = rgb[1].split(',').map((part) => Number.parseFloat(part.trim()));
    if (parts.length >= 3 && parts.slice(0, 3).every(Number.isFinite)) {
      return {
        color: (clamp(parts[0], 0, 255) << 16) | (clamp(parts[1], 0, 255) << 8) | clamp(parts[2], 0, 255),
        alpha: parts.length >= 4 && Number.isFinite(parts[3]) ? clamp(parts[3], 0, 1) : 1,
      };
    }
  }
  const named: Record<string, number> = {
    black: 0x000000,
    white: 0xffffff,
    red: 0xef4444,
    green: 0x22c55e,
    blue: 0x3b82f6,
    yellow: 0xfacc15,
    transparent: 0x000000,
  };
  return { color: named[input] ?? fallback, alpha: input === 'transparent' ? 0 : 1 };
}

function clonePoint<T>(point: T): T {
  return Array.isArray(point) ? ([...point] as T) : ({ ...point } as T);
}

function cloneArtboard(artboard: ArtboardNode): ArtboardNode {
  const copy = { ...artboard };
  if (artboard.props) copy.props = { ...artboard.props };
  return copy;
}

function cloneVector(vector: VectorNode): VectorNode {
  const copy = { ...vector } as VectorNode;
  if ('points' in vector && vector.points) {
    (copy as typeof vector).points = vector.points.map(clonePoint) as typeof vector.points;
  }
  if (vector.props) copy.props = { ...vector.props };
  if (vector.kind === 'frame') (copy as FrameNode).children = [...vector.children];
  return copy;
}

function cloneScene(scene: CanvasScene): CanvasScene {
  return {
    pages: scene.pages.map((page) => {
      const copy = { ...page };
      if (page.props) copy.props = { ...page.props };
      if (page.artboardIds) copy.artboardIds = [...page.artboardIds];
      return copy;
    }),
    activePageId: scene.activePageId,
    artboards: scene.artboards.map(cloneArtboard),
    vectors: scene.vectors.map(cloneVector),
    comments: scene.comments.map((comment) => {
      const copy = { ...comment };
      if (comment.props) copy.props = { ...comment.props };
      return copy;
    }),
  };
}

function emptyScene(): CanvasScene {
  return { pages: [], activePageId: '', artboards: [], vectors: [], comments: [] };
}

function cloneNode(node: SceneNode): SceneNode {
  return node.kind === 'artboard' ? cloneArtboard(node) : cloneVector(node);
}

function makeId(prefix: string): string {
  if (typeof crypto !== 'undefined' && 'randomUUID' in crypto) {
    return `${prefix}-${crypto.randomUUID()}`;
  }
  return `${prefix}-${Date.now().toString(36)}-${Math.random().toString(36).slice(2, 9)}`;
}

function displayOrigin(node: SceneNode): Point {
  if (node.kind === 'artboard') return { x: node.x, y: node.y };
  const bounds = getVectorBounds(node, false);
  return { x: bounds.x, y: bounds.y };
}

function localPoint(point: Point, origin: Point): Point {
  return { x: point.x - origin.x, y: point.y - origin.y };
}

function linePoints(node: LineNode | ArrowNode, origin: Point): [Point, Point] {
  const [start, end] = getLineEndpoints(node);
  return [localPoint(start, origin), localPoint(end, origin)];
}

function strokeOptions(node: { stroke?: string; strokeWidth?: number; opacity?: number }) {
  const stroke = parseColor(node.stroke, 0x111827);
  return {
    width: node.strokeWidth ?? 1,
    color: stroke.color,
    alpha: stroke.alpha * (node.opacity ?? 1),
    join: 'round' as const,
    cap: 'round' as const,
  };
}

function fillOptions(node: { fill?: string; opacity?: number }, fallback: number) {
  const fill = parseColor(node.fill, fallback);
  return { color: fill.color, alpha: fill.alpha * (node.opacity ?? 1) };
}

/**
 * Imperative PixiJS canvas controller. All pointer mutations stay in this
 * class; React only receives one commit when a gesture finishes.
 */
export class CanvasController {
  private readonly host: HTMLElement;
  private readonly callbacks: CanvasControllerCallbacks;
  private readonly gridSize: number;
  private readonly snapThreshold: number;
  private scene: CanvasScene;
  private tool: CanvasTool;
  private readOnly: boolean;
  private camera: CameraState;
  private selection = new Set<string>();

  private app: Application | null = null;
  private fallbackCanvas: HTMLCanvasElement | null = null;
  private fallbackContext: CanvasRenderingContext2D | null = null;
  private fallbackImages = new Map<string, HTMLImageElement>();
  private readonly imageTextures = new ImageResourceCache<Texture>(loadImageTexture, (texture) => texture.destroy(true));
  private content: Container | null = null;
  private grid: Graphics | null = null;
  private selectionGraphics: Graphics | null = null;
  private previewContainer: Container | null = null;
  private readonly artboardDisplays = new Map<string, DisplayRecord>();
  private readonly vectorDisplays = new Map<string, DisplayRecord>();
  private spatial = new SpatialIndex<SpatialSceneEntry>(
    [],
    (entry) => getNodeBounds(entry.node),
    (entry, point) => nodeContainsPoint(entry.node, point, 1 / this.camera.zoom),
  );

  private gesture: GestureState | null = null;
  private spacePressed = false;
  private renderHandle = 0;
  private cameraDirty = true;
  private destroyed = false;
  private resizeObserver: ResizeObserver | null = null;
  private zoomEndTimer: ReturnType<typeof setTimeout> | null = null;
  private textEditor: { id: string; element: HTMLTextAreaElement; original: string } | null = null;

  constructor(host: HTMLElement, options: CanvasControllerOptions = {}) {
    this.host = host;
    this.callbacks = options;
    this.scene = cloneScene(options.scene ?? emptyScene());
    this.tool = options.tool ?? 'select';
    this.readOnly = Boolean(options.readOnly);
    this.camera = {
      x: Number.isFinite(options.camera?.x) ? options.camera!.x : 0,
      y: Number.isFinite(options.camera?.y) ? options.camera!.y : 0,
      zoom: clamp(Number.isFinite(options.camera?.zoom) ? options.camera!.zoom : 1, MIN_ZOOM, MAX_ZOOM),
    };
    this.gridSize = Math.max(4, options.gridSize ?? DEFAULT_GRID_SIZE);
    this.snapThreshold = Math.max(0, options.snapThreshold ?? 6);
    this.host.classList.add('canvas-engine-host');
  }

  async init(): Promise<void> {
    if (this.destroyed) return;
    this.attachEvents();
    try {
      if (typeof document === 'undefined') throw new Error('No document');
      const app = new Application();
      await app.init({
        width: Math.max(1, this.host.clientWidth),
        height: Math.max(1, this.host.clientHeight),
        backgroundAlpha: 0,
        antialias: true,
        autoDensity: true,
        autoStart: false,
        resolution: Math.min(typeof devicePixelRatio === 'number' ? devicePixelRatio : 1, 2),
        preference: 'webgl',
        powerPreference: 'high-performance',
      });
      if (this.destroyed) {
        app.destroy({ removeView: true }, { children: true });
        return;
      }
      this.app = app;
      app.canvas.classList.add('canvas-engine-canvas');
      app.canvas.style.width = '100%';
      app.canvas.style.height = '100%';
      app.canvas.style.display = 'block';
      app.canvas.style.touchAction = 'none';
      this.host.appendChild(app.canvas);
      this.grid = new Graphics();
      this.content = new Container();
      this.selectionGraphics = new Graphics();
      this.content.addChild(this.selectionGraphics);
      app.stage.addChild(this.grid, this.content);
    } catch {
      this.app = null;
      this.initCanvas2DFallback();
    }
    this.rebuildScene();
    this.observeResize();
    this.updateCursor();
    this.requestRender();
  }

  private initCanvas2DFallback(): void {
    if (typeof document === 'undefined') return;
    const canvas = document.createElement('canvas');
    canvas.className = 'canvas-engine-canvas canvas-engine-canvas-2d';
    canvas.style.width = '100%';
    canvas.style.height = '100%';
    canvas.style.display = 'block';
    canvas.style.touchAction = 'none';
    this.host.appendChild(canvas);
    this.fallbackCanvas = canvas;
    this.fallbackContext = canvas.getContext('2d');
    this.resizeFallback();
  }

  private observeResize(): void {
    if (typeof ResizeObserver === 'undefined') {
      window.addEventListener('resize', this.onResize);
      return;
    }
    this.resizeObserver = new ResizeObserver(() => this.onResize());
    this.resizeObserver.observe(this.host);
  }

  private readonly onResize = (): void => {
    if (this.destroyed) return;
    if (this.app) {
      this.app.renderer.resize(Math.max(1, this.host.clientWidth), Math.max(1, this.host.clientHeight));
    }
    this.resizeFallback();
    this.requestRender();
  };

  private resizeFallback(): void {
    if (!this.fallbackCanvas) return;
    const ratio = Math.min(typeof devicePixelRatio === 'number' ? devicePixelRatio : 1, 2);
    this.fallbackCanvas.width = Math.max(1, Math.round(this.host.clientWidth * ratio));
    this.fallbackCanvas.height = Math.max(1, Math.round(this.host.clientHeight * ratio));
  }

  private attachEvents(): void {
    this.host.addEventListener('pointerdown', this.onPointerDown);
    this.host.addEventListener('pointermove', this.onPointerMove);
    this.host.addEventListener('pointerup', this.onPointerUp);
    this.host.addEventListener('pointercancel', this.onPointerCancel);
    this.host.addEventListener('wheel', this.onWheel, { passive: false });
    this.host.addEventListener('dblclick', this.onDoubleClick);
    window.addEventListener('keydown', this.onKeyDown);
    window.addEventListener('keyup', this.onKeyUp);
    window.addEventListener('blur', this.onBlur);
  }

  private detachEvents(): void {
    this.host.removeEventListener('pointerdown', this.onPointerDown);
    this.host.removeEventListener('pointermove', this.onPointerMove);
    this.host.removeEventListener('pointerup', this.onPointerUp);
    this.host.removeEventListener('pointercancel', this.onPointerCancel);
    this.host.removeEventListener('wheel', this.onWheel);
    this.host.removeEventListener('dblclick', this.onDoubleClick);
    window.removeEventListener('keydown', this.onKeyDown);
    window.removeEventListener('keyup', this.onKeyUp);
    window.removeEventListener('blur', this.onBlur);
    window.removeEventListener('resize', this.onResize);
  }

  private readonly onKeyDown = (event: KeyboardEvent): void => {
    if (event.code === 'Space' && !this.isEditableTarget(event.target)) {
      this.spacePressed = true;
      this.updateCursor();
      event.preventDefault();
    }
    if (!this.readOnly && (event.key === 'Delete' || event.key === 'Backspace') && !this.isEditableTarget(event.target)) {
      this.deleteSelection();
      event.preventDefault();
    }
    if (event.key === 'Escape') {
      this.cancelGesture();
    }
    if (
      event.key === 'Enter' &&
      !event.metaKey && !event.ctrlKey && !event.altKey && !event.shiftKey &&
      !this.readOnly &&
      this.tool === 'select' &&
      !this.isEditableTarget(event.target) &&
      this.selection.size === 1
    ) {
      const id = [...this.selection][0];
      const node = this.scene.vectors.find((vector) => vector.id === id);
      if (node && (node.kind === 'sticky' || node.kind === 'text') && this.editText(id)) {
        event.preventDefault();
      }
    }
  };

  private readonly onKeyUp = (event: KeyboardEvent): void => {
    if (event.code === 'Space') {
      this.spacePressed = false;
      this.updateCursor();
    }
  };

  private readonly onBlur = (): void => {
    this.spacePressed = false;
    this.cancelGesture();
    this.updateCursor();
  };

  private isEditableTarget(target: EventTarget | null): boolean {
    if (!(target instanceof HTMLElement)) return false;
    return target.isContentEditable || ['INPUT', 'TEXTAREA', 'SELECT'].includes(target.tagName);
  }

  private screenPoint(event: PointerEvent | WheelEvent | MouseEvent): Point {
    const bounds = this.host.getBoundingClientRect();
    return { x: event.clientX - bounds.left, y: event.clientY - bounds.top };
  }

  private screenToWorld(point: Point): Point {
    return {
      x: (point.x - this.camera.x) / this.camera.zoom,
      y: (point.y - this.camera.y) / this.camera.zoom,
    };
  }

  private worldToScreen(point: Point): Point {
    return {
      x: point.x * this.camera.zoom + this.camera.x,
      y: point.y * this.camera.zoom + this.camera.y,
    };
  }

  private viewportWorld(): Rect {
    return {
      x: -this.camera.x / this.camera.zoom,
      y: -this.camera.y / this.camera.zoom,
      width: Math.max(1, this.host.clientWidth) / this.camera.zoom,
      height: Math.max(1, this.host.clientHeight) / this.camera.zoom,
    };
  }

  private capturePointer(pointerId: number): void {
    try {
      this.host.setPointerCapture(pointerId);
    } catch {
      // Pointer capture is unavailable in some embedded/headless environments.
    }
  }

  private releasePointer(pointerId: number): void {
    try {
      if (this.host.hasPointerCapture(pointerId)) this.host.releasePointerCapture(pointerId);
    } catch {
      // Best effort only.
    }
  }

  private setGesture(gesture: CanvasGesture | null): void {
    this.callbacks.onGestureChange?.(gesture);
    this.updateCursor();
  }

  private readonly onPointerDown = (event: PointerEvent): void => {
    if (this.destroyed || event.button > 1) return;
    if (this.textEditor) this.finishTextEdit(true);
    const screen = this.screenPoint(event);
    const world = this.screenToWorld(screen);
    this.capturePointer(event.pointerId);

    if (event.button === 1 || this.readOnly || this.tool === 'pan' || this.spacePressed) {
      if (this.readOnly && event.button !== 0 && event.button !== 1) return;
      event.preventDefault();
      this.gesture = {
        type: 'pan',
        pointerId: event.pointerId,
        startScreen: screen,
        startCamera: { ...this.camera },
      };
      this.setGesture({ type: 'pan', active: true });
      return;
    }
    if (event.button !== 0) return;

    if (this.tool === 'comment') {
      event.preventDefault();
      this.gesture = { type: 'comment', pointerId: event.pointerId, world };
      this.setGesture({ type: 'draw', active: true });
      return;
    }

    if (this.tool === 'select') {
      const selectedNodes = this.selectedNodes();
      const selectionBounds = unionRects(selectedNodes.map(getNodeBounds));
      const handle =
        selectionBounds && selectedNodes.length === 1
          ? resizeHandleAt(world, selectionBounds, this.camera.zoom)
          : null;
      if (handle && selectedNodes.length === 1) {
        const node = selectedNodes[0];
        if (!node.locked) {
          event.preventDefault();
          this.gesture = {
            type: 'resize',
            pointerId: event.pointerId,
            startWorld: world,
            nodeId: node.id,
            kind: node.kind === 'artboard' ? 'artboard' : 'vector',
            handle,
            original: getNodeBounds(node),
            originalNode: cloneNode(node),
            changed: false,
          };
          this.setGesture({ type: 'resize', active: true });
          return;
        }
      }

      const hit = this.spatial.hitTest(world);
      if (hit) {
        if (event.shiftKey) {
          if (this.selection.has(hit.nodeId)) this.selection.delete(hit.nodeId);
          else this.selection.add(hit.nodeId);
        } else if (!this.selection.has(hit.nodeId)) {
          this.selection.clear();
          this.selection.add(hit.nodeId);
        }
        this.emitSelection();
        if (this.selection.has(hit.nodeId) && !hit.node.locked) {
          const originals = new Map<string, { node: SceneNode; x: number; y: number }>();
          for (const id of this.selection) {
            const node = this.findNode(id);
            if (node) originals.set(id, { node, x: node.x, y: node.y });
          }
          const primary = this.findNode(hit.nodeId) ?? hit.node;
          this.gesture = {
            type: 'drag',
            pointerId: event.pointerId,
            startWorld: world,
            originals,
            primaryOriginal: getNodeBounds(primary),
            changed: false,
          };
          this.setGesture({ type: 'drag', active: true });
        }
      } else {
        if (!event.shiftKey) this.selection.clear();
        this.gesture = {
          type: 'marquee',
          pointerId: event.pointerId,
          startWorld: world,
          currentWorld: world,
          baseSelection: new Set(this.selection),
        };
        this.emitSelection();
        this.setGesture({ type: 'marquee', active: true });
      }
      this.requestRender();
      return;
    }

    event.preventDefault();
    const pressure = Number.isFinite(event.pressure) && event.pressure > 0 ? event.pressure : 0.5;
    const preview = this.createPreview(this.tool, world, pressure);
    this.gesture = {
      type: 'draw',
      pointerId: event.pointerId,
      tool: this.tool,
      startWorld: world,
      currentWorld: world,
      pressure,
      preview,
    };
    this.setGesture({ type: 'draw', active: true });
    this.requestRender();
  };

  private readonly onPointerMove = (event: PointerEvent): void => {
    if (this.destroyed) return;
    const screen = this.screenPoint(event);
    const world = this.screenToWorld(screen);
    const gesture = this.gesture;
    if (!gesture) {
      this.updateHoverCursor(world);
      return;
    }
    if (gesture.pointerId !== event.pointerId) return;

    switch (gesture.type) {
      case 'pan':
        this.camera = {
          ...gesture.startCamera,
          x: gesture.startCamera.x + screen.x - gesture.startScreen.x,
          y: gesture.startCamera.y + screen.y - gesture.startScreen.y,
        };
        this.cameraDirty = true;
        this.requestRender();
        break;
      case 'marquee':
        gesture.currentWorld = world;
        this.requestRender();
        break;
      case 'drag': {
        let dx = world.x - gesture.startWorld.x;
        let dy = world.y - gesture.startWorld.y;
        const staticRects = this.allNodes()
          .filter((node) => !this.selection.has(node.id))
          .map(getNodeBounds);
        const movingRect = {
          ...gesture.primaryOriginal,
          x: gesture.primaryOriginal.x + dx,
          y: gesture.primaryOriginal.y + dy,
        };
        const snap = computeSnap(movingRect, staticRects, this.snapThreshold / this.camera.zoom);
        dx += snap.dx;
        dy += snap.dy;
        this.activeSnapGuides = snap.guides;
        for (const [id, original] of gesture.originals) {
          const node = this.findNode(id);
          if (!node) continue;
          node.x = original.x + dx;
          node.y = original.y + dy;
          this.updateDisplayTransform(node);
        }
        gesture.changed = Math.abs(dx) > 1e-6 || Math.abs(dy) > 1e-6;
        this.requestRender();
        break;
      }
      case 'resize': {
        const delta = { x: world.x - gesture.startWorld.x, y: world.y - gesture.startWorld.y };
        const nextRect = applyResizeHandle(gesture.original, gesture.handle, delta);
        const node = this.findNode(gesture.nodeId);
        if (node) {
          if (node.kind === 'artboard') {
            node.x = nextRect.x;
            node.y = nextRect.y;
            node.width = nextRect.width;
            node.height = nextRect.height;
            this.updateDisplayTransform(node);
          } else {
            const resized = resizeVectorNode(node, nextRect);
            Object.assign(node, resized);
            this.redrawDisplay(node);
          }
          gesture.changed = true;
        }
        this.requestRender();
        break;
      }
      case 'draw':
        gesture.currentWorld = world;
        gesture.pressure = Number.isFinite(event.pressure) && event.pressure > 0 ? event.pressure : gesture.pressure;
        this.updateDrawingPreview(gesture, world);
        this.requestRender();
        break;
      case 'comment':
        gesture.world = world;
        break;
    }
  };

  private readonly onPointerUp = (event: PointerEvent): void => {
    const gesture = this.gesture;
    if (!gesture || gesture.pointerId !== event.pointerId) return;
    this.releasePointer(event.pointerId);
    this.gesture = null;
    this.activeSnapGuides = [];

    if (gesture.type === 'pan') {
      this.setGesture(null);
    } else if (gesture.type === 'marquee') {
      const marquee = rectFromPoints(gesture.startWorld, gesture.currentWorld);
      const hits = this.spatial.queryMarquee(marquee, 'intersects');
      if (!event.shiftKey) this.selection.clear();
      for (const hit of hits) this.selection.add(hit.nodeId);
      this.emitSelection();
      this.setGesture(null);
    } else if (gesture.type === 'drag' || gesture.type === 'resize') {
      this.rebuildSpatialIndex();
      if (gesture.changed) {
        const ids = gesture.type === 'drag' ? [...gesture.originals.keys()] : [gesture.nodeId];
        const patch: CanvasCommitPatch = {};
        const artboards = ids
          .map((id) => this.scene.artboards.find((artboard) => artboard.id === id))
          .filter((artboard): artboard is ArtboardNode => Boolean(artboard));
        const vectors = ids
          .map((id) => this.scene.vectors.find((vector) => vector.id === id))
          .filter((vector): vector is VectorNode => Boolean(vector));
        if (artboards.length) patch.artboards = artboards;
        if (vectors.length) patch.vectors = vectors;
        this.callbacks.onCommit?.(patch);
      }
      this.setGesture(null);
    } else if (gesture.type === 'comment') {
      const comment = this.createComment(gesture.world);
      this.scene.comments.push(comment);
      this.callbacks.onCommit?.({ comments: [comment] });
      this.setGesture(null);
    } else if (gesture.type === 'draw') {
      const node = this.finalizePreview(gesture);
      if (node) {
        this.scene.vectors.push(node);
        this.selection.clear();
        this.selection.add(node.id);
        this.emitSelection();
        this.callbacks.onCommit?.({ vectors: [node] });
      }
      this.destroyPreview();
      this.rebuildScene();
      this.setGesture(null);
      if (node && (node.kind === 'sticky' || node.kind === 'text')) {
        this.editText(node.id, { selectAll: true });
      }
    }
    this.requestRender();
  };

  private readonly onPointerCancel = (event: PointerEvent): void => {
    if (this.gesture?.pointerId !== event.pointerId) return;
    this.releasePointer(event.pointerId);
    this.cancelGesture();
  };

  private readonly onWheel = (event: WheelEvent): void => {
    if (this.destroyed) return;
    event.preventDefault();
    const screen = this.screenPoint(event);
    const unit = event.deltaMode === 1 ? 16 : event.deltaMode === 2 ? this.host.clientHeight : 1;
    if (event.ctrlKey || event.metaKey) {
      const delta = clamp(event.deltaY * unit, -MAX_WHEEL_ZOOM_DELTA, MAX_WHEEL_ZOOM_DELTA);
      this.zoomAt(screen, Math.exp(-delta * WHEEL_ZOOM_SPEED));
      this.callbacks.onGestureChange?.({ type: 'zoom', active: true });
      if (this.zoomEndTimer) clearTimeout(this.zoomEndTimer);
      this.zoomEndTimer = setTimeout(() => {
        this.callbacks.onGestureChange?.(null);
        this.zoomEndTimer = null;
      }, 140);
    } else {
      this.camera = {
        ...this.camera,
        x: this.camera.x - event.deltaX * unit,
        y: this.camera.y - event.deltaY * unit,
      };
      this.cameraDirty = true;
      this.requestRender();
    }
  };

  private readonly onDoubleClick = (event: MouseEvent): void => {
    const world = this.screenToWorld(this.screenPoint(event));
    if (!this.readOnly && this.tool === 'select' && !this.spacePressed) {
      const hit = this.spatial.hitTest(world);
      if (
        hit &&
        hit.kind === 'vector' &&
        (hit.node.kind === 'sticky' || hit.node.kind === 'text') &&
        this.editText(hit.nodeId)
      ) {
        event.preventDefault();
        return;
      }
    }
    const artboards = [...this.scene.artboards]
      .filter((artboard) => !artboard.hidden && rectContainsPoint(artboard, world))
      .sort((a, b) => (b.zIndex ?? 0) - (a.zIndex ?? 0));
    if (artboards[0]) this.callbacks.onDoubleClickArtboard?.(artboards[0]);
  };

  private updateHoverCursor(world: Point): void {
    if (this.readOnly) {
      this.host.style.cursor = 'grab';
      return;
    }
    if (this.tool !== 'select' || this.spacePressed) return;
    const selected = this.selectedNodes();
    const bounds = selected.length === 1 ? getNodeBounds(selected[0]) : null;
    const handle = bounds ? resizeHandleAt(world, bounds, this.camera.zoom) : null;
    if (handle) {
      this.host.style.cursor = handle === 'n' || handle === 's' ? 'ns-resize' : handle === 'e' || handle === 'w' ? 'ew-resize' : 'nwse-resize';
      return;
    }
    const hit = this.spatial.hitTest(world);
    this.host.style.cursor = hit ? (hit.node.locked ? 'not-allowed' : 'move') : 'default';
  }

  private updateCursor(): void {
    if (this.gesture?.type === 'pan') this.host.style.cursor = 'grabbing';
    else if (this.readOnly || this.tool === 'pan' || this.spacePressed) this.host.style.cursor = 'grab';
    else if (this.tool === 'select') this.host.style.cursor = 'default';
    else if (this.tool === 'text') this.host.style.cursor = 'text';
    else this.host.style.cursor = 'crosshair';
  }

  private createPreview(tool: CanvasTool, world: Point, pressure = 0.5): VectorNode | null {
    const id = makeId(tool);
    const base = { id, x: world.x, y: world.y, width: 0, height: 0, pageId: this.scene.activePageId };
    switch (tool) {
      case 'rect':
        return { ...base, kind: 'rect', width: 1, height: 1, fill: '#dbeafe', stroke: '#2563eb', strokeWidth: 2, radius: 4 };
      case 'ellipse':
        return { ...base, kind: 'ellipse', width: 1, height: 1, fill: '#ede9fe', stroke: '#7c3aed', strokeWidth: 2 };
      case 'polygon':
        return { ...base, kind: 'polygon', width: 1, height: 1, points: [{ x: world.x, y: world.y }], fill: '#fef3c7', stroke: '#d97706', strokeWidth: 2 };
      case 'line':
        return { ...base, kind: 'line', width: 1, height: 1, points: [world, { x: world.x + 1, y: world.y }], stroke: '#374151', strokeWidth: 2 };
      case 'arrow':
        return { ...base, kind: 'arrow', width: 1, height: 1, points: [world, { x: world.x + 1, y: world.y }], stroke: '#374151', strokeWidth: 2, arrowheadSize: 12 };
      case 'freehand':
        return { ...base, kind: 'freehand', width: 1, height: 1, points: [{ ...world, pressure }], fill: '#111827', size: 6, thinning: 0.45, smoothing: 0.5, streamline: 0.5 };
      case 'sticky':
        return { ...base, kind: 'sticky', width: 180, height: 140, content: '', paperColor: '#fde68a', textColor: '#78350f', fontSize: 16 };
      case 'text':
        return { ...base, kind: 'text', width: 240, height: 40, content: 'Text', fontSize: 24, fontWeight: 500, color: '#111827' };
      case 'frame':
        return { ...base, kind: 'frame', width: 320, height: 240, title: 'Frame', children: [], fill: '#ffffff', stroke: '#94a3b8', strokeWidth: 1 };
      default:
        return null;
    }
  }

  private updateDrawingPreview(
    gesture: Extract<GestureState, { type: 'draw' }>,
    world: Point,
  ): void {
    const node = gesture.preview;
    if (!node) return;
    const rect = rectFromPoints(gesture.startWorld, world);
    switch (node.kind) {
      case 'rect':
      case 'ellipse':
        node.x = rect.x;
        node.y = rect.y;
        node.width = Math.max(1, rect.width);
        node.height = Math.max(1, rect.height);
        break;
      case 'polygon':
        node.x = rect.x;
        node.y = rect.y;
        node.width = Math.max(1, rect.width);
        node.height = Math.max(1, rect.height);
        node.points = [
          { x: rect.x + rect.width / 2, y: rect.y },
          { x: rect.x + rect.width, y: rect.y + rect.height },
          { x: rect.x, y: rect.y + rect.height },
        ];
        break;
      case 'line':
      case 'arrow':
        node.x = rect.x;
        node.y = rect.y;
        node.width = rect.width;
        node.height = rect.height;
        node.points = [gesture.startWorld, world];
        break;
      case 'freehand': {
        const points = node.points.map(normalizeFreehandPoint);
        const last = points[points.length - 1];
        if (!last || Math.hypot(world.x - last.x, world.y - last.y) >= 1 / this.camera.zoom) {
          node.points.push({ ...world, pressure: clamp(gesture.pressure, 0, 1) });
        }
        const bounds = unionRects(
          node.points.map((point) => {
            const normalized = normalizeFreehandPoint(point);
            return { x: normalized.x, y: normalized.y, width: 0, height: 0 };
          }),
        );
        if (bounds) {
          node.x = bounds.x;
          node.y = bounds.y;
          node.width = bounds.width;
          node.height = bounds.height;
        }
        break;
      }
      default:
        break;
    }
    this.drawPreview(node);
  }

  private finalizePreview(gesture: Extract<GestureState, { type: 'draw' }>): VectorNode | null {
    let node = gesture.preview;
    if (!node) return null;
    const rect = rectFromPoints(gesture.startWorld, gesture.currentWorld);
    if (node.kind === 'freehand') {
      if (node.points.length < 2) return null;
      return node;
    }
    if (node.kind === 'sticky' || node.kind === 'text' || node.kind === 'frame') {
      node.x = gesture.startWorld.x;
      node.y = gesture.startWorld.y;
      return node;
    }
    if (rect.width * this.camera.zoom < 3 && rect.height * this.camera.zoom < 3) {
      if (node.kind === 'rect' || node.kind === 'ellipse') {
        node.width = 120;
        node.height = 90;
      } else if (node.kind === 'polygon') {
        node.width = 100;
        node.height = 100;
        node.points = [
          { x: node.x + 50, y: node.y },
          { x: node.x + 100, y: node.y + 100 },
          { x: node.x, y: node.y + 100 },
        ];
      } else {
        return null;
      }
    }
    if (node.kind === 'polygon' && node.points.length < 3) return null;
    node = { ...node };
    return node;
  }

  private createComment(world: Point): CommentPin {
    const artboard = [...this.scene.artboards]
      .filter((candidate) => !candidate.hidden && rectContainsPoint(candidate, world))
      .sort((a, b) => (b.zIndex ?? 0) - (a.zIndex ?? 0))[0];
    return {
      id: makeId('comment'),
      x: world.x,
      y: world.y,
      artboard: artboard?.id,
      status: 'open',
      body: '',
      author: 'You',
      pageId: this.scene.activePageId,
    };
  }

  editText(id: string, options: { selectAll?: boolean } = {}): boolean {
    if (this.destroyed || this.readOnly) return false;
    const node = this.scene.vectors.find((vector) => vector.id === id);
    if (!node || (node.kind !== 'sticky' && node.kind !== 'text') || node.locked || node.hidden) return false;
    if (this.textEditor) this.finishTextEdit(true);

    const element = document.createElement('textarea');
    element.className = 'canvas-engine-text-editor';
    element.setAttribute('aria-label', 'Edit text');
    element.spellcheck = false;
    element.rows = 1;
    element.value = node.kind === 'sticky' ? node.content ?? node.text ?? '' : node.content;
    const style = element.style;
    style.position = 'absolute';
    style.left = '0';
    style.top = '0';
    style.margin = '0';
    style.border = '0';
    style.outline = 'none';
    style.resize = 'none';
    style.overflow = 'hidden';
    style.background = 'transparent';
    style.boxSizing = 'border-box';
    style.whiteSpace = 'pre-wrap';
    style.overflowWrap = 'break-word';
    style.transformOrigin = '0 0';
    style.zIndex = '2';
    style.pointerEvents = 'auto';
    style.opacity = String(node.opacity ?? 1);
    this.host.appendChild(element);
    this.applyTextEditorStyle(element, node);

    const stop = (event: Event): void => event.stopPropagation();
    for (const type of ['pointerdown', 'pointermove', 'pointerup', 'dblclick', 'contextmenu']) {
      element.addEventListener(type, stop);
    }
    element.addEventListener('keydown', (event) => {
      if (event.isComposing || event.keyCode === 229) return;
      if (event.key === 'Escape' || (event.key === 'Enter' && (event.metaKey || event.ctrlKey))) {
        event.preventDefault();
        event.stopPropagation();
        this.finishTextEdit(true);
      }
    });
    element.addEventListener('blur', () => {
      if (typeof document.hasFocus === 'function' && !document.hasFocus()) return;
      this.finishTextEdit(true);
    });
    element.addEventListener('input', () => {
      const current = this.scene.vectors.find((vector) => vector.id === id);
      if (!current || current.kind !== 'text') return;
      element.style.height = 'auto';
      element.style.height = `${Math.max(current.height, element.scrollHeight)}px`;
    });

    this.textEditor = { id, element, original: element.value };
    this.selection.clear();
    this.selection.add(id);
    this.emitSelection();
    this.redrawDisplay(node);
    this.layoutTextEditor();
    element.focus({ preventScroll: true });
    if (options.selectAll) element.select();
    else element.setSelectionRange(element.value.length, element.value.length);
    this.requestRender();
    return true;
  }

  private applyTextEditorStyle(element: HTMLTextAreaElement, node: StickyNode | TextNode): void {
    const style = element.style;
    if (node.kind === 'sticky') {
      const fontSize = node.fontSize ?? 16;
      const color = node.textColor ?? '#78350f';
      style.fontFamily = 'Inter, system-ui, sans-serif';
      style.fontSize = `${fontSize}px`;
      style.fontWeight = '';
      style.lineHeight = `${fontSize * 1.35}px`;
      style.color = color;
      style.textAlign = 'left';
      style.padding = '12px';
      style.width = `${node.width}px`;
      style.height = `${node.height}px`;
      style.caretColor = color;
    } else {
      const color = node.color ?? '#111827';
      style.fontFamily = node.fontFamily ?? 'Inter, system-ui, sans-serif';
      style.fontSize = `${node.fontSize}px`;
      style.fontWeight = String(node.fontWeight);
      style.lineHeight = `${node.lineHeight ?? node.fontSize * 1.25}px`;
      style.color = color;
      style.textAlign = node.align ?? 'left';
      style.padding = '0';
      style.width = `${Math.max(20, node.width)}px`;
      element.style.height = 'auto';
      element.style.height = `${Math.max(node.height, element.scrollHeight)}px`;
      style.caretColor = color;
    }
  }

  private finishTextEdit(commit: boolean): void {
    const editor = this.textEditor;
    if (!editor) return;
    this.textEditor = null;
    const node = this.scene.vectors.find((vector) => vector.id === editor.id);
    let fit = 0;
    if (node?.kind === 'text') {
      editor.element.style.height = 'auto';
      const lineHeight = node.lineHeight ?? node.fontSize * 1.25;
      fit = Math.max(lineHeight, editor.element.scrollHeight);
    }
    const value = editor.element.value;
    editor.element.remove();

    if (commit && !this.readOnly && node && value !== editor.original) {
      if (node.kind === 'text' && value.trim() === '') {
        this.scene.vectors = this.scene.vectors.filter((vector) => vector.id !== node.id);
        for (const frame of this.scene.vectors) {
          if (frame.kind === 'frame') frame.children = frame.children.filter((child) => child !== node.id);
        }
        this.selection.delete(node.id);
        this.emitSelection();
        this.rebuildScene();
        this.callbacks.onCommit?.({ deletedVectorIds: [node.id] });
      } else {
        if (node.kind === 'sticky') {
          node.content = value;
          if ('text' in node) node.text = value;
        } else if (node.kind === 'text') {
          node.content = value;
          node.height = Math.max(node.height, fit);
        }
        this.redrawDisplay(node);
        this.rebuildSpatialIndex();
        this.callbacks.onCommit?.({ vectors: [node] });
      }
    } else if (node) {
      this.redrawDisplay(node);
    }
    this.requestRender();
  }

  private layoutTextEditor(): void {
    const editor = this.textEditor;
    if (!editor) return;
    const node = this.scene.vectors.find((vector) => vector.id === editor.id);
    if (!node) {
      this.finishTextEdit(false);
      return;
    }
    const origin = displayOrigin(node);
    const screen = this.worldToScreen(origin);
    editor.element.style.transform = `translate(${screen.x}px, ${screen.y}px) scale(${this.camera.zoom}) rotate(${node.rotation ?? 0}deg)`;
  }

  private deleteSelection(): void {
    if (this.readOnly || this.selection.size === 0) return;
    const vectorIds = new Set<string>();
    const artboardIds = new Set<string>();
    for (const id of this.selection) {
      if (this.scene.vectors.some((vector) => vector.id === id)) vectorIds.add(id);
      if (this.scene.artboards.some((artboard) => artboard.id === id)) artboardIds.add(id);
    }
    this.scene.vectors = this.scene.vectors.filter((vector) => !vectorIds.has(vector.id));
    this.scene.artboards = this.scene.artboards.filter((artboard) => !artboardIds.has(artboard.id));
    for (const frame of this.scene.vectors) {
      if (frame.kind === 'frame') {
        frame.children = frame.children.filter((id) => !vectorIds.has(id));
      }
    }
    this.selection.clear();
    this.emitSelection();
    this.rebuildScene();
    this.callbacks.onCommit?.({
      deletedVectorIds: [...vectorIds],
      deletedArtboardIds: [...artboardIds],
    });
    this.requestRender();
  }

  private cancelGesture(): void {
    if (!this.gesture) return;
    const gesture = this.gesture;
    this.gesture = null;
    if (gesture.type === 'draw') this.destroyPreview();
    if (gesture.type === 'pan') {
      this.camera = gesture.startCamera;
      this.cameraDirty = true;
    } else if (gesture.type === 'marquee') {
      this.selection = new Set(gesture.baseSelection);
      this.emitSelection();
    } else if (gesture.type === 'drag') {
      for (const [id, original] of gesture.originals) {
        const node = this.findNode(id);
        if (node) {
          node.x = original.x;
          node.y = original.y;
          this.updateDisplayTransform(node);
        }
      }
      this.rebuildSpatialIndex();
    } else if (gesture.type === 'resize') {
      const node = this.findNode(gesture.nodeId);
      if (node) {
        Object.assign(node, cloneNode(gesture.originalNode));
        this.redrawDisplay(node);
      }
      this.rebuildSpatialIndex();
    }
    this.activeSnapGuides = [];
    this.setGesture(null);
    this.requestRender();
  }

  private rebuildSpatialIndex(): void {
    const entries: SpatialSceneEntry[] = [
      ...this.scene.artboards
        .filter((artboard) => !artboard.hidden)
        .map((artboard) => ({
          id: `artboard:${artboard.id}`,
          nodeId: artboard.id,
          kind: 'artboard' as const,
          node: artboard,
          zIndex: artboard.zIndex,
        })),
      ...this.scene.vectors
        .filter((vector) => !vector.hidden)
        .map((vector) => ({
          id: `vector:${vector.id}`,
          nodeId: vector.id,
          kind: 'vector' as const,
          node: vector,
          zIndex: vector.zIndex,
        })),
    ];
    this.spatial = new SpatialIndex<SpatialSceneEntry>(
      entries,
      (entry) => getNodeBounds(entry.node),
      (entry, point) => nodeContainsPoint(entry.node, point, 1 / this.camera.zoom),
    );
  }

  private rebuildScene(): void {
    this.rebuildSpatialIndex();
    if (!this.content) return;
    for (const record of [...this.artboardDisplays.values(), ...this.vectorDisplays.values()]) {
      record.container.destroy({ children: true });
    }
    this.artboardDisplays.clear();
    this.vectorDisplays.clear();
    this.content.removeChildren();
    this.selectionGraphics = new Graphics();
    this.content.addChild(this.selectionGraphics);

    const artboards = [...this.scene.artboards].sort(
      (a, b) => (a.zIndex ?? 0) - (b.zIndex ?? 0),
    );
    const vectors = [...this.scene.vectors].sort(
      (a, b) => (a.zIndex ?? 0) - (b.zIndex ?? 0),
    );
    for (const artboard of artboards) {
      if (artboard.hidden) continue;
      const container = new Container();
      const record: DisplayRecord = { node: artboard, kind: 'artboard', container };
      this.artboardDisplays.set(artboard.id, record);
      this.content.addChild(container);
      this.drawDisplay(record);
    }
    for (const vector of vectors) {
      if (vector.hidden) continue;
      const container = new Container();
      const record: DisplayRecord = { node: vector, kind: 'vector', container };
      this.vectorDisplays.set(vector.id, record);
      this.content.addChild(container);
      this.drawDisplay(record);
    }
  }

  private drawDisplay(record: DisplayRecord): void {
    const { container, node } = record;
    container.removeChildren().forEach((child) => child.destroy({ children: true }));
    container.alpha = ('opacity' in node ? node.opacity : undefined) ?? 1;
    container.rotation = ((('rotation' in node ? node.rotation : undefined) ?? 0) * Math.PI) / 180;
    const origin = displayOrigin(node);
    container.position.set(origin.x, origin.y);
    if (node.kind === 'artboard') {
      this.drawArtboard(container, node);
      return;
    }
    const graphics = new Graphics();
    container.addChild(graphics);
    switch (node.kind) {
      case 'rect': {
        const width = Math.abs(node.width);
        const height = Math.abs(node.height);
        if (node.radius && node.radius > 0) graphics.roundRect(0, 0, width, height, node.radius);
        else graphics.rect(0, 0, width, height);
        if (node.fill) graphics.fill(fillOptions(node, 0xffffff));
        if (node.stroke) graphics.stroke(strokeOptions(node));
        break;
      }
      case 'ellipse':
        graphics.ellipse(Math.abs(node.width) / 2, Math.abs(node.height) / 2, Math.abs(node.width) / 2, Math.abs(node.height) / 2);
        if (node.fill) graphics.fill(fillOptions(node, 0xffffff));
        if (node.stroke) graphics.stroke(strokeOptions(node));
        break;
      case 'polygon':
        this.drawPolygon(graphics, node, origin);
        break;
      case 'line': {
        const [start, end] = linePoints(node, origin);
        graphics.moveTo(start.x, start.y).lineTo(end.x, end.y);
        graphics.stroke(strokeOptions({ ...node, stroke: node.stroke ?? '#111827' }));
        break;
      }
      case 'arrow':
        this.drawArrow(graphics, node, origin);
        break;
      case 'freehand':
        this.drawFreehand(graphics, node, origin);
        break;
      case 'sticky':
        this.drawSticky(container, node);
        break;
      case 'text':
        this.drawText(container, node);
        break;
      case 'image':
        this.drawImage(container, node);
        break;
      case 'frame':
        this.drawFrame(container, node);
        break;
    }
  }

  private redrawDisplay(node: SceneNode): void {
    const record =
      node.kind === 'artboard'
        ? this.artboardDisplays.get(node.id)
        : this.vectorDisplays.get(node.id);
    if (record) this.drawDisplay(record);
  }

  private updateDisplayTransform(node: SceneNode): void {
    const record =
      node.kind === 'artboard'
        ? this.artboardDisplays.get(node.id)
        : this.vectorDisplays.get(node.id);
    if (!record) return;
    const origin = displayOrigin(node);
    record.container.position.set(origin.x, origin.y);
    if (node.kind === 'artboard') {
      // Artboard dimensions affect the card, so redraw rather than only moving it.
      this.drawDisplay(record);
    }
  }

  private drawArtboard(container: Container, artboard: ArtboardNode): void {
    const graphics = new Graphics();
    graphics.roundRect(5, 7, artboard.width, artboard.height, 3).fill({ color: 0x0f172a, alpha: 0.08 });
    graphics.roundRect(0, 0, artboard.width, artboard.height, 3).fill(0xffffff);
    graphics.roundRect(0, 0, artboard.width, artboard.height, 3).stroke({
      width: 1 / this.camera.zoom,
      color: 0xcbd5e1,
      alpha: 1,
    });
    container.addChild(graphics);
    const label = new Text({
      text: `${artboard.title}  ${Math.round(artboard.width)}×${Math.round(artboard.height)}`,
      style: {
        fontFamily: 'Inter, system-ui, sans-serif',
        fontSize: Math.max(11, 11 / this.camera.zoom),
        fill: 0x64748b,
      },
    });
    label.position.set(0, -Math.max(20, 20 / this.camera.zoom));
    container.addChild(label);
  }

  private drawPolygon(graphics: Graphics, node: PolygonNode, origin: Point): void {
    if (node.points.length === 0) return;
    const flattened = node.points.flatMap((point) => {
      const local = localPoint(point, origin);
      return [local.x, local.y];
    });
    graphics.poly(flattened, true);
    if (node.fill) graphics.fill(fillOptions(node, 0xffffff));
    if (node.stroke) graphics.stroke(strokeOptions(node));
  }

  private resolveTargetBounds(id: string): Rect | undefined {
    const artboard = this.scene.artboards.find((candidate) => candidate.id === id && !candidate.hidden);
    if (artboard) return getNodeBounds(artboard);
    const vector = this.scene.vectors.find((candidate) => candidate.id === id && !candidate.hidden);
    return vector ? getNodeBounds(vector) : undefined;
  }

  private drawArrow(graphics: Graphics, node: ArrowNode, origin: Point): void {
    const geometry = getArrowGeometry(node, (id) => this.resolveTargetBounds(id));
    const points = geometry.points.map((point) => localPoint(point, origin));
    graphics.moveTo(points[0].x, points[0].y);
    for (const point of points.slice(1)) graphics.lineTo(point.x, point.y);
    graphics.stroke(strokeOptions({ ...node, stroke: node.stroke ?? '#111827' }));
    const size = node.arrowheadSize ?? Math.max(10, (node.strokeWidth ?? 2) * 5);
    if (node.endArrowhead !== false && points.length >= 2) {
      const triangle = getArrowheadTriangle(points[points.length - 2], points[points.length - 1], size);
      graphics.poly(triangle.flatMap((point) => [point.x, point.y]), true).fill(fillOptions({ fill: node.stroke ?? '#111827', opacity: node.opacity }, 0x111827));
    }
    if (node.startArrowhead && points.length >= 2) {
      const triangle = getArrowheadTriangle(points[1], points[0], size);
      graphics.poly(triangle.flatMap((point) => [point.x, point.y]), true).fill(fillOptions({ fill: node.stroke ?? '#111827', opacity: node.opacity }, 0x111827));
    }
  }

  private drawFreehand(graphics: Graphics, node: FreehandNode, origin: Point): void {
    if (node.points.length === 0) return;
    const input = node.points.map((point) => {
      const normalized = normalizeFreehandPoint(point);
      const local = localPoint(normalized, origin);
      return { x: local.x, y: local.y, pressure: normalized.pressure };
    });
    const outline = getStroke(input, {
      size: node.size ?? 8,
      thinning: node.thinning ?? 0.5,
      smoothing: node.smoothing ?? 0.5,
      streamline: node.streamline ?? 0.5,
      simulatePressure: node.simulatePressure ?? false,
      last: true,
    });
    if (outline.length >= 3) {
      graphics.poly(outline.flatMap(([x, y]) => [x, y]), true);
      graphics.fill(fillOptions({ fill: node.fill ?? node.stroke ?? '#111827', opacity: node.opacity }, 0x111827));
    } else if (input.length >= 2) {
      graphics.moveTo(input[0].x, input[0].y).lineTo(input[input.length - 1].x, input[input.length - 1].y);
      graphics.stroke(strokeOptions({ stroke: node.stroke ?? node.fill ?? '#111827', strokeWidth: node.size ?? 8, opacity: node.opacity }));
    }
  }

  private drawSticky(container: Container, node: StickyNode): void {
    const graphics = new Graphics();
    graphics.roundRect(4, 6, node.width, node.height, 3).fill({ color: 0x0f172a, alpha: 0.1 });
    graphics.roundRect(0, 0, node.width, node.height, 3).fill(parseColor(node.paperColor ?? node.color, 0xfde68a).color);
    container.addChild(graphics);
    if (this.textEditor?.id === node.id) return;
    const text = new Text({
      text: node.content ?? node.text ?? '',
      style: {
        fontFamily: 'Inter, system-ui, sans-serif',
        fontSize: node.fontSize ?? 16,
        fill: parseColor(node.textColor, 0x78350f).color,
        wordWrap: true,
        breakWords: true,
        wordWrapWidth: Math.max(20, node.width - 24),
        lineHeight: (node.fontSize ?? 16) * 1.35,
      },
    });
    text.position.set(12, 12);
    container.addChild(text);
  }

  private drawText(container: Container, node: TextNode): void {
    if (this.textEditor?.id === node.id) return;
    const text = new Text({
      text: node.content,
      style: {
        fontFamily: node.fontFamily ?? 'Inter, system-ui, sans-serif',
        fontSize: node.fontSize,
        fontWeight: node.fontWeight as TextStyleFontWeight,
        fill: parseColor(node.color, 0x111827).color,
        align: node.align ?? 'left',
        lineHeight: node.lineHeight ?? node.fontSize * 1.25,
        wordWrap: true,
        breakWords: true,
        wordWrapWidth: Math.max(20, node.width),
      },
    });
    container.addChild(text);
  }

  private drawImage(container: Container, node: ImageNode): void {
    const texture = this.imageTextures.get(node.src);
    if (!texture) {
      // Keep the slot visible while the image loads, and when it fails to load.
      container.addChild(
        new Graphics()
          .rect(0, 0, Math.max(1, node.width), Math.max(1, node.height))
          .fill({ color: 0xf1f5f9 })
          .stroke({ width: 1, color: 0xcbd5e1 }),
      );
      void this.imageTextures.request(node.src).then((loaded) => {
        if (loaded) this.redrawImages(node.src);
      });
      return;
    }
    const sprite = new Sprite(texture);
    sprite.width = Math.max(1, node.width);
    sprite.height = Math.max(1, node.height);
    container.addChild(sprite);
    if (node.borderRadius && node.borderRadius > 0) {
      const mask = new Graphics().roundRect(0, 0, node.width, node.height, node.borderRadius).fill(0xffffff);
      container.addChild(mask);
      sprite.mask = mask;
    }
  }

  /** Redraws the image nodes showing `src` once its texture has loaded. */
  private redrawImages(src: string): void {
    if (this.destroyed) return;
    for (const record of this.vectorDisplays.values()) {
      if (record.node.kind === 'image' && record.node.src === src && !record.container.destroyed) {
        this.drawDisplay(record);
      }
    }
    this.requestRender();
  }

  private drawFrame(container: Container, node: FrameNode): void {
    const graphics = new Graphics();
    if (node.fill) graphics.rect(0, 0, node.width, node.height).fill(parseColor(node.fill, 0xffffff).color);
    graphics.rect(0, 0, node.width, node.height).stroke({
      width: node.strokeWidth ?? 1,
      color: parseColor(node.stroke, 0x94a3b8).color,
      alpha: 1,
      join: 'round',
    });
    container.addChild(graphics);
    if (node.title) {
      const title = new Text({
        text: node.title,
        style: { fontFamily: 'Inter, system-ui, sans-serif', fontSize: 12, fill: 0x64748b },
      });
      title.position.set(0, -20);
      container.addChild(title);
    }
  }

  private drawPreview(node: VectorNode): void {
    if (!this.content) return;
    if (!this.previewContainer) {
      this.previewContainer = new Container();
      this.content.addChild(this.previewContainer);
    }
    this.previewContainer.removeChildren().forEach((child) => child.destroy({ children: true }));
    const record: DisplayRecord = { node, kind: 'vector', container: this.previewContainer };
    this.drawDisplay(record);
  }

  private destroyPreview(): void {
    if (!this.previewContainer) return;
    this.previewContainer.destroy({ children: true });
    this.previewContainer = null;
  }

  private allNodes(): SceneNode[] {
    return [...this.scene.artboards, ...this.scene.vectors];
  }

  private findNode(id: string): SceneNode | undefined {
    return this.scene.artboards.find((node) => node.id === id) ?? this.scene.vectors.find((node) => node.id === id);
  }

  private selectedNodes(): SceneNode[] {
    return [...this.selection].map((id) => this.findNode(id)).filter((node): node is SceneNode => Boolean(node));
  }

  private emitSelection(): void {
    this.callbacks.onSelectionChange?.([...this.selection]);
  }

  private activeSnapGuides: SnapGuide[] = [];

  private requestRender(): void {
    if (this.destroyed || this.renderHandle) return;
    this.renderHandle = requestAnimationFrame(() => {
      this.renderHandle = 0;
      this.renderFrame();
    });
  }

  private renderFrame(): void {
    if (this.destroyed) return;
    if (this.app) {
      this.content?.position.set(this.camera.x, this.camera.y);
      this.content?.scale.set(this.camera.zoom);
      this.drawGridPixi();
      this.drawSelectionPixi();
      this.app.render();
    } else {
      this.drawCanvas2D();
    }
    this.layoutTextEditor();
    if (this.cameraDirty) {
      this.cameraDirty = false;
      this.callbacks.onCameraChange?.({ ...this.camera });
    }
  }

  private drawGridPixi(): void {
    if (!this.grid) return;
    this.grid.clear();
    const width = Math.max(1, this.host.clientWidth);
    const height = Math.max(1, this.host.clientHeight);
    const viewport = this.viewportWorld();
    let step = this.gridSize;
    while (step * this.camera.zoom < 10) step *= 2;
    const startX = Math.floor(viewport.x / step) * step;
    const startY = Math.floor(viewport.y / step) * step;
    const endX = viewport.x + viewport.width;
    const endY = viewport.y + viewport.height;
    for (let x = startX; x <= endX; x += step) {
      const screen = this.worldToScreen({ x, y: 0 });
      this.grid.moveTo(screen.x, 0).lineTo(screen.x, height);
    }
    for (let y = startY; y <= endY; y += step) {
      const screen = this.worldToScreen({ x: 0, y });
      this.grid.moveTo(0, screen.y).lineTo(width, screen.y);
    }
    this.grid.stroke({ width: 1, color: 0x94a3b8, alpha: 0.16 });

    const majorStep = step * 5;
    const majorStartX = Math.floor(viewport.x / majorStep) * majorStep;
    const majorStartY = Math.floor(viewport.y / majorStep) * majorStep;
    for (let x = majorStartX; x <= endX; x += majorStep) {
      const screen = this.worldToScreen({ x, y: 0 });
      this.grid.moveTo(screen.x, 0).lineTo(screen.x, height);
    }
    for (let y = majorStartY; y <= endY; y += majorStep) {
      const screen = this.worldToScreen({ x: 0, y });
      this.grid.moveTo(0, screen.y).lineTo(width, screen.y);
    }
    this.grid.stroke({ width: 1, color: 0x64748b, alpha: 0.14 });
  }

  private drawSelectionPixi(): void {
    const graphics = this.selectionGraphics;
    if (!graphics) return;
    graphics.clear();
    const inverseZoom = 1 / this.camera.zoom;
    const selected = this.selectedNodes();
    for (const node of selected) {
      const bounds = getNodeBounds(node);
      graphics.rect(bounds.x, bounds.y, bounds.width, bounds.height).stroke({
        width: inverseZoom,
        color: 0x2563eb,
        alpha: 1,
      });
    }
    if (selected.length === 1) {
      const bounds = getNodeBounds(selected[0]);
      const size = 8 * inverseZoom;
      const handles = resizeHandlePositions(bounds);
      for (const handle of handles) {
        graphics.rect(handle.x - size / 2, handle.y - size / 2, size, size).fill(0xffffff).stroke({
          width: inverseZoom,
          color: 0x2563eb,
          alpha: 1,
        });
      }
    }
    if (this.gesture?.type === 'marquee') {
      const marquee = rectFromPoints(this.gesture.startWorld, this.gesture.currentWorld);
      graphics.rect(marquee.x, marquee.y, marquee.width, marquee.height).fill({ color: 0x2563eb, alpha: 0.08 }).stroke({
        width: inverseZoom,
        color: 0x2563eb,
        alpha: 0.9,
      });
    }
    for (const guide of this.activeSnapGuides) {
      if (guide.axis === 'x') {
        graphics.moveTo(guide.position, guide.from).lineTo(guide.position, guide.to);
      } else {
        graphics.moveTo(guide.from, guide.position).lineTo(guide.to, guide.position);
      }
      graphics.stroke({ width: inverseZoom, color: 0xec4899, alpha: 0.95 });
    }
  }

  private drawCanvas2D(): void {
    const context = this.fallbackContext;
    const canvas = this.fallbackCanvas;
    if (!context || !canvas) return;
    const ratio = canvas.width / Math.max(1, this.host.clientWidth);
    context.setTransform(ratio, 0, 0, ratio, 0, 0);
    context.clearRect(0, 0, this.host.clientWidth, this.host.clientHeight);
    this.drawGrid2D(context);
    context.save();
    context.translate(this.camera.x, this.camera.y);
    context.scale(this.camera.zoom, this.camera.zoom);
    for (const artboard of [...this.scene.artboards].sort((a, b) => (a.zIndex ?? 0) - (b.zIndex ?? 0))) {
      if (!artboard.hidden) this.drawArtboard2D(context, artboard);
    }
    for (const vector of [...this.scene.vectors].sort((a, b) => (a.zIndex ?? 0) - (b.zIndex ?? 0))) {
      if (!vector.hidden) this.drawVector2D(context, vector);
    }
    if (this.gesture?.type === 'draw' && this.gesture.preview) this.drawVector2D(context, this.gesture.preview);
    this.drawSelection2D(context);
    context.restore();
  }

  private drawGrid2D(context: CanvasRenderingContext2D): void {
    const width = this.host.clientWidth;
    const height = this.host.clientHeight;
    const viewport = this.viewportWorld();
    let step = this.gridSize;
    while (step * this.camera.zoom < 10) step *= 2;
    context.save();
    context.lineWidth = 1;
    context.strokeStyle = 'rgba(100, 116, 139, 0.14)';
    context.beginPath();
    for (let x = Math.floor(viewport.x / step) * step; x <= viewport.x + viewport.width; x += step) {
      const screen = this.worldToScreen({ x, y: 0 });
      context.moveTo(screen.x, 0);
      context.lineTo(screen.x, height);
    }
    for (let y = Math.floor(viewport.y / step) * step; y <= viewport.y + viewport.height; y += step) {
      const screen = this.worldToScreen({ x: 0, y });
      context.moveTo(0, screen.y);
      context.lineTo(width, screen.y);
    }
    context.stroke();
    context.restore();
  }

  private drawArtboard2D(context: CanvasRenderingContext2D, artboard: ArtboardNode): void {
    context.save();
    context.shadowColor = 'rgba(15, 23, 42, 0.10)';
    context.shadowBlur = 8;
    context.shadowOffsetY = 3;
    context.fillStyle = '#ffffff';
    context.fillRect(artboard.x, artboard.y, artboard.width, artboard.height);
    context.shadowColor = 'transparent';
    context.strokeStyle = '#cbd5e1';
    context.lineWidth = 1 / this.camera.zoom;
    context.strokeRect(artboard.x, artboard.y, artboard.width, artboard.height);
    context.fillStyle = '#64748b';
    context.font = `${Math.max(11, 11 / this.camera.zoom)}px Inter, system-ui, sans-serif`;
    context.fillText(`${artboard.title}  ${Math.round(artboard.width)}×${Math.round(artboard.height)}`, artboard.x, artboard.y - 8 / this.camera.zoom);
    context.restore();
  }

  private drawVector2D(context: CanvasRenderingContext2D, node: VectorNode): void {
    context.save();
    context.globalAlpha = node.opacity ?? 1;
    const stroke = 'stroke' in node ? node.stroke : undefined;
    const fill = 'fill' in node ? node.fill : undefined;
    context.lineWidth = 'strokeWidth' in node ? node.strokeWidth ?? 1 : 1;
    context.strokeStyle = stroke ?? '#111827';
    context.fillStyle = fill ?? '#111827';
    context.lineJoin = 'round';
    context.lineCap = 'round';
    switch (node.kind) {
      case 'rect':
        context.beginPath();
        context.roundRect(node.x, node.y, Math.abs(node.width), Math.abs(node.height), node.radius ?? 0);
        if (fill) context.fill();
        if (stroke) context.stroke();
        break;
      case 'ellipse':
        context.beginPath();
        context.ellipse(node.x + node.width / 2, node.y + node.height / 2, Math.abs(node.width) / 2, Math.abs(node.height) / 2, 0, 0, Math.PI * 2);
        if (fill) context.fill();
        if (stroke) context.stroke();
        break;
      case 'polygon':
        if (node.points.length) {
          context.beginPath();
          context.moveTo(node.points[0].x, node.points[0].y);
          for (const point of node.points.slice(1)) context.lineTo(point.x, point.y);
          context.closePath();
          if (fill) context.fill();
          if (stroke) context.stroke();
        }
        break;
      case 'line': {
        const [a, b] = getLineEndpoints(node);
        context.beginPath();
        context.moveTo(a.x, a.y);
        context.lineTo(b.x, b.y);
        context.stroke();
        break;
      }
      case 'arrow': {
        const geometry = getArrowGeometry(node, (id) => this.resolveTargetBounds(id));
        context.beginPath();
        context.moveTo(geometry.points[0].x, geometry.points[0].y);
        for (const point of geometry.points.slice(1)) context.lineTo(point.x, point.y);
        context.stroke();
        const size = node.arrowheadSize ?? 12;
        if (node.endArrowhead !== false) {
          const triangle = getArrowheadTriangle(geometry.points[geometry.points.length - 2], geometry.end, size);
          context.beginPath();
          context.moveTo(triangle[0].x, triangle[0].y);
          context.lineTo(triangle[1].x, triangle[1].y);
          context.lineTo(triangle[2].x, triangle[2].y);
          context.closePath();
          context.fill();
        }
        break;
      }
      case 'freehand': {
        const outline = getStroke(
          node.points.map((point) => {
            const normalized = normalizeFreehandPoint(point);
            return { x: normalized.x, y: normalized.y, pressure: normalized.pressure };
          }),
          { size: node.size ?? 8, thinning: node.thinning, smoothing: node.smoothing, streamline: node.streamline, simulatePressure: node.simulatePressure, last: true },
        );
        if (outline.length) {
          context.beginPath();
          context.moveTo(outline[0][0], outline[0][1]);
          for (const [x, y] of outline.slice(1)) context.lineTo(x, y);
          context.closePath();
          context.fillStyle = node.fill ?? node.stroke ?? '#111827';
          context.fill();
        }
        break;
      }
      case 'sticky':
        context.fillStyle = node.paperColor ?? node.color ?? '#fde68a';
        context.fillRect(node.x, node.y, node.width, node.height);
        if (this.textEditor?.id !== node.id) {
          context.fillStyle = node.textColor ?? '#78350f';
          context.font = `${node.fontSize ?? 16}px Inter, system-ui, sans-serif`;
          context.fillText(node.content ?? node.text ?? '', node.x + 12, node.y + 24, node.width - 24);
        }
        break;
      case 'text':
        if (this.textEditor?.id !== node.id) {
          context.fillStyle = node.color;
          context.font = `${node.fontWeight} ${node.fontSize}px ${node.fontFamily ?? 'Inter, system-ui, sans-serif'}`;
          context.textAlign = node.align ?? 'left';
          const textX = node.align === 'center' ? node.x + node.width / 2 : node.align === 'right' ? node.x + node.width : node.x;
          context.fillText(node.content, textX, node.y + node.fontSize);
        }
        break;
      case 'image':
        this.drawImage2D(context, node);
        break;
      case 'frame':
        if (node.fill) {
          context.fillStyle = node.fill;
          context.fillRect(node.x, node.y, node.width, node.height);
        }
        context.strokeStyle = node.stroke ?? '#94a3b8';
        context.strokeRect(node.x, node.y, node.width, node.height);
        context.fillStyle = '#64748b';
        context.font = '12px Inter, system-ui, sans-serif';
        context.fillText(node.title ?? 'Frame', node.x, node.y - 6 / this.camera.zoom);
        break;
    }
    context.restore();
  }

  private drawImage2D(context: CanvasRenderingContext2D, node: ImageNode): void {
    let image = this.fallbackImages.get(node.src);
    if (!image) {
      image = new Image();
      image.onload = () => this.requestRender();
      image.src = node.src;
      this.fallbackImages.set(node.src, image);
    }
    if (!image.complete || image.naturalWidth === 0) return;
    context.save();
    context.beginPath();
    context.roundRect(node.x, node.y, node.width, node.height, node.borderRadius ?? 0);
    context.clip();
    context.drawImage(image, node.x, node.y, node.width, node.height);
    context.restore();
  }

  private drawSelection2D(context: CanvasRenderingContext2D): void {
    const selected = this.selectedNodes();
    context.save();
    context.strokeStyle = '#2563eb';
    context.fillStyle = '#2563eb';
    context.lineWidth = 1 / this.camera.zoom;
    for (const node of selected) {
      const bounds = getNodeBounds(node);
      context.strokeRect(bounds.x, bounds.y, bounds.width, bounds.height);
    }
    if (selected.length === 1) {
      const size = 8 / this.camera.zoom;
      for (const handle of resizeHandlePositions(getNodeBounds(selected[0]))) {
        context.fillStyle = '#ffffff';
        context.fillRect(handle.x - size / 2, handle.y - size / 2, size, size);
        context.strokeRect(handle.x - size / 2, handle.y - size / 2, size, size);
      }
    }
    if (this.gesture?.type === 'marquee') {
      const marquee = rectFromPoints(this.gesture.startWorld, this.gesture.currentWorld);
      context.fillStyle = 'rgba(37, 99, 235, 0.08)';
      context.fillRect(marquee.x, marquee.y, marquee.width, marquee.height);
      context.strokeRect(marquee.x, marquee.y, marquee.width, marquee.height);
    }
    context.strokeStyle = '#ec4899';
    for (const guide of this.activeSnapGuides) {
      context.beginPath();
      if (guide.axis === 'x') {
        context.moveTo(guide.position, guide.from);
        context.lineTo(guide.position, guide.to);
      } else {
        context.moveTo(guide.from, guide.position);
        context.lineTo(guide.to, guide.position);
      }
      context.stroke();
    }
    context.restore();
  }

  setScene(scene: CanvasScene): void {
    if (this.destroyed) return;
    this.scene = cloneScene(scene);
    for (const id of [...this.selection]) {
      if (!this.findNode(id)) this.selection.delete(id);
    }
    this.rebuildScene();
    if (this.textEditor) {
      const node = this.scene.vectors.find((vector) => vector.id === this.textEditor?.id);
      if (!node || (node.kind !== 'sticky' && node.kind !== 'text')) {
        this.finishTextEdit(false);
      } else {
        this.applyTextEditorStyle(this.textEditor.element, node);
      }
    }
    this.requestRender();
  }

  setTool(tool: CanvasTool): void {
    if (this.textEditor && tool !== this.tool) this.finishTextEdit(true);
    this.tool = tool;
    this.updateCursor();
  }

  setReadOnly(readOnly: boolean): void {
    if (readOnly) this.finishTextEdit(false);
    this.readOnly = readOnly;
    if (readOnly) {
      if (this.gesture && this.gesture.type !== 'pan') {
        this.cancelGesture();
      }
      if (this.selection.size > 0) {
        this.selection.clear();
      }
    }
    this.updateCursor();
    this.requestRender();
  }

  setCamera(camera: CameraState): void {
    this.camera = {
      x: Number.isFinite(camera.x) ? camera.x : 0,
      y: Number.isFinite(camera.y) ? camera.y : 0,
      zoom: clamp(Number.isFinite(camera.zoom) ? camera.zoom : 1, MIN_ZOOM, MAX_ZOOM),
    };
    this.cameraDirty = true;
    this.requestRender();
  }

  getCamera(): CameraState {
    return { ...this.camera };
  }

  getScene(): CanvasScene {
    return cloneScene(this.scene);
  }

  getSelection(): string[] {
    return [...this.selection];
  }

  setSelection(ids: readonly string[]): void {
    if (this.readOnly) return;
    this.selection = new Set(ids.filter((id) => Boolean(this.findNode(id))));
    this.emitSelection();
    this.requestRender();
  }

  isInteracting(): boolean {
    return this.gesture !== null;
  }

  zoomAt(screenPoint: Point, factor: number): void {
    if (!Number.isFinite(factor) || factor <= 0) return;
    const world = this.screenToWorld(screenPoint);
    const zoom = clamp(this.camera.zoom * factor, MIN_ZOOM, MAX_ZOOM);
    this.camera = {
      zoom,
      x: screenPoint.x - world.x * zoom,
      y: screenPoint.y - world.y * zoom,
    };
    this.cameraDirty = true;
    this.requestRender();
  }

  zoomToFit(padding = 80): void {
    const bounds = unionRects(this.allNodes().filter((node) => !node.hidden).map(getNodeBounds));
    if (!bounds) {
      this.setCamera({ x: 0, y: 0, zoom: 1 });
      return;
    }
    this.focusRect(bounds, padding);
  }

  zoomToFitWidth(padding = 48): void {
    const bounds = unionRects(this.allNodes().filter((node) => !node.hidden).map(getNodeBounds));
    if (!bounds) {
      this.setCamera({ x: 0, y: 0, zoom: 1 });
      return;
    }
    const normalized = normalizeRect(bounds);
    const width = Math.max(1, this.host.clientWidth);
    const height = Math.max(1, this.host.clientHeight);
    const zoom = clamp((width - padding * 2) / Math.max(1, normalized.width), MIN_ZOOM, MAX_ZOOM);
    const scaledHeight = normalized.height * zoom;
    const x = width / 2 - (normalized.x + normalized.width / 2) * zoom;
    const y =
      scaledHeight <= height - padding * 2
        ? height / 2 - (normalized.y + normalized.height / 2) * zoom
        : padding - normalized.y * zoom;
    this.camera = { zoom, x, y };
    this.cameraDirty = true;
    this.requestRender();
  }

  focusRect(rect: Rect, padding = 80, targetZoom?: number): void {
    const normalized = normalizeRect(rect);
    const width = Math.max(1, this.host.clientWidth);
    const height = Math.max(1, this.host.clientHeight);
    const zoom = clamp(
      targetZoom ?? Math.min((width - padding * 2) / Math.max(1, normalized.width), (height - padding * 2) / Math.max(1, normalized.height)),
      MIN_ZOOM,
      MAX_ZOOM,
    );
    this.camera = {
      zoom,
      x: width / 2 - (normalized.x + normalized.width / 2) * zoom,
      y: height / 2 - (normalized.y + normalized.height / 2) * zoom,
    };
    this.cameraDirty = true;
    this.requestRender();
  }

  destroy(): void {
    if (this.destroyed) return;
    this.finishTextEdit(true);
    this.destroyed = true;
    if (this.renderHandle) cancelAnimationFrame(this.renderHandle);
    if (this.zoomEndTimer) clearTimeout(this.zoomEndTimer);
    this.renderHandle = 0;
    this.detachEvents();
    this.resizeObserver?.disconnect();
    this.resizeObserver = null;
    this.artboardDisplays.clear();
    this.vectorDisplays.clear();
    this.content = null;
    this.grid = null;
    this.selectionGraphics = null;
    this.previewContainer = null;
    // Release textures while the renderer that may hold their GPU copies still exists.
    this.imageTextures.clear();
    if (this.app) {
      this.app.destroy({ removeView: true }, { children: true });
      this.app = null;
    }
    this.fallbackCanvas?.remove();
    this.fallbackCanvas = null;
    this.fallbackContext = null;
    this.fallbackImages.clear();
    this.host.classList.remove('canvas-engine-host');
  }
}

/** Decodes an image element and wraps it in a texture; Pixi v8 cannot load a URL on demand. */
function loadImageTexture(src: string): Promise<Texture> {
  return new Promise((resolve, reject) => {
    const image = new Image();
    // WebGL refuses to upload cross-origin pixels without CORS; data and blob URLs need no request.
    if (!/^(data|blob):/i.test(src)) image.crossOrigin = 'anonymous';
    image.decoding = 'async';
    image.onload = () => resolve(Texture.from(image));
    image.onerror = () => reject(new Error(`image failed to load: ${src.slice(0, 120)}`));
    image.src = src;
  });
}

function resizeHandlePositions(rect: Rect): Point[] {
  const r = normalizeRect(rect);
  const midX = r.x + r.width / 2;
  const midY = r.y + r.height / 2;
  return [
    { x: r.x, y: r.y },
    { x: midX, y: r.y },
    { x: r.x + r.width, y: r.y },
    { x: r.x + r.width, y: midY },
    { x: r.x + r.width, y: r.y + r.height },
    { x: midX, y: r.y + r.height },
    { x: r.x, y: r.y + r.height },
    { x: r.x, y: midY },
  ];
}
