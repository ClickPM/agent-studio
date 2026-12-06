#!/usr/bin/env bash
# S6 acceptance (design doc §8): the presenter. Auto-open once per session key
# when no workbench tab is connected, explicit open, prefer_embedded, follow
# tabs navigated in a real headless Chromium, already_visible without reload,
# follow-off tabs left alone, live activity feed, --open-browser never, remote
# mode, and the stdio thin client opening loginUrl locally once per process.
# Every "open" goes through STUDIO_OPENER (lib.sh) into $ACC_OPENER_LOG.
source "$(dirname "${BASH_SOURCE[0]}")/lib.sh"

acc_build
acc_build_probe
BROWSER=$(find_browser || true)
[ -n "$BROWSER" ] || acc_fail "no Chromium-family browser found (set CHROME_PATH)"
H="$ACC_TMP/home"
acc_start_daemon "$H"
DB_HOME="$H"
PORT=${DAEMON_ADDR##*:}
PUBLIC="http://127.0.0.1:$PORT"
SYNC="$ACC_TMP/sync"
mkdir -p "$SYNC"

as_label() { local label="$1" m="$2" p="$3" b="$4"; shift 4; api_json "$m" "$p" "$b" -H "X-Studio-Agent: $label" "$@"; }
opens() { wc -l <"$ACC_OPENER_LOG" | tr -d ' '; }
last_open() { tail -n 1 "$ACC_OPENER_LOG"; }
expect_mode() {
  local want="$1" what="$2"
  assert_eq "$(jq -r .presented.mode "$HTTP_BODY_FILE")" "$want" "$what: presented.mode"
}
publish_page() { # <label> <id> <base> <text> [curl args]
  local label="$1" id="$2" base="$3" text="$4"
  shift 4
  as_label "$label" POST "/api/artifacts/$id/versions" "$(jq -n --argjson b "$base" --arg c "<!doctype html><h1>$text</h1>" '{baseVersion:$b,files:[{path:"index.html",content:$c}]}')" "$@"
  expect_status 201 "publish $text"
}
# check_login_url <url> <artifact-id> <public-origin>: a working one-time login link to /a/<id>
check_login_url() {
  local url="$1" id="$2" origin="$3"
  case "$url" in "$origin/auth/login?"*) ;; *) acc_fail "not a login link on $origin: $url" ;; esac
  NO_AUTH=1 api GET "$url"
  expect_status 303 "login link $url"
  grep -i '^Location:' "$HTTP_HEADERS_FILE" | grep -q "/a/$id" || acc_fail "login link does not lead to /a/$id"
  grep -qi '^Set-Cookie: as_session=' "$HTTP_HEADERS_FILE" || acc_fail "login link issued no session"
}

# --- no workbench tab: open once per session key ---
assert_eq "$(opens)" "0" "no opens at startup"
as_label alpha POST /api/artifacts '{"type":"page","title":"Alpha"}'
expect_status 201 "create as alpha"
ALPHA=$(jbody .artifact.id)
expect_mode opened_browser "first write by alpha"
assert_eq "$(jbody .presented.clientCount)" "0" "no connected tabs"
assert_eq "$(jbody .viewUrl)" "$PUBLIC/a/$ALPHA" "viewUrl"
assert_eq "$(opens)" "1" "alpha opened the browser once"
check_login_url "$(last_open)" "$ALPHA" "$PUBLIC"
publish_page alpha "$ALPHA" 1 "alpha two"
expect_mode none "second write by alpha"
[ -n "$(jbody .presented.hint)" ] || acc_fail "mode none without a hint"
check_login_url "$(jbody .presented.loginUrl)" "$ALPHA" "$PUBLIC"
assert_eq "$(opens)" "1" "alpha is not re-opened"
publish_page beta "$ALPHA" 2 "beta"
expect_mode opened_browser "first write by beta"
assert_eq "$(opens)" "2" "beta has its own session key"
as_label alpha POST "/api/artifacts/$ALPHA/open" '{}'
expect_status 200 "explicit open"
expect_mode opened_browser "explicit open always presents"
assert_eq "$(opens)" "3" "explicit open opened again"
publish_page gamma "$ALPHA" 3 "gamma" -H 'X-Studio-Prefer-Embedded: 1'
expect_mode none "prefer_embedded header"
as_label delta POST "/api/artifacts/$ALPHA/open" '{"preferEmbedded":true}'
expect_status 200 "open with preferEmbedded"
expect_mode none "open with preferEmbedded"
assert_eq "$(opens)" "3" "prefer_embedded never opens"
as_label board-maker POST /api/artifacts '{"type":"whiteboard","title":"Board"}' -H 'X-Studio-Prefer-Embedded: 1'
expect_status 201 "create board"
BOARD=$(jbody .artifact.id)
as_label zeta PUT "/api/artifacts/$BOARD/data?path=db/acc/item.json" '{"value":{"a":1}}'
expect_status 200 "data write by zeta"
assert_eq "$(opens)" "4" "data writes are presenter triggers"
check_login_url "$(last_open)" "$BOARD" "$PUBLIC"
acc_pass "no tab: open once per session key, explicit open, prefer_embedded, data writes, working login links"

