#!/usr/bin/env bash
# S8 acceptance (design doc §3, §5.4, §10): remote mode end to end from
# "other machines" (CLI + stdio thin client with only a URL and a token),
# server-side rendering through the internal render listener when the public
# hosts are unreachable, gc, stop, idle exit that respects open workbench tabs,
# cross-platform builds and the container recipe.
source "$(dirname "${BASH_SOURCE[0]}")/lib.sh"

free_port() { python3 -c 'import socket; s=socket.socket(); s.bind(("127.0.0.1",0)); print(s.getsockname()[1]); s.close()'; }
opens() { wc -l <"$ACC_OPENER_LOG" | tr -d ' '; }

acc_build
acc_build_probe
BROWSER=$(find_browser || true)
[ -n "$BROWSER" ] || acc_fail "no Chromium-family browser found (set CHROME_PATH)"
export CHROME_PATH="$BROWSER"

# --- cross-platform builds ---
for target in linux/amd64 linux/arm64 windows/amd64 darwin/arm64 darwin/amd64; do
  (cd "$ACC_ROOT" && CGO_ENABLED=0 GOOS=${target%/*} GOARCH=${target#*/} go build -o "$ACC_TMP/xbuild-${target%/*}-${target#*/}" ./cmd/studio) || acc_fail "cross build $target"
done
(cd "$ACC_ROOT" && GOOS=windows GOARCH=amd64 go vet ./...) || acc_fail "go vet for windows"
acc_pass "CGO-free builds for linux/windows/darwin and windows vet"

# --- remote mode, reachable on a known port, used from other machines ---
P=$(free_port)
RPUB="http://127.0.0.1:$P"
RH="$ACC_TMP/remote-home"
acc_start_daemon "$RH" --mode remote --addr "127.0.0.1:$P" --public-url "$RPUB" --content-url "http://localhost:$P"
DB_HOME="$RH"
ADMIN="$TOKEN"
api GET /api/auth/whoami
expect_status 200 "remote admin whoami"
assert_eq "$(jbody .tokenName)|$(jbody .role)" "admin|admin" "remote bootstrap token is named admin"
OTHER="$ACC_TMP/other-machine"
mkdir -p "$OTHER"
if "$ACC_BIN" --home "$OTHER" --server "$RPUB" project list --json >"$ACC_TMP/notoken.out" 2>&1; then
  acc_fail "CLI against a remote server without a token succeeded"
