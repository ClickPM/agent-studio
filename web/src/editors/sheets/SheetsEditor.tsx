import { useCallback, useEffect, useMemo, useRef, useState, type ReactNode } from 'react';
import * as echarts from 'echarts';
import {
  AlertCircle,
  BarChart3,
  CheckCircle2,
  Columns3,
  Download,
  FileSpreadsheet,
  MessageSquare,
  Plus,
  Rows3,
  Upload,
  X,
} from 'lucide-react';
import type { EditorProps } from '../types';
import {
  cellFormula,
  cellInputValue,
  columnName,
  formatCellRef,
  isFormulaCell,
  isRecord,
  normalizeWorkbook,
  parseCellInput,
  serializeWorkbook,
  workbookDimensions,
  type SheetRecord,
  type WorkbookRecord,
} from './utils';

const buttonClass = 'inline-flex items-center gap-1.5 whitespace-nowrap rounded-md border border-[var(--as-line)] bg-[var(--as-surface-2)] px-2.5 py-1.5 text-xs font-medium text-[var(--as-ink)] hover:bg-[var(--as-line)] focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-[var(--as-accent)]';
const iconButtonClass = 'inline-flex h-8 w-8 items-center justify-center rounded-md border border-[var(--as-line)] bg-[var(--as-surface-2)] text-[var(--as-ink)] hover:bg-[var(--as-line)] focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-[var(--as-accent)]';
const inputClass = 'w-full rounded-md border border-[var(--as-line)] bg-[var(--as-bg)] px-2.5 py-1.5 text-sm text-[var(--as-ink)] outline-none focus:border-[var(--as-accent)]';

type Evaluation = Record<string, string[][]>;
type SaveState = 'saved' | 'saving' | 'error';

function unwrapEvaluation(result: unknown): Evaluation {
  if (isRecord(result) && isRecord(result.sheets)) return result.sheets as Evaluation;
  return isRecord(result) ? result as Evaluation : {};
}

function createSheet(index: number): SheetRecord {
  return { id: `sheet-${Date.now()}-${index}`, name: `工作表 ${index}`, cells: {} };
}

function rawCellValue(sheet: SheetRecord, reference: string): string {
  return cellInputValue(sheet.cells[reference]?.value);
}