# --- MCP sessions are their own session keys ---
mcp_init presenter-host 1.0
tool_ok studio_publish '{"type":"page","title":"Via MCP"}'
MCPID=$(tj .artifact.id)
assert_eq "$(tj .presented.mode)" "opened_browser" "first MCP write"
assert_eq "$(opens)" "5" "MCP session opened once"
tool_ok studio_publish "{\"artifact_id\":\"$MCPID\",\"base_version\":1,\"files\":[{\"path\":\"index.html\",\"content\":\"<h1>2</h1>\"}]}"
assert_eq "$(tj .presented.mode)" "none" "second write in the same MCP session"
mcp_init presenter-host 1.0
tool_ok studio_publish "{\"artifact_id\":\"$MCPID\",\"base_version\":2,\"files\":[{\"path\":\"index.html\",\"content\":\"<h1>3</h1>\"}]}"
assert_eq "$(tj .presented.mode)" "opened_browser" "new MCP session with the same clientInfo"
assert_eq "$(opens)" "6" "new MCP session opened once"
acc_pass "MCP session id is the presenter session key"

# --- follow tabs in a real browser ---
as_label setup POST /api/artifacts '{"type":"page","title":"Follow X"}' -H 'X-Studio-Prefer-Embedded: 1'
X=$(jbody .artifact.id)
as_label setup POST /api/artifacts '{"type":"page","title":"Follow Y"}' -H 'X-Studio-Prefer-Embedded: 1'
Y=$(jbody .artifact.id)
OPENS_BEFORE=$(opens)
api_json POST /api/auth/login-links '{"next":"/"}'
LOGIN1=$(jbody .url)
api_json POST /api/auth/login-links '{"next":"/"}'
LOGIN2=$(jbody .url)

