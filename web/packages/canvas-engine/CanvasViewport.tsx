import {
  forwardRef,
  useCallback,
  useEffect,
  useImperativeHandle,
  useLayoutEffect,
  useRef,
  type CSSProperties,
} from 'react';
import { MessageSquare, Play } from 'lucide-react';
import { CanvasController } from './controller';
import { rectsIntersect } from './geometry';
import { computeArtboardLOD } from './lod';
import type {
  ArtboardNode,
  CameraState,
  CanvasCommitPatch,
  CanvasControllerCallbacks,
  CanvasScene,
  CanvasTool,
  CommentPin,
  Rect,
} from './types';

export interface CanvasViewportHandle {
  setCamera: (camera: CameraState) => void;
  getCamera: () => CameraState;
  zoomToFit: (padding?: number) => void;
  zoomToFitWidth: (padding?: number) => void;
  focusRect: (rect: Rect, padding?: number, zoom?: number) => void;
  setSelection: (ids: readonly string[]) => void;
  getSelection: () => string[];
}

export interface CanvasViewportProps extends CanvasControllerCallbacks {
  scene: CanvasScene;
  tool?: CanvasTool;
  readOnly?: boolean;
  camera?: CameraState;
  className?: string;
  style?: CSSProperties;
  maxActiveIframes?: number;
  gridSize?: number;
  snapThreshold?: number;
  artboardUrl?: (artboard: ArtboardNode) => string;
  onFocusArtboard?: (artboard: ArtboardNode) => void;
  onPlayArtboard?: (artboard: ArtboardNode) => void;
  onCommentClick?: (comment: CommentPin) => void;
}

interface IframeEntry {
  artboardId: string;
  element: HTMLIFrameElement;
}

function setTransform(element: HTMLElement, x: number, y: number, zoom: number): void {
  element.style.transform = `translate3d(${x.toFixed(3)}px, ${y.toFixed(3)}px, 0) scale(${zoom.toFixed(5)})`;
}

function artboardVisible(artboard: ArtboardNode, viewport: Rect): boolean {
  return !artboard.hidden && rectsIntersect(artboard, viewport);
}

/**
 * React owns the layer structure; the controller and the rAF below own every
 * per-frame transform. Pan, zoom, drag and resize never set React state.
 */
