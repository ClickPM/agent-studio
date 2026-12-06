import { normalizeRect } from './geometry';
import type { Rect, SnapGuide, SnapResult } from './types';

interface AxisCandidate {
  delta: number;
  guide: SnapGuide;
}

function bestAxis(
  moving: Rect,
  targets: Rect[],
  axis: 'x' | 'y',
  threshold: number,
): AxisCandidate | null {
  const movingStart = axis === 'x' ? moving.x : moving.y;
  const movingSize = axis === 'x' ? moving.width : moving.height;
  const movingCenter = movingStart + movingSize / 2;
  const movingCoordinates: Array<{ value: number; kind: 'edge' | 'center' }> = [
    { value: movingStart, kind: 'edge' },
    { value: movingStart + movingSize, kind: 'edge' },
    { value: movingCenter, kind: 'center' },
  ];
  let best: AxisCandidate | null = null;

  for (const target of targets) {
    const targetStart = axis === 'x' ? target.x : target.y;
    const targetSize = axis === 'x' ? target.width : target.height;
    const targetCoordinates: Array<{ value: number; kind: 'edge' | 'center' }> = [
      { value: targetStart, kind: 'edge' },
      { value: targetStart + targetSize, kind: 'edge' },
      { value: targetStart + targetSize / 2, kind: 'center' },
    ];
    for (const movingCoordinate of movingCoordinates) {
      for (const targetCoordinate of targetCoordinates) {
        const delta = targetCoordinate.value - movingCoordinate.value;
        if (Math.abs(delta) > threshold + 1e-9) continue;
        if (best && Math.abs(delta) >= Math.abs(best.delta) - 1e-9) continue;
        const crossStart = axis === 'x' ? moving.y : moving.x;
        const crossEnd =
          crossStart + (axis === 'x' ? moving.height : moving.width);
        const targetCrossStart = axis === 'x' ? target.y : target.x;
        const targetCrossEnd =
          targetCrossStart + (axis === 'x' ? target.height : target.width);
        best = {
          delta,
          guide: {
            axis,
            position: targetCoordinate.value,
            from: Math.min(crossStart, targetCrossStart),
            to: Math.max(crossEnd, targetCrossEnd),
            kind: targetCoordinate.kind,
          },
        };
      }
    }
  }
  return best;
}

/**
 * Snaps a moving rectangle to the nearest static edge or center on each axis.
 * The returned deltas are world-space offsets that should be added to the
 * moving rectangle's x/y position.
 */
export function computeSnap(
  movingRect: Rect,
  staticRects: readonly Rect[],
  thresholdWorld: number,
): SnapResult {
  const moving = normalizeRect(movingRect);
  const targets = staticRects
    .map(normalizeRect)
    .filter(
      (rect) =>
        Math.abs(rect.x - moving.x) > 1e-9 ||
        Math.abs(rect.y - moving.y) > 1e-9 ||
        Math.abs(rect.width - moving.width) > 1e-9 ||
        Math.abs(rect.height - moving.height) > 1e-9,
    );
  const threshold = Math.max(0, thresholdWorld);
  if (threshold === 0 || targets.length === 0) return { dx: 0, dy: 0, guides: [] };

  const x = bestAxis(moving, targets, 'x', threshold);
  const y = bestAxis(moving, targets, 'y', threshold);
  return {
    dx: x?.delta ?? 0,
    dy: y?.delta ?? 0,
    guides: [x?.guide, y?.guide].filter((guide): guide is SnapGuide => Boolean(guide)),
  };
}
