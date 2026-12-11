import type { ShareRecord } from '../api/client';

const STORAGE_KEY = 'artifact-studio-view-shares-v1';
const MAX_ENTRIES = 100;

interface CachedViewShare {
  artifactId: string;
  url: string;
  savedAt: number;
}

type ShareCacheMap = Record<string, CachedViewShare>;

function readCache(): ShareCacheMap {
  try {
    const raw = window.localStorage.getItem(STORAGE_KEY);
    if (!raw) return {};
    const parsed = JSON.parse(raw) as unknown;
    if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed)) return {};
    return parsed as ShareCacheMap;
  } catch {
    return {};
  }
}

function writeCache(map: ShareCacheMap): void {
  try {
    const entries = Object.entries(map);
    if (entries.length > MAX_ENTRIES) {
      entries.sort((a, b) => (b[1].savedAt ?? 0) - (a[1].savedAt ?? 0));
      map = Object.fromEntries(entries.slice(0, MAX_ENTRIES));
    }
    window.localStorage.setItem(STORAGE_KEY, JSON.stringify(map));
  } catch {
    // Ignore storage quota or private-browsing failures.
  }
}

export function rememberViewShareUrl(shareId: string, artifactId: string, url: string): void {
  if (!shareId || !artifactId || !url) return;
  const map = readCache();
  map[shareId] = { artifactId, url, savedAt: Date.now() };
  writeCache(map);
}

export function forgetViewShareUrl(shareId: string): void {
  if (!shareId) return;
  const map = readCache();
  if (shareId in map) {
    delete map[shareId];
    writeCache(map);
  }
}

export function getCachedViewShareUrl(shareId: string): string | null {
  const entry = readCache()[shareId];
  return entry?.url ?? null;
}

export function pruneAndFindActiveViewShareUrl(
  artifactId: string,
  shares: ShareRecord[],
): { share: ShareRecord; url: string } | null {
  const map = readCache();
  let changed = false;
  const activeById = new Map<string, ShareRecord>();
  for (const share of shares) {
    if (share.kind === 'view' && share.active) {
      activeById.set(share.id, share);
    } else if (share.id in map) {
      delete map[share.id];
      changed = true;
    }
  }
  // Also evict cached entries for this artifact that no longer appear in shares.
  for (const [id, entry] of Object.entries(map)) {
    if (entry.artifactId === artifactId && !activeById.has(id)) {
      delete map[id];
      changed = true;
    }
  }
  if (changed) writeCache(map);

  for (const share of shares) {
    if (share.kind !== 'view' || !share.active) continue;
    const entry = map[share.id];
    if (entry?.url) {
      return { share, url: entry.url };
    }
  }
  return null;
}

export function toSharePlayUrl(shareUrl: string): string {
  const trimmed = shareUrl.trim().replace(/\/+$/, '');
  if (!trimmed) return '';
  if (trimmed.endsWith('/play')) return trimmed;
  return `${trimmed}/play`;
}

export async function copyTextToClipboard(text: string): Promise<void> {
  if (navigator.clipboard?.writeText) {
    await navigator.clipboard.writeText(text);
    return;
  }
  const input = document.createElement('textarea');
  input.value = text;
  document.body.appendChild(input);
  input.select();
  document.execCommand('copy');
  input.remove();
}
