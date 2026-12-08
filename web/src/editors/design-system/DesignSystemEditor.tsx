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

const THEME_LABELS: Record<string, string> = { light: '浅色令牌', dark: '深色令牌' };
const themeLabel = (name: string) => THEME_LABELS[name] ?? name;

function ContrastBadge({ result, large }: { result: ContrastResult | null; large: boolean }) {
  if (!result) return <Badge>颜色无效</Badge>;
  const pass = large ? result.aaLarge : result.aa;
  const aaa = large ? result.aaaLarge : result.aaa;
  return (
    <div className="contrast-badges">
      <Badge tone={pass ? 'success' : 'danger'}>{pass ? <Check size={11} aria-hidden="true" /> : null} AA {pass ? '通过' : '未通过'}</Badge>
      <Badge tone={aaa ? 'success' : 'warning'}>AAA {aaa ? '通过' : '未通过'}</Badge>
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
        {!readOnly && parseColor(draft) ? <input type="color" value={/^#[0-9a-f]{6}$/i.test(draft) ? draft : '#000000'} onChange={(event) => setDraft(event.target.value)} onBlur={commit} aria-label={`${name} 取色器`} /> : null}
      </span>
      <span className="color-token-copy">
        <strong>{name}</strong>
        <input value={draft} readOnly={readOnly} onChange={(event) => setDraft(event.target.value)} onBlur={commit} onKeyDown={(event) => { if (event.key === 'Enter') event.currentTarget.blur(); }} aria-label={`${name} 十六进制值`} spellCheck={false} />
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
      setStatus('已生成 tokens.css、manifest.json 与 DESIGN.md。');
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
          <span className="inspector-eyebrow">设计系统</span>
          <h1>{tokens.name ?? artifact.title}</h1>
          <p>令牌是唯一的事实来源，生成的 CSS 与设计指南会保持同步。</p>
        </div>
        <div className="ds-header-actions">
          <div className="segmented-control" aria-label="令牌主题">
            {themeNames.map((name) => <button key={name} type="button" className={cx(theme === name && 'is-active')} onClick={() => setTheme(name)}>{themeLabel(name)}</button>)}
          </div>
          {!readOnly ? (
            <Button variant="secondary" onClick={() => void generate()} disabled={saving}>{saving ? <Spinner label="正在生成" /> : <RefreshCw size={15} aria-hidden="true" />} 生成</Button>
          ) : null}
        </div>
      </header>

      {error ? <div className="inline-error" role="alert">{error}</div> : null}
      {status ? <div className="inline-success" role="status">{status}</div> : null}
      {loading ? <div className="editor-loading"><Spinner label="正在加载设计令牌" /></div> : null}

      <div className="ds-grid">
        <section className="ds-panel ds-colors">
          <header><div><Palette size={17} aria-hidden="true" /><h2>颜色</h2></div><Badge>{themeLabel(theme)}</Badge></header>
          <p className="panel-description">修改十六进制值后移开焦点，即保存令牌并重新生成衍生文件。</p>
          <div className="color-token-grid">
            {Object.entries(colors).map(([name, value]) => <ColorTokenField key={name} name={name} value={String(value)} readOnly={readOnly} onSave={(next) => updateColor(name, next)} />)}
          </div>
        </section>

        <section className="ds-panel ds-contrast">
          <header><div><Check size={17} aria-hidden="true" /><h2>WCAG 2.1 对比度</h2></div></header>
          <p className="panel-description">已声明的前景 / 背景颜色对的实时对比度。</p>
          <div className="contrast-list">
            {pairs.map((pair, index) => {
              const result = evaluateContrast(pair.resolvedForeground, pair.resolvedBackground);
              return (
                <article key={`${pair.name}-${pair.theme}-${index}`} className="contrast-row">
                  <div className="contrast-sample" style={{ color: pair.resolvedForeground, background: pair.resolvedBackground }}>Aa</div>
                  <div className="contrast-copy">
                    <div><strong>{pair.name}</strong><Badge>{themeLabel(pair.theme)}</Badge>{pair.size === 'large' ? <Badge>大号文字</Badge> : null}</div>
                    <code>{pair.resolvedForeground || '—'} / {pair.resolvedBackground || '—'}</code>
                    <ContrastBadge result={result} large={pair.size === 'large'} />
                  </div>
                </article>
              );
            })}
          </div>
        </section>

        <section className="ds-panel ds-typography">
          <header><div><Type size={17} aria-hidden="true" /><h2>字体</h2></div></header>
          <div className="type-family" style={{ fontFamily: String(typography.fontFamily ?? 'system-ui, sans-serif') }}>{String(typography.fontFamily ?? 'system-ui, sans-serif')}</div>
          <div className="type-scale">
            {scale.map((size) => (
              <div key={size} className="type-scale-row">
                <code>{size}px</code>
                <span style={{ fontSize: `${size}px`, fontWeight: Number(typography.fontWeight ?? 400), lineHeight: Number(typography.lineHeight ?? 1.5) }}>清晰的设计 Design with clarity</span>
              </div>
            ))}
          </div>
        </section>

        <section className="ds-panel ds-geometry">
          <header><div><h2>间距与圆角</h2></div></header>
          <div className="token-preview-group">
            <h3>间距</h3>
            <div className="spacing-list">
              {Object.entries(spacing).map(([name, value]) => (
                <div key={name} className="spacing-row"><code>{name}</code><span className="spacing-bar" style={{ width: String(value) }} /><code>{String(value)}</code></div>
              ))}
            </div>
          </div>
          <div className="token-preview-group">
            <h3>圆角</h3>
            <div className="radii-list">
              {Object.entries(radii).map(([name, value]) => <div key={name}><span style={{ borderRadius: String(value) }} /><code>{name} · {String(value)}</code></div>)}
            </div>
          </div>
          <div className="token-preview-group">
            <h3>阴影</h3>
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
              <IconButton label="下载 CSS" onClick={() => {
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
          <pre className="generated-preview">{previewTab === 'design-md' ? designMd || '生成设计系统后会创建 DESIGN.md。' : css || '生成设计系统后会创建 tokens.css。'}</pre>
        </section>

        {!readOnly ? (
          <section className="ds-panel ds-taste">
            <header><div><Link2 size={17} aria-hidden="true" /><h2>从 URL 提取风格</h2></div></header>
            <p className="panel-description">测量公开网页的配色、字体、间距、圆角与阴影，并整理成令牌。</p>
            <form onSubmit={(event) => void extractTaste(event)} className="taste-form">
              <Field label="URL"><input type="url" value={url} onChange={(event) => setUrl(event.target.value)} placeholder="https://example.com" required /></Field>
              <Button variant="primary" type="submit" disabled={saving || !url.trim()}>{saving ? <Spinner label="正在提取风格" /> : <Link2 size={15} aria-hidden="true" />} 提取并应用</Button>
            </form>
          </section>
        ) : null}
      </div>
    </div>
  );
}
