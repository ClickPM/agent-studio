import { useCallback, useEffect, useMemo, useRef, useState, type MouseEvent } from 'react';
import {
  AlertCircle,
  CheckCircle2,
  ChevronsLeft,
  ChevronsRight,
  Code2,
  Download,
  Film,
  MessageSquarePlus,
  Pause,
  Play,
  Plus,
  Repeat,
  Save,
  Settings2,
  SkipBack,
  SkipForward,
  X,
} from 'lucide-react';
import { ARTIFACT_IFRAME_SANDBOX, type CommentAnchor, type EditorProps } from '../types';
import {
  clamp,
  formatTimecode,
  frameToTime,
  normalizeMotionMeta,
  projectScenePath,
  resolveSceneAtTime,
  sceneEnd,
  timeToFrame,
  type MotionMeta,
  type MotionScene,
} from './utils';

const buttonClass = 'inline-flex items-center gap-1.5 whitespace-nowrap rounded-md border border-[var(--as-line)] bg-[var(--as-surface-2)] px-2.5 py-1.5 text-xs font-medium text-[var(--as-ink)] hover:bg-[var(--as-line)] focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-[var(--as-accent)]';
const iconButtonClass = 'inline-flex h-8 w-8 shrink-0 items-center justify-center rounded-md border border-[var(--as-line)] bg-[var(--as-surface-2)] text-[var(--as-ink)] hover:bg-[var(--as-line)] focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-[var(--as-accent)]';
const inputClass = 'w-full rounded-md border border-[var(--as-line)] bg-[var(--as-bg)] px-2.5 py-1.5 text-sm text-[var(--as-ink)] outline-none focus:border-[var(--as-accent)]';

type SaveState = 'saved' | 'saving' | 'error';

function newScene(index: number, start: number): MotionScene {
  const id = `scene-${Date.now().toString(36)}-${index}`;
  return { id, start, duration: 2, file: `scenes/${id}.html` };
}

function starterSceneHTML(title: string): string {
  return `<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1">
<title>${title.replace(/[<>&]/g, '')}</title>
<style>
  :root{color-scheme:dark}*{box-sizing:border-box}html,body{margin:0;width:100%;height:100%;overflow:hidden;background:#0b0b0c;color:#ededed;font-family:Inter,ui-sans-serif,system-ui,sans-serif}main{display:grid;place-items:center;width:100%;height:100%}.card{text-align:center}.dot{width:72px;height:72px;margin:0 auto 24px;border-radius:50%;background:#3b82f6;box-shadow:0 0 60px rgba(59,130,246,.45)}h1{font-size:clamp(32px,6vw,76px);letter-spacing:-.04em;margin:0}p{color:#9e9ea8}
</style>
</head>
<body><main><div class="card"><div class="dot" id="dot"></div><h1>${title.replace(/[<>&]/g, '')}</h1><p>Deterministic scene · <span id="time">0.00</span>s</p></div></main>
<script>
  window.__STUDIO_RENDER__ = function(time) {
    const phase = (time % 2) / 2;
    document.getElementById('dot').style.transform = 'translateY(' + (-18 * Math.sin(phase * Math.PI * 2)) + 'px) scale(' + (0.9 + phase * 0.2) + ')';
    document.getElementById('time').textContent = time.toFixed(2);
  };
  window.__STUDIO_RENDER__(window.__STUDIO_TIME__ || 0);
</script>
</body>
</html>`;
}