fi
grep -qi 'token' "$ACC_TMP/notoken.out" || acc_fail "missing-token error does not mention the token"
MAC=$("$ACC_BIN" --home "$OTHER" --server "$RPUB" --token "$ADMIN" token create mac/claude-code --role agent --json | jq -er .token)
WIN=$("$ACC_BIN" --home "$OTHER" --server "$RPUB" --token "$ADMIN" token create win/codex --role agent --json | jq -er .token)
mkdir -p "$ACC_TMP/site"
printf '<!doctype html><h1>from mac</h1>' >"$ACC_TMP/site/index.html"
PUB=$("$ACC_BIN" --home "$OTHER" --server "$RPUB" --token "$MAC" publish --type page --title "Shared" --dir "$ACC_TMP/site" --json)
SHARED=$(printf '%s' "$PUB" | jq -er .artifact.id)
[ ! -e "$OTHER/studio.db" ] || acc_fail "remote CLI created a local database"
[ ! -e "$OTHER/token" ] || acc_fail "remote CLI wrote a local token"
printf '%s\n' "$WIN" >"$ACC_TMP/win.token"
chmod 600 "$ACC_TMP/win.token"
printf 'binary\001payload' >"$ACC_TMP/win-asset.bin"
OPENS_BEFORE=$(opens)
{
  echo '{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"codex","version":"0.9"}}}'
  sleep 0.5
  echo '{"jsonrpc":"2.0","method":"notifications/initialized"}'
  jq -cn --arg id "$SHARED" --arg lp "$ACC_TMP/win-asset.bin" '{jsonrpc:"2.0",id:2,method:"tools/call",params:{name:"studio_publish",arguments:{artifact_id:$id,base_version:1,files:[{path:"index.html",content:"<!doctype html><h1>from windows</h1>"},{path:"asset.bin",local_path:$lp}],message:"windows edit"}}}'
  sleep 2
  jq -cn --arg id "$SHARED" '{jsonrpc:"2.0",id:3,method:"tools/call",params:{name:"studio_publish",arguments:{artifact_id:$id,base_version:1,files:[{path:"index.html",content:"stale"}]}}}'
  sleep 1.5
} | "$ACC_BIN" mcp --server "$RPUB" --token-file "$ACC_TMP/win.token" >"$ACC_TMP/win.out" 2>"$ACC_TMP/win.err" || true
ACC_LOGS+=("$ACC_TMP/win.err")
jq -s -e 'map(select(.id==2)) | .[0].result.isError != true' "$ACC_TMP/win.out" >/dev/null || acc_fail "remote thin-client publish failed: $(cat "$ACC_TMP/win.out")"
jq -s -e 'map(select(.id==2)) | .[0].result.content[0].text | fromjson | .presented.mode == "none"' "$ACC_TMP/win.out" >/dev/null || acc_fail "remote server must not present server-side"
jq -s -e 'map(select(.id==3)) | .[0].result.isError == true and (.[0].result.content[0].text | fromjson | .code == "version_conflict")' "$ACC_TMP/win.out" >/dev/null || acc_fail "stale remote write was not a version_conflict"
assert_eq "$(opens)" "$((OPENS_BEFORE + 1))" "thin client opened the remote loginUrl locally once"
case "$(tail -n 1 "$ACC_OPENER_LOG")" in "$RPUB/auth/login?"*) ;; *) acc_fail "thin client opened something other than the remote login link" ;; esac
assert_eq "$(db "SELECT group_concat(number || ':' || token_name, ',') FROM (SELECT * FROM versions WHERE artifact_id = '$SHARED' ORDER BY number);")" "1:mac/claude-code,2:win/codex" "per-machine token attribution"
assert_eq "$(db "SELECT agent_label FROM versions WHERE artifact_id = '$SHARED' AND number = 2;")" "codex/0.9" "thin client forwards the host clientInfo as the agent label"
assert_eq "$(sha256_file "$RH/artifacts/$SHARED/asset.bin")" "$(sha256_file "$ACC_TMP/win-asset.bin")" "remote local_path upload"
check_invariants
acc_stop_daemon
acc_pass "remote mode: token-gated CLI and thin client from other machines, attribution per token, conflicts, local open of loginUrl"

# --- rendering via the internal listener when public hosts do not resolve ---
XH="$ACC_TMP/unreachable-home"
acc_start_daemon "$XH" --mode remote --public-url https://as.test --content-url https://content.as.test
DB_HOME="$XH"
R="$DAEMON_URL"
case "$R" in https://as.test*) R="http://$DAEMON_ADDR" ;; esac
XTOKEN="$TOKEN"
NO_AUTH=1 api_json POST "$R/api/artifacts" '{"type":"page","title":"Render me","files":[{"path":"index.html","content":"<!doctype html><body style=\"background:#123456\"><h1>render</h1></body>"}]}' -H "Authorization: Bearer $XTOKEN" -H 'Host: as.test'
expect_status 201 "create on unreachable remote"
XID=$(jbody .artifact.id)
NO_AUTH=1 api_json POST "$R/api/artifacts/$XID/snapshot" '{"width":640,"height":400}' -H "Authorization: Bearer $XTOKEN" -H 'Host: as.test'
expect_status 200 "remote snapshot"
DL=$(jbody .downloadUrl)
case "$DL" in https://as.test/dl/*) ;; *) acc_fail "remote downloadUrl must be on the public URL: $DL" ;; esac
NO_AUTH=1 api GET "$R${DL#https://as.test}" -H 'Host: as.test'
expect_status 200 "remote signed download"
head -c 8 "$HTTP_BODY_FILE" | od -An -tx1 | tr -d ' \n' | grep -q '^89504e470d0a1a0a' || acc_fail "remote snapshot is not a PNG"
NO_AUTH=1 api_json POST "$R/api/artifacts/$XID/export" '{"format":"pdf"}' -H "Authorization: Bearer $XTOKEN" -H 'Host: as.test'
expect_status 200 "remote PDF export"
DL=$(jbody .downloadUrl)
NO_AUTH=1 api GET "$R${DL#https://as.test}" -H 'Host: as.test'
head -c 5 "$HTTP_BODY_FILE" | grep -q '%PDF-' || acc_fail "remote PDF export is not a PDF"
acc_stop_daemon
acc_pass "server-side snapshot/PDF render through the internal listener with unreachable public hosts"

