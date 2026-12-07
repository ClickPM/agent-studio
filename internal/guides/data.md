# Data Artifact Guide

## Entry

- Marker file: `db/dash/meta.json` (`version`, `name`, `datasets[]`, `refresh`).
- Datasets live under `db/dash/datasets/<name>.json` (`version`, `name`, `provenance`, `columns[]`, `rows[]`).
- Dashboard view entry: `project/dashboard.html` (additional views can live as `project/*.html`).

## Layout

- Fetch dataset JSON files over relative URLs from `project/dashboard.html` (for example `fetch('../db/dash/datasets/sample.json')`), which resolves cleanly on the content origin.
- Keep scripts self-contained and compatible with the sandboxed opaque-origin preview (`CSP: sandbox`; no `localStorage`, `sessionStorage`, or `IndexedDB`).
- Render clear KPI summaries, tables, or SVG/Canvas charts with responsive layout and accessible labels.

## Design system

- `data` supports project default design systems and auto-installs `project/tokens.css` and `project/design-system/tokens.css` on create.
- Link `<link rel="stylesheet" href="./tokens.css">` in `project/dashboard.html` (and any other `project/*.html` views).
- Use CSS custom properties (`var(--color-background)`, `var(--color-foreground)`, `var(--color-primary)`, `var(--color-muted)`, `var(--color-border)`, `var(--font-family)`, `var(--spacing-md)`, `var(--radius-md)`) instead of raw hex/rgb/hsl color literals.

## Checks

- When a design system is installed, every `project/*.html` entry is checked for raw color literals (`ds.raw_color`), WCAG AA contrast (`contrast.below_aa`), and missing local assets (`design.missing_asset`).
- Publish or update datasets with `studio_data` or `studio_publish` and verify zero errors in returned diagnostics.

## Example

```html
<!doctype html>
<html lang="en">
<head>
  <meta charset="utf-8">
  <meta name="viewport" content="width=device-width, initial-scale=1">
  <title>KPI Dashboard</title>
  <link rel="stylesheet" href="./tokens.css">
  <style>
    :root { font-family: var(--font-family, system-ui, sans-serif); color: var(--color-foreground, CanvasText); background: var(--color-background, Canvas); }
    body { margin: 0; padding: var(--spacing-xl, 2rem); }
    .card { border: 1px solid var(--color-border, currentColor); border-radius: var(--radius-md, 0.5rem); padding: var(--spacing-lg, 1.5rem); }
    strong { display: block; font-size: 2.5rem; color: var(--color-primary, AccentColor); }
  </style>
</head>
<body>
  <main class="card">
    <h1>KPI Dashboard</h1>
    <strong id="total">0</strong>
  </main>
  <script type="module">
    const res = await fetch('../db/dash/datasets/sample.json');
    const data = await res.json();
    document.getElementById('total').textContent = String(data.rows.reduce((sum, r) => sum + r.value, 0));
  </script>
</body>
</html>
```
