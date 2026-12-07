import { useEffect, useMemo, useState, type FormEvent } from 'react';
import { Activity, FolderKanban, Plus } from 'lucide-react';
import { isUnauthorizedError } from '../api/client';
import { useStudioStore } from '../store/studioStore';
import { GlobalStatusControls } from './GlobalStatusControls';
import { Badge, Button, Field, Modal, Spinner, formatRelativeDate } from './ui';

export function HomeView({
  onOpenProject,
  onOpenArtifact,
  onLogout,
}: {
  onOpenProject: (slug: string) => void;
  onOpenArtifact: (id: string) => void;
  onLogout: () => void;
}) {
  const store = useStudioStore();
  const [createOpen, setCreateOpen] = useState(false);
  const [name, setName] = useState('');
  const [description, setDescription] = useState('');
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);

  useEffect(() => {
    let cancelled = false;
    void Promise.all([store.refreshProjects(), store.refreshActivity()]).catch((cause) => {
      if (!cancelled && !isUnauthorizedError(cause)) {
        store.setError(cause instanceof Error ? cause.message : String(cause));
      }
    });
    return () => {
      cancelled = true;
    };
    // Refresh once on mount; live WS events update afterwards.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);

  const projectsById = useMemo(() => {
    const map = new Map<string, string>();
    for (const p of store.projects) map.set(p.id, p.name);
    return map;
  }, [store.projects]);

  const openCreate = () => {
    setName('');
    setDescription('');
    setError(null);
    setCreateOpen(true);
  };

  const submitCreate = async (event: FormEvent) => {
    event.preventDefault();
    const trimmed = name.trim();
    if (!trimmed) return;
    setBusy(true);
    setError(null);
    try {
      const created = await store.createProject({
        name: trimmed,
        description: description.trim() || undefined,
      });
      setCreateOpen(false);
      onOpenProject(created.slug);
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : String(cause));
    } finally {
      setBusy(false);
    }
  };

  return (
    <div className="shell-page">
      <header className="global-topbar">
        <div className="global-topbar-left">
          <div className="library-brand-mark" aria-hidden="true">
            <span />
            <span />
            <span />
          </div>
          <span className="global-brand-title">Agent Studio</span>
        </div>
        <GlobalStatusControls onLogout={onLogout} />
      </header>

      <main className="home-view">
        <section className="home-hero">
          <div>
            <div className="library-eyebrow">Workspace</div>
            <h1>Projects</h1>
            <p>Organize artifacts by project and track live agent activity.</p>
          </div>
          <Button data-testid="new-project" variant="primary" onClick={openCreate}>
            <Plus size={16} aria-hidden="true" />
            New project
          </Button>
        </section>

        {store.error ? (
          <div className="inline-error" role="alert">
            {store.error}
          </div>
        ) : null}

        <div className="home-columns">
          <section className="home-projects-section" aria-label="Projects">
            <div className="project-grid">
              {store.projects.map((project) => (
                <button
                  key={project.id}
                  type="button"
                  data-testid="project-card"
                  data-slug={project.slug}
                  className="project-card"
                  onClick={() => onOpenProject(project.slug)}
                >
                  <div className="project-card-head">
                    <span className="project-card-icon" aria-hidden="true">
                      <FolderKanban size={18} />
                    </span>
                    <Badge>{project.slug}</Badge>
                  </div>
                  <h2>{project.name}</h2>
                  <p>{project.description || 'Versioned artifacts and design resources.'}</p>
                  <div className="project-card-meta">
                    <span>
                      {project.artifactCount} {project.artifactCount === 1 ? 'artifact' : 'artifacts'}
                    </span>
                    <span>Updated {formatRelativeDate(project.updatedAt)}</span>
                  </div>
                </button>
              ))}
            </div>
          </section>

          <aside className="home-activity-section" aria-label="Recent activity">
            <header className="home-activity-header">
              <Activity size={16} aria-hidden="true" />
              <h2>Recent activity</h2>
            </header>
            {store.activity.length ? (
              <ul className="activity-list">
                {store.activity.map((entry) => {
                  const title =
                    entry.artifactTitle ||
                    (entry.projectId ? projectsById.get(entry.projectId) : undefined) ||
                    entry.action;
                  const identity = [entry.tokenName, entry.agentLabel].filter(Boolean).join(' · ');
                  return (
                    <li
                      key={entry.id}
                      data-testid="activity-item"
                      data-artifact-id={entry.artifactId ?? ''}
                      className="activity-item"
                    >
                      <button
                        type="button"
                        className="activity-item-btn"
                        disabled={!entry.artifactId}
                        onClick={() => {
                          if (entry.artifactId) onOpenArtifact(entry.artifactId);
                        }}
                      >
                        <div className="activity-item-top">
                          <strong className="activity-item-title">{title}</strong>
                          <Badge tone="accent">
                            {entry.action}
                            {entry.versionNumber ? ` v${entry.versionNumber}` : ''}
                          </Badge>
                        </div>
                        <div className="activity-item-meta">
                          <span>{identity || entry.actor}</span>
                          <span>{formatRelativeDate(entry.ts)}</span>
                        </div>
                      </button>
                    </li>
                  );
                })}
              </ul>
            ) : (
              <div className="activity-empty">No recent activity yet.</div>
            )}
          </aside>
        </div>

        {createOpen ? (
          <Modal
            title="New project"
            description="Create a project to group related artifacts and an optional default design system."
            onClose={() => setCreateOpen(false)}
          >
            <form onSubmit={(event) => void submitCreate(event)} className="modal-form">
              <Field label="Project name">
                <input
                  data-testid="project-name-input"
                  value={name}
                  onChange={(event) => setName(event.target.value)}
                  placeholder="Field Notes"
                  autoFocus
                  required
                />
              </Field>
              <Field label="Description" hint="Optional summary of what lives in this project.">
                <input
                  value={description}
                  onChange={(event) => setDescription(event.target.value)}
                  placeholder="Marketing pages, decks, and brand tokens"
                />
              </Field>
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
                  data-testid="project-create-submit"
                  variant="primary"
                  type="submit"
                  disabled={busy || !name.trim()}
                >
                  {busy ? <Spinner label="Creating project" /> : <Plus size={15} aria-hidden="true" />}
                  Create project
                </Button>
              </div>
            </form>
          </Modal>
        ) : null}
      </main>
    </div>
  );
}
