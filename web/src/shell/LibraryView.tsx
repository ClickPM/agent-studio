import { useMemo, useState, type FormEvent } from 'react';
import {
  BarChart3,
  Clapperboard,
  FileText,
  Globe,
  LayoutGrid,
  LogOut,
  Palette,
  Plus,
  Presentation,
  Search,
  Shapes,
  StickyNote,
  Table2,
  Trash2,
  Upload,
} from 'lucide-react';
import { studioClient } from '../api/client';
import { useStudioStore } from '../store/studioStore';
import type { ArtifactRecord, TypeSpecRecord } from '../editors/types';
import { Badge, Button, Field, IconButton, Modal, Spinner, cx, formatRelativeDate } from './ui';

const BUILTIN_ORDER = ['design', 'design-system', 'whiteboard', 'slides', 'docs', 'sheets', 'data', 'motion', 'page'];

function TypeIcon({ type, size = 18 }: { type: string; size?: number }) {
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

export function LibraryView({ onOpen, onLogout }: { onOpen: (id: string) => void; onLogout?: () => void }) {
  const store = useStudioStore();
  const [search, setSearch] = useState('');
  const [filter, setFilter] = useState('all');
  const [createOpen, setCreateOpen] = useState(false);
  const [importOpen, setImportOpen] = useState(false);
  const [deleteTarget, setDeleteTarget] = useState<ArtifactRecord | null>(null);
  const [createType, setCreateType] = useState('design');
  const [title, setTitle] = useState('');
  const [designSystemId, setDesignSystemId] = useState('');
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [importForm, setImportForm] = useState({ srcPath: '', id: '', name: '' });

  const orderedTypes = useMemo(() => {
    const rank = (type: TypeSpecRecord) => {
      const index = BUILTIN_ORDER.indexOf(type.id);
      return index < 0 ? 100 : index;
    };
    return [...store.types].sort((a, b) => rank(a) - rank(b) || a.name.localeCompare(b.name));
  }, [store.types]);
  const designSystems = store.artifacts.filter((artifact) => artifact.type === 'design-system');
  const selectedType = orderedTypes.find((type) => type.id === createType);
  const visibleArtifacts = useMemo(() => {
    const needle = search.trim().toLowerCase();
    return store.artifacts
      .filter((artifact) => filter === 'all' || artifact.type === filter)
      .filter((artifact) => !needle || artifact.title.toLowerCase().includes(needle) || artifact.type.toLowerCase().includes(needle))
      .slice()
      .sort((a, b) => b.updatedAt.localeCompare(a.updatedAt));
  }, [store.artifacts, filter, search]);

  const openCreate = () => {
    setCreateType(orderedTypes[0]?.id ?? 'design');
    setTitle('');
    setDesignSystemId('');
    setError(null);
    setCreateOpen(true);
  };

  const submitCreate = async (event: FormEvent) => {
    event.preventDefault();
    if (!title.trim()) return;
    setBusy(true);
    setError(null);
    try {
      const artifact = await store.createArtifact({
        type: createType,
        title: title.trim(),
        designSystemId: selectedType?.supportsDesignSystem && designSystemId ? designSystemId : undefined,
      });
      setCreateOpen(false);
      onOpen(artifact.id);
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : String(cause));
    } finally {
      setBusy(false);
    }
  };

  const submitDelete = async () => {
    if (!deleteTarget) return;
    setBusy(true);
    setError(null);
    try {
      await store.deleteArtifact(deleteTarget.id);
      setDeleteTarget(null);
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : String(cause));
    } finally {
      setBusy(false);
    }
  };

  const submitImport = async (event: FormEvent) => {
    event.preventDefault();
    setBusy(true);
    setError(null);
    try {
      await studioClient.importClaudeType({
        srcPath: importForm.srcPath.trim(),
        id: importForm.id.trim(),
        name: importForm.name.trim() || undefined,
      });
      await store.refreshTypes();
      setImportOpen(false);
      setImportForm({ srcPath: '', id: '', name: '' });
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : String(cause));
    } finally {
      setBusy(false);
    }
  };

  return (
    <main className="library-view">
      <header className="library-header">
        <div className="library-brand">
          <div className="library-brand-mark" aria-hidden="true"><span /><span /><span /></div>
          <div>
            <div className="library-eyebrow">Agent Studio</div>
            <h1>Your creative workbench</h1>
            <p>Design systems, canvases, decks, and pages — all in one place.</p>
          </div>
        </div>
        <div className="library-header-actions">
          <Button variant="ghost" onClick={() => { setError(null); setImportOpen(true); }}><Upload size={15} aria-hidden="true" /> Import type</Button>
          <Button variant="primary" onClick={openCreate}><Plus size={16} aria-hidden="true" /> Create artifact</Button>
          {onLogout ? (
            <Button data-testid="logout" variant="ghost" onClick={onLogout}><LogOut size={15} aria-hidden="true" /> Sign out</Button>
          ) : null}
        </div>
      </header>

      <section className="library-controls" aria-label="Artifact filters">
        <div className="library-tabs" role="tablist" aria-label="Artifact types">
          <button type="button" role="tab" aria-selected={filter === 'all'} className={cx('library-tab', filter === 'all' && 'is-active')} onClick={() => setFilter('all')}>
            All <span>{store.artifacts.length}</span>
          </button>
          {orderedTypes.map((type) => (
            <button key={type.id} type="button" role="tab" aria-selected={filter === type.id} className={cx('library-tab', filter === type.id && 'is-active')} onClick={() => setFilter(type.id)}>
              <TypeIcon type={type.id} size={14} /> {type.name}
              {type.custom ? <Badge>Custom</Badge> : null}
            </button>
          ))}
        </div>
        <label className="library-search">
          <Search size={16} aria-hidden="true" />
          <input value={search} onChange={(event) => setSearch(event.target.value)} placeholder="Search artifacts…" aria-label="Search artifacts" />
        </label>
      </section>

      {store.error ? <div className="inline-error" role="alert">{store.error}</div> : null}

      {visibleArtifacts.length ? (
        <section className="artifact-grid" aria-label="Artifacts">
          {visibleArtifacts.map((artifact) => {
            const spec = orderedTypes.find((type) => type.id === artifact.type);
            return (
              <article key={artifact.id} className="artifact-card">
                <button type="button" className="artifact-card-main" onClick={() => onOpen(artifact.id)}>
                  <div className={cx('artifact-card-preview', `artifact-preview-${artifact.type}`)}>
                    <TypeIcon type={artifact.type} size={30} />
                    <span>{spec?.name ?? artifact.type}</span>
                  </div>
                  <div className="artifact-card-copy">
                    <div className="artifact-card-title-row">
                      <h2>{artifact.title}</h2>
                      {artifact.agentName ? <Badge tone="accent">{artifact.agentName}</Badge> : null}
                    </div>
                    <p>{spec?.description ?? 'Custom artifact type'}</p>
                    <div className="artifact-card-meta">
                      <span>{spec?.name ?? artifact.type}</span>
                      <span>Edited {formatRelativeDate(artifact.updatedAt)}</span>
                    </div>
                  </div>
                </button>
                <IconButton label={`Delete ${artifact.title}`} className="artifact-card-delete" onClick={() => { setError(null); setDeleteTarget(artifact); }}>
                  <Trash2 size={15} aria-hidden="true" />
                </IconButton>
              </article>
            );
          })}
        </section>
      ) : (
        <section className="library-empty">
          <div className="library-empty-icon"><LayoutGrid size={28} aria-hidden="true" /></div>
          <h2>{store.artifacts.length ? 'No matching artifacts' : 'Start something new'}</h2>
          <p>{store.artifacts.length ? 'Try another search or clear the type filter.' : 'Create your first artifact and give an agent a structured place to work.'}</p>
          {store.artifacts.length ? (
            <Button onClick={() => { setSearch(''); setFilter('all'); }}>Clear filters</Button>
          ) : (
            <Button variant="primary" onClick={openCreate}><Plus size={16} aria-hidden="true" /> Create artifact</Button>
          )}
        </section>
      )}

      {createOpen ? (
        <Modal title="Create artifact" description="Choose a structured type. You can invite an agent into it at any time." onClose={() => setCreateOpen(false)}>
          <form onSubmit={submitCreate} className="modal-form">
            <Field label="Type">
              <select value={createType} onChange={(event) => setCreateType(event.target.value)} autoFocus>
                {orderedTypes.map((type) => <option key={type.id} value={type.id}>{type.name}</option>)}
              </select>
            </Field>
            <Field label="Title" hint="A clear name helps agents understand the intent.">
              <input value={title} onChange={(event) => setTitle(event.target.value)} placeholder={`Untitled ${selectedType?.name ?? 'artifact'}`} required />
            </Field>
            {selectedType?.supportsDesignSystem ? (
              <Field label="Design System" hint="Optional. Tokens are installed into the new artifact.">
                <select value={designSystemId} onChange={(event) => setDesignSystemId(event.target.value)}>
                  <option value="">No Design System</option>
                  {designSystems.map((system) => <option key={system.id} value={system.id}>{system.title}</option>)}
                </select>
              </Field>
            ) : null}
            {error ? <div className="inline-error" role="alert">{error}</div> : null}
            <div className="modal-actions">
              <Button variant="ghost" onClick={() => setCreateOpen(false)}>Cancel</Button>
              <Button variant="primary" type="submit" disabled={busy || !title.trim()}>{busy ? <Spinner label="Creating artifact" /> : <Plus size={15} aria-hidden="true" />} Create</Button>
            </div>
          </form>
        </Modal>
      ) : null}

      {deleteTarget ? (
        <Modal title="Delete artifact?" description={`“${deleteTarget.title}” and its comments will be permanently removed.`} onClose={() => setDeleteTarget(null)}>
          <div className="modal-form">
            {error ? <div className="inline-error" role="alert">{error}</div> : null}
            <div className="modal-actions">
              <Button variant="ghost" onClick={() => setDeleteTarget(null)}>Cancel</Button>
              <Button variant="danger" onClick={submitDelete} disabled={busy}>{busy ? <Spinner label="Deleting artifact" /> : <Trash2 size={15} aria-hidden="true" />} Delete artifact</Button>
            </div>
          </div>
        </Modal>
      ) : null}

      {importOpen ? (
        <Modal title="Import Claude artifact type" description="Import a saved Claude HTML file as a reusable custom type on the daemon host." onClose={() => setImportOpen(false)}>
          <form onSubmit={submitImport} className="modal-form">
            <Field label="Source path" hint="Absolute path visible to the Agent Studio daemon.">
              <input value={importForm.srcPath} onChange={(event) => setImportForm((form) => ({ ...form, srcPath: event.target.value }))} placeholder="/path/to/artifact.html" required />
            </Field>
            <Field label="Type ID" hint="Lowercase kebab-case, for example landing-quiz.">
              <input value={importForm.id} onChange={(event) => setImportForm((form) => ({ ...form, id: event.target.value }))} placeholder="landing-quiz" pattern="[a-z0-9][a-z0-9-]*" required />
            </Field>
            <Field label="Display name">
              <input value={importForm.name} onChange={(event) => setImportForm((form) => ({ ...form, name: event.target.value }))} placeholder="Landing Quiz" />
            </Field>
            {error ? <div className="inline-error" role="alert">{error}</div> : null}
            <div className="modal-actions">
              <Button variant="ghost" onClick={() => setImportOpen(false)}>Cancel</Button>
              <Button variant="primary" type="submit" disabled={busy}>{busy ? <Spinner label="Importing type" /> : <Upload size={15} aria-hidden="true" />} Import type</Button>
            </div>
          </form>
        </Modal>
      ) : null}
    </main>
  );
}
