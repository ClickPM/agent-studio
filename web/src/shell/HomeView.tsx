import { useEffect, useMemo, useState, type FormEvent } from 'react';
import { Plus } from 'lucide-react';
import { isUnauthorizedError } from '../api/client';
import { useStudioStore } from '../store/studioStore';
import { AppSidebar } from './AppSidebar';
import { BUILTIN_TYPE_ORDER, actionLabel, actionTone, projectColor, typeLabel } from './brand';
import { GlobalStatusControls } from './GlobalStatusControls';
import { Badge, Button, Field, Modal, Segmented, Spinner, cx, formatRelativeDate } from './ui';

type ProjectSort = 'updated' | 'name';

const MAX_TYPE_TAGS = 3;

export function HomeView({
  onOpenHome,
  onOpenProject,
  onOpenArtifact,
  onLogout,
}: {
  onOpenHome: () => void;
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
  const [sort, setSort] = useState<ProjectSort>('updated');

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

  const typesByProject = useMemo(() => {
    const map = new Map<string, string[]>();
    for (const artifact of store.artifacts) {
      if (!artifact.projectId || artifact.deletedAt) continue;
      const list = map.get(artifact.projectId) ?? [];
      if (!list.includes(artifact.type)) list.push(artifact.type);
      map.set(artifact.projectId, list);
    }
    for (const list of map.values()) {
      list.sort((a, b) => rankType(a) - rankType(b));
    }
    return map;
  }, [store.artifacts]);

  const sortedProjects = useMemo(() => {
    const list = store.projects.slice();
    if (sort === 'name') list.sort((a, b) => a.name.localeCompare(b.name, 'zh-CN'));
    else list.sort((a, b) => b.updatedAt.localeCompare(a.updatedAt));
    return list;
  }, [store.projects, sort]);

  const artifactTotal = store.projects.reduce((sum, project) => sum + project.artifactCount, 0);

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
    <div className="app-frame">
      <AppSidebar activeSlug={null} onOpenHome={onOpenHome} onOpenProject={onOpenProject} onOpenArtifact={onOpenArtifact} />
      <div className="app-main">
        <header className="page-topbar">
          <nav className="breadcrumb" aria-label="面包屑">
            <span>工作区</span>
            <span className="breadcrumb-sep" aria-hidden="true">/</span>
            <strong>项目</strong>
          </nav>
          <GlobalStatusControls onLogout={onLogout} />
        </header>

        <main className="page-content">
          <section className="page-header">
            <div>
              <h1>项目</h1>
              <p>按项目归档的版本化产物，Agent 发布后实时出现在这里。</p>
            </div>
            <Button data-testid="new-project" variant="primary" onClick={openCreate}>
              <Plus size={16} aria-hidden="true" />
              新建项目
            </Button>
          </section>

          <div className="stat-chips" aria-label="概览">
            <span className="stat-chip">项目 <strong>{store.projects.length}</strong></span>
            <span className="stat-chip">产物 <strong>{artifactTotal}</strong></span>
          </div>

          {store.error ? (
            <div className="inline-error" role="alert">
              {store.error}
            </div>
          ) : null}

          <div className="home-columns">
            <section className="home-projects-section" aria-label="全部项目">
              <div className="section-heading">
                <h2>全部项目</h2>
                <Segmented
                  label="项目排序"
                  value={sort}
                  onChange={setSort}
                  options={[
                    { value: 'updated', label: '最近更新' },
                    { value: 'name', label: '名称' },
                  ]}
                />
              </div>
              <div className="project-grid">
                {sortedProjects.map((project) => {
                  const types = typesByProject.get(project.id) ?? [];
                  return (
                    <button
                      key={project.id}
                      type="button"
                      data-testid="project-card"
                      data-slug={project.slug}
                      className="project-card"
                      onClick={() => onOpenProject(project.slug)}
                    >
                      <div className="project-card-head">
                        <span className="project-dot is-square" style={{ background: projectColor(project.slug) }} aria-hidden="true" />
                        <h3>{project.name}</h3>
                        <code className="slug-pill">{project.slug}</code>
                      </div>
                      <p>{project.description || '版本化产物与设计资源。'}</p>
                      {types.length ? (
                        <div className="type-tags">
                          {types.slice(0, MAX_TYPE_TAGS).map((type) => (
                            <span key={type} className="type-tag">{typeLabel(type)}</span>
                          ))}
                          {types.length > MAX_TYPE_TAGS ? <span className="type-tag">+{types.length - MAX_TYPE_TAGS}</span> : null}
                        </div>
                      ) : null}
                      <div className="project-card-meta">
                        <span>{project.artifactCount} 个产物</span>
                        <span>{formatRelativeDate(project.updatedAt)}</span>
                      </div>
                    </button>
                  );
                })}
              </div>
            </section>

            <aside className="home-activity-section" aria-label="实时动态">
              <div className="section-heading">
                <h2>实时动态</h2>
              </div>
              {store.activity.length ? (
                <ul className="activity-list">
                  {store.activity.map((entry) => {
                    const title =
                      entry.artifactTitle ||
                      (entry.projectId ? projectsById.get(entry.projectId) : undefined) ||
                      actionLabel(entry.action);
                    const identity = [entry.tokenName, entry.agentLabel].filter(Boolean).join(' · ');
                    const tone = actionTone(entry.action);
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
                          <span className={cx('activity-dot', `tone-${tone}`)} aria-hidden="true" />
                          <span className="activity-item-body">
                            <span className="activity-item-top">
                              <strong className="activity-item-title">{title}</strong>
                              <Badge tone={tone}>
                                {actionLabel(entry.action)}
                                {entry.versionNumber ? ` v${entry.versionNumber}` : ''}
                              </Badge>
                            </span>
                            <span className="activity-item-meta">
                              <span className="mono">{identity || entry.actor}</span>
                              <span>{formatRelativeDate(entry.ts)}</span>
                            </span>
                          </span>
                        </button>
                      </li>
                    );
                  })}
                </ul>
              ) : (
                <div className="activity-empty">还没有动态。Agent 发布或编辑产物后会出现在这里。</div>
              )}
            </aside>
          </div>

          {createOpen ? (
            <Modal
              title="新建项目"
              description="项目用来归档相关产物，并可指定默认设计系统。"
              onClose={() => setCreateOpen(false)}
            >
              <form onSubmit={(event) => void submitCreate(event)} className="modal-form">
                <Field label="项目名称">
                  <input
                    data-testid="project-name-input"
                    value={name}
                    onChange={(event) => setName(event.target.value)}
                    placeholder="品牌官网"
                    autoFocus
                    required
                  />
                </Field>
                <Field label="描述" hint="可选，简单说明这个项目里放什么。">
                  <input
                    value={description}
                    onChange={(event) => setDescription(event.target.value)}
                    placeholder="营销页面、演示文稿与品牌令牌"
                  />
                </Field>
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
                    data-testid="project-create-submit"
                    variant="primary"
                    type="submit"
                    disabled={busy || !name.trim()}
                  >
                    {busy ? <Spinner label="正在创建项目" /> : <Plus size={15} aria-hidden="true" />}
                    创建项目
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

function rankType(type: string): number {
  const index = BUILTIN_TYPE_ORDER.indexOf(type);
  return index < 0 ? 100 : index;
}
