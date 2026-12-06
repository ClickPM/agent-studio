#!/usr/bin/env bash
set -euo pipefail

export PATH="/opt/homebrew/bin:/usr/local/go/bin:$HOME/go/bin:$PATH"
ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT"

echo "==> [1/5] Go vet & unit/integration tests"
go vet ./...
go test -race -count=1 ./...

echo "==> [2/5] Frontend typecheck, unit tests & production build"
if [ -f web/package.json ]; then
  npm --prefix web run typecheck
  npm --prefix web run test
  npm --prefix web run build
  rm -rf internal/webui/dist/*
  cp -R web/dist/* internal/webui/dist/
fi

echo "==> [3/5] Single-binary Go build (with embedded web UI)"
mkdir -p bin
go build -o bin/studio ./cmd/studio

echo "==> [4/5] Binary smoke test (version, types, conformance)"
./bin/studio types list --json > /dev/null

echo "==> [5/5] Agent-facing prose budget check"
AGENTS_BYTES=$(wc -c < AGENTS.md)
if [ "$AGENTS_BYTES" -gt 2500 ]; then
  echo "FAIL: AGENTS.md exceeds 2500 bytes ($AGENTS_BYTES bytes). Convert rules to tests/linters!"
  exit 1
fi

echo "ALL CHECKS PASSED (AGENTS.md = ${AGENTS_BYTES} bytes)"
