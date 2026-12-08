import { useEffect, useMemo, useRef, useState, type FormEvent } from 'react';
import { ArchiveRestore, LayoutGrid, MoreHorizontal, Plus, Search, Trash2 } from 'lucide-react';
import { isUnauthorizedError } from '../api/client';
import { useStudioStore } from '../store/studioStore';
import type { ArtifactRecord, TypeSpecRecord } from '../editors/types';
import { AppSidebar } from './AppSidebar';
import { BUILTIN_TYPE_ORDER, TYPE_META, TypeGlyph, typeLabel } from './brand';
import { GlobalStatusControls } from './GlobalStatusControls';
import { Button, Field, Modal, Spinner, cx, formatRelativeDate } from './ui';

function rankType(type: TypeSpecRecord): number {
  const index = BUILTIN_TYPE_ORDER.indexOf(type.id);
  return index < 0 ? 100 : index;
}

interface DSCell {
  tone: 'ok' | 'warn' | 'muted';
  text: string;
}

function designSystemCell(artifact: ArtifactRecord, all: ArtifactRecord[]): DSCell {
  if (artifact.type === 'design-system') return { tone: 'ok', text: '源系统' };
  if (!artifact.designSystemId) return { tone: 'muted', text: '未关联' };
  const ds = all.find((candidate) => candidate.id === artifact.designSystemId);
  const installed = artifact.designSystemVersion;
  const latest = ds?.currentVersion;
  if (installed && latest && latest > installed) {
    return { tone: 'warn', text: `v${installed} → v${latest} 待同步` };
  }
  const version = installed ?? latest;
  return { tone: 'ok', text: `${ds?.title ?? '设计系统'}${version ? ` v${version}` : ''}` };
}

