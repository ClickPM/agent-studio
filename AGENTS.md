# Agent Studio

Single-binary Go daemon + embedded React/PixiJS web workbench for multi-agent design and 9 artifact types.

## Executable Verification (Run Before Completing Any Task)

```bash
./scripts/verify.sh
```

## Irreducible Rules (Not Caught by Linters Alone)

- **Reuse before writing**: prefer standard Go/npm libraries (`cobra`, `chi`, `modernc.org/sqlite`, `go-rod/rod`, `xuri/excelize`, `goldmark`, `pixi.js`, `rbush`, `perfect-freehand`, `@tiptap/react`, `echarts`, `@base-ui/react`, `zustand`) over custom re-implementations.
- **No fake stubs**: every artifact type, exporter, MCP action, and editor must perform real disk/format/UI operations. Do not return hardcoded dummy outputs or silent no-ops.
- **Byte-preserving `.dc.html`**: edits to `.dc.html` must patch only target byte ranges; never reformat or rewrite unrelated user/agent source bytes.
- **Executable constraints over prose**: if you find a recurring bug or invariant, add a test, type, or check in `internal/conformance` / `scripts/verify.sh` — do not append prose rules to this file.
- **Zero-rerender canvas loop**: pan, zoom, drag, resize, and snap in `web/packages/canvas-engine` must run in `rAF` outside React state and emit one `commit` on pointer release.