export const CanvasViewport = forwardRef<CanvasViewportHandle, CanvasViewportProps>(
  function CanvasViewport(props, ref) {
    const {
      scene,
      tool = 'select',
      readOnly = false,
      camera,
      className,
      style,
      maxActiveIframes = 3,
      gridSize,
      snapThreshold,
      artboardUrl,
      onFocusArtboard,
      onPlayArtboard,
      onCommentClick,
      ...callbacks
    } = props;
    const rootRef = useRef<HTMLDivElement>(null);
    const pixiHostRef = useRef<HTMLDivElement>(null);
    const iframeLayerRef = useRef<HTMLDivElement>(null);
    const controllerRef = useRef<CanvasController | null>(null);
    const sceneRef = useRef(scene);
    const toolRef = useRef(tool);
    const readOnlyRef = useRef(readOnly);
    const cameraRef = useRef(camera);
    const callbacksRef = useRef(callbacks);
    const artboardUrlRef = useRef(artboardUrl);
    const maxActiveRef = useRef(maxActiveIframes);
    const titleRefs = useRef(new Map<string, HTMLDivElement>());
    const commentRefs = useRef(new Map<string, HTMLButtonElement>());
    const iframeEntries = useRef(new Map<string, IframeEntry>());
    const interactingRef = useRef(false);
    const focusHandlerRef = useRef(onFocusArtboard);
    const playHandlerRef = useRef(onPlayArtboard);
    const commentHandlerRef = useRef(onCommentClick);

    sceneRef.current = scene;
    toolRef.current = tool;
    readOnlyRef.current = readOnly;
    cameraRef.current = camera;
    callbacksRef.current = callbacks;
    artboardUrlRef.current = artboardUrl;
    maxActiveRef.current = maxActiveIframes;
    focusHandlerRef.current = onFocusArtboard;
    playHandlerRef.current = onPlayArtboard;
    commentHandlerRef.current = onCommentClick;

    const focusArtboard = useCallback((artboard: ArtboardNode) => {
      if (focusHandlerRef.current) focusHandlerRef.current(artboard);
      else controllerRef.current?.focusRect(artboard, 80);
    }, []);

    const playArtboard = useCallback((artboard: ArtboardNode) => {
      if (playHandlerRef.current) playHandlerRef.current(artboard);
      else if (focusHandlerRef.current) focusHandlerRef.current(artboard);
      else controllerRef.current?.focusRect(artboard, 80);
    }, []);

    useImperativeHandle(
      ref,
      () => ({
        setCamera: (nextCamera) => controllerRef.current?.setCamera(nextCamera),
        getCamera: () => controllerRef.current?.getCamera() ?? { x: 0, y: 0, zoom: 1 },
        zoomToFit: (padding) => controllerRef.current?.zoomToFit(padding),
        zoomToFitWidth: (padding) => controllerRef.current?.zoomToFitWidth(padding),
        focusRect: (rect, padding, zoom) => controllerRef.current?.focusRect(rect, padding, zoom),
        setSelection: (ids) => controllerRef.current?.setSelection(ids),
        getSelection: () => controllerRef.current?.getSelection() ?? [],
      }),
      [],
    );

    useLayoutEffect(() => {
      const host = pixiHostRef.current;
      const iframeLayer = iframeLayerRef.current;
      const root = rootRef.current;
      if (!host || !iframeLayer || !root) return;
      let disposed = false;
      let frameHandle = 0;
      const controller = new CanvasController(host, {
        scene: sceneRef.current,
        tool: toolRef.current,
        readOnly: readOnlyRef.current,
        camera: cameraRef.current,
        gridSize,
        snapThreshold,
        onCameraChange: (nextCamera) => callbacksRef.current.onCameraChange?.(nextCamera),
        onGestureChange: (gesture) => {
          interactingRef.current = Boolean(gesture?.active);
          root.dataset.interacting = interactingRef.current ? 'true' : 'false';
          iframeLayer.style.pointerEvents = 'none';
          for (const entry of iframeEntries.current.values()) {
            entry.element.style.pointerEvents = interactingRef.current ? 'none' : 'auto';
          }
          callbacksRef.current.onGestureChange?.(gesture);
        },
        onSelectionChange: (ids) => callbacksRef.current.onSelectionChange?.(ids),
        onCommit: (patch: CanvasCommitPatch) => callbacksRef.current.onCommit?.(patch),
        onDoubleClickArtboard: (artboard) => {
          if (playHandlerRef.current) playHandlerRef.current(artboard);
          else focusArtboard(artboard);
        },
      });
      controllerRef.current = controller;
      root.dataset.interacting = 'false';
      void controller.init();

      const reconcileIframes = () => {
        if (disposed) return;
        const currentScene = sceneRef.current;
        const currentCamera = controller.getCamera();
        const viewport: Rect = {
          x: -currentCamera.x / currentCamera.zoom,
          y: -currentCamera.y / currentCamera.zoom,
          width: Math.max(1, host.clientWidth) / currentCamera.zoom,
          height: Math.max(1, host.clientHeight) / currentCamera.zoom,
        };
        const lod = computeArtboardLOD(
          currentScene.artboards,
          viewport,
          currentCamera.zoom,
          controller.getSelection(),
          maxActiveRef.current,
        );
        const activeIds = new Set(lod.active.map((artboard) => artboard.id));
        for (const [id, entry] of iframeEntries.current) {
          if (!activeIds.has(id)) {
            entry.element.remove();
            iframeEntries.current.delete(id);
          }
        }
        for (const artboard of lod.active) {
          const nextSource = artboardUrlRef.current?.(artboard) ?? artboard.file;
          if (!nextSource) {
            const existing = iframeEntries.current.get(artboard.id);
            if (existing) {
              existing.element.remove();
              iframeEntries.current.delete(artboard.id);
            }
            continue;
          }
          let entry = iframeEntries.current.get(artboard.id);
          if (!entry) {
            const element = document.createElement('iframe');
            element.className = 'canvas-engine-artboard-iframe';
            element.title = artboard.title;
            element.setAttribute('data-artboard-id', artboard.id);
            element.setAttribute('sandbox', 'allow-scripts allow-forms allow-modals allow-popups allow-downloads');
            element.setAttribute('loading', 'lazy');
            element.tabIndex = -1;
            element.style.position = 'absolute';
            element.style.left = '0';
            element.style.top = '0';
            element.style.border = '0';
            element.style.background = '#ffffff';
            element.style.transformOrigin = '0 0';
            element.style.width = `${artboard.width}px`;
            element.style.height = `${artboard.height}px`;
            element.style.pointerEvents = interactingRef.current ? 'none' : 'auto';
            element.src = nextSource;
            iframeLayer.appendChild(element);
            entry = { artboardId: artboard.id, element };
            iframeEntries.current.set(artboard.id, entry);
          }
          if (entry.element.getAttribute('src') !== nextSource) entry.element.src = nextSource;
          entry.element.style.width = `${artboard.width}px`;
          entry.element.style.height = `${artboard.height}px`;
          setTransform(
            entry.element,
            artboard.x * currentCamera.zoom + currentCamera.x,
            artboard.y * currentCamera.zoom + currentCamera.y,
            currentCamera.zoom,
          );
          entry.element.style.pointerEvents = interactingRef.current ? 'none' : 'auto';
        }

        for (const artboard of currentScene.artboards) {
          const title = titleRefs.current.get(artboard.id);
          if (!title) continue;
          const visible = artboardVisible(artboard, viewport);
          title.style.display = visible ? 'flex' : 'none';
          if (visible) {
            title.style.transform = `translate3d(${(artboard.x * currentCamera.zoom + currentCamera.x).toFixed(3)}px, ${(artboard.y * currentCamera.zoom + currentCamera.y - 30).toFixed(3)}px, 0)`;
          }
        }
        for (const comment of currentScene.comments) {
          const pin = commentRefs.current.get(comment.id);
          if (!pin) continue;
          const point = {
            x: comment.x * currentCamera.zoom + currentCamera.x,
            y: comment.y * currentCamera.zoom + currentCamera.y,
          };
          const visible =
            point.x >= -40 &&
            point.y >= -40 &&
            point.x <= host.clientWidth + 40 &&
            point.y <= host.clientHeight + 40;
          pin.style.display = visible ? 'flex' : 'none';
          pin.style.transform = `translate3d(${point.x.toFixed(3)}px, ${point.y.toFixed(3)}px, 0)`;
        }
        frameHandle = requestAnimationFrame(reconcileIframes);
      };
      frameHandle = requestAnimationFrame(reconcileIframes);

      return () => {
        disposed = true;
        cancelAnimationFrame(frameHandle);
        controller.destroy();
        controllerRef.current = null;
        for (const entry of iframeEntries.current.values()) entry.element.remove();
        iframeEntries.current.clear();
        titleRefs.current.clear();
        commentRefs.current.clear();
      };
      // The controller is intentionally created once. Prop updates are applied below.
      // eslint-disable-next-line react-hooks/exhaustive-deps
    }, [focusArtboard]);

    useEffect(() => {
      controllerRef.current?.setScene(scene);
    }, [scene]);

    useEffect(() => {
      controllerRef.current?.setTool(tool);
    }, [tool]);

    useEffect(() => {
      controllerRef.current?.setReadOnly(readOnly);
    }, [readOnly]);

    useEffect(() => {
      if (camera) controllerRef.current?.setCamera(camera);
    }, [camera]);

    return (
      <div
        ref={rootRef}
        className={`canvas-engine-viewport ${className ?? ''}`}
        style={{
          position: 'relative',
          width: '100%',
          height: '100%',
          minHeight: 0,
          overflow: 'hidden',
          background: 'var(--background, #f8fafc)',
          ...style,
        }}
        data-interacting="false"
      >
        <div
          ref={pixiHostRef}
          className="canvas-engine-pixi-host"
          style={{ position: 'absolute', inset: 0 }}
        />
        <div
          ref={iframeLayerRef}
          className="canvas-engine-iframe-layer"
          style={{ position: 'absolute', inset: 0, overflow: 'hidden', pointerEvents: 'none' }}
        >
          {scene.artboards.map((artboard) => (
            <div
              key={`title-${artboard.id}`}
              ref={(element) => {
                if (element) titleRefs.current.set(artboard.id, element);
                else titleRefs.current.delete(artboard.id);
              }}
              className="canvas-engine-artboard-title"
              style={{
                position: 'absolute',
                left: 0,
                top: 0,
                display: 'none',
                alignItems: 'center',
                gap: 6,
                height: 24,
                padding: '0 6px 0 9px',
                borderRadius: 6,
                border: '1px solid var(--border, #e2e8f0)',
                background: 'var(--popover, #ffffff)',
                color: 'var(--muted-foreground, #64748b)',
                boxShadow: '0 1px 3px rgba(15, 23, 42, 0.08)',
                font: '500 11px/1 var(--font-sans, Inter, system-ui, sans-serif)',
                whiteSpace: 'nowrap',
                pointerEvents: 'auto',
                zIndex: 3,
              }}
            >
              <button
                type="button"
                onClick={(event) => {
                  event.stopPropagation();
                  focusArtboard(artboard);
                }}
                style={{
                  border: 0,
                  padding: 0,
                  background: 'transparent',
                  color: 'inherit',
                  font: 'inherit',
                  cursor: 'pointer',
                }}
              >
                {artboard.title}
              </button>
              <button
                type="button"
                aria-label={`Play ${artboard.title}`}
                onClick={(event) => {
                  event.stopPropagation();
                  playArtboard(artboard);
                }}
                style={{
                  display: 'grid',
                  placeItems: 'center',
                  width: 18,
                  height: 18,
                  padding: 0,
                  border: 0,
                  borderRadius: 4,
                  background: 'var(--secondary, #f1f5f9)',
                  color: 'inherit',
                  cursor: 'pointer',
                }}
              >
                <Play size={10} fill="currentColor" aria-hidden="true" />
              </button>
            </div>
          ))}
          {scene.comments.map((comment) => (
            <button
              key={`comment-${comment.id}`}
              ref={(element) => {
                if (element) commentRefs.current.set(comment.id, element);
                else commentRefs.current.delete(comment.id);
              }}
              type="button"
              aria-label={comment.body ? `Comment: ${comment.body}` : 'Open comment'}
              title={comment.body || comment.author}
              data-comment-status={comment.status}
              data-drag-area={comment.width || comment.height ? 'true' : undefined}
              onClick={(event) => {
                event.stopPropagation();
                commentHandlerRef.current?.(comment);
              }}
              style={{
                position: 'absolute',
                left: 0,
                top: 0,
                display: 'none',
                alignItems: 'center',
                justifyContent: 'center',
                width: comment.width ?? 26,
                height: comment.height ?? 26,
                padding: 0,
                border: `2px solid ${comment.status === 'resolved' ? 'var(--success, #16a34a)' : 'var(--primary, #2563eb)'}`,
                borderRadius: comment.width || comment.height ? 8 : 999,
                background: comment.status === 'resolved' ? 'var(--success-surface, #dcfce7)' : 'var(--primary, #2563eb)',
                color: comment.status === 'resolved' ? 'var(--success, #16a34a)' : '#ffffff',
                boxShadow: '0 2px 8px rgba(15, 23, 42, 0.18)',
                cursor: 'pointer',
                pointerEvents: 'auto',
                zIndex: 4,
              }}
            >
              <MessageSquare size={13} aria-hidden="true" />
            </button>
          ))}
        </div>
      </div>
    );
  },
);
