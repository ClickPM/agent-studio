import { diffLines } from 'diff';
import type { DiffResult } from '../api/client';
import type { VersionMetaRecord } from '../editors/types';

export const DEFAULT_GROUP_GAP_MS = 5 * 60 * 1000;

export type VersionListEntry =
  | {
      kind: 'single';
      id: string;
      version: VersionMetaRecord;
    }
  | {
      kind: 'group';
      id: string;
      versions: VersionMetaRecord[];
      tokenName: string;
      agentLabel: string;
      newestNumber: number;
      oldestNumber: number;
    };

export type DiffFileStatus = 'added' | 'modified' | 'deleted';

export interface DiffFileEntry {
  path: string;
  status: DiffFileStatus;
  size?: number;
}

export interface DiffLineRow {
  kind: 'added' | 'removed' | 'context';
  oldLine: number | null;
  newLine: number | null;
  text: string;
}

function canGroupAdjacent(a: VersionMetaRecord, b: VersionMetaRecord, maxGapMs: number): boolean {
  if (a.tokenName !== b.tokenName || a.agentLabel !== b.agentLabel) return false;
  const tsA = Date.parse(a.createdAt);
  const tsB = Date.parse(b.createdAt);
  if (Number.isNaN(tsA) || Number.isNaN(tsB)) return false;
  return Math.abs(tsA - tsB) <= maxGapMs;
}

/**
 * Folds adjacent versions sharing (tokenName, agentLabel) with <= 5 min gap
 * between consecutive items into a collapsible version group (§11.1).
 */
export function groupVersions(
  versions: VersionMetaRecord[],
  maxGapMs = DEFAULT_GROUP_GAP_MS,
): VersionListEntry[] {
  const entries: VersionListEntry[] = [];
  let i = 0;
  while (i < versions.length) {
    const run: VersionMetaRecord[] = [versions[i]];
    let j = i + 1;
    while (j < versions.length && canGroupAdjacent(versions[j - 1], versions[j], maxGapMs)) {
      run.push(versions[j]);
      j += 1;
    }
    if (run.length >= 2) {
      const oldest = run[run.length - 1];
      const newest = run[0];
      entries.push({
        kind: 'group',
        id: `group-${oldest.number}`,
        versions: run,
        tokenName: newest.tokenName,
        agentLabel: newest.agentLabel,
        newestNumber: newest.number,
        oldestNumber: oldest.number,
      });
    } else {
      entries.push({
        kind: 'single',
        id: `v-${run[0].number}`,
        version: run[0],
      });
    }
    i = j;
  }
  return entries;
}

export function flattenDiffFiles(diff: DiffResult): DiffFileEntry[] {
  const out: DiffFileEntry[] = [];
  for (const file of diff.added ?? []) {
    out.push({ path: file.path, status: 'added', size: file.size });
  }
  for (const mod of diff.modified ?? []) {
    out.push({ path: mod.path, status: 'modified', size: mod.to?.size });
  }
  for (const file of diff.deleted ?? []) {
    out.push({ path: file.path, status: 'deleted', size: file.size });
  }
  return out.sort((a, b) => a.path.localeCompare(b.path));
}

export function buildInitialVersionFiles(version: VersionMetaRecord | null): DiffFileEntry[] {
  if (!version) return [];
  const added = version.changes?.added ?? [];
  return [...added]
    .sort((a, b) => a.localeCompare(b))
    .map((path) => ({ path, status: 'added' as const }));
}

export function computeLineDiff(oldText: string, newText: string): DiffLineRow[] {
  const chunks = diffLines(oldText, newText);
  const rows: DiffLineRow[] = [];
  let oldLine = 1;
  let newLine = 1;

  for (const chunk of chunks) {
    const rawLines = chunk.value.split('\n');
    if (rawLines.length > 1 && rawLines[rawLines.length - 1] === '') {
      rawLines.pop();
    }
    for (const line of rawLines) {
      if (chunk.added) {
        rows.push({ kind: 'added', oldLine: null, newLine, text: line });
        newLine += 1;
      } else if (chunk.removed) {
        rows.push({ kind: 'removed', oldLine, newLine: null, text: line });
        oldLine += 1;
      } else {
        rows.push({ kind: 'context', oldLine, newLine, text: line });
        oldLine += 1;
        newLine += 1;
      }
    }
  }
  return rows;
}
