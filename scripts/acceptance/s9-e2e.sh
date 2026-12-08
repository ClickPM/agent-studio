#!/usr/bin/env bash
# S9 acceptance: one end-to-end story across the six product requirements on a
# single daemon, plus README checks. Three agents on three transports (HTTP
# MCP, stdio thin client, CLI) share one instance; a follow tab watches live;
# a project holds several artifact types with attributed history and rollback;
# the design system flows through check and export; nothing relies on local
# skill files.
source "$(dirname "${BASH_SOURCE[0]}")/lib.sh"

acc_build
acc_build_probe
BROWSER=$(find_browser || true)
[ -n "$BROWSER" ] || acc_fail "no Chromium-family browser found (set CHROME_PATH)"
export CHROME_PATH="$BROWSER"
H="$ACC_TMP/home"
acc_start_daemon "$H"
DB_HOME="$H"
PUBLIC="$DAEMON_URL"
SYNC="$ACC_TMP/sync"
mkdir -p "$SYNC"
ADMIN="$TOKEN"

new_token() { api_json POST /api/tokens "{\"name\":\"$1\",\"role\":\"agent\"}"; expect_status 201 "token $1"; jbody .token; }
CLAUDE=$(new_token mac/claude-code)
CODEX=$(new_token linux/codex)
PI=$(new_token win/pi)

# req 4: a follow tab is open before any agent acts
api_json POST /api/auth/login-links '{"next":"/"}'
LOGIN=$(jbody .url)
cat >"$ACC_TMP/watch.json" <<EOF
[
  {"nav": "$LOGIN"},
  {"waitSelector": "[data-testid=connection-status][data-connected=true]"},
  {"sleepMs": 300},
  {"touch": "$SYNC/watch-ready"},
  {"waitURL": "/a/", "timeoutMs": 60000},
  {"eval": "location.pathname", "label": "first"},
  {"waitFile": "$SYNC/done", "timeoutMs": 120000},
  {"sleepMs": 1500},
  {"eval": "location.pathname", "label": "last"},
  {"eval": "document.querySelector('[data-testid=version-badge]').dataset.version", "label": "lastVersion"}
]
EOF
probe_start watch "$ACC_TMP/profile-watch"
probe_await watch "$SYNC/watch-ready"

# req 1/2/5: agent A over Streamable HTTP MCP, guided only by server instructions + quickstart
TOKEN="$CLAUDE"
mcp_init claude-code 2.1
INSTR=$(jq -r '.result.instructions' "$MCP_OUT")
for word in studio_quickstart studio_publish base_version studio_history studio_rollback; do
  printf '%s' "$INSTR" | grep -q "$word" || acc_fail "instructions lack $word"
done
tool_ok studio_project '{"action":"create","name":"Launch"}'
tool_ok studio_quickstart '{"type":"design-system","project":"launch"}'
tool_ok studio_publish '{"project":"launch","type":"design-system","title":"Launch DS"}'
DS=$(tj .artifact.id)
assert_eq "$(tj .presented.mode)" "navigated" "first agent write navigates the follow tab"
tool_ok studio_design_system "{\"action\":\"generate\",\"artifact_id\":\"$DS\"}"
tool_ok studio_project "{\"action\":\"update\",\"project\":\"launch\",\"design_system_id\":\"$DS\"}"
tool_ok studio_quickstart '{"type":"slides","project":"launch"}'
[ "$(tj .designSystem.id)" = "$DS" ] || acc_fail "quickstart does not surface the project DS"
tool_ok studio_publish '{"project":"launch","type":"slides","title":"Launch Deck"}'
DECK=$(tj .artifact.id)
assert_eq "$(tj .presented.mode)" "navigated" "the follow tab moves to the deck"
assert_eq "$(tj .artifact.designSystemId)" "$DS" "deck carries the project DS"
jq -e '.diagnostics.passed == true' "$TOOL_JSON" >/dev/null || acc_fail "deck scaffold fails check"
tool_ok studio_publish '{"project":"launch","type":"docs","title":"Launch Brief","prefer_embedded":true}'
BRIEF=$(tj .artifact.id)

