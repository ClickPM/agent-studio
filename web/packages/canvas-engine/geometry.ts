import type {
  ArrowNode,
  ArtboardNode,
  FrameNode,
  FreehandPoint,
  LineNode,
  Point,
  Rect,
  ResizeHandle,
  SceneNode,
  VectorNode,
} from './types';

export const EPSILON = 1e-9;

export function normalizeRect(rect: Rect): Rect {
  const x = rect.width < 0 ? rect.x + rect.width : rect.x;
  const y = rect.height < 0 ? rect.y + rect.height : rect.y;
  return { x, y, width: Math.abs(rect.width), height: Math.abs(rect.height) };
}

export function rectFromPoints(a: Point, b: Point): Rect {
  return normalizeRect({ x: a.x, y: a.y, width: b.x - a.x, height: b.y - a.y });
}

export function unionRects(rects: Rect[]): Rect | null {
  if (rects.length === 0) return null;
  let minX = Infinity;
  let minY = Infinity;
  let maxX = -Infinity;
  let maxY = -Infinity;
  for (const rect of rects) {
    const normalized = normalizeRect(rect);
    minX = Math.min(minX, normalized.x);
    minY = Math.min(minY, normalized.y);
    maxX = Math.max(maxX, normalized.x + normalized.width);
    maxY = Math.max(maxY, normalized.y + normalized.height);
  }
  return { x: minX, y: minY, width: maxX - minX, height: maxY - minY };
}

export function rectsIntersect(a: Rect, b: Rect): boolean {
  const aa = normalizeRect(a);
  const bb = normalizeRect(b);
  return (
    aa.x <= bb.x + bb.width + EPSILON &&
    aa.x + aa.width >= bb.x - EPSILON &&
    aa.y <= bb.y + bb.height + EPSILON &&
    aa.y + aa.height >= bb.y - EPSILON
  );
}

export function rectContainsPoint(rect: Rect, point: Point): boolean {
  const r = normalizeRect(rect);
  return (
    point.x >= r.x - EPSILON &&
    point.x <= r.x + r.width + EPSILON &&
    point.y >= r.y - EPSILON &&
    point.y <= r.y + r.height + EPSILON
  );
}

export function rectContainsRect(outer: Rect, inner: Rect): boolean {
  const o = normalizeRect(outer);
  const i = normalizeRect(inner);
  return (
    i.x >= o.x - EPSILON &&
    i.y >= o.y - EPSILON &&
    i.x + i.width <= o.x + o.width + EPSILON &&
    i.y + i.height <= o.y + o.height + EPSILON
  );
}

export function pointInPolygon(point: Point, points: Point[]): boolean {
  let inside = false;
  for (let i = 0, j = points.length - 1; i < points.length; j = i++) {
    const a = points[i];
    const b = points[j];
    const intersects =
      a.y > point.y !== b.y > point.y &&
      point.x < ((b.x - a.x) * (point.y - a.y)) / (b.y - a.y || EPSILON) + a.x;
    if (intersects) inside = !inside;
  }
  return inside;
}

export function distanceToSegment(point: Point, a: Point, b: Point): number {
  const dx = b.x - a.x;
  const dy = b.y - a.y;
  if (Math.abs(dx) < EPSILON && Math.abs(dy) < EPSILON) {
    return Math.hypot(point.x - a.x, point.y - a.y);
  }
  const t = Math.max(
    0,
    Math.min(1, ((point.x - a.x) * dx + (point.y - a.y) * dy) / (dx * dx + dy * dy)),
  );
  return Math.hypot(point.x - (a.x + t * dx), point.y - (a.y + t * dy));
}

