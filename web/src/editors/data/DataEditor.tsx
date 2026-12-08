import { useCallback, useEffect, useMemo, useRef, useState, type ReactNode } from 'react';
import * as echarts from 'echarts';
import {
  BarChart3,
  CheckCircle2,
  Database,
  Download,
  FileJson,
  Filter,
  Plus,
  RefreshCw,
  Table2,
  Upload,
  X,
} from 'lucide-react';
import { ARTIFACT_IFRAME_SANDBOX, type EditorProps } from '../types';
import {
  computeDatasetKPIs,
  datasetFileName,
  datasetFromCSV,
  datasetFromJSON,
  normalizeDataset,
  toNumeric,
  type DashboardMeta,
  type DatasetKPIs,
  type DatasetRecord,
} from './utils';

const buttonClass = 'inline-flex items-center gap-1.5 whitespace-nowrap rounded-md border border-[var(--as-line)] bg-[var(--as-surface-2)] px-2.5 py-1.5 text-xs font-medium text-[var(--as-ink)] hover:bg-[var(--as-line)] focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-[var(--as-accent)]';
const iconButtonClass = 'inline-flex h-8 w-8 items-center justify-center rounded-md border border-[var(--as-line)] bg-[var(--as-surface-2)] text-[var(--as-ink)] hover:bg-[var(--as-line)] focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-[var(--as-accent)]';
const inputClass = 'w-full rounded-md border border-[var(--as-line)] bg-[var(--as-bg)] px-2.5 py-1.5 text-sm text-[var(--as-ink)] outline-none focus:border-[var(--as-accent)]';

type WorkspaceTab = 'explore' | 'dashboard';
type ChartType = 'bar' | 'line' | 'pie' | 'scatter';
type SaveState = 'saved' | 'saving' | 'error';

function normalizeMeta(input: unknown): DashboardMeta {
  const raw = typeof input === 'object' && input !== null && !Array.isArray(input) ? input as Record<string, unknown> : {};
  return {
    ...raw,
    version: typeof raw.version === 'number' ? raw.version : 1,
    name: typeof raw.name === 'string' ? raw.name : 'Dashboard',
    datasets: Array.isArray(raw.datasets) ? raw.datasets.filter((name): name is string => typeof name === 'string') : [],
    refresh: typeof raw.refresh === 'string' ? raw.refresh : 'manual',
  };
}

function displayValue(value: unknown): string {
  if (value === null || value === undefined) return '';
  if (typeof value === 'object') return JSON.stringify(value);
  return String(value);
}

function formatMetric(value: number): string {
  return new Intl.NumberFormat(undefined, { maximumFractionDigits: 2 }).format(value);
}

