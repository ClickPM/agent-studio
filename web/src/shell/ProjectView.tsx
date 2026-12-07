import { useEffect, useMemo, useState, type FormEvent } from 'react';
import {
  ArchiveRestore,
  BarChart3,
  ChevronLeft,
  Clapperboard,
  FileText,
  Globe,
  LayoutGrid,
  Palette,
  Plus,
  Presentation,
  Search,
  Shapes,
  StickyNote,
  Table2,
  Trash2,
} from 'lucide-react';
import { isUnauthorizedError } from '../api/client';
import { useStudioStore } from '../store/studioStore';
import type { TypeSpecRecord } from '../editors/types';
import { GlobalStatusControls } from './GlobalStatusControls';
import { Badge, Button, Field, IconButton, Modal, Spinner, cx, formatRelativeDate } from './ui';

const BUILTIN_ORDER = ['design', 'design-system', 'whiteboard', 'slides', 'docs', 'sheets', 'data', 'motion', 'page'];

function TypeIcon({ type, size = 16 }: { type: string; size?: number }) {
  const props = { size, strokeWidth: 1.7, 'aria-hidden': true as const };
  switch (type) {
    case 'design': return <Shapes {...props} />;
    case 'design-system': return <Palette {...props} />;
    case 'whiteboard': return <StickyNote {...props} />;
    case 'slides': return <Presentation {...props} />;
    case 'docs': return <FileText {...props} />;
    case 'sheets': return <Table2 {...props} />;
    case 'data': return <BarChart3 {...props} />;
    case 'motion': return <Clapperboard {...props} />;
    case 'page': return <Globe {...props} />;
    default: return <LayoutGrid {...props} />;
  }
}

