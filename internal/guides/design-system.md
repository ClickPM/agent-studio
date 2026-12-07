# Design System Artifact Guide

## Entry

- Marker file: `project/design-system.json`.
- Source of truth: `project/tokens.json` containing named themes (`light`, `dark`, etc.) and `contrastPairs`.
- Generated outputs produced by `studio_design_system(action="generate")`: `project/tokens.css`, `project/manifest.json`, and `project/DESIGN.md`.

## Layout

- Structure `project/tokens.json` with top-level `name`, `version`, `themes`, and `contrastPairs`.
- Inside each theme, group tokens under `colors`, `typography`, `spacing`, `radii`, and `shadows`.
- Never hand-edit `project/tokens.css` or `project/DESIGN.md`; edit `project/tokens.json` (via `studio_publish`, `studio_edit`, or `studio_data`) and run `studio_design_system(action="generate")` so every downstream artifact stays in sync.

## Design system

- A `design-system` artifact is itself the source of tokens and does not install another design system.
- Attach it as a project default with `studio_project(action="update", project="<slug>", design_system_id="<id>")` so new `design`, `slides`, `page`, `data`, and `motion` artifacts in that project auto-install its latest version in v1.
- When tokens change, publish `project/tokens.json`, run `studio_design_system(action="generate")`, and sync dependent artifacts with `studio_design_system(action="install")` (or the workbench Sync button).
- Token groups map to CSS custom properties: `colors.*` → `--color-*`, `typography.*` → `--font-*` / `--line-height`, `spacing.*` → `--spacing-*`, `radii.*` → `--radius-*`, `shadows.*` → `--shadow-*`.

## Checks

- Validates `project/tokens.json` syntax (`tokens.invalid_json`).
- Evaluates every entry in `contrastPairs` against WCAG 2.1 AA thresholds: 4.5:1 for normal text and 3.0:1 for `large` / `heading` / `display` (`contrast.below_aa`, `contrast.invalid_pair`).

## Example

```json
{
  "name": "Brand DS",
  "version": 1,
  "themes": {
    "light": {
      "colors": {
        "background": "#ffffff",
        "foreground": "#171717",
        "primary": "#155eef",
        "muted": "#525252",
        "border": "#d4d4d8"
      },
      "typography": { "fontFamily": "Inter, system-ui, sans-serif", "fontSize": "16px", "lineHeight": 1.5 },
      "spacing": { "sm": "8px", "md": "16px", "lg": "24px" },
      "radii": { "sm": "4px", "md": "8px" }
    }
  },
  "contrastPairs": [
    { "name": "body", "theme": "light", "foreground": "colors.foreground", "background": "colors.background", "size": "normal" },
    { "name": "primary", "theme": "light", "foreground": "#ffffff", "background": "colors.primary", "size": "normal" }
  ]
}
```
