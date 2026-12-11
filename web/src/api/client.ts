import type {
  ActivityRecord,
  ArtifactRecord,
  CommentAnchor,
  CommentRecord,
  DiagnosticRecord,
  DSStatusRecord,
  EditorAPI,
  ExportResultRecord,
  FileMetaRecord,
  FileUrlOptions,
  PresentedRecord,
  ProjectRecord,
  TypeSpecRecord,
  VersionMetaRecord,
} from '../editors/types';

const API_BASE = '';

export interface ArtifactDetail {
  artifact: ArtifactRecord;
  typeSpec: TypeSpecRecord;
  version: VersionMetaRecord;
  files: FileMetaRecord[];
  designSystem: DSStatusRecord | null;
}

export interface PublishResult {
  artifact: ArtifactRecord;
  version: VersionMetaRecord;
  unchanged: boolean;
  viewUrl: string;
  diagnostics?: CheckResult;
  presented: PresentedRecord;
}

export interface VersionListResult {
  versions: VersionMetaRecord[];
  nextBefore: number | null;
}

export interface VersionDetailResult {
  version: VersionMetaRecord;
  files: FileMetaRecord[];
}

export interface DiffModifiedRecord {
  path: string;
  from: FileMetaRecord;
  to: FileMetaRecord;
}

export interface DiffResult {
  from: number;
  to: number;
  added: FileMetaRecord[];
  deleted: FileMetaRecord[];
  modified: DiffModifiedRecord[];
}

export interface FileContentResult {
  path: string;
  version: number;
  sha256: string;
  size: number;
  encoding: 'utf8' | 'base64';
  content: string;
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

export interface WhoAmI {
  tokenName: string;
  role: string;
  actor: string;
}

export interface ContentUrlResult {
  baseUrl: string;
  version: number;
  expiresAt: string;
}

export interface ShareRecord {
  id: string;
  kind: 'view' | 'agent';
  label: string;
  tokenHint: string;
  createdBy: string;
  createdAt: string;
  expiresAt: string | null;
  revokedAt: string | null;
  active: boolean;
}

export interface CreateShareResult {
  share: ShareRecord;
  url: string;
}

export interface SharedArtifactResult {
  artifact: {
    id: string;
    type: string;
    title: string;
    currentVersion: number;
    updatedAt: string;
  };
  version: {
    number: number;
    createdAt: string;
  };
  contentUrl?: string;
}

export interface PlayScreen {
  id: string;
  title: string;
  path: string;
  contentUrl: string;
  width: number;
  height: number;
}

export interface PlayManifestResult {
  artifactId: string;
  title: string;
  type: string;
  version: number;
  defaultScreen: string;
  screens: PlayScreen[];
}

export interface EventActor {
  actor: string;
  tokenName: string;
  agentLabel: string;
}

export interface StudioEvent {
  type: string;
  projectId?: string;
  artifactId?: string;
  actor?: EventActor;
  payload?: unknown;
  timestamp: number;
}

export interface WSHelloMessage {
  type: 'hello';
  clientId: string;
  follow: boolean;
  path: string;
}

export interface WSStateMessage {
  type: 'state';
  follow: boolean;
  path: string;
  visible: boolean;
  focused: boolean;
}

export function buildHelloMessage(clientId: string, follow: boolean, path: string): WSHelloMessage {
  return { type: 'hello', clientId, follow, path };
}

export function buildStateMessage(
  follow: boolean,
  path: string,
  visible: boolean,
  focused: boolean,
): WSStateMessage {
  return { type: 'state', follow, path, visible, focused };
}

export class StudioApiError extends Error {
  readonly status: number;

