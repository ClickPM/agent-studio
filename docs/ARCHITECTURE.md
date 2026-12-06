# Agent Studio — Architecture & Executable Contract Specification

**Agent Studio** (`studio`) is a Go-first, single-binary, agent-agnostic design and artifact workbench combining:
- **Open Artifact's** local daemon, multi-agent MCP/CLI protocol, `.dc.html` byte-preserving design components, 9 artifact types, and comment-to-agent loop (Apache-2.0 concepts, clean-room Go + TypeScript implementation).
- **ibelick/skills'** taste extraction, `DESIGN.md`, `baseline-ui` deslop rules, and evidence-based UI audit converted into **executable validators and samplers** rather than prose.

> **Core engineering rule**: Every mechanically enforceable invariant in this spec MUST be backed by a Go/TS type, JSON Schema, linter, or automated test in `scripts/verify.sh`. Unstructured prose is kept minimal and audited.

---

## 1. System Topology (Mode 1 Driven + Local Daemon Workbench)

```text
Any Coding Agent (Claude Code / Codex / Cursor / Antigravity / Pi / T3 Code)
   │  CLI (`studio ...`) or MCP (`studio mcp`) + minimal skill router
   ▼
┌─────────────────────────────────────────────────────────────────────────┐
│ Go Single Binary (`cmd/studio`)                                         │
│  ├─ Daemon (HTTP REST + WebSocket + fsnotify) on 127.0.0.1:<port>       │
│  ├─ Embedded Web UI (`internal/webui` via embed.FS ← `web/dist`)        │
│  ├─ SQLite Index (`internal/store`, pure Go modernc.org/sqlite)         │
│  ├─ Type Registry (`internal/registry`: 9 built-in + custom-types)      │
│  ├─ `.dc.html` Engine (`internal/dc`: SourceRange parse/patch/check)    │
│  ├─ Conformance Gate (`internal/conformance`: tokens + baseline-ui)     │
│  ├─ Headless Browser (`internal/browser`: go-rod Chrome CDP)            │
│  └─ Exporters (`internal/exporters`: PNG/PDF/Figma/PPTX/DOCX/XLSX/MP4)  │
└─────────────────────────────────────────────────────────────────────────┘
   │  Opens in Agent built-in side-tab/preview browser if available,
   │  else system default browser (`http://127.0.0.1:<port>/a/<id>`)
   ▼
Web Workbench (`web/`: React 19 + Vite + Tailwind + Base UI + PixiJS v8)
  ├─ Engine 1: PixiJS v8 Vector + Artboard Canvas (design, whiteboard, slides)
  ├─ Engine 2: Design System & Taste Studio (design-system)
  ├─ Engine 3: Structured Editors (docs/Tiptap, sheets/excelize, data/ECharts)
  └─ Engine 4: Sandbox & Timeline (page, motion)
