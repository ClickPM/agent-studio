# Design Artifact Guide

## Entry

- Marker file: `project/canvas.json`, listing artboards (`id`, `name`, `width`, `height`, `file`).
- Default artboard entry: `project/home.dc.html` (additional screens live alongside it as `project/<screen>.dc.html`).
- Runtime helper: `project/support.js` provides `<x-dc>` interpolation (`{{ prop }}`) and `[data-goto]` artboard navigation without `eval`.

## Layout

- Wrap component markup in `<x-dc>...</x-dc>` and bind template props with `<script type="text/x-dc" data-dc-script data-props='{...}'></script>`.
- Organize screens with `[data-artboard="<id>"]` sections and connect interactive flows with `data-goto="<id>"`.
- Use responsive units (`100dvh`, `clamp()`, CSS Grid/Flexbox); avoid fixed `100vh` / `h-screen`.
- Keep all local stylesheets, scripts, and images inside `project/` using relative paths.

## Design system

- `design` supports project default design systems and auto-installs them into `project/tokens.css` and `project/design-system/tokens.css` on create.
- Link `<link rel="stylesheet" href="./tokens.css">` in each `project/*.dc.html` file.
- Style surfaces, text, borders, typography, and spacing with token variables: `var(--color-background)`, `var(--color-foreground)`, `var(--color-primary)`, `var(--color-muted)`, `var(--color-border)`, `var(--font-family)`, `var(--spacing-md)`, `var(--radius-md)`.
- Avoid raw hex/rgb/hsl color literals when a design system is installed (or explicitly allowlist intentional exceptions in `_ds_conformance.json`).

## Checks

- `.dc.html` syntax and interpolation validation (`dc.*`, including `dc.missing_support_script` and `dc.invalid_hole`).
- Installed design-system checks: raw color literals (`ds.raw_color`) and WCAG AA contrast (`contrast.below_aa`).
- Missing local asset checks (`design.missing_asset`) for `<link>`, `<script>`, and `<img>` references.
- Baseline quality checks: `baseline.layout_animation`, `baseline.slow_transition` (>200ms without `data-motion-intentional`), `baseline.unrequested_gradient`, `baseline.fixed_viewport`, `baseline.img_alt`, and `baseline.button_label`.

## Example

```html
<!doctype html>
<html lang="en">
<head>
  <meta charset="utf-8">
  <meta name="viewport" content="width=device-width, initial-scale=1">
  <title>Launch Hero</title>
  <link rel="stylesheet" href="./tokens.css">
  <script src="./support.js"></script>
</head>
<body>
  <x-dc>
    <main class="canvas">
      <section data-artboard="home">
        <h1>{{ title }}</h1>
        <p>Token-styled artboard ready for export.</p>
      </section>
    </main>
  </x-dc>
  <script type="text/x-dc" data-dc-script data-props='{"title":"Launch Hero"}'></script>
  <style>
    :root { font-family: var(--font-family, system-ui, sans-serif); background: var(--color-background, Canvas); color: var(--color-foreground, CanvasText); }
    body { margin: 0; min-height: 100dvh; }
    .canvas { max-width: 72rem; margin: 0 auto; padding: var(--spacing-xl, 2rem); }
  </style>
</body>
</html>
```