export function SheetsEditor({ artifact, comments, revision, theme, api, onOpenExport }: EditorProps) {
  const [workbook, setWorkbook] = useState<WorkbookRecord | null>(null);
  const workbookRef = useRef<WorkbookRecord | null>(null);
  const [activeSheetId, setActiveSheetId] = useState('');
  const activeSheetIdRef = useRef('');
  const [selectedCell, setSelectedCell] = useState('A1');
  const [editingCell, setEditingCell] = useState<string | null>(null);
  const [cellDraft, setCellDraft] = useState('');
  const [formulaDraft, setFormulaDraft] = useState('');
  const [dimensions, setDimensions] = useState({ columns: 12, rows: 30 });
  const [evaluated, setEvaluated] = useState<Evaluation>({});
  const [saveState, setSaveState] = useState<SaveState>('saved');
  const [error, setError] = useState('');
  const [loading, setLoading] = useState(true);
  const [showImport, setShowImport] = useState(false);
  const [importText, setImportText] = useState('');
  const [importName, setImportName] = useState('Imported');
  const [showChart, setShowChart] = useState(false);
  const [showComment, setShowComment] = useState(false);
  const [commentBody, setCommentBody] = useState('');
  const saveQueue = useRef<Promise<void>>(Promise.resolve());
  const cellButtons = useRef<Record<string, HTMLButtonElement | null>>({});
  const loadedRevision = useRef(revision);

  const applyWorkbook = useCallback((next: WorkbookRecord, preferredId?: string) => {
    const active = next.sheets.find((sheet) => sheet.id === preferredId)
      ?? next.sheets.find((sheet) => sheet.name === next.activeSheet)
      ?? next.sheets[0];
    const normalized = { ...next, activeSheet: active?.name ?? next.sheets[0]?.name ?? 'Sheet 1' };
    workbookRef.current = normalized;
    activeSheetIdRef.current = active?.id ?? '';
    setWorkbook(normalized);
    setActiveSheetId(active?.id ?? '');
    setDimensions((current) => {
      const needed = workbookDimensions(normalized, current.columns, current.rows);
      return needed;
    });
  }, []);

  const refreshEvaluation = useCallback(async () => {
    const result = await api.evalSheets('sheet/sheet.json');
    setEvaluated(unwrapEvaluation(result));
  }, [api]);

  const load = useCallback(async (preferredName?: string) => {
    setLoading(true);
    setError('');
    try {
      const value = normalizeWorkbook(await api.getData('sheet/sheet.json'));
      const preferred = preferredName
        ? value.sheets.find((sheet) => sheet.name === preferredName || sheet.id === preferredName)
        : undefined;
      applyWorkbook(value, preferred?.id);
      try {
        await refreshEvaluation();
      } catch (evaluationError) {
        console.warn('Formula evaluation failed', evaluationError);
      }
    } catch (loadError) {
      setError(loadError instanceof Error ? loadError.message : '无法加载工作簿。');
    } finally {
      setLoading(false);
    }
  }, [api, applyWorkbook, refreshEvaluation]);

  useEffect(() => { void load(); }, [load]);

  useEffect(() => {
    if (revision === loadedRevision.current || saveState === 'saving') return;
    loadedRevision.current = revision;
    void load();
  }, [load, revision, saveState]);

  const activeSheet = useMemo(
    () => workbook?.sheets.find((sheet) => sheet.id === activeSheetId) ?? workbook?.sheets[0],
    [activeSheetId, workbook],
  );

  useEffect(() => {
    if (!activeSheet || editingCell) return;
    cellButtons.current[selectedCell]?.focus({ preventScroll: true });
  }, [activeSheet, editingCell, selectedCell]);

  useEffect(() => {
    if (!activeSheet) return;
    const cell = activeSheet.cells[selectedCell];
    const nextDraft = cellFormula(cell) || rawCellValue(activeSheet, selectedCell);
    setFormulaDraft(nextDraft);
    setCellDraft(nextDraft);
    // Only reset drafts when the selected coordinate or worksheet changes.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [activeSheetId, selectedCell]);

  const persist = useCallback((next: WorkbookRecord, sheetId: string) => {
    setSaveState('saving');
    const task = saveQueue.current.catch(() => undefined).then(async () => {
      try {
        await api.setData('sheet/sheet.json', serializeWorkbook(next, sheetId));
        const values = await api.evalSheets('sheet/sheet.json');
        setEvaluated(unwrapEvaluation(values));
        setSaveState('saved');
      } catch (saveError) {
        setSaveState('error');
        throw saveError;
      }
    });
    saveQueue.current = task.catch(() => undefined);
    return task;
  }, [api]);

  const commitCell = useCallback((reference: string, input: string) => {
    const current = workbookRef.current;
    const sheetId = activeSheetIdRef.current;
    const sheet = current?.sheets.find((entry) => entry.id === sheetId);
    if (!current || !sheet) return;
    const trimmed = input.trim();
    let cell: { value: string | number | boolean; formula?: string };
    if (trimmed.startsWith('=')) {
      cell = { value: trimmed, formula: trimmed.slice(1) };
    } else {
      cell = { value: parseCellInput(input) };
    }
    const next: WorkbookRecord = {
      ...current,
      sheets: current.sheets.map((entry) => entry.id === sheet.id
        ? { ...entry, cells: { ...entry.cells, [reference]: cell } }
        : entry),
    };
    workbookRef.current = next;
    setWorkbook(next);
    setEditingCell(null);
    void persist(next, sheet.id).catch((saveError) => {
      setError(saveError instanceof Error ? saveError.message : '无法保存单元格。');
    });
  }, [persist]);

  const moveSelection = useCallback((reference: string, rowDelta: number, columnDelta: number) => {
    const match = reference.match(/^([A-Z]+)(\d+)$/);
    if (!match) return;
    let column = 0;
    for (const character of match[1]) column = column * 26 + character.charCodeAt(0) - 64;
    const row = Number(match[2]);
    const nextRow = Math.min(dimensions.rows, Math.max(1, row + rowDelta));
    const nextColumn = Math.min(dimensions.columns, Math.max(1, column + columnDelta));
    setSelectedCell(formatCellRef(nextRow, nextColumn));
    setEditingCell(null);
  }, [dimensions]);

  const switchSheet = (sheetId: string) => {
    activeSheetIdRef.current = sheetId;
    setActiveSheetId(sheetId);
    setSelectedCell('A1');
    setEditingCell(null);
    const current = workbookRef.current;
    if (current) {
      const next = { ...current, activeSheet: current.sheets.find((sheet) => sheet.id === sheetId)?.name ?? current.activeSheet };
      workbookRef.current = next;
      setWorkbook(next);
      void persist(next, sheetId).catch((saveError) => setError(saveError instanceof Error ? saveError.message : '无法切换工作表。'));
    }
  };

  const addSheet = () => {
    const current = workbookRef.current;
    if (!current) return;
    const sheet = createSheet(current.sheets.length + 1);
    const next = { ...current, sheets: [...current.sheets, sheet], activeSheet: sheet.name };
    workbookRef.current = next;
    setWorkbook(next);
    activeSheetIdRef.current = sheet.id;
    setActiveSheetId(sheet.id);
    setSelectedCell('A1');
    void persist(next, sheet.id).catch((saveError) => setError(saveError instanceof Error ? saveError.message : '无法添加工作表。'));
  };

  const importCSV = async () => {
    if (!importText.trim()) return;
    setError('');
    try {
      await api.importCSV(importText, importName.trim() || 'Imported');
      setShowImport(false);
      setImportText('');
      await load(importName.trim() || 'Imported');
    } catch (importError) {
      setError(importError instanceof Error ? importError.message : 'CSV 导入失败。');
    }
  };

  const addComment = async () => {
    if (!commentBody.trim()) return;
    try {
      await api.addComment(commentBody.trim(), { cellRef: selectedCell });
      setCommentBody('');
      setShowComment(false);
    } catch (commentError) {
      setError(commentError instanceof Error ? commentError.message : '无法添加评论。');
    }
  };

  const displayedValue = (reference: string): string => {
    if (!activeSheet) return '';
    const cell = activeSheet.cells[reference];
    if (!isFormulaCell(cell)) return rawCellValue(activeSheet, reference);
    const match = reference.match(/^([A-Z]+)(\d+)$/);
    if (!match) return cellInputValue(cell?.value);
    let column = 0;
    for (const character of match[1]) column = column * 26 + character.charCodeAt(0) - 64;
    const row = Number(match[2]);
    return evaluated[activeSheet.name]?.[row - 1]?.[column - 1] ?? cellInputValue(cell?.value);
  };

  if (loading && !workbook) {
    return <div className="flex h-full items-center justify-center text-sm text-[var(--as-muted)]">正在加载工作簿…</div>;
  }

  if (!workbook || !activeSheet) {
    return (
      <div className="flex h-full flex-col items-center justify-center gap-3 p-8 text-center">
        <AlertCircle className="h-7 w-7 text-[var(--as-muted)]" />
        <p className="text-sm text-[var(--as-muted)]">{error || '这个工作簿是空的。'}</p>
        <button type="button" className={buttonClass} onClick={() => void load()}>重试</button>
      </div>
    );
  }

  return (
    <section className="relative flex h-full min-h-0 w-full flex-col bg-[var(--as-bg)] text-[var(--as-ink)]" aria-label={`${artifact.title} 表格编辑器`}>
      <header className="flex flex-wrap items-center gap-2 border-b border-[var(--as-line)] bg-[var(--as-surface)] px-3 py-2">
        <div className="mr-2 flex items-center gap-2 text-sm font-semibold">
          <FileSpreadsheet className="h-4 w-4 text-[var(--as-accent)]" />
          <span className="max-w-56 truncate">{workbook.name || artifact.title}</span>
        </div>
        <div className="flex items-center gap-1.5">
          <button type="button" className={buttonClass} onClick={() => setShowImport(true)}><Upload className="h-3.5 w-3.5" />导入 CSV</button>
          <button type="button" className={buttonClass} onClick={() => setShowChart(true)}><BarChart3 className="h-3.5 w-3.5" />图表预览</button>
          <button type="button" className={buttonClass} onClick={() => setShowComment(true)}><MessageSquare className="h-3.5 w-3.5" />评论 {selectedCell}</button>
        </div>
        <div className="ml-auto flex items-center gap-1.5">
          <span className={`mr-1 inline-flex items-center gap-1 text-[11px] ${saveState === 'error' ? 'text-[var(--as-err)]' : 'text-[var(--as-muted)]'}`} role="status">
            {saveState === 'saving' ? '正在保存…' : saveState === 'error' ? '保存失败' : <><CheckCircle2 className="h-3 w-3" />已保存</>}
          </span>
          <button type="button" className={buttonClass} onClick={() => onOpenExport('xlsx')}><Download className="h-3.5 w-3.5" />XLSX</button>
          <button type="button" className={buttonClass} onClick={() => onOpenExport('csv')}><Download className="h-3.5 w-3.5" />CSV</button>
        </div>
      </header>

      {error && <div className="border-b border-[var(--as-line)] bg-[var(--as-err-soft)] px-3 py-2 text-xs text-[var(--as-err)]">{error}</div>}

      <div className="flex items-center gap-2 border-b border-[var(--as-line)] bg-[var(--as-surface)] px-3 py-1.5">
        <span className="flex h-8 w-12 shrink-0 items-center justify-center rounded border border-[var(--as-line)] bg-[var(--as-surface-2)] font-mono text-xs text-[var(--as-muted)]">{selectedCell}</span>
        <span className="font-serif text-lg italic text-[var(--as-muted)]">fx</span>
        <input
          className={`${inputClass} font-mono`}
          aria-label="公式栏"
          value={formulaDraft}
          onChange={(event) => setFormulaDraft(event.target.value)}
          onBlur={() => commitCell(selectedCell, formulaDraft)}
          onKeyDown={(event) => {
            if (event.key === 'Enter') {
              event.preventDefault();
              commitCell(selectedCell, formulaDraft);
              moveSelection(selectedCell, 1, 0);
            }
            if (event.key === 'Escape') {
              setFormulaDraft(cellFormula(activeSheet.cells[selectedCell]) || rawCellValue(activeSheet, selectedCell));
              event.currentTarget.blur();
            }
          }}
        />
        <button type="button" className={buttonClass} onClick={() => setDimensions((current) => ({ ...current, rows: current.rows + 1 }))}><Rows3 className="h-3.5 w-3.5" />添加行</button>
        <button type="button" className={buttonClass} onClick={() => setDimensions((current) => ({ ...current, columns: current.columns + 1 }))}><Columns3 className="h-3.5 w-3.5" />添加列</button>
      </div>

      <div className="min-h-0 flex-1 overflow-auto">
        <table className="border-separate border-spacing-0 text-xs" role="grid" aria-label={`${activeSheet.name} 单元格`}>
          <thead>
            <tr>
              <th className="sticky left-0 top-0 z-20 h-8 w-12 border border-[var(--as-line)] bg-[var(--as-surface-2)]" />
              {Array.from({ length: dimensions.columns }, (_, index) => (
                <th key={index} className={`sticky top-0 z-10 h-8 min-w-24 border border-[var(--as-line)] px-2 text-center font-medium ${columnName(index + 1) === selectedCell.replace(/\d+$/, '') ? 'bg-[var(--as-accent)] text-[var(--as-on-accent)]' : 'bg-[var(--as-surface-2)] text-[var(--as-muted)]'}`}>
                  {columnName(index + 1)}
                </th>
              ))}
            </tr>
          </thead>
          <tbody>
            {Array.from({ length: dimensions.rows }, (_, rowIndex) => {
              const row = rowIndex + 1;
              return (
                <tr key={row}>
                  <th className={`sticky left-0 z-10 h-8 min-w-12 border border-[var(--as-line)] px-1 text-center font-normal ${String(row) === selectedCell.replace(/^[A-Z]+/, '') ? 'bg-[var(--as-accent)] text-[var(--as-on-accent)]' : 'bg-[var(--as-surface-2)] text-[var(--as-muted)]'}`}>{row}</th>
                  {Array.from({ length: dimensions.columns }, (_, columnIndex) => {
                    const reference = formatCellRef(row, columnIndex + 1);
                    const selected = reference === selectedCell;
                    const commentCount = comments.filter((comment) => comment.anchor?.cellRef === reference).length;
                    return (
                      <td key={reference} className={`relative h-8 min-w-24 border border-[var(--as-line)] p-0 ${selected ? 'bg-[color-mix(in_srgb,var(--as-accent)_12%,transparent)]' : 'bg-[var(--as-surface)]'}`}>
                        {editingCell === reference ? (
                          <input
                            autoFocus
                            className="absolute inset-0 z-10 border-2 border-[var(--as-accent)] bg-[var(--as-bg)] px-2 font-mono text-xs text-[var(--as-ink)] outline-none"
                            aria-label={`编辑 ${reference}`}
                            value={cellDraft}
                            onChange={(event) => setCellDraft(event.target.value)}
                            onBlur={() => commitCell(reference, cellDraft)}
                            onKeyDown={(event) => {
                              if (event.key === 'Enter') {
                                event.preventDefault();
                                commitCell(reference, cellDraft);
                                moveSelection(reference, 1, 0);
                              } else if (event.key === 'Tab') {
                                event.preventDefault();
                                commitCell(reference, cellDraft);
                                moveSelection(reference, 0, event.shiftKey ? -1 : 1);
                              } else if (event.key === 'Escape') {
                                setEditingCell(null);
                              }
                            }}
                          />
                        ) : (
                          <button
                            ref={(node) => { cellButtons.current[reference] = node; }}
                            type="button"
                            role="gridcell"
                            aria-selected={selected}
                            aria-label={`${reference}: ${displayedValue(reference) || '空'}`}
                            className="relative flex h-8 w-full items-center gap-1 overflow-hidden px-2 text-left hover:bg-[var(--as-surface-2)] focus-visible:z-10 focus-visible:outline focus-visible:outline-2 focus-visible:outline-[var(--as-accent)]"
                            onClick={() => setSelectedCell(reference)}
                            onDoubleClick={() => {
                              setSelectedCell(reference);
                              setCellDraft(cellFormula(activeSheet.cells[reference]) || rawCellValue(activeSheet, reference));
                              setEditingCell(reference);
                            }}
                            onKeyDown={(event) => {
                              if (event.key === 'ArrowUp') { event.preventDefault(); moveSelection(reference, -1, 0); }
                              else if (event.key === 'ArrowDown' || event.key === 'Enter') { event.preventDefault(); moveSelection(reference, 1, 0); }
                              else if (event.key === 'ArrowLeft') { event.preventDefault(); moveSelection(reference, 0, -1); }
                              else if (event.key === 'ArrowRight' || event.key === 'Tab') { event.preventDefault(); moveSelection(reference, 0, event.shiftKey ? -1 : 1); }
                              else if (event.key === 'F2' || (event.key.length === 1 && !event.metaKey && !event.ctrlKey)) {
                                event.preventDefault();
                                setCellDraft(cellFormula(activeSheet.cells[reference]) || rawCellValue(activeSheet, reference));
                                setEditingCell(reference);
                              }
                            }}
                          >
                            <span className={`truncate ${isFormulaCell(activeSheet.cells[reference]) ? 'font-mono text-[var(--as-accent)]' : ''}`}>{displayedValue(reference)}</span>
                            {commentCount > 0 && <span className="ml-auto rounded-full bg-[var(--as-accent)] px-1.5 text-[10px] font-semibold text-[var(--as-on-accent)]">{commentCount}</span>}
                          </button>
                        )}
                      </td>
                    );
                  })}
                </tr>
              );
            })}
          </tbody>
        </table>
      </div>

      <footer className="flex items-center gap-1 overflow-x-auto border-t border-[var(--as-line)] bg-[var(--as-surface)] px-2 py-1.5">
        {workbook.sheets.map((sheet) => (
          <button
            type="button"
            key={sheet.id}
            className={`whitespace-nowrap rounded-md px-3 py-1.5 text-xs font-medium ${sheet.id === activeSheet.id ? 'bg-[var(--as-accent)] text-[var(--as-on-accent)]' : 'text-[var(--as-muted)] hover:bg-[var(--as-surface-2)] hover:text-[var(--as-ink)]'}`}
            onClick={() => switchSheet(sheet.id)}
          >
            {sheet.name}
          </button>
        ))}
        <button type="button" className={iconButtonClass} aria-label="添加工作表" onClick={addSheet}><Plus className="h-4 w-4" /></button>
        <span className="ml-auto whitespace-nowrap px-2 text-[11px] text-[var(--as-muted)]">{dimensions.rows} 行 × {dimensions.columns} 列</span>
      </footer>

      {showChart && <SheetChart workbook={workbook} sheet={activeSheet} evaluated={evaluated} theme={theme} onClose={() => setShowChart(false)} />}

      {showImport && (
        <Modal title="导入 CSV" onClose={() => setShowImport(false)}>
          <label className="mb-1 block text-xs font-medium text-[var(--as-muted)]">工作表名称</label>
          <input className={`${inputClass} mb-3`} value={importName} onChange={(event) => setImportName(event.target.value)} />
          <label className="mb-1 block text-xs font-medium text-[var(--as-muted)]">CSV 内容</label>
          <textarea className={`${inputClass} h-48 resize-y font-mono`} value={importText} onChange={(event) => setImportText(event.target.value)} placeholder={'name,value\nAlpha,42'} />
          <div className="mt-3 flex items-center justify-between gap-3">
            <label className={buttonClass + ' cursor-pointer'}>
              <Upload className="h-3.5 w-3.5" />选择文件
              <input type="file" accept=".csv,text/csv" className="hidden" onChange={async (event) => {
                const file = event.target.files?.[0];
                if (file) {
                  setImportText(await file.text());
                  if (!importName.trim() || importName === 'Imported') setImportName(file.name.replace(/\.csv$/i, ''));
                }
              }} />
            </label>
            <div className="flex gap-2">
              <button type="button" className={buttonClass} onClick={() => setShowImport(false)}>取消</button>
              <button type="button" className={buttonClass + ' border-[var(--as-accent)]! bg-[var(--as-accent)]! text-[var(--as-on-accent)]! hover:opacity-90'} disabled={!importText.trim()} onClick={() => void importCSV()}>导入</button>
            </div>
          </div>
        </Modal>
      )}

      {showComment && (
        <Modal title={`评论 ${selectedCell}`} onClose={() => setShowComment(false)}>
          <textarea autoFocus className={`${inputClass} h-32 resize-y`} value={commentBody} onChange={(event) => setCommentBody(event.target.value)} placeholder="这个单元格需要怎么改？" />
          <div className="mt-3 flex justify-end gap-2">
            <button type="button" className={buttonClass} onClick={() => setShowComment(false)}>取消</button>
            <button type="button" className={buttonClass + ' border-[var(--as-accent)]! bg-[var(--as-accent)]! text-[var(--as-on-accent)]! hover:opacity-90'} disabled={!commentBody.trim()} onClick={() => void addComment()}>添加评论</button>
          </div>
        </Modal>
      )}
    </section>
  );
}

function Modal({ title, children, onClose }: { title: string; children: ReactNode; onClose: () => void }) {
  return (
    <div className="absolute inset-0 z-50 flex items-center justify-center bg-[var(--as-backdrop)] p-4" role="presentation" onMouseDown={(event) => { if (event.target === event.currentTarget) onClose(); }}>
      <section className="w-full max-w-lg rounded-xl border border-[var(--as-line)] bg-[var(--as-surface)] p-4 shadow-2xl" role="dialog" aria-modal="true" aria-label={title}>
        <header className="mb-3 flex items-center justify-between">
          <h2 className="text-sm font-semibold">{title}</h2>
          <button type="button" className={iconButtonClass} aria-label="关闭" onClick={onClose}><X className="h-4 w-4" /></button>
        </header>
        {children}
      </section>
    </div>
  );
}

interface DetectedChart {
  labels: string[];
  series: Array<{ name: string; values: number[] }>;
}

function detectChartData(sheet: SheetRecord, evaluated: Evaluation): DetectedChart {
  const dimensions = workbookDimensions({ version: 1, sheets: [sheet] });
  const rows = Array.from({ length: dimensions.rows }, (_, rowIndex) => (
    Array.from({ length: dimensions.columns }, (_, columnIndex) => {
      const reference = formatCellRef(rowIndex + 1, columnIndex + 1);
      return evaluated[sheet.name]?.[rowIndex]?.[columnIndex] ?? rawCellValue(sheet, reference);
    })
  ));
  const sample = rows.slice(1).flat().filter((value) => value.trim() !== '');
  const numeric = (value: string) => value.trim() !== '' && Number.isFinite(Number(value));
  const numericRatio = sample.length ? sample.filter(numeric).length / sample.length : 0;
  const hasHeader = rows[0]?.some((value) => value.trim() !== '') && numericRatio < 0.8;
  const dataRows = hasHeader ? rows.slice(1) : rows;
  const headers = hasHeader ? rows[0].map((value, index) => value || columnName(index + 1)) : Array.from({ length: dimensions.columns }, (_, index) => columnName(index + 1));
  const numericColumns = headers.map((_, index) => dataRows.map((row) => row[index] ?? '').filter((value) => value.trim() !== '')).filter((values) => values.length > 0 && values.filter(numeric).length / values.length >= 0.6);
  const labelColumn = headers.findIndex((_, index) => !numericColumns[index]);
  const safeLabelColumn = labelColumn >= 0 ? labelColumn : 0;
  const labels = dataRows.map((row, index) => row[safeLabelColumn] || `Row ${index + 1}`);
  const series = headers.flatMap((name, index) => {
    if (index === safeLabelColumn || !numericColumns[index]) return [];
    const values = dataRows.map((row) => Number(row[index]));
    return values.every((value) => Number.isFinite(value)) ? [{ name, values }] : [];
  });
  return { labels, series };
}

function SheetChart({ workbook, sheet, evaluated, theme, onClose }: { workbook: WorkbookRecord; sheet: SheetRecord; evaluated: Evaluation; theme: 'dark' | 'light'; onClose: () => void }) {
  const container = useRef<HTMLDivElement>(null);
  const chart = useRef<echarts.ECharts | null>(null);
  const [type, setType] = useState<'bar' | 'line'>('bar');
  const data = useMemo(() => detectChartData(sheet, evaluated), [evaluated, sheet]);

  useEffect(() => {
    if (!container.current) return;
    const instance = echarts.init(container.current);
    chart.current = instance;
    const observer = new ResizeObserver(() => instance.resize());
    observer.observe(container.current);
    return () => {
      observer.disconnect();
      instance.dispose();
      chart.current = null;
    };
  }, []);

  useEffect(() => {
    const ink = theme === 'dark' ? '#eef1f7' : '#151922';
    const muted = theme === 'dark' ? '#8a93a3' : '#626a7a';
    chart.current?.setOption({
      animation: false,
      color: theme === 'dark' ? ['#5b8cff', '#34c77b', '#e5a93c', '#ef5d5d', '#4fb3d9'] : ['#3563e9', '#1d8150', '#b7791f', '#c03535', '#1f6a8a'],
      textStyle: { color: ink, fontFamily: 'Inter, ui-sans-serif, system-ui, sans-serif' },
      tooltip: { trigger: 'axis', backgroundColor: theme === 'dark' ? '#171a21' : '#ffffff', textStyle: { color: ink }, borderColor: theme === 'dark' ? '#363c48' : '#cfd3db' },
      legend: { top: 0, textStyle: { color: muted } },
      grid: { left: 48, right: 20, top: 42, bottom: 54, containLabel: true },
      xAxis: { type: 'category', data: data.labels, axisLabel: { color: muted }, axisLine: { lineStyle: { color: muted } } },
      yAxis: { type: 'value', axisLabel: { color: muted }, splitLine: { lineStyle: { color: theme === 'dark' ? '#262a33' : '#eef0f4' } } },
      series: data.series.map((entry) => ({ name: entry.name, type, data: entry.values, ...(type === 'line' ? { smooth: true, symbolSize: 5 } : {}) })),
    } satisfies echarts.EChartsOption, true);
  }, [data, theme, type]);

  return (
    <aside className="absolute inset-y-0 right-0 z-40 flex w-[min(560px,92vw)] flex-col border-l border-[var(--as-line)] bg-[var(--as-surface)] shadow-2xl" aria-label="图表预览">
      <header className="flex items-center gap-2 border-b border-[var(--as-line)] px-4 py-3">
        <BarChart3 className="h-4 w-4 text-[var(--as-accent)]" />
        <h2 className="text-sm font-semibold">图表预览</h2>
        <div className="ml-auto flex gap-1">
          {(['bar', 'line'] as const).map((entry) => <button type="button" key={entry} className={`${buttonClass} capitalize ${type === entry ? 'border-[var(--as-accent-line)]! bg-[var(--as-accent-soft)]! text-[var(--as-accent)]!' : ''}`} onClick={() => setType(entry)}>{entry === 'bar' ? '柱状图' : '折线图'}</button>)}
          <button type="button" className={iconButtonClass} aria-label="关闭图表预览" onClick={onClose}><X className="h-4 w-4" /></button>
        </div>
      </header>
      <div className="border-b border-[var(--as-line)] px-4 py-2 text-xs text-[var(--as-muted)]">
        {workbook.name} · {sheet.name} · {data.series.length} 个数值列
      </div>
      <div className="min-h-0 flex-1 p-3">
        <div className="relative h-[360px] w-full">
          <div ref={container} className="h-full w-full" />
          {data.series.length === 0 && <div className="absolute inset-0 flex items-center justify-center text-center text-sm text-[var(--as-muted)]">至少需要一个标签列和一个数值列才能生成图表。</div>}
        </div>
      </div>
    </aside>
  );
}
