# Artifact Studio

**English** | [简体中文](./README.zh-CN.md)

Single-binary Go daemon, Streamable HTTP & stdio MCP platform, and embedded React + PixiJS live workbench for creating, versioning, inspecting, checking, and exporting **9 artifact types** grouped into projects.

---

## Overview

Artifact Studio lets one or more AI agents on any machine collaborate on a single artifact workspace while you watch a live canvas in your browser:

- **Versioned artifacts in projects**: Organize multiple artifact types under a project (`default` or custom slugs). Every write creates an immutable version with token and agent attribution, full file manifests, content-addressed blob storage, diffs, and one-click rollback.
- **Live canvas & follow mode**: Watch artifacts appear and update in real time over WebSocket as agents publish or edit. In local mode, Artifact Studio can automatically open your browser on the first agent write; when a workbench tab is open with Follow enabled, it navigates smoothly to the latest write.
- **9 artifact types + first-class Design Systems**: Built-in support for `design`, `design-system`, `slides`, `whiteboard`, `docs`, `sheets`, `data`, `motion`, and `page` (plus custom types via `studio types from`). Attach a project-wide default Design System so new artifacts inherit tokens automatically, track outdated versions, and validate contrast, raw colors, baseline UI, and missing assets on every write.
- **Zero local skill dependency**: MCP instructions (`initialize`), authoring guides (`studio_quickstart`), and typed `studio_*` schemas are delivered directly by the server.
- **Single binary for local and remote use**: Run locally on `127.0.0.1:4810` or deploy remotely behind a TLS reverse proxy (or Docker) with isolated content-origin sandboxing.

### Artifact Types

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
| `page` | files | `.artifact.json` | `html`, `png`, `pdf`, `zip` | Yes |

---

## Install & Build

### Prerequisites

- **Go** `1.27+` (see `go.mod`)
- **Node.js & npm** (for building the embedded React + PixiJS workbench)
- **Optional**: Any Chromium-based browser (`CHROME_PATH` or auto-discovered Chrome, Chromium, Edge, Brave, Arc, `ego lite`, Playwright Chromium) for `snapshot`, `taste`, and browser-backed `png`/`pdf`/`mp4`/`gif` exports.
- **Optional**: `ffmpeg` for `mp4`/`gif` motion exports, or Docker (the included `Dockerfile` bundles Chromium, `ffmpeg`, and CJK fonts).

### Build from Source

```bash
# Install frontend dependencies
npm --prefix web ci

# Build the embedded web workbench and single Go binary -> ./bin/studio
make build
```

Place `./bin/studio` on your `PATH` (for example `/usr/local/bin/studio`) if you want to invoke `studio` directly from any shell or MCP client config.

To run the full verification suite (Go vet, race tests, frontend typecheck/tests/build, single-binary smoke test, invariant checks, and end-to-end acceptance tests):

```bash
./scripts/verify.sh
```

---

## Local Mode

Local mode is the default (`--mode local`). Start the daemon:

```bash
studio serve
```

Pass `--open` to open the workbench immediately in your browser, or `--open-browser never` to disable automatic browser opening on agent activity (`--open-browser auto` is the default in local mode).

What happens on first run:

- The daemon listens on `127.0.0.1:4810` (`--addr`) with public origin `http://127.0.0.1:4810` and isolated content origin `http://localhost:4810`.
- Data is stored under `~/.artifact-studio` (override with `--home` or `STUDIO_HOME`).
- A bootstrap `admin` bearer token named `local` is generated and written to `~/.artifact-studio/token` with permissions `0600`.
- Runtime metadata (`url`, `contentUrl`, `addr`, `pid`, `mode`, `version`) is written to `~/.artifact-studio/daemon.json` (the token is never stored in `daemon.json`).

### Signing In to the Workbench

Generate and open a 120-second single-use login link:

```bash
studio login
# Print the URL without opening a browser:
studio login --no-open --next /
```

Alternatively, visit `http://127.0.0.1:4810/login` and paste the token from `~/.artifact-studio/token`.

### Auto-Start & Shutdown

When you run local CLI commands or `studio mcp` without `--server`, Artifact Studio connects to the running daemon from `<home>/daemon.json`. If no daemon is running, it automatically starts one with `--idle-timeout 30m` so it exits cleanly after 30 minutes without HTTP/WS traffic or connected workbench tabs.

Stop a running daemon gracefully at any time:

```bash
studio stop
```

---

## Remote Mode