  constructor(message: string, status: number) {
    super(message);
    this.name = 'StudioApiError';
    this.status = status;
  }
}

export function isUnauthorizedError(cause: unknown): boolean {
  return cause instanceof StudioApiError && cause.status === 401;
}

let unauthorizedHandler: (() => void) | null = null;

export function setUnauthorizedHandler(handler: (() => void) | null): void {
  unauthorizedHandler = handler;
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

interface RequestOptions extends RequestInit {
  skipUnauthorizedHandler?: boolean;
}

async function request<T>(base: string, path: string, init?: RequestOptions): Promise<T> {
  const { skipUnauthorizedHandler, ...fetchInit } = init ?? {};
  const response = await fetch(joinUrl(base, path), {
    credentials: 'same-origin',
    ...fetchInit,
    headers: {
      ...(fetchInit.body ? { 'Content-Type': 'application/json' } : {}),
      ...fetchInit.headers,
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
    if (response.status === 401 && !skipUnauthorizedHandler) {
      unauthorizedHandler?.();
    }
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

export function buildContentFileUrl(baseUrl: string, relPath: string, opts?: FileUrlOptions): string {
  if (!baseUrl) return '';
  const prefix = baseUrl.endsWith('/') ? baseUrl : `${baseUrl}/`;
  const encoded = encodeRelPath(relPath);
  const suffix = opts?.bridge ? '?studio_bridge=1' : '';
  return `${prefix}${encoded}${suffix}`;
}

export function updateContentBaseVersion(baseUrl: string, version: number): string {
  if (!baseUrl || !Number.isInteger(version) || version < 1) return baseUrl;
  return baseUrl.replace(/\/v\d+\/$/, `/v${version}/`);
}

export interface StudioClient {
  base: string;
  health: () => Promise<{ status?: string; ok?: boolean; [key: string]: unknown }>;
  whoami: () => Promise<WhoAmI>;
  createSession: (token: string) => Promise<WhoAmI>;
  deleteSession: () => Promise<{ ok: boolean }>;
  listTypes: () => Promise<{ types: TypeSpecRecord[] }>;
  importClaudeType: (input: { srcPath: string; id: string; name?: string }) => Promise<{ type: TypeSpecRecord }>;
  listProjects: () => Promise<{ projects: ProjectRecord[] }>;
  createProject: (input: { name: string; slug?: string; description?: string; designSystemId?: string }) => Promise<{ project: ProjectRecord }>;
  getProject: (idOrSlug: string) => Promise<{ project: ProjectRecord }>;
  updateProject: (idOrSlug: string, input: { name?: string; description?: string; designSystemId?: string | null }) => Promise<{ project: ProjectRecord }>;
  listActivity: (filters?: { project?: string; limit?: number }) => Promise<{ activity: ActivityRecord[] }>;
  listArtifacts: (filters?: { project?: string; type?: string; q?: string; includeDeleted?: boolean; limit?: number; cursor?: string }) => Promise<{ artifacts: ArtifactRecord[]; nextCursor: string | null }>;
  createArtifact: (input: { project?: string; type: string; title: string; designSystemId?: string }) => Promise<PublishResult>;
  getArtifact: (id: string) => Promise<ArtifactDetail>;
  getContentUrl: (id: string, version?: number) => Promise<ContentUrlResult>;
  getPlayManifest: (id: string, version?: number) => Promise<PlayManifestResult>;
  updateArtifact: (id: string, input: { title?: string; project?: string; designSystemId?: string }) => Promise<{ artifact: ArtifactRecord; version?: number }>;
  deleteArtifact: (id: string) => Promise<{ deleted: true; artifact?: ArtifactRecord }>;
  restoreArtifact: (id: string) => Promise<{ artifact: ArtifactRecord }>;
  listVersions: (id: string, opts?: { limit?: number; before?: number }) => Promise<VersionListResult>;
  getVersion: (id: string, version: number) => Promise<VersionDetailResult>;
  getDiff: (id: string, from: number, to?: number) => Promise<DiffResult>;
  rollbackArtifact: (id: string, input: { toVersion: number; baseVersion?: number; message?: string }) => Promise<PublishResult>;
  listFiles: (id: string, version?: number) => Promise<{ version: number; files: FileMetaRecord[] }>;
  readFile: (id: string, path: string, version?: number) => Promise<FileContentResult>;
  writeFile: (id: string, path: string, content: string) => Promise<{ path: string; bytes: number; version?: number }>;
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
  ) => Promise<{ path: string; content: string; version?: number }>;
  getData: <T = unknown>(id: string, path: string) => Promise<T>;
  listData: (id: string, dir?: string) => Promise<Array<{ path: string; isDir: boolean; size: number }>>;
  setData: (id: string, path: string, value: unknown) => Promise<{ ok?: boolean; version?: number } | void>;
  patchData: (id: string, path: string, patch: Record<string, unknown>) => Promise<{ ok?: boolean; version?: number } | void>;
  deleteData: (id: string, path: string) => Promise<{ ok?: boolean; version?: number } | void>;
  evalSheets: (id: string, path?: string) => Promise<{ sheets: Record<string, string[][]> }>;
  importCSV: (id: string, csv: string, sheetName?: string) => Promise<{ ok?: boolean; sheet?: unknown; version?: number }>;
  listComments: (id: string, includeResolved?: boolean) => Promise<{ comments: CommentRecord[] }>;
  addComment: (id: string, input: { body: string; parentId?: string; anchor?: CommentAnchor }) => Promise<{ comment: CommentRecord }>;
  replyToComment: (id: string, commentId: string, input: { body: string; anchor?: CommentAnchor }) => Promise<{ comment: CommentRecord }>;
  resolveComment: (id: string, commentId: string) => Promise<unknown>;
  check: (id: string, version?: number) => Promise<CheckResult>;
  generateDesignSystem: (id: string) => Promise<PublishResult>;
  installDesignSystem: (id: string, input?: string | { designSystemId?: string; baseVersion?: number }) => Promise<PublishResult>;
  extractTaste: (id: string, url: string, applyToTokens?: boolean) => Promise<TasteResult>;
  exportArtifact: (id: string, format: string, options?: Record<string, unknown>) => Promise<ExportResultRecord>;
  createShare: (id: string, input?: { expiresInHours?: number; label?: string; kind?: 'view' | 'agent' }) => Promise<CreateShareResult>;
  listShares: (id: string) => Promise<{ shares: ShareRecord[] }>;
  revokeShare: (id: string, shareId: string) => Promise<{ share: ShareRecord }>;
}

export function createStudioClient(base = API_BASE): StudioClient {
  const post = <T>(path: string, body?: unknown, opts?: RequestOptions): Promise<T> =>
    request<T>(base, path, { method: 'POST', body: body === undefined ? undefined : JSON.stringify(body), ...opts });

  return {
    base,
    health: () => request(base, '/api/health'),
    whoami: () => request(base, '/api/auth/whoami', { skipUnauthorizedHandler: true }),
    createSession: (token) => post('/api/auth/session', { token }, { skipUnauthorizedHandler: true }),
    deleteSession: () => request(base, '/api/auth/session', { method: 'DELETE', skipUnauthorizedHandler: true }),
    listTypes: () => request(base, '/api/types'),
    importClaudeType: (input) => post('/api/types/import-claude', input),
    listProjects: () => request(base, '/api/projects'),
    createProject: (input) => post('/api/projects', input),
    getProject: (idOrSlug) => request(base, `/api/projects/${encodeURIComponent(idOrSlug)}`),
    updateProject: (idOrSlug, input) =>
      request(base, `/api/projects/${encodeURIComponent(idOrSlug)}`, { method: 'PATCH', body: JSON.stringify(input) }),
    listActivity: (filters = {}) => request(base, `/api/activity${query({ project: filters.project, limit: filters.limit })}`),
    listArtifacts: (filters = {}) =>
      request(
        base,
        `/api/artifacts${query({
          project: filters.project,
          type: filters.type,
          q: filters.q,
          includeDeleted: filters.includeDeleted,
          limit: filters.limit,
          cursor: filters.cursor,
        })}`,
      ),
    createArtifact: (input) => post('/api/artifacts', input),
    getArtifact: (id) => request(base, artifactPath(id)),
    getContentUrl: (id, version) => request(base, artifactPath(id, `/content-url${query({ version })}`)),
    getPlayManifest: (id, version) => request(base, artifactPath(id, `/play-manifest${query({ v: version })}`)),
    updateArtifact: (id, input) => request(base, artifactPath(id), { method: 'PATCH', body: JSON.stringify(input) }),
    deleteArtifact: (id) => request(base, artifactPath(id), { method: 'DELETE' }),
    restoreArtifact: (id) => post(artifactPath(id, '/restore'), {}),
    listVersions: (id, opts = {}) => request(base, artifactPath(id, `/versions${query({ limit: opts.limit, before: opts.before })}`)),
    getVersion: (id, version) => request(base, artifactPath(id, `/versions/${version}`)),
    getDiff: (id, from, to) => request(base, artifactPath(id, `/diff${query({ from, to })}`)),
    rollbackArtifact: (id, input) => post(artifactPath(id, '/rollback'), input),
    listFiles: (id, version) => request(base, artifactPath(id, `/files${query({ version })}`)),
    readFile: (id, path, version) => request(base, artifactPath(id, `/file${query({ path, version })}`)),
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
    check: (id, version) => post(artifactPath(id, `/check${query({ version })}`)),
    generateDesignSystem: (id) => post(artifactPath(id, '/design-system/generate'), {}),
    installDesignSystem: (id, input) => {
      const body = typeof input === 'string' ? { designSystemId: input } : (input ?? {});
      return post(artifactPath(id, '/design-system/install'), body);
    },
    extractTaste: (id, url, applyToTokens = false) => post(artifactPath(id, '/taste'), { url, applyToTokens }),
    exportArtifact: (id, format, options = {}) => post(artifactPath(id, '/export'), { format, ...options }),
    createShare: (id, input = {}) => post(artifactPath(id, '/shares'), input),
    listShares: (id) => request(base, artifactPath(id, '/shares')),
    revokeShare: (id, shareId) => request(base, artifactPath(id, `/shares/${encodeURIComponent(shareId)}`), { method: 'DELETE' }),
  };
}

export const studioClient = createStudioClient();

export function createEditorAPI(
  artifactId: string,
  contentBaseUrl: string,
  onVersionUpdate?: (version: number) => void,
  previewVersion?: number | null,
): EditorAPI {
  const versionParam = typeof previewVersion === 'number' && previewVersion >= 1 ? previewVersion : undefined;
  const readOnly = versionParam !== undefined;
  const assertWritable = () => {
    if (readOnly) throw new Error('Read-only version preview cannot be modified');
  };
  const notifyVersion = (result: { version?: number } | void) => {
    if (result && typeof result.version === 'number' && result.version > 0) {
      onVersionUpdate?.(result.version);
    }
  };
  return {
    readFile: async (path) => (await studioClient.readFile(artifactId, path, versionParam)).content,
    writeFile: async (path, content) => {
      assertWritable();
      const result = await studioClient.writeFile(artifactId, path, content);
      notifyVersion(result);
    },
    listFiles: async () => (await studioClient.listFiles(artifactId, versionParam)).files.map((file) => file.path),
    patchDC: async (input) => {
      assertWritable();
      const result = await studioClient.patchDC(artifactId, input);
      notifyVersion(result);
      return result.content;
    },
    getData: <T = unknown>(path: string) => studioClient.getData<T>(artifactId, path),
    listData: (dir) => studioClient.listData(artifactId, dir),
    setData: async (path, value) => {
      assertWritable();
      const result = await studioClient.setData(artifactId, path, value);
      notifyVersion(result);
    },
    patchData: async (path, patch) => {
      assertWritable();
      const result = await studioClient.patchData(artifactId, path, patch);
      notifyVersion(result);
    },
    deleteData: async (path) => {
      assertWritable();
      const result = await studioClient.deleteData(artifactId, path);
      notifyVersion(result);
    },
    evalSheets: async (path) => (await studioClient.evalSheets(artifactId, path)).sheets,
    importCSV: async (csv, sheetName) => {
      assertWritable();
      const result = await studioClient.importCSV(artifactId, csv, sheetName);
      notifyVersion(result);
      return result;
    },
    exportArtifact: (format, opts) => studioClient.exportArtifact(artifactId, format, opts),
    fileUrl: (relPath, opts) => buildContentFileUrl(contentBaseUrl, relPath, opts),
    addComment: async (body, anchor) => (await studioClient.addComment(artifactId, { body, anchor })).comment,
  };
}

function sharePath(token: string, suffix = ''): string {
  return `/api/share/${encodeURIComponent(token)}${suffix}`;
}

function contentBaseFromContentUrl(contentUrl: string): string {
  if (!contentUrl) return '';
  const match = contentUrl.match(/^(.*\/v\d+\/)/);
  if (match) return match[1];
  return contentUrl.endsWith('/') ? contentUrl : `${contentUrl}/`;
}

export function fetchSharedArtifact(token: string, base = API_BASE): Promise<SharedArtifactResult> {
  return request<SharedArtifactResult>(base, sharePath(token), {
    credentials: 'omit',
    skipUnauthorizedHandler: true,
  });
}

export function fetchSharedPlayManifest(token: string, base = API_BASE): Promise<PlayManifestResult> {
  return request<PlayManifestResult>(base, sharePath(token, '/play-manifest'), {
    credentials: 'omit',
    skipUnauthorizedHandler: true,
  });
}

export function createSharedEditorAPI(token: string, contentUrl = '', base = API_BASE): EditorAPI {
  const rejectReadOnly = (): Promise<never> => Promise.reject(new Error('Read-only share'));
  const shareRequest = <T>(path: string): Promise<T> =>
    request<T>(base, path, {
      credentials: 'omit',
      skipUnauthorizedHandler: true,
    });
  const contentBaseUrl = contentBaseFromContentUrl(contentUrl);

  return {
    readFile: async (path) => (await shareRequest<FileContentResult>(sharePath(token, `/file${query({ path })}`))).content,
    writeFile: () => rejectReadOnly(),
    listFiles: async () => (await shareRequest<{ version: number; files: FileMetaRecord[] }>(sharePath(token, '/files'))).files.map((file) => file.path),
    patchDC: () => rejectReadOnly(),
    getData: async <T = unknown>(path: string): Promise<T> => {
      const result = await shareRequest<{ value?: T; entries?: unknown }>(sharePath(token, `/data${query({ path })}`));
      return ('value' in result ? result.value : result) as T;
    },
    listData: async (dir) => {
      const result = await shareRequest<{ entries?: Array<{ path: string; isDir: boolean; size: number }> }>(
        sharePath(token, `/data${query({ path: dir })}`),
      );
      return result.entries ?? [];
    },
    setData: () => rejectReadOnly(),
    patchData: () => rejectReadOnly(),
    deleteData: () => rejectReadOnly(),
    evalSheets: () => rejectReadOnly(),
    importCSV: () => rejectReadOnly(),
    exportArtifact: () => rejectReadOnly(),
    fileUrl: (relPath, opts) => buildContentFileUrl(contentBaseUrl, relPath, opts),
    addComment: () => rejectReadOnly(),
  };
}

export interface StudioSocketOptions {
  url?: string;
  onEvent: (event: StudioEvent) => void;
  onStatus: (connected: boolean) => void;
  onOpen?: (send: (payload: object) => boolean) => void;
}

export interface StudioSocketConnection {
  send: (payload: object) => boolean;
  close: () => void;
}

export function connectStudioSocket(options: StudioSocketOptions): StudioSocketConnection {
  let socket: WebSocket | null = null;
  let reconnectTimer: ReturnType<typeof setTimeout> | null = null;
  let attempt = 0;
  let closed = false;

  const send = (payload: object): boolean => {
    if (!socket || socket.readyState !== WebSocket.OPEN) return false;
    try {
      socket.send(JSON.stringify(payload));
      return true;
    } catch {
      return false;
    }
  };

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
      options.onOpen?.(send);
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
    send,
    close: () => {
      closed = true;
      if (reconnectTimer) clearTimeout(reconnectTimer);
      socket?.close();
      options.onStatus(false);
    },
  };
}
