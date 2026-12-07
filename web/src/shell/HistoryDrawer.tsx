import { useEffect, useMemo, useState } from 'react';
import { ChevronDown, ChevronRight, FileDiff, RotateCcw, X } from 'lucide-react';
import { buildContentFileUrl, isUnauthorizedError, studioClient } from '../api/client';
import { useStudioStore } from '../store/studioStore';
import { ARTIFACT_IFRAME_SANDBOX, type ArtifactRecord, type VersionMetaRecord } from '../editors/types';
import { defaultArtifactViewPath } from '../router';
import {
  buildInitialVersionFiles,
  computeLineDiff,
  flattenDiffFiles,
  groupVersions,
  type DiffFileEntry,
  type DiffLineRow,
} from './historyUtils';
import { Badge, Button, IconButton, Spinner, cx, formatBytes, formatRelativeDate } from './ui';

interface FileDiffViewState {
  path: string;
  loading: boolean;
  error: string | null;
  binary: boolean;
  oldSize: number;
  newSize: number;
  rows: DiffLineRow[];
}

export function HistoryDrawer({
  artifact,
  selectedVersion,
  compareFrom,
  compareTo,
  onSelectVersion,
  onCompareVersions,
  onClearSelection,
  onClose,
}: {
  artifact: ArtifactRecord;
  selectedVersion: number | null;
  compareFrom: number | null;
  compareTo: number | null;
  onSelectVersion: (version: number) => void;
  onCompareVersions: (from: number, to: number) => void;
  onClearSelection: () => void;
  onClose: () => void;
}) {
  const store = useStudioStore();
  const [loadingList, setLoadingList] = useState(false);
  const [listError, setListError] = useState<string | null>(null);
  const [expandedGroups, setExpandedGroups] = useState<Record<string, boolean>>({});
  const [comparePicked, setComparePicked] = useState<number[]>(() =>
    compareFrom !== null && compareTo !== null ? [compareFrom, compareTo] : [],
  );

  // Selected version preview URL
  const [previewUrl, setPreviewUrl] = useState<string>('');
  const [previewLoading, setPreviewLoading] = useState(false);
  const [previewError, setPreviewError] = useState<string | null>(null);

  // Active diff files (either selectedVersion vs N-1 OR compareFrom vs compareTo)
  const [diffFiles, setDiffFiles] = useState<DiffFileEntry[]>([]);
  const [diffLoading, setDiffLoading] = useState(false);
  const [diffError, setDiffError] = useState<string | null>(null);

  // Line-level diff view for clicked file
  const [fileDiff, setFileDiff] = useState<FileDiffViewState | null>(null);

  // In-page rollback confirmation
  const [confirmRestoreOpen, setConfirmRestoreOpen] = useState(false);
  const [restoring, setRestoring] = useState(false);
  const [restoreError, setRestoreError] = useState<string | null>(null);

  // Sync URL compare params into checkbox state.
  useEffect(() => {
    if (compareFrom !== null && compareTo !== null) {
      setComparePicked([compareFrom, compareTo]);
    } else if (selectedVersion !== null) {
      setComparePicked([]);
    }
  }, [compareFrom, compareTo, selectedVersion]);

  // Load version list when opening drawer or switching artifact.
  useEffect(() => {
    let cancelled = false;
    setLoadingList(true);
    setListError(null);
    void store
      .refreshVersions(artifact.id)
      .catch((cause) => {
        if (!cancelled) setListError(cause instanceof Error ? cause.message : String(cause));
      })
      .finally(() => {
        if (!cancelled) setLoadingList(false);
      });
    return () => {
      cancelled = true;
    };
    // Only refetch when artifact ID changes; WS version.created appends live.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [artifact.id]);

  const entries = useMemo(() => groupVersions(store.activeVersions), [store.activeVersions]);

  const selectedVersionMeta = useMemo(
    () => (selectedVersion !== null ? store.activeVersions.find((v) => v.number === selectedVersion) ?? null : null),
    [store.activeVersions, selectedVersion],
  );

  const isCompareMode = compareFrom !== null && compareTo !== null;
  const diffFromVersion = isCompareMode
    ? compareFrom
    : selectedVersion !== null && selectedVersion > 1
      ? selectedVersion - 1
      : 0;
  const diffToVersion = isCompareMode ? compareTo : selectedVersion ?? 0;

  // Fetch preview content URL for selected version.
  useEffect(() => {
    setConfirmRestoreOpen(false);
    setRestoreError(null);
    if (selectedVersion === null || isCompareMode) {
      setPreviewUrl('');
      setPreviewError(null);
      setPreviewLoading(false);
      return;
    }
    let cancelled = false;
    setPreviewLoading(true);
    setPreviewUrl('');
    setPreviewError(null);
    void studioClient
      .getContentUrl(artifact.id, selectedVersion)
      .then((res) => {
        if (cancelled) return;
        const viewPath = defaultArtifactViewPath(artifact.type);
        setPreviewUrl(buildContentFileUrl(res.baseUrl, viewPath));
      })
      .catch((cause) => {
        if (!cancelled) {
          setPreviewUrl('');
          if (!isUnauthorizedError(cause)) {
            setPreviewError(cause instanceof Error ? cause.message : String(cause));
          }
        }
      })
      .finally(() => {
        if (!cancelled) setPreviewLoading(false);
      });
    return () => {
      cancelled = true;
    };
  }, [artifact.id, artifact.type, selectedVersion, isCompareMode]);

  // Fetch file-level diff list for either selected version (vs N-1) or compare pair.
  useEffect(() => {
    setFileDiff(null);
    setDiffError(null);

    if (!isCompareMode && selectedVersion === null) {
      setDiffFiles([]);
      setDiffLoading(false);
      return;
    }

    if (!isCompareMode && selectedVersion === 1) {
      let cancelled = false;
      setDiffLoading(true);
      setDiffFiles([]);
      void studioClient
        .getVersion(artifact.id, 1)
        .then((res) => {
          if (cancelled) return;
          const files = (res.files ?? [])
            .map((f) => ({ path: f.path, status: 'added' as const, size: f.size }))
            .sort((a, b) => a.path.localeCompare(b.path));
          setDiffFiles(files.length ? files : buildInitialVersionFiles(res.version));
        })
        .catch((cause) => {
          if (!cancelled) {
            if (selectedVersionMeta) {
              setDiffFiles(buildInitialVersionFiles(selectedVersionMeta));
            } else {
              setDiffError(cause instanceof Error ? cause.message : String(cause));
            }
          }
        })
        .finally(() => {
          if (!cancelled) setDiffLoading(false);
        });
      return () => {
        cancelled = true;
      };
    }

    let cancelled = false;
    setDiffLoading(true);
    setDiffFiles([]);
    void studioClient
      .getDiff(artifact.id, diffFromVersion, diffToVersion)
      .then((diff) => {
        if (!cancelled) setDiffFiles(flattenDiffFiles(diff));
      })
      .catch((cause) => {
        if (!cancelled) setDiffError(cause instanceof Error ? cause.message : String(cause));
      })
      .finally(() => {
        if (!cancelled) setDiffLoading(false);
      });

    return () => {
      cancelled = true;
    };
  }, [artifact.id, isCompareMode, selectedVersion, diffFromVersion, diffToVersion, selectedVersionMeta]);

  const toggleGroup = (groupId: string) => {
    setExpandedGroups((prev) => ({ ...prev, [groupId]: !prev[groupId] }));
  };

  const handleToggleCompare = (versionNumber: number) => {
    setComparePicked((prev) => {
      if (prev.includes(versionNumber)) {
        const next = prev.filter((n) => n !== versionNumber);
        if (isCompareMode) onClearSelection();
        return next;
      }
      if (prev.length === 0) {
        return [versionNumber];
      }
      if (prev.length === 1) {
        const min = Math.min(prev[0], versionNumber);
        const max = Math.max(prev[0], versionNumber);
        onCompareVersions(min, max);
        return [min, max];
      }
      // Starting a new compare selection from 2 already selected.
      if (isCompareMode) onClearSelection();
      return [versionNumber];
    });
  };

  const openFileDiff = async (entry: DiffFileEntry) => {
    setFileDiff({
      path: entry.path,
      loading: true,
      error: null,
      binary: false,
      oldSize: 0,
      newSize: 0,
      rows: [],
    });
    try {
      const readOld =
        entry.status === 'added' || diffFromVersion < 1
          ? Promise.resolve(null)
          : studioClient.readFile(artifact.id, entry.path, diffFromVersion);
      const readNew =
        entry.status === 'deleted' || diffToVersion < 1
          ? Promise.resolve(null)
          : studioClient.readFile(artifact.id, entry.path, diffToVersion);

      const [oldRes, newRes] = await Promise.all([readOld, readNew]);
      if ((oldRes && oldRes.encoding === 'base64') || (newRes && newRes.encoding === 'base64')) {
        setFileDiff({
          path: entry.path,
          loading: false,
          error: null,
          binary: true,
          oldSize: oldRes?.size ?? 0,
          newSize: newRes?.size ?? 0,
          rows: [],
        });
        return;
      }
      const rows = computeLineDiff(oldRes?.content ?? '', newRes?.content ?? '');
      setFileDiff({
        path: entry.path,
        loading: false,
        error: null,
        binary: false,
        oldSize: oldRes?.size ?? 0,
        newSize: newRes?.size ?? 0,
        rows,
      });
    } catch (cause) {
      setFileDiff({
        path: entry.path,
        loading: false,
        error: cause instanceof Error ? cause.message : String(cause),
        binary: false,
        oldSize: 0,
        newSize: 0,
        rows: [],
      });
    }
  };

  const handleConfirmRestore = async () => {
    if (selectedVersion === null) return;
    setRestoring(true);
    setRestoreError(null);
    try {
      await store.rollbackActiveArtifact(selectedVersion);
      setConfirmRestoreOpen(false);
    } catch (cause) {
      setRestoreError(cause instanceof Error ? cause.message : String(cause));
    } finally {
      setRestoring(false);
    }
  };

  const renderVersionItem = (version: VersionMetaRecord) => {
    const isSelected = !isCompareMode && selectedVersion === version.number;
    const isChecked = comparePicked.includes(version.number);
    const addedCount = version.changes?.added?.length ?? 0;
    const modifiedCount = version.changes?.modified?.length ?? 0;
    const deletedCount = version.changes?.deleted?.length ?? 0;
    const identity = [version.tokenName, version.agentLabel].filter(Boolean).join(' · ');

    return (
      <div
        key={version.number}
        data-testid="version-item"
        data-number={String(version.number)}
        className={cx('version-item', isSelected && 'is-selected', isChecked && 'is-compared')}
        onClick={() => onSelectVersion(version.number)}
        role="button"
        tabIndex={0}
        onKeyDown={(event) => {
          if (event.key === 'Enter' || event.key === ' ') {
            event.preventDefault();
            onSelectVersion(version.number);
          }
        }}
      >
        <div
          className="version-item-check"
          onClick={(event) => event.stopPropagation()}
        >
          <input
            type="checkbox"
            data-testid="version-compare"
            aria-label={`Compare version ${version.number}`}
            checked={isChecked}
            onClick={(event) => event.stopPropagation()}
            onChange={() => handleToggleCompare(version.number)}
          />
        </div>
        <div className="version-item-body">
          <div className="version-item-head">
            <strong className="version-item-num">v{version.number}</strong>
            <Badge tone={version.kind === 'rollback' ? 'warning' : 'accent'}>{version.kind}</Badge>
            {version.restoredFrom ? <span className="version-item-restored">from v{version.restoredFrom}</span> : null}
            <span className="version-item-time">{formatRelativeDate(version.createdAt)}</span>
          </div>
          <div className="version-item-message">
            {version.message || `${version.kind} update`}
          </div>
          <div className="version-item-meta">
            <span>{identity || version.actor}</span>
            <span className="version-item-counts">
              <span className="diff-count-add">+{addedCount}</span>
              <span className="diff-count-mod">~{modifiedCount}</span>
              <span className="diff-count-del">-{deletedCount}</span>
            </span>
          </div>
        </div>
      </div>
    );
  };

  return (
    <aside data-testid="history-panel" className="history-panel" aria-label="Version history">
      <header className="history-panel-header">
        <div>
          <h2>Version history</h2>
          <p>{store.activeVersions.length} versions · select one to inspect or check two to compare</p>
        </div>
        <IconButton label="Close history" onClick={onClose}>
          <X size={16} aria-hidden="true" />
        </IconButton>
      </header>

      <div className="history-panel-content">
        <section className="history-list-pane" aria-label="Versions">
          {listError ? (
            <div className="inline-error" role="alert">
              {listError}
            </div>
          ) : null}
          {loadingList && !store.activeVersions.length ? (
            <div className="history-loading">
              <Spinner label="Loading versions" />
              <span>Loading versions…</span>
            </div>
          ) : (
            <div className="version-list">
              {entries.map((entry) => {
                if (entry.kind === 'single') {
                  return renderVersionItem(entry.version);
                }
                const expanded = Boolean(expandedGroups[entry.id]);
                const newest = entry.versions[0];
                const identity = [entry.tokenName, entry.agentLabel].filter(Boolean).join(' · ');
                return (
                  <div key={entry.id} className="version-group-wrap">
                    <button
                      type="button"
                      data-testid="version-group"
                      data-count={String(entry.versions.length)}
                      aria-expanded={expanded ? 'true' : 'false'}
                      className={cx('version-group-btn', expanded && 'is-expanded')}
                      onClick={() => toggleGroup(entry.id)}
                    >
                      {expanded ? (
                        <ChevronDown size={14} aria-hidden="true" />
                      ) : (
                        <ChevronRight size={14} aria-hidden="true" />
                      )}
                      <span className="version-group-title">
                        v{entry.newestNumber}–v{entry.oldestNumber} · {entry.versions.length} versions
                      </span>
                      <span className="version-group-meta">
                        {identity} · {formatRelativeDate(newest.createdAt)}
                      </span>
                    </button>
                    {expanded ? (
                      <div className="version-group-children">
                        {entry.versions.map((v) => renderVersionItem(v))}
                      </div>
                    ) : null}
                  </div>
                );
              })}
              {store.activeVersionsNextBefore !== null ? (
                <Button
                  variant="ghost"
                  size="sm"
                  onClick={() =>
                    void store.refreshVersions(artifact.id, { append: true }).catch((cause) => {
                      if (!isUnauthorizedError(cause)) {
                        setListError(cause instanceof Error ? cause.message : String(cause));
                      }
                    })
                  }
                >
                  Load older versions
                </Button>
              ) : null}
            </div>
          )}
        </section>

        {isCompareMode || selectedVersion !== null ? (
          <section className="history-detail-pane" aria-label="Version detail and diff">
            {isCompareMode ? (
              <header className="history-detail-header">
                <div>
                  <h3>
                    Comparing v{compareFrom} → v{compareTo}
                  </h3>
                  <p>Showing file changes between version {compareFrom} and version {compareTo}.</p>
                </div>
                <Button variant="ghost" size="sm" onClick={onClearSelection}>
                  Clear
                </Button>
              </header>
            ) : (
              <>
                <header className="history-detail-header">
                  <div>
                    <h3>Version v{selectedVersion}</h3>
                    {selectedVersionMeta ? (
                      <p>
                        {[
                          selectedVersionMeta.message || selectedVersionMeta.kind,
                          selectedVersionMeta.tokenName,
                          selectedVersionMeta.agentLabel,
                        ]
                          .filter(Boolean)
                          .join(' · ')}
                      </p>
                    ) : null}
                  </div>
                  {selectedVersion !== null && !confirmRestoreOpen ? (
                    <Button
                      data-testid="version-restore"
                      variant="secondary"
                      size="sm"
                      onClick={() => setConfirmRestoreOpen(true)}
                    >
                      <RotateCcw size={13} aria-hidden="true" />
                      Restore v{selectedVersion}
                    </Button>
                  ) : null}
                </header>

                {confirmRestoreOpen && selectedVersion !== null ? (
                  <div className="restore-confirm-box" role="alertdialog" aria-label="Confirm restore">
                    <p>
                      Restore this artifact to <strong>v{selectedVersion}</strong>? This creates a new
                      version on top of v{artifact.currentVersion ?? 1} without deleting history.
                    </p>
                    {restoreError ? (
                      <div className="inline-error" role="alert">
                        {restoreError}
                      </div>
                    ) : null}
                    <div className="restore-confirm-actions">
                      <Button
                        variant="ghost"
                        size="sm"
                        disabled={restoring}
                        onClick={() => setConfirmRestoreOpen(false)}
                      >
                        Cancel
                      </Button>
                      <Button
                        data-testid="confirm-restore"
                        variant="danger"
                        size="sm"
                        disabled={restoring}
                        onClick={() => void handleConfirmRestore()}
                      >
                        {restoring ? <Spinner label="Restoring" /> : <RotateCcw size={13} aria-hidden="true" />}
                        Confirm restore
                      </Button>
                    </div>
                  </div>
                ) : null}

                <div className="version-preview-box">
                  {previewLoading ? (
                    <div className="history-loading">
                      <Spinner label="Loading preview" />
                    </div>
                  ) : previewError ? (
                    <div className="inline-error" role="alert">
                      {previewError}
                    </div>
                  ) : previewUrl ? (
                    <iframe
                      data-testid="version-preview-frame"
                      title={`Version ${selectedVersion} preview`}
                      src={previewUrl}
                      sandbox={ARTIFACT_IFRAME_SANDBOX}
                    />
                  ) : (
                    <div className="history-empty-note">Preview unavailable for this version.</div>
                  )}
                </div>
              </>
            )}

            <div className="diff-section">
              <div className="diff-section-header">
                <FileDiff size={14} aria-hidden="true" />
                <strong>
                  {isCompareMode
                    ? `Changed files (v${compareFrom} → v${compareTo})`
                    : selectedVersion === 1
                      ? 'Files added in v1'
                      : `Changed files vs v${(selectedVersion ?? 1) - 1}`}
                </strong>
              </div>
              {diffError ? (
                <div className="inline-error" role="alert">
                  {diffError}
                </div>
              ) : diffLoading ? (
                <div className="history-loading">
                  <Spinner label="Loading diff" />
                  <span>Loading changes…</span>
                </div>
              ) : diffFiles.length ? (
                <ul className="diff-file-list">
                  {diffFiles.map((file) => (
                    <li key={file.path}>
                      <button
                        type="button"
                        data-testid="diff-file"
                        data-path={file.path}
                        data-status={file.status}
                        className={cx(
                          'diff-file-btn',
                          `is-${file.status}`,
                          fileDiff?.path === file.path && 'is-active',
                        )}
                        onClick={() => void openFileDiff(file)}
                      >
                        <span className="diff-file-path">{file.path}</span>
                        <Badge
                          tone={
                            file.status === 'added'
                              ? 'success'
                              : file.status === 'deleted'
                                ? 'danger'
                                : 'warning'
                          }
                        >
                          {file.status}
                        </Badge>
                      </button>
                    </li>
                  ))}
                </ul>
              ) : (
                <div className="history-empty-note">No file changes in this range.</div>
              )}
            </div>

            {fileDiff ? (
              <div data-testid="diff-view" className="diff-view">
                <header className="diff-view-header">
                  <code>{fileDiff.path}</code>
                  <IconButton label="Close diff" onClick={() => setFileDiff(null)}>
                    <X size={14} aria-hidden="true" />
                  </IconButton>
                </header>
                {fileDiff.loading ? (
                  <div className="history-loading">
                    <Spinner label="Loading file diff" />
                  </div>
                ) : fileDiff.error ? (
                  <div className="inline-error" role="alert">
                    {fileDiff.error}
                  </div>
                ) : fileDiff.binary ? (
                  <div className="history-empty-note">
                    Binary file changed ({formatBytes(fileDiff.oldSize)} → {formatBytes(fileDiff.newSize)}).
                  </div>
                ) : (
                  <pre className="diff-lines">
                    {fileDiff.rows.map((row, idx) => (
                      <div key={idx} className={cx('diff-line', `diff-line-${row.kind}`)}>
                        <span className="diff-gutter">{row.oldLine ?? ''}</span>
                        <span className="diff-gutter">{row.newLine ?? ''}</span>
                        <span className="diff-prefix">
                          {row.kind === 'added' ? '+' : row.kind === 'removed' ? '-' : ' '}
                        </span>
                        <span className="diff-text">{row.text}</span>
                      </div>
                    ))}
                  </pre>
                )}
              </div>
            ) : null}
          </section>
        ) : null}
      </div>
    </aside>
  );
}
