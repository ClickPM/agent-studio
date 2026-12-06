import { create } from 'zustand';
import {
  connectStudioSocket,
  StudioApiError,
  studioClient,
  updateContentBaseVersion,
  type StudioEvent,
  type StudioSocketConnection,
  type WhoAmI,
} from '../api/client';
import type {
  ArtifactRecord,
  CommentAnchor,
  CommentRecord,
  DiagnosticRecord,
  TypeSpecRecord,
} from '../editors/types';

export type DrawerName = 'comments' | 'check' | 'export';
export type ThemeMode = 'dark' | 'light';
export type AuthState = 'unknown' | 'authenticated' | 'unauthenticated';

interface StudioState {
  authState: AuthState;
  principal: WhoAmI | null;
  types: TypeSpecRecord[];
  artifacts: ArtifactRecord[];
  activeArtifactId: string | null;
  activeArtifact: ArtifactRecord | null;
  contentBaseUrl: string;
  contentVersion: number;
  contentExpiresAt: number;
  comments: CommentRecord[];
  diagnostics: DiagnosticRecord[];
  revision: number;
  theme: ThemeMode;
  wsConnected: boolean;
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
  refreshArtifacts: () => Promise<void>;
  openArtifact: (id: string) => Promise<void>;
  refreshContentUrl: (id: string, version?: number) => Promise<void>;
  advanceContentVersion: (artifactId: string, version: number) => void;
  closeArtifact: () => void;
  createArtifact: (input: { type: string; title: string; designSystemId?: string }) => Promise<ArtifactRecord>;
  renameArtifact: (id: string, title: string) => Promise<void>;
  deleteArtifact: (id: string) => Promise<void>;
  refreshComments: () => Promise<void>;
  addComment: (body: string, anchor?: CommentAnchor) => Promise<CommentRecord>;
  replyToComment: (commentId: string, body: string) => Promise<CommentRecord>;
  resolveComment: (commentId: string) => Promise<void>;
  runCheck: () => Promise<void>;
  setDrawer: (drawer: DrawerName, open: boolean) => void;
  setTheme: (theme: ThemeMode) => void;
  toggleTheme: () => void;
  connectWS: () => void;
  disconnectWS: () => void;
  applySocketEvent: (event: StudioEvent) => void;
  upsertArtifact: (artifact: ArtifactRecord) => void;
  removeArtifact: (id: string) => void;
}

let socketConnection: StudioSocketConnection | null = null;
const CONTENT_REFRESH_MARGIN_MS = 60 * 60 * 1000;

