// Browser-local workbench preferences. Keys were renamed with the product
// (agent-studio-* → artifact-studio-*); reads fall back to the legacy key so a
// saved theme or follow choice survives the rename.

const PREFIX = 'artifact-studio-';
const LEGACY_PREFIX = 'agent-studio-';

export type PreferenceName = 'theme' | 'follow';

export function preferenceKey(name: PreferenceName): string {
  return PREFIX + name;
}

export function readPreference(name: PreferenceName): string | null {
  try {
    return localStorage.getItem(PREFIX + name) ?? localStorage.getItem(LEGACY_PREFIX + name);
  } catch {
    // Storage can be unavailable in privacy modes.
    return null;
  }
}

export function writePreference(name: PreferenceName, value: string): void {
  try {
    localStorage.setItem(PREFIX + name, value);
  } catch {
    // The preference still applies for this session.
  }
}

/** Applies the theme classes and color-scheme to the document root. */
export function applyDocumentTheme(theme: 'light' | 'dark'): void {
  const root = document.documentElement;
  root.classList.toggle('theme-light', theme === 'light');
  root.classList.toggle('theme-dark', theme === 'dark');
  root.style.colorScheme = theme;
}