export function ProjectView({
  slug,
  onBack,
  onOpenArtifact,
  onLogout,
}: {
  slug: string;
  onBack: () => void;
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
  const [error, setError] = useState<string | null>(null);

  useEffect(() => {
    setShowDeleted(false);
    setSearch('');
    setTypeFilter('');
    void store.openProject(slug, false);
    // Load project when slug changes.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [slug]);

  const orderedTypes = useMemo(() => {
    const rank = (type: TypeSpecRecord) => {
      const index = BUILTIN_ORDER.indexOf(type.id);
      return index < 0 ? 100 : index;
    };
    return [...store.types].sort((a, b) => rank(a) - rank(b) || a.name.localeCompare(b.name));
  }, [store.types]);

  const designSystems = useMemo(
    () => store.artifacts.filter((artifact) => artifact.type === 'design-system' && !artifact.deletedAt),
    [store.artifacts],
  );
  const selectedType = orderedTypes.find((type) => type.id === createType);

  const visibleArtifacts = useMemo(() => {
    const needle = search.trim().toLowerCase();
    return store.projectArtifacts
      .filter((artifact) => showDeleted || !artifact.deletedAt)
      .filter((artifact) => !typeFilter || artifact.type === typeFilter)
      .filter((artifact) => !needle || artifact.title.toLowerCase().includes(needle))
      .slice()
      .sort((a, b) => b.updatedAt.localeCompare(a.updatedAt));
  }, [store.projectArtifacts, showDeleted, typeFilter, search]);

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
    setError(null);
    try {
      await store.deleteArtifact(id);
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : String(cause));
    }
  };

  const project = store.activeProject ?? store.projects.find((p) => p.slug === slug) ?? null;

  return (
    <div className="shell-page">
      <header className="global-topbar">
        <div className="global-topbar-left">
          <Button variant="ghost" size="sm" onClick={onBack}>
            <ChevronLeft size={16} aria-hidden="true" />
            Projects
          </Button>
          <span className="topbar-sep" aria-hidden="true">/</span>
          <span className="global-brand-title">{project?.name ?? slug}</span>
          <Badge>{slug}</Badge>
        </div>
        <GlobalStatusControls onLogout={onLogout} />
      </header>

      <main className="project-view">
        <header className="project-header">
          <div>
            <div className="library-eyebrow">Project</div>
            <h1>{project?.name ?? slug}</h1>
            <p>{project?.description || 'Artifacts in this project update live as agents publish versions.'}</p>
          </div>
          <Button data-testid="new-artifact" variant="primary" onClick={openCreate}>
            <Plus size={16} aria-hidden="true" />
            New artifact
          </Button>
        </header>

        <section className="project-controls" aria-label="Artifact filters">
          <label className="library-search project-search">
            <Search size={15} aria-hidden="true" />
            <input
              data-testid="artifact-search"
              value={search}
              onChange={(event) => setSearch(event.target.value)}
              placeholder="Search artifacts…"
              aria-label="Search artifacts"
            />
          </label>
          <select
            data-testid="type-filter"
            className="project-type-select"
            value={typeFilter}
            onChange={(event) => setTypeFilter(event.target.value)}
            aria-label="Filter by artifact type"
          >
            <option value="">All types</option>
            {orderedTypes.map((type) => (
              <option key={type.id} value={type.id}>
                {type.name}
              </option>
            ))}
          </select>
          <Button
            data-testid="show-deleted"
            variant="secondary"
            size="sm"
            aria-pressed={showDeleted ? 'true' : 'false'}
            className={cx(showDeleted && 'is-active')}
            onClick={toggleShowDeleted}
          >
            <Trash2 size={14} aria-hidden="true" />
            Show deleted
          </Button>
        </section>

        {store.error || error ? (
          <div className="inline-error" role="alert">
            {error || store.error}
          </div>
        ) : null}

        {store.projectLoading && !store.projectArtifacts.length ? (
          <div className="workspace-loading">
            <Spinner label="Loading artifacts" />
            <span>Loading artifacts…</span>
          </div>
        ) : visibleArtifacts.length ? (
          <section className="artifact-list" aria-label="Project artifacts">
            {visibleArtifacts.map((artifact) => {
              const spec = orderedTypes.find((type) => type.id === artifact.type);
              const isDeleted = Boolean(artifact.deletedAt);
              return (
                <div
                  key={artifact.id}
                  data-testid="artifact-row"
                  data-id={artifact.id}
                  data-type={artifact.type}
                  data-deleted={isDeleted ? 'true' : 'false'}
                  className={cx('artifact-list-row', isDeleted && 'is-deleted')}
                  role={isDeleted ? undefined : 'button'}
                  tabIndex={isDeleted ? undefined : 0}
                  onClick={() => {
                    if (!isDeleted) onOpenArtifact(artifact.id);
                  }}
                  onKeyDown={(event) => {
                    if (!isDeleted && (event.key === 'Enter' || event.key === ' ')) {
                      event.preventDefault();
                      onOpenArtifact(artifact.id);
                    }
                  }}
                >
                  <div className="artifact-row-main">
                    <span className="artifact-row-icon" aria-hidden="true">
                      <TypeIcon type={artifact.type} />
                    </span>
                    <div className="artifact-row-copy">
                      <div className="artifact-row-title-line">
                        <strong>{artifact.title}</strong>
                        <Badge tone="accent">{spec?.name ?? artifact.type}</Badge>
                        <Badge>v{artifact.currentVersion ?? 1}</Badge>
                        {isDeleted ? <Badge tone="danger">Deleted</Badge> : null}
                      </div>
                      <div className="artifact-row-meta">
                        <span>Updated {formatRelativeDate(artifact.updatedAt)}</span>
                      </div>
                    </div>
                  </div>
                  <div className="artifact-row-actions">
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
                          <Spinner label="Restoring artifact" />
                        ) : (
                          <ArchiveRestore size={14} aria-hidden="true" />
                        )}
                        Restore
                      </Button>
                    ) : (
                      <IconButton
                        label={`Delete ${artifact.title}`}
                        onClick={(event) => {
                          event.stopPropagation();
                          void handleDelete(artifact.id);
                        }}
                      >
                        <Trash2 size={15} aria-hidden="true" />
                      </IconButton>
                    )}
                  </div>
                </div>
              );
            })}
          </section>
        ) : (
          <section className="library-empty">
            <div className="library-empty-icon">
              <LayoutGrid size={28} aria-hidden="true" />
            </div>
            <h2>{store.projectArtifacts.length ? 'No matching artifacts' : 'No artifacts in this project yet'}</h2>
            <p>
              {store.projectArtifacts.length
                ? 'Adjust your search, type filter, or deleted toggle.'
                : 'Create your first artifact or let an agent publish into this project.'}
            </p>
            {store.projectArtifacts.length ? (
              <Button
                onClick={() => {
                  setSearch('');
                  setTypeFilter('');
                }}
              >
                Clear filters
              </Button>
            ) : (
              <Button variant="primary" onClick={openCreate}>
                <Plus size={16} aria-hidden="true" />
                New artifact
              </Button>
            )}
          </section>
        )}

        {createOpen ? (
          <Modal
            title="New artifact"
            description={`Create a new artifact in ${project?.name ?? slug}.`}
            onClose={() => setCreateOpen(false)}
          >
            <form onSubmit={(event) => void submitCreate(event)} className="modal-form">
              <Field label="Type">
                <select
                  data-testid="new-artifact-type"
                  value={createType}
                  onChange={(event) => setCreateType(event.target.value)}
                  autoFocus
                >
                  {orderedTypes.map((type) => (
                    <option key={type.id} value={type.id}>
                      {type.name}
                    </option>
                  ))}
                </select>
              </Field>
              <Field label="Title">
                <input
                  data-testid="new-artifact-title"
                  value={title}
                  onChange={(event) => setTitle(event.target.value)}
                  placeholder={`Untitled ${selectedType?.name ?? 'artifact'}`}
                  required
                />
              </Field>
              {selectedType?.supportsDesignSystem ? (
                <Field label="Design System" hint="Optional. Leave empty to inherit project default.">
                  <select value={designSystemId} onChange={(event) => setDesignSystemId(event.target.value)}>
                    <option value="">Project default / None</option>
                    {designSystems.map((system) => (
                      <option key={system.id} value={system.id}>
                        {system.title}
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
                <Button variant="ghost" onClick={() => setCreateOpen(false)}>
                  Cancel
                </Button>
                <Button
                  data-testid="new-artifact-submit"
                  variant="primary"
                  type="submit"
                  disabled={busy || !title.trim()}
                >
                  {busy ? <Spinner label="Creating artifact" /> : <Plus size={15} aria-hidden="true" />}
                  Create
                </Button>
              </div>
            </form>
          </Modal>
        ) : null}
      </main>
    </div>
  );
}
