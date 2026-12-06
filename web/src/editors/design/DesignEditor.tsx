import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { Download, MessageSquare, Play, Plus, Save, X } from 'lucide-react';
import { CanvasViewport, type ArtboardNode, type CanvasCommitPatch, type CanvasScene, type CanvasTool, type CanvasViewportHandle, type CommentPin, type VectorNode } from '../../../packages/canvas-engine';
import { parseHole, type PathHole } from '../../../packages/dc-runtime';
import { studioClient } from '../../api/client';
import { useStudioStore } from '../../store/studioStore';
import type { ArtifactRecord, EditorProps } from '../types';
import { CanvasToolbar } from '../../shell/CanvasToolbar';
import { Badge, Button, Field, IconButton, Spinner, cx } from '../../shell/ui';

const CANVAS_PATH = 'project/canvas.json';

interface RawArtboard {
  id: string;
  name?: string;
  title?: string;
  file: string;
  x?: number;
  y?: number;
  width: number;
  height: number;
  locked?: boolean;
  hidden?: boolean;
  zIndex?: number;
  props?: Record<string, unknown>;
}

interface CanvasDocument {
  version?: number;
  name?: string;
  width?: number;
  height?: number;
  pages?: CanvasScene['pages'];
  activePageId?: string;
  artboards: RawArtboard[];
  vectors?: VectorNode[];
  comments?: CommentPin[];
  [key: string]: unknown;
}

