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

const buttonClass = 'inline-flex items-center gap-1.5 rounded-md border border-[var(--studio-border)] bg-[var(--studio-surface-2)] px-2.5 py-1.5 text-xs font-medium text-[var(--studio-ink)] hover:bg-[var(--studio-border)] focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-[var(--studio-accent)]';
const iconButtonClass = 'inline-flex h-8 w-8 items-center justify-center rounded-md border border-[var(--studio-border)] bg-[var(--studio-surface-2)] text-[var(--studio-ink)] hover:bg-[var(--studio-border)] focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-[var(--studio-accent)]';
const inputClass = 'w-full rounded-md border border-[var(--studio-border)] bg-[var(--studio-bg)] px-2.5 py-1.5 text-sm text-[var(--studio-ink)] outline-none focus:border-[var(--studio-accent)]';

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
      setError(loadError instanceof Error ? loadError.message : 'Unable to load dashboard data.');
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
    const ink = theme === 'dark' ? '#ededed' : '#111114';
    const muted = theme === 'dark' ? '#9e9ea8' : '#5b5b66';
    const gridColor = theme === 'dark' ? '#27272d' : '#e4e4e7';
    const labels = activeDataset.rows.map((row, index) => displayValue(row[xColumn]) || `Row ${index + 1}`);
    const values = activeDataset.rows.map((row) => toNumeric(row[yColumn]));
    const maxValue = values.reduce<number>((maximum, value) => Math.max(maximum, value ?? 0), 0);
    const base = {
      animation: false,
      color: ['#3b82f6', '#10b981', '#f59e0b', '#ef4444', '#06b6d4'],
      textStyle: { color: ink, fontFamily: 'Inter, ui-sans-serif, system-ui, sans-serif' },
      tooltip: { trigger: (chartType === 'pie' ? 'item' : 'axis') as 'item' | 'axis', backgroundColor: theme === 'dark' ? '#18181c' : '#ffffff', textStyle: { color: ink }, borderColor: gridColor },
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
        legend: values.some((value) => value === null) ? { top: 0, textStyle: { color: muted }, data: [yColumn, 'Missing'] } : undefined,
        xAxis: { type: 'category', data: labels, axisLabel: { color: muted, rotate: labels.length > 12 ? 35 : 0 }, axisLine: { lineStyle: { color: muted } } },
        yAxis: { type: 'value', axisLabel: { color: muted }, splitLine: { lineStyle: { color: gridColor } } },
        series: [
          { name: yColumn, type: chartType, data: values.map((value) => value ?? 0), ...(chartType === 'line' ? { smooth: true, symbolSize: 5 } : {}) },
          ...(values.some((value) => value === null) ? [{ name: 'Missing', type: chartType, data: values.map((value) => value === null ? maxValue : null), itemStyle: { color: '#ef4444' } }] : []),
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
      setError(createError instanceof Error ? createError.message : 'Unable to create dataset.');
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
      setError(saveError instanceof Error ? saveError.message : 'Unable to save provenance.');
    }
  };

  const deleteActiveDataset = async () => {
    if (!activeDataset || !meta || !window.confirm(`Delete dataset “${activeDataset.name}”?`)) return;
    try {
      await api.deleteData(`db/dash/datasets/${datasetFileName(activeDataset.name)}`);
      const nextMeta = { ...meta, datasets: meta.datasets.filter((name) => name !== activeDataset.name) };
      await api.setData('db/dash/meta.json', nextMeta);
      setMeta(nextMeta);
      setDatasets((current) => Object.fromEntries(Object.entries(current).filter(([name]) => name !== activeDataset.name)));
      setActiveName(nextMeta.datasets[0] ?? '');
    } catch (deleteError) {
      setError(deleteError instanceof Error ? deleteError.message : 'Unable to delete dataset.');
    }
  };

  if (loading && !meta) return <div className="flex h-full items-center justify-center text-sm text-[var(--studio-ink-muted)]">Loading dashboard…</div>;

  return (
    <section className="relative flex h-full min-h-0 w-full flex-col bg-[var(--studio-bg)] text-[var(--studio-ink)]" aria-label={`${artifact.title} data editor`}>
      <header className="flex flex-wrap items-center gap-2 border-b border-[var(--studio-border)] bg-[var(--studio-surface)] px-3 py-2">
        <div className="mr-2 flex min-w-0 items-center gap-2 text-sm font-semibold"><Database className="h-4 w-4 text-[var(--studio-accent)]" /><span className="truncate">{meta?.name || artifact.title}</span></div>
        <select aria-label="Active dataset" className="max-w-52 rounded-md border border-[var(--studio-border)] bg-[var(--studio-surface-2)] px-2 py-1.5 text-xs text-[var(--studio-ink)]" value={activeName} onChange={(event) => setActiveName(event.target.value)}>
          {Object.keys(datasets).map((name) => <option key={name} value={name}>{name}</option>)}
        </select>
        <button type="button" className={buttonClass} onClick={() => setShowCreate(true)}><Plus className="h-3.5 w-3.5" />New dataset</button>
        <button type="button" className={buttonClass} onClick={() => setShowSources(true)}><Table2 className="h-3.5 w-3.5" />Sources</button>
        <div className="ml-auto flex items-center gap-1.5">
          <button type="button" className={iconButtonClass} aria-label="Refresh data" onClick={() => void load()}><RefreshCw className="h-4 w-4" /></button>
          <button type="button" className={iconButtonClass} aria-label="Run project check" onClick={() => void onRunCheck()}><CheckCircle2 className="h-4 w-4" /></button>
          <span className="mr-1 inline-flex items-center gap-1 text-[11px] text-[var(--studio-ink-muted)]" role="status">{saveState === 'saving' ? 'Saving…' : saveState === 'error' ? 'Save failed' : `${meta?.refresh ?? 'manual'} refresh`}</span>
          <button type="button" className={buttonClass} onClick={() => onOpenExport('json')}><Download className="h-3.5 w-3.5" />JSON</button>
          <button type="button" className={buttonClass} onClick={() => onOpenExport('html')}><Download className="h-3.5 w-3.5" />HTML</button>
          <button type="button" className={buttonClass} onClick={() => onOpenExport('pdf')}><Download className="h-3.5 w-3.5" />PDF</button>
        </div>
      </header>

      <nav className="flex gap-1 border-b border-[var(--studio-border)] bg-[var(--studio-surface)] px-3 py-1.5" aria-label="Data workspace">
        <button type="button" className={`${buttonClass} ${workspaceTab === 'explore' ? 'border-[var(--studio-accent)] text-[var(--studio-accent)]' : ''}`} onClick={() => setWorkspaceTab('explore')}><BarChart3 className="h-3.5 w-3.5" />Explore</button>
        <button type="button" className={`${buttonClass} ${workspaceTab === 'dashboard' ? 'border-[var(--studio-accent)] text-[var(--studio-accent)]' : ''}`} onClick={() => setWorkspaceTab('dashboard')}><FileJson className="h-3.5 w-3.5" />Dashboard preview</button>
      </nav>

      {error && <div className="border-b border-red-500/30 bg-red-500/10 px-3 py-2 text-xs text-red-300">{error}</div>}

      {!activeDataset ? (
        <div className="flex flex-1 flex-col items-center justify-center gap-3 p-8 text-center text-sm text-[var(--studio-ink-muted)]">
          <Database className="h-8 w-8" />
          <p>{error || 'No datasets yet. Create one from CSV or JSON to begin.'}</p>
          <button type="button" className={buttonClass} onClick={() => setShowCreate(true)}><Plus className="h-3.5 w-3.5" />Create dataset</button>
        </div>
      ) : workspaceTab === 'dashboard' ? (
        <div className="min-h-0 flex-1 bg-[var(--studio-surface-2)] p-3">
          {api.fileUrl('project/dashboard.html') ? (
            <iframe data-testid="canvas-frame" title="Dashboard preview" src={api.fileUrl('project/dashboard.html')} sandbox={ARTIFACT_IFRAME_SANDBOX} className="h-full w-full rounded-lg border border-[var(--studio-border)] bg-white" />
          ) : null}
        </div>
      ) : (
        <div className="min-h-0 flex-1 overflow-auto">
          <div className="grid gap-3 border-b border-[var(--studio-border)] p-3 xl:grid-cols-[minmax(0,1fr)_minmax(420px,1.15fr)]">
            <section aria-label="Dataset KPIs">
              <div className="mb-2 flex items-center justify-between"><h2 className="text-xs font-semibold uppercase tracking-wide text-[var(--studio-ink-muted)]">Key metrics</h2><span className="text-[11px] text-[var(--studio-ink-muted)]">{activeDataset.name}</span></div>
              <div className="grid grid-cols-2 gap-2 md:grid-cols-3">
                <div className="rounded-lg border border-[var(--studio-border)] bg-[var(--studio-surface)] p-3"><p className="text-[11px] text-[var(--studio-ink-muted)]">Rows</p><p className="mt-1 text-2xl font-semibold">{formatMetric(kpis?.rowCount ?? 0)}</p></div>
                <div className="rounded-lg border border-[var(--studio-border)] bg-[var(--studio-surface)] p-3"><p className="text-[11px] text-[var(--studio-ink-muted)]">Columns</p><p className="mt-1 text-2xl font-semibold">{formatMetric(kpis?.columnCount ?? 0)}</p></div>
                <div className="rounded-lg border border-[var(--studio-border)] bg-[var(--studio-surface)] p-3"><p className="text-[11px] text-[var(--studio-ink-muted)]">Numeric fields</p><p className="mt-1 text-2xl font-semibold">{kpis?.numericColumns.length ?? 0}</p></div>
              </div>
              <div className="mt-2 grid gap-2 sm:grid-cols-2">
                {kpis?.numericColumns.map((summary) => (
                  <div key={summary.column} className="rounded-lg border border-[var(--studio-border)] bg-[var(--studio-surface)] p-3">
                    <div className="mb-2 flex items-center justify-between"><h3 className="truncate text-xs font-semibold">{summary.column}</h3><span className="text-[10px] text-[var(--studio-ink-muted)]">n={summary.count}</span></div>
                    <dl className="grid grid-cols-2 gap-x-3 gap-y-1 text-[11px]">
                      <div className="flex justify-between gap-2"><dt className="text-[var(--studio-ink-muted)]">Sum</dt><dd className="font-mono">{formatMetric(summary.sum)}</dd></div>
                      <div className="flex justify-between gap-2"><dt className="text-[var(--studio-ink-muted)]">Mean</dt><dd className="font-mono">{formatMetric(summary.mean)}</dd></div>
                      <div className="flex justify-between gap-2"><dt className="text-[var(--studio-ink-muted)]">Min</dt><dd className="font-mono">{formatMetric(summary.min)}</dd></div>
                      <div className="flex justify-between gap-2"><dt className="text-[var(--studio-ink-muted)]">Max</dt><dd className="font-mono">{formatMetric(summary.max)}</dd></div>
                    </dl>
                  </div>
                ))}
              </div>
            </section>

            <section className="min-w-0 rounded-lg border border-[var(--studio-border)] bg-[var(--studio-surface)] p-3" aria-label="Live chart">
              <div className="mb-2 flex flex-wrap items-center gap-2">
                <h2 className="mr-auto text-xs font-semibold uppercase tracking-wide text-[var(--studio-ink-muted)]">Live visualization</h2>
                <select aria-label="Chart type" className="rounded-md border border-[var(--studio-border)] bg-[var(--studio-surface-2)] px-2 py-1 text-xs" value={chartType} onChange={(event) => setChartType(event.target.value as ChartType)}>
                  <option value="bar">Bar</option><option value="line">Line</option><option value="pie">Pie</option><option value="scatter">Scatter</option>
                </select>
                <select aria-label="X axis column" className="max-w-36 rounded-md border border-[var(--studio-border)] bg-[var(--studio-surface-2)] px-2 py-1 text-xs" value={xColumn} onChange={(event) => setXColumn(event.target.value)}>
                  {activeDataset.columns.map((column) => <option key={column} value={column}>{column}</option>)}
                </select>
                <select aria-label="Y axis column" className="max-w-36 rounded-md border border-[var(--studio-border)] bg-[var(--studio-surface-2)] px-2 py-1 text-xs" value={yColumn} onChange={(event) => setYColumn(event.target.value)}>
                  {activeDataset.columns.map((column) => <option key={column} value={column}>{column}</option>)}
                </select>
              </div>
              <div ref={chartContainer} className="h-[320px] w-full" />
            </section>
          </div>

          <section className="p-3" aria-label="Dataset table">
            <div className="mb-2 flex flex-wrap items-center gap-2">
              <h2 className="mr-auto text-sm font-semibold">Data table <span className="ml-1 text-xs font-normal text-[var(--studio-ink-muted)]">{filteredRows.length} of {activeDataset.rows.length} rows</span></h2>
              <label className="relative">
                <Filter className="pointer-events-none absolute left-2 top-2 h-3.5 w-3.5 text-[var(--studio-ink-muted)]" />
                <input className={`${inputClass} w-64 pl-7`} placeholder="Filter rows…" aria-label="Filter dataset rows" value={filter} onChange={(event) => setFilter(event.target.value)} />
              </label>
            </div>
            <div className="max-h-[420px] overflow-auto rounded-lg border border-[var(--studio-border)]">
              <table className="w-full border-separate border-spacing-0 text-xs">
                <thead><tr>{activeDataset.columns.map((column) => <th key={column} className="sticky top-0 z-10 whitespace-nowrap border-b border-[var(--studio-border)] bg-[var(--studio-surface-2)] px-3 py-2 text-left font-semibold">{column}</th>)}</tr></thead>
                <tbody>
                  {filteredRows.slice(0, 500).map((row, rowIndex) => <tr key={rowIndex} className="hover:bg-[var(--studio-surface-2)]">{activeDataset.columns.map((column) => <td key={column} className="max-w-72 truncate whitespace-nowrap border-b border-[var(--studio-border)] px-3 py-1.5 text-[var(--studio-ink-muted)]" title={displayValue(row[column])}>{displayValue(row[column])}</td>)}</tr>)}
                </tbody>
              </table>
              {filteredRows.length === 0 && <p className="p-6 text-center text-xs text-[var(--studio-ink-muted)]">No rows match this filter.</p>}
            </div>
            {filteredRows.length > 500 && <p className="mt-2 text-[11px] text-[var(--studio-ink-muted)]">Showing the first 500 matching rows.</p>}
          </section>
        </div>
      )}

      {showCreate && (
        <Modal title="Create dataset" onClose={() => setShowCreate(false)}>
          <div className="grid gap-3 sm:grid-cols-2">
            <label><span className="mb-1 block text-xs font-medium text-[var(--studio-ink-muted)]">Name</span><input className={inputClass} value={newName} onChange={(event) => setNewName(event.target.value)} /></label>
            <label><span className="mb-1 block text-xs font-medium text-[var(--studio-ink-muted)]">Provenance</span><input className={inputClass} value={newProvenance} onChange={(event) => setNewProvenance(event.target.value)} placeholder="Source or collection note" /></label>
          </div>
          <label className="mt-3 block text-xs font-medium text-[var(--studio-ink-muted)]">CSV or JSON content</label>
          <textarea className={`${inputClass} mt-1 h-52 resize-y font-mono text-xs`} value={newContent} onChange={(event) => setNewContent(event.target.value)} placeholder={'Paste CSV with a header row, a JSON array, or { "columns": [], "rows": [] }'} />
          <div className="mt-3 flex items-center justify-between gap-3">
            <label className={buttonClass + ' cursor-pointer'}><Upload className="h-3.5 w-3.5" />Choose file<input type="file" accept=".csv,.json,text/csv,application/json" className="hidden" onChange={async (event) => {
              const file = event.target.files?.[0];
              if (!file) return;
              setNewContent(await file.text());
              setNewName(file.name.replace(/\.(csv|json)$/i, ''));
            }} /></label>
            <div className="flex gap-2"><button type="button" className={buttonClass} onClick={() => setShowCreate(false)}>Cancel</button><button type="button" className={buttonClass + ' border-[var(--studio-accent)] bg-[var(--studio-accent)] text-white'} disabled={!newContent.trim() || !newName.trim()} onClick={() => void createDataset()}>Create dataset</button></div>
          </div>
        </Modal>
      )}

      {showSources && activeDataset && (
        <aside className="absolute inset-y-0 right-0 z-40 flex w-[min(440px,94vw)] flex-col border-l border-[var(--studio-border)] bg-[var(--studio-surface)] shadow-2xl" aria-label="Sources and provenance">
          <header className="flex items-center gap-2 border-b border-[var(--studio-border)] px-4 py-3"><Database className="h-4 w-4 text-[var(--studio-accent)]" /><h2 className="text-sm font-semibold">Sources & provenance</h2><button type="button" className={`${iconButtonClass} ml-auto`} aria-label="Close sources" onClick={() => setShowSources(false)}><X className="h-4 w-4" /></button></header>
          <div className="min-h-0 flex-1 space-y-5 overflow-auto p-4">
            <section><h3 className="mb-2 text-xs font-semibold uppercase tracking-wide text-[var(--studio-ink-muted)]">Dataset</h3><p className="text-sm font-medium">{activeDataset.name}</p><p className="mt-1 text-xs text-[var(--studio-ink-muted)]">{activeDataset.rows.length} rows · {activeDataset.columns.length} columns</p><p className="mt-1 break-all font-mono text-[11px] text-[var(--studio-ink-muted)]">db/dash/datasets/{datasetFileName(activeDataset.name)}</p></section>
            <section><label htmlFor="provenance" className="mb-2 block text-xs font-semibold uppercase tracking-wide text-[var(--studio-ink-muted)]">Provenance note</label><textarea id="provenance" className={`${inputClass} h-28 resize-y`} value={provenanceDraft} onChange={(event) => setProvenanceDraft(event.target.value)} /><button type="button" className={`${buttonClass} mt-2`} onClick={() => void saveProvenance()}>Save provenance</button></section>
            <section><h3 className="mb-2 text-xs font-semibold uppercase tracking-wide text-[var(--studio-ink-muted)]">Column schema</h3><div className="overflow-hidden rounded-lg border border-[var(--studio-border)]"><table className="w-full text-xs"><thead><tr className="bg-[var(--studio-surface-2)] text-left"><th className="px-3 py-2">Column</th><th className="px-3 py-2">Type</th><th className="px-3 py-2">Present</th></tr></thead><tbody>{activeDataset.columns.map((column) => {
              const values = activeDataset.rows.map((row) => row[column]).filter((value) => value !== null && value !== '');
              const numeric = values.length > 0 && values.filter((value) => toNumeric(value) !== null).length / values.length >= 0.8;
              return <tr key={column} className="border-t border-[var(--studio-border)]"><td className="px-3 py-2 font-medium">{column}</td><td className="px-3 py-2 text-[var(--studio-ink-muted)]">{numeric ? 'number' : typeof values[0] === 'boolean' ? 'boolean' : 'string'}</td><td className="px-3 py-2 text-[var(--studio-ink-muted)]">{values.length}/{activeDataset.rows.length}</td></tr>;
            })}</tbody></table></div></section>
            <section><h3 className="mb-2 text-xs font-semibold uppercase tracking-wide text-[var(--studio-ink-muted)]">Other datasets</h3><ul className="space-y-1 text-xs">{loadedNames.current.filter((name) => name !== activeDataset.name).map((name) => <li key={name} className="flex items-center justify-between rounded-md border border-[var(--studio-border)] px-2.5 py-2"><span>{name}</span><button type="button" className="text-[var(--studio-accent)]" onClick={() => { setActiveName(name); setShowSources(false); }}>Open</button></li>)}</ul></section>
            <button type="button" className="text-xs text-red-400 hover:text-red-300" onClick={() => void deleteActiveDataset()}>Delete this dataset</button>
          </div>
        </aside>
      )}
    </section>
  );
}

function Modal({ title, children, onClose }: { title: string; children: ReactNode; onClose: () => void }) {
  return <div className="absolute inset-0 z-50 flex items-center justify-center bg-black/55 p-4" role="presentation" onMouseDown={(event) => { if (event.target === event.currentTarget) onClose(); }}><section className="w-full max-w-2xl rounded-xl border border-[var(--studio-border)] bg-[var(--studio-surface)] p-4 shadow-2xl" role="dialog" aria-modal="true" aria-label={title}><header className="mb-3 flex items-center justify-between"><h2 className="text-sm font-semibold">{title}</h2><button type="button" className={iconButtonClass} aria-label="Close dialog" onClick={onClose}><X className="h-4 w-4" /></button></header>{children}</section></div>;
}
