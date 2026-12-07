import { useCallback, useEffect, useMemo, useState, type FormEvent } from 'react';
import { Check, Download, Link2, Palette, RefreshCw, Type } from 'lucide-react';
import { studioClient } from '../../api/client';
import type { EditorProps } from '../types';
import { evaluateContrast, parseColor, type ContrastResult } from '../../shell/contrast';
import { Badge, Button, Field, IconButton, Spinner, cx } from '../../shell/ui';

type JsonObject = Record<string, unknown>;

interface ContrastPair {
  name: string;
  theme: string;
  foreground: string;
  background: string;
  size?: 'normal' | 'large';
}

interface TokensDocument {
  name?: string;
  version?: number;
  themes: Record<string, JsonObject>;
  contrastPairs?: ContrastPair[];
  [key: string]: unknown;
}

function asObject(value: unknown): JsonObject {
  return value && typeof value === 'object' && !Array.isArray(value) ? value as JsonObject : {};
}

function readPath(value: unknown, path: string): unknown {
  let current = value;
  for (const segment of path.split('.')) {
    if (!current || typeof current !== 'object') return undefined;
    current = (current as JsonObject)[segment];
  }
  return current;
}

function resolveColor(theme: JsonObject, value: string): string {
  if (parseColor(value)) return value;
  const resolved = readPath(theme, value);
  return typeof resolved === 'string' ? resolved : '';
}

function ContrastBadge({ result, large }: { result: ContrastResult | null; large: boolean }) {
  if (!result) return <Badge>Invalid color</Badge>;
  const pass = large ? result.aaLarge : result.aa;
  const aaa = large ? result.aaaLarge : result.aaa;
  return (
    <div className="contrast-badges">
      <Badge tone={pass ? 'success' : 'danger'}>{pass ? <Check size={11} aria-hidden="true" /> : null} AA {pass ? 'pass' : 'fail'}</Badge>
      <Badge tone={aaa ? 'success' : 'warning'}>AAA {aaa ? 'pass' : 'fail'}</Badge>
      <code>{result.ratio.toFixed(2)}:1</code>
    </div>
  );
}