export function ProjectView({
  slug,
  onOpenHome,
  onOpenProject,
  onOpenArtifact,
  onLogout,
}: {
  slug: string;
  onOpenHome: () => void;
  onOpenProject: (slug: string) => void;
  onOpenArtifact: (id: string) => void;
  onLogout: () => void;
}) {
  const store = useStudioStore();
  const [search, setSearch] = useState('');
  const [typeFilter, setTypeFilter] = useState('');
  const [showDeleted, setShowDeleted] = useState(false);
  const [createOpen, setCreateOpen] = useState(false);
  const [createType, setCreateType] = useState('design');
  const [title, setTitle] = useState('');
  const [designSystemId, setDesignSystemId] = useState('');
  const [busy, setBusy] = useState(false);
  const [restoringId, setRestoringId] = useState<string | null>(null);
  const [menuId, setMenuId] = useState<string | null>(null);
  const [error, setError] = useState<string | null>(null);

  useEffect(() => {
    setShowDeleted(false);
    setSearch('');
    setTypeFilter('');
    void store.openProject(slug, false);
    // Load project when slug changes.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [slug]);

  const orderedTypes = useMemo(
    () => [...store.types].sort((a, b) => rankType(a) - rankType(b) || a.name.localeCompare(b.name)),
    [store.types],
  );

  const designSystems = useMemo(
    () => store.artifacts.filter((artifact) => artifact.type === 'design-system' && !artifact.deletedAt),
    [store.artifacts],
  );
  const selectedType = orderedTypes.find((type) => type.id === createType);

  const listed = useMemo(
    () => store.projectArtifacts.filter((artifact) => showDeleted || !artifact.deletedAt),
    [store.projectArtifacts, showDeleted],
  );

  const typeCounts = useMemo(() => {
    const counts = new Map<string, number>();
    for (const artifact of listed) counts.set(artifact.type, (counts.get(artifact.type) ?? 0) + 1);
    return counts;
  }, [listed]);
  const filterTypes = orderedTypes.filter((type) => typeCounts.has(type.id) || type.id === typeFilter);

  const visibleArtifacts = useMemo(() => {
    const needle = search.trim().toLowerCase();
    return listed
      .filter((artifact) => !typeFilter || artifact.type === typeFilter)
      .filter((artifact) => !needle || artifact.title.toLowerCase().includes(needle))
      .slice()
      .sort((a, b) => b.updatedAt.localeCompare(a.updatedAt));
  }, [listed, typeFilter, search]);

  const deletedCount = store.projectArtifacts.filter((artifact) => artifact.deletedAt).length;
  const liveCount = store.projectArtifacts.length - deletedCount;

  const toggleShowDeleted = () => {
    const next = !showDeleted;
    setShowDeleted(next);
    setError(null);
    void store.refreshProjectArtifacts(slug, next).catch((cause) => {
      if (!isUnauthorizedError(cause)) {
        setError(cause instanceof Error ? cause.message : String(cause));
      }
    });
  };

  const openCreate = () => {
    setCreateType(orderedTypes[0]?.id ?? 'design');
    setTitle('');
    setDesignSystemId('');
    setError(null);
    setCreateOpen(true);
  };

  const submitCreate = async (event: FormEvent) => {
    event.preventDefault();
    const trimmed = title.trim();
    if (!trimmed) return;
    setBusy(true);
    setError(null);
    try {
      const artifact = await store.createArtifact({
        project: slug,
        type: createType,
        title: trimmed,
        designSystemId: selectedType?.supportsDesignSystem && designSystemId ? designSystemId : undefined,
      });
      setCreateOpen(false);
      onOpenArtifact(artifact.id);
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : String(cause));
    } finally {
      setBusy(false);
    }
  };

  const handleRestore = async (id: string) => {
    setRestoringId(id);
    setError(null);
    try {
      await store.restoreArtifact(id);
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : String(cause));
    } finally {
      setRestoringId(null);
    }
  };

  const handleDelete = async (id: string) => {
    setMenuId(null);
    setError(null);
    try {
      await store.deleteArtifact(id);
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : String(cause));
    }
  };

  const project = store.activeProject ?? store.projects.find((p) => p.slug === slug) ?? null;
  const projectName = project?.name ?? slug;
  const projectDS = project?.designSystemId
    ? store.artifacts.find((artifact) => artifact.id === project.designSystemId) ?? null
    : null;
  const dsSupportingTypes = orderedTypes.filter((type) => type.supportsDesignSystem).map((type) => typeLabel(type.id, type.name));

  return (
    <div className="app-frame">
      <AppSidebar activeSlug={slug} onOpenHome={onOpenHome} onOpenProject={onOpenProject} onOpenArtifact={onOpenArtifact} />
      <div className="app-main">
        <header className="page-topbar">
          <nav className="breadcrumb" aria-label="面包屑">
            <button type="button" className="breadcrumb-link" onClick={onOpenHome}>项目</button>
            <span className="breadcrumb-sep" aria-hidden="true">/</span>
            <strong>{projectName}</strong>
            <code className="slug-pill">{slug}</code>
          </nav>
          <GlobalStatusControls onLogout={onLogout} />
        </header>

        <main className="page-content">
          <header className="page-header">
            <div>
              <h1>{projectName}</h1>
              <p>{project?.description || 'Agent 发布新版本时，这里的产物会实时更新。'}</p>
            </div>
            <div className="page-header-actions">
              {projectDS ? (
                <span className="ds-default-pill" title="项目默认设计系统">
                  <span className="status-dot tone-ok" aria-hidden="true" />
                  默认设计系统 <strong>{projectDS.title}</strong> v{projectDS.currentVersion ?? 1}
                </span>
              ) : null}
              <Button data-testid="new-artifact" variant="primary" onClick={openCreate}>
                <Plus size={16} aria-hidden="true" />
                新建产物
              </Button>
            </div>
          </header>

          <section className="project-controls" aria-label="产物筛选">
            <label className="search-field project-search">
              <Search size={15} aria-hidden="true" />
              <input
                data-testid="artifact-search"
                value={search}
                onChange={(event) => setSearch(event.target.value)}
                placeholder="搜索产物…"
                aria-label="搜索产物"
              />
            </label>
            <div className="segmented-control type-filter-tabs" role="group" aria-label="按类型筛选" data-testid="type-filter">
              <button
                type="button"
                data-value=""
                aria-pressed={typeFilter === ''}
                className={cx(typeFilter === '' && 'is-active')}
                onClick={() => setTypeFilter('')}
              >
                全部 <span className="tab-count">{listed.length}</span>
              </button>
              {filterTypes.map((type) => (
                <button
                  key={type.id}
                  type="button"
                  data-value={type.id}
                  aria-pressed={typeFilter === type.id}
                  className={cx(typeFilter === type.id && 'is-active')}
                  onClick={() => setTypeFilter(type.id)}
                >
                  {typeLabel(type.id, type.name)} <span className="tab-count">{typeCounts.get(type.id) ?? 0}</span>
                </button>
              ))}
            </div>
            <label className="ui-checkbox show-deleted-toggle">
              <input data-testid="show-deleted" type="checkbox" checked={showDeleted} onChange={toggleShowDeleted} />
              显示已删除
            </label>
          </section>

          {store.error || error ? (
            <div className="inline-error" role="alert">
              {error || store.error}
            </div>
          ) : null}

          {store.projectLoading && !store.projectArtifacts.length ? (
            <div className="workspace-loading">
              <Spinner label="正在加载产物" />
              <span>正在加载产物…</span>
            </div>
          ) : visibleArtifacts.length ? (
            <>
              <div className="artifact-table" role="table" aria-label="项目产物">
                <div className="artifact-table-head" role="row">
                  <span role="columnheader">名称</span>
                  <span role="columnheader">类型</span>
                  <span role="columnheader">版本</span>
                  <span role="columnheader">设计系统</span>
                  <span role="columnheader">创建者</span>
                  <span role="columnheader" className="is-right">更新时间</span>
                  <span role="columnheader" aria-label="操作" />
                </div>
                {visibleArtifacts.map((artifact) => {
                  const spec = orderedTypes.find((type) => type.id === artifact.type);
                  const isDeleted = Boolean(artifact.deletedAt);
                  const ds = designSystemCell(artifact, store.artifacts);
                  const creator = artifact.agentName || artifact.createdBy || '—';
                  return (
                    <div
                      key={artifact.id}
                      data-testid="artifact-row"
                      data-id={artifact.id}
                      data-type={artifact.type}
                      data-deleted={isDeleted ? 'true' : 'false'}
                      className={cx('artifact-list-row', isDeleted && 'is-deleted')}
                      role="row"
                      tabIndex={isDeleted ? undefined : 0}
                      onClick={() => {
                        if (!isDeleted) onOpenArtifact(artifact.id);
                      }}
                      onKeyDown={(event) => {
                        if (!isDeleted && event.target === event.currentTarget && (event.key === 'Enter' || event.key === ' ')) {
                          event.preventDefault();
                          onOpenArtifact(artifact.id);
                        }
                      }}
                    >
                      <span role="cell" className="artifact-cell-name">
                        <TypeGlyph type={artifact.type} />
                        <strong>{artifact.title}</strong>
                      </span>
                      <span role="cell">
                        <span className="type-tag is-outlined">{typeLabel(artifact.type, spec?.name)}</span>
                      </span>
                      <span role="cell" className="mono-num">v{artifact.currentVersion ?? 1}</span>
                      <span role="cell" className={cx('ds-cell', `tone-${ds.tone}`)}>
                        <span className="status-dot" aria-hidden="true" />
                        {ds.text}
                      </span>
                      <span role="cell" className="mono artifact-cell-creator">{creator}</span>
                      <span role="cell" className="is-right artifact-cell-time">
                        {isDeleted ? `已删除 · ${formatRelativeDate(artifact.deletedAt!)}` : formatRelativeDate(artifact.updatedAt)}
                      </span>
                      <span role="cell" className="artifact-cell-actions">
                        {isDeleted ? (
                          <Button
                            data-testid="artifact-restore"
                            variant="secondary"
                            size="sm"
                            disabled={restoringId === artifact.id}
                            onClick={(event) => {
                              event.stopPropagation();
                              void handleRestore(artifact.id);
                            }}
                          >
                            {restoringId === artifact.id ? (
                              <Spinner label="正在恢复" />
                            ) : (
                              <ArchiveRestore size={14} aria-hidden="true" />
                            )}
                            恢复
                          </Button>
                        ) : (
                          <RowMenu
                            open={menuId === artifact.id}
                            title={artifact.title}
                            onToggle={(open) => setMenuId(open ? artifact.id : null)}
                            onOpen={() => onOpenArtifact(artifact.id)}
                            onDelete={() => void handleDelete(artifact.id)}
                          />
                        )}
                      </span>
                    </div>
                  );
                })}
              </div>
              <p className="table-footnote">
                共 {liveCount} 个产物{showDeleted ? ` · ${deletedCount} 个已删除` : ''} · Agent 发布新版本时列表实时刷新
              </p>
            </>
          ) : (
            <section className="library-empty">
              <div className="library-empty-icon">
                <LayoutGrid size={26} aria-hidden="true" />
              </div>
              <h2>{store.projectArtifacts.length ? '没有匹配的产物' : '这个项目还没有产物'}</h2>
              <p>
                {store.projectArtifacts.length
                  ? '调整搜索词、类型筛选或“显示已删除”。'
                  : '新建第一个产物，或让 Agent 发布到这个项目。'}
              </p>
              {store.projectArtifacts.length ? (
                <Button
                  onClick={() => {
                    setSearch('');
                    setTypeFilter('');
                  }}
                >
                  清除筛选
                </Button>
              ) : (
                <Button variant="primary" onClick={openCreate}>
                  <Plus size={16} aria-hidden="true" />
                  新建产物
                </Button>
              )}
            </section>
          )}

          {createOpen ? (
            <Modal
              title="新建产物"
              description={`在「${projectName}」中创建，Agent 之后可以继续写入新版本。`}
              onClose={() => setCreateOpen(false)}
              wide
            >
              <form onSubmit={(event) => void submitCreate(event)} className="modal-form">
                <div className="ui-field">
                  <span className="ui-field-label">类型</span>
                  <div className="type-card-grid" role="radiogroup" aria-label="产物类型" data-testid="new-artifact-type">
                    {orderedTypes.map((type) => {
                      const meta = TYPE_META[type.id];
                      const active = createType === type.id;
                      return (
                        <button
                          key={type.id}
                          type="button"
                          role="radio"
                          aria-checked={active}
                          data-value={type.id}
                          className={cx('type-card', active && 'is-active')}
                          onClick={() => setCreateType(type.id)}
                        >
                          <TypeGlyph type={type.id} size="lg" />
                          <span>
                            <strong>{typeLabel(type.id, type.name)}</strong>
                            <small>{meta?.description ?? type.description}</small>
                          </span>
                        </button>
                      );
                    })}
                  </div>
                </div>
                <Field label="标题">
                  <input
                    data-testid="new-artifact-title"
                    value={title}
                    onChange={(event) => setTitle(event.target.value)}
                    placeholder={`未命名${typeLabel(createType, selectedType?.name)}`}
                    autoFocus
                    required
                  />
                </Field>
                {selectedType?.supportsDesignSystem ? (
                  <Field label="设计系统" hint={dsSupportingTypes.length ? `${dsSupportingTypes.join('、')}支持继承设计系统。` : undefined}>
                    <select value={designSystemId} onChange={(event) => setDesignSystemId(event.target.value)}>
                      <option value="">{projectDS ? `使用项目默认 · ${projectDS.title} v${projectDS.currentVersion ?? 1}` : '使用项目默认（未设置）'}</option>
                      {designSystems.map((system) => (
                        <option key={system.id} value={system.id}>
                          {system.title} v{system.currentVersion ?? 1}
                        </option>
                      ))}
                    </select>
                  </Field>
                ) : null}
                {error ? (
                  <div className="inline-error" role="alert">
                    {error}
                  </div>
                ) : null}
                <div className="modal-actions">
                  <Button variant="secondary" onClick={() => setCreateOpen(false)}>
                    取消
                  </Button>
                  <Button
                    data-testid="new-artifact-submit"
                    variant="primary"
                    type="submit"
                    disabled={busy || !title.trim()}
                  >
                    {busy ? <Spinner label="正在创建产物" /> : null}
                    创建产物
                  </Button>
                </div>
              </form>
            </Modal>
          ) : null}
        </main>
      </div>
    </div>
  );
}