# --- gc ---
H="$ACC_TMP/home"
acc_start_daemon "$H"
DB_HOME="$H"
api_json POST /api/tokens '{"name":"plain-agent","role":"agent"}'
AGENT=$(jbody .token)
UNIQUE="unique content $(date +%s)-$RANDOM"
api_json POST /api/artifacts "$(jq -n --arg c "$UNIQUE" '{type:"page",title:"Doomed",files:[{path:"only-here.txt",content:$c}]}')"
DOOMED=$(jbody .artifact.id)
api_json POST /api/artifacts '{"type":"page","title":"Keeper"}'
KEEPER=$(jbody .artifact.id)
UNIQUE_SHA=$(sha256_string "$UNIQUE")
head -c 4096 /dev/urandom >"$ACC_TMP/orphan.bin"
api POST /api/blobs -H 'Content-Type: application/octet-stream' --data-binary "@$ACC_TMP/orphan.bin"
expect_status 201 "upload orphan blob"
ORPHAN=$(jbody .sha256)
api DELETE "/api/artifacts/$DOOMED"
expect_status 200 "soft delete"
NO_AUTH=1 api_json POST /api/admin/gc '{}' -H "Authorization: Bearer $AGENT"
expect_status 403 "agent cannot run gc"
"$ACC_BIN" --home "$H" --addr "$DAEMON_ADDR" gc --json >"$ACC_TMP/gc1.json" || acc_fail "studio gc (defaults)"
jq -e '.purgedArtifacts == 0 and .deletedBlobs == 0' "$ACC_TMP/gc1.json" >/dev/null || acc_fail "default gc removed fresh data: $(cat "$ACC_TMP/gc1.json")"
[ -d "$H/artifacts/$DOOMED" ] || acc_fail "default gc purged a recently deleted artifact"
"$ACC_BIN" --home "$H" --addr "$DAEMON_ADDR" gc --purge-after 0s --blob-grace 0s --json >"$ACC_TMP/gc2.json" || acc_fail "studio gc (immediate)"
jq -e '.purgedArtifacts == 1 and .deletedBlobs >= 2 and .freedBytes > 0' "$ACC_TMP/gc2.json" >/dev/null || acc_fail "immediate gc result: $(cat "$ACC_TMP/gc2.json")"
assert_eq "$(db "SELECT count(*) FROM artifacts WHERE id = '$DOOMED';")|$(db "SELECT count(*) FROM versions WHERE artifact_id = '$DOOMED';")" "0|0" "purged artifact rows"
[ ! -e "$H/artifacts/$DOOMED" ] || acc_fail "purged artifact work tree remains"
for sha in "$UNIQUE_SHA" "$ORPHAN"; do
  [ ! -e "$H/blobs/sha256/${sha:0:2}/$sha" ] || acc_fail "unreferenced blob $sha survived gc"
  assert_eq "$(db "SELECT count(*) FROM blobs WHERE sha256 = '$sha';")" "0" "blobs row for $sha"
done
[ -d "$H/artifacts/$KEEPER" ] || acc_fail "gc touched a live artifact"
check_invariants
acc_pass "gc: admin only, respects purge-after and blob grace, purges rows/work tree/unreferenced blobs, keeps shared blobs"

