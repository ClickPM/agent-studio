import RBush from 'rbush';
import {
  normalizeRect,
  rectContainsPoint,
  rectContainsRect,
  rectsIntersect,
} from './geometry';
import type { Point, Rect } from './types';

export interface SpatialItem {
  id: string;
  x?: number;
  y?: number;
  width?: number;
  height?: number;
  zIndex?: number;
}

export type SpatialRect = Rect | { minX: number; minY: number; maxX: number; maxY: number };

interface SpatialEntry<T> {
  item: T;
  minX: number;
  minY: number;
  maxX: number;
  maxY: number;
  sequence: number;
}

function toRect(rect: SpatialRect): Rect {
  if ('minX' in rect) {
    return {
      x: Math.min(rect.minX, rect.maxX),
      y: Math.min(rect.minY, rect.maxY),
      width: Math.abs(rect.maxX - rect.minX),
      height: Math.abs(rect.maxY - rect.minY),
    };
  }
  return normalizeRect(rect);
}

function defaultBounds(item: SpatialItem): Rect {
  const { x, y, width, height } = item;
  if (
    typeof x === 'number' &&
    typeof y === 'number' &&
    typeof width === 'number' &&
    typeof height === 'number'
  ) {
    return normalizeRect({ x, y, width, height });
  }
  return { x: 0, y: 0, width: 0, height: 0 };
}

/**
 * A small rbush facade specialized for canvas objects. The tree stores copied
 * bounding boxes so callers can safely mutate scene nodes without corrupting it.
 */
export class SpatialIndex<T extends SpatialItem = SpatialItem> {
  private readonly tree = new RBush<SpatialEntry<T>>();
  private readonly getBounds: (item: T) => Rect;
  private readonly containsPoint: (item: T, point: Point) => boolean;
  private sequence = 0;

  constructor(
    items: readonly T[] = [],
    getBounds: (item: T) => Rect = defaultBounds as (item: T) => Rect,
    containsPoint?: (item: T, point: Point) => boolean,
  ) {
    this.getBounds = getBounds;
    this.containsPoint = containsPoint ?? ((item, point) => rectContainsPoint(this.getBounds(item), point));
    if (items.length > 0) this.setItems(items);
  }

  private entry(item: T): SpatialEntry<T> {
    const rect = normalizeRect(this.getBounds(item));
    return {
      item,
      minX: rect.x,
      minY: rect.y,
      maxX: rect.x + rect.width,
      maxY: rect.y + rect.height,
      sequence: this.sequence++,
    };
  }

  private bySequence(a: SpatialEntry<T>, b: SpatialEntry<T>): number {
    return a.sequence - b.sequence;
  }

  setItems(items: readonly T[]): this {
    this.tree.clear();
    this.sequence = 0;
    if (items.length > 0) this.tree.load(items.map((item) => this.entry(item)));
    return this;
  }

  rebuild(items: readonly T[]): this {
    return this.setItems(items);
  }

  add(item: T): this {
    this.tree.insert(this.entry(item));
    return this;
  }

  addItems(items: readonly T[]): this {
    if (items.length > 0) this.tree.load(items.map((item) => this.entry(item)));
    return this;
  }

  remove(item: T): this {
    const entry = this.allEntries().find((candidate) => candidate.item === item);
    if (entry) this.tree.remove(entry);
    return this;
  }

  removeById(id: string): this {
    for (const entry of this.allEntries()) {
      if (entry.item.id === id) this.tree.remove(entry);
    }
    return this;
  }

  update(item: T): this {
    this.removeById(item.id);
    this.add(item);
    return this;
  }

  clear(): this {
    this.tree.clear();
    this.sequence = 0;
    return this;
  }

  get size(): number {
    return this.tree.all().length;
  }

  private allEntries(): SpatialEntry<T>[] {
    return this.tree.all().sort(this.bySequence);
  }

  private search(rect: Rect): SpatialEntry<T>[] {
    return this.tree
      .search({
        minX: rect.x,
        minY: rect.y,
        maxX: rect.x + rect.width,
        maxY: rect.y + rect.height,
      })
      .sort(this.bySequence);
  }

  queryViewport(viewportWorld: SpatialRect): T[] {
    return this.search(toRect(viewportWorld)).map((entry) => entry.item);
  }

  queryMarquee(marquee: SpatialRect, mode: 'intersects' | 'contains' = 'intersects'): T[] {
    const rect = toRect(marquee);
    return this.search(rect)
      .filter((entry) =>
        mode === 'contains'
          ? rectContainsRect(rect, {
              x: entry.minX,
              y: entry.minY,
              width: entry.maxX - entry.minX,
              height: entry.maxY - entry.minY,
            })
          : rectsIntersect(rect, {
              x: entry.minX,
              y: entry.minY,
              width: entry.maxX - entry.minX,
              height: entry.maxY - entry.minY,
            }),
      )
      .map((entry) => entry.item);
  }

  hitTestAll(point: Point): T[] {
    return this.search({ x: point.x, y: point.y, width: 0, height: 0 })
      .filter((entry) => this.containsPoint(entry.item, point))
      .map((entry) => entry.item)
      .reverse();
  }

  /** Returns the topmost matching item, preferring zIndex and then insertion order. */
  hitTest(point: Point): T | null {
    const matches = this.hitTestAll(point);
    if (matches.length <= 1) return matches[0] ?? null;
    return matches.reduce((top, item) => {
      const topZ = top.zIndex ?? 0;
      const itemZ = item.zIndex ?? 0;
      return itemZ > topZ ? item : top;
    }, matches[0]);
  }
}
