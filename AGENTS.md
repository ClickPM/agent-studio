# Artifact Studio

Single-binary Go daemon + embedded React/PixiJS web workbench for 9 artifact types.

Verify before finishing: `./scripts/verify.sh`

Rules:
- Reuse installed Go/npm libraries over custom re-implementations.
- No fake stubs: real disk, format, and UI operations only.
- Patch `.dc.html` byte ranges only; never rewrite unrelated bytes.
- Prefer tests/linters in `scripts/verify.sh` over prose.
