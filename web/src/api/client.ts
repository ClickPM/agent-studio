import type {
  ArtifactRecord,
  CommentAnchor,
  CommentRecord,
  DiagnosticRecord,
  EditorAPI,
  ExportResultRecord,
  TypeSpecRecord,
} from '../editors/types';

const API_BASE = '';

export interface ArtifactDetail {
  artifact: ArtifactRecord;
  typeSpec: TypeSpecRecord;
  files: string[];
}

export interface CheckResult {
  diagnostics: DiagnosticRecord[];
  errorCount: number;
  warningCount: number;
  passed: boolean;
}

export interface TasteResult {
  profile: Record<string, unknown>;
  tokens: Record<string, unknown>;
}

export interface StudioEvent {
  type: string;
  artifactId?: string;
  payload?: unknown;
  timestamp: number;
}

export class StudioApiError extends Error {
  readonly status: number;

  constructor(message: string, status: number) {
    super(message);
    this.name = 'StudioApiError';
    this.status = status;
  }
}

function joinUrl(base: string, path: string): string {
  return `${base.replace(/\/$/, '')}${path}`;
}

function query(params: Record<string, string | number | boolean | undefined>): string {
  const search = new URLSearchParams();
  for (const [key, value] of Object.entries(params)) {
    if (value !== undefined) search.set(key, String(value));
  }
  const result = search.toString();
  return result ? `?${result}` : '';
}

async function request<T>(base: string, path: string, init?: RequestInit): Promise<T> {
  const response = await fetch(joinUrl(base, path), {
    ...init,
    headers: {
      ...(init?.body ? { 'Content-Type': 'application/json' } : {}),
      ...init?.headers,
    },
  });
  if (response.status === 204) return undefined as T;
  const text = await response.text();
  let data: unknown = undefined;
  if (text) {
    try {
      data = JSON.parse(text);
    } catch {
      data = text;
    }
  }
  if (!response.ok) {
    const message =
      data && typeof data === 'object' && 'error' in data
        ? String((data as { error: unknown }).error)
        : data && typeof data === 'object' && 'message' in data
          ? String((data as { message: unknown }).message)
          : typeof data === 'string'
            ? data
            : `${response.status} ${response.statusText}`;
    throw new StudioApiError(message || response.statusText, response.status);
  }
  return data as T;
}

function artifactPath(id: string, suffix = ''): string {
  return `/api/artifacts/${encodeURIComponent(id)}${suffix}`;
}

function encodeRelPath(path: string): string {
  return path
    .split('/')
    .filter(Boolean)
    .map((part) => encodeURIComponent(part))
    .join('/');
}

export interface StudioClient {
  base: string;
  health: () => Promise<{ status?: string; ok?: boolean; [key: string]: unknown }>;
  listTypes: () => Promise<{ types: TypeSpecRecord[] }>;
  importClaudeType: (input: { srcPath: string; id: string; name?: string }) => Promise<{ type: TypeSpecRecord }>;
  listArtifacts: (filters?: { type?: string; q?: string }) => Promise<{ artifacts: ArtifactRecord[] }>;
  createArtifact: (input: { type: string; title: string; designSystemId?: string }) => Promise<{ artifact: ArtifactRecord }>;
  getArtifact: (id: string) => Promise<ArtifactDetail>;
  updateArtifact: (id: string, input: { title?: string; designSystemId?: string }) => Promise<{ artifact: ArtifactRecord }>;
  deleteArtifact: (id: string) => Promise<{ deleted: true }>;
  listFiles: (id: string) => Promise<{ files: string[] }>;
  readFile: (id: string, path: string) => Promise<{ path: string; content: string }>;
  writeFile: (id: string, path: string, content: string) => Promise<{ path: string; bytes: number }>;
  patchDC: (
    id: string,
    input: {
      path: string;
      mode: 'range' | 'text' | 'props';
      start?: number;
      end?: number;
      replacement?: string;
      oldText?: string;
      newText?: string;
      props?: Record<string, unknown>;
    },
  ) => Promise<{ path: string; content: string }>;
  getData: <T = unknown>(id: string, path: string) => Promise<T>;
  listData: (id: string, dir?: string) => Promise<Array<{ path: string; isDir: boolean; size: number }>>;
  setData: (id: string, path: string, value: unknown) => Promise<void>;
  patchData: (id: string, path: string, patch: Record<string, unknown>) => Promise<void>;
  deleteData: (id: string, path: string) => Promise<void>;
  evalSheets: (id: string, path?: string) => Promise<{ sheets: Record<string, string[][]> }>;
  importCSV: (id: string, csv: string, sheetName?: string) => Promise<unknown>;
  listComments: (id: string, includeResolved?: boolean) => Promise<{ comments: CommentRecord[] }>;
  addComment: (id: string, input: { author?: string; body: string; parentId?: string; anchor?: CommentAnchor }) => Promise<{ comment: CommentRecord }>;
  replyToComment: (id: string, commentId: string, input: { author?: string; body: string; anchor?: CommentAnchor }) => Promise<{ comment: CommentRecord }>;
  resolveComment: (id: string, commentId: string) => Promise<unknown>;
  check: (id: string) => Promise<CheckResult>;
  generateDesignSystem: (id: string) => Promise<{ ok: boolean; files: string[] }>;
  installDesignSystem: (id: string, designSystemId: string) => Promise<{ ok: boolean; artifact: ArtifactRecord }>;
  extractTaste: (id: string, url: string, applyToTokens?: boolean) => Promise<TasteResult>;
  exportArtifact: (id: string, format: string, options?: Record<string, unknown>) => Promise<ExportResultRecord>;
  fileUrl: (id: string, relPath: string) => string;
}

