# Page Artifact Guide

## Entry

- Primary entry HTML: `index.html` (additional standalone views can be added as `*.html`).
- Required capability manifest: `.artifact.json` declaring `version`, `name`, `type: "page"`, and `capabilities` (for example `["dom", "javascript"]`).

## Layout

- Keep stylesheets, scripts, and images inside the artifact tree using relative URLs (e.g. `styles.css`, `assets/hero.svg`).
- Pages render inside a sandboxed opaque-origin iframe (`CSP: sandbox allow-scripts allow-forms allow-modals allow-popups allow-downloads` without `allow-same-origin`).
- Because the preview origin is opaque, browser storage APIs (`localStorage`, `sessionStorage`, `IndexedDB`) are unavailable; keep state in memory or persist structured data via `studio_data`.

## Design system

- `page` supports project default design systems (`supportsDesignSystem: true`) and auto-installs `project/tokens.css` and `project/design-system/tokens.css` in v1 when created inside a project with a default design system.
- Link `<link rel="stylesheet" href="project/tokens.css">` in `index.html`.
- Use semantic CSS custom properties (`var(--color-background)`, `var(--color-foreground)`, `var(--color-primary)`, `var(--color-muted)`, `var(--color-border)`, `var(--font-family)`, `var(--spacing-md)`, `var(--radius-md)`) instead of raw hex/rgb/hsl color literals.

## Checks

- Validates `.artifact.json` presence, JSON syntax, and allowed capability names (`page.missing_manifest`, `page.invalid_manifest`, `page.invalid_capabilities`, `page.unknown_capability`).
- Emits a `page.local_storage` warning whenever `.artifact.json` declares `"local-storage"`.
- When a design system is installed, every `*.html` file is checked for raw color literals (`ds.raw_color`), WCAG AA contrast (`contrast.below_aa`), and missing local `<link>`/`<script>`/`<img>` assets (`design.missing_asset`).

## Example

```html
<!doctype html>
<html lang="en">
<head>
  <meta charset="utf-8">
  <meta name="viewport" content="width=device-width, initial-scale=1">
  <title>Interactive Page</title>
  <link rel="stylesheet" href="project/tokens.css">
  <style>
    :root { font-family: var(--font-family, system-ui, sans-serif); color: var(--color-foreground, CanvasText); background: var(--color-background, Canvas); }
    body { margin: 0; min-height: 100dvh; display: grid; place-items: center; padding: var(--spacing-xl, 2rem); }
    p { color: var(--color-muted, GrayText); }
  </style>
</head>
<body>
  <main>
    <h1>Interactive Page</h1>
    <p>Sandboxed HTML using design-system tokens.</p>
  </main>
</body>
</html>
```
