import { create } from 'zustand';
import { connectStudioSocket, studioClient, type StudioEvent, type StudioSocketConnection } from '../api/client';
import type {
  ArtifactRecord,
  CommentAnchor,
  CommentRecord,
  DiagnosticRecord,
  TypeSpecRecord,
} from '../editors/types';

export type DrawerName = 'comments' | 'check' | 'export';
export type ThemeMode = 'dark' | 'light';

interface StudioState {
  types: TypeSpecRecord[];
  artifacts: ArtifactRecord[];
  activeArtifactId: string | null;
  activeArtifact: ArtifactRecord | null;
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
  initialize: () => Promise<void>;
  refreshTypes: () => Promise<void>;
  refreshArtifacts: () => Promise<void>;
  openArtifact: (id: string) => Promise<void>;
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

export const useStudioStore = create<StudioState>((set, get) => ({
  types: [],
  artifacts: [],
  activeArtifactId: null,
  activeArtifact: null,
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
    set({ loading: true, error: null, activeArtifactId: id, activeArtifact: null, comments: [], diagnostics: [], revision: 0 });
    try {
      const [detail, comments] = await Promise.all([
        studioClient.getArtifact(id),
        studioClient.listComments(id, true),
      ]);
      const activeArtifact = detail.artifact;
      set((state) => ({
        activeArtifact,
        loading: false,
        comments: comments.comments,
        types: state.types.some((type) => type.id === detail.typeSpec.id)
          ? state.types.map((type) => (type.id === detail.typeSpec.id ? detail.typeSpec : type))
          : [...state.types, detail.typeSpec],
      }));
    } catch (error) {
      set({ loading: false, error: error instanceof Error ? error.message : String(error) });
    }
  },

  closeArtifact: () => {
    set({
      activeArtifactId: null,
      activeArtifact: null,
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
    if (event.type === 'artifact.created' || event.type === 'artifact.updated') {
      const artifact = artifactFromPayload(event.payload);
      if (artifact) {
        state.upsertArtifact(artifact);
        if (state.activeArtifactId === artifact.id) set({ activeArtifact: artifact, revision: state.revision + 1 });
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
        ? { activeArtifactId: null, activeArtifact: null, comments: [], diagnostics: [], revision: 0 }
        : {}),
    }));
  },
}));