Remote mode hosts one shared Artifact Studio instance for agents running across multiple machines. It requires **two distinct origins** behind a TLS reverse proxy (such as Caddy or Nginx) that preserves the incoming `Host` header:

- `--public-url` (or `STUDIO_PUBLIC_URL`): serves the workbench SPA, `/api/*`, `/ws`, `/mcp`, `/auth/login`, and signed `/dl/*` downloads.
- `--content-url` (or `STUDIO_CONTENT_URL`): serves read-only, sandboxed artifact files under `/c/{cap}/{id}/v{n}/*` with no cookies.

```bash
studio serve \
  --mode remote \
  --addr 127.0.0.1:4810 \
  --home /var/lib/artifact-studio \
  --public-url https://studio.example.com \
  --content-url https://content.example.com
```

On first start in remote mode, the daemon creates a bootstrap `admin` token named `admin` in `<home>/token` (`0600`). Issue dedicated `agent` tokens for each machine or client so version history attributes every write clearly:

```bash
ADMIN_TOKEN=$(cat /var/lib/artifact-studio/token)

studio --server https://studio.example.com --token "$ADMIN_TOKEN" \
  token create laptop/claude-code --role agent --json

studio --server https://studio.example.com --token "$ADMIN_TOKEN" \
  token create desktop/codex --role agent --json
```

You can also deploy with the bundled multi-stage `Dockerfile` (which includes Chromium, `ffmpeg`, and CJK fonts). For full reverse proxy config (Caddy), Docker commands, garbage collection, and network security guidance, see [docs/deploy/remote.md](./docs/deploy/remote.md).

---

## Connecting Agents

All remote and local clients authenticate with a bearer token. For the CLI and stdio thin client, token resolution follows this priority order:

1. `--token <value>`
2. `STUDIO_TOKEN` environment variable
3. `--token-file <path>`
4. `<home>/token` (local mode only, when `--server` is not set)

Use `http://127.0.0.1:4810/mcp` for a local daemon or `https://studio.example.com/mcp` for a remote deployment.

### Option A: Streamable HTTP MCP (Recommended)

Clients that support Streamable HTTP connect directly to `/mcp` with an `Authorization: Bearer ...` header. Content travels inline in MCP tool calls (or via `studio_upload`), so no local binary or shared disk is required on the agent machine.

#### Claude Code

```bash
export STUDIO_TOKEN="ast_your_agent_token"

claude mcp add --transport http artifact-studio https://studio.example.com/mcp \
  --header "Authorization: Bearer $STUDIO_TOKEN"
```

#### Codex (`~/.codex/config.toml`)

```toml
[mcp_servers.artifact-studio]
url = "https://studio.example.com/mcp"
bearer_token_env_var = "STUDIO_TOKEN"
```

#### Antigravity (`mcp_config.json`)

```json
{
  "mcpServers": {
    "artifact-studio": {
      "serverUrl": "https://studio.example.com/mcp",
      "headers": {
        "Authorization": "Bearer ast_your_agent_token"
      }
    }
  }
}
```

#### Generic Streamable HTTP MCP Client

```json
{
  "mcpServers": {
    "artifact-studio": {
      "type": "http",
      "url": "https://studio.example.com/mcp",
      "headers": {
        "Authorization": "Bearer ast_your_agent_token"
      }
    }
  }
}
```

### Option B: Stdio Thin Client (`studio mcp`)

For MCP hosts that only speak stdio — or when you want local `files[].local_path` uploads, `save_to` export downloads to your local filesystem, and automatic local browser opening on remote writes — run the stdio thin client:

```bash
studio mcp [--server URL] [--token-file PATH] [--agent NAME] [--prefer-embedded]
```

**Remote server via stdio thin client:**

```json
{
  "mcpServers": {
    "artifact-studio": {
      "command": "studio",
      "args": [
        "mcp",
        "--server", "https://studio.example.com",
        "--token-file", "/path/to/agent.token",
        "--agent", "my-agent/1.0"
      ]
    }
  }
}
```

**Local daemon via stdio thin client** (auto-starts a local daemon with `--idle-timeout 30m` if needed):

```json
{
  "mcpServers": {
    "artifact-studio": {
      "command": "studio",
      "args": ["mcp"]
    }
  }
}
```

`studio mcp` never opens `studio.db` locally. It proxies tool discovery and calls to `{server}/mcp`, streams `local_path` files through `POST /api/blobs`, downloads `save_to` exports from signed URLs, forwards the host's `clientInfo` (or `--agent`) for version attribution, and opens the server's one-time `loginUrl` locally (once per process) when `presented.mode` is `"none"` and `--prefer-embedded` is not set.

