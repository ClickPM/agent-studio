# Docs Artifact Guide

## Entry

- Marker file: `doc/doc.json` (`version`, `name`, `activeTab`, `tabs[]`).
- Tab documents live under `doc/tabs/<tabId>.json`, starting with `doc/tabs/main.json`.

## Layout

- Each tab file holds a ProseMirror/TipTap-compatible JSON document under `content` (`type: "doc"`, `content: [...]` containing `heading`, `paragraph`, `bulletList`, `orderedList`, `codeBlock`, `blockquote`, etc.).
- Register every tab ID in `doc/doc.json`'s `tabs` array and keep `activeTab` pointing to an existing tab.
- Update tabs with `studio_data(action="set"|"patch"|"batch")` or `studio_publish`, and export to `docx`, `md`, `html`, or `pdf` with `studio_export`.

## Design system

- `docs` uses structured rich-text JSON storage (`supportsDesignSystem: false`) and does not auto-install a project design system.
- Keep formatting semantic (headings, lists, code blocks, links) rather than embedding inline styling so Markdown, HTML, and DOCX exports remain clean.

## Checks

- Verifies versioned document files on every write unless `check: false` is passed.
- Ensure `doc/doc.json` and every `doc/tabs/*.json` file contain valid UTF-8 JSON with consistent tab IDs.

## Example

```json
{
  "version": 1,
  "id": "main",
  "name": "Overview",
  "content": {
    "type": "doc",
    "content": [
      { "type": "heading", "attrs": { "level": 1 }, "content": [{ "type": "text", "text": "Product Specification" }] },
      { "type": "paragraph", "content": [{ "type": "text", "text": "Summarize scope, milestones, and acceptance criteria." }] }
    ]
  }
}
```
