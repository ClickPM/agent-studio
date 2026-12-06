export interface MotionScene {
  id: string;
  start: number;
  duration: number;
  file: string;
  [key: string]: unknown;
}

export interface MotionMeta {
  version: number;
  name: string;
  width: number;
  height: number;
  duration: number;
  fps: number;
  scenes: MotionScene[];
  [key: string]: unknown;
}

export interface ResolvedMotionScene {
  scene: MotionScene;
  index: number;
  localTime: number;
}

export function clamp(value: number, min: number, max: number): number {
  return Math.min(max, Math.max(min, value));
}

export function normalizeMotionMeta(input: unknown): MotionMeta {
  const raw = typeof input === 'object' && input !== null && !Array.isArray(input) ? input as Record<string, unknown> : {};
  const scenes = Array.isArray(raw.scenes)
    ? raw.scenes.flatMap((scene, index): MotionScene[] => {
        if (typeof scene !== 'object' || scene === null || Array.isArray(scene)) return [];
        const value = scene as Record<string, unknown>;
        const start = typeof value.start === 'number' && Number.isFinite(value.start) ? Math.max(0, value.start) : index;
        const duration = typeof value.duration === 'number' && Number.isFinite(value.duration) ? Math.max(0.01, value.duration) : 1;
        return [{
          ...value,
          id: typeof value.id === 'string' && value.id ? value.id : `scene-${index + 1}`,
          start,
          duration,
          file: typeof value.file === 'string' && value.file ? value.file : `scenes/scene-${index + 1}.html`,
        }];
      })
    : [];
  return {
    ...raw,
    version: typeof raw.version === 'number' ? raw.version : 1,
    name: typeof raw.name === 'string' ? raw.name : 'Motion',
    width: typeof raw.width === 'number' && raw.width > 0 ? raw.width : 1280,
    height: typeof raw.height === 'number' && raw.height > 0 ? raw.height : 720,
    duration: typeof raw.duration === 'number' && raw.duration > 0 ? raw.duration : Math.max(1, ...scenes.map((scene) => scene.start + scene.duration)),
    fps: typeof raw.fps === 'number' && raw.fps > 0 ? raw.fps : 30,
    scenes,
  };
}

/** Resolve the scene at an absolute timeline time. Boundaries belong to the next scene. */
export function resolveSceneAtTime(scenes: MotionScene[], time: number): ResolvedMotionScene | null {
  if (scenes.length === 0 || !Number.isFinite(time) || time < 0) return null;
  const ordered = scenes
    .map((scene, index) => ({ scene, index }))
    .sort((left, right) => left.scene.start - right.scene.start || left.index - right.index);
  for (const entry of ordered) {
    const end = entry.scene.start + entry.scene.duration;
    if (time >= entry.scene.start && (time < end || entry === ordered[ordered.length - 1])) {
      return { scene: entry.scene, index: entry.index, localTime: Math.max(0, time - entry.scene.start) };
    }
  }
  return null;
}

export function formatTimecode(seconds: number, fps: number): string {
  if (!Number.isFinite(seconds) || !Number.isFinite(fps) || fps <= 0) return '00:00.00';
  const safeFps = Math.max(1, Math.round(fps));
  const totalFrames = Math.max(0, Math.floor(seconds * safeFps + 1e-7));
  const minutes = Math.floor(totalFrames / (safeFps * 60));
  const wholeSeconds = Math.floor(totalFrames / safeFps) % 60;
  const frames = totalFrames % safeFps;
  return `${String(minutes).padStart(2, '0')}:${String(wholeSeconds).padStart(2, '0')}.${String(frames).padStart(2, '0')}`;
}

export function timeToFrame(time: number, fps: number): number {
  return Math.max(0, Math.floor(time * fps + 1e-7));
}

export function frameToTime(frame: number, fps: number): number {
  return Math.max(0, frame) / fps;
}

export function sceneEnd(scene: MotionScene): number {
  return scene.start + scene.duration;
}

export function projectScenePath(file: string): string {
  const normalized = file.replace(/^\/+/, '');
  return normalized.startsWith('project/') ? normalized : `project/${normalized}`;
}
