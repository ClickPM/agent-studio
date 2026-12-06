/** A point in canvas world coordinates. */
export interface Point {
  x: number;
  y: number;
}

/** An axis-aligned rectangle in canvas world coordinates. */
export interface Rect {
  x: number;
  y: number;
  width: number;
  height: number;
}

/** The camera maps world coordinates to screen coordinates as x * zoom + camera.x. */
export interface CameraState {
  x: number;
  y: number;
  zoom: number;
}

export interface CanvasPage {
  id: string;
  title?: string;
  name?: string;
  artboardIds?: string[];
  /** Pages may carry artifact-specific metadata without weakening the core graph. */
  props?: Record<string, unknown>;
}

export type VectorNodeKind =
  | 'rect'
  | 'ellipse'
  | 'polygon'
  | 'line'
  | 'arrow'
  | 'freehand'
  | 'sticky'
  | 'text'
  | 'image'
  | 'frame';

export type ConnectorRouting = 'straight' | 'orthogonal' | 'elbow';

export interface VectorStyle {
  fill?: string;
  stroke?: string;
  strokeWidth?: number;
  opacity?: number;
}

export interface VectorNodeBase {
  id: string;
  kind: VectorNodeKind;
  x: number;
  y: number;
  width: number;
  height: number;
  rotation?: number;
  opacity?: number;
  locked?: boolean;
  hidden?: boolean;
  pageId?: string;
  parentId?: string;
  zIndex?: number;
  name?: string;
  props?: Record<string, unknown>;
}

export interface RectNode extends VectorNodeBase, VectorStyle {
  kind: 'rect';
  radius?: number;
}

export interface EllipseNode extends VectorNodeBase, VectorStyle {
  kind: 'ellipse';
}

export interface PolygonNode extends VectorNodeBase, VectorStyle {
  kind: 'polygon';
  /** Points are stored in world coordinates, matching the persisted scene format. */
  points: Point[];
}

export interface LineNode extends VectorNodeBase, VectorStyle {
  kind: 'line';
  /** Optional persisted endpoints. When omitted, x/y/width/height define the line. */
  points?: [Point, Point];
  x1?: number;
  y1?: number;
  x2?: number;
  y2?: number;
}

export interface ArrowNode extends VectorNodeBase, VectorStyle {
  kind: 'arrow';
  points?: [Point, Point];
  x1?: number;
  y1?: number;
  x2?: number;
  y2?: number;
  startTargetId?: string;
  endTargetId?: string;
  routing?: ConnectorRouting;
  startArrowhead?: boolean;
  endArrowhead?: boolean;
  arrowheadSize?: number;
}

/** Object and tuple point forms are both accepted; tuples match persisted stroke data. */
export type FreehandPoint = (Point & { pressure?: number }) | [number, number, number?];

export interface FreehandNode extends VectorNodeBase, VectorStyle {
  kind: 'freehand';
  /** Points are stored in world coordinates. Pressure is expected in the 0..1 range. */
  points: FreehandPoint[];
  size?: number;
  thinning?: number;
  smoothing?: number;
  streamline?: number;
  simulatePressure?: boolean;
}

export interface StickyNode extends VectorNodeBase {
  kind: 'sticky';
  content?: string;
  /** Alias accepted from compact whiteboard scene files. */
  text?: string;
  paperColor?: string;
  /** Alias accepted from compact whiteboard scene files. */
  color?: string;
  textColor?: string;
  fontSize?: number;
}

export interface TextNode extends VectorNodeBase {
  kind: 'text';
  content: string;
  fontSize: number;
  fontWeight: string | number;
  color: string;
  fontFamily?: string;
  align?: 'left' | 'center' | 'right';
  lineHeight?: number;
}

export interface ImageNode extends VectorNodeBase {
  kind: 'image';
  src: string;
  borderRadius?: number;
  fit?: 'cover' | 'contain' | 'fill';
}

export interface FrameNode extends VectorNodeBase {
  kind: 'frame';
  title?: string;
  /** Child ids are stored on the frame while vectors remain flat in CanvasScene. */
  children: string[];
  clip?: boolean;
  fill?: string;
  stroke?: string;
  strokeWidth?: number;
}

export type VectorNode =
  | RectNode
  | EllipseNode
  | PolygonNode
  | LineNode
  | ArrowNode
  | FreehandNode
  | StickyNode
  | TextNode
  | ImageNode
  | FrameNode;

export interface ArtboardNode {
  id: string;
  kind: 'artboard';
  title: string;
  file: string;
  x: number;
  y: number;
  width: number;
  height: number;
  locked?: boolean;
  hidden?: boolean;
  pageId?: string;
  zIndex?: number;
  props?: Record<string, unknown>;
}

export type CommentStatus = 'open' | 'resolved';

export interface CommentPin {
  id: string;
  x: number;
  y: number;
  width?: number;
  height?: number;
  artboard?: string;
  selector?: string;
  status: CommentStatus;
  body: string;
  author: string;
  pageId?: string;
  props?: Record<string, unknown>;
}

export interface CanvasScene {
  pages: CanvasPage[];
  activePageId: string;
  artboards: ArtboardNode[];
  vectors: VectorNode[];
  comments: CommentPin[];
}

export type CanvasTool =
  | 'select'
  | 'pan'
  | 'rect'
  | 'ellipse'
  | 'polygon'
  | 'line'
  | 'arrow'
  | 'freehand'
  | 'sticky'
  | 'text'
  | 'frame'
  | 'comment';

export type SceneNode = ArtboardNode | VectorNode;

export type ResizeHandle = 'nw' | 'n' | 'ne' | 'e' | 'se' | 's' | 'sw' | 'w';

export interface SnapGuide {
  /** x guides are vertical lines; y guides are horizontal lines. */
  axis: 'x' | 'y';
  position: number;
  from: number;
  to: number;
  kind: 'edge' | 'center';
}

export interface SnapResult {
  dx: number;
  dy: number;
  guides: SnapGuide[];
}

export interface ArtboardLOD {
  active: ArtboardNode[];
  dormant: ArtboardNode[];
}

export interface CanvasCommitPatch {
  artboards?: ArtboardNode[];
  vectors?: VectorNode[];
  comments?: CommentPin[];
  deletedVectorIds?: string[];
  deletedArtboardIds?: string[];
}

export interface CanvasGesture {
  type: 'pan' | 'drag' | 'resize' | 'draw' | 'marquee' | 'zoom';
  active: boolean;
}

export interface CanvasControllerCallbacks {
  onCameraChange?: (camera: CameraState) => void;
  onGestureChange?: (gesture: CanvasGesture | null) => void;
  onSelectionChange?: (ids: string[]) => void;
  onCommit?: (patch: CanvasCommitPatch) => void;
  onDoubleClickArtboard?: (artboard: ArtboardNode) => void;
}
