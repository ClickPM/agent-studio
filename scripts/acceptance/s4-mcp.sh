#!/usr/bin/env bash
# S4 acceptance: Streamable HTTP MCP at /mcp with the studio_* tools, strict
# per-action parameter validation, attribution from MCP clientInfo, the stdio
# thin client (local_path upload, save_to download, server-sourced schemas),
# CLI over HTTP only, idle-timeout auto-start.
source "$(dirname "${BASH_SOURCE[0]}")/lib.sh"

EXPECTED_TOOLS="studio_check,studio_comments,studio_data,studio_delete,studio_design_system,studio_edit,studio_export,studio_history,studio_list,studio_open,studio_project,studio_publish,studio_quickstart,studio_read,studio_rollback,studio_snapshot,studio_upload"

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

acc_build
H="$ACC_TMP/home"
acc_start_daemon "$H"
DB_HOME="$H"
PORT=${DAEMON_ADDR##*:}
PUBLIC="http://127.0.0.1:$PORT"

# --- transport security ---
NO_AUTH=1 mcp_rpc initialize '{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"x","version":"1"}}'
expect_status 401 "MCP without token"
mcp_rpc initialize '{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"x","version":"1"}}' -H 'Origin: null'
expect_status 403 "MCP with Origin: null"
acc_pass "/mcp requires a bearer token and refuses Origin: null"

# --- initialize, instructions, tool catalogue ---
api_json POST /api/tokens '{"name":"win/antigravity","role":"agent"}'
AGENT=$(jbody .token)
ADMIN_TOKEN=$TOKEN
TOKEN=$AGENT
mcp_init acc-client 1.2
jq -e '.result.serverInfo.name' "$MCP_OUT" >/dev/null || acc_fail "no serverInfo"
INSTR=$(jq -r '.result.instructions // ""' "$MCP_OUT")
[ ${#INSTR} -le 1500 ] || acc_fail "instructions exceed 1500 characters (${#INSTR})"
for word in studio_quickstart studio_publish base_version studio_edit viewUrl; do
  echo "$INSTR" | grep -q "$word" || acc_fail "instructions do not mention $word"
done
mcp_rpc tools/list '{}'
assert_eq "$(jq -r '[.result.tools[].name] | sort | join(",")' "$MCP_OUT")" "$EXPECTED_TOOLS" "tool names"
jq -e '[.result.tools[] | .inputSchema | (has("oneOf") or has("anyOf") or has("allOf"))] | any | not' "$MCP_OUT" >/dev/null || acc_fail "top-level oneOf/anyOf/allOf in a tool schema"
jq -e '[.result.tools[] | .inputSchema.properties | to_entries[] | select(.key != "value") | .value | has("type")] | all' "$MCP_OUT" >/dev/null || acc_fail "an untyped tool parameter (only studio_data.value may be any)"
jq -e '.result.tools[] | select(.name=="studio_publish") | .inputSchema.properties as $p | ($p.base_version.type=="integer") and ($p.files.items.properties | has("path") and has("content") and has("encoding") and has("blob") and has("local_path")) and ($p.files.items.properties.encoding.enum == ["utf8","base64"])' "$MCP_OUT" >/dev/null || acc_fail "studio_publish schema"
jq -e '.result.tools[] | select(.name=="studio_data") | .inputSchema.properties.action.enum == ["get","list","set","patch","delete","batch"]' "$MCP_OUT" >/dev/null || acc_fail "studio_data action enum"
jq -e '.result.tools[] | select(.name=="studio_comments") | .inputSchema.properties.action.enum == ["list","add","reply","resolve","pending"]' "$MCP_OUT" >/dev/null || acc_fail "studio_comments action enum"
jq -e '.result.tools[] | select(.name=="studio_edit") | .inputSchema.required | index("artifact_id") and index("path") and index("edits")' "$MCP_OUT" >/dev/null || acc_fail "studio_edit required fields"
if grep -rnE '"(Artifact|ArtifactData|ArtifactComments)"' "$ACC_ROOT/internal" "$ACC_ROOT/cmd" --include='*.go' | grep -v _test.go; then acc_fail "legacy tool names remain in Go sources"; fi
acc_pass "initialize instructions and the strictly typed studio_* tool catalogue"

# --- quickstart, publish, attribution ---
tool_ok studio_quickstart '{"type":"page"}'
assert_eq "$(tj .typeSpec.id)" "page" "quickstart typeSpec"
[ "$(tj '.starterFiles | length')" -gt 0 ] || acc_fail "quickstart starterFiles empty"
[ -n "$(tj .guide)" ] || acc_fail "quickstart guide empty"
tool_ok studio_project '{"action":"create","name":"MCP Project","slug":"mcp"}'
tool_ok studio_publish '{"project":"mcp","type":"page","title":"Via MCP","files":[{"path":"index.html","content":"<h1>one</h1>"}],"message":"m1","prefer_embedded":true}'
ID=$(tj .artifact.id)
assert_eq "$(tj .version.number)" "1" "MCP create version"
assert_eq "$(tj .viewUrl)" "$PUBLIC/a/$ID" "MCP viewUrl"
assert_eq "$(db "SELECT token_name || '|' || agent_label || '|' || (mcp_session_id = '$MCP_SESSION') FROM versions WHERE artifact_id='$ID' AND number=1;")" "win/antigravity|acc-client/1.2|1" "MCP attribution from clientInfo and session"
tool_ok studio_publish "{\"artifact_id\":\"$ID\",\"base_version\":1,\"files\":[{\"path\":\"index.html\",\"content\":\"<h1>two</h1>\"}],\"agent\":\"override-bot\"}"
assert_eq "$(db "SELECT agent_label FROM versions WHERE artifact_id='$ID' AND number=2;")" "override-bot" "agent parameter overrides clientInfo"
tool_err studio_publish "{\"artifact_id\":\"$ID\",\"files\":[{\"path\":\"index.html\",\"content\":\"x\"}]}" base_version_required
tool_err studio_publish "{\"artifact_id\":\"$ID\",\"base_version\":1,\"files\":[{\"path\":\"index.html\",\"content\":\"x\"}]}" version_conflict
assert_eq "$(tj .details.currentVersion)" "2" "conflict carries currentVersion"
tool_err studio_publish "{\"artifact_id\":\"$ID\",\"base_version\":2,\"files\":[{\"path\":\"a.bin\",\"local_path\":\"/etc/hosts\"}]}" invalid_params
tj .message | grep -q 'stdio' || acc_fail "local_path error must point to the stdio client"
tool_err studio_publish '{"type":"page","title":"x","bogus":1}' invalid_params
acc_pass "quickstart/project/publish over MCP with attribution, conflicts, strict params"

# --- edit/read/list/history/rollback/delete ---
tool_ok studio_edit "{\"artifact_id\":\"$ID\",\"path\":\"index.html\",\"edits\":[{\"old_string\":\"two\",\"new_string\":\"three\"}]}"
assert_eq "$(tj .version.kind)" "edit" "edit kind"
tool_err studio_edit "{\"artifact_id\":\"$ID\",\"path\":\"index.html\",\"edits\":[{\"old_string\":\"zzz\",\"new_string\":\"x\"}]}" edit_no_match
tool_ok studio_read "{\"artifact_id\":\"$ID\"}"
jq -e '[.files[].path] | index("index.html")' "$TOOL_JSON" >/dev/null || acc_fail "studio_read manifest"
tool_ok studio_read "{\"artifact_id\":\"$ID\",\"path\":\"index.html\",\"version\":1}"
assert_eq "$(tj '.files[0].content')" "<h1>one</h1>" "studio_read historical content"
tool_ok studio_list '{"project":"mcp"}'
assert_eq "$(tj '[.artifacts[].id] | join(",")')" "$ID" "studio_list project filter"
tool_ok studio_history "{\"artifact_id\":\"$ID\",\"from_version\":1,\"to_version\":3}"
assert_eq "$(tj '[.versions[].number] | join(",")')" "3,2,1" "studio_history versions"
assert_eq "$(tj '[.diff.modified[].path] | join(",")')" "index.html" "studio_history diff"
tool_ok studio_rollback "{\"artifact_id\":\"$ID\",\"to_version\":1}"
assert_eq "$(tj .version.restoredFrom)" "1" "studio_rollback"
assert_eq "$(cat "$H/artifacts/$ID/index.html")" "<h1>one</h1>" "rollback materialized"
tool_ok studio_check "{\"artifact_id\":\"$ID\"}"
jq -e '.passed | type == "boolean"' "$TOOL_JSON" >/dev/null || acc_fail "studio_check result"
acc_pass "edit/read/list/history+diff/rollback/check over MCP"

# --- data, comments, design system, upload, export ---
tool_ok studio_publish '{"project":"mcp","type":"whiteboard","title":"Board","prefer_embedded":true}'
BOARD=$(tj .artifact.id)
tool_ok studio_data "{\"action\":\"set\",\"artifact_id\":\"$BOARD\",\"path\":\"db/x/a.json\",\"value\":{\"k\":[1,2]}}"
[ "$(tj .version)" -ge 2 ] || acc_fail "studio_data set version"
tool_ok studio_data "{\"action\":\"get\",\"artifact_id\":\"$BOARD\",\"path\":\"db/x/a.json\"}"
assert_eq "$(tj '.value | tojson')" '{"k":[1,2]}' "studio_data get"
tool_err studio_data "{\"action\":\"get\",\"artifact_id\":\"$BOARD\",\"path\":\"db/x/a.json\",\"value\":1}" invalid_params
tool_err studio_data "{\"action\":\"set\",\"artifact_id\":\"$BOARD\",\"path\":\"db/x/a.json\"}" invalid_params
tool_ok studio_comments "{\"action\":\"add\",\"artifact_id\":\"$ID\",\"body\":\"please tighten\",\"anchor\":{\"selector\":\"h1\"}}"
CID=$(tj .comment.id)
tool_ok studio_comments "{\"action\":\"reply\",\"artifact_id\":\"$ID\",\"comment_id\":\"$CID\",\"body\":\"done\"}"
tool_ok studio_comments "{\"action\":\"resolve\",\"artifact_id\":\"$ID\",\"comment_id\":\"$CID\"}"
tool_err studio_comments "{\"action\":\"reply\",\"artifact_id\":\"$ID\",\"body\":\"no id\"}" invalid_params
tool_ok studio_publish '{"project":"mcp","type":"design-system","title":"MCP DS","prefer_embedded":true}'
DS=$(tj .artifact.id)
tool_ok studio_publish '{"project":"mcp","type":"design","title":"MCP Design","prefer_embedded":true}'
DES=$(tj .artifact.id)
tool_ok studio_design_system "{\"action\":\"install\",\"artifact_id\":\"$DES\",\"design_system_id\":\"$DS\"}"
tool_ok studio_design_system "{\"action\":\"status\",\"artifact_id\":\"$DES\"}"
assert_eq "$(tj .designSystemId)" "$DS" "DS status"
assert_eq "$(tj .outdated)" "false" "DS status outdated"
B64=$(head -c 3000 /dev/urandom | tee "$ACC_TMP/up.bin" | base64 | tr -d '\n')
tool_ok studio_upload "{\"content_base64\":\"$B64\"}"
assert_eq "$(tj .blob)" "$(sha256_file "$ACC_TMP/up.bin")" "studio_upload sha"
BLOB=$(tj .blob)
tool_ok studio_publish "{\"artifact_id\":\"$ID\",\"base_version\":$(current_version "$ID"),\"files\":[{\"path\":\"bin/up.bin\",\"blob\":\"$BLOB\"}]}"
assert_eq "$(sha256_file "$H/artifacts/$ID/bin/up.bin")" "$BLOB" "publish by uploaded blob"
tool_ok studio_export "{\"artifact_id\":\"$ID\",\"format\":\"html\"}"
DL=$(tj .downloadUrl)
case "$DL" in "$PUBLIC/dl/"*) ;; *) acc_fail "downloadUrl must be an absolute signed /dl/ URL: $DL" ;; esac
NO_AUTH=1 api GET "$DL"
expect_status 200 "signed export download without auth"
grep -qi '<html' "$HTTP_BODY_FILE" || acc_fail "downloaded export is not HTML"
tool_ok studio_delete "{\"artifact_id\":\"$BOARD\"}"
[ -n "$(db "SELECT deleted_at FROM artifacts WHERE id='$BOARD';")" ] || acc_fail "studio_delete is not a soft delete"
acc_pass "data/comments/design_system/upload/export/delete over MCP with per-action validation"

BROWSER=$(find_browser || true)
if [ -n "$BROWSER" ]; then
  tool_ok studio_snapshot "{\"artifact_id\":\"$ID\",\"width\":800,\"height\":600}"
  jq -e '[.result.content[] | select(.type=="image" and .mimeType=="image/png")] | length == 1' "$MCP_OUT" >/dev/null || acc_fail "studio_snapshot returns no PNG image content"
  jq -r '.result.content[] | select(.type=="image") | .data' "$MCP_OUT" | base64 -d 2>/dev/null | head -c 8 | od -An -tx1 | tr -d ' \n' | grep -q '^89504e470d0a1a0a' || acc_fail "snapshot image is not PNG"
  acc_pass "studio_snapshot returns inline PNG image content"
elif [ -z "${ACC_ALLOW_NO_BROWSER:-}" ]; then
  acc_fail "no Chromium-family browser found for studio_snapshot"
fi

# --- stdio thin client against the same server ---
printf '%s\n' "$AGENT" >"$ACC_TMP/agent.token"
chmod 600 "$ACC_TMP/agent.token"
head -c 5000 /dev/urandom >"$ACC_TMP/local.bin"
LOCAL_SHA=$(sha256_file "$ACC_TMP/local.bin")
SAVE_TO="$ACC_TMP/saved/export.html"
BASE_V=$(current_version "$ID")
{
  echo '{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"stdio-host","version":"0.1"}}}'
  sleep 0.5
  echo '{"jsonrpc":"2.0","method":"notifications/initialized"}'
  echo '{"jsonrpc":"2.0","id":2,"method":"tools/list","params":{}}'
  sleep 0.5
  jq -cn --arg id "$ID" --argjson v "$BASE_V" --arg lp "$ACC_TMP/local.bin" '{jsonrpc:"2.0",id:3,method:"tools/call",params:{name:"studio_publish",arguments:{artifact_id:$id,base_version:$v,files:[{path:"bin/local.bin",local_path:$lp}],prefer_embedded:true}}}'
  sleep 2
  jq -cn --arg id "$ID" --arg s "$SAVE_TO" '{jsonrpc:"2.0",id:4,method:"tools/call",params:{name:"studio_export",arguments:{artifact_id:$id,format:"html",save_to:$s}}}'
  sleep 3
} | "$ACC_BIN" mcp --server "$PUBLIC" --token-file "$ACC_TMP/agent.token" --agent stdio-bot >"$ACC_TMP/stdio.out" 2>"$ACC_TMP/stdio.err" || true
ACC_LOGS+=("$ACC_TMP/stdio.err")
jq -s -e 'map(select(.id==2)) | .[0].result.tools | map(.name) | sort | join(",")' "$ACC_TMP/stdio.out" >"$ACC_TMP/stdio-tools" || acc_fail "stdio tools/list missing: $(cat "$ACC_TMP/stdio.out")"
assert_eq "$(jq -r . "$ACC_TMP/stdio-tools")" "$EXPECTED_TOOLS" "stdio client exposes the server's tools"
jq -s -e 'map(select(.id==3)) | .[0].result.isError != true' "$ACC_TMP/stdio.out" >/dev/null || acc_fail "stdio publish with local_path failed: $(cat "$ACC_TMP/stdio.out")"
assert_eq "$(sha256_file "$H/artifacts/$ID/bin/local.bin")" "$LOCAL_SHA" "stdio client uploaded local_path bytes"
assert_eq "$(db "SELECT agent_label FROM versions WHERE artifact_id='$ID' ORDER BY number DESC LIMIT 1;")" "stdio-bot" "stdio --agent label"
[ -s "$SAVE_TO" ] && grep -qi '<html' "$SAVE_TO" || acc_fail "stdio client did not save the export to save_to"
if (cd "$ACC_ROOT" && go list -deps ./internal/mcpproxy ./internal/client) | grep -E 'internal/(store|versioning|blobstore|daemon)$'; then
  acc_fail "thin client packages depend on server-side packages"
fi
acc_pass "stdio thin client: server-sourced tools, local_path upload, save_to download, agent label"

# --- CLI is an HTTP client only ---
EMPTY="$ACC_TMP/empty-home"
mkdir -p "$EMPTY"
"$ACC_BIN" --home "$EMPTY" --server "$PUBLIC" --token "$AGENT" create page --title "CLI remote" --json | jq -e '.artifact.id' >/dev/null || acc_fail "CLI create via --server"
[ ! -e "$EMPTY/studio.db" ] || acc_fail "CLI with --server created a local studio.db"
mkdir -p "$ACC_TMP/site/css"
printf '<!doctype html><link rel=stylesheet href=css/a.css><h1>dir</h1>' >"$ACC_TMP/site/index.html"
printf 'h1{color:red}' >"$ACC_TMP/site/css/a.css"
PUB=$("$ACC_BIN" --home "$EMPTY" --server "$PUBLIC" --token "$AGENT" publish --type page --title "Dir Site" --dir "$ACC_TMP/site" --json)
DIRID=$(echo "$PUB" | jq -er .artifact.id)
assert_eq "$(cat "$H/artifacts/$DIRID/css/a.css")" "h1{color:red}" "studio publish --dir"
"$ACC_BIN" --home "$EMPTY" --server "$PUBLIC" --token "$AGENT" history "$ID" --json | jq -e '.versions | length > 3' >/dev/null || acc_fail "studio history"
"$ACC_BIN" --home "$EMPTY" --server "$PUBLIC" --token "$AGENT" rollback "$ID" 2 --json | jq -e '.version.restoredFrom == 2' >/dev/null || acc_fail "studio rollback"
"$ACC_BIN" --home "$EMPTY" --server "$PUBLIC" --token "$AGENT" project list --json | jq -e '[.projects[].slug] | index("mcp")' >/dev/null || acc_fail "studio project list"
[ ! -e "$EMPTY/studio.db" ] || acc_fail "CLI commands opened a local studio.db"
acc_pass "CLI works purely over HTTP (--server/--token), including publish --dir, history, rollback, project list"

# --- local auto-start with idle timeout; idle exit ---
acc_stop_daemon
LH="$ACC_TMP/autostart-home"
mkdir -p "$LH"
{
  echo '{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"auto","version":"1"}}}'
  sleep 1
  echo '{"jsonrpc":"2.0","method":"notifications/initialized"}'
  echo '{"jsonrpc":"2.0","id":2,"method":"tools/list","params":{}}'
  sleep 1
} | "$ACC_BIN" --home "$LH" --addr 127.0.0.1:0 mcp >"$ACC_TMP/auto.out" 2>"$ACC_TMP/auto.err" || true
jq -s -e 'map(select(.id==2)) | .[0].result.tools | length == 17' "$ACC_TMP/auto.out" >/dev/null || acc_fail "local stdio client did not auto-start a daemon: $(cat "$ACC_TMP/auto.err")"
[ -s "$LH/daemon.json" ] || acc_fail "auto-started daemon wrote no daemon.json"
APID=$(jq -r .pid "$LH/daemon.json")
ACC_PIDS+=("$APID")
ps -o command= -p "$APID" | grep -q -- '--idle-timeout' || acc_fail "auto-started daemon lacks --idle-timeout"
kill "$APID" 2>/dev/null || true
IH="$ACC_TMP/idle-home"
acc_start_daemon "$IH" --idle-timeout 3s
IPID=$DAEMON_PID
sleep 1
kill -0 "$IPID" 2>/dev/null || acc_fail "idle daemon exited before its timeout"
for ((i = 0; i < 150; i++)); do kill -0 "$IPID" 2>/dev/null || break; sleep 0.2; done
if kill -0 "$IPID" 2>/dev/null; then acc_fail "daemon with --idle-timeout 3s still running after 30s"; fi
[ ! -e "$IH/daemon.json" ] || acc_fail "idle exit left daemon.json behind"
acc_pass "local stdio client auto-starts a daemon with --idle-timeout; idle daemons exit cleanly"

echo "S4 ACCEPTANCE PASSED"
