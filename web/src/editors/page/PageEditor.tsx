import { useCallback, useEffect, useState } from 'react';
import { Code2, Maximize, Monitor, RotateCcw, Save, ShieldCheck, Smartphone, Tablet } from 'lucide-react';
import { ARTIFACT_IFRAME_SANDBOX, type EditorProps } from '../types';
import { Badge, Button, Field, IconButton, Spinner, cx } from '../../shell/ui';

const CAPABILITIES = [
  'dom', 'javascript', 'local-storage', 'network', 'clipboard', 'downloads',
  'camera', 'microphone', 'geolocation', 'canvas', 'charts', 'datasets',
  'rich-text', 'formulas', 'animation', 'timeline',
];

const CAPABILITY_DESCRIPTIONS: Record<string, string> = {
  dom: '读取并修改页面 DOM。',
  javascript: '在沙箱内执行脚本。',
  'local-storage': '使用 localStorage 与 sessionStorage。',
  network: '请求远程资源与 API。',
  clipboard: '读写剪贴板。',
  downloads: '生成可下载的文件。',
  camera: '请求摄像头权限。',
  microphone: '请求麦克风权限。',
  geolocation: '请求用户位置。',
  canvas: '使用 Canvas API 绘制。',
  charts: '渲染数据可视化。',
  datasets: '加载结构化数据集。',
  'rich-text': '使用富文本编辑区域。',
  formulas: '计算表格公式。',
  animation: '运行确定性动画。',
  timeline: '使用时间轴与播放控制。',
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

export function PageEditor({ artifact, revision, api, readOnly = false }: EditorProps) {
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
      const [html, manifestSource] = await Promise.all([
        api.readFile('index.html'),
        api.readFile('.artifact.json').catch(() => '{"capabilities":[]}'),
      ]);
      const parsed = JSON.parse(manifestSource) as ArtifactManifest;
      const capabilities = Array.isArray(parsed.capabilities)
        ? parsed.capabilities.filter((value): value is string => typeof value === 'string')
        : parsed.capabilities && typeof parsed.capabilities === 'object'
          ? Object.entries(parsed.capabilities).filter(([, enabled]) => enabled).map(([name]) => name)
          : [];
      setSource(html);
      setSavedSource(html);
      setManifest({ ...parsed, capabilities });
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
      setStatus('网页已保存，预览已刷新。');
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
      setStatus('能力声明已保存。');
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

  const previewUrl = api.fileUrl('index.html');
  const allow = [
    ...(manifest.capabilities.includes('clipboard') ? ['clipboard-read', 'clipboard-write'] : []),
    ...(manifest.capabilities.includes('camera') ? ['camera'] : []),
    ...(manifest.capabilities.includes('microphone') ? ['microphone'] : []),
    ...(manifest.capabilities.includes('geolocation') ? ['geolocation'] : []),
  ].join('; ');

  return (
    <div className="page-editor">
      <header className="page-toolbar">
        <div className="viewport-presets" aria-label="预览尺寸">
          <IconButton label="桌面 1280px" aria-pressed={preset === 'desktop'} className={cx(preset === 'desktop' && 'is-active')} onClick={() => setPreset('desktop')}><Monitor size={16} aria-hidden="true" /></IconButton>
          <IconButton label="平板 768px" aria-pressed={preset === 'tablet'} className={cx(preset === 'tablet' && 'is-active')} onClick={() => setPreset('tablet')}><Tablet size={16} aria-hidden="true" /></IconButton>
          <IconButton label="移动 390px" aria-pressed={preset === 'mobile'} className={cx(preset === 'mobile' && 'is-active')} onClick={() => setPreset('mobile')}><Smartphone size={16} aria-hidden="true" /></IconButton>
          <IconButton label="全宽" aria-pressed={preset === 'full'} className={cx(preset === 'full' && 'is-active')} onClick={() => setPreset('full')}><Maximize size={16} aria-hidden="true" /></IconButton>
          <span>{preset === 'full' ? '自适应' : `${WIDTHS[preset]}px`}</span>
        </div>
        <div className="page-toolbar-actions">
          <IconButton label="重新加载预览" onClick={() => setReloadKey((key) => key + 1)}><RotateCcw size={16} aria-hidden="true" /></IconButton>
          <Button variant="primary" size="sm" onClick={() => void saveSource()} disabled={readOnly || saving || source === savedSource}>{saving ? <Spinner label="正在保存网页" /> : <Save size={14} aria-hidden="true" />} 保存</Button>
        </div>
      </header>
      {error ? <div className="inline-error page-error" role="alert">{error}</div> : null}
      {status ? <div className="inline-success page-status" role="status">{status}</div> : null}
      <div className="page-body">
        <main className="page-preview-region">
          {loading ? <div className="editor-loading"><Spinner label="正在加载网页" /></div> : null}
          <div className={cx('page-device', preset === 'full' && 'is-full')} style={preset === 'full' ? undefined : { width: WIDTHS[preset] }}>
            {previewUrl ? (
              <iframe data-testid="canvas-frame" key={`${reloadKey}-${preset}`} title="网页预览" src={previewUrl} sandbox={ARTIFACT_IFRAME_SANDBOX} allow={allow || undefined} />
            ) : null}
          </div>
        </main>

        <aside className="page-source-panel">
          <header><div><Code2 size={16} aria-hidden="true" /><h2>index.html</h2></div><Badge>HTML</Badge></header>
          <textarea value={source} readOnly={readOnly} onChange={(event) => setSource(event.target.value)} spellCheck={false} aria-label="网页 HTML 源码" />
          <footer><span>{source.split('\n').length} 行</span><Button variant="ghost" size="sm" onClick={() => void saveSource()} disabled={readOnly || saving || source === savedSource}><Save size={13} aria-hidden="true" /> 保存</Button></footer>
        </aside>

        <aside className="page-manifest-panel">
          <header><div><ShieldCheck size={16} aria-hidden="true" /><h2>能力声明</h2></div><Badge tone="accent">{manifest.capabilities.length}</Badge></header>
          <p>在 <code>.artifact.json</code> 中显式声明的权限，保存后生效。</p>
          <div className="capability-list">
            {CAPABILITIES.map((capability) => (
              <label key={capability} className={cx('capability-row', manifest.capabilities.includes(capability) && 'is-active')}>
                <input type="checkbox" checked={manifest.capabilities.includes(capability)} onChange={() => toggleCapability(capability)} />
                <span><strong>{capability}</strong><small>{CAPABILITY_DESCRIPTIONS[capability]}</small></span>
              </label>
            ))}
          </div>
          <Field label="Manifest JSON">
            <textarea className="code-input" value={JSON.stringify(manifest, null, 2)} readOnly rows={8} aria-label="产物 Manifest JSON" />
          </Field>
          <Button variant="secondary" size="sm" onClick={() => void saveManifest()} disabled={readOnly || saving}><Save size={14} aria-hidden="true" /> 保存能力声明</Button>
        </aside>
      </div>
    </div>
  );
}