export function createStudioClient(base = API_BASE): StudioClient {
  const post = <T>(path: string, body?: unknown): Promise<T> =>
    request<T>(base, path, { method: 'POST', body: body === undefined ? undefined : JSON.stringify(body) });

  return {
    base,
    health: () => request(base, '/api/health'),
    listTypes: () => request(base, '/api/types'),
    importClaudeType: (input) => post('/api/types/import-claude', input),
    listArtifacts: (filters = {}) => request(base, `/api/artifacts${query({ type: filters.type, q: filters.q })}`),
    createArtifact: (input) => post('/api/artifacts', input),
    getArtifact: (id) => request(base, artifactPath(id)),
    updateArtifact: (id, input) => request(base, artifactPath(id), { method: 'PATCH', body: JSON.stringify(input) }),
    deleteArtifact: (id) => request(base, artifactPath(id), { method: 'DELETE' }),
    listFiles: (id) => request(base, artifactPath(id, '/files')),
    readFile: (id, path) => request(base, artifactPath(id, `/file${query({ path })}`)),
    writeFile: (id, path, content) =>
      request(base, artifactPath(id, `/file${query({ path })}`), { method: 'PUT', body: JSON.stringify({ content }) }),
    patchDC: (id, input) => request(base, artifactPath(id, '/dc/patch'), { method: 'POST', body: JSON.stringify(input) }),
    getData: async <T = unknown>(id: string, path: string): Promise<T> => {
      const result = await request<{ value?: T; entries?: unknown }>(base, artifactPath(id, `/data${query({ path })}`));
      return ('value' in result ? result.value : result) as T;
    },
    listData: async (id, dir) => {
      const result = await request<{ entries?: Array<{ path: string; isDir: boolean; size: number }> }>(
        base,
        artifactPath(id, `/data${query({ path: dir })}`),
      );
      return result.entries ?? [];
    },
    setData: (id, path, value) => request(base, artifactPath(id, `/data${query({ path })}`), { method: 'PUT', body: JSON.stringify({ value }) }),
    patchData: (id, path, patch) => request(base, artifactPath(id, `/data${query({ path })}`), { method: 'PATCH', body: JSON.stringify({ patch }) }),
    deleteData: (id, path) => request(base, artifactPath(id, `/data${query({ path })}`), { method: 'DELETE' }),
    evalSheets: (id, path) => post(artifactPath(id, '/sheets/eval'), { path }),
    importCSV: (id, csv, sheetName) => post(artifactPath(id, '/sheets/import-csv'), { csv, sheetName }),
    listComments: (id, includeResolved = true) => request(base, artifactPath(id, `/comments${query({ includeResolved: includeResolved ? 1 : 0 })}`)),
    addComment: (id, input) => post(artifactPath(id, '/comments'), input),
    replyToComment: (id, commentId, input) => post(artifactPath(id, `/comments/${encodeURIComponent(commentId)}/reply`), input),
    resolveComment: (id, commentId) => post(artifactPath(id, `/comments/${encodeURIComponent(commentId)}/resolve`)),
    check: (id) => post(artifactPath(id, '/check')),
    generateDesignSystem: (id) => post(artifactPath(id, '/design-system/generate')),
    installDesignSystem: (id, designSystemId) => post(artifactPath(id, '/design-system/install'), { designSystemId }),
    extractTaste: (id, url, applyToTokens = false) => post(artifactPath(id, '/taste'), { url, applyToTokens }),
    exportArtifact: (id, format, options = {}) => post(artifactPath(id, '/export'), { format, ...options }),
    fileUrl: (id, relPath) => `${base}/files/${encodeURIComponent(id)}/${encodeRelPath(relPath)}`,
  };
}

