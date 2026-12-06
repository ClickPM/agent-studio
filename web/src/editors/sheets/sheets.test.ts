import { describe, expect, it } from 'vitest';
import {
  cellFormula,
  columnName,
  formatCellRef,
  isFormulaCell,
  normalizeWorkbook,
  parseCellRef,
  parseCSV,
  parseCellInput,
  serializeWorkbook,
  workbookDimensions,
} from './utils';

describe('spreadsheet cell references', () => {
  it('formats 1-based columns into Excel letters', () => {
    expect(columnName(1)).toBe('A');
    expect(columnName(26)).toBe('Z');
    expect(columnName(27)).toBe('AA');
    expect(columnName(52)).toBe('AZ');
    expect(columnName(53)).toBe('BA');
  });

  it('parses and formats references symmetrically', () => {
    expect(parseCellRef('A1')).toEqual({ column: 1, row: 1 });
    expect(parseCellRef('$ab$27')).toEqual({ column: 28, row: 27 });
    expect(parseCellRef('Sheet 1!C4')).toEqual({ column: 3, row: 4 });
    expect(parseCellRef('A0')).toBeNull();
    expect(parseCellRef('1A')).toBeNull();
    expect(parseCellRef('')).toBeNull();
    expect(formatCellRef(27, 28)).toBe('AB27');
  });

  it('recognizes exporter formula cells with an explicit type', () => {
    const cell = { type: 'formula', value: 'SUM(A1:A2)' };
    expect(isFormulaCell(cell)).toBe(true);
    expect(cellFormula(cell)).toBe('=SUM(A1:A2)');
  });

  it('rejects invalid coordinates', () => {
    expect(() => formatCellRef(0, 1)).toThrow(RangeError);
    expect(() => columnName(-1)).toThrow(RangeError);
  });
});

describe('CSV and cell input parsing', () => {
  it('parses quoted commas, escaped quotes, CRLF, and embedded newlines', () => {
    expect(parseCSV('name,note\r\nAlpha,"hello, world"\r\nBeta,"said ""hi""\nnext line"\r\n')).toEqual([
      ['name', 'note'],
      ['Alpha', 'hello, world'],
      ['Beta', 'said "hi"\nnext line'],
    ]);
  });

  it('keeps empty trailing fields without inventing a row for a final newline', () => {
    expect(parseCSV('a,b,\n')).toEqual([['a', 'b', '']]);
    expect(parseCSV('""')).toEqual([['']]);
    expect(parseCSV('')).toEqual([]);
  });

  it('rejects unterminated quotes', () => {
    expect(() => parseCSV('a,"unterminated')).toThrow(/unterminated/);
  });

  it('infers numbers and booleans while preserving ordinary text', () => {
    expect(parseCellInput('42')).toBe(42);
    expect(parseCellInput('-1.25e2')).toBe(-125);
    expect(parseCellInput('TRUE')).toBe(true);
    expect(parseCellInput('001')).toBe(1);
    expect(parseCellInput('hello')).toBe('hello');
  });
});

describe('workbook compatibility', () => {
  it('loads the scaffold top-level cells representation', () => {
    const workbook = normalizeWorkbook({
      version: 1,
      name: 'Budget',
      sheets: [{ id: 'sheet-01', name: 'Sheet 1' }],
      cells: { A1: { value: 'Item' }, B2: { value: '=A2*2', formula: 'A2*2' } },
    });
    expect(workbook.sheets).toHaveLength(1);
    expect(workbook.sheets[0].cells.A1).toEqual({ value: 'Item' });
    expect(workbook.sheets[0].cells.B2.formula).toBe('A2*2');
    expect(serializeWorkbook(workbook).sheets[0].cells.B2.formula).toBe('A2*2');
  });

  it('routes qualified top-level cells to the matching sheet', () => {
    const workbook = normalizeWorkbook({
      activeSheet: 'Second',
      sheets: [{ id: 'one', name: 'First' }, { id: 'two', name: 'Second' }],
      cells: {
        'First!A1': { value: 'first' },
        Second: { B2: { value: 42 } },
      },
    });
    expect(workbook.sheets[0].cells.A1).toEqual({ value: 'first' });
    expect(workbook.sheets[1].cells.B2).toEqual({ value: 42 });
  });

  it('loads per-sheet cells and imported row matrices', () => {
    const workbook = normalizeWorkbook({
      activeSheet: 'Second',
      sheets: [
        { id: 'one', name: 'First', cells: { A1: 'hello' } },
        { id: 'two', name: 'Second', rows: [['name', 'value'], ['Alpha', 42]] },
      ],
    });
    expect(workbook.activeSheet).toBe('Second');
    expect(workbook.sheets[0].cells.A1).toEqual({ value: 'hello' });
    expect(workbook.sheets[1].cells.B2).toEqual({ value: 42 });
    expect(workbookDimensions(workbook, 2, 2)).toEqual({ columns: 2, rows: 2 });
    expect(workbookDimensions(workbook)).toEqual({ columns: 12, rows: 30 });
  });
});