---

## The `studio_*` MCP Workflow

When an agent initializes an MCP session, Artifact Studio sends authoritative workflow instructions in `initialize.result.instructions` along with typed schemas for all 18 `studio_*` tools — no local skill files are needed.

### Standard Authoring Loop

1. **Discover conventions (`studio_quickstart`)**: Call `studio_quickstart` with `type` (or natural-language `intent`) and `project`. It returns the type's Markdown authoring guide, check-passing starter files, and the project's default Design System (`cssVariables` and `DESIGN.md`).
2. **Create or update (`studio_publish`)**: Create a new artifact with `studio_publish(project, type, title, files)` — if the project has a default Design System and the type supports it, the DS is installed automatically in `v1`. Update an existing artifact with `studio_publish(artifact_id, base_version, files, delete, replace_all)`.
3. **Make targeted changes (`studio_edit`)**: Apply atomic `old_string` → `new_string` edits to a UTF-8 file while passing `base_version`.
4. **Handle concurrency (`base_version`)**: Always pass the `base_version` you last read or wrote. If another agent or workbench user wrote first, the server returns `version_conflict` with `details.currentVersion`. Call `studio_read`, merge your change, and retry with the latest `base_version`.
5. **Fix diagnostics (`studio_check`)**: Every write returns conformance diagnostics (`diagnostics.passed`, errors, and warnings) evaluated against the exact version just committed. Fix errors before finishing.
6. **Inspect & recover (`studio_history`, `studio_rollback`)**: Browse attributed versions and file diffs with `studio_history`, or restore any earlier version with `studio_rollback(artifact_id, to_version)` (which creates a new immutable version recording `restoredFrom`).
7. **Binary assets & deliverables (`studio_upload`, `studio_snapshot`, `studio_export`)**: Upload large/binary files via `studio_upload` and reference `{path, blob}` in `studio_publish`; capture rendered PNGs with `studio_snapshot` or export `pptx`/`docx`/`xlsx`/`pdf`/`html`/`mp4`/etc. with `studio_export`.

### MCP Tool Reference

