import { create } from 'zustand';
import {
  buildHelloMessage,
  buildStateMessage,
  connectStudioSocket,
  isUnauthorizedError,
  StudioApiError,
  studioClient,
  updateContentBaseVersion,
  type StudioEvent,
  type StudioSocketConnection,
  type WhoAmI,
} from '../api/client';
import type {
  ActivityRecord,
  ArtifactRecord,
  CommentAnchor,
  CommentRecord,
  DiagnosticRecord,
  DSStatusRecord,
  ProjectRecord,
  TypeSpecRecord,
  VersionMetaRecord,
} from '../editors/types';
import { sanitizeNextPath } from '../router';

export type DrawerName = 'comments' | 'check' | 'export';
export type ThemeMode = 'dark' | 'light';
export type AuthState = 'unknown' | 'authenticated' | 'unauthenticated';

export type ActivityItemRecord = ActivityRecord;

interface StudioState {
  authState: AuthState;
  principal: WhoAmI | null;
  types: TypeSpecRecord[];
  projects: ProjectRecord[];
  activity: ActivityItemRecord[];
  artifacts: ArtifactRecord[];
  activeProjectSlug: string | null;
  activeProject: ProjectRecord | null;
  projectArtifacts: ArtifactRecord[];
  projectLoading: boolean;
  activeArtifactId: string | null;
  activeArtifact: ArtifactRecord | null;
  activeVersion: VersionMetaRecord | null;
  activeDesignSystem: DSStatusRecord | null;
  activeVersions: VersionMetaRecord[];
  activeVersionsNextBefore: number | null;
  contentBaseUrl: string;
  contentVersion: number;
  contentExpiresAt: number;
  comments: CommentRecord[];
  diagnostics: DiagnosticRecord[];
  revision: number;
  theme: ThemeMode;
  followAgent: boolean;
  wsConnected: boolean;
  currentPath: string;
  commentsOpen: boolean;
  checkOpen: boolean;
  exportOpen: boolean;
  ready: boolean;
  loading: boolean;
  checking: boolean;
  error: string | null;
  setError: (error: string | null) => void;
  checkAuth: () => Promise<boolean>;
  loginWithToken: (token: string) => Promise<WhoAmI>;
  logout: () => Promise<void>;
  markUnauthenticated: () => void;
  initialize: () => Promise<void>;
  refreshTypes: () => Promise<void>;
  refreshProjects: () => Promise<void>;
  refreshActivity: (project?: string) => Promise<void>;
  refreshArtifacts: () => Promise<void>;
  createProject: (input: { name: string; slug?: string; description?: string; designSystemId?: string }) => Promise<ProjectRecord>;
  openProject: (slug: string, includeDeleted?: boolean) => Promise<void>;
  refreshProjectArtifacts: (slug: string, includeDeleted?: boolean) => Promise<void>;
  openArtifact: (id: string) => Promise<void>;
  refreshVersions: (id: string, opts?: { append?: boolean }) => Promise<void>;
  rollbackActiveArtifact: (toVersion: number, message?: string) => Promise<VersionMetaRecord>;
  syncActiveDesignSystem: () => Promise<void>;
  refreshContentUrl: (id: string, version?: number) => Promise<void>;
  advanceContentVersion: (artifactId: string, version: number) => void;
  closeArtifact: () => void;
  createArtifact: (input: { project?: string; type: string; title: string; designSystemId?: string }) => Promise<ArtifactRecord>;
  renameArtifact: (id: string, title: string) => Promise<void>;
  deleteArtifact: (id: string) => Promise<void>;
  restoreArtifact: (id: string) => Promise<ArtifactRecord>;
  refreshComments: () => Promise<void>;
  addComment: (body: string, anchor?: CommentAnchor) => Promise<CommentRecord>;
  replyToComment: (commentId: string, body: string) => Promise<CommentRecord>;
  resolveComment: (commentId: string) => Promise<void>;
  runCheck: () => Promise<void>;
  setDrawer: (drawer: DrawerName, open: boolean) => void;
  setTheme: (theme: ThemeMode) => void;
  toggleTheme: () => void;
  setFollowAgent: (follow: boolean) => void;
  toggleFollowAgent: () => void;
  setCurrentPath: (path: string) => void;
  sendClientState: (override?: { visible?: boolean; focused?: boolean; follow?: boolean; path?: string }) => void;
  connectWS: () => void;
  disconnectWS: () => void;
  applySocketEvent: (event: StudioEvent) => void;
  upsertProject: (project: ProjectRecord) => void;
  upsertArtifact: (artifact: ArtifactRecord) => void;
  removeArtifact: (id: string, deletedAt?: string) => void;
}