function initialTheme(): ThemeMode {
  try {
    const saved = localStorage.getItem('agent-studio-theme');
    if (saved === 'light' || saved === 'dark') return saved;
  } catch {
    // Storage can be unavailable in privacy modes; dark remains the default.
  }
  return 'dark';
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

export const useStudioStore = create<StudioState>((set, get) => ({
  authState: 'unknown',
  principal: null,
  types: [],
  artifacts: [],
  activeArtifactId: null,
  activeArtifact: null,
  contentBaseUrl: '',
  contentVersion: 0,
  contentExpiresAt: 0,
  comments: [],
  diagnostics: [],
  revision: 0,
  theme: initialTheme(),
  wsConnected: false,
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
      activeArtifactId: null,
      activeArtifact: null,
      contentBaseUrl: '',
      contentVersion: 0,
      contentExpiresAt: 0,
      comments: [],
      diagnostics: [],
      revision: 0,
      commentsOpen: false,
      checkOpen: false,
      exportOpen: false,
    });
  },

  initialize: async () => {
    if (get().ready) return;
    set({ error: null });
    await Promise.all([get().refreshTypes(), get().refreshArtifacts()]);
    set({ ready: true });
  },

  refreshTypes: async () => {
    const result = await studioClient.listTypes();
    set({ types: result.types });
  },

  refreshArtifacts: async () => {
    const result = await studioClient.listArtifacts();
    set({ artifacts: result.artifacts });
  },

  openArtifact: async (id) => {
    set({
      loading: true,
      error: null,
      activeArtifactId: id,
      activeArtifact: null,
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
      set((state) => ({
        activeArtifact,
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
      set({ loading: false, error: error instanceof Error ? error.message : String(error) });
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
    } catch {
      // Keep existing URL if refresh fails transiently.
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
        activeArtifact: current.activeArtifact && current.activeArtifact.id === artifactId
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
    await studioClient.deleteArtifact(id);
    get().removeArtifact(id);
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
    const result = await studioClient.addComment(id, { body, anchor, author: 'You' });
    set((state) => ({ comments: [...state.comments, result.comment] }));
    return result.comment;
  },

  replyToComment: async (commentId, body) => {
    const id = get().activeArtifactId;
    if (!id) throw new Error('No active artifact');
    const result = await studioClient.replyToComment(id, commentId, { body, author: 'You' });
    set((state) => ({ comments: [...state.comments, result.comment] }));
    return result.comment;
  },

  resolveComment: async (commentId) => {
    const id = get().activeArtifactId;
    if (!id) return;
    await studioClient.resolveComment(id, commentId);
    set((state) => ({
      comments: state.comments.map((comment) => (comment.id === commentId ? { ...comment, status: 'resolved' } : comment)),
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

  connectWS: () => {
    if (socketConnection) return;
    socketConnection = connectStudioSocket({
      onStatus: (wsConnected) => set({ wsConnected }),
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
    if (event.type === 'version.created') {
      const artifact = artifactFromPayload(event.payload);
      const nextVersion = versionFromPayload(event.payload) ?? artifact?.currentVersion ?? null;
      if (artifact) {
        state.upsertArtifact(artifact);
        if (state.activeArtifactId === artifact.id) {
          set({ activeArtifact: artifact, revision: state.revision + 1 });
          if (nextVersion !== null) state.advanceContentVersion(artifact.id, nextVersion);
        }
      } else if (event.artifactId && event.artifactId === state.activeArtifactId) {
        set({ revision: state.revision + 1 });
        if (nextVersion !== null) state.advanceContentVersion(event.artifactId, nextVersion);
      }
      return;
    }
    if (event.type === 'artifact.created' || event.type === 'artifact.updated') {
      const artifact = artifactFromPayload(event.payload);
      if (artifact) {
        state.upsertArtifact(artifact);
        if (state.activeArtifactId === artifact.id) {
          set({ activeArtifact: artifact, revision: state.revision + 1 });
          if (typeof artifact.currentVersion === 'number' && artifact.currentVersion > 0) {
            state.advanceContentVersion(artifact.id, artifact.currentVersion);
          }
        }
      }
      return;
    }
    if (event.type === 'artifact.deleted') {
      const payload = event.payload as { id?: string; artifactId?: string } | undefined;
      const id = payload?.id ?? event.artifactId;
      if (id) state.removeArtifact(id);
      return;
    }
    if (event.type === 'comment.created' || event.type === 'comment.updated') {
      if (!event.artifactId || event.artifactId === state.activeArtifactId) void state.refreshComments();
      return;
    }
    if (event.type === 'files.changed') {
      if (!event.artifactId || event.artifactId === state.activeArtifactId) {
        set({ revision: state.revision + 1 });
        const nextVersion = versionFromPayload(event.payload);
        if (event.artifactId && nextVersion !== null) {
          state.advanceContentVersion(event.artifactId, nextVersion);
        }
      }
      return;
    }
    if (event.type === 'type.imported' || event.type === 'type.created') void state.refreshTypes();
  },

  upsertArtifact: (artifact) => {
    set((state) => {
      const exists = state.artifacts.some((item) => item.id === artifact.id);
      return {
        artifacts: exists
          ? state.artifacts.map((item) => (item.id === artifact.id ? artifact : item))
          : [artifact, ...state.artifacts],
      };
    });
  },

  removeArtifact: (id) => {
    set((state) => ({
      artifacts: state.artifacts.filter((artifact) => artifact.id !== id),
      ...(state.activeArtifactId === id
        ? {
            activeArtifactId: null,
            activeArtifact: null,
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