export function DataEditor({ artifact, revision, theme, api, onOpenExport, onRunCheck }: EditorProps) {
  const [meta, setMeta] = useState<DashboardMeta | null>(null);
  const [datasets, setDatasets] = useState<Record<string, DatasetRecord>>({});
  const [activeName, setActiveName] = useState('');
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState('');
  const [saveState, setSaveState] = useState<SaveState>('saved');
  const [workspaceTab, setWorkspaceTab] = useState<WorkspaceTab>('explore');
  const [filter, setFilter] = useState('');
  const [showCreate, setShowCreate] = useState(false);
  const [showSources, setShowSources] = useState(false);
  const [newName, setNewName] = useState('dataset');
  const [newProvenance, setNewProvenance] = useState('');
  const [newContent, setNewContent] = useState('');
  const [provenanceDraft, setProvenanceDraft] = useState('');
  const [chartType, setChartType] = useState<ChartType>('bar');
  const [xColumn, setXColumn] = useState('');
  const [yColumn, setYColumn] = useState('');
  const chartContainer = useRef<HTMLDivElement>(null);
  const chartInstance = useRef<echarts.ECharts | null>(null);
  const loadedNames = useRef<string[]>([]);
  const loadedRevision = useRef(revision);

  const load = useCallback(async () => {
    setLoading(true);
    setError('');
    try {
      const dashboardMeta = normalizeMeta(await api.getData('db/dash/meta.json'));
      let names = dashboardMeta.datasets;
      if (names.length === 0) {
        try {
          const files = await api.listData('db/dash/datasets');
          names = files.filter((file) => !file.isDir && file.path.endsWith('.json')).map((file) => file.path.split('/').pop()!.replace(/\.json$/i, ''));
        } catch {
          names = [];
        }
      }
      const entries = await Promise.all(names.map(async (name) => {
        const dataset = normalizeDataset(await api.getData(`db/dash/datasets/${datasetFileName(name)}`), name);
        return [dataset.name || name, dataset] as const;
      }));
      const nextDatasets = Object.fromEntries(entries);
      loadedNames.current = Object.keys(nextDatasets);
      setMeta(dashboardMeta);
      setDatasets(nextDatasets);
      setActiveName((current) => current && nextDatasets[current] ? current : entries[0]?.[0] ?? '');
      setFilter('');
    } catch (loadError) {
      setError(loadError instanceof Error ? loadError.message : '无法加载看板数据。');
    } finally {
      setLoading(false);
    }
  }, [api]);

  useEffect(() => { void load(); }, [load]);

  useEffect(() => {
    if (revision === loadedRevision.current || saveState === 'saving') return;
    loadedRevision.current = revision;
    void load();
  }, [load, revision, saveState]);

  const activeDataset = activeName ? datasets[activeName] : undefined;
  const kpis = useMemo<DatasetKPIs | null>(() => activeDataset ? computeDatasetKPIs(activeDataset) : null, [activeDataset]);

  useEffect(() => {
    if (!activeDataset) return;
    setProvenanceDraft(activeDataset.provenance);
    setXColumn((current) => activeDataset.columns.includes(current) ? current : activeDataset.columns[0] ?? '');
    setYColumn((current) => activeDataset.columns.includes(current) ? current : kpis?.numericColumns[0]?.column ?? activeDataset.columns[1] ?? activeDataset.columns[0] ?? '');
  }, [activeDataset, kpis]);

  const filteredRows = useMemo(() => {
    if (!activeDataset) return [];
    const query = filter.trim().toLowerCase();
    if (!query) return activeDataset.rows;
    return activeDataset.rows.filter((row) => activeDataset.columns.some((column) => displayValue(row[column]).toLowerCase().includes(query)));
  }, [activeDataset, filter]);

  useEffect(() => {
    if (workspaceTab !== 'explore' || !chartContainer.current) return;
    const instance = echarts.init(chartContainer.current);
    chartInstance.current = instance;
    const observer = new ResizeObserver(() => instance.resize());
    observer.observe(chartContainer.current);
    return () => {
      observer.disconnect();
      instance.dispose();
      chartInstance.current = null;
    };
  }, [workspaceTab, activeName]);

  useEffect(() => {
    if (!chartInstance.current || !activeDataset || !xColumn || !yColumn) return;
    const ink = theme === 'dark' ? '#eef1f7' : '#151922';
    const muted = theme === 'dark' ? '#8a93a3' : '#626a7a';
    const gridColor = theme === 'dark' ? '#262a33' : '#e3e5ea';
    const labels = activeDataset.rows.map((row, index) => displayValue(row[xColumn]) || `第 ${index + 1} 行`);
    const values = activeDataset.rows.map((row) => toNumeric(row[yColumn]));
    const maxValue = values.reduce<number>((maximum, value) => Math.max(maximum, value ?? 0), 0);
    const base = {
      animation: false,
      color: theme === 'dark' ? ['#5b8cff', '#34c77b', '#e5a93c', '#ef5d5d', '#4fb3d9'] : ['#3563e9', '#1d8150', '#b7791f', '#c03535', '#1f6a8a'],
      textStyle: { color: ink, fontFamily: 'Inter, ui-sans-serif, system-ui, sans-serif' },
      tooltip: { trigger: (chartType === 'pie' ? 'item' : 'axis') as 'item' | 'axis', backgroundColor: theme === 'dark' ? '#171a21' : '#ffffff', textStyle: { color: ink }, borderColor: gridColor },
      grid: { left: 48, right: 20, top: 28, bottom: 54, containLabel: true },
    };
    let option: echarts.EChartsOption;
    if (chartType === 'pie') {
      option = {
        ...base,
        legend: { bottom: 0, textStyle: { color: muted } },
        series: [{ type: 'pie', radius: ['38%', '68%'], center: ['50%', '46%'], data: activeDataset.rows.map((_, index) => ({ name: labels[index], value: values[index] ?? 0 })), label: { color: muted } }],
      };
    } else if (chartType === 'scatter') {
      option = {
        ...base,
        xAxis: { type: 'value', name: xColumn, nameTextStyle: { color: muted }, axisLabel: { color: muted }, splitLine: { lineStyle: { color: gridColor } } },
        yAxis: { type: 'value', name: yColumn, nameTextStyle: { color: muted }, axisLabel: { color: muted }, splitLine: { lineStyle: { color: gridColor } } },
        series: [{ type: 'scatter', symbolSize: 8, data: activeDataset.rows.map((row, index) => [toNumeric(row[xColumn]) ?? index, toNumeric(row[yColumn]) ?? 0]) }],
      };
    } else {
      option = {
        ...base,
        legend: values.some((value) => value === null) ? { top: 0, textStyle: { color: muted }, data: [yColumn, '缺失值'] } : undefined,
        xAxis: { type: 'category', data: labels, axisLabel: { color: muted, rotate: labels.length > 12 ? 35 : 0 }, axisLine: { lineStyle: { color: muted } } },
        yAxis: { type: 'value', axisLabel: { color: muted }, splitLine: { lineStyle: { color: gridColor } } },
        series: [
          { name: yColumn, type: chartType, data: values.map((value) => value ?? 0), ...(chartType === 'line' ? { smooth: true, symbolSize: 5 } : {}) },
          ...(values.some((value) => value === null) ? [{ name: '缺失值', type: chartType, data: values.map((value) => value === null ? maxValue : null), itemStyle: { color: '#ef4444' } }] : []),
        ],
      };
    }
    chartInstance.current.setOption(option, true);
  }, [activeDataset, chartType, theme, xColumn, yColumn]);

  const createDataset = async () => {
    if (!newContent.trim() || !newName.trim()) return;
    setError('');
    setSaveState('saving');
    try {
      const content = newContent.trim();
      const dataset = content.startsWith('[') || content.startsWith('{')
        ? datasetFromJSON(content, newName.trim(), newProvenance.trim())
        : datasetFromCSV(content, newName.trim(), newProvenance.trim());
      const safeName = dataset.name || newName.trim();
      await api.setData(`db/dash/datasets/${datasetFileName(safeName)}`, dataset);
      const currentMeta = meta ?? normalizeMeta({});
      const nextMeta = { ...currentMeta, datasets: [...new Set([...currentMeta.datasets, safeName])] };
      await api.setData('db/dash/meta.json', nextMeta);
      setMeta(nextMeta);
      setDatasets((current) => ({ ...current, [safeName]: dataset }));
      setActiveName(safeName);
      setShowCreate(false);
      setNewContent('');
      setNewName('dataset');
      setNewProvenance('');
      setSaveState('saved');
    } catch (createError) {
      setSaveState('error');
      setError(createError instanceof Error ? createError.message : '无法创建数据集。');
    }
  };

  const saveProvenance = async () => {
    if (!activeDataset) return;
    setSaveState('saving');
    try {
      const next = { ...activeDataset, provenance: provenanceDraft };
      await api.setData(`db/dash/datasets/${datasetFileName(activeDataset.name)}`, next);
      setDatasets((current) => ({ ...current, [activeDataset.name]: next }));
      setSaveState('saved');
    } catch (saveError) {
      setSaveState('error');
      setError(saveError instanceof Error ? saveError.message : '无法保存数据来源。');
    }
  };

  const deleteActiveDataset = async () => {
    if (!activeDataset || !meta || !window.confirm(`删除数据集「${activeDataset.name}」？`)) return;
    try {
      await api.deleteData(`db/dash/datasets/${datasetFileName(activeDataset.name)}`);
      const nextMeta = { ...meta, datasets: meta.datasets.filter((name) => name !== activeDataset.name) };
      await api.setData('db/dash/meta.json', nextMeta);
      setMeta(nextMeta);
      setDatasets((current) => Object.fromEntries(Object.entries(current).filter(([name]) => name !== activeDataset.name)));
      setActiveName(nextMeta.datasets[0] ?? '');
    } catch (deleteError) {
      setError(deleteError instanceof Error ? deleteError.message : '无法删除数据集。');
    }
  };

  if (loading && !meta) return <div className="flex h-full items-center justify-center text-sm text-[var(--as-muted)]">正在加载数据看板…</div>;

  return (
    <section className="relative flex h-full min-h-0 w-full flex-col bg-[var(--as-bg)] text-[var(--as-ink)]" aria-label={`${artifact.title} 数据编辑器`}>
      <header className="flex flex-wrap items-center gap-2 border-b border-[var(--as-line)] bg-[var(--as-surface)] px-3 py-2">
        <div className="mr-2 flex min-w-0 items-center gap-2 text-sm font-semibold"><Database className="h-4 w-4 text-[var(--as-accent)]" /><span className="truncate">{meta?.name || artifact.title}</span></div>
        <select aria-label="当前数据集" className="max-w-52 rounded-md border border-[var(--as-line)] bg-[var(--as-surface-2)] px-2 py-1.5 text-xs text-[var(--as-ink)]" value={activeName} onChange={(event) => setActiveName(event.target.value)}>
          {Object.keys(datasets).map((name) => <option key={name} value={name}>{name}</option>)}
        </select>
        <button type="button" className={buttonClass} onClick={() => setShowCreate(true)}><Plus className="h-3.5 w-3.5" />新建数据集</button>
        <button type="button" className={buttonClass} onClick={() => setShowSources(true)}><Table2 className="h-3.5 w-3.5" />数据源与溯源</button>
        <div className="ml-auto flex items-center gap-1.5">
          <button type="button" className={iconButtonClass} aria-label="刷新数据" onClick={() => void load()}><RefreshCw className="h-4 w-4" /></button>
          <button type="button" className={iconButtonClass} aria-label="运行检查" onClick={() => void onRunCheck()}><CheckCircle2 className="h-4 w-4" /></button>
          <span className="mr-1 inline-flex items-center gap-1 text-[11px] text-[var(--as-muted)]" role="status">{saveState === 'saving' ? '正在保存…' : saveState === 'error' ? '保存失败' : `刷新方式：${meta?.refresh === 'manual' || !meta?.refresh ? '手动' : meta.refresh}`}</span>
          <button type="button" className={buttonClass} onClick={() => onOpenExport('json')}><Download className="h-3.5 w-3.5" />JSON</button>
          <button type="button" className={buttonClass} onClick={() => onOpenExport('html')}><Download className="h-3.5 w-3.5" />HTML</button>
          <button type="button" className={buttonClass} onClick={() => onOpenExport('pdf')}><Download className="h-3.5 w-3.5" />PDF</button>
        </div>
      </header>

      <nav className="flex gap-1 border-b border-[var(--as-line)] bg-[var(--as-surface)] px-3 py-1.5" aria-label="数据工作区">
        <button type="button" className={`${buttonClass} ${workspaceTab === 'explore' ? 'border-[var(--as-accent-line)]! bg-[var(--as-accent-soft)]! text-[var(--as-accent)]!' : ''}`} onClick={() => setWorkspaceTab('explore')}><BarChart3 className="h-3.5 w-3.5" />探索</button>
        <button type="button" className={`${buttonClass} ${workspaceTab === 'dashboard' ? 'border-[var(--as-accent-line)]! bg-[var(--as-accent-soft)]! text-[var(--as-accent)]!' : ''}`} onClick={() => setWorkspaceTab('dashboard')}><FileJson className="h-3.5 w-3.5" />看板预览</button>
      </nav>

      {error && <div className="border-b border-[var(--as-line)] bg-[var(--as-err-soft)] px-3 py-2 text-xs text-[var(--as-err)]">{error}</div>}

      {!activeDataset ? (
        <div className="flex flex-1 flex-col items-center justify-center gap-3 p-8 text-center text-sm text-[var(--as-muted)]">
          <Database className="h-8 w-8" />
          <p>{error || '还没有数据集。从 CSV 或 JSON 创建一个开始吧。'}</p>
          <button type="button" className={buttonClass} onClick={() => setShowCreate(true)}><Plus className="h-3.5 w-3.5" />创建数据集</button>
        </div>
      ) : workspaceTab === 'dashboard' ? (
        <div className="min-h-0 flex-1 bg-[var(--as-surface-2)] p-3">
          {api.fileUrl('project/dashboard.html') ? (
            <iframe data-testid="canvas-frame" title="看板预览" src={api.fileUrl('project/dashboard.html')} sandbox={ARTIFACT_IFRAME_SANDBOX} className="h-full w-full rounded-lg border border-[var(--as-line)] bg-white" />
          ) : null}
        </div>
      ) : (
        <div className="min-h-0 flex-1 overflow-auto">
          <div className="grid gap-3 border-b border-[var(--as-line)] p-3 xl:grid-cols-[minmax(0,1fr)_minmax(420px,1.15fr)]">
            <section aria-label="数据集 KPI">
              <div className="mb-2 flex items-center justify-between"><h2 className="text-xs font-semibold uppercase tracking-wide text-[var(--as-muted)]">KPI 指标</h2><span className="text-[11px] text-[var(--as-muted)]">{activeDataset.name}</span></div>
              <div className="grid grid-cols-2 gap-2 md:grid-cols-3">
                <div className="rounded-lg border border-[var(--as-line)] bg-[var(--as-surface)] p-3"><p className="text-[11px] text-[var(--as-muted)]">行数</p><p className="mt-1 text-2xl font-semibold">{formatMetric(kpis?.rowCount ?? 0)}</p></div>
                <div className="rounded-lg border border-[var(--as-line)] bg-[var(--as-surface)] p-3"><p className="text-[11px] text-[var(--as-muted)]">列数</p><p className="mt-1 text-2xl font-semibold">{formatMetric(kpis?.columnCount ?? 0)}</p></div>
                <div className="rounded-lg border border-[var(--as-line)] bg-[var(--as-surface)] p-3"><p className="text-[11px] text-[var(--as-muted)]">数值字段</p><p className="mt-1 text-2xl font-semibold">{kpis?.numericColumns.length ?? 0}</p></div>
              </div>
              <div className="mt-2 grid gap-2 sm:grid-cols-2">
                {kpis?.numericColumns.map((summary) => (
                  <div key={summary.column} className="rounded-lg border border-[var(--as-line)] bg-[var(--as-surface)] p-3">
                    <div className="mb-2 flex items-center justify-between"><h3 className="truncate text-xs font-semibold">{summary.column}</h3><span className="text-[10px] text-[var(--as-muted)]">n={summary.count}</span></div>
                    <dl className="grid grid-cols-2 gap-x-3 gap-y-1 text-[11px]">
                      <div className="flex justify-between gap-2"><dt className="text-[var(--as-muted)]">合计</dt><dd className="font-mono">{formatMetric(summary.sum)}</dd></div>
                      <div className="flex justify-between gap-2"><dt className="text-[var(--as-muted)]">平均</dt><dd className="font-mono">{formatMetric(summary.mean)}</dd></div>
                      <div className="flex justify-between gap-2"><dt className="text-[var(--as-muted)]">最小</dt><dd className="font-mono">{formatMetric(summary.min)}</dd></div>
                      <div className="flex justify-between gap-2"><dt className="text-[var(--as-muted)]">最大</dt><dd className="font-mono">{formatMetric(summary.max)}</dd></div>
                    </dl>
                  </div>
                ))}
              </div>
            </section>

            <section className="min-w-0 rounded-lg border border-[var(--as-line)] bg-[var(--as-surface)] p-3" aria-label="实时图表">
              <div className="mb-2 flex flex-wrap items-center gap-2">
                <h2 className="mr-auto text-xs font-semibold uppercase tracking-wide text-[var(--as-muted)]">实时可视化</h2>
                <select aria-label="图表类型" className="w-auto rounded-md border border-[var(--as-line)] bg-[var(--as-surface-2)] px-2 py-1 text-xs" value={chartType} onChange={(event) => setChartType(event.target.value as ChartType)}>
                  <option value="bar">柱状图</option><option value="line">折线图</option><option value="pie">饼图</option><option value="scatter">散点图</option>
                </select>
                <select aria-label="X 轴" className="max-w-36 rounded-md border border-[var(--as-line)] bg-[var(--as-surface-2)] px-2 py-1 text-xs" value={xColumn} onChange={(event) => setXColumn(event.target.value)}>
                  {activeDataset.columns.map((column) => <option key={column} value={column}>{column}</option>)}
                </select>
                <select aria-label="Y 轴" className="max-w-36 rounded-md border border-[var(--as-line)] bg-[var(--as-surface-2)] px-2 py-1 text-xs" value={yColumn} onChange={(event) => setYColumn(event.target.value)}>
                  {activeDataset.columns.map((column) => <option key={column} value={column}>{column}</option>)}
                </select>
              </div>
              <div ref={chartContainer} className="h-[320px] w-full" />
            </section>
          </div>

          <section className="p-3" aria-label="数据表">
            <div className="mb-2 flex flex-wrap items-center gap-2">
              <h2 className="mr-auto text-sm font-semibold">数据表 <span className="ml-1 text-xs font-normal text-[var(--as-muted)]">{filteredRows.length} / {activeDataset.rows.length} 行</span></h2>
              <label className="relative">
                <Filter className="pointer-events-none absolute left-2 top-2 h-3.5 w-3.5 text-[var(--as-muted)]" />
                <input className={`${inputClass} w-64 pl-7`} placeholder="筛选行…" aria-label="筛选数据行" value={filter} onChange={(event) => setFilter(event.target.value)} />
              </label>
            </div>
            <div className="max-h-[420px] overflow-auto rounded-lg border border-[var(--as-line)]">
              <table className="w-full border-separate border-spacing-0 text-xs">
                <thead><tr>{activeDataset.columns.map((column) => <th key={column} className="sticky top-0 z-10 whitespace-nowrap border-b border-[var(--as-line)] bg-[var(--as-surface-2)] px-3 py-2 text-left font-semibold">{column}</th>)}</tr></thead>
                <tbody>
                  {filteredRows.slice(0, 500).map((row, rowIndex) => <tr key={rowIndex} className="hover:bg-[var(--as-surface-2)]">{activeDataset.columns.map((column) => <td key={column} className="max-w-72 truncate whitespace-nowrap border-b border-[var(--as-line)] px-3 py-1.5 text-[var(--as-muted)]" title={displayValue(row[column])}>{displayValue(row[column])}</td>)}</tr>)}
                </tbody>
              </table>
              {filteredRows.length === 0 && <p className="p-6 text-center text-xs text-[var(--as-muted)]">没有符合筛选条件的行。</p>}
            </div>
            {filteredRows.length > 500 && <p className="mt-2 text-[11px] text-[var(--as-muted)]">仅显示前 500 条匹配的行。</p>}
          </section>
        </div>
      )}

      {showCreate && (
        <Modal title="创建数据集" onClose={() => setShowCreate(false)}>
          <div className="grid gap-3 sm:grid-cols-2">
            <label><span className="mb-1 block text-xs font-medium text-[var(--as-muted)]">名称</span><input className={inputClass} value={newName} onChange={(event) => setNewName(event.target.value)} /></label>
            <label><span className="mb-1 block text-xs font-medium text-[var(--as-muted)]">来源说明</span><input className={inputClass} value={newProvenance} onChange={(event) => setNewProvenance(event.target.value)} placeholder="数据来源或采集说明" /></label>
          </div>
          <label className="mt-3 block text-xs font-medium text-[var(--as-muted)]">CSV 或 JSON 内容</label>
          <textarea className={`${inputClass} mt-1 h-52 resize-y font-mono text-xs`} value={newContent} onChange={(event) => setNewContent(event.target.value)} placeholder={'粘贴带表头的 CSV、JSON 数组，或 { "columns": [], "rows": [] }'} />
          <div className="mt-3 flex items-center justify-between gap-3">
            <label className={buttonClass + ' cursor-pointer'}><Upload className="h-3.5 w-3.5" />选择文件<input type="file" accept=".csv,.json,text/csv,application/json" className="hidden" onChange={async (event) => {
              const file = event.target.files?.[0];
              if (!file) return;
              setNewContent(await file.text());
              setNewName(file.name.replace(/\.(csv|json)$/i, ''));
            }} /></label>
            <div className="flex gap-2"><button type="button" className={buttonClass} onClick={() => setShowCreate(false)}>取消</button><button type="button" className={buttonClass + ' border-[var(--as-accent)]! bg-[var(--as-accent)]! text-[var(--as-on-accent)]! hover:opacity-90'} disabled={!newContent.trim() || !newName.trim()} onClick={() => void createDataset()}>创建数据集</button></div>
          </div>
        </Modal>
      )}

      {showSources && activeDataset && (
        <aside className="absolute inset-y-0 right-0 z-40 flex w-[min(440px,94vw)] flex-col border-l border-[var(--as-line)] bg-[var(--as-surface)] shadow-2xl" aria-label="数据源与溯源">
          <header className="flex items-center gap-2 border-b border-[var(--as-line)] px-4 py-3"><Database className="h-4 w-4 text-[var(--as-accent)]" /><h2 className="text-sm font-semibold">数据源与溯源</h2><button type="button" className={`${iconButtonClass} ml-auto`} aria-label="关闭" onClick={() => setShowSources(false)}><X className="h-4 w-4" /></button></header>
          <div className="min-h-0 flex-1 space-y-5 overflow-auto p-4">
            <section><h3 className="mb-2 text-xs font-semibold uppercase tracking-wide text-[var(--as-muted)]">数据集</h3><p className="text-sm font-medium">{activeDataset.name}</p><p className="mt-1 text-xs text-[var(--as-muted)]">{activeDataset.rows.length} 行 · {activeDataset.columns.length} 列</p><p className="mt-1 break-all font-mono text-[11px] text-[var(--as-muted)]">db/dash/datasets/{datasetFileName(activeDataset.name)}</p></section>
            <section><label htmlFor="provenance" className="mb-2 block text-xs font-semibold uppercase tracking-wide text-[var(--as-muted)]">来源说明</label><textarea id="provenance" className={`${inputClass} h-28 resize-y`} value={provenanceDraft} onChange={(event) => setProvenanceDraft(event.target.value)} /><button type="button" className={`${buttonClass} mt-2`} onClick={() => void saveProvenance()}>保存来源说明</button></section>
            <section><h3 className="mb-2 text-xs font-semibold uppercase tracking-wide text-[var(--as-muted)]">列结构</h3><div className="overflow-hidden rounded-lg border border-[var(--as-line)]"><table className="w-full text-xs"><thead><tr className="bg-[var(--as-surface-2)] text-left"><th className="px-3 py-2">列</th><th className="px-3 py-2">类型</th><th className="px-3 py-2">非空</th></tr></thead><tbody>{activeDataset.columns.map((column) => {
              const values = activeDataset.rows.map((row) => row[column]).filter((value) => value !== null && value !== '');
              const numeric = values.length > 0 && values.filter((value) => toNumeric(value) !== null).length / values.length >= 0.8;
              return <tr key={column} className="border-t border-[var(--as-line)]"><td className="px-3 py-2 font-medium">{column}</td><td className="px-3 py-2 text-[var(--as-muted)]">{numeric ? 'number' : typeof values[0] === 'boolean' ? 'boolean' : 'string'}</td><td className="px-3 py-2 text-[var(--as-muted)]">{values.length}/{activeDataset.rows.length}</td></tr>;
            })}</tbody></table></div></section>
            <section><h3 className="mb-2 text-xs font-semibold uppercase tracking-wide text-[var(--as-muted)]">其他数据集</h3><ul className="space-y-1 text-xs">{loadedNames.current.filter((name) => name !== activeDataset.name).map((name) => <li key={name} className="flex items-center justify-between rounded-md border border-[var(--as-line)] px-2.5 py-2"><span>{name}</span><button type="button" className="text-[var(--as-accent)]" onClick={() => { setActiveName(name); setShowSources(false); }}>打开</button></li>)}</ul></section>
            <button type="button" className="text-xs text-[var(--as-err)] hover:underline" onClick={() => void deleteActiveDataset()}>删除这个数据集</button>
          </div>
        </aside>
      )}
    </section>
  );
}

function Modal({ title, children, onClose }: { title: string; children: ReactNode; onClose: () => void }) {
  return <div className="absolute inset-0 z-50 flex items-center justify-center bg-[var(--as-backdrop)] p-4" role="presentation" onMouseDown={(event) => { if (event.target === event.currentTarget) onClose(); }}><section className="w-full max-w-2xl rounded-xl border border-[var(--as-line)] bg-[var(--as-surface)] p-4 shadow-2xl" role="dialog" aria-modal="true" aria-label={title}><header className="mb-3 flex items-center justify-between"><h2 className="text-sm font-semibold">{title}</h2><button type="button" className={iconButtonClass} aria-label="关闭" onClick={onClose}><X className="h-4 w-4" /></button></header>{children}</section></div>;
}
