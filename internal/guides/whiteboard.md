# Whiteboard Artifact Guide

## Entry

- Marker file: `db/board/meta.json` (`version`, `name`, `width`, `height`).
- Board items live in `db/board/items.json` (`version`, `items[]`).

## Layout

- Store vector shapes, frames, sticky notes, text labels, and connectors as structured objects inside `db/board/items.json`.
- Use consistent world coordinates (`x`, `y`, `width`, `height`) and unique `id` values so connectors and incremental patches remain deterministic.
- Mutate board state atomically with `studio_data(action="set"|"patch"|"batch")` or publish complete JSON updates via `studio_publish`.
- Export crisp vector output with `studio_export(format="svg")` or raster snapshots with `png`.

## Design system

- `whiteboard` uses JSON storage (`supportsDesignSystem: false`) and does not auto-install a project design system.
- When illustrating branded flows or diagrams, you can still consult the project's `designSystem` from `studio_quickstart` and reuse its palette colors intentionally in board items.

## Checks

- Validates that persisted board files remain well-formed and safe within the versioned manifest.
- Always pass `base_version` on updates so concurrent edits trigger `version_conflict` rather than overwriting items.

## Example

```json
{
  "version": 1,
  "items": [
    { "id": "node-1", "type": "rect", "x": 80, "y": 120, "width": 220, "height": 96, "text": "Client Request" },
    { "id": "node-2", "type": "rect", "x": 400, "y": 120, "width": 220, "height": 96, "text": "Daemon Commit" },
    { "id": "edge-1", "type": "arrow", "from": "node-1", "to": "node-2", "label": "HTTPS" }
  ]
}
```