# agent B: stdio thin client from "another machine" (empty home, no skills), local files
OTHER_HOME="$ACC_TMP/codex-machine"
mkdir -p "$OTHER_HOME"
printf '%s\n' "$CODEX" >"$ACC_TMP/codex.token"
chmod 600 "$ACC_TMP/codex.token"
printf 'name,amount\nads,1200\nevents,800\n' >"$ACC_TMP/budget.csv"
printf '<!doctype html><html><head><link rel="stylesheet" href="project/tokens.css"></head><body><h1 style="color:var(--color-primary)">Launch</h1></body></html>' >"$ACC_TMP/landing.html"
{
  echo '{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"codex","version":"0.9"}}}'
  sleep 0.5
  echo '{"jsonrpc":"2.0","method":"notifications/initialized"}'
  jq -cn --arg lp "$ACC_TMP/landing.html" '{jsonrpc:"2.0",id:2,method:"tools/call",params:{name:"studio_publish",arguments:{project:"launch",type:"page",title:"Launch Page",files:[{path:"index.html",local_path:$lp}],prefer_embedded:true}}}'
  sleep 2
  jq -cn --arg id "$DECK" --arg s "$ACC_TMP/out/deck.pptx" '{jsonrpc:"2.0",id:3,method:"tools/call",params:{name:"studio_export",arguments:{artifact_id:$id,format:"pptx",save_to:$s}}}'
  sleep 5
} | HOME="$OTHER_HOME" "$ACC_BIN" --home "$OTHER_HOME/.artifact-studio" mcp --server "$PUBLIC" --token-file "$ACC_TMP/codex.token" >"$ACC_TMP/codex.out" 2>"$ACC_TMP/codex.err" || true
ACC_LOGS+=("$ACC_TMP/codex.err")
jq -s -e 'map(select(.id==2 or .id==3)) | length == 2 and all(.result.isError != true)' "$ACC_TMP/codex.out" >/dev/null || acc_fail "thin-client agent failed: $(cat "$ACC_TMP/codex.out")"
LANDING=$(jq -s -r 'map(select(.id==2)) | .[0].result.content[0].text | fromjson | .artifact.id' "$ACC_TMP/codex.out")
unzip -tq "$ACC_TMP/out/deck.pptx" >/dev/null || acc_fail "pptx export saved by the thin client is not a valid archive"
[ ! -e "$OTHER_HOME/.artifact-studio/studio.db" ] || acc_fail "thin client created a local database"

# agent C: CLI over HTTP; sheets via CSV import, conflicting write, rollback
TOKEN="$PI"
SHEET=$("$ACC_BIN" --home "$OTHER_HOME/.artifact-studio" --server "$PUBLIC" --token "$PI" create sheets --title "Launch Budget" --project launch --json | jq -er .artifact.id) || acc_fail "CLI create sheets --project"
api_json POST "/api/artifacts/$SHEET/sheets/import-csv" "$(jq -n --rawfile c "$ACC_TMP/budget.csv" '{csv:$c, sheetName:"Budget"}')" -H 'X-Studio-Agent: pi/1.0'
[ "${HTTP_STATUS:0:1}" = "2" ] || acc_fail "CSV import HTTP $HTTP_STATUS: $(body)"
assert_eq "$(db "SELECT kind || ':' || token_name || ':' || agent_label FROM versions WHERE artifact_id = '$SHEET' ORDER BY number DESC LIMIT 1;")" "csv_import:win/pi:pi/1.0" "CSV import attribution"
TOKEN="$CLAUDE"
tool_ok studio_read "{\"artifact_id\":\"$LANDING\",\"path\":\"index.html\"}"
V=$(current_version "$LANDING")
tool_ok studio_edit "{\"artifact_id\":\"$LANDING\",\"base_version\":$V,\"path\":\"index.html\",\"edits\":[{\"old_string\":\">Launch<\",\"new_string\":\">Launch day<\"}]}"
tool_err studio_edit "{\"artifact_id\":\"$LANDING\",\"base_version\":$V,\"path\":\"index.html\",\"edits\":[{\"old_string\":\"Launch\",\"new_string\":\"Stale\",\"replace_all\":true}]}" version_conflict
tool_ok studio_history "{\"artifact_id\":\"$LANDING\",\"from_version\":1,\"to_version\":2}"
assert_eq "$(tj '.versions | map(.tokenName) | sort | join(",")')" "linux/codex,mac/claude-code" "history shows both machines"
tool_ok studio_rollback "{\"artifact_id\":\"$LANDING\",\"to_version\":1}"
assert_eq "$(tj .version.restoredFrom)" "1" "rollback restoredFrom"
assert_eq "$(cat "$H/artifacts/$LANDING/index.html")" "$(cat "$ACC_TMP/landing.html")" "rollback restored codex's bytes"
tool_ok studio_check "{\"artifact_id\":\"$LANDING\"}"
assert_eq "$(tj .passed)" "true" "tokenized landing page passes check"
for pair in "$DECK:pptx" "$BRIEF:docx" "$SHEET:xlsx" "$LANDING:html" "$DS:css"; do
  tool_ok studio_export "{\"artifact_id\":\"${pair%%:*}\",\"format\":\"${pair##*:}\"}"
  NO_AUTH=1 api GET "$(tj .downloadUrl)"
  expect_status 200 "download ${pair##*:} export"
  [ -s "$HTTP_BODY_FILE" ] || acc_fail "empty ${pair##*:} export"
