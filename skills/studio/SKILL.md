---
name: studio
description: Create, inspect, edit, review, render, and export Agent Studio artifacts through MCP tools or the studio CLI.
---

# Agent Studio

Prefer the MCP tools `Artifact`, `ArtifactData`, and `ArtifactComments`; the CLI
shares the same `STUDIO_HOME`. Start with `Artifact` `quickstart`, create the
chosen type, then `get` it to inspect its marker and files.

Edit structured JSON through `ArtifactData`. For `.dc.html`, patch only the
intended byte ranges and preserve every unrelated source byte. Use review
anchors and the pending-comment queue when collaborating, then resolve feedback
after addressing it.

Before delivery, run `studio check` (or `Artifact` `check`) and fix every error.
Export only in formats declared by the artifact type.

## Browser policy

Embedded agents and workbench panes must open with `prefer_embedded: true`;
never launch a system browser from an embedded agent. Use
`prefer_embedded: false` only when the user explicitly wants a system browser.
Both modes return a live `view_url`.
