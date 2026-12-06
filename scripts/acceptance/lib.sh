#!/usr/bin/env bash
# Shared helpers for platform-v2 acceptance scripts. Owned by the lead; slice
# implementers must not edit files under scripts/acceptance/.
set -euo pipefail

export PATH="/opt/homebrew/bin:/usr/local/go/bin:$HOME/go/bin:$PATH"
ACC_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
ACC_TMP="$(mktemp -d "${TMPDIR:-/tmp}/as-acceptance.XXXXXX")"
ACC_TMP="$(cd "$ACC_TMP" && pwd -P)"
ACC_BIN="$ACC_TMP/studio"
ACC_PIDS=()
ACC_LOGS=()
ACC_FAILED=0
HTTP_STATUS=""
HTTP_BODY_FILE="$ACC_TMP/last-body"
HTTP_HEADERS_FILE="$ACC_TMP/last-headers"

# Design doc §8: when STUDIO_OPENER is set, the daemon and the stdio thin
# client run it with the URL instead of the system opener. Acceptance runs
# must never open the user's real browser, so every script records opens here.
ACC_OPENER_LOG="$ACC_TMP/opener.log"
cat >"$ACC_TMP/opener.sh" <<'EOF'
#!/bin/sh
printf '%s\n' "$*" >>"$(dirname "$0")/opener.log"
EOF
chmod +x "$ACC_TMP/opener.sh"
export STUDIO_OPENER="$ACC_TMP/opener.sh"
: >"$ACC_OPENER_LOG"

acc_log() { printf '  [acc] %s\n' "$*" >&2; }
acc_pass() { printf 'PASS %s\n' "$*"; }
acc_fail() {
  printf 'FAIL %s\n' "$*" >&2
  ACC_FAILED=1
  exit 1
}

acc_cleanup() {
  local status=$?
  trap - EXIT
  local pid
  for pid in "${ACC_PIDS[@]:-}"; do
    [ -n "$pid" ] || continue
    if kill -0 "$pid" 2>/dev/null; then kill "$pid" 2>/dev/null || true; fi
    wait "$pid" 2>/dev/null || true
  done
  if [ "$status" -ne 0 ]; then
    local log
    for log in "${ACC_LOGS[@]:-}"; do
      [ -n "$log" ] && [ -f "$log" ] || continue
      echo "--- $log (tail) ---" >&2
      tail -n 60 "$log" >&2 || true
    done
    if [ -f "$HTTP_BODY_FILE" ]; then
      echo "--- last HTTP body (status $HTTP_STATUS) ---" >&2
      head -c 4000 "$HTTP_BODY_FILE" >&2 || true
      echo >&2
    fi
  fi
  if [ -n "${ACC_KEEP_TMP:-}" ]; then
    echo "acceptance temp kept at $ACC_TMP" >&2
  else
    rm -rf "$ACC_TMP"
  fi
  exit "$status"
}
trap acc_cleanup EXIT
trap 'exit 130' INT
trap 'exit 143' TERM