| Tool | Purpose |
| :--- | :--- |
| `studio_quickstart` | Recommend an artifact type (`intent`) and return the authoring guide, starter files, and project Design System |
| `studio_publish` | Create an artifact or commit a new version with inline `files`, uploaded `blob` refs, `delete`, and `base_version` |
| `studio_edit` | Apply atomic search/replace edits (`old_string` → `new_string`) to a text file with `base_version` |
| `studio_read` | Read artifact metadata, file manifest, DS status, or one/more file contents at HEAD or a specific `version` |
| `studio_list` | Search and filter artifacts by `project`, `type`, `query`, or `include_deleted` |
| `studio_history` | List immutable version history and optionally compute file-level diffs (`from_version`, `to_version`) |
| `studio_rollback` | Restore an earlier `to_version` as a new immutable HEAD version |
| `studio_delete` | Soft-delete an artifact (recoverable via the workbench or REST `restore` endpoint) |
| `studio_open` | Focus the artifact or project in a following workbench tab (or return `viewUrl` / `loginUrl`) |
| `studio_check` | Run deterministic conformance checks at HEAD or a historical `version` |
| `studio_snapshot` | Render a PNG preview of an artifact via headless Chromium (returns inline image + `downloadUrl`) |
| `studio_export` | Export to `png`, `pdf`, `html`, `figma-html`, `zip`, `pptx`, `docx`, `md`, `xlsx`, `csv`, `json`, `svg`, `mp4`, `gif`, `css`, or `design-md` |
| `studio_upload` | Upload raw bytes (`content_base64`, or `local_path` via `studio mcp`) into content-addressed blob storage |
| `studio_data` | Structured JSON actions (`get`, `list`, `set`, `patch`, `delete`, `batch`) for JSON-backed artifacts |
| `studio_comments` | Anchored review comments (`list`, `add`, `reply`, `resolve`, `pending`) |
| `studio_project` | List, create, or update projects (including assigning or clearing a project's default `design_system_id`) |
| `studio_design_system` | Check DS status (`status`), generate CSS/`DESIGN.md` (`generate`), install/sync DS (`install`), or extract tokens from a URL (`taste`) |
| `studio_share` | Create, list, or revoke share links (`create`, `list`, `revoke`) for an artifact's HEAD version; `kind` selects a human view page or an agent pull manifest |

---

## CLI Reference

Every CLI command talks to the daemon over HTTP (except `types` and `skill`, which operate locally) and never opens `studio.db` directly.

### Global Flags & Environment Variables

| Flag | Env Var | Description |
| :--- | :--- | :--- |
| `--home <dir>` | `STUDIO_HOME` | Studio home directory (default `~/.artifact-studio`) |
| `--addr <host:port>` | — | Local daemon listen/target address (default `127.0.0.1:4810`, or `0.0.0.0:4810` for `serve --mode remote`) |
| `--server <url>` | — | Daemon base URL (overrides `--addr`; required for remote servers) |
| `--token <token>` | `STUDIO_TOKEN` | Bearer token for authentication |
| `--token-file <path>` | — | File containing a bearer token |
| `--json` | — | Emit machine-readable JSON |

Additional environment variables: `STUDIO_PUBLIC_URL` and `STUDIO_CONTENT_URL` (fallbacks for `studio serve --public-url` and `--content-url`), `STUDIO_OPENER` (custom browser opener command), and `CHROME_PATH` (explicit Chromium executable path).

### Commands

```bash
# Daemon & MCP bridge
studio serve [--mode local|remote] [--addr HOST:PORT] [--open] [--open-browser auto|never] \
             [--public-url URL] [--content-url URL] [--idle-timeout 30m] \
             [--max-blob-bytes N] [--max-request-bytes N]
studio mcp   [--server URL] [--token-file PATH] [--agent NAME] [--prefer-embedded]
studio gc    [--purge-after 30d] [--blob-grace 24h] [--json]
studio stop  [--json]

# Authentication & Tokens
studio login [--no-open] [--next /] [--json]
studio token create <name> [--role agent|admin] [--json]
studio token list [--include-revoked] [--json]
studio token revoke <name> [--json]

# Projects
studio project list [--json]
studio project create [<name>] [--name NAME] [--slug SLUG] [--description TEXT] [--ds DS_ID] [--json]

# Artifacts, Publishing & Versions
studio create <type> [--title TITLE] [--project SLUG] [--ds DS_ID] [--json]
studio publish [<id>] --dir <path> [--type TYPE] [--title TITLE] [--project SLUG] \
               [--ds DS_ID] [--base-version N] [--replace-all] [--message MSG] \
               [--no-check] [--prefer-embedded] [--json]
studio list [--project SLUG] [--type TYPE] [--query TEXT] [--include-deleted] [--limit N] [--json]
studio open <id> [--prefer-embedded] [--json]
studio check <id> [--version N] [--json]
studio history <id> [--limit N] [--before N] [--from A --to B] [--json]
studio rollback <id> <version> [--base-version N] [--message MSG] [--json]
studio share create <id> [--kind view|agent] [--expires-in-hours N] [--label TEXT] [--json]
studio share list <id> [--json]
studio share revoke <id> <shareId> [--json]

# Design Systems, Visuals & Exports
studio ds generate <ds-id> [--json]
studio ds install <ds-id> <target-id> [--json]
studio taste <url> [--apply <ds-id>] [--out FILE] [--json]
studio snapshot <id> [--path REL] [--width W] [--height H] [--theme light|dark] [--out FILE] [--json]
studio export <id> --format <fmt> [--out FILE] [--width W] [--height H] [--theme light|dark] \
              [--landscape] [--fps N] [--duration SEC] [--sheet-name NAME] [--json]

# Structured Data, Review Comments, Types & Skill
studio data get|list|set|patch|delete <id> ...
studio comments list|add|reply|resolve|pending ...
studio types list [--json]
studio types from <html-path> --id <kebab-id> [--name NAME] [--json]
studio skill install [--target claude|codex|cursor|all] [--dir PATH] [--json]
studio version
```

---

## Workbench Tour

- **Projects & Activity (`/`)**: Browse all projects with artifact counts, create new projects, and watch the live `Recent Activity` feed append agent and user actions in real time.
- **Project Artifacts (`/p/{slug}`)**: Filter artifacts by type or title search, create new artifacts inside the project, and toggle soft-deleted items to restore them.
- **Live Canvas (`/a/{id}`)**: Inspect and edit all 9 artifact types. The top bar displays the project breadcrumb, a version badge (`v{n} · token · agent · relative time`), and — when a Design System is installed — a DS status pill that flags outdated installs and lets you sync to the latest DS version in one click.
- **Follow Agent Mode**: The top-bar Follow toggle (enabled by default and remembered in `localStorage`) keeps your active tab tracking the newest agent write across projects. When a new version lands on the current artifact, only the sandboxed preview iframe URL updates — no full page reload. Toggle Follow off whenever you want to stay pinned to a specific artifact.
- **Version History, Diff & Rollback (`?panel=history`)**: Open the history drawer to see every version with its kind, message, token, agent label, and added/modified/deleted counts (consecutive writes from the same author within 5 minutes collapse into expandable groups). Click any version to preview it read-only (`?v=N`), check two versions to inspect side-by-side or unified text diffs (`?panel=history&from=A&to=B`), or restore an older version with in-page confirmation.

---

## Sharing

Authenticated users (`admin` or `agent` role) can create read-only share links for any artifact from the workbench **Share** button, the CLI (`studio share create <id> [--expires-in-hours N] [--label s]`), the REST API (`POST /api/artifacts/{id}/shares`), or the `studio_share` MCP tool.

- **Public read-only access**: Anyone with the `<public-origin>/s/<token>` URL can view the artifact without logging in (no account, token, or cookies required). Whiteboards support pan, zoom, and fit without editing; docs stay readable with switchable tabs; HTML-entry types (`page`, `design`, `slides`, `motion`, `design-system`) render inside the sandboxed content origin.
- **HEAD only**: Share links always reflect the artifact's latest (HEAD) version and poll for updates automatically — historical versions, comments, project metadata, and tokens are never exposed.
- **Agent pull links**: `studio share create <id> --kind agent` (or `kind="agent"` in `studio_share` / the Share modal's "Agent pull link" type) returns `<public-origin>/api/share/<token>/pull` — a curl-friendly JSON manifest for other agents, no Studio token required. `GET /api/share/<token>/pull` lists every file (path, size, sha256, content type, download URL) plus zip/export links and copy-paste instructions; `GET /api/share/<token>/pull/files/<path>` downloads one file; `GET /api/share/<token>/pull/archive` streams all files as a zip; `GET /api/share/<token>/pull/export/<format>` renders an export (e.g. `md`). All endpoints follow HEAD, so re-fetching the manifest always reflects the latest version. Revocation and expiry work exactly like view links.
- **Revocation & expiry**: Tokens are 32 random bytes stored only as SHA-256 hashes and shown once at creation. Optional expiry (1–8760 hours) or revoking a link (`studio share revoke <id> <shareId>`, `DELETE /api/artifacts/{id}/shares/{shareId}`, `studio_share(action="revoke")`, or the Share modal) immediately disables access. Soft-deleting an artifact also disables its share links.

---

## Security Model

- **Tokens & Roles**: Tokens use the `ast_` prefix with 32 random bytes and are stored strictly as SHA-256 hashes. `admin` tokens manage tokens and administrative endpoints (`/api/tokens`, `/api/admin/gc`, `/api/admin/shutdown`); `agent` tokens can read and write projects, artifacts, and comments but cannot manage tokens or run admin actions.
- **Browser Sessions**: Browser logins use either a 120-second single-use login link (`/auth/login?code=...`) or manual token entry on `/login`. Sessions are stored as SHA-256 hashes and issued as `HttpOnly`, `SameSite=Strict` cookies (`__Host-as_session` with `Secure` whenever `--public-url` uses HTTPS).
- **Origin & Host Enforcement**: Cross-origin requests (including `Origin: null`) are rejected with HTTP `403`. Cookie-authenticated write methods require a matching `Origin`. Requests carrying an unrecognized `Host` header are rejected with HTTP `421 Misdirected Request` to prevent DNS rebinding (only `GET /healthz` responds on any `Host`).
- **Content Origin Isolation**: Artifact bytes are served exclusively from the separate content origin under signed, immutable URLs (`/c/{cap}/{id}/v{n}/{path}`) with `Content-Security-Policy: sandbox allow-scripts allow-forms allow-modals allow-popups allow-downloads; frame-ancestors <publicOrigin>` (no `allow-same-origin`), `X-Content-Type-Options: nosniff`, and `Referrer-Policy: no-referrer`. The content router ignores cookies and exposes no API, MCP, or WebSocket routes, so artifact JavaScript runs in an opaque origin and cannot access the workbench DOM or APIs. Interactive features such as Design prototype navigation and Motion timeline scrubbing communicate over a scoped `postMessage` bridge (`/__studio/bridge.js`).

---

## Data Layout (`--home`)

All persistent state lives under `--home` (default `~/.artifact-studio`):

```text
~/.artifact-studio/
├── studio.db                     # SQLite database (WAL, schema v2) — opened exclusively by the daemon
├── daemon.lock                   # Exclusive process lock preventing split-brain daemons
├── daemon.json                   # Runtime URLs, addr, pid, mode, version (never contains tokens)
├── token                         # Bootstrap admin token (mode 0600)
├── content.key                   # 32-byte HMAC signing key for /c/* and /dl/* URLs (mode 0600)
├── blobs/sha256/<ab>/<64hex>     # Read-only (0444) content-addressed immutable file blobs
├── artifacts/<id>/               # Materialized HEAD working tree for each artifact
├── exports/<id>/                 # Non-versioned export cache
├── backups/                      # Automatic pre-migration SQLite backups (VACUUM INTO)
├── migrations/
│   ├── v2-report.json            # Summary of v1 -> v2 migration (counts, symlinks, missing dirs, errors)
│   └── v2-quarantine/<id>/       # Non-imported files preserved byte-for-byte during v1 -> v2 migration
└── custom-types/                 # Imported custom artifact type definitions
```

---

## Upgrading from v1

Upgrading an existing v1 `--home` directory is automatic:

1. **Pre-migration backup**: When the v2 daemon opens a v1 database, it first creates a consistent snapshot at `<home>/backups/studio-v1-<timestamp>.db` using `VACUUM INTO`.
2. **Transactional upgrade**: Inside a single SQLite transaction, Artifact Studio creates the v2 tables, inserts the `default` project, hashes existing artifact files into `blobs/sha256/`, records `v1` (`kind: "migrate"`) for each artifact, migrates existing comments onto `v1`, and upgrades the schema to `user_version = 2`.
3. **Zero-copy working trees**: Artifacts already stored under `<home>/artifacts/<id>/` stay in place with no extra copy; artifacts from external directories are materialized into `<home>/artifacts/<id>/` while leaving the original directories untouched.
4. **Safe quarantine (never silent deletion)**: Leftover v1 crash temp files (`.studio-write-*`, `.studio-tmp-*`, etc.), unsafe paths (control characters, backslashes, leading `.studio*`), and case/NFC-colliding paths are copied byte-for-byte with `fsync` into `<home>/migrations/v2-quarantine/<artifactId>/` **before** the transaction commits, then logged in `<home>/migrations/v2-report.json`.
5. **Recovery**: If migration fails for any reason, the transaction rolls back and `studio.db` stays at v1 untouched. Downgrading from v2 back to v1 is not supported automatically; restore the backup from `<home>/backups/` instead.

---

## Troubleshooting

- **`421 Misdirected Request`**: The request's `Host` header does not match `--public-url` or `--content-url`. Ensure your reverse proxy preserves the original `Host` header, and in local mode access the workbench via `http://127.0.0.1:4810` (not `http://localhost:4810`, which is reserved for the content origin).
- **`401 Unauthorized` or `403 Forbidden`**: Check that your token is active (`studio token list`) and passed via `--token`, `STUDIO_TOKEN`, `--token-file`, or `Authorization: Bearer ...`. Remember that `agent` tokens cannot call admin endpoints (`token`, `gc`, `stop`), and browser requests from third-party or `null` origins are rejected by design.
- **`409 version_conflict`**: Another write advanced the artifact past your `base_version`. Call `studio_read` (or `studio history <id>`) to inspect `details.currentVersion`, merge your changes, and retry with the new `base_version`.
- **Snapshot or `png`/`pdf`/`mp4` export fails to launch browser**: Set `CHROME_PATH` to your Chromium/Chrome executable, or run using the provided `Dockerfile` which bundles Chromium, `ffmpeg`, and CJK fonts.
- **Daemon refuses to start (`daemon.lock` held)**: Another daemon is already using the same `--home`. Stop it cleanly with `studio stop` or use an isolated `--home <dir>`.
- **`localStorage` / `sessionStorage` unavailable inside an artifact**: Artifact previews intentionally run in an opaque-origin CSP sandbox without `allow-same-origin` to isolate untrusted code from the workbench control plane. `studio check` emits a `page.local_storage` warning when a `page` manifest declares `local-storage`.

---

## Development & Attributions

```bash
make test      # Run Go -race tests + Vitest unit tests
make build     # Build embedded frontend + single Go binary
make verify    # Run ./scripts/verify.sh (full verification & acceptance gate)
```

See [THIRD_PARTY_NOTICES.md](./THIRD_PARTY_NOTICES.md) for clean-room design attributions and third-party license notices.
