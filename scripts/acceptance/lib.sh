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

acc_build() {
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
    if curl -fsS "$DAEMON_URL/healthz" >/dev/null 2>&1 || curl -fsS "$DAEMON_URL/api/health" >/dev/null 2>&1; then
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

# dump_dom <profile-dir> <url> [budget-ms]
dump_dom() {
  "$BROWSER" --headless=new --disable-gpu --no-first-run --no-default-browser-check \
    --user-data-dir="$1" --virtual-time-budget="${3:-6000}" --dump-dom "$2" 2>/dev/null
}
