#!/usr/bin/env bash
set -euo pipefail

export PATH="/opt/homebrew/bin:/usr/local/go/bin:$HOME/go/bin:$PATH"
ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT"

echo "==> [1/6] Go vet & unit/integration tests"
UNFORMATTED=$(gofmt -l ./cmd ./internal ./scripts)
if [ -n "$UNFORMATTED" ]; then
  echo "FAIL: gofmt needed for:" >&2
  echo "$UNFORMATTED" >&2
  exit 1
fi
go vet ./...
go test -race -count=1 ./...

echo "==> [2/6] Frontend typecheck, unit tests & production build"
if [ -f web/package.json ]; then
  npm --prefix web run typecheck
  npm --prefix web run test
  npm --prefix web run build
  rm -rf internal/webui/dist/*
  cp -R web/dist/* internal/webui/dist/
fi

echo "==> [3/6] Single-binary Go build (with embedded web UI)"
mkdir -p bin
go build -o bin/studio ./cmd/studio

echo "==> [4/6] Single-binary E2E smoke test"
SMOKE_HOME=$(mktemp -d "${TMPDIR:-/tmp}/artifact-studio-smoke.XXXXXX")
SMOKE_HOME=$(cd "$SMOKE_HOME" && pwd -P)
SMOKE_PID=""

stop_smoke_daemon() {
  if [ -n "$SMOKE_PID" ]; then
    local pid="$SMOKE_PID"
    SMOKE_PID=""
    if kill -0 "$pid" 2>/dev/null; then
      kill "$pid"
    fi
    wait "$pid" 2>/dev/null || true
  fi
}

cleanup_smoke() {
  local status=$?
  trap - EXIT
  stop_smoke_daemon
  if [ "$status" -ne 0 ] && [ -f "$SMOKE_HOME/serve.log" ]; then
    echo "--- smoke daemon log ---" >&2
    cat "$SMOKE_HOME/serve.log" >&2
  fi
  rm -rf "$SMOKE_HOME"
  exit "$status"
}
trap cleanup_smoke EXIT
trap 'exit 130' INT
trap 'exit 143' TERM

./bin/studio --home "$SMOKE_HOME" types list --json \
  | jq -e '((.types | length) == 9) and (([.types[].id] | unique) == ["data", "design", "design-system", "docs", "motion", "page", "sheets", "slides", "whiteboard"])' >/dev/null

./bin/studio serve --home "$SMOKE_HOME" --addr 127.0.0.1:0 --open-browser never >"$SMOKE_HOME/serve.log" 2>&1 &
SMOKE_PID=$!

for ((attempt = 0; attempt < 100; attempt++)); do
  [ -s "$SMOKE_HOME/daemon.json" ] && break
  if ! kill -0 "$SMOKE_PID" 2>/dev/null; then
    echo "FAIL: smoke daemon exited before writing daemon.json" >&2
    exit 1
  fi
  sleep 0.1
done
if [ ! -s "$SMOKE_HOME/daemon.json" ]; then
  echo "FAIL: smoke daemon did not write daemon.json" >&2
  exit 1
fi

DAEMON_URL=$(jq -er '.url | select(test("^https?://"))' "$SMOKE_HOME/daemon.json")
DAEMON_ADDR=$(jq -er '.addr | select(length > 0)' "$SMOKE_HOME/daemon.json")
SMOKE_TOKEN=$(tr -d '\r\n' <"$SMOKE_HOME/token")
if [ -z "$SMOKE_TOKEN" ]; then
  echo "FAIL: smoke daemon did not write <home>/token" >&2
  exit 1
fi
READY=0
for ((attempt = 0; attempt < 100; attempt++)); do
  if curl -fsS "$DAEMON_URL/healthz" 2>/dev/null | jq -e '.ok == true' >/dev/null; then
    READY=1
    break
  fi
  sleep 0.1
done
if [ "$READY" -ne 1 ]; then
  echo "FAIL: smoke daemon health endpoint did not become ready" >&2
  exit 1
fi
curl -fsS -H "Authorization: Bearer $SMOKE_TOKEN" "$DAEMON_URL/api/health" | jq -e '.ok == true and .mode == "local"' >/dev/null

UI_FILE="$SMOKE_HOME/ui.html"
curl -fsS "$DAEMON_URL/" -o "$UI_FILE"
grep -q "Artifact Studio" "$UI_FILE"
JS_ASSET=$(grep -oE '/assets/[^" ]+\.js' "$UI_FILE" | head -n 1)
if [ -z "$JS_ASSET" ]; then
  echo "FAIL: embedded UI did not reference a built JS asset" >&2
  exit 1
fi
curl -fsS "$DAEMON_URL$JS_ASSET" -o "$SMOKE_HOME/ui.js"
test -s "$SMOKE_HOME/ui.js"

studio_cli() {
  ./bin/studio --home "$SMOKE_HOME" --addr "$DAEMON_ADDR" "$@"
}

DS_JSON=$(studio_cli create design-system --title "Smoke Design System" --json)
DS_ID=$(printf '%s' "$DS_JSON" | jq -er '.artifact.id')
studio_cli ds generate "$DS_ID" --json | jq -e '.ok == true' >/dev/null
studio_cli check "$DS_ID" --json | jq -e '.passed == true' >/dev/null

DESIGN_JSON=$(studio_cli create design --title "Smoke Design" --json)
DESIGN_ID=$(printf '%s' "$DESIGN_JSON" | jq -er '.artifact.id')
studio_cli ds install "$DS_ID" "$DESIGN_ID" --json | jq -e '.ok == true' >/dev/null
studio_cli check "$DESIGN_ID" --json | jq -e '.passed == true' >/dev/null
DESIGN_HTML="$SMOKE_HOME/design.html"
studio_cli export "$DESIGN_ID" --format figma-html --out "$DESIGN_HTML" --json | jq -e --arg path "$DESIGN_HTML" '.path == $path' >/dev/null
test -s "$DESIGN_HTML"
grep -qi '<html' "$DESIGN_HTML"

DESIGN_STANDALONE_HTML="$SMOKE_HOME/design-standalone.html"
studio_cli export "$DESIGN_ID" --format html --out "$DESIGN_STANDALONE_HTML" --json | jq -e --arg path "$DESIGN_STANDALONE_HTML" '.path == $path' >/dev/null
test -s "$DESIGN_STANDALONE_HTML"
grep -qi '<html' "$DESIGN_STANDALONE_HTML"
grep -q 'data-studio-tokens' "$DESIGN_STANDALONE_HTML"
grep -qF '[data-theme="dark"]' "$DESIGN_STANDALONE_HTML"
perl -0777 -ne 'while (/<style\b[^>]*>(.*?)<\/style>/sg) { print "$1\n" }' "$DESIGN_STANDALONE_HTML" >"$SMOKE_HOME/design-standalone-styles.css"
test -s "$SMOKE_HOME/design-standalone-styles.css"
if grep -qE '&#34;|&#39;|&gt;' "$SMOKE_HOME/design-standalone-styles.css"; then
  echo "FAIL: standalone HTML style blocks contain escaped CSS entities" >&2
  exit 1
fi

BOARD_JSON=$(studio_cli create whiteboard --title "Smoke Whiteboard" --json)
BOARD_ID=$(printf '%s' "$BOARD_JSON" | jq -er '.artifact.id')
BOARD_SVG="$SMOKE_HOME/whiteboard.svg"
studio_cli export "$BOARD_ID" --format svg --out "$BOARD_SVG" --json | jq -e --arg path "$BOARD_SVG" '.path == $path' >/dev/null
test -s "$BOARD_SVG"
grep -q '<svg' "$BOARD_SVG"

SLIDES_JSON=$(studio_cli create slides --title "Smoke Slides" --json)
SLIDES_ID=$(printf '%s' "$SLIDES_JSON" | jq -er '.artifact.id')
SLIDES_PPTX="$SMOKE_HOME/slides.pptx"
studio_cli export "$SLIDES_ID" --format pptx --out "$SLIDES_PPTX" --json | jq -e --arg path "$SLIDES_PPTX" '.path == $path' >/dev/null
test -s "$SLIDES_PPTX"
unzip -tq "$SLIDES_PPTX" >/dev/null
unzip -p "$SLIDES_PPTX" ppt/presentation.xml >"$SMOKE_HOME/presentation.xml"
test -s "$SMOKE_HOME/presentation.xml"

DOCS_JSON=$(studio_cli create docs --title "Smoke Docs" --json)
DOCS_ID=$(printf '%s' "$DOCS_JSON" | jq -er '.artifact.id')
DOCS_DOCX="$SMOKE_HOME/docs.docx"
studio_cli export "$DOCS_ID" --format docx --out "$DOCS_DOCX" --json | jq -e --arg path "$DOCS_DOCX" '.path == $path' >/dev/null
test -s "$DOCS_DOCX"
unzip -tq "$DOCS_DOCX" >/dev/null
unzip -p "$DOCS_DOCX" word/document.xml >"$SMOKE_HOME/document.xml"
test -s "$SMOKE_HOME/document.xml"

SHEETS_JSON=$(studio_cli create sheets --title "Smoke Sheets" --json)
SHEETS_ID=$(printf '%s' "$SHEETS_JSON" | jq -er '.artifact.id')
SHEETS_XLSX="$SMOKE_HOME/sheets.xlsx"
studio_cli export "$SHEETS_ID" --format xlsx --out "$SHEETS_XLSX" --json | jq -e --arg path "$SHEETS_XLSX" '.path == $path' >/dev/null
test -s "$SHEETS_XLSX"
unzip -tq "$SHEETS_XLSX" >/dev/null
unzip -p "$SHEETS_XLSX" xl/workbook.xml >"$SMOKE_HOME/workbook.xml"
test -s "$SMOKE_HOME/workbook.xml"

studio_cli skill install --dir "$SMOKE_HOME/skills-test" --json | jq -e '(.installed | length) == 3' >/dev/null
for target in claude codex cursor; do
  test -s "$SMOKE_HOME/skills-test/.$target/skills/studio/SKILL.md"
done

stop_smoke_daemon
if [ -e "$SMOKE_HOME/daemon.json" ]; then
  echo "FAIL: smoke daemon left daemon.json behind after shutdown" >&2
  exit 1
fi

echo "==> [5/6] Executable invariants & prose budget check"
if grep -n "useState" web/packages/canvas-engine/CanvasViewport.tsx >/dev/null; then
  echo "FAIL: CanvasViewport.tsx must not use React useState in the render loop" >&2
  exit 1
fi
if grep -rnE "h-screen|100vh|WaveThreeSlot" web/src/ >/dev/null; then
  echo "FAIL: web/src/ contains forbidden h-screen/100vh or placeholder slot" >&2
  exit 1
fi
if grep -rnE --include='*.go' --include='*.ts' --include='*.tsx' "\b(TODO|FIXME)\b" internal/ cmd/ web/src/ >/dev/null; then
  echo "FAIL: production source contains TODO/FIXME stubs" >&2
  exit 1
fi
AGENTS_BYTES=$(wc -c < AGENTS.md)
SKILL_BYTES=0
if [ -f skills/studio/SKILL.md ]; then
  SKILL_BYTES=$(wc -c < skills/studio/SKILL.md)
fi
if [ "$AGENTS_BYTES" -gt 800 ]; then
  echo "FAIL: AGENTS.md exceeds 800 bytes ($AGENTS_BYTES bytes). Convert rules to tests/linters!"
  exit 1
fi
if [ "$SKILL_BYTES" -gt 600 ]; then
  echo "FAIL: skills/studio/SKILL.md exceeds 600 bytes ($SKILL_BYTES bytes). Keep the skill schema-driven and lean."
  exit 1
fi

echo "==> [6/6] Platform v2 slice acceptance scripts"
# One entry per accepted slice; the lead appends each slice once it passes review.
ACCEPTANCE_SCRIPTS=(
  s1-versioning.sh
  s2-auth-isolation.sh
  s3-publish-api.sh
  s4-mcp.sh
  s5-workbench.sh
  s6-presenter.sh
  s7-guides-ds.sh
  s8-remote-ops.sh
  s9-e2e.sh
)
for script in "${ACCEPTANCE_SCRIPTS[@]}"; do
  echo "--> scripts/acceptance/$script"
  ACC_LOG=$(mktemp "${TMPDIR:-/tmp}/artifact-studio-acceptance.XXXXXX")
  if ! "./scripts/acceptance/$script" >"$ACC_LOG" 2>&1; then
    grep -v '^[0-9]\{4\}/[0-9][0-9]/[0-9][0-9] ' "$ACC_LOG" | tail -n 40 >&2
    rm -f "$ACC_LOG"
    echo "FAIL: scripts/acceptance/$script" >&2
    exit 1
  fi
  grep -E '^PASS ' "$ACC_LOG" || true
  tail -n 1 "$ACC_LOG"
  rm -f "$ACC_LOG"
done

echo "ALL CHECKS PASSED (AGENTS.md = ${AGENTS_BYTES} bytes, studio skill = ${SKILL_BYTES} bytes)"