```

---

## 2. The 9 Built-in Artifact Types + `custom-types`

| Type ID | Engine | Disk Layout | Agent Write Interface | Built-in Exporters | Supports DS Install |
|---|---|---|---|---|---|
| `design` | Canvas + `.dc.html` | `project/canvas.json`, `project/*.dc.html`, `project/assets/` | File tools + `Artifact` | `png`, `pdf`, `html`, `figma-html`, `zip` | Yes |
| `design-system` | DS Studio | `project/design-system.json`, `project/tokens.json`, generated `tokens.css`, `DESIGN.md`, `manifest.json` | File tools + `Artifact` + `studio taste` | `css`, `design-md`, `json`, `zip` | Source |
| `slides` | Canvas + `.dc.html` | `project/deck.json`, `project/slides/*.dc.html` | File tools + `Artifact` | `pdf`, `pptx`, `html`, `png`, `zip` | Yes |
| `whiteboard` | Canvas (Vector) | `db/board/meta.json`, `db/board/items.json` | `ArtifactData` + Canvas UI | `svg`, `png`, `zip` | No |
| `docs` | Tiptap | `doc/doc.json`, `doc/tabs/*.json` | `ArtifactData` + Docs UI | `md`, `html`, `docx`, `pdf`, `zip` | No |
| `sheets` | Grid + `excelize` | `sheet/sheet.json` | `ArtifactData` + Sheets UI | `xlsx`, `csv`, `zip` | No |
| `data` | Dashboard | `db/dash/meta.json`, `db/dash/datasets/*.json`, `project/dashboard.html` | `ArtifactData` + File tools | `json`, `html`, `pdf`, `zip` | Yes |
| `motion` | Timeline + `ffmpeg` | `db/film/meta.json`, `project/scenes/*.html` | `ArtifactData` + File tools | `mp4`, `gif`, `html`, `zip` | Yes |
| `page` | Sandbox | `index.html`, `.artifact.json` | File tools + `Artifact` | `html`, `zip` | No |

`custom-types`: Loaded from `<STUDIO_HOME>/custom-types/<id>/artifact-type.json` (plus optional `index.html` + `SKILL.md`). Supports importing saved claude.ai HTML artifacts via `studio types from <path> --id <id>`.

---

## 3. Core Contracts (Enforced by Code & Tests)

### 3.1 `.dc.html` Design Component Specification (`internal/dc` & `web/packages/dc-runtime`)
1. Every `.dc.html` file is valid standalone HTML containing:
   - `<script src="./support.js"></script>` (or relative `../support.js`) in `<head>`.
   - `<x-dc>...</x-dc>` template root.
   - Optional `<script type="text/x-dc" data-dc-script data-props='{...}'>...</script>` after `</x-dc>`.
2. Template interpolation `{{ expr }}`:
   - Allows ONLY dotted identifier paths (`a.b.c`) or literals (`string`, `number`, `boolean`, `null`, `undefined`).
   - Arbitrary JS expressions are invalid and flagged by `dc.Check()` (never `eval`'d).
3. Byte-preserving edits (`dc.PatchRange`):
   - Parser tracks exact UTF-8 byte offsets `SourceRange{Start, End}` for template, script, props, text spans, and element attributes.
   - Direct canvas edits replace ONLY the target byte range; all unrelated bytes remain bit-identical.
4. Prototype navigation: elements with `data-goto="<artboard-slug>"` transition screens in Play mode.

### 3.2 High-Performance Vector + Artboard Canvas (`web/packages/canvas-engine`)
- **Vector primitives** (shared by `design`, `whiteboard`, `slides`): `rect`, `ellipse`, `polygon`, `line`, `arrow` (anchored connectors), `freehand` (`perfect-freehand` polygon mesh), `sticky`, `text`, `image`, `frame`. No bezier pen-node editor required.
- **Performance invariants**:
  1. WebGL2/WebGPU rendering via **PixiJS v8** with instanced/batched graphics & textures.
  2. Spatial indexing via **`rbush`** for viewport culling and marquee selection.
  3. **LOD artboard switching**: artboards outside viewport are unmounted; zoomed-out artboards (`zoom < 0.35`) or non-focused artboards beyond active budget render as cached bitmaps/textures in PixiJS; active focused artboards mount live `<iframe>` overlays synced via `rAF` GPU `translate3d + scale` with `pointer-events: none` during pan/zoom gestures.
  4. **Zero-rerender drag loop**: camera pan/zoom, selection drag, resize, and snap guides execute inside `CanvasController` (`rAF`) and emit a single `commit` event on `pointerup`.

### 3.3 Executable Conformance Gate (`internal/conformance`)
Replaces unstructured UI review prose with deterministic checks (`studio check`):
- **Design System Token Conformance** (inspired by BaoCut `_ds_conformance.json`): when a Design System is installed, detects raw hex/rgb/hsl color literals outside token variables unless explicitly allowlisted per-file in `_ds_conformance.json`.
- **WCAG Contrast Gate**: checks foreground/background token pairs in `design-system` `tokens.json` (AA >= 4.5:1 normal, >= 3.0:1 large).
- **Baseline UI Deslop Gate** (from `ibelick/baseline-ui`, `fixing-accessibility`, `fixing-motion-performance`):
  - Flags animating layout properties (`width`, `height`, `top`, `left`, `margin`, `padding`).
  - Flags interaction transitions `> 200ms` unless annotated `data-motion-intentional`.
  - Flags unrequested multicolor/purple gradients (`linear-gradient`/`radial-gradient` with purple/multi-stop) unless allowlisted.
  - Flags icon-only `<button>` missing `aria-label` and `<img>` missing `alt`.
  - Flags `h-screen` / `100vh` (prefer `100dvh`).

### 3.4 Unified MCP & CLI Surface (`internal/mcp` & `cmd/studio`)
Three MCP tools (exact parity with CLI):
1. `Artifact`: actions `quickstart`, `create`, `list`, `get`, `open`, `check`, `snapshot`, `export`, `install_ds`, `taste`, `delete`.
2. `ArtifactData`: actions `get`, `list`, `set`, `patch`, `delete`, `batch` (for JSON/structured artifact types).
3. `ArtifactComments`: actions `list`, `add`, `reply`, `resolve` (supports spatial/element-anchored comments + agent notification queue).

Browser open policy:
- `Artifact { action: "open" }` returns `{ view_url, daemon_url, opened_system_browser }`.
- Host agents with built-in preview/side-tab browsers pass `prefer_embedded: true` (returns `view_url` without spawning OS browser); terminal agents omit it to open system browser automatically.

---

## 4. Milestone Plan & Acceptance Gates

| Milestone | Scope | Mandatory Automated Acceptance Gate |
|---|---|---|
| **M1** | Go daemon/CLI/MCP/SQLite + `internal/dc` + `internal/conformance` + `internal/browser` (rod taste/snapshot) + `web` shell + PixiJS v8 vector/artboard canvas + `dc-runtime` + **`design`** + **`design-system`** + PNG/PDF/HTML/Figma-HTML/ZIP export | `go test ./...`, `npm --prefix web run check`, real E2E test: create DS → generate `tokens.css` & `DESIGN.md` → create design with `.dc.html` → install DS → pass `studio check` → byte-preserving edit → add/resolve comment → export Figma HTML & ZIP |
| **M2** | **`whiteboard`** (vector canvas + stickies/arrows/freehand + SVG/PNG export) + **`slides`** (16:9/4:3 rail + presenter mode + real PPTX/PDF/HTML export) + **`page`** (sandboxed HTML + `.artifact.json` capability checks) | Full unit + E2E tests verifying valid `.pptx` OOXML archive, valid `.svg` output, and capability manifest validation |
| **M3** | **`docs`** (Tiptap multi-tab + suggested edits + real DOCX/MD/HTML/PDF export) + **`sheets`** (grid + Go `excelize` formula evaluation + real XLSX/CSV import/export) + **`data`** (datasets + ECharts/D3 dashboard + provenance + JSON/HTML/PDF export) | Full unit + E2E tests verifying `excelize` formula calc + valid `.xlsx` round-trip, valid `.docx` OOXML archive, and dataset provenance checks |
| **M4** | **`motion`** (timeline scene player + deterministic `window.__STUDIO_TIME__` + `go-rod` frame capture + `ffmpeg` MP4/GIF export) + **`custom-types`** (including claude.ai HTML import) + lean `skills/studio/` + full **Prose Audit & Executable Enforcement Scorecard** | Full E2E tests verifying `ffmpeg` MP4/GIF generation (when ffmpeg present), claude.ai artifact import, single-binary `go build` with embedded `web/dist`, and prose audit passing all gates |