let socketConnection: StudioSocketConnection | null = null;
let navigateHandler: ((path: string) => void) | null = null;
let syntheticActivityId = -1;
const CONTENT_REFRESH_MARGIN_MS = 60 * 60 * 1000;
const FOLLOW_STORAGE_KEY = 'agent-studio-follow';

export function setSocketNavigateHandler(handler: ((path: string) => void) | null): void {
  navigateHandler = handler;
}

function createClientId(): string {
  try {
    if (typeof crypto !== 'undefined' && typeof crypto.randomUUID === 'function') {
      return `wb-${crypto.randomUUID()}`;
    }
  } catch {
    // Fallback below.
  }
  return `wb-${Date.now().toString(36)}-${Math.random().toString(36).slice(2, 10)}`;
}

const TAB_CLIENT_ID = createClientId();

function initialTheme(): ThemeMode {
  try {
    const saved = localStorage.getItem('agent-studio-theme');
    if (saved === 'light' || saved === 'dark') return saved;
  } catch {
    // Storage can be unavailable in privacy modes; dark remains the default.
  }
  return 'dark';
}

export function readInitialFollow(): boolean {
  try {
    const saved = localStorage.getItem(FOLLOW_STORAGE_KEY);
    if (saved === 'false') return false;
    if (saved === 'true') return true;
  } catch {
    // Default to true when storage is unavailable.
  }
  return true;
}

function readVisibilityAndFocus(): { visible: boolean; focused: boolean } {
  if (typeof document === 'undefined') return { visible: true, focused: true };
  return {
    visible: document.visibilityState !== 'hidden',
    focused: typeof document.hasFocus === 'function' ? document.hasFocus() : true,
  };
}

function artifactFromPayload(payload: unknown): ArtifactRecord | null {
  if (!payload || typeof payload !== 'object') return null;
  const value = payload as Record<string, unknown>;
  const candidate = value.artifact && typeof value.artifact === 'object' ? value.artifact : value;
  const record = candidate as Record<string, unknown>;
  if (typeof record.id === 'string' && typeof record.type === 'string' && typeof record.title === 'string') {
    return record as unknown as ArtifactRecord;
  }
  return null;
}

function projectFromPayload(payload: unknown): ProjectRecord | null {
  if (!payload || typeof payload !== 'object') return null;
  const value = payload as Record<string, unknown>;
  const candidate = value.project && typeof value.project === 'object' ? value.project : value;
  const record = candidate as Record<string, unknown>;
  if (typeof record.id === 'string' && typeof record.slug === 'string' && typeof record.name === 'string') {
    return record as unknown as ProjectRecord;
  }
  return null;
}

function versionMetaFromPayload(payload: unknown): VersionMetaRecord | null {
  if (!payload || typeof payload !== 'object') return null;
  const value = payload as Record<string, unknown>;
  if (!value.version || typeof value.version !== 'object') return null;
  const candidate = value.version as Record<string, unknown>;
  if (typeof candidate.number !== 'number' || !Number.isInteger(candidate.number) || candidate.number < 1) {
    return null;
  }
  if (typeof candidate.kind !== 'string' || typeof candidate.tokenName !== 'string') {
    return null;
  }
  const rawChanges = (candidate.changes && typeof candidate.changes === 'object'
    ? candidate.changes
    : {}) as Record<string, unknown>;
  return {
    number: candidate.number,
    kind: candidate.kind,
    message: typeof candidate.message === 'string' ? candidate.message : '',
    actor: typeof candidate.actor === 'string' ? candidate.actor : 'agent',
    tokenName: candidate.tokenName,
    agentLabel: typeof candidate.agentLabel === 'string' ? candidate.agentLabel : '',
    createdAt: typeof candidate.createdAt === 'string' ? candidate.createdAt : new Date().toISOString(),
    restoredFrom: typeof candidate.restoredFrom === 'number' ? candidate.restoredFrom : undefined,
    fileCount: typeof candidate.fileCount === 'number' ? candidate.fileCount : 0,
    totalBytes: typeof candidate.totalBytes === 'number' ? candidate.totalBytes : 0,
    changes: {
      added: Array.isArray(rawChanges.added) ? rawChanges.added.filter((x): x is string => typeof x === 'string') : [],
      modified: Array.isArray(rawChanges.modified) ? rawChanges.modified.filter((x): x is string => typeof x === 'string') : [],
      deleted: Array.isArray(rawChanges.deleted) ? rawChanges.deleted.filter((x): x is string => typeof x === 'string') : [],
    },
  };
}

