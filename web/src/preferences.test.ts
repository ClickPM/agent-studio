import { afterEach, describe, expect, it } from 'vitest';
import { applyDocumentTheme, readPreference, writePreference } from './preferences';

describe('preferences', () => {
  afterEach(() => {
    localStorage.clear();
    document.documentElement.className = '';
  });

  it('reads the legacy agent-studio key until a new value is written', () => {
    localStorage.setItem('agent-studio-theme', 'dark');
    expect(readPreference('theme')).toBe('dark');

    writePreference('theme', 'light');
    expect(localStorage.getItem('artifact-studio-theme')).toBe('light');
    expect(readPreference('theme')).toBe('light');
  });

  it('returns null when nothing is stored', () => {
    expect(readPreference('follow')).toBeNull();
  });

  it('toggles exactly one theme class on the root element', () => {
    applyDocumentTheme('dark');
    expect(document.documentElement.classList.contains('theme-dark')).toBe(true);
    expect(document.documentElement.classList.contains('theme-light')).toBe(false);
    applyDocumentTheme('light');
    expect(document.documentElement.classList.contains('theme-dark')).toBe(false);
    expect(document.documentElement.classList.contains('theme-light')).toBe(true);
    expect(document.documentElement.style.colorScheme).toBe('light');
  });
});
