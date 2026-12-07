export const ARTIFACT_IFRAME_SANDBOX =
  'allow-scripts allow-forms allow-modals allow-popups allow-downloads';

export interface ProjectRecord {
  id: string;
  slug: string;
  name: string;
  description: string;
  designSystemId: string | null;
  artifactCount: number;
  createdBy?: string;
  createdAt: string;
  updatedAt: string;
}

export interface ArtifactRecord {
  id: string;
  projectId?: string;
  type: string;
  title: string;
  currentVersion?: number;
  designSystemId?: string;
  designSystemVersion?: number;
  createdBy?: string;
  sessionId?: string;
  agentName?: string;
  createdAt: string;
  updatedAt: string;
  deletedAt?: string;
}

export interface FileMetaRecord {
  path: string;
  size: number;
  sha256: string;
  contentType: string;
}

export interface VersionChangesRecord {
  added: string[];
  modified: string[];
  deleted: string[];
}

export interface VersionMetaRecord {
  number: number;
  kind: string;
  message: string;
  actor: string;
  tokenName: string;
  agentLabel: string;
  createdAt: string;
  restoredFrom?: number;
  fileCount: number;
  totalBytes: number;
  changes: VersionChangesRecord;
}

export interface DSStatusRecord {
  designSystemId: string;
  installedVersion: number;
  latestVersion: number;
  outdated: boolean;
}

export interface PresentedRecord {
  mode: 'navigated' | 'opened_browser' | 'already_visible' | 'none';
  clientCount: number;
  viewUrl: string;
  loginUrl?: string;
  hint?: string;
}

export interface ActivityRecord {
  id: number;
  ts: string;
  actor: string;
  tokenName: string;
  agentLabel: string;
  projectId: string | null;
  artifactId: string | null;
  artifactTitle?: string;
  action: string;
  versionNumber: number | null;
}

export interface TypeSpecRecord {
  id: string;
  name: string;
  description: string;
  storage: 'files' | 'json';
  markerFile: string;
  exports: string[];
  supportsDesignSystem: boolean;
  custom?: boolean;
  capabilities?: string[];
  defaultWidth?: number;
  defaultHeight?: number;
}

export interface CommentAnchor {
  artboard?: string;
  selector?: string;
  summary?: string;
  x?: number;
  y?: number;
  width?: number;
  height?: number;
  timeSec?: number;
  tabId?: string;
  cellRef?: string;
}

export interface CommentRecord {
  id: string;
  artifactId: string;
  versionNumber?: number;
  parentId?: string;
  actor?: string;
  tokenName?: string;
  author: string;
  body: string;
  status: 'open' | 'resolved';
  anchor?: CommentAnchor;
  createdAt: string;
  updatedAt: string;
}

export interface DiagnosticRecord {
  code: string;
  severity: 'error' | 'warning' | 'info';
  file: string;
  line?: number;
  column?: number;
  message: string;
  fix?: string;
}

export interface ExportResultRecord {
  path: string;
  format: string;
  mimeType: string;
  size: number;
  downloadUrl?: string;
}

export interface FileUrlOptions {
  bridge?: boolean;
}

export interface EditorAPI {
  readFile: (path: string) => Promise<string>;
  writeFile: (path: string, content: string) => Promise<void>;
  listFiles: () => Promise<string[]>;
  patchDC: (req: {
    path: string;
    mode: 'range' | 'text' | 'props';
    start?: number;
    end?: number;
    replacement?: string;
    oldText?: string;
    newText?: string;
    props?: Record<string, unknown>;
  }) => Promise<string>;
  getData: <T = unknown>(path: string) => Promise<T>;
  listData: (dir?: string) => Promise<Array<{ path: string; isDir: boolean; size: number }>>;
  setData: (path: string, value: unknown) => Promise<void>;
  patchData: (path: string, patch: Record<string, unknown>) => Promise<void>;
  deleteData: (path: string) => Promise<void>;
  evalSheets: (path?: string) => Promise<Record<string, string[][]>>;
  importCSV: (csv: string, sheetName?: string) => Promise<unknown>;
  exportArtifact: (format: string, opts?: Record<string, unknown>) => Promise<ExportResultRecord>;
  fileUrl: (relPath: string, opts?: FileUrlOptions) => string;
  addComment: (body: string, anchor?: CommentAnchor) => Promise<CommentRecord>;
}

export interface EditorProps {
  artifact: ArtifactRecord;
  comments: CommentRecord[];
  diagnostics: DiagnosticRecord[];
  revision: number;
  theme: 'dark' | 'light';
  api: EditorAPI;
  readOnly?: boolean;
  fitWidthOnLoad?: boolean;
  onOpenExport: (defaultFormat?: string) => void;
  onRunCheck: () => Promise<void>;
  onSelectComment?: (commentId: string) => void;
}
