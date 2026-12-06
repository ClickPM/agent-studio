---
name: studio
description: Create, edit, check, and export Agent Studio artifacts via MCP or CLI.
---

Use MCP (`Artifact`, `ArtifactData`, `ArtifactComments`) or `studio` CLI.
Patch `.dc.html` byte ranges only; run `studio check` before delivery.
Embedded agents must open with `prefer_embedded: true` (never spawn system browser).
