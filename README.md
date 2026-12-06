# Agent Studio

**English** | [简体中文](./README.zh-CN.md)

Single-binary Go daemon, stdio MCP server, and embedded React + PixiJS local workbench for creating, inspecting, reviewing, and exporting **9 artifact types**.

---

## Highlights

- **Single binary, zero external runtime**: Go HTTP/WebSocket daemon + SQLite index (`modernc.org/sqlite`) + embedded production web workbench (`React 19`, `PixiJS 8`, `TipTap`, `ECharts`, `Tailwind CSS 4`).
- **9 built-in artifact types** plus custom type imports (`studio types from`).
- **Byte-preserving `.dc.html` components**: Patch targeted UTF-8 byte ranges in design components without rewriting unrelated markup, comments, or formatting.
- **First-class Design System workflow**: Edit `tokens.json`, run `studio ds generate` / `studio ds install`, and enforce WCAG contrast, raw-color token conformance, baseline UI rules, and local asset checks with `studio check`.
- **Real exports & headless rendering**: Export to `html`, `figma-html`, `png`, `pdf`, `svg`, `pptx`, `docx`, `md`, `xlsx`, `csv`, `mp4`, `gif`, `css`, `json`, and `zip`. Auto-discovers Chrome, Chromium, Edge, Brave, Arc, `ego lite`, and Playwright Chromium (or uses `CHROME_PATH`).
- **Agent-native MCP & CLI**: Expose 3 unified MCP tools (`Artifact`, `ArtifactData`, `ArtifactComments`) over stdio, enforce `--home` daemon isolation, and install the bundled agent skill to Claude, Codex, and Cursor with one command.

---

## Artifact Types

| Type | Storage | Marker File | Supported Exports | Design System |
| :--- | :--- | :--- | :--- | :---: |
| `design` | files | `project/canvas.json` | `png`, `pdf`, `html`, `figma-html`, `zip` | Yes |
| `design-system` | files | `project/design-system.json` | `css`, `design-md`, `json`, `zip` | — |
| `slides` | files | `project/deck.json` | `pdf`, `pptx`, `html`, `png`, `zip` | Yes |
| `whiteboard` | json | `db/board/meta.json` | `svg`, `png`, `zip` | — |
| `docs` | json | `doc/doc.json` | `md`, `html`, `docx`, `pdf`, `zip` | — |
| `sheets` | json | `sheet/sheet.json` | `xlsx`, `csv`, `zip` | — |
| `data` | json | `db/dash/meta.json` | `json`, `html`, `pdf`, `zip` | Yes |
| `motion` | json | `db/film/meta.json` | `mp4`, `gif`, `html`, `zip` | Yes |
| `page` | files | `.artifact.json` | `html`, `zip` | — |

---

## Quick Start

### Prerequisites

- **Go** (1.27+ as declared in `go.mod`)
- **Node.js & npm** (for building the embedded web UI)
- Optional: a local Chromium-based browser (`CHROME_PATH` or auto-discovered) for `snapshot`, `taste`, and browser-backed `png`/`pdf`/`mp4`/`gif` exports.

### Build

```bash
# Install frontend dependencies once
npm --prefix web install

# Build embedded web UI + single Go binary -> ./bin/studio
make build
```

Or run the full verification pipeline (Go vet/tests with `-race`, frontend typecheck/tests/build, single-binary build, E2E smoke test, and invariant gates):

```bash
./scripts/verify.sh
```

### Start the Local Workbench

```bash
./bin/studio serve --open
```

By default, the daemon listens on `127.0.0.1:4810` and stores artifacts in `~/.agent-studio` (configurable via `--home` or `STUDIO_HOME`, and `--addr`).

---

## CLI Usage

Every command supports `--json` for machine-readable output, `--home <dir>` for isolated workspaces, and `--addr <host:port>` to target a specific daemon.

```bash
# 1. Create a design system and regenerate CSS / DESIGN.md / manifest after editing tokens.json
./bin/studio create design-system --title "Brand System" --json
./bin/studio ds generate <ds-id> --json

# 2. Create a design artifact and install the design system
./bin/studio create design --title "Landing Page" --ds <ds-id> --json
# Or install into an existing artifact
./bin/studio ds install <ds-id> <artifact-id> --json

# 3. Run deterministic conformance checks (DC grammar, WCAG contrast, token usage, baseline UI, missing assets)
./bin/studio check <artifact-id> --json

# 4. Export standalone HTML, Figma-ready flat HTML, PNG snapshot, PPTX, DOCX, XLSX, SVG, etc.
./bin/studio export <artifact-id> --format html --out ./out.html
./bin/studio export <artifact-id> --format figma-html --out ./figma.html
./bin/studio snapshot <artifact-id> --out ./preview.png

# 5. Extract design tokens from a live URL and optionally apply them to a design system
./bin/studio taste https://example.com --apply <ds-id> --json

# 6. Structured JSON data & review comment queues
./bin/studio data --help
./bin/studio comments --help

# 7. Install the bundled agent skill into Claude / Codex / Cursor
./bin/studio skill install --target all
```

---

## MCP Server (stdio)

Run Agent Studio as a stdio MCP server:

```bash
./bin/studio mcp
```

Example MCP client configuration:

```json
{
  "mcpServers": {
    "agent-studio": {
      "command": "/path/to/agent-studio/bin/studio",
      "args": ["mcp"]
    }
  }
}
```

Registered MCP tools:

- **`Artifact`**: `quickstart`, `create`, `list`, `get`, `open`, `check`, `snapshot`, `export`, `install_ds`, `taste`, `delete`
- **`ArtifactData`**: Confined read/write access to artifact JSON files
- **`ArtifactComments`**: Anchored review comments, replies, and resolution queues

---

## Architecture

```text
cmd/studio/            CLI entry point (Cobra subcommands + stdio MCP)
internal/
  browser/             Panic-free go-rod Chromium controller (snapshot, PDF, taste, discovery)
  conformance/         Deterministic checks (DC grammar, WCAG AA contrast, raw colors, baseline UI, missing assets)
  daemon/              HTTP/WebSocket server, static /files serving, embedded UI hosting
  dc/                  Byte-range parser and patcher for .dc.html components
  exporters/           Native exporters (HTML, Figma HTML, SVG, PPTX, DOCX, XLSX, Markdown, PDF, PNG, MP4/GIF, ZIP)
  mcp/                 Stdio MCP server + --home-isolated daemon discovery
  registry/            9 built-in artifact specs, scaffolding, and custom type loader
  store/               SQLite artifact/comment index and transactional design-system generator/installer
  types/               Shared domain models
  webui/               go:embed bundle of web/dist
web/
  src/                 React 19 workbench shell and all 9 artifact editors
  packages/
    canvas-engine/     PixiJS 8 + rbush spatial canvas engine
    dc-runtime/        Standalone browser runtime for .dc.html interpolation and data-goto
skills/studio/         Embedded canonical agent skill (SKILL.md)
scripts/verify.sh      Full CI/local verification & E2E smoke gate
```

---

## Development & Verification

```bash
make test      # Run Go race tests + Vitest unit tests
make build     # Build frontend + single Go binary
make verify    # Run ./scripts/verify.sh (full gate)
```

---

## Attributions

See [THIRD_PARTY_NOTICES.md](./THIRD_PARTY_NOTICES.md) for clean-room design attributions and third-party dependency license notices.
