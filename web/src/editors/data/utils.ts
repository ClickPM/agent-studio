export interface DatasetRecord {
  version: number;
  name: string;
  provenance: string;
  columns: string[];
  rows: Array<Record<string, unknown>>;
  [key: string]: unknown;
}

export interface DashboardMeta {
  version: number;
  name: string;
  datasets: string[];
  refresh: string;
  [key: string]: unknown;
}

export interface NumericSummary {
  column: string;
  count: number;
  sum: number;
  mean: number;
  min: number;
  max: number;
}

export interface DatasetKPIs {
  rowCount: number;
  columnCount: number;
  numericColumns: NumericSummary[];
}

export function isRecord(value: unknown): value is Record<string, unknown> {
  return typeof value === 'object' && value !== null && !Array.isArray(value);
}

function parseCSVRows(input: string): string[][] {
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
    } else if (character === '"' && field.length === 0) {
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
  return rows.filter((entry) => entry.some((value) => value.trim() !== ''));
}

function inferValue(value: string): unknown {
  const trimmed = value.trim();
  if (trimmed === '') return '';
  if (/^[+-]?(?:\d+\.?\d*|\.\d+)(?:e[+-]?\d+)?$/i.test(trimmed)) {
    const numeric = Number(trimmed);
    if (Number.isFinite(numeric)) return numeric;
  }
  if (/^(true|false)$/i.test(trimmed)) return trimmed.toLowerCase() === 'true';
  if (/^null$/i.test(trimmed)) return null;
  return value;
}

function uniqueColumns(columns: string[]): string[] {
  const seen = new Map<string, number>();
  return columns.map((column, index) => {
    const base = column.trim() || `column_${index + 1}`;
    const count = (seen.get(base) ?? 0) + 1;
    seen.set(base, count);
    return count === 1 ? base : `${base}_${count}`;
  });
}

export function datasetFromCSV(input: string, name = 'dataset', provenance = ''): DatasetRecord {
  const records = parseCSVRows(input);
  if (records.length === 0) throw new Error('CSV input is empty.');
  const columns = uniqueColumns(records[0]);
  const rows = records.slice(1).map((record) => Object.fromEntries(columns.map((column, index) => [column, inferValue(record[index] ?? '')])));
  return { version: 1, name, provenance, columns, rows };
}

function rowsFromUnknown(value: unknown): Array<Record<string, unknown>> {
  if (!Array.isArray(value)) return [];
  return value.map((entry) => isRecord(entry) ? entry : { value: entry });
}

export function datasetFromJSON(input: string, name = 'dataset', provenance = ''): DatasetRecord {
  let parsed: unknown;
  try {
    parsed = JSON.parse(input);
  } catch (error) {
    throw new Error(`Invalid JSON: ${error instanceof Error ? error.message : 'parse error'}`);
  }

  let rows: Array<Record<string, unknown>> = [];
  let explicitColumns: string[] = [];
  if (Array.isArray(parsed)) {
    rows = rowsFromUnknown(parsed);
  } else if (isRecord(parsed)) {
    if (Array.isArray(parsed.rows)) rows = rowsFromUnknown(parsed.rows);
    else if (Array.isArray(parsed.data)) rows = rowsFromUnknown(parsed.data);
    else if (Array.isArray(parsed.datasets) && parsed.datasets.length === 1 && isRecord(parsed.datasets[0])) {
      rows = rowsFromUnknown(parsed.datasets[0].rows ?? parsed.datasets[0].data);
    } else {
      const values = Object.values(parsed);
      if (values.length > 0 && values.every(Array.isArray) && values.every((entry) => (entry as unknown[]).length === (values[0] as unknown[]).length)) {
        const columns = Object.keys(parsed);
        const length = (values[0] as unknown[]).length;
        rows = Array.from({ length }, (_, rowIndex) => Object.fromEntries(columns.map((column) => [column, (parsed[column] as unknown[])[rowIndex]])));
      } else {
        rows = [parsed];
      }
    }
    if (Array.isArray(parsed.columns)) explicitColumns = parsed.columns.filter((column): column is string => typeof column === 'string');
  }

  if (rows.length === 0) throw new Error('JSON does not contain any data rows.');
  const inferred = [...new Set(rows.flatMap((row) => Object.keys(row)))];
  const columns = uniqueColumns([...explicitColumns, ...inferred.filter((column) => !explicitColumns.includes(column))]);
  const normalizedRows = rows.map((row) => Object.fromEntries(columns.map((column) => [column, row[column] ?? null])));
  return {
    version: 1,
    name: typeof parsed === 'object' && parsed !== null && 'name' in parsed && typeof parsed.name === 'string' ? parsed.name : name,
    provenance: typeof parsed === 'object' && parsed !== null && 'provenance' in parsed && typeof parsed.provenance === 'string' ? parsed.provenance : provenance,
    columns,
    rows: normalizedRows,
  };
}

export function normalizeDataset(input: unknown, fallbackName: string): DatasetRecord {
  const raw = isRecord(input) ? input : {};
  const rows = Array.isArray(raw.rows)
    ? rowsFromUnknown(raw.rows)
    : Array.isArray(raw.data)
      ? rowsFromUnknown(raw.data)
      : [];
  const inferred = [...new Set(rows.flatMap((row) => Object.keys(row)))];
  const explicit = Array.isArray(raw.columns) ? raw.columns.filter((column): column is string => typeof column === 'string') : [];
  const columns = uniqueColumns([...explicit, ...inferred.filter((column) => !explicit.includes(column))]);
  return {
    ...raw,
    version: typeof raw.version === 'number' ? raw.version : 1,
    name: typeof raw.name === 'string' && raw.name.trim() ? raw.name : fallbackName,
    provenance: typeof raw.provenance === 'string' ? raw.provenance : '',
    columns,
    rows: rows.map((row) => Object.fromEntries(columns.map((column) => [column, row[column] ?? null]))),
  };
}

export function toNumeric(value: unknown): number | null {
  if (typeof value === 'number') return Number.isFinite(value) ? value : null;
  if (typeof value === 'string' && value.trim() !== '') {
    const numeric = Number(value);
    return Number.isFinite(numeric) ? numeric : null;
  }
  return null;
}

export function summarizeNumericColumn(column: string, values: unknown[]): NumericSummary {
  const numbers = values.map(toNumeric).filter((value): value is number => value !== null);
  const sum = numbers.reduce((total, value) => total + value, 0);
  const min = numbers.reduce((current, value) => Math.min(current, value), Number.POSITIVE_INFINITY);
  const max = numbers.reduce((current, value) => Math.max(current, value), Number.NEGATIVE_INFINITY);
  return {
    column,
    count: numbers.length,
    sum,
    mean: numbers.length ? sum / numbers.length : 0,
    min: numbers.length ? min : 0,
    max: numbers.length ? max : 0,
  };
}

export function computeDatasetKPIs(dataset: DatasetRecord): DatasetKPIs {
  return {
    rowCount: dataset.rows.length,
    columnCount: dataset.columns.length,
    numericColumns: dataset.columns
      .map((column) => summarizeNumericColumn(column, dataset.rows.map((row) => row[column])))
      .filter((summary) => summary.count > 0),
  };
}

export function datasetFileName(name: string): string {
  const cleaned = name.trim().replace(/\.json$/i, '').replace(/[^a-zA-Z0-9_-]+/g, '-').replace(/^-+|-+$/g, '');
  return `${cleaned || 'dataset'}.json`;
}
