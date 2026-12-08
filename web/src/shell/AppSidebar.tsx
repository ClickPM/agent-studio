import { useEffect, useMemo, useRef, useState } from 'react';
import { LayoutGrid, Search } from 'lucide-react';
import { useStudioStore } from '../store/studioStore';
import { BrandMark, PRODUCT_NAME, TypeGlyph, projectColor } from './brand';
import { ConnectionStatus } from './GlobalStatusControls';
import { cx } from './ui';

const MAX_ARTIFACT_MATCHES = 6;

export function AppSidebar({
  activeSlug,
  onOpenHome,
  onOpenProject,
  onOpenArtifact,
}: {
  activeSlug: string | null;
  onOpenHome: () => void;
  onOpenProject: (slug: string) => void;
  onOpenArtifact: (id: string) => void;
}) {
  const projects = useStudioStore((state) => state.projects);
  const artifacts = useStudioStore((state) => state.artifacts);
  const principal = useStudioStore((state) => state.principal);
  const [query, setQuery] = useState('');
  const searchRef = useRef<HTMLInputElement>(null);

  useEffect(() => {
    const onKeyDown = (event: KeyboardEvent) => {
      if ((event.metaKey || event.ctrlKey) && event.key.toLowerCase() === 'k') {
        event.preventDefault();
        searchRef.current?.focus();
        searchRef.current?.select();
      }
    };
    window.addEventListener('keydown', onKeyDown);
    return () => window.removeEventListener('keydown', onKeyDown);
  }, []);

  const needle = query.trim().toLowerCase();
  const visibleProjects = useMemo(
    () =>
      projects.filter(
        (project) => !needle || project.name.toLowerCase().includes(needle) || project.slug.toLowerCase().includes(needle),
      ),
    [projects, needle],
  );
  const artifactMatches = useMemo(
    () =>
      needle
        ? artifacts
            .filter((artifact) => !artifact.deletedAt && artifact.title.toLowerCase().includes(needle))
            .slice(0, MAX_ARTIFACT_MATCHES)
        : [],
    [artifacts, needle],
  );

  const jumpToFirst = () => {
    if (visibleProjects[0]) {
      onOpenProject(visibleProjects[0].slug);
      setQuery('');
    } else if (artifactMatches[0]) {
      onOpenArtifact(artifactMatches[0].id);
      setQuery('');
    }
  };

  return (
    <aside className="app-sidebar" aria-label="导航">
      <div className="sidebar-brand">
        <BrandMark size={28} />
        <span className="sidebar-brand-name">{PRODUCT_NAME}</span>
      </div>

      <label className="sidebar-search">
        <Search size={15} aria-hidden="true" />
        <input
          ref={searchRef}
          value={query}
          onChange={(event) => setQuery(event.target.value)}
          onKeyDown={(event) => {
            if (event.key === 'Enter') jumpToFirst();
            if (event.key === 'Escape') {
              setQuery('');
              event.currentTarget.blur();
            }
          }}
          placeholder="跳转到项目或产物…"
          aria-label="跳转到项目或产物"
        />
        <kbd>⌘K</kbd>
      </label>

      <nav className="sidebar-nav">
        <div className="sidebar-section-label">工作区</div>
        <button type="button" className={cx('sidebar-item', activeSlug === null && 'is-active')} onClick={onOpenHome}>
          <LayoutGrid size={16} aria-hidden="true" />
          <span>项目</span>
          <span className="sidebar-count">{projects.length}</span>
        </button>

        <div className="sidebar-section-label">项目</div>
        {visibleProjects.map((project) => (
          <button
            key={project.id}
            type="button"
            className={cx('sidebar-item', activeSlug === project.slug && 'is-active')}
            onClick={() => onOpenProject(project.slug)}
          >
            <span className="project-dot" style={{ background: projectColor(project.slug) }} aria-hidden="true" />
            <span className="sidebar-item-label">{project.name}</span>
            <span className="sidebar-count">{project.artifactCount}</span>
          </button>
        ))}
        {needle && !visibleProjects.length && !artifactMatches.length ? (
          <div className="sidebar-empty">没有匹配的项目或产物</div>
        ) : null}

        {artifactMatches.length ? (
          <>
            <div className="sidebar-section-label">产物</div>
            {artifactMatches.map((artifact) => (
              <button
                key={artifact.id}
                type="button"
                className="sidebar-item"
                onClick={() => {
                  onOpenArtifact(artifact.id);
                  setQuery('');
                }}
              >
                <TypeGlyph type={artifact.type} size="sm" />
                <span className="sidebar-item-label">{artifact.title}</span>
              </button>
            ))}
          </>
        ) : null}
      </nav>

      <footer className="sidebar-footer">
        <ConnectionStatus detail={principal ? principal.tokenName : undefined} />
        <span className="sidebar-host" title={window.location.host}>{window.location.port ? `:${window.location.port}` : window.location.hostname}</span>
      </footer>
    </aside>
  );
}