# acc_build rebuilds the workbench bundle and syncs it into internal/webui/dist
# (the go:embed source, same steps as verify.sh) so the binary never embeds a
# stale UI; both dist directories are gitignored.
acc_build() {
  (cd "$ACC_ROOT" && npm --prefix web run build >"$ACC_TMP/web-build.log" 2>&1) || { cat "$ACC_TMP/web-build.log" >&2; acc_fail "web build failed"; }
  (cd "$ACC_ROOT" && rm -rf internal/webui/dist/* && cp -R web/dist/* internal/webui/dist/) || acc_fail "web bundle sync failed"
  (cd "$ACC_ROOT" && go build -o "$ACC_BIN" ./cmd/studio)
}

# acc_start_daemon <home> [extra serve args...]
# Sets DAEMON_URL, DAEMON_ADDR, DAEMON_PID, DAEMON_HOME, TOKEN (when <home>/token exists).
acc_start_daemon() {
  local home="$1"
  shift
  mkdir -p "$home"
  local log="$home/serve-$(date +%s)-$RANDOM.log"
  ACC_LOGS+=("$log")
  "$ACC_BIN" serve --home "$home" --addr 127.0.0.1:0 "$@" >"$log" 2>&1 &
  DAEMON_PID=$!
  ACC_PIDS+=("$DAEMON_PID")
  DAEMON_HOME="$home"
  local attempt
  for ((attempt = 0; attempt < 150; attempt++)); do
    if [ -s "$home/daemon.json" ] && jq -e --argjson pid "$DAEMON_PID" '.pid == $pid' "$home/daemon.json" >/dev/null 2>&1; then
      break
    fi
    kill -0 "$DAEMON_PID" 2>/dev/null || acc_fail "daemon exited during startup (see $log)"
    sleep 0.1
  done
  [ -s "$home/daemon.json" ] || acc_fail "daemon did not write daemon.json"
  DAEMON_URL=$(jq -er '.url' "$home/daemon.json")
  DAEMON_ADDR=$(jq -er '.addr' "$home/daemon.json")
  TOKEN=""
  if [ -s "$home/token" ]; then TOKEN=$(tr -d '\r\n' <"$home/token"); fi
  for ((attempt = 0; attempt < 100; attempt++)); do
    if curl -fsS "http://$DAEMON_ADDR/healthz" >/dev/null 2>&1 || curl -fsS "$DAEMON_URL/api/health" >/dev/null 2>&1; then
      return 0
    fi
    if [ -n "$TOKEN" ] && curl -fsS -H "Authorization: Bearer $TOKEN" "$DAEMON_URL/api/health" >/dev/null 2>&1; then
      return 0
    fi
    sleep 0.1
  done
  acc_fail "daemon health endpoint never became ready"
}

acc_stop_daemon() {
  local pid="${DAEMON_PID:-}"
  [ -n "$pid" ] || return 0
  if kill -0 "$pid" 2>/dev/null; then kill "$pid"; fi
  wait "$pid" 2>/dev/null || true
  DAEMON_PID=""
}

# api <METHOD> <PATH-or-URL> [curl args...]
# Writes the body to $HTTP_BODY_FILE, headers to $HTTP_HEADERS_FILE and the
# status to $HTTP_STATUS. Adds the bearer token when TOKEN is set and the
# caller did not pass NO_AUTH=1.
api() {
  local method="$1" target="$2"
  shift 2
  local url="$target"
  case "$target" in http://* | https://*) ;; *) url="$DAEMON_URL$target" ;; esac
  local auth=()
  if [ -n "${TOKEN:-}" ] && [ -z "${NO_AUTH:-}" ]; then auth=(-H "Authorization: Bearer $TOKEN"); fi
  HTTP_STATUS=$(curl -sS -X "$method" -o "$HTTP_BODY_FILE" -D "$HTTP_HEADERS_FILE" -w '%{http_code}' ${auth[@]+"${auth[@]}"} "$@" "$url")
}

# api_json <METHOD> <PATH> <JSON-body> [curl args...]
api_json() {
  local method="$1" target="$2" body="$3"
  shift 3
  api "$method" "$target" -H 'Content-Type: application/json' --data-binary "$body" "$@"
}

body() { cat "$HTTP_BODY_FILE"; }
jbody() { jq -er "$1" "$HTTP_BODY_FILE"; }

expect_status() {
  local want="$1" what="${2:-request}"
  [ "$HTTP_STATUS" = "$want" ] || acc_fail "$what: expected HTTP $want, got $HTTP_STATUS: $(head -c 600 "$HTTP_BODY_FILE")"
}

assert_eq() {
  local actual="$1" expected="$2" what="$3"
  [ "$actual" = "$expected" ] || acc_fail "$what: expected [$expected], got [$actual]"
}

db() {
  sqlite3 -readonly -batch -noheader "${DB_HOME:-$DAEMON_HOME}/studio.db" "$1"
}

sha256_file() { shasum -a 256 "$1" | cut -d' ' -f1; }
sha256_string() { printf '%s' "$1" | shasum -a 256 | cut -d' ' -f1; }
urlenc() { jq -rn --arg v "$1" '$v|@uri'; }

# Lists "<path> <sha256>" for every regular file under a directory, byte-sorted.
tree_manifest() {
  local dir="$1"
  (
    cd "$dir"
    find . -type f -print | sed 's|^\./||' | LC_ALL=C sort | while IFS= read -r file; do
      printf '%s %s\n' "$file" "$(sha256_file "$file")"
    done
  )
}

head_manifest() {
  local id="$1"
  db "SELECT vf.path || ' ' || vf.blob_sha256 FROM version_files vf JOIN versions v ON v.id = vf.version_id JOIN artifacts a ON a.id = v.artifact_id WHERE a.id = '$id' AND v.number = a.current_version ORDER BY vf.path;"
}

version_count() { db "SELECT count(*) FROM versions WHERE artifact_id = '$1';"; }
current_version() { db "SELECT current_version FROM artifacts WHERE id = '$1';"; }

# check_invariants: design doc §5.3 for every live artifact in DAEMON_HOME.
check_invariants() {
  local home="${DB_HOME:-$DAEMON_HOME}" id cur max cnt mat
  for id in $(db "SELECT id FROM artifacts WHERE deleted_at IS NULL ORDER BY id;"); do
    cur=$(db "SELECT current_version FROM artifacts WHERE id = '$id';")
    max=$(db "SELECT coalesce(max(number), 0) FROM versions WHERE artifact_id = '$id';")
    cnt=$(db "SELECT count(*) FROM versions WHERE artifact_id = '$id';")
    mat=$(db "SELECT materialized_version FROM artifacts WHERE id = '$id';")
    assert_eq "$cur" "$max" "artifact $id current_version == max(number)"
    assert_eq "$cnt" "$max" "artifact $id version numbers are contiguous"
    assert_eq "$mat" "$cur" "artifact $id materialized_version == current_version"
    local expected actual
    expected=$(head_manifest "$id")
    actual=$(tree_manifest "$home/artifacts/$id")
    if [ "$expected" != "$actual" ]; then
      diff <(printf '%s\n' "$expected") <(printf '%s\n' "$actual") >&2 || true
      acc_fail "artifact $id work tree differs from HEAD manifest"
    fi
  done
  local sha file
  for sha in $(db "SELECT DISTINCT blob_sha256 FROM version_files ORDER BY 1;"); do
    file="$home/blobs/sha256/${sha:0:2}/$sha"
    [ -f "$file" ] || acc_fail "blob file missing for $sha"
    assert_eq "$(sha256_file "$file")" "$sha" "blob $sha content hash"
    assert_eq "$(db "SELECT count(*) FROM blobs WHERE sha256 = '$sha';")" "1" "blobs row for $sha"
  done
}

find_browser() {
  if [ -n "${CHROME_PATH:-}" ] && [ -x "$CHROME_PATH" ]; then echo "$CHROME_PATH"; return; fi
  local candidate
  for candidate in \
    "/Applications/Google Chrome.app/Contents/MacOS/Google Chrome" \
    "/Applications/Chromium.app/Contents/MacOS/Chromium" \
    "/Applications/ego lite.app/Contents/MacOS/ego lite" \
    "/Applications/Microsoft Edge.app/Contents/MacOS/Microsoft Edge" \
    /usr/bin/chromium /usr/bin/chromium-browser /usr/bin/google-chrome; do
    if [ -x "$candidate" ]; then echo "$candidate"; return; fi
  done
}

# --- MCP over Streamable HTTP (/mcp) ---
MCP_SESSION=""
MCP_ID=0
MCP_OUT="$ACC_TMP/mcp.json"

# mcp_rpc <method> <params-json> [extra curl args]  -> response object in $MCP_OUT
mcp_rpc() {
  local method="$1" params="$2"
  shift 2
  MCP_ID=$((MCP_ID + 1))
  local payload
  payload=$(jq -cn --arg m "$method" --argjson p "$params" --argjson id "$MCP_ID" '{jsonrpc:"2.0", id:$id, method:$m, params:$p}')
  local session=()
  if [ -n "$MCP_SESSION" ]; then session=(-H "Mcp-Session-Id: $MCP_SESSION"); fi
  api POST /mcp -H 'Content-Type: application/json' -H 'Accept: application/json, text/event-stream' ${session[@]+"${session[@]}"} --data-binary "$payload" "$@"
  if grep -qi '^Content-Type: text/event-stream' "$HTTP_HEADERS_FILE"; then
    sed -n 's/^data: //p' "$HTTP_BODY_FILE" | jq -c --argjson id "$MCP_ID" 'select(.id == $id)' >"$MCP_OUT"
  else
    cp "$HTTP_BODY_FILE" "$MCP_OUT"
  fi
}

mcp_notify() {
  local payload
  payload=$(jq -cn --arg m "$1" '{jsonrpc:"2.0", method:$m}')
  api POST /mcp -H 'Content-Type: application/json' -H 'Accept: application/json, text/event-stream' -H "Mcp-Session-Id: $MCP_SESSION" --data-binary "$payload"
}

mcp_init() {
  MCP_SESSION=""
  mcp_rpc initialize "{\"protocolVersion\":\"2025-06-18\",\"capabilities\":{},\"clientInfo\":{\"name\":\"$1\",\"version\":\"$2\"}}"
  expect_status 200 "MCP initialize"
  MCP_SESSION=$(grep -i '^Mcp-Session-Id:' "$HTTP_HEADERS_FILE" | tr -d '\r' | sed -E 's/^[^:]+: *//')
  [ -n "$MCP_SESSION" ] || acc_fail "initialize returned no Mcp-Session-Id"
  mcp_notify notifications/initialized
}

# tool <name> <args-json>: calls the tool; $TOOL_JSON holds the parsed JSON text payload.
TOOL_JSON="$ACC_TMP/tool.json"
tool() {
  mcp_rpc tools/call "$(jq -cn --arg n "$1" --argjson a "$2" '{name:$n, arguments:$a}')"
  expect_status 200 "tools/call $1"
  jq -e '.result' "$MCP_OUT" >/dev/null || acc_fail "tools/call $1 returned no result: $(cat "$MCP_OUT")"
  jq -r '[.result.content[] | select(.type=="text") | .text][0] // "null"' "$MCP_OUT" >"$TOOL_JSON"
}
tool_ok() {
  tool "$1" "$2"
  if [ "$(jq -r '.result.isError // false' "$MCP_OUT")" = "true" ]; then acc_fail "$1 failed: $(cat "$TOOL_JSON")"; fi
}
tool_err() {
  local want="$3"
  tool "$1" "$2"
  [ "$(jq -r '.result.isError // false' "$MCP_OUT")" = "true" ] || acc_fail "$1 $2 should fail with $want: $(cat "$TOOL_JSON")"
  assert_eq "$(jq -r .code "$TOOL_JSON")" "$want" "$1 error code"
}
tj() { jq -er "$1" "$TOOL_JSON"; }

# --- real-browser UI probe (scripts/acceptance/uiprobe) ---
ACC_PROBE="$ACC_TMP/uiprobe"
PROBE_PID=""
acc_build_probe() {
  (cd "$ACC_ROOT" && go build -o "$ACC_PROBE" ./scripts/acceptance/uiprobe)
}

# probe_run <name> <profile-dir>: runs $ACC_TMP/<name>.json, output in $ACC_TMP/<name>.out
probe_run() {
  local name="$1" profile="$2"
  mkdir -p "$profile"
  if ! "$ACC_PROBE" --browser "$BROWSER" --profile "$profile" --steps "$ACC_TMP/$name.json" >"$ACC_TMP/$name.out" 2>"$ACC_TMP/$name.err"; then
    cat "$ACC_TMP/$name.out" "$ACC_TMP/$name.err" >&2
    acc_fail "UI probe '$name' failed"
  fi
}

# probe_start <name> <profile-dir>: like probe_run, in the background (PROBE_PID).
probe_start() {
  local name="$1" profile="$2"
  mkdir -p "$profile"
  "$ACC_PROBE" --browser "$BROWSER" --profile "$profile" --steps "$ACC_TMP/$name.json" >"$ACC_TMP/$name.out" 2>"$ACC_TMP/$name.err" &
  PROBE_PID=$!
  ACC_PIDS+=("$PROBE_PID")
}

# probe_await <name> <marker-file>: wait until the background probe touches the marker.
probe_await() {
  local name="$1" marker="$2" attempt
  for ((attempt = 0; attempt < 600; attempt++)); do
    [ -e "$marker" ] && return 0
    if ! kill -0 "$PROBE_PID" 2>/dev/null; then
      wait "$PROBE_PID" 2>/dev/null || true
      cat "$ACC_TMP/$name.out" "$ACC_TMP/$name.err" >&2
      acc_fail "UI probe '$name' exited before reaching $(basename "$marker")"
    fi
    sleep 0.1
  done
  acc_fail "UI probe '$name' never reached $(basename "$marker")"
}

# probe_finish <name>: wait for the background probe and require success.
probe_finish() {
  local name="$1"
  if ! wait "$PROBE_PID"; then
    cat "$ACC_TMP/$name.out" "$ACC_TMP/$name.err" >&2
    acc_fail "UI probe '$name' failed"
  fi
  PROBE_PID=""
}

# probe_value <name> <label>: the value printed by the step carrying that label.
probe_value() { jq -r --arg l "$2" 'select(.label == $l) | .value' "$ACC_TMP/$1.out"; }

# dump_dom <profile-dir> <url> [budget-ms]
dump_dom() {
  "$BROWSER" --headless=new --disable-gpu --no-first-run --no-default-browser-check \
    --user-data-dir="$1" --virtual-time-budget="${3:-6000}" --dump-dom "$2" 2>/dev/null
}
