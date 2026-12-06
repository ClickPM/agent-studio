export interface SheetCellRecord {
  value?: unknown;
  formula?: string;
  [key: string]: unknown;
}

export interface SheetRecord {
  id: string;
  name: string;
  cells: Record<string, SheetCellRecord>;
  [key: string]: unknown;
}

export interface WorkbookRecord {
  version?: number;
  name?: string;
  activeSheet?: string;
  sheets: SheetRecord[];
  cells?: Record<string, SheetCellRecord>;
  [key: string]: unknown;
}

export interface CellCoordinate {
  column: number;
  row: number;
}

export interface SheetDimensions {
  columns: number;
  rows: number;
}

export function isRecord(value: unknown): value is Record<string, unknown> {
  return typeof value === 'object' && value !== null && !Array.isArray(value);
}

export function columnName(column: number): string {
  if (!Number.isInteger(column) || column < 1) {
    throw new RangeError('Column numbers are 1-based positive integers.');
  }
  let value = column;
  let name = '';
  while (value > 0) {
    const remainder = (value - 1) % 26;
    name = String.fromCharCode(65 + remainder) + name;
    value = Math.floor((value - 1) / 26);
  }
  return name;
}

export function parseCellRef(reference: string): CellCoordinate | null {
  const candidate = reference.trim().split('!').pop()?.replace(/\$/g, '').toUpperCase();
  const match = candidate?.match(/^([A-Z]+)([1-9]\d*)$/);
  if (!candidate || !match) return null;
  let column = 0;
  for (const character of candidate.slice(0, candidate.length - match[2].length)) {
    column = column * 26 + character.charCodeAt(0) - 64;
  }
  const row = Number(match[2]);
  if (!Number.isSafeInteger(column) || !Number.isSafeInteger(row) || column < 1 || row < 1) {
    return null;
  }
  return { column, row };
}

export function formatCellRef(row: number, column: number): string {
  if (!Number.isInteger(row) || !Number.isInteger(column) || row < 1 || column < 1) {
    throw new RangeError('Cell coordinates are 1-based positive integers.');
  }
  return `${columnName(column)}${row}`;
}

/** Parse RFC-4180-style CSV, including escaped quotes and embedded newlines. */
export function parseCSV(input: string): string[][] {
  const text = input.replace(/^\uFEFF/, '');
  const rows: string[][] = [];
  let row: string[] = [];
  let field = '';
  let quoted = false;

  for (let index = 0; index < text.length; index += 1) {
    const character = text[index];
    if (quoted) {
      if (character === '"') {
        if (text[index + 1] === '"') {
          field += '"';
          index += 1;
        } else {
          quoted = false;
        }
      } else {
        field += character;
      }
      continue;
    }
    if (character === '"' && field.length === 0) {
      quoted = true;
    } else if (character === ',') {
      row.push(field);
      field = '';
    } else if (character === '\n' || character === '\r') {
      row.push(field);
      rows.push(row);
      row = [];
      field = '';
      if (character === '\r' && text[index + 1] === '\n') index += 1;
    } else {
      field += character;
    }
  }

  if (quoted) throw new Error('CSV contains an unterminated quoted field.');
  if (field.length > 0 || row.length > 0 || text.endsWith(',') || (text.length > 0 && rows.length === 0)) {
    row.push(field);
    rows.push(row);
  }
  return rows;
}

export function cellInputValue(value: unknown): string {
  if (value === null || value === undefined) return '';
  if (typeof value === 'string') return value;
  if (typeof value === 'number' || typeof value === 'boolean') return String(value);
  return JSON.stringify(value);
}

export function parseCellInput(input: string): string | number | boolean {
  const trimmed = input.trim();
  if (trimmed === '') return '';
  if (/^[+-]?(?:\d+\.?\d*|\.\d+)(?:e[+-]?\d+)?$/i.test(trimmed)) {
    const numeric = Number(trimmed);
    if (Number.isFinite(numeric)) return numeric;
  }
  if (/^(true|false)$/i.test(trimmed)) return trimmed.toLowerCase() === 'true';
  return input;
}

export function isFormulaCell(cell: SheetCellRecord | undefined): boolean {
  if (!cell) return false;
  return cell.type === 'formula' || Boolean(cell.formula?.trim()) || (typeof cell.value === 'string' && cell.value.trim().startsWith('='));
}

export function cellFormula(cell: SheetCellRecord | undefined): string {
  if (!cell) return '';
  const explicit = cell.formula?.trim();
  if (explicit) return explicit.startsWith('=') ? explicit : `=${explicit}`;
  if (typeof cell.value === 'string' && cell.value.trim()) {
    return cell.type === 'formula' || cell.value.trim().startsWith('=') ? `=${cell.value.trim().replace(/^=/, '')}` : '';
  }
  return '';
}

