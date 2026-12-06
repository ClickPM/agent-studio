import { describe, expect, it } from 'vitest';
import {
  formatTimecode,
  frameToTime,
  normalizeMotionMeta,
  projectScenePath,
  resolveSceneAtTime,
  timeToFrame,
  type MotionScene,
} from './utils';

const scenes: MotionScene[] = [
  { id: 'intro', start: 0, duration: 2, file: 'scenes/intro.html' },
  { id: 'demo', start: 2, duration: 3, file: 'scenes/demo.html' },
  { id: 'outro', start: 5, duration: 1, file: 'scenes/outro.html' },
];

describe('motion scene resolution', () => {
  it('resolves scenes and local time at boundaries', () => {
    expect(resolveSceneAtTime(scenes, 1.5)).toMatchObject({ index: 0, localTime: 1.5 });
    expect(resolveSceneAtTime(scenes, 2)).toMatchObject({ index: 1, localTime: 0 });
    expect(resolveSceneAtTime(scenes, 4.25)).toMatchObject({ index: 1, localTime: 2.25 });
    expect(resolveSceneAtTime(scenes, 5)).toMatchObject({ index: 2, localTime: 0 });
    expect(resolveSceneAtTime(scenes, 6)).toMatchObject({ index: 2, localTime: 1 });
  });

  it('returns null before the first scene or with no scenes', () => {
    expect(resolveSceneAtTime([{ id: 'late', start: 1, duration: 1, file: 'late.html' }], 0.5)).toBeNull();
    expect(resolveSceneAtTime([], 1)).toBeNull();
  });

  it('normalizes scaffold metadata and scene paths', () => {
    const meta = normalizeMotionMeta({ name: 'Film', width: 1920, height: 1080, fps: 24, duration: 4, scenes: [{ id: 'one', start: 0, duration: 2, file: 'scenes/one.html' }] });
    expect(meta).toMatchObject({ version: 1, width: 1920, height: 1080, fps: 24, duration: 4 });
    expect(projectScenePath('scenes/one.html')).toBe('project/scenes/one.html');
    expect(projectScenePath('project/scenes/one.html')).toBe('project/scenes/one.html');
  });
});

describe('motion timecode', () => {
  it('formats minutes, seconds, and frames at supported frame rates', () => {
    expect(formatTimecode(0, 24)).toBe('00:00.00');
    expect(formatTimecode(1.5, 24)).toBe('00:01.12');
    expect(formatTimecode(61.25, 30)).toBe('01:01.07');
    expect(formatTimecode(2.5, 60)).toBe('00:02.30');
  });

  it('converts between time and frame numbers deterministically', () => {
    expect(timeToFrame(1.5, 24)).toBe(36);
    expect(frameToTime(36, 24)).toBe(1.5);
    expect(frameToTime(-1, 24)).toBe(0);
  });

  it('handles invalid timing input safely', () => {
    expect(formatTimecode(Number.NaN, 30)).toBe('00:00.00');
    expect(formatTimecode(1, 0)).toBe('00:00.00');
  });
});
