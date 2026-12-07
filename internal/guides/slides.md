# Slides Artifact Guide

## Entry

- Marker file: `project/deck.json`, listing slides (`id`, `title`, `file`) and deck dimensions (default 1280×720, 16:9).
- Slide files live under `project/slides/slide-01.dc.html`, `project/slides/slide-02.dc.html`, and so on.
- Shared `.dc.html` runtime lives at `project/support.js` (referenced as `../support.js` from each slide).

## Layout

- Keep every slide self-contained inside `<x-dc>...</x-dc>` with a single clear visual focus sized for 16:9 (`min-height: 100dvh`, generous padding, large readable typography).
- Avoid fixed `100vh` / `h-screen`; use `100dvh` so slides render cleanly across preview viewports and PDF/PPTX exports.
- Register every new slide file in `project/deck.json` in presentation order.

## Design system

- `slides` supports project default design systems and auto-installs `project/tokens.css` and `project/design-system/tokens.css` on create.
- Link `<link rel="stylesheet" href="../tokens.css">` from `project/slides/*.dc.html`.
- Use token custom properties (`var(--color-background)`, `var(--color-foreground)`, `var(--color-primary)`, `var(--color-muted)`, `var(--font-family)`) rather than hardcoded hex or rgb literals.

## Checks

- Validates `.dc.html` templates (`dc.*`) across all slides in `project/slides/`.
- When a design system is installed, flags raw colors (`ds.raw_color`) and low-contrast combinations (`contrast.below_aa`).
- Flags missing local stylesheet/script/image assets (`design.missing_asset`) and baseline issues (`baseline.fixed_viewport`, `baseline.img_alt`, `baseline.button_label`, `baseline.layout_animation`, `baseline.slow_transition`, `baseline.unrequested_gradient`).

## Example

```html
<!doctype html>
<html lang="en">
<head>
  <meta charset="utf-8">
  <title>Q3 Highlights</title>
  <link rel="stylesheet" href="../tokens.css">
  <script src="../support.js"></script>
</head>
<body>
  <x-dc>
    <main class="slide">
      <p class="kicker">Quarterly Review</p>
      <h1>{{ title }}</h1>
      <p class="subtitle">Revenue grew 34% year over year.</p>
    </main>
  </x-dc>
  <script type="text/x-dc" data-dc-script data-props='{"title":"Q3 Highlights"}'></script>
  <style>
    :root { font-family: var(--font-family, system-ui, sans-serif); background: var(--color-background, Canvas); color: var(--color-foreground, CanvasText); }
    body { margin: 0; min-height: 100dvh; }
    .slide { min-height: 100dvh; padding: 8vw; display: grid; align-content: center; gap: 2rem; }
    .kicker { color: var(--color-primary, AccentColor); font-weight: 700; margin: 0; }
    .subtitle { color: var(--color-muted, GrayText); font-size: 1.5rem; margin: 0; }
  </style>
</body>
</html>
```