export function normalizeWorkbook(input: unknown): WorkbookRecord {
  const raw = isRecord(input) ? input : {};
  const metadata = Object.fromEntries(
    Object.entries(raw).filter(([key]) => !['sheets', 'cells', 'active', 'activeSheet'].includes(key)),
  );
  const topCells = isRecord(raw.cells) ? raw.cells : {};
  let sourceSheets: unknown[] = Array.isArray(raw.sheets) ? raw.sheets : [];

  if (sourceSheets.length === 0) {
    const namedSheets = Object.entries(raw)
      .filter(([key, value]) => !['version', 'name', 'title', 'styles', 'active', 'activeSheet', 'cells'].includes(key) && isRecord(value))
      .map(([name, value]) => ({ name, ...(isRecord(value) ? value : {}) }));
    if (namedSheets.length > 0) sourceSheets = namedSheets;
  }

  const activeName = typeof raw.activeSheet === 'string'
    ? raw.activeSheet
    : typeof raw.active === 'string'
      ? raw.active
      : '';

  const usedIds = new Set<string>();
  const sheets = sourceSheets.map((source, index) => {
    const sheet = isRecord(source) ? source : {};
    const fallbackName = `Sheet ${index + 1}`;
    const name = typeof sheet.name === 'string' && sheet.name.trim()
      ? sheet.name.trim()
      : typeof sheet.title === 'string' && sheet.title.trim()
        ? sheet.title.trim()
        : fallbackName;
    let id = typeof sheet.id === 'string' && sheet.id.trim() ? sheet.id.trim() : slugify(name) || `sheet-${index + 1}`;
    while (usedIds.has(id)) id = `${id}-${index + 1}`;
    usedIds.add(id);

    const ownCells = isRecord(sheet.cells) ? sheet.cells : {};
    const inheritedCells: Record<string, unknown> = sourceSheets.length === 1 ? { ...topCells } : {};
    if (sourceSheets.length > 1) {
      const isActive = name === activeName || id === activeName;
      for (const [key, value] of Object.entries(topCells)) {
        if (key.includes('!')) {
          const separator = key.lastIndexOf('!');
          const prefix = key.slice(0, separator).replace(/^'|'$/g, '');
          const reference = key.slice(separator + 1);
          if (prefix === name || prefix === id) inheritedCells[reference] = value;
        } else if (isRecord(value) && (key === name || key === id)) {
          Object.assign(inheritedCells, value);
        } else if (isActive && parseCellRef(key)) {
          inheritedCells[key] = value;
        }
      }
    }
    const cells: Record<string, SheetCellRecord> = {};
    for (const [reference, value] of Object.entries({ ...inheritedCells, ...ownCells })) {
      const normalizedReference = reference.includes('!') ? reference.split('!').pop() || reference : reference;
      cells[normalizedReference.toUpperCase()] = normalizeCell(value);
    }
    if (Array.isArray(sheet.rows)) {
      for (let rowIndex = 0; rowIndex < sheet.rows.length; rowIndex += 1) {
        const sourceRow = sheet.rows[rowIndex];
        if (!Array.isArray(sourceRow)) continue;
        for (let columnIndex = 0; columnIndex < sourceRow.length; columnIndex += 1) {
          const reference = formatCellRef(rowIndex + 1, columnIndex + 1);
          if (cells[reference] === undefined) cells[reference] = normalizeCell(sourceRow[columnIndex]);
        }
      }
    }
    const { cells: _cells, rows: _rows, ...rest } = sheet;
    return { ...rest, id, name, cells } satisfies SheetRecord;
  });

  if (sheets.length === 0) {
    sheets.push({ id: 'sheet-1', name: 'Sheet 1', cells: normalizeCells(topCells) });
  }

  const selected = sheets.find((sheet) => sheet.name === activeName)
    ?? sheets.find((sheet) => sheet.id === activeName)
    ?? sheets[0];
  return {
    ...metadata,
    version: typeof raw.version === 'number' ? raw.version : 1,
    name: typeof raw.name === 'string' ? raw.name : 'Workbook',
    activeSheet: selected.name,
    sheets,
    cells: sheets[0].cells,
  } satisfies WorkbookRecord;
}

export function serializeWorkbook(workbook: WorkbookRecord, activeSheetId?: string): WorkbookRecord {
  const active = workbook.sheets.find((sheet) => sheet.id === activeSheetId)
    ?? workbook.sheets.find((sheet) => sheet.name === workbook.activeSheet)
    ?? workbook.sheets[0];
  const { cells: _topCells, activeSheet: _activeSheet, ...metadata } = workbook;
  return {
    ...metadata,
    activeSheet: active?.name ?? 'Sheet 1',
    sheets: workbook.sheets.map(({ id, name, cells, ...rest }) => ({ ...rest, id, name, cells })),
    cells: active?.cells ?? {},
  };
}

export function normalizeCell(value: unknown): SheetCellRecord {
  if (isRecord(value)) {
    const cell: SheetCellRecord = {};
    for (const [key, entry] of Object.entries(value)) cell[key] = entry;
    return cell;
  }
  return { value };
}

function normalizeCells(cells: Record<string, unknown>): Record<string, SheetCellRecord> {
  return Object.fromEntries(Object.entries(cells).map(([reference, value]) => [reference.toUpperCase(), normalizeCell(value)]));
}

export function workbookDimensions(workbook: WorkbookRecord, minimumColumns = 12, minimumRows = 30): SheetDimensions {
  let columns = minimumColumns;
  let rows = minimumRows;
  for (const sheet of workbook.sheets) {
    for (const reference of Object.keys(sheet.cells)) {
      const coordinate = parseCellRef(reference);
      if (!coordinate) continue;
      columns = Math.max(columns, coordinate.column);
      rows = Math.max(rows, coordinate.row);
    }
  }
  return { columns, rows };
}

export function slugify(value: string): string {
  return value.trim().toLowerCase().replace(/[^a-z0-9]+/g, '-').replace(/^-+|-+$/g, '').slice(0, 48);
}
