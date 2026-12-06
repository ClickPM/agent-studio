import { describe, expect, it } from 'vitest';
import {
  computeDatasetKPIs,
  datasetFileName,
  datasetFromCSV,
  datasetFromJSON,
  normalizeDataset,
  summarizeNumericColumn,
  toNumeric,
} from './utils';

describe('dataset ingestion', () => {
  it('parses CSV headers, quoted values, and scalar types', () => {
    const dataset = datasetFromCSV('label,value,active,note\n"Alpha, A",42,true,"said ""hi"""\nBeta,7.5,false,\n', 'metrics', 'CSV upload');
    expect(dataset.columns).toEqual(['label', 'value', 'active', 'note']);
    expect(dataset.rows[0]).toEqual({ label: 'Alpha, A', value: 42, active: true, note: 'said "hi"' });
    expect(dataset.rows[1]).toEqual({ label: 'Beta', value: 7.5, active: false, note: '' });
    expect(dataset.provenance).toBe('CSV upload');
  });

  it('ingests JSON arrays and unions object keys', () => {
    const dataset = datasetFromJSON('[{"label":"Alpha","value":42},{"label":"Beta","other":true}]', 'metrics');
    expect(dataset.columns).toEqual(['label', 'value', 'other']);
    expect(dataset.rows[0].other).toBeNull();
    expect(dataset.rows[1].value).toBeNull();
  });

  it('accepts columnar JSON and canonical { columns, rows } documents', () => {
    const columnar = datasetFromJSON('{"label":["Alpha","Beta"],"value":[1,2]}');
    expect(columnar.rows).toEqual([{ label: 'Alpha', value: 1 }, { label: 'Beta', value: 2 }]);
    const canonical = datasetFromJSON('{"name":"canonical","columns":["value"],"rows":[{"value":3}]}');
    expect(canonical.name).toBe('canonical');
    expect(canonical.rows).toEqual([{ value: 3 }]);
  });

  it('rejects empty or malformed input', () => {
    expect(() => datasetFromCSV('')).toThrow(/empty/);
    expect(() => datasetFromJSON('{broken')).toThrow(/Invalid JSON/);
    expect(() => datasetFromJSON('[]')).toThrow(/rows/);
  });

  it('normalizes backend datasets and safe filenames', () => {
    const dataset = normalizeDataset({ name: 'Sales Q1', provenance: 'Warehouse', rows: [{ month: 'Jan', total: 12 }] }, 'fallback');
    expect(dataset.columns).toEqual(['month', 'total']);
    expect(datasetFileName('Sales Q1.json')).toBe('Sales-Q1.json');
  });
});

describe('KPI statistics', () => {
  it('recognizes finite numeric values only', () => {
    expect(toNumeric('12.5')).toBe(12.5);
    expect(toNumeric('')).toBeNull();
    expect(toNumeric('nope')).toBeNull();
    expect(toNumeric(Number.POSITIVE_INFINITY)).toBeNull();
  });

  it('computes count, sum, mean, min, and max', () => {
    expect(summarizeNumericColumn('value', [1, '2', null, 'invalid', 6])).toEqual({
      column: 'value',
      count: 3,
      sum: 9,
      mean: 3,
      min: 1,
      max: 6,
    });
  });

  it('computes dataset-level KPIs for numeric columns', () => {
    const dataset = datasetFromCSV('label,value,cost\nAlpha,10,2\nBeta,20,4\nGamma,30,6');
    const kpis = computeDatasetKPIs(dataset);
    expect(kpis.rowCount).toBe(3);
    expect(kpis.columnCount).toBe(3);
    expect(kpis.numericColumns.map((column) => column.column)).toEqual(['value', 'cost']);
    expect(kpis.numericColumns[0]).toMatchObject({ sum: 60, mean: 20, min: 10, max: 30 });
  });
});
