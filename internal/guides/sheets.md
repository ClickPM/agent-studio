# Sheets Artifact Guide

## Entry

- Marker file and primary workbook: `sheet/sheet.json`.
- Declares `version`, `name`, `sheets[]` (`id`, `name`), and a `cells` map keyed by A1 cell references (`A1`, `B2`, `D4`).

## Layout

- Put column headers in row 1 and structured data rows beneath them.
- For calculated cells, provide both `value` (e.g. `"=SUM(D2:D3)"`) and `formula` (e.g. `"SUM(D2:D3)"`) so formula evaluation (`POST /sheets/eval`) and `xlsx` / `csv` exports stay accurate.
- Update individual cells or whole workbooks via `studio_data` or `studio_publish`; import tabular data via CSV when starting from external tables.

## Design system

- `sheets` uses structured spreadsheet JSON storage (`supportsDesignSystem: false`) and does not auto-install a project design system.
- Focus on clear headers, numeric types (plain numbers rather than currency-formatted strings for cells referenced by formulas), and clean formula ranges.

## Checks

- Validates workbook files on every publish or edit unless `check: false` is specified.
- Ensure `sheet/sheet.json` is valid JSON and formulas reference valid A1 cell coordinates without circular dependencies.

## Example

```json
{
  "version": 1,
  "name": "Quarterly Budget",
  "sheets": [{ "id": "sheet-01", "name": "Q1" }],
  "cells": {
    "A1": { "value": "Category" },
    "B1": { "value": "Planned" },
    "A2": { "value": "Infrastructure" },
    "B2": { "value": 4200 },
    "A3": { "value": "Total" },
    "B3": { "value": "=SUM(B2:B2)", "formula": "SUM(B2:B2)" }
  }
}
```