export const studioClient = createStudioClient();

export function createEditorAPI(artifactId: string): EditorAPI {
  return {
    readFile: async (path) => (await studioClient.readFile(artifactId, path)).content,
    writeFile: async (path, content) => {
      await studioClient.writeFile(artifactId, path, content);
    },
    listFiles: async () => (await studioClient.listFiles(artifactId)).files,
    patchDC: async (input) => (await studioClient.patchDC(artifactId, input)).content,
    getData: <T = unknown>(path: string) => studioClient.getData<T>(artifactId, path),
    listData: (dir) => studioClient.listData(artifactId, dir),
    setData: async (path, value) => studioClient.setData(artifactId, path, value),
    patchData: async (path, patch) => studioClient.patchData(artifactId, path, patch),
    deleteData: async (path) => studioClient.deleteData(artifactId, path),
    evalSheets: async (path) => (await studioClient.evalSheets(artifactId, path)).sheets,
    importCSV: (csv, sheetName) => studioClient.importCSV(artifactId, csv, sheetName),
    exportArtifact: (format, opts) => studioClient.exportArtifact(artifactId, format, opts),
    fileUrl: (relPath) => studioClient.fileUrl(artifactId, relPath),
    addComment: async (body, anchor) => (await studioClient.addComment(artifactId, { body, anchor, author: 'You' })).comment,
  };
}

export interface StudioSocketOptions {
  url?: string;
  onEvent: (event: StudioEvent) => void;
  onStatus: (connected: boolean) => void;
}

export interface StudioSocketConnection {
  close: () => void;
}

export function connectStudioSocket(options: StudioSocketOptions): StudioSocketConnection {
  let socket: WebSocket | null = null;
  let reconnectTimer: ReturnType<typeof setTimeout> | null = null;
  let attempt = 0;
  let closed = false;

  const scheduleReconnect = () => {
    if (closed) return;
    const delay = Math.min(15000, 500 * 2 ** attempt);
    attempt += 1;
    reconnectTimer = setTimeout(connect, delay);
  };

  const connect = () => {
    if (closed) return;
    const fallbackProtocol = window.location.protocol === 'https:' ? 'wss:' : 'ws:';
    const url = options.url ?? `${fallbackProtocol}//${window.location.host}/ws`;
    try {
      socket = new WebSocket(url);
    } catch {
      scheduleReconnect();
      return;
    }
    socket.addEventListener('open', () => {
      attempt = 0;
      options.onStatus(true);
    });
    socket.addEventListener('message', (message) => {
      try {
        const event = JSON.parse(String(message.data)) as StudioEvent;
        if (event && typeof event.type === 'string') options.onEvent(event);
      } catch {
        // Ignore malformed events; the next valid event remains usable.
      }
    });
    socket.addEventListener('close', () => {
      options.onStatus(false);
      scheduleReconnect();
    });
    socket.addEventListener('error', () => {
      socket?.close();
    });
  };

  connect();
  return {
    close: () => {
      closed = true;
      if (reconnectTimer) clearTimeout(reconnectTimer);
      socket?.close();
      options.onStatus(false);
    },
  };
}