cat >"$ACC_TMP/t2-nofollow.json" <<EOF
[
  {"nav": "$LOGIN2"},
  {"waitSelector": "[data-testid=connection-status][data-connected=true]"},
  {"eval": "(() => { const t = document.querySelector('[data-testid=follow-toggle]'); if (t.getAttribute('aria-pressed') === 'true') t.click(); return true; })()"},
  {"waitEval": "document.querySelector('[data-testid=follow-toggle]').getAttribute('aria-pressed') === 'false'"},
  {"sleepMs": 500},
  {"touch": "$SYNC/t2-ready"},
  {"waitFile": "$SYNC/t2-check", "timeoutMs": 60000},
  {"waitEval": "[...document.querySelectorAll('[data-testid=activity-item]')].some(e => e.innerText.includes('Follow X') && e.innerText.includes('codex 7'))"},
  {"sleepMs": 1500},
  {"waitEval": "location.pathname === '/'", "timeoutMs": 1000}
]
EOF
cat >"$ACC_TMP/t1-follow.json" <<EOF
[
  {"nav": "$LOGIN1"},
  {"waitSelector": "[data-testid=connection-status][data-connected=true]"},
  {"expectAttr": "[data-testid=follow-toggle]", "attr": "aria-pressed", "contains": "true"},
  {"sleepMs": 500},
  {"touch": "$SYNC/t1-ready"},
  {"waitFile": "$SYNC/t1-go", "timeoutMs": 60000},
  {"waitURL": "/a/$X"},
  {"waitSelector": "[data-testid=version-badge][data-version='2']"},
  {"eval": "(window.__probe = 1)"},
  {"touch": "$SYNC/t1-at-x"},
  {"waitFile": "$SYNC/t1-v3", "timeoutMs": 60000},
  {"waitSelector": "[data-testid=version-badge][data-version='3']"},
  {"waitEval": "window.__probe === 1 && location.pathname === '/a/$X'", "timeoutMs": 1000},
  {"click": "[data-testid=follow-toggle]"},
  {"waitEval": "document.querySelector('[data-testid=follow-toggle]').getAttribute('aria-pressed') === 'false'"},
  {"sleepMs": 500},
  {"touch": "$SYNC/t1-off"},
  {"waitFile": "$SYNC/t1-check-off", "timeoutMs": 60000},
  {"sleepMs": 1500},
  {"waitEval": "location.pathname === '/a/$X'", "timeoutMs": 1000},
  {"click": "[data-testid=follow-toggle]"},
  {"waitEval": "document.querySelector('[data-testid=follow-toggle]').getAttribute('aria-pressed') === 'true'"},
  {"sleepMs": 500},
  {"touch": "$SYNC/t1-on"},
  {"waitFile": "$SYNC/t1-go2", "timeoutMs": 60000},
  {"waitURL": "/a/$Y"},
  {"waitSelector": "[data-testid=version-badge][data-version='3']"}
]
EOF
probe_start t2-nofollow "$ACC_TMP/profile-t2"
T2PID=$PROBE_PID
probe_await t2-nofollow "$SYNC/t2-ready"
probe_start t1-follow "$ACC_TMP/profile-t1"
T1PID=$PROBE_PID
probe_await t1-follow "$SYNC/t1-ready"

publish_page "codex 7" "$X" 1 "X two"
expect_mode navigated "write with a following tab elsewhere"
assert_eq "$(jbody .presented.clientCount)" "2" "two connected tabs"
touch "$SYNC/t1-go" "$SYNC/t2-check"
probe_await t1-follow "$SYNC/t1-at-x"
publish_page "codex 7" "$X" 2 "X three"
expect_mode already_visible "write while the follow tab shows the artifact"
touch "$SYNC/t1-v3"
probe_await t1-follow "$SYNC/t1-off"
publish_page omega "$Y" 1 "Y two"
expect_mode none "every tab has follow off"
[ -n "$(jbody .presented.hint)" ] || acc_fail "follow-off result without a hint"
assert_eq "$(opens)" "$OPENS_BEFORE" "connected tabs suppress auto-open even for a new session key"
touch "$SYNC/t1-check-off"
probe_await t1-follow "$SYNC/t1-on"
publish_page omega "$Y" 2 "Y three"
expect_mode navigated "follow turned back on"
touch "$SYNC/t1-go2"
probe_finish t1-follow
PROBE_PID=$T2PID
probe_finish t2-nofollow
assert_eq "$(opens)" "$OPENS_BEFORE" "no browser opened while tabs were connected"
acc_pass "follow tab navigated, already_visible without reload, follow-off respected, live activity feed"

# --- --open-browser never ---
acc_stop_daemon
H2="$ACC_TMP/home-never"
acc_start_daemon "$H2" --open-browser never
PUBLIC2="$DAEMON_URL"
OPENS_BEFORE=$(opens)
as_label fresh POST /api/artifacts '{"type":"page","title":"Never"}'
expect_status 201 "create with --open-browser never"
NEVER=$(jbody .artifact.id)
expect_mode none "--open-browser never"
case "$(jbody .presented.loginUrl)" in "$PUBLIC2/auth/login?"*) ;; *) acc_fail "--open-browser never must still return loginUrl" ;; esac
assert_eq "$(opens)" "$OPENS_BEFORE" "--open-browser never does not open"