function boundsFromPoints(points: Point[], padding = 0): Rect | null {
  if (points.length === 0) return null;
  let minX = Infinity;
  let minY = Infinity;
  let maxX = -Infinity;
  let maxY = -Infinity;
  for (const point of points) {
    minX = Math.min(minX, point.x);
    minY = Math.min(minY, point.y);
    maxX = Math.max(maxX, point.x);
    maxY = Math.max(maxY, point.y);
  }
  return {
    x: minX - padding,
    y: minY - padding,
    width: maxX - minX + padding * 2,
    height: maxY - minY + padding * 2,
  };
}

export function getLineEndpoints(line: LineNode | ArrowNode): [Point, Point] {
  if (line.points && line.points.length >= 2) {
    return [line.points[0], line.points[1]];
  }
  if (
    typeof line.x1 === 'number' &&
    typeof line.y1 === 'number' &&
    typeof line.x2 === 'number' &&
    typeof line.y2 === 'number'
  ) {
    return [
      { x: line.x1, y: line.y1 },
      { x: line.x2, y: line.y2 },
    ];
  }
  return [
    { x: line.x, y: line.y },
    { x: line.x + line.width, y: line.y + line.height },
  ];
}

export function normalizeFreehandPoint(point: FreehandPoint): Point & { pressure?: number } {
  return Array.isArray(point)
    ? { x: point[0], y: point[1], pressure: point[2] }
    : { x: point.x, y: point.y, pressure: point.pressure };
}

export function getVectorBounds(node: VectorNode, includeStroke = true): Rect {
  const padding = includeStroke && 'strokeWidth' in node ? (node.strokeWidth ?? 0) / 2 : 0;
  switch (node.kind) {
    case 'polygon': {
      const bounds = boundsFromPoints(node.points, padding);
      return bounds ?? { x: node.x, y: node.y, width: 0, height: 0 };
    }
    case 'freehand': {
      const bounds = boundsFromPoints(
        node.points.map(normalizeFreehandPoint),
        Math.max(padding, includeStroke ? (node.size ?? 8) / 2 : 0),
      );
      return bounds ?? { x: node.x, y: node.y, width: 0, height: 0 };
    }
    case 'line':
    case 'arrow': {
      const [a, b] = getLineEndpoints(node);
      return (
        boundsFromPoints([a, b], Math.max(padding, includeStroke ? (node.strokeWidth ?? 1) / 2 : 0)) ?? {
          x: node.x,
          y: node.y,
          width: 0,
          height: 0,
        }
      );
    }
    default:
      return normalizeRect(node);
  }
}

export function getNodeBounds(node: SceneNode): Rect {
  if (node.kind === 'artboard') return normalizeRect(node);
  return getVectorBounds(node);
}

/** Returns the point where a ray from the rectangle center crosses its boundary. */
export function rectBoundaryPoint(rect: Rect, toward: Point): Point {
  const r = normalizeRect(rect);
  const center = { x: r.x + r.width / 2, y: r.y + r.height / 2 };
  const dx = toward.x - center.x;
  const dy = toward.y - center.y;
  if (Math.abs(dx) < EPSILON && Math.abs(dy) < EPSILON) {
    return { x: r.x + r.width, y: center.y };
  }
  const scaleX = Math.abs(dx) < EPSILON ? Infinity : r.width / 2 / Math.abs(dx);
  const scaleY = Math.abs(dy) < EPSILON ? Infinity : r.height / 2 / Math.abs(dy);
  const scale = Math.min(scaleX, scaleY);
  return { x: center.x + dx * scale, y: center.y + dy * scale };
}

export interface ArrowGeometry {
  start: Point;
  end: Point;
  points: Point[];
}

/**
 * Resolves connector anchors and routing. Target bounds are supplied by the scene,
 * which keeps this geometry helper pure and straightforward to test.
 */
