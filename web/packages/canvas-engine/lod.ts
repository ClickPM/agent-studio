import { rectsIntersect } from './geometry';
import type { ArtboardLOD, ArtboardNode, Rect } from './types';

export const ARTBOARD_LIVE_ZOOM_THRESHOLD = 0.35;

function viewportDistance(artboard: ArtboardNode, viewport: Rect): number {
  const centerX = artboard.x + artboard.width / 2;
  const centerY = artboard.y + artboard.height / 2;
  const viewportCenterX = viewport.x + viewport.width / 2;
  const viewportCenterY = viewport.y + viewport.height / 2;
  return Math.hypot(centerX - viewportCenterX, centerY - viewportCenterY);
}

/**
 * Decides which artboards may mount a live iframe. Selected artboards win the
 * budget, followed by artboards nearest the viewport center. All others remain
 * dormant Pixi cards/textures.
 */
export function computeArtboardLOD(
  artboards: readonly ArtboardNode[],
  viewportWorld: Rect,
  zoom: number,
  selectedIds: ReadonlySet<string> | readonly string[],
  maxActiveIframes: number,
): ArtboardLOD {
  const selected = selectedIds instanceof Set ? selectedIds : new Set(selectedIds);
  const budget = Math.max(0, Math.floor(maxActiveIframes));
  const visible = artboards.filter(
    (artboard) => !artboard.hidden && rectsIntersect(artboard, viewportWorld),
  );
  const canMountLive =
    Number.isFinite(zoom) && zoom >= ARTBOARD_LIVE_ZOOM_THRESHOLD && budget > 0;
  const ranked = canMountLive
    ? [...visible].sort((a, b) => {
        const selectedDelta = Number(selected.has(b.id)) - Number(selected.has(a.id));
        if (selectedDelta !== 0) return selectedDelta;
        const distanceDelta = viewportDistance(a, viewportWorld) - viewportDistance(b, viewportWorld);
        if (Math.abs(distanceDelta) > 1e-9) return distanceDelta;
        return (b.zIndex ?? 0) - (a.zIndex ?? 0);
      })
    : [];
  const activeIds = new Set(ranked.slice(0, budget).map((artboard) => artboard.id));
  return {
    active: artboards.filter((artboard) => activeIds.has(artboard.id)),
    dormant: artboards.filter((artboard) => !activeIds.has(artboard.id)),
  };
}
