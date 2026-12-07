# Motion Artifact Guide

## Entry

- Marker file: `db/film/meta.json` (`version`, `name`, `width`, `height`, `duration`, `fps`, `scenes[]`).
- Scene entries live under `project/scenes/scene-01.html` (and additional `project/scenes/*.html` files referenced by `scenes[].file`).

## Layout

- Every scene must be deterministic with respect to playback time so the workbench timeline scrubber and headless MP4/GIF exporter render identical frames.
- Implement `window.__STUDIO_SET_TIME__(seconds)` (or `window.__STUDIO_RENDER__(seconds)`, or listen for `CustomEvent('studio:time')`), which the preview bridge invokes when scrubbing or capturing frames.
- Drive transforms and opacity from the numeric `seconds` parameter rather than wall-clock `Date.now()` or uncontrolled `requestAnimationFrame` loops.
- Size scenes to fill the viewport cleanly (`min-height: 100dvh`, `overflow: hidden`) at the target aspect ratio (default 1920×1080).

## Design system

- `motion` supports project default design systems and auto-installs `project/tokens.css` and `project/design-system/tokens.css` on create.
- Link `<link rel="stylesheet" href="../tokens.css">` from `project/scenes/*.html`.
- Style backgrounds, typography, and accent graphics with CSS custom properties (`var(--color-background)`, `var(--color-foreground)`, `var(--color-primary)`, `var(--color-border)`, `var(--font-family)`) rather than raw hex/rgb/hsl literals.

## Checks

- When a design system is installed, every `project/scenes/*.html` file is checked for raw color literals (`ds.raw_color`), WCAG AA contrast (`contrast.below_aa`), and missing local assets (`design.missing_asset`).
- Export finished videos with `studio_export(format="mp4"|"gif", fps=30, duration_sec=3)`.

## Example

```html
<!doctype html>
<html lang="en">
<head>
  <meta charset="utf-8">
  <title>Product Intro</title>
  <link rel="stylesheet" href="../tokens.css">
  <style>
    :root { font-family: var(--font-family, system-ui, sans-serif); background: var(--color-background, Canvas); color: var(--color-foreground, CanvasText); }
    body { margin: 0; min-height: 100dvh; display: grid; place-items: center; overflow: hidden; }
    .bar { width: 28rem; height: 0.35rem; background: var(--color-border, currentColor); border-radius: 999px; overflow: hidden; }
    .bar span { display: block; width: 100%; height: 100%; background: var(--color-primary, AccentColor); transform-origin: left; transform: scaleX(0); }
  </style>
</head>
<body>
  <main><h1>Product Intro</h1><div class="bar"><span></span></div></main>
  <script>
    window.__STUDIO_SET_TIME__ = (seconds) => {
      const p = Math.max(0, Math.min(1, seconds / 3));
      document.querySelector('.bar span').style.transform = 'scaleX(' + p + ')';
    };
    window.__STUDIO_SET_TIME__(0);
  </script>
</body>
</html>
```
