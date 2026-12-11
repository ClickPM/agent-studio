export type AppRoute =
  | { kind: 'login'; next: string }
  | { kind: 'home' }
  | { kind: 'project'; slug: string }
  | { kind: 'shared'; token: string }
  | { kind: 'sharedPlay'; token: string; screen: string | null }
  | { kind: 'artifactPlay'; id: string; screen: string | null; version: number | null }
  | {
      kind: 'artifact';
      id: string;
      panel: 'history' | null;
      historyVersion: number | null;
      compareFrom: number | null;
      compareTo: number | null;
      canvasVersion: number | null;
    };

export interface ArtifactRouteQuery {
  panel?: 'history' | null;
  v?: number | null;
  from?: number | null;
  to?: number | null;
}

export interface PlayRouteQuery {
  screen?: string | null;
  v?: number | null;
}

export function sanitizeNextPath(raw: string | null | undefined): string {
  if (!raw || !raw.startsWith('/') || raw.startsWith('//') || raw.startsWith('/\\')) return '/';
  if (raw === '/login' || raw === '/login/' || raw.startsWith('/login?')) return '/';
  return raw;
}

export function buildLoginUrl(currentPathWithSearch: string): string {
  const next = sanitizeNextPath(currentPathWithSearch);
  return next === '/' ? '/login' : `/login?next=${encodeURIComponent(next)}`;
}

export function parsePositiveInt(raw: string | null | undefined): number | null {
  if (!raw) return null;
  if (!/^[1-9]\d*$/.test(raw.trim())) return null;
  const value = Number.parseInt(raw.trim(), 10);
  return Number.isSafeInteger(value) && value >= 1 ? value : null;
}

export function parseRoute(pathname: string, search = ''): AppRoute {
  const params = new URLSearchParams(search);
  if (pathname === '/login' || pathname === '/login/') {
    return { kind: 'login', next: sanitizeNextPath(params.get('next')) };
  }

  const projectMatch = pathname.match(/^\/p\/([^/]+)\/?$/);
  if (projectMatch) {
    try {
      const slug = decodeURIComponent(projectMatch[1]);
      if (slug) return { kind: 'project', slug };
    } catch {
      return { kind: 'home' };
    }
  }

  const sharedPlayMatch = pathname.match(/^\/s\/([^/]+)\/play\/?$/);
  if (sharedPlayMatch) {
    try {
      const token = decodeURIComponent(sharedPlayMatch[1]);
      if (token) {
        const screen = params.get('screen')?.trim() || null;
        return { kind: 'sharedPlay', token, screen };
      }
    } catch {
      return { kind: 'home' };
    }
  }

  const sharedMatch = pathname.match(/^\/s\/([^/]+)\/?$/);
  if (sharedMatch) {
    try {
      const token = decodeURIComponent(sharedMatch[1]);
      if (token) return { kind: 'shared', token };
    } catch {
      return { kind: 'home' };
    }
  }

  const artifactPlayMatch = pathname.match(/^\/a\/([^/]+)\/play\/?$/);
  if (artifactPlayMatch) {
    try {
      const id = decodeURIComponent(artifactPlayMatch[1]);
      if (id) {
        const screen = params.get('screen')?.trim() || null;
        const version = parsePositiveInt(params.get('v'));
        return { kind: 'artifactPlay', id, screen, version };
      }
    } catch {
      return { kind: 'home' };
    }
  }

  const artifactMatch = pathname.match(/^\/a\/([^/]+)\/?$/);
  if (artifactMatch) {
    let id = '';
    try {
      id = decodeURIComponent(artifactMatch[1]);
    } catch {
      return { kind: 'home' };
    }
    if (!id) return { kind: 'home' };

    const panel = params.get('panel') === 'history' ? 'history' : null;
    const v = parsePositiveInt(params.get('v'));
    const fromRaw = parsePositiveInt(params.get('from'));
    const toRaw = parsePositiveInt(params.get('to'));

    if (panel === 'history') {
      if (fromRaw !== null && toRaw !== null) {
        return {
          kind: 'artifact',
          id,
          panel: 'history',
          historyVersion: null,
          compareFrom: Math.min(fromRaw, toRaw),
          compareTo: Math.max(fromRaw, toRaw),
          canvasVersion: null,
        };
      }
      return {
        kind: 'artifact',
        id,
        panel: 'history',
        historyVersion: v,
        compareFrom: null,
        compareTo: null,
        canvasVersion: null,
      };
    }

    return {
      kind: 'artifact',
      id,
      panel: null,
      historyVersion: null,
      compareFrom: null,
      compareTo: null,
      canvasVersion: v,
    };
  }

  return { kind: 'home' };
}

export function buildProjectUrl(slug: string): string {
  return `/p/${encodeURIComponent(slug)}`;
}

export function buildSharedUrl(token: string): string {
  return `/s/${encodeURIComponent(token)}`;
}

export function buildSharedPlayUrl(token: string, query?: { screen?: string | null }): string {
  const base = `/s/${encodeURIComponent(token)}/play`;
  const params = new URLSearchParams();
  const screen = query?.screen?.trim();
  if (screen) params.set('screen', screen);
  const qs = params.toString();
  return qs ? `${base}?${qs}` : base;
}

export function buildArtifactPlayUrl(id: string, query?: PlayRouteQuery): string {
  const base = `/a/${encodeURIComponent(id)}/play`;
  const params = new URLSearchParams();
  const screen = query?.screen?.trim();
  if (screen) params.set('screen', screen);
  if (typeof query?.v === 'number' && Number.isInteger(query.v) && query.v >= 1) {
    params.set('v', String(query.v));
  }
  const qs = params.toString();
  return qs ? `${base}?${qs}` : base;
}

export function buildArtifactUrl(id: string, query?: ArtifactRouteQuery): string {
  const base = `/a/${encodeURIComponent(id)}`;
  if (!query) return base;
  const params = new URLSearchParams();

  if (query.panel === 'history') {
    params.set('panel', 'history');
    const fromValid = typeof query.from === 'number' && Number.isInteger(query.from) && query.from >= 1;
    const toValid = typeof query.to === 'number' && Number.isInteger(query.to) && query.to >= 1;
    const vValid = typeof query.v === 'number' && Number.isInteger(query.v) && query.v >= 1;
    // v and from/to are mutually exclusive (§11).
    if (fromValid && toValid) {
      params.set('from', String(Math.min(query.from!, query.to!)));
      params.set('to', String(Math.max(query.from!, query.to!)));
    } else if (vValid) {
      params.set('v', String(query.v));
    }
  } else if (typeof query.v === 'number' && Number.isInteger(query.v) && query.v >= 1) {
    params.set('v', String(query.v));
  }

  const qs = params.toString();
  return qs ? `${base}?${qs}` : base;
}

export function defaultArtifactViewPath(type: string, files?: Array<{ path: string }>): string {
  switch (type) {
    case 'design':
      return 'project/home.dc.html';
    case 'slides':
      return 'project/slides/slide-01.dc.html';
    case 'data':
      return 'project/dashboard.html';
    case 'motion':
      return 'project/scenes/scene-01.html';
    case 'page':
      return 'index.html';
    default: {
      const htmlFile = files?.find((f) => f.path === 'index.html' || f.path.endsWith('.html'));
      return htmlFile ? htmlFile.path : '';
    }
  }
}