function versionFromPayload(payload: unknown): number | null {
  if (!payload || typeof payload !== 'object') return null;
  const value = payload as Record<string, unknown>;
  if (typeof value.version === 'number' && Number.isInteger(value.version) && value.version > 0) {
    return value.version;
  }
  if (value.version && typeof value.version === 'object') {
    const num = (value.version as Record<string, unknown>).number;
    if (typeof num === 'number' && Number.isInteger(num) && num > 0) {
      return num;
    }
  }
  return null;
}

function mergeVersionList(existing: VersionMetaRecord[], incoming: VersionMetaRecord[]): VersionMetaRecord[] {
  const byNumber = new Map<number, VersionMetaRecord>();
  for (const item of existing) byNumber.set(item.number, item);
  for (const item of incoming) byNumber.set(item.number, item);
  return Array.from(byNumber.values()).sort((a, b) => b.number - a.number);
}

function stripPathQuery(path: string): string {
  const idx = path.search(/[?#]/);
  const base = idx >= 0 ? path.slice(0, idx) : path;
  return base.length > 1 ? base.replace(/\/+$/, '') : base;
}

async function fetchAllArtifacts(filters: {
  project?: string;
  type?: string;
  q?: string;
  includeDeleted?: boolean;
}): Promise<ArtifactRecord[]> {
  const all: ArtifactRecord[] = [];
  const seen = new Set<string>();
  let cursor: string | undefined;
  for (;;) {
    const res = await studioClient.listArtifacts({
      ...filters,
      limit: 200,
      cursor,
    });
    for (const item of res.artifacts) {
      if (!seen.has(item.id)) {
        seen.add(item.id);
        all.push(item);
      }
    }
    if (!res.nextCursor || res.nextCursor === cursor) break;
    cursor = res.nextCursor;
  }
  return all;
}

function activityFromEvent(event: StudioEvent): ActivityItemRecord | null {
  const payload = (event.payload && typeof event.payload === 'object' ? event.payload : {}) as Record<string, unknown>;
  const action = typeof payload.action === 'string' ? payload.action : '';
  if (!action) return null;
  const artifactId =
    typeof payload.artifactId === 'string' && payload.artifactId
      ? payload.artifactId
      : event.artifactId || null;
  const projectId =
    typeof payload.projectId === 'string' && payload.projectId
      ? payload.projectId
      : event.projectId || null;
  const versionNumber =
    typeof payload.versionNumber === 'number' && Number.isInteger(payload.versionNumber)
      ? payload.versionNumber
      : null;
  const artifactTitle =
    typeof payload.artifactTitle === 'string' && payload.artifactTitle
      ? payload.artifactTitle
      : undefined;
  const ts =
    typeof event.timestamp === 'number' && event.timestamp > 0
      ? new Date(event.timestamp).toISOString()
      : new Date().toISOString();
  const id = syntheticActivityId--;
  return {
    id,
    ts,
    actor: event.actor?.actor ?? (typeof payload.actor === 'string' ? payload.actor : 'agent'),
    tokenName: event.actor?.tokenName ?? (typeof payload.tokenName === 'string' ? payload.tokenName : ''),
    agentLabel: event.actor?.agentLabel ?? (typeof payload.agentLabel === 'string' ? payload.agentLabel : ''),
    projectId,
    artifactId,
    artifactTitle,
    action,
    versionNumber,
  };
}

export const useStudioStore = create<StudioState>((set, get) => ({
  authState: 'unknown',
  principal: null,
  types: [],
  projects: [],
  activity: [],
  artifacts: [],
  activeProjectSlug: null,
  activeProject: null,
  projectArtifacts: [],
  projectLoading: false,
  activeArtifactId: null,
  activeArtifact: null,
  activeVersion: null,
  activeDesignSystem: null,
  activeVersions: [],
  activeVersionsNextBefore: null,
  contentBaseUrl: '',
  contentVersion: 0,
  contentExpiresAt: 0,
  comments: [],
  diagnostics: [],
  revision: 0,
  theme: initialTheme(),
  followAgent: readInitialFollow(),
  wsConnected: false,
  currentPath: typeof window !== 'undefined' ? window.location.pathname + window.location.search : '/',
  commentsOpen: false,
  checkOpen: false,
  exportOpen: false,
  ready: false,
  loading: false,
  checking: false,
  error: null,

  setError: (error) => set({ error }),

  checkAuth: async () => {
    try {
      const principal = await studioClient.whoami();
      set({ authState: 'authenticated', principal, error: null });
      return true;
    } catch (cause) {
      if (cause instanceof StudioApiError && cause.status === 401) {
        get().markUnauthenticated();
        return false;
      }
      set({ authState: 'unauthenticated', principal: null, ready: false });
      return false;
    }
  },

  loginWithToken: async (token) => {
    const principal = await studioClient.createSession(token);
    set({ authState: 'authenticated', principal, error: null });
    return principal;
  },

  logout: async () => {
    try {
      await studioClient.deleteSession();
    } catch {
      // Clear local session state even if the server already invalidated the cookie.
    }
    get().markUnauthenticated();
  },

  markUnauthenticated: () => {
    get().disconnectWS();
    set({
      authState: 'unauthenticated',
      principal: null,
      ready: false,
      loading: false,
      projectLoading: false,
      activeProjectSlug: null,
      activeProject: null,
      projectArtifacts: [],
      activeArtifactId: null,
      activeArtifact: null,
      activeVersion: null,
      activeDesignSystem: null,
      activeVersions: [],
      activeVersionsNextBefore: null,
      contentBaseUrl: '',
      contentVersion: 0,
      contentExpiresAt: 0,
      comments: [],
      diagnostics: [],
      revision: 0,
      commentsOpen: false,
      checkOpen: false,
      exportOpen: false,
      error: null,
    });
  },

  initialize: async () => {
    if (get().ready) return;
    set({ error: null });
    await Promise.all([
      get().refreshTypes(),
      get().refreshProjects(),
      get().refreshArtifacts(),
      get().refreshActivity(),
    ]);
    set({ ready: true });
  },

  refreshTypes: async () => {
    const result = await studioClient.listTypes();
    set({ types: result.types });
  },

  refreshProjects: async () => {
    const result = await studioClient.listProjects();
    set({ projects: result.projects });
  },

  refreshActivity: async (project) => {
    const result = await studioClient.listActivity({ project, limit: 50 });
    set({ activity: result.activity });
  },

  refreshArtifacts: async () => {
    const artifacts = await fetchAllArtifacts({ includeDeleted: false });
    set({ artifacts: artifacts.filter((a) => !a.deletedAt) });
  },

  createProject: async (input) => {
    const result = await studioClient.createProject(input);
    get().upsertProject(result.project);
    return result.project;
  },

  openProject: async (slug, includeDeleted = false) => {
    set({ activeProjectSlug: slug, projectLoading: true, error: null });
    try {
      const [projRes, projectArtifacts] = await Promise.all([
        studioClient.getProject(slug),
        fetchAllArtifacts({ project: slug, includeDeleted }),
      ]);
      if (get().activeProjectSlug !== slug) return;
      get().upsertProject(projRes.project);
      set({
        activeProject: projRes.project,
        projectArtifacts,
        projectLoading: false,
      });
    } catch (cause) {
      if (get().activeProjectSlug !== slug) return;
      set({
        projectLoading: false,
        activeProject: null,
        projectArtifacts: [],
        error: isUnauthorizedError(cause) ? null : cause instanceof Error ? cause.message : String(cause),
      });
    }
  },

  refreshProjectArtifacts: async (slug, includeDeleted = false) => {
    const projectArtifacts = await fetchAllArtifacts({ project: slug, includeDeleted });
    if (get().activeProjectSlug !== slug) return;
    set({ projectArtifacts });
  },

  openArtifact: async (id) => {
    set({
      loading: true,
      error: null,
      activeArtifactId: id,
      activeArtifact: null,
      activeVersion: null,
      activeDesignSystem: null,
      activeVersions: [],
      activeVersionsNextBefore: null,
      contentBaseUrl: '',
      contentVersion: 0,
      contentExpiresAt: 0,
      comments: [],
      diagnostics: [],
      revision: 0,
    });
    try {
      const [detail, comments, content] = await Promise.all([
        studioClient.getArtifact(id),
        studioClient.listComments(id, true),
        studioClient.getContentUrl(id),
      ]);
      if (get().activeArtifactId !== id) return;
      const activeArtifact = detail.artifact;
      // Ensure the owning project is in store.projects for the breadcrumb.
      if (activeArtifact.projectId && !get().projects.some((p) => p.id === activeArtifact.projectId)) {
        void studioClient
          .getProject(activeArtifact.projectId)
          .then((res) => get().upsertProject(res.project))
          .catch((cause) => {
            if (get().activeArtifactId === id && !isUnauthorizedError(cause)) {
              set({ error: cause instanceof Error ? cause.message : String(cause) });
            }
          });
      }
      set((state) => ({
        activeArtifact,
        activeVersion: detail.version,
        activeDesignSystem: detail.designSystem,
        contentBaseUrl: content.baseUrl,
        contentVersion: content.version,
        contentExpiresAt: Date.parse(content.expiresAt) || 0,
        loading: false,
        comments: comments.comments,
        types: state.types.some((type) => type.id === detail.typeSpec.id)
          ? state.types.map((type) => (type.id === detail.typeSpec.id ? detail.typeSpec : type))
          : [...state.types, detail.typeSpec],
      }));
    } catch (error) {
      if (get().activeArtifactId !== id) return;
      set({
        loading: false,
        error: isUnauthorizedError(error) ? null : error instanceof Error ? error.message : String(error),
      });
    }
  },

  refreshVersions: async (id, opts = {}) => {
    const before = opts.append ? (get().activeVersionsNextBefore ?? undefined) : undefined;
    const result = await studioClient.listVersions(id, { limit: 200, before });
    if (get().activeArtifactId !== id) return;
    set((state) => ({
      activeVersions: opts.append
        ? mergeVersionList(state.activeVersions, result.versions)
        : mergeVersionList(result.versions, []),
      activeVersionsNextBefore: result.nextBefore,
    }));
  },

  rollbackActiveArtifact: async (toVersion, message) => {
    const state = get();
    const id = state.activeArtifactId;
    const baseVersion = state.activeArtifact?.currentVersion;
    if (!id) throw new Error('No active artifact');
    const result = await studioClient.rollbackArtifact(id, {
      toVersion,
      baseVersion,
      message,
    });
    if (get().activeArtifactId === id) {
      set((current) => ({
        activeArtifact: result.artifact,
        activeVersion: result.version,
        activeVersions: mergeVersionList(current.activeVersions, [result.version]),
        revision: current.revision + 1,
      }));
      get().upsertArtifact(result.artifact);
      get().advanceContentVersion(id, result.version.number);
    }
    return result.version;
  },

  syncActiveDesignSystem: async () => {
    const state = get();
    const id = state.activeArtifactId;
    const baseVersion = state.activeArtifact?.currentVersion;
    if (!id) throw new Error('No active artifact');
    const result = await studioClient.installDesignSystem(id, { baseVersion });
    if (get().activeArtifactId !== id) return;
    const detail = await studioClient.getArtifact(id);
    if (get().activeArtifactId !== id) return;
    set((current) => ({
      activeArtifact: detail.artifact,
      activeVersion: result.version ?? detail.version,
      activeDesignSystem: detail.designSystem,
      activeVersions: result.version
        ? mergeVersionList(current.activeVersions, [result.version])
        : current.activeVersions,
      revision: current.revision + 1,
    }));
    get().upsertArtifact(detail.artifact);
    if (result.version?.number) {
      get().advanceContentVersion(id, result.version.number);
    }
  },

  refreshContentUrl: async (id, version) => {
    try {
      const content = await studioClient.getContentUrl(id, version);
      if (get().activeArtifactId !== id) return;
      set({
        contentBaseUrl: content.baseUrl,
        contentVersion: content.version,
        contentExpiresAt: Date.parse(content.expiresAt) || 0,
      });
    } catch (cause) {
      if (get().activeArtifactId === id && !isUnauthorizedError(cause)) {
        set({ error: cause instanceof Error ? cause.message : String(cause) });
      }
    }
  },

  advanceContentVersion: (artifactId, version) => {
    const state = get();
    if (state.activeArtifactId !== artifactId || version < 1) return;
    const now = Date.now();
    const needsRefresh =
      !state.contentBaseUrl ||
      (state.contentExpiresAt > 0 && state.contentExpiresAt - now < CONTENT_REFRESH_MARGIN_MS);
    if (state.contentBaseUrl) {
      const nextUrl = updateContentBaseVersion(state.contentBaseUrl, version);
      set((current) => ({
        contentBaseUrl: nextUrl,
        contentVersion: version,
        activeArtifact:
          current.activeArtifact && current.activeArtifact.id === artifactId
            ? { ...current.activeArtifact, currentVersion: version }
            : current.activeArtifact,
      }));
    }
    if (needsRefresh) {
      void get().refreshContentUrl(artifactId, version);
    }
  },

  closeArtifact: () => {
    set({
      activeArtifactId: null,
      activeArtifact: null,
      activeVersion: null,
      activeDesignSystem: null,
      activeVersions: [],
      activeVersionsNextBefore: null,
      contentBaseUrl: '',
      contentVersion: 0,
      contentExpiresAt: 0,
      comments: [],
      diagnostics: [],
      revision: 0,
      commentsOpen: false,
      checkOpen: false,
      exportOpen: false,
      error: null,
    });
  },

  createArtifact: async (input) => {
    const result = await studioClient.createArtifact(input);
    get().upsertArtifact(result.artifact);
    return result.artifact;
  },

  renameArtifact: async (id, title) => {
    const nextTitle = title.trim();
    if (!nextTitle) return;
    const result = await studioClient.updateArtifact(id, { title: nextTitle });
    get().upsertArtifact(result.artifact);
  },

  deleteArtifact: async (id) => {
    const result = await studioClient.deleteArtifact(id);
    get().removeArtifact(id, result.artifact?.deletedAt);
  },

  restoreArtifact: async (id) => {
    const result = await studioClient.restoreArtifact(id);
    get().upsertArtifact(result.artifact);
    return result.artifact;
  },

  refreshComments: async () => {
    const id = get().activeArtifactId;
    if (!id) return;
    const result = await studioClient.listComments(id, true);
    if (get().activeArtifactId === id) set({ comments: result.comments });
  },

  addComment: async (body, anchor) => {
    const id = get().activeArtifactId;
    if (!id) throw new Error('No active artifact');
    const result = await studioClient.addComment(id, { body, anchor });
    set((state) => ({ comments: [...state.comments, result.comment] }));
    return result.comment;
  },

  replyToComment: async (commentId, body) => {
    const id = get().activeArtifactId;
    if (!id) throw new Error('No active artifact');
    const result = await studioClient.replyToComment(id, commentId, { body });
    set((state) => ({ comments: [...state.comments, result.comment] }));
    return result.comment;
  },

  resolveComment: async (commentId) => {
    const id = get().activeArtifactId;
    if (!id) return;
    await studioClient.resolveComment(id, commentId);
    set((state) => ({
      comments: state.comments.map((comment) =>
        comment.id === commentId ? { ...comment, status: 'resolved' } : comment,
      ),
    }));
  },

  runCheck: async () => {
    const id = get().activeArtifactId;
    if (!id) return;
    set({ checking: true, error: null });
    try {
      const result = await studioClient.check(id);
      set({ diagnostics: result.diagnostics, checking: false, checkOpen: true });
    } catch (error) {
      set({ checking: false, error: error instanceof Error ? error.message : String(error) });
      throw error;
    }
  },

  setDrawer: (drawer, open) => {
    if (drawer === 'comments') set({ commentsOpen: open });
    if (drawer === 'check') set({ checkOpen: open });
    if (drawer === 'export') set({ exportOpen: open });
  },

  setTheme: (theme) => {
    set({ theme });
    document.documentElement.classList.toggle('theme-light', theme === 'light');
    document.documentElement.style.colorScheme = theme;
    try {
      localStorage.setItem('agent-studio-theme', theme);
    } catch {
      // Theme still applies for this session.
    }
  },

  toggleTheme: () => get().setTheme(get().theme === 'dark' ? 'light' : 'dark'),

  setFollowAgent: (followAgent) => {
    set({ followAgent });
    try {
      localStorage.setItem(FOLLOW_STORAGE_KEY, followAgent ? 'true' : 'false');
    } catch {
      // Preference still applies for this tab session.
    }
    get().sendClientState({ follow: followAgent });
  },

  toggleFollowAgent: () => get().setFollowAgent(!get().followAgent),

  setCurrentPath: (path) => {
    if (get().currentPath === path) return;
    set({ currentPath: path });
    get().sendClientState({ path });
  },

  sendClientState: (override) => {
    if (!socketConnection) return;
    const state = get();
    const vf = readVisibilityAndFocus();
    const msg = buildStateMessage(
      override?.follow ?? state.followAgent,
      override?.path ?? state.currentPath,
      override?.visible ?? vf.visible,
      override?.focused ?? vf.focused,
    );
    socketConnection.send(msg);
  },

  connectWS: () => {
    if (socketConnection) return;
    socketConnection = connectStudioSocket({
      onStatus: (wsConnected) => set({ wsConnected }),
      onOpen: (send) => {
        const state = get();
        const vf = readVisibilityAndFocus();
        send(buildHelloMessage(TAB_CLIENT_ID, state.followAgent, state.currentPath));
        send(buildStateMessage(state.followAgent, state.currentPath, vf.visible, vf.focused));
      },
      onEvent: (event) => get().applySocketEvent(event),
    });
  },

  disconnectWS: () => {
    socketConnection?.close();
    socketConnection = null;
    set({ wsConnected: false });
  },

  applySocketEvent: (event) => {
    const state = get();
    if (event.type === 'workbench.navigate') {
      if (!state.followAgent) return;
      const payload = event.payload as { path?: unknown } | undefined;
      if (typeof payload?.path === 'string' && payload.path.startsWith('/') && !payload.path.startsWith('//')) {
        const safe = sanitizeNextPath(payload.path);
        if (stripPathQuery(state.currentPath) === stripPathQuery(safe)) return;
        navigateHandler?.(safe);
      }
      return;
    }

    if (event.type === 'project.created' || event.type === 'project.updated') {
      const project = projectFromPayload(event.payload);
      if (project) state.upsertProject(project);
      return;
    }

    if (event.type === 'agent.activity') {
      const item = activityFromEvent(event);
      if (item) {
        set((current) => ({
          activity: [item, ...current.activity].slice(0, 100),
        }));
      }
      return;
    }

    if (event.type === 'version.created') {
      const artifact = artifactFromPayload(event.payload);
      const versionMeta = versionMetaFromPayload(event.payload);
      const nextVersion = versionFromPayload(event.payload) ?? artifact?.currentVersion ?? null;
      const eventArtifactId = artifact?.id ?? event.artifactId ?? null;
      if (artifact) {
        state.upsertArtifact(artifact);
        if (state.activeArtifactId === artifact.id) {
          let needsDSRefresh = false;
          set((current) => {
            let nextDS = current.activeDesignSystem;
            if (!artifact.designSystemId) {
              nextDS = null;
            } else if (nextDS && nextDS.designSystemId === artifact.designSystemId) {
              const installedVersion = artifact.designSystemVersion ?? nextDS.installedVersion;
              const latestVersion = Math.max(nextDS.latestVersion, installedVersion);
              nextDS = {
                ...nextDS,
                installedVersion,
                latestVersion,
                outdated: installedVersion < latestVersion,
              };
            } else {
              needsDSRefresh = true;
            }
            return {
              activeArtifact: artifact,
              activeVersion: versionMeta ?? current.activeVersion,
              activeDesignSystem: nextDS,
              activeVersions: versionMeta
                ? mergeVersionList(current.activeVersions, [versionMeta])
                : current.activeVersions,
              revision: current.revision + 1,
            };
          });
          if (nextVersion !== null) state.advanceContentVersion(artifact.id, nextVersion);
          if (needsDSRefresh) {
            void studioClient
              .getArtifact(artifact.id)
              .then((detail) => {
                if (get().activeArtifactId === artifact.id) {
                  set({ activeDesignSystem: detail.designSystem });
                }
              })
              .catch((cause) => {
                if (get().activeArtifactId === artifact.id && !isUnauthorizedError(cause)) {
                  set({ error: cause instanceof Error ? cause.message : String(cause) });
                }
              });
          }
        }
      } else if (event.artifactId && event.artifactId === state.activeArtifactId) {
        set((current) => ({
          activeVersion: versionMeta ?? current.activeVersion,
          activeVersions: versionMeta
            ? mergeVersionList(current.activeVersions, [versionMeta])
            : current.activeVersions,
          revision: current.revision + 1,
        }));
        if (nextVersion !== null) state.advanceContentVersion(event.artifactId, nextVersion);
      }
      if (
        eventArtifactId &&
        nextVersion !== null &&
        state.activeDesignSystem &&
        state.activeDesignSystem.designSystemId === eventArtifactId
      ) {
        set((current) => {
          if (!current.activeDesignSystem || current.activeDesignSystem.designSystemId !== eventArtifactId) {
            return {};
          }
          const latestVersion = Math.max(current.activeDesignSystem.latestVersion, nextVersion);
          return {
            activeDesignSystem: {
              ...current.activeDesignSystem,
              latestVersion,
              outdated: current.activeDesignSystem.installedVersion < latestVersion,
            },
          };
        });
      }
      return;
    }

    if (event.type === 'artifact.created' || event.type === 'artifact.updated' || event.type === 'artifact.restored') {
      const artifact = artifactFromPayload(event.payload);
      if (artifact) {
        state.upsertArtifact(artifact);
        if (state.activeArtifactId === artifact.id) {
          set((current) => ({ activeArtifact: artifact, revision: current.revision + 1 }));
          if (typeof artifact.currentVersion === 'number' && artifact.currentVersion > 0) {
            state.advanceContentVersion(artifact.id, artifact.currentVersion);
          }
        }
      }
      return;
    }

    if (event.type === 'artifact.deleted') {
      const artifact = artifactFromPayload(event.payload);
      const payload = event.payload as { id?: string; deletedAt?: string } | undefined;
      const id = artifact?.id ?? payload?.id ?? event.artifactId;
      const deletedAt = artifact?.deletedAt ?? payload?.deletedAt;
      if (id) state.removeArtifact(id, deletedAt);
      return;
    }

    if (event.type === 'comment.created' || event.type === 'comment.updated') {
      if (!event.artifactId || event.artifactId === state.activeArtifactId) void state.refreshComments();
      return;
    }

    if (event.type === 'files.changed') {
      if (!event.artifactId || event.artifactId === state.activeArtifactId) {
        set((current) => ({ revision: current.revision + 1 }));
        const nextVersion = versionFromPayload(event.payload);
        if (event.artifactId && nextVersion !== null) {
          state.advanceContentVersion(event.artifactId, nextVersion);
        }
      }
      return;
    }

    if (event.type === 'type.imported' || event.type === 'type.created') void state.refreshTypes();
  },

  upsertProject: (project) => {
    set((state) => {
      const exists = state.projects.some((item) => item.id === project.id);
      return {
        projects: exists
          ? state.projects.map((item) => (item.id === project.id ? project : item))
          : [...state.projects, project],
        activeProject:
          state.activeProject && state.activeProject.id === project.id
            ? project
            : state.activeProject,
      };
    });
  },

  upsertArtifact: (artifact) => {
    set((state) => {
      const isDeleted = Boolean(artifact.deletedAt);
      const existsInAll = state.artifacts.some((item) => item.id === artifact.id);
      const nextArtifacts = isDeleted
        ? state.artifacts.filter((item) => item.id !== artifact.id)
        : existsInAll
          ? state.artifacts.map((item) => (item.id === artifact.id ? artifact : item))
          : [artifact, ...state.artifacts];

      let nextProjectArtifacts = state.projectArtifacts;
      if (state.activeProject && artifact.projectId === state.activeProject.id) {
        const existsInProj = state.projectArtifacts.some((item) => item.id === artifact.id);
        nextProjectArtifacts = existsInProj
          ? state.projectArtifacts.map((item) => (item.id === artifact.id ? artifact : item))
          : [artifact, ...state.projectArtifacts];
      } else if (state.activeProject && artifact.projectId && artifact.projectId !== state.activeProject.id) {
        // Artifact moved to another project.
        nextProjectArtifacts = state.projectArtifacts.filter((item) => item.id !== artifact.id);
      }

      return {
        artifacts: nextArtifacts,
        projectArtifacts: nextProjectArtifacts,
      };
    });
  },

  removeArtifact: (id, deletedAt) => {
    set((state) => ({
      artifacts: state.artifacts.filter((artifact) => artifact.id !== id),
      projectArtifacts: deletedAt
        ? state.projectArtifacts.map((artifact) =>
            artifact.id === id ? { ...artifact, deletedAt } : artifact,
          )
        : state.projectArtifacts.filter((artifact) => artifact.id !== id),
      ...(state.activeArtifactId === id
        ? {
            activeArtifactId: null,
            activeArtifact: null,
            activeVersion: null,
            activeDesignSystem: null,
            activeVersions: [],
            activeVersionsNextBefore: null,
            contentBaseUrl: '',
            contentVersion: 0,
            contentExpiresAt: 0,
            comments: [],
            diagnostics: [],
            revision: 0,
          }
        : {}),
    }));
  },
}));
