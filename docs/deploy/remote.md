# Remote Deployment Guide

Artifact Studio ships as a single binary that runs in either `local` or `remote` mode. In `remote` mode, one server hosts the workbench, HTTP API, Streamable HTTP MCP endpoint, and sandboxed artifact content for agents across multiple machines.

## 1. Two Distinct Hostnames

Remote mode requires two separate origins so agent-authored HTML/JS can never share cookies or DOM access with the workbench control plane:

- **Public origin** (`https://studio.example.com`): serves the workbench SPA, `/api/*`, `/ws`, `/mcp`, `/auth/login`, and signed `/dl/*` downloads.
- **Content origin** (`https://content.example.com`): serves read-only signed artifact files under `/c/{cap}/{id}/v{n}/*` with `Content-Security-Policy: sandbox ...` and no cookies.

Point DNS records for both `studio.example.com` and `content.example.com` to your reverse proxy. The daemon refuses to start if `--public-url` and `--content-url` resolve to the same origin.

## 2. Reverse Proxy (Caddy Example)

The daemon speaks plain HTTP and relies on a reverse proxy to terminate TLS. The proxy **must preserve the incoming `Host` header** — requests carrying an unrecognized `Host` are rejected with HTTP `421 Misdirected Request` to prevent DNS rebinding.

```caddyfile
studio.example.com {
    reverse_proxy 127.0.0.1:4810
}

content.example.com {
    reverse_proxy 127.0.0.1:4810
}
```

Caddy forwards the original `Host` header and WebSocket upgrades by default. For health checks against the backend directly, `GET /healthz` responds with `{"ok":true}` on any `Host`.

## 3. Running the Daemon

### Direct binary

```bash
studio serve \
  --mode remote \
  --addr 127.0.0.1:4810 \
  --home /var/lib/artifact-studio \
  --public-url https://studio.example.com \
  --content-url https://content.example.com
```

When `--public-url` uses `https://`, session cookies are automatically issued with the `__Host-as_session` prefix and the `Secure` attribute. Server-side snapshots, PDFs, and video exports always render through an internal loopback listener (`127.0.0.1:0`), so Chromium does not depend on external DNS hairpins to `studio.example.com` or `content.example.com`.

### Docker container

Build the multi-stage image (includes Chromium, ffmpeg, and CJK fonts):

```bash
docker build -t artifact-studio:latest .
```

Run it with a persistent volume for `/data` and the two origins configured via environment variables:

```bash
docker run -d \
  --name artifact-studio \
  --restart unless-stopped \
  -p 127.0.0.1:4810:4810 \
  -v artifact-studio-data:/data \
  -e STUDIO_PUBLIC_URL=https://studio.example.com \
  -e STUDIO_CONTENT_URL=https://content.example.com \
  artifact-studio:latest
```

## 4. Issuing Per-Agent Tokens

On first startup in `remote` mode, the daemon generates a bootstrap `admin` token and writes it to `<home>/token` (mode `0600`). Keep this admin token private and create dedicated `agent` tokens for each machine or client so version history attributes every write clearly:

```bash
ADMIN_TOKEN=$(cat /var/lib/artifact-studio/token)

studio --server https://studio.example.com --token "$ADMIN_TOKEN" \
  token create laptop/claude-code --role agent --json

studio --server https://studio.example.com --token "$ADMIN_TOKEN" \
  token create desktop/codex --role agent --json
```

Store each issued token on its client machine with mode `0600` (for example `~/.config/artifact-studio/token`). Agent tokens can create/edit projects, artifacts, and comments, but cannot manage tokens or invoke admin endpoints (`/api/admin/gc`, `/api/admin/shutdown`).

To sign in to the web workbench in your browser, either open `https://studio.example.com/login` and paste a token, or generate a 120-second single-use login link:

```bash
studio --server https://studio.example.com --token-file ~/.config/artifact-studio/token login
```

## 5. Connecting Agents

### Option A: Direct Streamable HTTP MCP

Point MCP clients that support Streamable HTTP directly at `https://studio.example.com/mcp` with a Bearer token:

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

### Option B: Local stdio Thin Client (`studio mcp`)

For stdio MCP hosts — or whenever you want local `local_path` uploads, `save_to` export downloads, and automatic local browser opening on remote writes — run the thin client with `--server` and `--token-file`:

```json
{
  "mcpServers": {
    "artifact-studio": {
      "command": "studio",
      "args": [
        "mcp",
        "--server", "https://studio.example.com",
        "--token-file", "/path/to/agent.token"
      ]
    }
  }
}
```

In remote mode, the server never opens a browser on the host. When no workbench tab is connected with Follow enabled, the server returns `presented.mode = "none"` alongside a short-lived `loginUrl`, and `studio mcp` opens that link once in your local browser.

### Remote CLI usage

All artifact, project, history, rollback, and export CLI commands work over HTTP without creating a local database:

```bash
studio --server https://studio.example.com --token-file ~/.config/artifact-studio/token \
  publish --type page --title "Landing" --dir ./site --json
```

## 6. Maintenance & Operations

- **Garbage collection**: the daemon runs GC automatically every 6 hours (`--purge-after 30d`, `--blob-grace 24h`) to purge expired soft-deleted artifacts, unreferenced blobs, and expired sessions/login codes. Admins can also trigger GC on demand:
  ```bash
  studio --server https://studio.example.com --token "$ADMIN_TOKEN" \
    gc --purge-after 30d --blob-grace 24h --json
  ```
- **Graceful shutdown**: send `SIGTERM` to the daemon process or run `studio stop` with an admin token. Shutdown closes active HTTP/MCP/WebSocket sessions, removes `daemon.json`, and releases `daemon.lock`.

## 7. Security Notes

- Always place the server in a network without access to sensitive internal metadata services or private LAN endpoints, because server-side headless Chromium executes artifact JavaScript during snapshot/PDF/video rendering and `taste` fetches user-supplied URLs.
- Keep `studio.example.com` and `content.example.com` on distinct hostnames (never the same origin).
- Artifact documents run in an opaque-origin CSP sandbox (`sandbox allow-scripts ...` without `allow-same-origin`), so `localStorage`, `sessionStorage`, `IndexedDB`, and same-origin nested iframes are intentionally unavailable inside artifacts.