function RowMenu({
  open,
  title,
  onToggle,
  onOpen,
  onDelete,
}: {
  open: boolean;
  title: string;
  onToggle: (open: boolean) => void;
  onOpen: () => void;
  onDelete: () => void;
}) {
  const ref = useRef<HTMLDivElement>(null);

  useEffect(() => {
    if (!open) return;
    const onPointerDown = (event: PointerEvent) => {
      if (ref.current && !ref.current.contains(event.target as Node)) onToggle(false);
    };
    const onKeyDown = (event: KeyboardEvent) => {
      if (event.key === 'Escape') onToggle(false);
    };
    window.addEventListener('pointerdown', onPointerDown);
    window.addEventListener('keydown', onKeyDown);
    return () => {
      window.removeEventListener('pointerdown', onPointerDown);
      window.removeEventListener('keydown', onKeyDown);
    };
  }, [open, onToggle]);

  return (
    <div className="row-menu" ref={ref} onClick={(event) => event.stopPropagation()} onKeyDown={(event) => event.stopPropagation()}>
      <button
        type="button"
        className="row-menu-trigger"
        aria-label={`${title} 的更多操作`}
        aria-haspopup="menu"
        aria-expanded={open}
        onClick={() => onToggle(!open)}
      >
        <MoreHorizontal size={16} aria-hidden="true" />
      </button>
      {open ? (
        <div className="row-menu-popover" role="menu">
          <button type="button" role="menuitem" onClick={() => { onToggle(false); onOpen(); }}>
            打开
          </button>
          <button type="button" role="menuitem" className="is-danger" onClick={onDelete}>
            <Trash2 size={14} aria-hidden="true" />
            删除
          </button>
        </div>
      ) : null}
    </div>
  );
}