function filePath(file: string): string {
  if (file.startsWith('project/') || file.startsWith('/')) return file.replace(/^\//, '');
  return `project/${file}`;
}

function slug(value: string): string {
  return value.toLowerCase().trim().replace(/[^a-z0-9]+/g, '-').replace(/^-|-$/g, '') || 'artboard';
}

function sceneFromDocument(doc: CanvasDocument): CanvasScene {
  const artboards: ArtboardNode[] = doc.artboards.map((board, index) => ({
    id: board.id,
    kind: 'artboard',
    title: board.title ?? board.name ?? board.id,
    file: filePath(board.file),
    x: board.x ?? 80 + (index % 3) * ((doc.width ?? 1440) + 80),
    y: board.y ?? 80 + Math.floor(index / 3) * ((doc.height ?? 900) + 80),
    width: board.width || doc.width || 1440,
    height: board.height || doc.height || 900,
    locked: board.locked,
    hidden: board.hidden,
    zIndex: board.zIndex,
    props: board.props,
  }));
  return {
    pages: doc.pages ?? [{ id: 'main', name: doc.name ?? 'Canvas', artboardIds: artboards.map((board) => board.id) }],
    activePageId: doc.activePageId ?? 'main',
    artboards,
    vectors: doc.vectors ?? [],
    comments: doc.comments ?? [],
  };
}

function commentPins(scene: CanvasScene, comments: EditorProps['comments']): CommentPin[] {
  const pins: CommentPin[] = scene.comments.map((comment) => ({ ...comment }));
  for (const comment of comments) {
    if (pins.some((pin) => pin.id === comment.id)) continue;
    const artboard = comment.anchor?.artboard
      ? scene.artboards.find((board) => board.id === comment.anchor?.artboard)
      : undefined;
    pins.push({
      id: comment.id,
      x: comment.anchor?.x ?? (artboard?.x ?? 80) + 24,
      y: comment.anchor?.y ?? (artboard?.y ?? 80) + 24,
      width: comment.anchor?.width,
      height: comment.anchor?.height,
      artboard: comment.anchor?.artboard,
      selector: comment.anchor?.selector,
      status: comment.status,
      body: comment.body,
      author: comment.author,
      pageId: scene.activePageId,
    });
  }
  return pins;
}

function decodeAttribute(value: string): string {
  return value
    .replace(/&quot;/g, '"')
    .replace(/&#39;/g, "'")
    .replace(/&apos;/g, "'")
    .replace(/&lt;/g, '<')
    .replace(/&gt;/g, '>')
    .replace(/&amp;/g, '&');
}

function propsFromHTML(html: string): Record<string, unknown> {
  const match = html.match(/data-props\s*=\s*(?:"([^"]*)"|'([^']*)'|([^\s>]+))/i);
  if (!match) return {};
  try {
    const value = JSON.parse(decodeAttribute(match[1] ?? match[2] ?? match[3] ?? '{}'));
    return value && typeof value === 'object' && !Array.isArray(value) ? value as Record<string, unknown> : {};
  } catch {
    return {};
  }
}

function holesFromHTML(html: string): PathHole[] {
  const found = new Map<string, PathHole>();
  for (const match of html.matchAll(/\{\{([\s\S]*?)\}\}/g)) {
    try {
      const parsed = parseHole(match[1]);
      if (parsed.kind === 'path') found.set(parsed.path.join('.'), parsed);
    } catch {
      // Invalid holes are surfaced by the conformance checker.
    }
  }
  return [...found.values()];
}

function readPath(object: unknown, path: string[]): unknown {
  let current = object;
  for (const segment of path) {
    if (!current || typeof current !== 'object') return undefined;
    current = (current as Record<string, unknown>)[segment];
  }
  return current;
}

function writePath(object: Record<string, unknown>, path: string[], value: unknown): Record<string, unknown> {
  const next = { ...object };
  let cursor = next;
  for (let index = 0; index < path.length - 1; index += 1) {
    const segment = path[index];
    const child = cursor[segment];
    cursor[segment] = child && typeof child === 'object' && !Array.isArray(child) ? { ...(child as Record<string, unknown>) } : {};
    cursor = cursor[segment] as Record<string, unknown>;
  }
  cursor[path[path.length - 1]] = value;
  return next;
}

function starterHTML(title: string): string {
  return `<!doctype html>\n<html lang="en">\n<head>\n  <meta charset="utf-8">\n  <meta name="viewport" content="width=device-width, initial-scale=1">\n  <title>${title}</title>\n  <script src="./support.js"></script>\n</head>\n<body>\n  <x-dc>\n    <main style="min-height:100dvh;display:grid;place-content:center;gap:16px;padding:64px;font-family:system-ui,sans-serif">\n      <p>Artboard</p>\n      <h1>{{ title }}</h1>\n      <p>Start designing this artboard.</p>\n    </main>\n  </x-dc>\n  <script type="text/x-dc" data-dc-script data-props='{"title":${JSON.stringify(title).replace(/'/g, '&apos;')}}'></script>\n</body>\n</html>\n`;
}

export function DesignEditor(props: EditorProps) {
  const { artifact, comments, revision, api, onOpenExport, onSelectComment } = props;
  const store = useStudioStore();
  const viewportRef = useRef<CanvasViewportHandle>(null);
  const sceneRef = useRef<CanvasScene>({ pages: [], activePageId: '', artboards: [], vectors: [], comments: [] });
  const documentRef = useRef<CanvasDocument>({ artboards: [] });
  const [scene, setScene] = useState<CanvasScene>(sceneRef.current);
  const [tool, setTool] = useState<CanvasTool>('select');
  const [selectedArtboardId, setSelectedArtboardId] = useState<string | null>(null);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState<string | null>(null);
  const [html, setHtml] = useState('');
  const [htmlPath, setHtmlPath] = useState('');
  const [inspectorTab, setInspectorTab] = useState<'props' | 'source'>('props');
  const [propsDraft, setPropsDraft] = useState('{}');
  const [holeValues, setHoleValues] = useState<Record<string, string>>({});
  const [sourceDraft, setSourceDraft] = useState('');
  const [saving, setSaving] = useState(false);
  const [designSystems, setDesignSystems] = useState<ArtifactRecord[]>([]);
  const [prototypeId, setPrototypeId] = useState<string | null>(null);
  const prototypeFrameRef = useRef<HTMLIFrameElement>(null);

  const selectedArtboard = scene.artboards.find((board) => board.id === selectedArtboardId) ?? null;
  const prototypeArtboard = scene.artboards.find((board) => board.id === prototypeId) ?? null;
  const visibleScene = useMemo(() => ({ ...scene, comments: commentPins(scene, comments) }), [scene, comments]);
  const holes = useMemo(() => holesFromHTML(html), [html]);
  const parsedProps = useMemo(() => propsFromHTML(html), [html]);

  const loadCanvas = useCallback(async () => {
    setLoading(true);
    setError(null);
    try {
      const content = await api.readFile(CANVAS_PATH);
      const nextDocument = JSON.parse(content) as CanvasDocument;
      const nextScene = sceneFromDocument(nextDocument);
      documentRef.current = nextDocument;
      sceneRef.current = nextScene;
      setScene(nextScene);
      setSelectedArtboardId((current) => nextScene.artboards.some((board) => board.id === current) ? current : nextScene.artboards[0]?.id ?? null);
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : String(cause));
    } finally {
      setLoading(false);
    }
  }, [api]);

  useEffect(() => { void loadCanvas(); }, [loadCanvas, artifact.id, revision]);
  useEffect(() => { sceneRef.current = scene; }, [scene]);

  useEffect(() => {
    void studioClient.listArtifacts({ type: 'design-system' }).then((result) => setDesignSystems(result.artifacts)).catch(() => undefined);
  }, [artifact.id, revision]);

  useEffect(() => {
    if (!selectedArtboard) {
      setHtml('');
      setHtmlPath('');
      return;
    }
    let cancelled = false;
    setLoading(true);
    void api.readFile(selectedArtboard.file).then((content) => {
      if (cancelled) return;
      const nextProps = propsFromHTML(content);
      setHtml(content);
      setHtmlPath(selectedArtboard.file);
      setSourceDraft(content);
      setPropsDraft(JSON.stringify(nextProps, null, 2));
      setHoleValues(Object.fromEntries(holesFromHTML(content).map((hole) => [hole.path.join('.'), String(readPath(nextProps, hole.path) ?? '')])));
    }).catch((cause: unknown) => {
      if (!cancelled) setError(cause instanceof Error ? cause.message : String(cause));
    }).finally(() => { if (!cancelled) setLoading(false); });
    return () => { cancelled = true; };
  }, [api, selectedArtboard?.file, revision]);

  useEffect(() => {
    if (!prototypeArtboard) return;
    const onMessage = (event: MessageEvent) => {
      if (event.source !== prototypeFrameRef.current?.contentWindow) return;
      const data = event.data as { type?: string; target?: string } | undefined;
      if (data?.type !== 'dc:goto' || !data.target) return;
      const frameDocument = prototypeFrameRef.current?.contentDocument;
      if (!frameDocument) return;
      const candidates = [...frameDocument.querySelectorAll<HTMLElement>('[data-artboard], [id]')];
      const target = candidates.find((element) => element.dataset.artboard === data.target || element.id === data.target);
      if (target) {
        for (const element of frameDocument.querySelectorAll<HTMLElement>('[data-artboard]')) {
          if (element !== target) element.hidden = true;
        }
        target.hidden = false;
        target.style.display = '';
        target.scrollIntoView({ block: 'start', behavior: 'smooth' });
        return;
      }
      const board = sceneRef.current.artboards.find((item) => item.id === data.target || item.title.toLowerCase() === data.target!.toLowerCase() || item.file.split('/').pop()?.replace(/\.dc\.html$/, '') === data.target);
      if (board) setPrototypeId(board.id);
    };
    window.addEventListener('message', onMessage);
    return () => window.removeEventListener('message', onMessage);
  }, [prototypeArtboard]);

  useEffect(() => {
    if (!prototypeArtboard) return;
    const onKeyDown = (event: KeyboardEvent) => {
      if (event.key === 'Escape') setPrototypeId(null);
    };
    window.addEventListener('keydown', onKeyDown);
    return () => window.removeEventListener('keydown', onKeyDown);
  }, [prototypeArtboard]);

  const persistCanvas = async (nextDocument: CanvasDocument) => {
    documentRef.current = nextDocument;
    await api.writeFile(CANVAS_PATH, `${JSON.stringify(nextDocument, null, 2)}\n`);
  };

  const commit = async (patch: CanvasCommitPatch) => {
    if (patch.comments?.length) {
      for (const pin of patch.comments) {
        const body = window.prompt('Comment', 'New comment')?.trim() || 'New comment';
        try {
          const comment = await api.addComment(body, {
            artboard: pin.artboard,
            x: pin.x,
            y: pin.y,
            summary: pin.selector,
          });
          await store.refreshComments();
          store.setDrawer('comments', true);
          onSelectComment?.(comment.id);
        } catch (cause) {
          setError(cause instanceof Error ? cause.message : String(cause));
        }
      }
      return;
    }

    const current = sceneRef.current;
    let artboards = current.artboards.map((board) => {
      const updated = patch.artboards?.find((item) => item.id === board.id);
      return updated ?? board;
    });
    for (const board of patch.artboards ?? []) {
      if (!artboards.some((item) => item.id === board.id)) artboards.push(board);
    }
    let vectors = current.vectors.map((vector) => {
      const updated = patch.vectors?.find((item) => item.id === vector.id);
      return updated ?? vector;
    });
    for (const vector of patch.vectors ?? []) {
      if (!vectors.some((item) => item.id === vector.id)) vectors.push(vector);
    }
    if (patch.deletedArtboardIds?.length) artboards = artboards.filter((board) => !patch.deletedArtboardIds?.includes(board.id));
    if (patch.deletedVectorIds?.length) vectors = vectors.filter((vector) => !patch.deletedVectorIds?.includes(vector.id));
    const nextScene: CanvasScene = { ...current, artboards, vectors };
    sceneRef.current = nextScene;
    setScene(nextScene);
    const currentDocument = documentRef.current;
    const nextDocument: CanvasDocument = {
      ...currentDocument,
      artboards: artboards.map((board) => {
        const existing = currentDocument.artboards.find((item) => item.id === board.id);
        return {
          ...existing,
          id: board.id,
          name: board.title,
          title: board.title,
          file: existing?.file ?? board.file.replace(/^project\//, ''),
          x: board.x,
          y: board.y,
          width: board.width,
          height: board.height,
          locked: board.locked,
          hidden: board.hidden,
          zIndex: board.zIndex,
          props: board.props,
        };
      }),
      vectors,
    };
    try {
      await persistCanvas(nextDocument);
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : String(cause));
    }
  };

  const addArtboard = async () => {
    const title = window.prompt('Artboard name', 'New artboard');
    if (!title?.trim()) return;
    const idBase = slug(title);
    let id = idBase;
    let index = 2;
    while (sceneRef.current.artboards.some((board) => board.id === id)) {
      id = `${idBase}-${index}`;
      index += 1;
    }
    const file = `${id}.dc.html`;
    const path = filePath(file);
    setSaving(true);
    setError(null);
    try {
      let content = starterHTML(title.trim());
      if (selectedArtboard) {
        try { content = await api.readFile(selectedArtboard.file); } catch { /* Use the starter when duplication is unavailable. */ }
      }
      await api.writeFile(path, content);
      const board: RawArtboard = {
        id,
        name: title.trim(),
        file,
        width: documentRef.current.width ?? 1440,
        height: documentRef.current.height ?? 900,
        x: 80 + (sceneRef.current.artboards.length % 3) * ((documentRef.current.width ?? 1440) + 80),
        y: 80 + Math.floor(sceneRef.current.artboards.length / 3) * ((documentRef.current.height ?? 900) + 80),
      };
      await persistCanvas({ ...documentRef.current, artboards: [...documentRef.current.artboards, board] });
      const nextScene = sceneFromDocument(documentRef.current);
      sceneRef.current = nextScene;
      setScene(nextScene);
      setSelectedArtboardId(id);
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : String(cause));
    } finally {
      setSaving(false);
    }
  };

  const saveProps = async () => {
    if (!htmlPath) return;
    setSaving(true);
    setError(null);
    try {
      const nextProps = JSON.parse(propsDraft) as Record<string, unknown>;
      const content = await api.patchDC({ path: htmlPath, mode: 'props', props: nextProps });
      setHtml(content);
      setSourceDraft(content);
      setPropsDraft(JSON.stringify(nextProps, null, 2));
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : String(cause));
    } finally {
      setSaving(false);
    }
  };

  const saveTextBindings = async () => {
    if (!htmlPath) return;
    setSaving(true);
    setError(null);
    try {
      let nextProps = { ...parsedProps };
      for (const hole of holes) {
        const key = hole.path.join('.');
        const original = readPath(parsedProps, hole.path);
        const raw = holeValues[key] ?? '';
        let value: unknown = raw;
        if (typeof original === 'number') value = Number(raw);
        if (typeof original === 'boolean') value = raw === 'true';
        nextProps = writePath(nextProps, hole.path, value);
      }
      const content = await api.patchDC({ path: htmlPath, mode: 'props', props: nextProps });
      setHtml(content);
      setSourceDraft(content);
      setPropsDraft(JSON.stringify(nextProps, null, 2));
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : String(cause));
    } finally {
      setSaving(false);
    }
  };

  const saveSource = async () => {
    if (!htmlPath || sourceDraft === html) return;
    setSaving(true);
    setError(null);
    try {
      const content = await api.patchDC({ path: htmlPath, mode: 'text', oldText: html, newText: sourceDraft });
      setHtml(content);
      setSourceDraft(content);
      const nextProps = propsFromHTML(content);
      setPropsDraft(JSON.stringify(nextProps, null, 2));
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : String(cause));
    } finally {
      setSaving(false);
    }
  };

  const installDesignSystem = async (designSystemId: string) => {
    if (!designSystemId) return;
    setSaving(true);
    setError(null);
    try {
      const result = await studioClient.installDesignSystem(artifact.id, designSystemId);
      store.upsertArtifact(result.artifact);
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : String(cause));
    } finally {
      setSaving(false);
    }
  };

  return (
    <div className="editor-layout design-editor">
      <div className="editor-canvas-region">
        <CanvasToolbar
          tool={tool}
          onToolChange={setTool}
          onZoomToFit={() => viewportRef.current?.zoomToFit(72)}
          tools={['select', 'pan', 'rect', 'ellipse', 'line', 'arrow', 'freehand', 'sticky', 'text', 'frame', 'comment']}
          actions={(
            <>
              <IconButton label="Add artboard" onClick={() => void addArtboard()} disabled={saving}><Plus size={17} aria-hidden="true" /></IconButton>
              <IconButton label="Export design" onClick={() => onOpenExport('png')}><Download size={16} aria-hidden="true" /></IconButton>
            </>
          )}
        />
        {loading && !html ? <div className="canvas-loading"><Spinner label="Loading design" /></div> : null}
        {error ? <div className="canvas-error" role="alert">{error}<IconButton label="Dismiss error" onClick={() => setError(null)}><X size={14} aria-hidden="true" /></IconButton></div> : null}
        <CanvasViewport
          ref={viewportRef}
          scene={visibleScene}
          tool={tool}
          artboardUrl={(board) => `${api.fileUrl(board.file)}?v=${revision}`}
          onFocusArtboard={(board) => setSelectedArtboardId(board.id)}
          onPlayArtboard={(board) => setPrototypeId(board.id)}
          onSelectionChange={(ids) => {
            const artboard = sceneRef.current.artboards.find((board) => ids.includes(board.id));
            if (artboard) setSelectedArtboardId(artboard.id);
          }}
          onCommit={(patch) => { void commit(patch); }}
          onCommentClick={(comment) => {
            store.setDrawer('comments', true);
            if (comments.some((item) => item.id === comment.id)) onSelectComment?.(comment.id);
          }}
        />
        <div className="canvas-hint">Scroll to pan · ⌘/Ctrl + scroll to zoom · Double-click an artboard to play</div>
      </div>

      <aside className="editor-inspector">
        <header className="inspector-header">
          <div>
            <span className="inspector-eyebrow">Inspector</span>
            <h2>{selectedArtboard?.title ?? 'Nothing selected'}</h2>
          </div>
          {selectedArtboard ? <Badge>{selectedArtboard.width} × {selectedArtboard.height}</Badge> : null}
        </header>
        {selectedArtboard ? (
          <div className="inspector-scroll">
            <section className="inspector-section">
              <div className="inspector-section-title"><h3>Artboard</h3><Button variant="ghost" size="sm" onClick={() => setPrototypeId(selectedArtboard.id)}><Play size={13} aria-hidden="true" /> Play prototype</Button></div>
              <code className="path-label">{selectedArtboard.file}</code>
            </section>

            <section className="inspector-section">
              <div className="segmented-control">
                <button type="button" className={cx(inspectorTab === 'props' && 'is-active')} onClick={() => setInspectorTab('props')}>Props & text</button>
                <button type="button" className={cx(inspectorTab === 'source' && 'is-active')} onClick={() => setInspectorTab('source')}>Source</button>
              </div>
              {inspectorTab === 'props' ? (
                <div className="inspector-stack">
                  <Field label="data-props" hint="Patched byte-for-byte into the existing .dc.html attribute.">
                    <textarea className="code-input" value={propsDraft} onChange={(event) => setPropsDraft(event.target.value)} rows={8} spellCheck={false} aria-label="Artboard data props" />
                  </Field>
                  <Button variant="secondary" size="sm" onClick={() => void saveProps()} disabled={saving}><Save size={14} aria-hidden="true" /> Save props</Button>
                  {holes.length ? (
                    <div className="binding-list">
                      <h4>Text bindings</h4>
                      {holes.map((hole) => {
                        const key = hole.path.join('.');
                        return (
                          <label key={key} className="binding-row">
                            <code>{`{{ ${key} }}`}</code>
                            <input value={holeValues[key] ?? ''} onChange={(event) => setHoleValues((values) => ({ ...values, [key]: event.target.value }))} aria-label={`Value for ${key}`} />
                          </label>
                        );
                      })}
                      <Button variant="secondary" size="sm" onClick={() => void saveTextBindings()} disabled={saving}>Apply text</Button>
                    </div>
                  ) : <p className="inspector-muted">No safe <code>{`{{ path }}`}</code> bindings found.</p>}
                </div>
              ) : (
                <div className="inspector-stack">
                  <Field label=".dc.html source" hint="Saving uses the daemon's byte-preserving text patch mode.">
                    <textarea className="code-input source-input" value={sourceDraft} onChange={(event) => setSourceDraft(event.target.value)} rows={22} spellCheck={false} aria-label="Artboard HTML source" />
                  </Field>
                  <Button variant="secondary" size="sm" onClick={() => void saveSource()} disabled={saving || sourceDraft === html}><Save size={14} aria-hidden="true" /> Save source</Button>
                </div>
              )}
            </section>

            <section className="inspector-section">
              <h3>Design System</h3>
              <p className="inspector-muted">Install generated tokens into this artifact. The source system stays reusable.</p>
              <select value={artifact.designSystemId ?? ''} onChange={(event) => void installDesignSystem(event.target.value)} disabled={saving} aria-label="Installed Design System">
                <option value="">No Design System</option>
                {designSystems.map((system) => <option key={system.id} value={system.id}>{system.title}</option>)}
              </select>
              {artifact.designSystemId ? <Badge tone="success">Installed</Badge> : null}
            </section>

            <section className="inspector-section">
              <h3>Review</h3>
              <Button variant="ghost" size="sm" onClick={() => { setTool('comment'); store.setDrawer('comments', true); }}><MessageSquare size={14} aria-hidden="true" /> Add pinned comment</Button>
            </section>
          </div>
        ) : (
          <div className="inspector-empty"><p>Select an artboard to inspect its component, props, and Design System.</p></div>
        )}
      </aside>

      {prototypeArtboard ? (
        <div className="prototype-overlay" role="dialog" aria-modal="true" aria-label="Prototype player">
          <header className="prototype-header">
            <div><Badge tone="accent">Prototype</Badge><strong>{prototypeArtboard.title}</strong></div>
            <div className="prototype-controls">
              <select value={prototypeArtboard.id} onChange={(event) => setPrototypeId(event.target.value)} aria-label="Prototype artboard">
                {scene.artboards.map((board) => <option key={board.id} value={board.id}>{board.title}</option>)}
              </select>
              <Button variant="ghost" size="sm" onClick={() => setPrototypeId(null)}><X size={15} aria-hidden="true" /> Exit</Button>
            </div>
          </header>
          <div className="prototype-stage">
            <iframe
              ref={prototypeFrameRef}
              title={`${prototypeArtboard.title} prototype`}
              src={`${api.fileUrl(prototypeArtboard.file)}?v=${revision}`}
              sandbox="allow-scripts allow-same-origin allow-forms allow-modals"
            />
          </div>
          <footer className="prototype-footer">Interactive <code>data-goto</code> transitions are enabled. Press Esc to exit.</footer>
        </div>
      ) : null}
    </div>
  );
}