export function MotionEditor({ artifact, comments, revision, api, onOpenExport, onSelectComment }: EditorProps) {
  const [meta, setMeta] = useState<MotionMeta | null>(null);
  const metaRef = useRef<MotionMeta | null>(null);
  const [currentTime, setCurrentTime] = useState(0);
  const timeRef = useRef(0);
  const [playing, setPlaying] = useState(false);
  const playingRef = useRef(false);
  const [loop, setLoop] = useState(true);
  const [commentMode, setCommentMode] = useState(false);
  const [selectedSceneId, setSelectedSceneId] = useState('');
  const [showSource, setShowSource] = useState(false);
  const [sourceText, setSourceText] = useState('');
  const [sourceLoading, setSourceLoading] = useState(false);
  const [saveState, setSaveState] = useState<SaveState>('saved');
  const [error, setError] = useState('');
  const [showComment, setShowComment] = useState(false);
  const [commentBody, setCommentBody] = useState('');
  const [pendingAnchor, setPendingAnchor] = useState<CommentAnchor>({});
  const [stageScale, setStageScale] = useState(1);
  const [sceneVersion, setSceneVersion] = useState(0);
  const iframeRef = useRef<HTMLIFrameElement>(null);
  const viewportRef = useRef<HTMLDivElement>(null);
  const saveQueue = useRef<Promise<void>>(Promise.resolve());
  const loadedRevision = useRef(revision);

  const applyMeta = useCallback((next: MotionMeta) => {
    metaRef.current = next;
    setMeta(next);
    setCurrentTime((time) => {
      const clamped = clamp(time, 0, next.duration);
      timeRef.current = clamped;
      return clamped;
    });
  }, []);

  const load = useCallback(async () => {
    setError('');
    try {
      applyMeta(normalizeMotionMeta(await api.getData('db/film/meta.json')));
    } catch (loadError) {
      setError(loadError instanceof Error ? loadError.message : '无法加载动效项目。');
    }
  }, [api, applyMeta]);

  useEffect(() => { void load(); }, [load]);

  useEffect(() => {
    if (revision === loadedRevision.current || saveState === 'saving') return;
    loadedRevision.current = revision;
    void load();
  }, [load, revision, saveState]);

  const driveFrame = useCallback((time: number) => {
    const currentMeta = metaRef.current;
    const target = iframeRef.current?.contentWindow;
    if (!currentMeta || !target) return;
    const frame = timeToFrame(time, currentMeta.fps);
    target.postMessage({ type: 'studio:time', time, frame, fps: currentMeta.fps }, '*');
  }, []);

  const seek = useCallback((time: number) => {
    const duration = metaRef.current?.duration ?? 0;
    const next = clamp(time, 0, duration);
    timeRef.current = next;
    setCurrentTime(next);
    driveFrame(next);
  }, [driveFrame]);

  useEffect(() => {
    if (!playing) {
      playingRef.current = false;
      return;
    }
    playingRef.current = true;
    let animationFrame = 0;
    let previous = performance.now();
    const tick = (now: number) => {
      const currentMeta = metaRef.current;
      if (!currentMeta) return;
      const delta = Math.max(0, (now - previous) / 1000);
      previous = now;
      let next = timeRef.current + delta;
      if (next >= currentMeta.duration) {
        if (loop) {
          next %= currentMeta.duration;
        } else {
          next = currentMeta.duration;
          setPlaying(false);
        }
      }
      timeRef.current = next;
      setCurrentTime(next);
      driveFrame(next);
      if (playingRef.current) animationFrame = requestAnimationFrame(tick);
    };
    animationFrame = requestAnimationFrame(tick);
    return () => {
      cancelAnimationFrame(animationFrame);
      playingRef.current = false;
    };
  }, [driveFrame, loop, playing]);

  const activeResolution = useMemo(() => meta ? resolveSceneAtTime(meta.scenes, currentTime) : null, [currentTime, meta]);
  const activeScene = activeResolution?.scene;
  const selectedScene = meta?.scenes.find((scene) => scene.id === selectedSceneId) ?? activeScene;

  useEffect(() => {
    if (activeScene) setSelectedSceneId((current) => current === activeScene.id ? current : activeScene.id);
  }, [activeScene]);

  useEffect(() => {
    if (!meta || !viewportRef.current) return;
    const viewport = viewportRef.current;
    const update = () => {
      const rect = viewport.getBoundingClientRect();
      if (!rect.width || !rect.height) return;
      setStageScale(Math.min(rect.width / meta.width, rect.height / meta.height));
    };
    update();
    const observer = new ResizeObserver(update);
    observer.observe(viewport);
    return () => observer.disconnect();
  }, [meta]);

  useEffect(() => {
    if (!showSource || !selectedScene || saveState === 'saving') return;
    let cancelled = false;
    setSourceLoading(true);
    api.readFile(projectScenePath(selectedScene.file))
      .then((source) => { if (!cancelled) setSourceText(source); })
      .catch((readError) => { if (!cancelled) setError(readError instanceof Error ? readError.message : '无法读取场景源码。'); })
      .finally(() => { if (!cancelled) setSourceLoading(false); });
    return () => { cancelled = true; };
  }, [api, revision, saveState, selectedScene, showSource]);

  const persistMeta = useCallback((next: MotionMeta) => {
    setSaveState('saving');
    const task = saveQueue.current.catch(() => undefined).then(async () => {
      try {
        await api.setData('db/film/meta.json', next);
        setSaveState('saved');
      } catch (saveError) {
        setSaveState('error');
        throw saveError;
      }
    });
    saveQueue.current = task.catch(() => undefined);
    return task;
  }, [api]);

  const updateMeta = (patch: Partial<MotionMeta>, persist = true) => {
    const current = metaRef.current;
    if (!current) return;
    const next = normalizeMotionMeta({ ...current, ...patch });
    applyMeta(next);
    if (next.duration < timeRef.current) seek(next.duration);
    if (persist) void persistMeta(next).catch((saveError) => setError(saveError instanceof Error ? saveError.message : '无法保存动效设置。'));
  };

  const updateScene = (id: string, patch: Partial<MotionScene>, persist = true) => {
    const current = metaRef.current;
    if (!current) return;
    const next = normalizeMotionMeta({ ...current, scenes: current.scenes.map((scene) => scene.id === id ? { ...scene, ...patch } : scene) });
    applyMeta(next);
    if (persist) void persistMeta(next).catch((saveError) => setError(saveError instanceof Error ? saveError.message : '无法保存场景。'));
  };

  const addScene = async () => {
    const current = metaRef.current;
    if (!current) return;
    const start = current.scenes.length ? Math.max(...current.scenes.map(sceneEnd)) : 0;
    const scene = newScene(current.scenes.length + 1, start);
    setError('');
    try {
      await api.writeFile(projectScenePath(scene.file), starterSceneHTML(scene.id));
      const next = normalizeMotionMeta({ ...current, scenes: [...current.scenes, scene], duration: Math.max(current.duration, sceneEnd(scene)) });
      applyMeta(next);
      setSelectedSceneId(scene.id);
      seek(scene.start);
      await persistMeta(next);
    } catch (saveError) {
      setError(saveError instanceof Error ? saveError.message : '无法添加场景。');
    }
  };

  const saveSource = async () => {
    if (!selectedScene) return;
    setSaveState('saving');
    try {
      await api.writeFile(projectScenePath(selectedScene.file), sourceText);
      setSaveState('saved');
      setSceneVersion((version) => version + 1);
    } catch (saveError) {
      setSaveState('error');
      setError(saveError instanceof Error ? saveError.message : '无法保存场景源码。');
    }
  };

  const togglePlayback = () => {
    if (!meta) return;
    if (!playing && timeRef.current >= meta.duration - 1e-6) seek(0);
    setPlaying((current) => !current);
  };

  const stepFrame = (direction: -1 | 1) => {
    if (!meta) return;
    setPlaying(false);
    seek(frameToTime(timeToFrame(timeRef.current, meta.fps) + direction, meta.fps));
  };

  const openCommentAtTime = () => {
    setPendingAnchor({ timeSec: currentTime });
    setCommentBody('');
    setShowComment(true);
  };

  const handleStageClick = (event: MouseEvent<HTMLDivElement>) => {
    if (!commentMode || !meta) return;
    const rect = event.currentTarget.getBoundingClientRect();
    const renderedWidth = meta.width * stageScale;
    const renderedHeight = meta.height * stageScale;
    const offsetX = (rect.width - renderedWidth) / 2;
    const offsetY = (rect.height - renderedHeight) / 2;
    setPendingAnchor({
      timeSec: currentTime,
      x: clamp((event.clientX - rect.left - offsetX) / stageScale, 0, meta.width),
      y: clamp((event.clientY - rect.top - offsetY) / stageScale, 0, meta.height),
    });
    setCommentBody('');
    setShowComment(true);
  };

  const addComment = async () => {
    if (!commentBody.trim()) return;
    try {
      await api.addComment(commentBody.trim(), pendingAnchor);
      setShowComment(false);
      setCommentBody('');
      setCommentMode(false);
    } catch (commentError) {
      setError(commentError instanceof Error ? commentError.message : '无法添加评论。');
    }
  };

  if (!meta) return <div className="flex h-full flex-col items-center justify-center gap-3 p-8 text-center"><AlertCircle className="h-7 w-7 text-[var(--as-muted)]" /><p className="text-sm text-[var(--as-muted)]">{error || '正在加载动效项目…'}</p><button type="button" className={buttonClass} onClick={() => void load()}>重试</button></div>;

  const frame = timeToFrame(currentTime, meta.fps);
  const timedComments = comments.filter((comment) => typeof comment.anchor?.timeSec === 'number');

  return (
    <section className="relative flex h-full min-h-0 w-full flex-col bg-[var(--as-bg)] text-[var(--as-ink)]" aria-label={`${artifact.title} 动效编辑器`}>
      <header className="flex flex-wrap items-center gap-2 border-b border-[var(--as-line)] bg-[var(--as-surface)] px-3 py-2">
        <div className="mr-2 flex items-center gap-2 text-sm font-semibold"><Film className="h-4 w-4 text-[var(--as-accent)]" /><span className="max-w-56 truncate">{meta.name || artifact.title}</span></div>
        <button type="button" className={buttonClass} onClick={() => void addScene()}><Plus className="h-3.5 w-3.5" />添加场景</button>
        <button type="button" className={buttonClass} onClick={() => setShowSource(true)}><Code2 className="h-3.5 w-3.5" />场景源码</button>
        <button type="button" className={`${buttonClass} ${commentMode ? 'border-[var(--as-accent-line)]! bg-[var(--as-accent-soft)]! text-[var(--as-accent)]!' : ''}`} onClick={() => setCommentMode((current) => !current)}><MessageSquarePlus className="h-3.5 w-3.5" />{commentMode ? '点击舞台…' : '在舞台上评论'}</button>
        <div className="ml-auto flex items-center gap-1.5">
          <span className="mr-1 inline-flex items-center gap-1 text-[11px] text-[var(--as-muted)]" role="status">{saveState === 'saving' ? '正在保存…' : saveState === 'error' ? '保存失败' : <><CheckCircle2 className="h-3 w-3" />已保存</>}</span>
          {(['mp4', 'gif', 'html'] as const).map((format) => <button type="button" key={format} className={buttonClass} onClick={() => onOpenExport(format)}><Download className="h-3.5 w-3.5" />{format.toUpperCase()}</button>)}
        </div>
      </header>
      {error && <div className="border-b border-[var(--as-line)] bg-[var(--as-err-soft)] px-3 py-2 text-xs text-[var(--as-err)]">{error}</div>}

      <div className="flex min-h-0 flex-1">
        <main className="flex min-w-0 flex-1 flex-col">
          <div ref={viewportRef} className={`relative min-h-0 flex-1 overflow-hidden bg-[var(--as-bg)] ${commentMode ? 'cursor-crosshair' : ''}`} onClick={handleStageClick} aria-label="动效舞台">
            {activeScene && api.fileUrl(projectScenePath(activeScene.file), { bridge: true }) ? (
              <iframe
                data-testid="canvas-frame"
                key={`${activeScene.id}-${sceneVersion}`}
                ref={iframeRef}
                title={`场景 ${activeScene.id}`}
                src={api.fileUrl(projectScenePath(activeScene.file), { bridge: true })}
                sandbox={ARTIFACT_IFRAME_SANDBOX}
                onLoad={() => driveFrame(timeRef.current)}
                className="absolute left-1/2 top-1/2 origin-center rounded-sm bg-white shadow-2xl"
                style={{ width: meta.width, height: meta.height, transform: `translate(-50%, -50%) scale(${stageScale})` }}
              />
            ) : !activeScene ? (
              <div className="flex h-full items-center justify-center text-sm text-[var(--as-muted)]">当前时间没有场景，添加一个场景开始吧。</div>
            ) : null}
            {commentMode && <div className="absolute inset-0 z-20" aria-label="在舞台上放置评论" />}
            <div className="pointer-events-none absolute left-3 top-3 rounded-md bg-black/65 px-2 py-1 font-mono text-[11px] text-white">{activeScene?.id ?? '无场景'} · {formatTimecode(currentTime, meta.fps)}</div>
            {commentMode && <div className="pointer-events-none absolute bottom-3 left-1/2 -translate-x-1/2 rounded-full bg-[var(--as-accent)] px-3 py-1 text-xs font-medium text-[var(--as-on-accent)]">点击舞台，放置带时间点的评论</div>}
          </div>

          <section className="border-t border-[var(--as-line)] bg-[var(--as-surface)] px-3 py-2" aria-label="播放时间轴">
            <div className="flex flex-wrap items-center gap-1.5">
              <button type="button" className={iconButtonClass} aria-label="跳到开头" onClick={() => { setPlaying(false); seek(0); }}><ChevronsLeft className="h-4 w-4" /></button>
              <button type="button" className={iconButtonClass} aria-label="上一帧" onClick={() => stepFrame(-1)}><SkipBack className="h-4 w-4" /></button>
              <button type="button" className={`${iconButtonClass} border-[var(--as-accent)]! bg-[var(--as-accent)]! text-[var(--as-on-accent)]! hover:opacity-90`} aria-label={playing ? '暂停' : '播放'} onClick={togglePlayback}>{playing ? <Pause className="h-4 w-4" /> : <Play className="h-4 w-4" />}</button>
              <button type="button" className={iconButtonClass} aria-label="下一帧" onClick={() => stepFrame(1)}><SkipForward className="h-4 w-4" /></button>
              <button type="button" className={iconButtonClass} aria-label="跳到结尾" onClick={() => { setPlaying(false); seek(meta.duration); }}><ChevronsRight className="h-4 w-4" /></button>
              <button type="button" className={`${iconButtonClass} ${loop ? 'border-[var(--as-accent-line)]! bg-[var(--as-accent-soft)]! text-[var(--as-accent)]!' : ''}`} aria-label="循环播放" aria-pressed={loop} onClick={() => setLoop((current) => !current)}><Repeat className="h-4 w-4" /></button>
              <div className="ml-2 font-mono text-sm tabular-nums">{formatTimecode(currentTime, meta.fps)}</div>
              <div className="text-[11px] text-[var(--as-muted)]">第 {frame} / {timeToFrame(meta.duration, meta.fps)} 帧</div>
              <button type="button" className={`${buttonClass} ml-auto`} onClick={openCommentAtTime}><MessageSquarePlus className="h-3.5 w-3.5" />在当前时间评论</button>
            </div>
            <div className="relative mt-3 h-16 rounded-md border border-[var(--as-line)] bg-[var(--as-bg)]">
              <input type="range" min={0} max={meta.duration} step={1 / meta.fps} value={currentTime} aria-label="拖动时间轴" onChange={(event) => { setPlaying(false); seek(Number(event.target.value)); }} className="absolute inset-x-2 top-0 z-20 w-[calc(100%_-_1rem)] accent-[var(--as-accent)]" />
              <div className="absolute inset-x-0 bottom-0 top-5 overflow-hidden rounded-b-md">
                {meta.scenes.map((scene, index) => {
                  const selected = scene.id === selectedScene?.id;
                  return <button type="button" key={scene.id} className={`absolute top-0 h-11 overflow-hidden border-b-2 px-2 text-left text-[11px] ${selected ? 'border-[var(--as-accent)] bg-[color-mix(in_srgb,var(--as-accent)_20%,var(--as-surface-2))]' : 'border-[var(--as-line)] bg-[var(--as-surface-2)] text-[var(--as-muted)] hover:bg-[var(--as-line)]'}`} style={{ left: `${(scene.start / meta.duration) * 100}%`, width: `${Math.max(0.5, (scene.duration / meta.duration) * 100)}%` }} onClick={() => { setSelectedSceneId(scene.id); seek(scene.start); }} title={`${scene.id} · ${scene.start.toFixed(2)}s + ${scene.duration.toFixed(2)}s`}><span className="block truncate font-medium">{index + 1}. {scene.id}</span><span className="block truncate opacity-70">{scene.duration.toFixed(2)}s</span></button>;
                })}
                {timedComments.map((comment) => <button type="button" key={comment.id} className="absolute top-0 z-10 h-3 w-3 -translate-x-1/2 rounded-full border border-[var(--as-surface)] bg-[var(--as-warn)] text-[8px] text-black" style={{ left: `${clamp((comment.anchor?.timeSec ?? 0) / meta.duration, 0, 1) * 100}%` }} aria-label={`${formatTimecode(comment.anchor?.timeSec ?? 0, meta.fps)} 的评论`} title={comment.body} onClick={() => { seek(comment.anchor?.timeSec ?? 0); onSelectComment?.(comment.id); }} />)}
              </div>
            </div>
          </section>
        </main>

        <aside className="flex w-80 shrink-0 flex-col overflow-auto border-l border-[var(--as-line)] bg-[var(--as-surface)]" aria-label="合成与场景设置">
          <section className="border-b border-[var(--as-line)] p-3">
            <h2 className="mb-2 flex items-center gap-2 text-xs font-semibold uppercase tracking-wide text-[var(--as-muted)]"><Settings2 className="h-3.5 w-3.5" />合成设置</h2>
            <div className="grid grid-cols-2 gap-2">
              <label className="text-[11px] text-[var(--as-muted)]">FPS<select className={`${inputClass} mt-1`} value={meta.fps} onChange={(event) => updateMeta({ fps: Number(event.target.value) })}><option value={24}>24</option><option value={30}>30</option><option value={60}>60</option></select></label>
              <label className="text-[11px] text-[var(--as-muted)]">时长（秒）<input type="number" min={0.1} step={0.1} className={`${inputClass} mt-1`} value={meta.duration} onChange={(event) => updateMeta({ duration: Math.max(0.1, Number(event.target.value)) }, false)} onBlur={() => void persistMeta(metaRef.current!).catch(() => undefined)} /></label>
              <label className="text-[11px] text-[var(--as-muted)]">宽度<input type="number" min={16} step={1} className={`${inputClass} mt-1`} value={meta.width} onChange={(event) => updateMeta({ width: Math.max(16, Number(event.target.value)) }, false)} onBlur={() => void persistMeta(metaRef.current!).catch(() => undefined)} /></label>
              <label className="text-[11px] text-[var(--as-muted)]">高度<input type="number" min={16} step={1} className={`${inputClass} mt-1`} value={meta.height} onChange={(event) => updateMeta({ height: Math.max(16, Number(event.target.value)) }, false)} onBlur={() => void persistMeta(metaRef.current!).catch(() => undefined)} /></label>
            </div>
          </section>

          {selectedScene && <section className="border-b border-[var(--as-line)] p-3">
            <h2 className="mb-2 text-xs font-semibold uppercase tracking-wide text-[var(--as-muted)]">选中的场景</h2>
            <p className="mb-2 truncate font-mono text-xs">{selectedScene.id}</p>
            <div className="grid grid-cols-2 gap-2">
              <label className="text-[11px] text-[var(--as-muted)]">开始（秒）<input type="number" min={0} step={0.01} className={`${inputClass} mt-1`} value={selectedScene.start} onChange={(event) => updateScene(selectedScene.id, { start: Math.max(0, Number(event.target.value)) }, false)} onBlur={() => void persistMeta(metaRef.current!).catch(() => undefined)} /></label>
              <label className="text-[11px] text-[var(--as-muted)]">时长（秒）<input type="number" min={0.01} step={0.01} className={`${inputClass} mt-1`} value={selectedScene.duration} onChange={(event) => updateScene(selectedScene.id, { duration: Math.max(0.01, Number(event.target.value)) }, false)} onBlur={() => void persistMeta(metaRef.current!).catch(() => undefined)} /></label>
            </div>
            <label className="mt-2 block text-[11px] text-[var(--as-muted)]">场景文件<input className={`${inputClass} mt-1 font-mono text-xs`} value={selectedScene.file} onChange={(event) => updateScene(selectedScene.id, { file: event.target.value }, false)} onBlur={() => void persistMeta(metaRef.current!).catch(() => undefined)} /></label>
            <button type="button" className={`${buttonClass} mt-2 w-full justify-center`} onClick={() => setShowSource(true)}><Code2 className="h-3.5 w-3.5" />编辑 HTML 源码</button>
          </section>}

          <section className="min-h-0 flex-1 p-3">
            <div className="mb-2 flex items-center gap-2"><MessageSquarePlus className="h-3.5 w-3.5 text-[var(--as-muted)]" /><h2 className="text-xs font-semibold uppercase tracking-wide text-[var(--as-muted)]">时间轴评论</h2><span className="ml-auto rounded-full bg-[var(--as-surface-2)] px-2 py-0.5 text-[10px]">{timedComments.length}</span></div>
            {timedComments.length === 0 ? <p className="py-4 text-center text-[11px] text-[var(--as-muted)]">还没有带时间点的评论。</p> : <div className="space-y-2">{[...timedComments].sort((left, right) => (left.anchor?.timeSec ?? 0) - (right.anchor?.timeSec ?? 0)).map((comment) => <button type="button" key={comment.id} className="w-full rounded-md border border-[var(--as-line)] bg-[var(--as-bg)] p-2.5 text-left hover:bg-[var(--as-surface-2)]" onClick={() => { seek(comment.anchor?.timeSec ?? 0); onSelectComment?.(comment.id); }}><div className="flex items-center gap-2 text-[11px]"><span className="font-medium">{comment.author}</span><span className="ml-auto font-mono text-[var(--as-accent)]">{formatTimecode(comment.anchor?.timeSec ?? 0, meta.fps)}</span></div><p className="mt-1 whitespace-pre-wrap text-xs">{comment.body}</p>{typeof comment.anchor?.x === 'number' && typeof comment.anchor?.y === 'number' && <p className="mt-1 text-[10px] text-[var(--as-muted)]">舞台位置 {Math.round(comment.anchor.x)}, {Math.round(comment.anchor.y)}</p>}</button>)}</div>}
          </section>
        </aside>
      </div>

      {showSource && selectedScene && <aside className="absolute inset-y-0 right-0 z-40 flex w-[min(680px,94vw)] flex-col border-l border-[var(--as-line)] bg-[var(--as-surface)] shadow-2xl" aria-label="场景源码编辑器"><header className="flex items-center gap-2 border-b border-[var(--as-line)] px-4 py-3"><Code2 className="h-4 w-4 text-[var(--as-accent)]" /><h2 className="truncate text-sm font-semibold">{selectedScene.file}</h2><button type="button" className={`${buttonClass} ml-auto`} disabled={sourceLoading} onClick={() => void saveSource()}><Save className="h-3.5 w-3.5" />保存</button><button type="button" className={iconButtonClass} aria-label="关闭" onClick={() => setShowSource(false)}><X className="h-4 w-4" /></button></header>{sourceLoading ? <div className="p-4 text-sm text-[var(--as-muted)]">正在加载源码…</div> : <textarea aria-label="场景 HTML 源码" spellCheck={false} className="min-h-0 flex-1 resize-none bg-[var(--as-bg)] p-4 font-mono text-xs leading-relaxed text-[var(--as-ink)] outline-none" value={sourceText} onChange={(event) => setSourceText(event.target.value)} />}</aside>}

      {showComment && <div className="absolute inset-0 z-50 flex items-center justify-center bg-[var(--as-backdrop)] p-4" role="presentation" onMouseDown={(event) => { if (event.target === event.currentTarget) setShowComment(false); }}><section className="w-full max-w-lg rounded-xl border border-[var(--as-line)] bg-[var(--as-surface)] p-4 shadow-2xl" role="dialog" aria-modal="true" aria-label="添加动效评论"><header className="mb-3 flex items-center justify-between"><h2 className="text-sm font-semibold">在 {formatTimecode(pendingAnchor.timeSec ?? currentTime, meta.fps)} 评论</h2><button type="button" className={iconButtonClass} aria-label="关闭" onClick={() => setShowComment(false)}><X className="h-4 w-4" /></button></header><textarea autoFocus className={`${inputClass} h-28 resize-y`} value={commentBody} onChange={(event) => setCommentBody(event.target.value)} placeholder="描述这一时刻需要怎么改…" /><div className="mt-3 flex justify-end gap-2"><button type="button" className={buttonClass} onClick={() => setShowComment(false)}>取消</button><button type="button" className={buttonClass + ' border-[var(--as-accent)]! bg-[var(--as-accent)]! text-[var(--as-on-accent)]! hover:opacity-90'} disabled={!commentBody.trim()} onClick={() => void addComment()}>添加评论</button></div></section></div>}
    </section>
  );
}
