import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { ArrowLeft, ArrowRight, Copy, Download, Maximize, Plus, Save, Trash2, X } from 'lucide-react';
import { ARTIFACT_IFRAME_SANDBOX, type EditorProps } from '../types';
import { Badge, Button, Field, IconButton, Spinner, cx } from '../../shell/ui';

const DECK_PATH = 'project/deck.json';

interface DeckSlide {
  id: string;
  title?: string;
  name?: string;
  file: string;
  notes?: unknown;
  speakerNotes?: unknown;
  props?: Record<string, unknown>;
  [key: string]: unknown;
}

interface DeckDocument {
  version?: number;
  name?: string;
  title?: string;
  width?: number;
  height?: number;
  slides: DeckSlide[];
  [key: string]: unknown;
}

function slidePath(file: string): string {
  return file.startsWith('project/') ? file : `project/${file}`;
}

function notesText(value: unknown): string {
  if (typeof value === 'string') return value;
  if (value && typeof value === 'object') {
    const object = value as Record<string, unknown>;
    for (const key of ['text', 'body', 'content', 'markdown']) {
      if (typeof object[key] === 'string') return object[key] as string;
    }
  }
  return '';
}

function escapeHTML(value: string): string {
  return value.replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/>/g, '&gt;').replace(/"/g, '&quot;');
}