done
touch "$SYNC/done"
probe_finish watch
assert_eq "$(probe_value watch first)" "/a/$DS" "follow tab opened the first artifact an agent wrote"
assert_eq "$(probe_value watch last)" "/a/$LANDING" "follow tab ends on the last artifact an agent wrote"
assert_eq "$(probe_value watch lastVersion)" "$(current_version "$LANDING")" "follow tab shows the newest version"

# req 3: project groups several types; every version attributed; invariants hold
assert_eq "$(db "SELECT group_concat(type, ',') FROM (SELECT DISTINCT a.type FROM artifacts a JOIN projects p ON p.id = a.project_id WHERE p.slug = 'launch' ORDER BY a.type);")" "design-system,docs,page,sheets,slides" "launch project types"
assert_eq "$(db "SELECT count(*) FROM versions v JOIN artifacts a ON a.id = v.artifact_id JOIN projects p ON p.id = a.project_id WHERE p.slug = 'launch' AND (v.token_name IS NULL OR v.token_name = '');")" "0" "every version names its token"
assert_eq "$(db "SELECT group_concat(DISTINCT v.token_name) FROM (SELECT v.token_name FROM versions v JOIN artifacts a ON a.id = v.artifact_id JOIN projects p ON p.id = a.project_id WHERE p.slug = 'launch' ORDER BY 1) v;")" "linux/codex,mac/claude-code,win/pi" "three machines wrote to one instance"
check_invariants
[ "$(wc -l <"$ACC_OPENER_LOG" | tr -d ' ')" = "0" ] || acc_fail "a browser was opened although a follow tab was connected"
acc_pass "six requirements end to end on one daemon"

# --- README (English + Chinese) ---
for readme in README.md README.zh-CN.md; do
  F="$ACC_ROOT/$readme"
  [ -f "$F" ] || acc_fail "$readme missing"
  for needle in "studio serve" "--mode remote" "--public-url" "--content-url" "studio mcp" "studio token create" "studio_quickstart" "studio_publish" "base_version" "claude mcp add" "mcp_servers" "mcpServers" "docs/deploy/remote.md" "STUDIO_TOKEN"; do
    grep -qF -- "$needle" "$F" || acc_fail "$readme does not mention $needle"
  done
  if grep -nE 'ArtifactData|ArtifactComments|\bArtifact\(|rootDir|/files/' "$F" | grep -v 'pull/files'; then acc_fail "$readme still documents the v1 surface"; fi
done
acc_pass "README.md and README.zh-CN.md document local/remote setup, agent configs and the studio_* workflow"

echo "S9 ACCEPTANCE PASSED"