# --- stop ---
OLD_PID=$DAEMON_PID
"$ACC_BIN" --home "$H" stop --json >"$ACC_TMP/stop.json" || acc_fail "studio stop"
for ((i = 0; i < 100; i++)); do kill -0 "$OLD_PID" 2>/dev/null || break; sleep 0.1; done
if kill -0 "$OLD_PID" 2>/dev/null; then acc_fail "studio stop did not stop the daemon"; fi
[ ! -e "$H/daemon.json" ] || acc_fail "stop left daemon.json behind"
"$ACC_BIN" --home "$H" stop --json >"$ACC_TMP/stop2.json" 2>&1 && jq -e '.running == false' "$ACC_TMP/stop2.json" >/dev/null || acc_fail "stop on a stopped home must report running:false"
acc_start_daemon "$H"
acc_stop_daemon
acc_pass "studio stop shuts the daemon down cleanly and releases the home"

# --- idle exit waits while a workbench tab is connected ---
IH="$ACC_TMP/idle-home"
acc_start_daemon "$IH" --idle-timeout 3s
IPID=$DAEMON_PID
api_json POST /api/auth/login-links '{"next":"/"}'
LOGIN=$(jbody .url)
cat >"$ACC_TMP/idle-tab.json" <<EOF
[
  {"nav": "$LOGIN"},
  {"waitSelector": "[data-testid=connection-status][data-connected=true]"},
  {"sleepMs": 7000},
  {"waitSelector": "[data-testid=connection-status][data-connected=true]", "timeoutMs": 1000}
]
EOF
probe_run idle-tab "$ACC_TMP/profile-idle"
kill -0 "$IPID" 2>/dev/null || acc_fail "daemon idled out while a workbench tab was connected"
for ((i = 0; i < 150; i++)); do kill -0 "$IPID" 2>/dev/null || break; sleep 0.1; done
if kill -0 "$IPID" 2>/dev/null; then acc_fail "daemon did not idle out after the tab closed"; fi
[ ! -e "$IH/daemon.json" ] || acc_fail "idle exit left daemon.json behind"
acc_pass "idle timeout counts connected workbench tabs as activity"

# --- container recipe and deployment doc (static: no container runtime required) ---
DF="$ACC_ROOT/Dockerfile"
[ -f "$DF" ] || acc_fail "Dockerfile missing"
grep -qiE '^FROM .+ AS ' "$DF" || acc_fail "Dockerfile is not multi-stage"
grep -q 'npm ci' "$DF" && grep -q 'go build' "$DF" || acc_fail "Dockerfile must build the web UI and the Go binary"
grep -qi 'chromium' "$DF" && grep -qi 'ffmpeg' "$DF" && grep -qiE 'noto-cjk|fonts-noto-cjk|wqy' "$DF" || acc_fail "runtime image needs Chromium, ffmpeg and CJK fonts"
grep -qE '^ENV CHROME_PATH=' "$DF" || acc_fail "Dockerfile must set CHROME_PATH"
USER_LINE=$(grep -E '^USER ' "$DF" | tail -n 1)
[ -n "$USER_LINE" ] && ! echo "$USER_LINE" | grep -qE 'USER (root|0)(:|$)' || acc_fail "runtime image must run as a non-root user"
grep -qE '^EXPOSE 4810' "$DF" && grep -q 'HEALTHCHECK' "$DF" && grep -q '/healthz' "$DF" || acc_fail "Dockerfile needs EXPOSE 4810 and a /healthz HEALTHCHECK"
grep -q -- '--mode' "$DF" && grep -q 'remote' "$DF" && grep -q -- '--home' "$DF" || acc_fail "Dockerfile must run serve --mode remote with a --home volume"
[ -f "$ACC_ROOT/.dockerignore" ] && grep -q 'node_modules' "$ACC_ROOT/.dockerignore" || acc_fail ".dockerignore must exclude node_modules"
DOC="$ACC_ROOT/docs/deploy/remote.md"
[ -f "$DOC" ] || acc_fail "docs/deploy/remote.md missing"
grep -q 'reverse_proxy' "$DOC" && grep -q -- '--public-url' "$DOC" && grep -q -- '--content-url' "$DOC" && grep -q 'token create' "$DOC" || acc_fail "deployment doc needs the Caddy example, both URLs and token issuance"
acc_pass "Dockerfile (multi-stage, Chromium/ffmpeg/CJK, non-root, healthcheck) and remote deployment doc"

echo "S8 ACCEPTANCE PASSED"