export function getArrowGeometry(
  arrow: ArrowNode,
  resolveTarget?: (id: string) => Rect | undefined,
): ArrowGeometry {
  const [rawStart, rawEnd] = getLineEndpoints(arrow);
  let start = rawStart;
  let end = rawEnd;
  const startBounds = arrow.startTargetId ? resolveTarget?.(arrow.startTargetId) : undefined;
  const endBounds = arrow.endTargetId ? resolveTarget?.(arrow.endTargetId) : undefined;

  if (startBounds && endBounds) {
    const startCenter = {
      x: startBounds.x + startBounds.width / 2,
      y: startBounds.y + startBounds.height / 2,
    };
    const endCenter = {
      x: endBounds.x + endBounds.width / 2,
      y: endBounds.y + endBounds.height / 2,
    };
    start = rectBoundaryPoint(startBounds, endCenter);
    end = rectBoundaryPoint(endBounds, startCenter);
  } else if (startBounds) {
    start = rectBoundaryPoint(startBounds, end);
  } else if (endBounds) {
    end = rectBoundaryPoint(endBounds, start);
  }

  const routing = arrow.routing ?? 'straight';
  if (routing === 'orthogonal') {
    const midX = (start.x + end.x) / 2;
    return {
      start,
      end,
      points: [start, { x: midX, y: start.y }, { x: midX, y: end.y }, end],
    };
  }
  if (routing === 'elbow') {
    return {
      start,
      end,
      points: [start, { x: end.x, y: start.y }, end],
    };
  }
  return { start, end, points: [start, end] };
}

export type ArrowEndpoints = [Point, Point];

export function getArrowEndpoints(
  arrow: ArrowNode,
  resolveTarget?: (id: string) => Rect | undefined,
): ArrowEndpoints {
  const geometry = getArrowGeometry(arrow, resolveTarget);
  return [geometry.start, geometry.end];
}

/** Triangle vertices for an arrowhead at `tip`, pointing away from `tail`. */
export function getArrowheadTriangle(tail: Point, tip: Point, size = 12): [Point, Point, Point] {
  const angle = Math.atan2(tip.y - tail.y, tip.x - tail.x);
  const leftAngle = angle + Math.PI * 0.82;
  const rightAngle = angle - Math.PI * 0.82;
  return [
    { x: tip.x + Math.cos(leftAngle) * size, y: tip.y + Math.sin(leftAngle) * size },
    tip,
    { x: tip.x + Math.cos(rightAngle) * size, y: tip.y + Math.sin(rightAngle) * size },
  ];
}

export function getArrowheadPoints(
  arrow: ArrowNode,
  resolveTarget?: (id: string) => Rect | undefined,
): { start: [Point, Point, Point]; end: [Point, Point, Point] } {
  const geometry = getArrowGeometry(arrow, resolveTarget);
  const size = arrow.arrowheadSize ?? Math.max(10, (arrow.strokeWidth ?? 2) * 5);
  const endTail = geometry.points[geometry.points.length - 2] ?? geometry.start;
  const startTail = geometry.points[1] ?? geometry.end;
  return {
    start: getArrowheadTriangle(startTail, geometry.start, size),
    end: getArrowheadTriangle(endTail, geometry.end, size),
  };
}

export function scalePoint(point: Point, from: Rect, to: Rect): Point {
  const sx = from.width === 0 ? 1 : to.width / from.width;
  const sy = from.height === 0 ? 1 : to.height / from.height;
  return { x: to.x + (point.x - from.x) * sx, y: to.y + (point.y - from.y) * sy };
}

/** Creates a resized copy while keeping polygon/freehand points in world coordinates. */
export function resizeVectorNode(node: VectorNode, requested: Rect): VectorNode {
  const nextRect = normalizeRect(requested);
  const previous = normalizeRect(getVectorBounds(node, false));
  const base = {
    x: nextRect.x,
    y: nextRect.y,
    width: nextRect.width,
    height: nextRect.height,
  };
  switch (node.kind) {
    case 'polygon':
      return {
        ...node,
        ...base,
        points: node.points.map((point) => scalePoint(point, previous, nextRect)),
      };
    case 'freehand':
      return {
        ...node,
        ...base,
        points: node.points.map((point) => {
          const normalized = normalizeFreehandPoint(point);
          return { ...scalePoint(normalized, previous, nextRect), pressure: normalized.pressure };
        }),
      };
    case 'line':
    case 'arrow': {
      const [a, b] = getLineEndpoints(node);
      return {
        ...node,
        ...base,
        points: [scalePoint(a, previous, nextRect), scalePoint(b, previous, nextRect)],
      };
    }
    default:
      return { ...node, ...base } as VectorNode;
  }
}