function ColorTokenField({ name, value, readOnly, onSave }: { name: string; value: string; readOnly?: boolean; onSave: (value: string) => void }) {
  const [draft, setDraft] = useState(value);
  useEffect(() => setDraft(value), [value]);
  const valid = Boolean(parseColor(draft));
  const commit = () => {
    if (readOnly) return;
    if (valid && draft.trim() !== value) onSave(draft.trim());
    else setDraft(value);
  };
  return (
    <label className="color-token">
      <span className="color-token-swatch" style={{ background: value }}>
        {!readOnly && parseColor(draft) ? <input type="color" value={/^#[0-9a-f]{6}$/i.test(draft) ? draft : '#000000'} onChange={(event) => setDraft(event.target.value)} onBlur={commit} aria-label={`${name} color picker`} /> : null}
      </span>
      <span className="color-token-copy">
        <strong>{name}</strong>
        <input value={draft} readOnly={readOnly} onChange={(event) => setDraft(event.target.value)} onBlur={commit} onKeyDown={(event) => { if (event.key === 'Enter') event.currentTarget.blur(); }} aria-label={`${name} hex value`} spellCheck={false} />
      </span>
    </label>
  );
}

export function DesignSystemEditor({ artifact, api, revision, readOnly = false }: EditorProps) {
  const [tokens, setTokens] = useState<TokensDocument>({ themes: {} });
  const [theme, setTheme] = useState<string>('light');
  const [css, setCss] = useState('');
  const [designMd, setDesignMd] = useState('');
  const [previewTab, setPreviewTab] = useState<'design-md' | 'tokens-css'>('design-md');
  const [loading, setLoading] = useState(true);
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [status, setStatus] = useState<string | null>(null);
  const [url, setUrl] = useState('');

  const load = useCallback(async () => {
    setLoading(true);
    setError(null);
    try {
      const [tokenSource, cssSource, mdSource] = await Promise.all([
        api.readFile('project/tokens.json'),
        api.readFile('project/tokens.css').catch(() => ''),
        api.readFile('project/DESIGN.md').catch(() => ''),
      ]);
      const parsed = JSON.parse(tokenSource) as TokensDocument;
      setTokens({ ...parsed, themes: asObject(parsed.themes) as Record<string, JsonObject> });
      if (!asObject(parsed.themes)[theme]) setTheme(asObject(parsed.themes).dark ? 'dark' : Object.keys(asObject(parsed.themes))[0] ?? 'light');
      setCss(cssSource);
      setDesignMd(mdSource);
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : String(cause));
    } finally {
      setLoading(false);
    }
  }, [api, theme]);

  useEffect(() => { void load(); }, [load, artifact.id, revision]);

  const activeTheme = asObject(tokens.themes[theme]);
  const colors = asObject(activeTheme.colors) as Record<string, string>;
  const typography = asObject(activeTheme.typography);
  const spacing = asObject(activeTheme.spacing);
  const radii = asObject(activeTheme.radii);
  const shadows = asObject(activeTheme.shadows);
  const pairs = useMemo(() => {
    const declared = tokens.contrastPairs?.length ? tokens.contrastPairs : [
      { name: 'body', theme, foreground: 'colors.foreground', background: 'colors.background', size: 'normal' as const },
      { name: 'primary', theme, foreground: '#ffffff', background: 'colors.primary', size: 'normal' as const },
    ];
    return declared.map((pair) => ({
      ...pair,
      resolvedForeground: resolveColor(asObject(tokens.themes[pair.theme]), pair.foreground),
      resolvedBackground: resolveColor(asObject(tokens.themes[pair.theme]), pair.background),
    }));
  }, [tokens, theme]);

  const persist = async (next: TokensDocument, message = 'Design System saved') => {
    setSaving(true);
    setError(null);
    try {
      await api.writeFile('project/tokens.json', `${JSON.stringify(next, null, 2)}\n`);
      await studioClient.generateDesignSystem(artifact.id);
      const [nextCss, nextMd] = await Promise.all([
        api.readFile('project/tokens.css').catch(() => ''),
        api.readFile('project/DESIGN.md').catch(() => ''),
      ]);
      setTokens(next);
      setCss(nextCss);
      setDesignMd(nextMd);
      setStatus(message);
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : String(cause));
    } finally {
      setSaving(false);
    }
  };

  const updateColor = (name: string, value: string) => {
    if (readOnly) return;
    const next: TokensDocument = {
      ...tokens,
      themes: {
        ...tokens.themes,
        [theme]: { ...activeTheme, colors: { ...colors, [name]: value } },
      },
    };
    void persist(next, `${name} updated and generated`);
  };

  const generate = async () => {
    setSaving(true);
    setError(null);
    try {
      await api.writeFile('project/tokens.json', `${JSON.stringify(tokens, null, 2)}\n`);
      await studioClient.generateDesignSystem(artifact.id);
      const [nextCss, nextMd] = await Promise.all([api.readFile('project/tokens.css'), api.readFile('project/DESIGN.md')]);
      setCss(nextCss);
      setDesignMd(nextMd);
      setStatus('tokens.css, manifest.json, and DESIGN.md generated.');
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : String(cause));
    } finally {
      setSaving(false);
    }
  };

  const extractTaste = async (event: FormEvent) => {
    event.preventDefault();
    if (!url.trim()) return;
    setSaving(true);
    setError(null);
    setStatus(null);
    try {
      const result = await studioClient.extractTaste(artifact.id, url.trim(), true);
      const next = { ...(result.tokens as TokensDocument), name: tokens.name ?? 'Extracted Design System' };
      await persist(next, 'Taste extracted and applied to tokens.');
      setUrl('');
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : String(cause));
    } finally {
      setSaving(false);
    }
  };

  const fontSize = Number.parseFloat(String(typography.fontSize ?? '16')) || 16;
  const scale = [0.75, 0.875, 1, 1.25, 1.5, 2, 3].map((multiplier) => Math.round(fontSize * multiplier * 100) / 100);
  const themeNames = Object.keys(tokens.themes);

  return (
    <div className="design-system-editor">
      <header className="ds-header">
        <div>
          <span className="inspector-eyebrow">Design System</span>
          <h1>{tokens.name ?? artifact.title}</h1>
          <p>Tokens are the source of truth. Generated CSS and guidance stay in sync.</p>
        </div>
        <div className="ds-header-actions">
          <div className="segmented-control" aria-label="Token theme">
            {themeNames.map((name) => <button key={name} type="button" className={cx(theme === name && 'is-active')} onClick={() => setTheme(name)}>{name}</button>)}
          </div>
          {!readOnly ? (
            <Button variant="secondary" onClick={() => void generate()} disabled={saving}>{saving ? <Spinner label="Generating" /> : <RefreshCw size={15} aria-hidden="true" />} Generate</Button>
          ) : null}
        </div>
      </header>

      {error ? <div className="inline-error" role="alert">{error}</div> : null}
      {status ? <div className="inline-success" role="status">{status}</div> : null}
      {loading ? <div className="editor-loading"><Spinner label="Loading design tokens" /></div> : null}

      <div className="ds-grid">
        <section className="ds-panel ds-colors">
          <header><div><Palette size={17} aria-hidden="true" /><h2>Color palette</h2></div><Badge>{theme}</Badge></header>
          <p className="panel-description">Edit a hex value and blur to save tokens and regenerate derived files.</p>
          <div className="color-token-grid">
            {Object.entries(colors).map(([name, value]) => <ColorTokenField key={name} name={name} value={String(value)} readOnly={readOnly} onSave={(next) => updateColor(name, next)} />)}
          </div>
        </section>

        <section className="ds-panel ds-contrast">
          <header><div><Check size={17} aria-hidden="true" /><h2>WCAG 2.1 contrast</h2></div></header>
          <p className="panel-description">Live ratios for declared foreground/background pairs.</p>
          <div className="contrast-list">
            {pairs.map((pair, index) => {
              const result = evaluateContrast(pair.resolvedForeground, pair.resolvedBackground);
              return (
                <article key={`${pair.name}-${pair.theme}-${index}`} className="contrast-row">
                  <div className="contrast-sample" style={{ color: pair.resolvedForeground, background: pair.resolvedBackground }}>Aa</div>
                  <div className="contrast-copy">
                    <div><strong>{pair.name}</strong><Badge>{pair.theme}</Badge>{pair.size === 'large' ? <Badge>large</Badge> : null}</div>
                    <code>{pair.resolvedForeground || '—'} on {pair.resolvedBackground || '—'}</code>
                    <ContrastBadge result={result} large={pair.size === 'large'} />
                  </div>
                </article>
              );
            })}
          </div>
        </section>

        <section className="ds-panel ds-typography">
          <header><div><Type size={17} aria-hidden="true" /><h2>Typography</h2></div></header>
          <div className="type-family" style={{ fontFamily: String(typography.fontFamily ?? 'system-ui, sans-serif') }}>{String(typography.fontFamily ?? 'system-ui, sans-serif')}</div>
          <div className="type-scale">
            {scale.map((size) => (
              <div key={size} className="type-scale-row">
                <code>{size}px</code>
                <span style={{ fontSize: `${size}px`, fontWeight: Number(typography.fontWeight ?? 400), lineHeight: Number(typography.lineHeight ?? 1.5) }}>Design with clarity</span>
              </div>
            ))}
          </div>
        </section>

        <section className="ds-panel ds-geometry">
          <header><div><h2>Spacing & geometry</h2></div></header>
          <div className="token-preview-group">
            <h3>Spacing</h3>
            <div className="spacing-list">
              {Object.entries(spacing).map(([name, value]) => (
                <div key={name} className="spacing-row"><code>{name}</code><span className="spacing-bar" style={{ width: String(value) }} /><code>{String(value)}</code></div>
              ))}
            </div>
          </div>
          <div className="token-preview-group">
            <h3>Radii</h3>
            <div className="radii-list">
              {Object.entries(radii).map(([name, value]) => <div key={name}><span style={{ borderRadius: String(value) }} /><code>{name} · {String(value)}</code></div>)}
            </div>
          </div>
          <div className="token-preview-group">
            <h3>Shadows</h3>
            <div className="shadow-list">
              {Object.entries(shadows).map(([name, value]) => <div key={name}><span style={{ boxShadow: String(value) }} /><code>{name}</code></div>)}
            </div>
          </div>
        </section>

        <section className="ds-panel ds-preview">
          <header>
            <div className="segmented-control">
              <button type="button" className={cx(previewTab === 'design-md' && 'is-active')} onClick={() => setPreviewTab('design-md')}>DESIGN.md</button>
              <button type="button" className={cx(previewTab === 'tokens-css' && 'is-active')} onClick={() => setPreviewTab('tokens-css')}>tokens.css</button>
            </div>
            {!readOnly ? (
              <IconButton label="Download generated CSS" onClick={() => {
                const blob = new Blob([css], { type: 'text/css' });
                const href = URL.createObjectURL(blob);
                const anchor = document.createElement('a');
                anchor.href = href;
                anchor.download = 'tokens.css';
                anchor.click();
                URL.revokeObjectURL(href);
              }} disabled={!css}><Download size={15} aria-hidden="true" /></IconButton>
            ) : null}
          </header>
          <pre className="generated-preview">{previewTab === 'design-md' ? designMd || 'Generate the Design System to create DESIGN.md.' : css || 'Generate the Design System to create tokens.css.'}</pre>
        </section>

        {!readOnly ? (
          <section className="ds-panel ds-taste">
            <header><div><Link2 size={17} aria-hidden="true" /><h2>Extract taste</h2></div></header>
            <p className="panel-description">Measure a public page's palette, typography, spacing, radii, and shadows, then normalize them into tokens.</p>
            <form onSubmit={(event) => void extractTaste(event)} className="taste-form">
              <Field label="URL"><input type="url" value={url} onChange={(event) => setUrl(event.target.value)} placeholder="https://example.com" required /></Field>
              <Button variant="primary" type="submit" disabled={saving || !url.trim()}>{saving ? <Spinner label="Extracting taste" /> : <Link2 size={15} aria-hidden="true" />} Extract & apply</Button>
            </form>
          </section>
        ) : null}
      </div>
    </div>
  );
}