function starterSlide(title: string): string {
  const props = JSON.stringify({ title }).replace(/'/g, '&apos;');
  return `<!doctype html>\n<html lang="en">\n<head>\n  <meta charset="utf-8">\n  <meta name="viewport" content="width=device-width, initial-scale=1">\n  <title>${escapeHTML(title)}</title>\n  <script src="../support.js"></script>\n</head>\n<body>\n  <x-dc>\n    <main style="min-height:100dvh;display:grid;place-content:center;gap:24px;padding:8vw;font-family:system-ui,sans-serif;background:#0b1020;color:#f8fafc">\n      <p style="color:#93b4ff;font-weight:700">Presentation</p>\n      <h1 style="font-size:clamp(3rem,8vw,7rem);line-height:.98;margin:0;letter-spacing:-.05em">{{ title }}</h1>\n      <p style="font-size:clamp(1.1rem,2.5vw,2rem);color:#a7b0bf">A focused story, one slide at a time.</p>\n    </main>\n  </x-dc>\n  <script type="text/x-dc" data-dc-script data-props='${props}'></script>\n</body>\n</html>\n`;
}

function propsFromHTML(html: string): Record<string, unknown> {
  const match = html.match(/data-props\s*=\s*(?:"([^"]*)"|'([^']*)'|([^\s>]+))/i);
  if (!match) return {};
  try {
    const raw = (match[1] ?? match[2] ?? match[3] ?? '{}').replace(/&quot;/g, '"').replace(/&apos;/g, "'").replace(/&#39;/g, "'").replace(/&amp;/g, '&');
    const value = JSON.parse(raw);
    return value && typeof value === 'object' && !Array.isArray(value) ? value as Record<string, unknown> : {};
  } catch {
    return {};
  }
}

export function SlidesEditor({ artifact, revision, api, onOpenExport }: EditorProps) {
  const [deck, setDeck] = useState<DeckDocument>({ slides: [] });
  const deckRef = useRef<DeckDocument>({ slides: [] });
  const [activeId, setActiveId] = useState<string | null>(null);
  const [source, setSource] = useState('');
  const [savedSource, setSavedSource] = useState('');
  const [propsDraft, setPropsDraft] = useState('{}');
  const [notesDraft, setNotesDraft] = useState('');
  const [inspectorTab, setInspectorTab] = useState<'source' | 'props'>('source');
  const [loading, setLoading] = useState(true);
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [presenting, setPresenting] = useState(false);
  const [showNotes, setShowNotes] = useState(true);
  const [dragIndex, setDragIndex] = useState<number | null>(null);
  const presenterRef = useRef<HTMLDivElement>(null);

  const activeSlide = deck.slides.find((slide) => slide.id === activeId) ?? deck.slides[0] ?? null;
  const activeIndex = activeSlide ? deck.slides.findIndex((slide) => slide.id === activeSlide.id) : -1;
  const aspect = useMemo(() => {
    const width = deck.width ?? 1280;
    const height = deck.height ?? 720;
    return Math.abs(width / height - 4 / 3) < 0.05 ? '4:3' : '16:9';
  }, [deck.width, deck.height]);

  const load = useCallback(async () => {
    setLoading(true);
    setError(null);
    try {
      const next = JSON.parse(await api.readFile(DECK_PATH)) as DeckDocument;
      const normalized = { ...next, slides: next.slides ?? [] };
      deckRef.current = normalized;
      setDeck(normalized);
      setActiveId((current) => normalized.slides.some((slide) => slide.id === current) ? current : normalized.slides[0]?.id ?? null);
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : String(cause));
    } finally {
      setLoading(false);
    }
  }, [api]);

  useEffect(() => { void load(); }, [load, artifact.id, revision]);
  useEffect(() => { deckRef.current = deck; }, [deck]);
  useEffect(() => setNotesDraft(activeSlide ? notesText(activeSlide.speakerNotes ?? activeSlide.notes) : ''), [activeSlide?.id, activeSlide?.speakerNotes, activeSlide?.notes]);

  useEffect(() => {
    if (!activeSlide) {
      setSource('');
      setSavedSource('');
      return;
    }
    let cancelled = false;
    void api.readFile(slidePath(activeSlide.file)).then((content) => {
      if (cancelled) return;
      setSource(content);
      setSavedSource(content);
      setPropsDraft(JSON.stringify(propsFromHTML(content), null, 2));
    }).catch((cause: unknown) => { if (!cancelled) setError(cause instanceof Error ? cause.message : String(cause)); });
    return () => { cancelled = true; };
  }, [api, activeSlide?.file, revision]);

  const persistDeck = async (next: DeckDocument) => {
    deckRef.current = next;
    setDeck(next);
    await api.writeFile(DECK_PATH, `${JSON.stringify(next, null, 2)}\n`);
  };

  const selectSlide = (index: number) => {
    const slide = deckRef.current.slides[index];
    if (slide) setActiveId(slide.id);
  };

  const addSlide = async () => {
    const title = window.prompt('Slide title', `Slide ${deckRef.current.slides.length + 1}`);
    if (!title?.trim()) return;
    setSaving(true);
    setError(null);
    try {
      const id = `slide-${Date.now().toString(36)}`;
      const file = `slides/${id}.dc.html`;
      await api.writeFile(slidePath(file), starterSlide(title.trim()));
      const slide: DeckSlide = { id, title: title.trim(), file, speakerNotes: '' };
      await persistDeck({ ...deckRef.current, slides: [...deckRef.current.slides, slide] });
      setActiveId(id);
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : String(cause));
    } finally {
      setSaving(false);
    }
  };

  const duplicateSlide = async () => {
    if (!activeSlide) return;
    setSaving(true);
    setError(null);
    try {
      const id = `slide-${Date.now().toString(36)}`;
      const file = `slides/${id}.dc.html`;
      const content = await api.readFile(slidePath(activeSlide.file));
      await api.writeFile(slidePath(file), content);
      const duplicate: DeckSlide = { ...activeSlide, id, file, title: `${activeSlide.title ?? activeSlide.name ?? 'Slide'} copy` };
      const slides = [...deckRef.current.slides];
      slides.splice(activeIndex + 1, 0, duplicate);
      await persistDeck({ ...deckRef.current, slides });
      setActiveId(id);
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : String(cause));
    } finally {
      setSaving(false);
    }
  };

  const deleteSlide = async () => {
    if (!activeSlide || deckRef.current.slides.length <= 1) return;
    if (!window.confirm(`Delete “${activeSlide.title ?? 'slide'}” from the deck?`)) return;
    setSaving(true);
    try {
      const slides = deckRef.current.slides.filter((slide) => slide.id !== activeSlide.id);
      await persistDeck({ ...deckRef.current, slides });
      setActiveId(slides[Math.min(activeIndex, slides.length - 1)]?.id ?? null);
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : String(cause));
    } finally {
      setSaving(false);
    }
  };

  const moveSlide = async (from: number, to: number) => {
    if (to < 0 || to >= deckRef.current.slides.length || from === to) return;
    const slides = [...deckRef.current.slides];
    const [slide] = slides.splice(from, 1);
    slides.splice(to, 0, slide);
    await persistDeck({ ...deckRef.current, slides });
  };

  const setAspect = async (next: '16:9' | '4:3') => {
    const [width, height] = next === '16:9' ? [1280, 720] : [1024, 768];
    await persistDeck({ ...deckRef.current, width, height });
  };

  const saveSource = async () => {
    if (!activeSlide || source === savedSource) return;
    setSaving(true);
    setError(null);
    try {
      const content = await api.patchDC({ path: slidePath(activeSlide.file), mode: 'text', oldText: savedSource, newText: source });
      setSource(content);
      setSavedSource(content);
      setPropsDraft(JSON.stringify(propsFromHTML(content), null, 2));
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : String(cause));
    } finally {
      setSaving(false);
    }
  };

  const saveProps = async () => {
    if (!activeSlide) return;
    setSaving(true);
    setError(null);
    try {
      const nextProps = JSON.parse(propsDraft) as Record<string, unknown>;
      const content = await api.patchDC({ path: slidePath(activeSlide.file), mode: 'props', props: nextProps });
      setSource(content);
      setSavedSource(content);
      setPropsDraft(JSON.stringify(nextProps, null, 2));
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : String(cause));
    } finally {
      setSaving(false);
    }
  };

  const saveNotes = async () => {
    if (!activeSlide) return;
    const slides = deckRef.current.slides.map((slide) => slide.id === activeSlide.id ? { ...slide, speakerNotes: notesDraft } : slide);
    await persistDeck({ ...deckRef.current, slides });
  };

  const startPresenting = async () => {
    setPresenting(true);
  };

  const stopPresenting = async () => {
    setPresenting(false);
    if (document.fullscreenElement) {
      try { await document.exitFullscreen(); } catch { /* Browser may have already exited fullscreen. */ }
    }
  };

  useEffect(() => {
    if (!presenting) return;
    void presenterRef.current?.requestFullscreen?.().catch(() => undefined);
    const onFullscreenChange = () => {
      if (!document.fullscreenElement) setPresenting(false);
    };
    document.addEventListener('fullscreenchange', onFullscreenChange);
    const onKeyDown = (event: KeyboardEvent) => {
      if (event.key === 'ArrowRight') {
        event.preventDefault();
        selectSlide(Math.min(deckRef.current.slides.length - 1, activeIndex + 1));
      }
      if (event.key === 'ArrowLeft') {
        event.preventDefault();
        selectSlide(Math.max(0, activeIndex - 1));
      }
      if (event.key.toLowerCase() === 'n') setShowNotes((value) => !value);
      if (event.key === 'Escape') void stopPresenting();
    };
    window.addEventListener('keydown', onKeyDown);
    return () => {
      window.removeEventListener('keydown', onKeyDown);
      document.removeEventListener('fullscreenchange', onFullscreenChange);
    };
  }, [presenting, activeIndex]);

  return (
    <div className="slides-editor">
      <header className="slides-toolbar">
        <div className="slides-toolbar-group">
          <Button variant="ghost" size="sm" onClick={() => void addSlide()} disabled={saving}><Plus size={15} aria-hidden="true" /> Add slide</Button>
          <IconButton label="Duplicate slide" onClick={() => void duplicateSlide()} disabled={!activeSlide || saving}><Copy size={15} aria-hidden="true" /></IconButton>
          <IconButton label="Delete slide" onClick={() => void deleteSlide()} disabled={!activeSlide || deck.slides.length <= 1}><Trash2 size={15} aria-hidden="true" /></IconButton>
        </div>
        <div className="segmented-control" aria-label="Slide aspect ratio">
          <button type="button" className={cx(aspect === '16:9' && 'is-active')} onClick={() => void setAspect('16:9')}>16:9</button>
          <button type="button" className={cx(aspect === '4:3' && 'is-active')} onClick={() => void setAspect('4:3')}>4:3</button>
        </div>
        <div className="slides-toolbar-group">
          <Button variant="ghost" size="sm" onClick={() => onOpenExport('pptx')}><Download size={14} aria-hidden="true" /> PPTX</Button>
          <Button variant="ghost" size="sm" onClick={() => onOpenExport('pdf')}><Download size={14} aria-hidden="true" /> PDF</Button>
          <Button variant="primary" size="sm" onClick={() => void startPresenting()} disabled={!activeSlide}><Maximize size={14} aria-hidden="true" /> Present</Button>
        </div>
      </header>

      {error ? <div className="inline-error slides-error" role="alert">{error}</div> : null}
      <div className="slides-body">
        <aside className="slide-rail" aria-label="Slides">
          {deck.slides.map((slide, index) => (
            <div
              key={slide.id}
              className={cx('slide-thumbnail', slide.id === activeSlide?.id && 'is-active')}
              draggable
              onDragStart={() => setDragIndex(index)}
              onDragOver={(event) => event.preventDefault()}
              onDrop={() => { if (dragIndex !== null) void moveSlide(dragIndex, index); setDragIndex(null); }}
            >
              <button type="button" className="slide-thumbnail-main" onClick={() => selectSlide(index)} aria-label={`Open slide ${index + 1}: ${slide.title ?? 'Untitled'}`}>
                <div className="slide-thumbnail-stage" style={{ aspectRatio: `${deck.width ?? 1280} / ${deck.height ?? 720}` }}>
                  <span>{String(index + 1).padStart(2, '0')}</span>
                  <strong>{slide.title ?? slide.name ?? 'Untitled'}</strong>
                </div>
              </button>
              <div className="slide-thumbnail-meta">
                <span>{slide.title ?? slide.name ?? 'Untitled'}</span>
                <div>
                  <IconButton label="Move slide up" onClick={() => void moveSlide(index, index - 1)} disabled={index === 0}><ArrowLeft size={12} aria-hidden="true" /></IconButton>
                  <IconButton label="Move slide down" onClick={() => void moveSlide(index, index + 1)} disabled={index === deck.slides.length - 1}><ArrowRight size={12} aria-hidden="true" /></IconButton>
                </div>
              </div>
            </div>
          ))}
          <Button variant="ghost" size="sm" className="slide-add" onClick={() => void addSlide()}><Plus size={14} aria-hidden="true" /> New slide</Button>
        </aside>

        <main className="slide-stage-region">
          {loading ? <div className="editor-loading"><Spinner label="Loading deck" /></div> : null}
          {activeSlide ? (
            <>
              <div className="slide-stage-heading">
                <div><Badge tone="accent">Slide {activeIndex + 1} / {deck.slides.length}</Badge><h1>{activeSlide.title ?? activeSlide.name ?? 'Untitled slide'}</h1></div>
                <div className="slide-nav">
                  <IconButton label="Previous slide" onClick={() => selectSlide(activeIndex - 1)} disabled={activeIndex <= 0}><ArrowLeft size={16} aria-hidden="true" /></IconButton>
                  <IconButton label="Next slide" onClick={() => selectSlide(activeIndex + 1)} disabled={activeIndex >= deck.slides.length - 1}><ArrowRight size={16} aria-hidden="true" /></IconButton>
                </div>
              </div>
              <div className="slide-stage" style={{ aspectRatio: `${deck.width ?? 1280} / ${deck.height ?? 720}` }}>
                {api.fileUrl(slidePath(activeSlide.file)) ? (
                  <iframe data-testid="canvas-frame" title={activeSlide.title ?? 'Active slide'} src={api.fileUrl(slidePath(activeSlide.file))} sandbox={ARTIFACT_IFRAME_SANDBOX} />
                ) : null}
              </div>
              <section className="speaker-notes">
                <header><h2>Speaker notes</h2><Button variant="ghost" size="sm" onClick={() => void saveNotes()}><Save size={13} aria-hidden="true" /> Save notes</Button></header>
                <textarea value={notesDraft} onChange={(event) => setNotesDraft(event.target.value)} onBlur={() => void saveNotes()} rows={4} aria-label="Speaker notes" placeholder="Add talking points, transitions, or reminders…" />
              </section>
            </>
          ) : <div className="drawer-empty"><h3>No slides yet</h3><Button variant="primary" onClick={() => void addSlide()}><Plus size={15} aria-hidden="true" /> Add slide</Button></div>}
        </main>

        <aside className="slide-inspector">
          <header className="inspector-header"><div><span className="inspector-eyebrow">Slide source</span><h2>{activeSlide?.title ?? 'No slide'}</h2></div></header>
          {activeSlide ? (
            <div className="inspector-scroll">
              <div className="segmented-control">
                <button type="button" className={cx(inspectorTab === 'source' && 'is-active')} onClick={() => setInspectorTab('source')}>HTML</button>
                <button type="button" className={cx(inspectorTab === 'props' && 'is-active')} onClick={() => setInspectorTab('props')}>Props</button>
              </div>
              {inspectorTab === 'source' ? (
                <Field label=".dc.html" hint="Text patches preserve all unrelated bytes.">
                  <textarea className="code-input source-input" value={source} onChange={(event) => setSource(event.target.value)} rows={24} spellCheck={false} aria-label="Slide HTML source" />
                </Field>
              ) : (
                <Field label="data-props"><textarea className="code-input" value={propsDraft} onChange={(event) => setPropsDraft(event.target.value)} rows={12} spellCheck={false} aria-label="Slide data props" /></Field>
              )}
              <Button variant="secondary" size="sm" onClick={() => void (inspectorTab === 'source' ? saveSource() : saveProps())} disabled={saving || (inspectorTab === 'source' && source === savedSource)}><Save size={14} aria-hidden="true" /> Save {inspectorTab === 'source' ? 'source' : 'props'}</Button>
              <code className="path-label">{slidePath(activeSlide.file)}</code>
            </div>
          ) : null}
        </aside>
      </div>

      {presenting && activeSlide ? (
        <div ref={presenterRef} className="presenter-overlay" role="dialog" aria-modal="true" aria-label="Presentation">
          <header className="presenter-header">
            <Badge tone="accent">{activeIndex + 1} / {deck.slides.length}</Badge>
            <div>
              <Button variant="ghost" size="sm" onClick={() => setShowNotes((value) => !value)}>{showNotes ? 'Hide notes' : 'Show notes'}</Button>
              <IconButton label="Exit presentation" onClick={() => void stopPresenting()}><X size={18} aria-hidden="true" /></IconButton>
            </div>
          </header>
          <div className="presenter-body">
            <div className="presenter-stage" style={{ aspectRatio: `${deck.width ?? 1280} / ${deck.height ?? 720}` }}>
              {api.fileUrl(slidePath(activeSlide.file)) ? (
                <iframe title="Presenting slide" src={api.fileUrl(slidePath(activeSlide.file))} sandbox={ARTIFACT_IFRAME_SANDBOX} />
              ) : null}
            </div>
            {showNotes ? <aside className="presenter-notes"><h2>Speaker notes</h2><p>{notesDraft || 'No notes for this slide.'}</p></aside> : null}
          </div>
          <footer className="presenter-footer">
            <Button variant="ghost" size="sm" onClick={() => selectSlide(activeIndex - 1)} disabled={activeIndex <= 0}><ArrowLeft size={15} aria-hidden="true" /> Previous</Button>
            <span>← / → navigate · N notes · Esc exit</span>
            <Button variant="ghost" size="sm" onClick={() => selectSlide(activeIndex + 1)} disabled={activeIndex >= deck.slides.length - 1}>Next <ArrowRight size={15} aria-hidden="true" /></Button>
          </footer>
        </div>
      ) : null}
    </div>
  );
}