export function resizeHandleAt(point: Point, rect: Rect, zoom: number): ResizeHandle | null {
  const handleSize = 9 / Math.max(zoom, 0.0001);
  const r = normalizeRect(rect);
  const left = r.x;
  const right = r.x + r.width;
  const top = r.y;
  const bottom = r.y + r.height;
  const midX = r.x + r.width / 2;
  const midY = r.y + r.height / 2;
  const candidates: Array<[ResizeHandle, Point]> = [
    ['nw', { x: left, y: top }],
    ['n', { x: midX, y: top }],
    ['ne', { x: right, y: top }],
    ['e', { x: right, y: midY }],
    ['se', { x: right, y: bottom }],
    ['s', { x: midX, y: bottom }],
    ['sw', { x: left, y: bottom }],
    ['w', { x: left, y: midY }],
  ];
  for (const [handle, position] of candidates) {
    if (
      Math.abs(point.x - position.x) <= handleSize / 2 &&
      Math.abs(point.y - position.y) <= handleSize / 2
    ) {
      return handle;
    }
  }
  return null;
}

export function applyResizeHandle(original: Rect, handle: ResizeHandle, delta: Point): Rect {
  const r = normalizeRect(original);
  let left = r.x;
  let right = r.x + r.width;
  let top = r.y;
  let bottom = r.y + r.height;
  if (handle.includes('w')) left += delta.x;
  if (handle.includes('e')) right += delta.x;
  if (handle.includes('n')) top += delta.y;
  if (handle.includes('s')) bottom += delta.y;
  if (right - left < 1) {
    if (handle.includes('w')) left = right - 1;
    else right = left + 1;
  }
  if (bottom - top < 1) {
    if (handle.includes('n')) top = bottom - 1;
    else bottom = top + 1;
  }
  return { x: left, y: top, width: right - left, height: bottom - top };
}

export function nodeContainsPoint(node: SceneNode, point: Point, tolerance = 0): boolean {
  const bounds = getNodeBounds(node);
  if (!rectContainsPoint(bounds, point)) return false;
  if (node.kind === 'artboard') return true;
  switch (node.kind) {
    case 'ellipse': {
      const rx = bounds.width / 2;
      const ry = bounds.height / 2;
      if (rx <= 0 || ry <= 0) return false;
      const nx = (point.x - (bounds.x + rx)) / rx;
      const ny = (point.y - (bounds.y + ry)) / ry;
      return nx * nx + ny * ny <= 1;
    }
    case 'polygon':
      return pointInPolygon(point, node.points) || node.points.some((p, i) => {
        const next = node.points[(i + 1) % node.points.length];
        return distanceToSegment(point, p, next) <= tolerance;
      });
    case 'line':
    case 'arrow': {
      const [a, b] = getLineEndpoints(node);
      return distanceToSegment(point, a, b) <= Math.max(tolerance, (node.strokeWidth ?? 1) / 2 + 2);
    }
    case 'freehand': {
      const points = node.points.map(normalizeFreehandPoint);
      return points.some((p, i) => {
        const next = points[Math.min(i + 1, points.length - 1)];
        return distanceToSegment(point, p, next) <= Math.max(tolerance, (node.size ?? 8) / 2);
      });
    }
    default:
      return true;
  }
}

export function frameHasChild(frame: FrameNode, childId: string): boolean {
  return frame.children.includes(childId);
}

export function isArtboard(node: SceneNode): node is ArtboardNode {
  return node.kind === 'artboard';
}