# --- stdio thin client opens loginUrl locally, once per process ---
printf '%s\n' "$TOKEN" >"$ACC_TMP/never.token"
chmod 600 "$ACC_TMP/never.token"
thin_publish_twice() { # <out-file> [extra thin-client flags]
  local out="$1"
  shift
  {
    echo '{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"thin-host","version":"1"}}}'
    sleep 0.5
    echo '{"jsonrpc":"2.0","method":"notifications/initialized"}'
    jq -cn --arg id "$NEVER" '{jsonrpc:"2.0",id:2,method:"tools/call",params:{name:"studio_open",arguments:{artifact_id:$id}}}'
    sleep 1.5
    jq -cn --arg id "$NEVER" '{jsonrpc:"2.0",id:3,method:"tools/call",params:{name:"studio_open",arguments:{artifact_id:$id}}}'
    sleep 1.5
  } | "$ACC_BIN" mcp --server "$PUBLIC2" --token-file "$ACC_TMP/never.token" "$@" >"$out" 2>"$out.err" || true
  ACC_LOGS+=("$out.err")
  jq -s -e 'map(select(.id==2 or .id==3)) | length == 2 and all(.result.isError != true)' "$out" >/dev/null || acc_fail "thin client studio_open failed: $(cat "$out")"
}
thin_publish_twice "$ACC_TMP/thin.out" --agent thin
assert_eq "$(opens)" "$((OPENS_BEFORE + 1))" "thin client opened loginUrl exactly once"
check_login_url "$(last_open)" "$NEVER" "$PUBLIC2"
thin_publish_twice "$ACC_TMP/thin-embedded.out" --agent thin --prefer-embedded
assert_eq "$(opens)" "$((OPENS_BEFORE + 1))" "thin client with --prefer-embedded never opens"
acc_stop_daemon
acc_pass "--open-browser never returns loginUrl; thin client opens it once per process; --prefer-embedded suppresses"

# --- thin client does not double-open when the daemon already opened ---
H3="$ACC_TMP/home-auto"
acc_start_daemon "$H3"
OPENS_BEFORE=$(opens)
as_label setup POST /api/artifacts '{"type":"page","title":"Auto"}' -H 'X-Studio-Prefer-Embedded: 1'
NEVER=$(jbody .artifact.id)
printf '%s\n' "$TOKEN" >"$ACC_TMP/never.token"
PUBLIC2="$DAEMON_URL"
thin_publish_twice "$ACC_TMP/thin-auto.out" --agent thin-auto
jq -s -e 'map(select(.id==2)) | .[0].result.content[0].text | fromjson | .presented.mode == "opened_browser"' "$ACC_TMP/thin-auto.out" >/dev/null || acc_fail "local daemon did not open for the thin client's session: $(cat "$ACC_TMP/thin-auto.out")"
assert_eq "$(opens)" "$((OPENS_BEFORE + 2))" "daemon opened once for the first studio_open and once for the explicit second open; thin client added none"
acc_stop_daemon
acc_pass "thin client defers to a daemon that already opened the browser"

# --- remote mode never opens on the server ---
RH="$ACC_TMP/remote-home"
mkdir -p "$RH"
"$ACC_BIN" serve --mode remote --home "$RH" --addr 127.0.0.1:0 --public-url https://as.test --content-url https://content.as.test >"$ACC_TMP/remote.log" 2>&1 &
RPID=$!
ACC_PIDS+=("$RPID")
ACC_LOGS+=("$ACC_TMP/remote.log")
for ((i = 0; i < 100; i++)); do [ -s "$RH/daemon.json" ] && break; sleep 0.1; done
R="http://$(jq -er .addr "$RH/daemon.json")"
RTOKEN=$(tr -d '\r\n' <"$RH/token")
OPENS_BEFORE=$(opens)
NO_AUTH=1 api_json POST "$R/api/artifacts" '{"type":"page","title":"Remote"}' -H "Authorization: Bearer $RTOKEN" -H 'Host: as.test' -H 'X-Studio-Agent: remote-agent'
expect_status 201 "remote create"
expect_mode none "remote mode"
case "$(jbody .presented.loginUrl)" in https://as.test/auth/login?*) ;; *) acc_fail "remote loginUrl must use the public URL" ;; esac
assert_eq "$(opens)" "$OPENS_BEFORE" "remote daemon never opens a browser"
acc_pass "remote mode returns a public loginUrl and never opens server-side"

echo "S6 ACCEPTANCE PASSED"
