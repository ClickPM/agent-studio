import { useCallback, useEffect, useState } from 'react';
import { Code2, Maximize, Monitor, RotateCcw, Save, ShieldCheck, Smartphone, Tablet } from 'lucide-react';
import type { EditorProps } from '../types';
import { Badge, Button, Field, IconButton, Spinner, cx } from '../../shell/ui';

const CAPABILITIES = [
  'dom', 'javascript', 'local-storage', 'network', 'clipboard', 'downloads',
  'camera', 'microphone', 'geolocation', 'canvas', 'charts', 'datasets',
  'rich-text', 'formulas', 'animation', 'timeline',
];

const CAPABILITY_DESCRIPTIONS: Record<string, string> = {
  dom: 'Read and modify the page DOM.',
  javascript: 'Execute scripts inside the sandbox.',
  'local-storage': 'Use localStorage and sessionStorage.',
  network: 'Fetch remote resources and APIs.',
  clipboard: 'Read from or write to the clipboard.',
  downloads: 'Create downloadable files.',
  camera: 'Request camera access.',
  microphone: 'Request microphone access.',
  geolocation: 'Request the user’s location.',
  canvas: 'Draw with the Canvas API.',
  charts: 'Render data visualizations.',
  datasets: 'Load structured datasets.',
  'rich-text': 'Use rich-text editing surfaces.',
  formulas: 'Evaluate spreadsheet formulas.',
  animation: 'Run deterministic animations.',
  timeline: 'Use timeline and playback controls.',
};

interface ArtifactManifest {
  version?: number;
  name?: string;
  type?: string;
  capabilities: string[];
  [key: string]: unknown;
}

type ViewportPreset = 'desktop' | 'tablet' | 'mobile' | 'full';

const WIDTHS: Record<Exclude<ViewportPreset, 'full'>, number> = { desktop: 1280, tablet: 768, mobile: 390 };

