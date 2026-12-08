---
name: studio
description: Create, version, check, and export Artifact Studio artifacts via MCP or CLI.
---

Connect to Artifact Studio over Streamable HTTP (`/mcp`) or the stdio thin client (`studio mcp`).
Once MCP is connected, the server's `initialize` instructions and `studio_*` tool schemas are authoritative.
Use the `studio` CLI (`--server`/`--token`) for shell workflows (`create`, `publish --dir`, `history`, `rollback`, `project`, `export`).