export function PageEditor({ artifact, revision, api }: EditorProps) {
  const [source, setSource] = useState('');
  const [savedSource, setSavedSource] = useState('');
  const [manifest, setManifest] = useState<ArtifactManifest>({ capabilities: [] });
  const [preset, setPreset] = useState<ViewportPreset>('desktop');
  const [reloadKey, setReloadKey] = useState(0);
  const [loading, setLoading] = useState(true);
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [status, setStatus] = useState<string | null>(null);

  const load = useCallback(async () => {
    setLoading(true);
    setError(null);
    try {
      const [html, manifestSource] = await Promise.all([api.readFile('index.html'), api.readFile('.artifact.json')]);
      const parsed = JSON.parse(manifestSource) as ArtifactManifest;
      const capabilities = Array.isArray(parsed.capabilities)
        ? parsed.capabilities.filter((value): value is string => typeof value === 'string')
        : parsed.capabilities && typeof parsed.capabilities === 'object'
          ? Object.entries(parsed.capabilities).filter(([, enabled]) => enabled).map(([name]) => name)
          : [];
      setSource(html);
      setSavedSource(html);
      setManifest({ ...parsed, capabilities });
      setReloadKey((key) => key + 1);
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : String(cause));
    } finally {
      setLoading(false);
    }
  }, [api]);

  useEffect(() => { void load(); }, [load, artifact.id, revision]);

  const saveSource = async () => {
    setSaving(true);
    setError(null);
    try {
      await api.writeFile('index.html', source);
      setSavedSource(source);
      setReloadKey((key) => key + 1);
      setStatus('Page saved and preview reloaded.');
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : String(cause));
    } finally {
      setSaving(false);
    }
  };

  const saveManifest = async () => {
    setSaving(true);
    setError(null);
    try {
      await api.writeFile('.artifact.json', `${JSON.stringify(manifest, null, 2)}\n`);
      setReloadKey((key) => key + 1);
      setStatus('Capability manifest saved.');
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : String(cause));
    } finally {
      setSaving(false);
    }
  };

  const toggleCapability = (capability: string) => {
    setManifest((current) => ({
      ...current,
      capabilities: current.capabilities.includes(capability)
        ? current.capabilities.filter((item) => item !== capability)
        : [...current.capabilities, capability],
    }));
  };

  const sandbox = [
    'allow-same-origin',
    ...(manifest.capabilities.includes('javascript') ? ['allow-scripts'] : []),
    'allow-forms',
    'allow-modals',
    ...(manifest.capabilities.includes('downloads') ? ['allow-downloads'] : []),
  ].join(' ');
  const allow = [
    ...(manifest.capabilities.includes('clipboard') ? ['clipboard-read', 'clipboard-write'] : []),
    ...(manifest.capabilities.includes('camera') ? ['camera'] : []),
    ...(manifest.capabilities.includes('microphone') ? ['microphone'] : []),
    ...(manifest.capabilities.includes('geolocation') ? ['geolocation'] : []),
  ].join('; ');

  return (
    <div className="page-editor">
      <header className="page-toolbar">
        <div className="viewport-presets" aria-label="Preview viewport">
          <IconButton label="Desktop 1280px" aria-pressed={preset === 'desktop'} className={cx(preset === 'desktop' && 'is-active')} onClick={() => setPreset('desktop')}><Monitor size={16} aria-hidden="true" /></IconButton>
          <IconButton label="Tablet 768px" aria-pressed={preset === 'tablet'} className={cx(preset === 'tablet' && 'is-active')} onClick={() => setPreset('tablet')}><Tablet size={16} aria-hidden="true" /></IconButton>
          <IconButton label="Mobile 390px" aria-pressed={preset === 'mobile'} className={cx(preset === 'mobile' && 'is-active')} onClick={() => setPreset('mobile')}><Smartphone size={16} aria-hidden="true" /></IconButton>
          <IconButton label="Full width" aria-pressed={preset === 'full'} className={cx(preset === 'full' && 'is-active')} onClick={() => setPreset('full')}><Maximize size={16} aria-hidden="true" /></IconButton>
          <span>{preset === 'full' ? 'Fluid' : `${WIDTHS[preset]}px`}</span>
        </div>
        <div className="page-toolbar-actions">
          <IconButton label="Reload preview" onClick={() => setReloadKey((key) => key + 1)}><RotateCcw size={16} aria-hidden="true" /></IconButton>
          <Button variant="primary" size="sm" onClick={() => void saveSource()} disabled={saving || source === savedSource}>{saving ? <Spinner label="Saving page" /> : <Save size={14} aria-hidden="true" />} Save</Button>
        </div>
      </header>
      {error ? <div className="inline-error page-error" role="alert">{error}</div> : null}
      {status ? <div className="inline-success page-status" role="status">{status}</div> : null}
      <div className="page-body">
        <main className="page-preview-region">
          {loading ? <div className="editor-loading"><Spinner label="Loading page" /></div> : null}
          <div className={cx('page-device', preset === 'full' && 'is-full')} style={preset === 'full' ? undefined : { width: WIDTHS[preset] }}>
            <iframe key={`${reloadKey}-${preset}`} title="Page preview" src={`${api.fileUrl('index.html')}?v=${revision}-${reloadKey}`} sandbox={sandbox} allow={allow || undefined} />
          </div>
        </main>

        <aside className="page-source-panel">
          <header><div><Code2 size={16} aria-hidden="true" /><h2>index.html</h2></div><Badge>HTML</Badge></header>
          <textarea value={source} onChange={(event) => setSource(event.target.value)} spellCheck={false} aria-label="Page HTML source" />
          <footer><span>{source.split('\n').length} lines</span><Button variant="ghost" size="sm" onClick={() => void saveSource()} disabled={saving || source === savedSource}><Save size={13} aria-hidden="true" /> Save</Button></footer>
        </aside>

        <aside className="page-manifest-panel">
          <header><div><ShieldCheck size={16} aria-hidden="true" /><h2>Capabilities</h2></div><Badge tone="accent">{manifest.capabilities.length}</Badge></header>
          <p>Explicit permissions declared in <code>.artifact.json</code>. Changes take effect after saving.</p>
          <div className="capability-list">
            {CAPABILITIES.map((capability) => (
              <label key={capability} className={cx('capability-row', manifest.capabilities.includes(capability) && 'is-active')}>
                <input type="checkbox" checked={manifest.capabilities.includes(capability)} onChange={() => toggleCapability(capability)} />
                <span><strong>{capability}</strong><small>{CAPABILITY_DESCRIPTIONS[capability]}</small></span>
              </label>
            ))}
          </div>
          <Field label="Manifest JSON">
            <textarea className="code-input" value={JSON.stringify(manifest, null, 2)} readOnly rows={8} aria-label="Artifact manifest JSON" />
          </Field>
          <Button variant="secondary" size="sm" onClick={() => void saveManifest()} disabled={saving}><Save size={14} aria-hidden="true" /> Save capabilities</Button>
        </aside>
      </div>
    </div>
  );
}
