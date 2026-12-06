#!/usr/bin/env bash
# S2 acceptance: tokens, browser sessions, Origin/Host enforcement, content
# origin isolation with signed URLs + CSP sandbox, bridge injection, internal
# render listener, and a real headless-Chromium cross-origin attack.
source "$(dirname "${BASH_SOURCE[0]}")/lib.sh"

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

file_mode() { perl -e 'printf "%o\n", (stat shift)[2] & 07777' "$1"; }

acc_build
H="$ACC_TMP/home"
acc_start_daemon "$H"
DB_HOME="$H"
PORT=${DAEMON_ADDR##*:}
PUBLIC="http://127.0.0.1:$PORT"
CONTENT="http://localhost:$PORT"

# --- bootstrap secrets and metadata ---
[ -n "$TOKEN" ] || acc_fail "local mode did not write <home>/token"
case "$TOKEN" in ast_*) ;; *) acc_fail "token does not use the ast_ prefix" ;; esac
assert_eq "$(file_mode "$H/token")" "600" "token file mode"
assert_eq "$(file_mode "$H/content.key")" "600" "content.key file mode"
assert_eq "$(jq -r .url "$H/daemon.json")" "$PUBLIC" "daemon.json url"
assert_eq "$(jq -r .contentUrl "$H/daemon.json")" "$CONTENT" "daemon.json contentUrl"
assert_eq "$(jq -r .mode "$H/daemon.json")" "local" "daemon.json mode"
if grep -q "$TOKEN" "$H/daemon.json"; then acc_fail "daemon.json leaks the token"; fi
acc_pass "local bootstrap writes a 0600 ast_ token and content key"

# --- authentication ---
NO_AUTH=1 api GET /healthz
expect_status 200 "healthz without auth"
NO_AUTH=1 api GET /api/health
expect_status 401 "api health without token"
grep -qi '^WWW-Authenticate: Bearer' "$HTTP_HEADERS_FILE" || acc_fail "401 without WWW-Authenticate: Bearer"
assert_eq "$(jbody .code)" "unauthorized" "401 code"
NO_AUTH=1 api GET /api/artifacts -H 'Authorization: Bearer ast_wrong'
expect_status 401 "wrong token"
NO_AUTH=1 api GET /api/artifacts -H "Authorization: Bearer ${TOKEN}x"
expect_status 401 "token with extra byte"
api GET /api/health
expect_status 200 "api health with token"
assert_eq "$(jbody .mode)" "local" "health mode"
assert_eq "$(jbody .publicUrl)" "$PUBLIC" "health publicUrl"
assert_eq "$(jbody .contentUrl)" "$CONTENT" "health contentUrl"
if jq -e 'has("home")' "$HTTP_BODY_FILE" >/dev/null; then acc_fail "health still exposes the home path"; fi
NO_AUTH=1 api POST /mcp -H 'Content-Type: application/json' --data-binary '{}'
[ "$HTTP_STATUS" = "401" ] || [ "$HTTP_STATUS" = "404" ] || acc_fail "/mcp reachable without token (HTTP $HTTP_STATUS)"
acc_pass "API requires a valid bearer token; healthz is public"

# --- named tokens, roles, attribution, revocation ---
api_json POST /api/tokens '{"name":"mac/claude-code","role":"agent"}'
expect_status 201 "create agent token"
AGENT=$(jbody .token)
case "$AGENT" in ast_*) ;; *) acc_fail "created token lacks ast_ prefix" ;; esac
api GET /api/tokens
expect_status 200 "list tokens"
if grep -q "$AGENT" "$HTTP_BODY_FILE"; then acc_fail "token list leaks secrets"; fi
jq -e '[.tokens[] | select(.name=="mac/claude-code" and .role=="agent")] | length == 1' "$HTTP_BODY_FILE" >/dev/null || acc_fail "agent token not listed"
if sqlite3 -readonly "$H/studio.db" .dump | grep -q "$AGENT"; then acc_fail "plaintext token stored in studio.db"; fi
NO_AUTH=1 api GET /api/tokens -H "Authorization: Bearer $AGENT"
expect_status 403 "agent role on token admin"
NO_AUTH=1 api_json POST /api/artifacts '{"type":"page","title":"Agent Page"}' -H "Authorization: Bearer $AGENT" -H 'X-Studio-Agent: claude-code 9.9'
expect_status 201 "agent creates artifact"
PAGE=$(jbody .artifact.id)
assert_eq "$(db "SELECT actor || '|' || token_name || '|' || agent_label FROM versions WHERE artifact_id='$PAGE' AND number=1;")" "agent|mac/claude-code|claude-code 9.9" "version attribution"
api DELETE "/api/tokens/$(urlenc mac/claude-code)"
expect_status 200 "revoke token"
NO_AUTH=1 api GET /api/artifacts -H "Authorization: Bearer $AGENT"
expect_status 401 "revoked token"
acc_pass "named agent tokens attribute versions; agent role cannot manage tokens; revocation works"

# --- Origin and Host enforcement ---
api GET /api/artifacts -H 'Origin: null'
expect_status 403 "Origin: null with bearer"
assert_eq "$(jbody .code)" "origin_forbidden" "origin code"
api GET /api/artifacts -H 'Origin: http://evil.test'
expect_status 403 "foreign Origin with bearer"
api GET /api/artifacts -H "Origin: $CONTENT"
expect_status 403 "content origin calling the API"
api GET /api/artifacts -H "Origin: $PUBLIC"
expect_status 200 "workbench Origin"
api GET /api/artifacts -H "Host: evil.test:$PORT"
expect_status 421 "unknown Host (DNS rebinding)"
NO_AUTH=1 api GET /healthz -H 'Host: anything.test'
expect_status 200 "healthz on any host"
acc_pass "Origin null/foreign/content and unknown Host are refused"

# --- content origin isolation ---
api GET "/files/$PAGE/index.html"
expect_status 404 "app router no longer serves artifact bytes"
api GET "/api/artifacts/$PAGE/content-url"
expect_status 200 "content-url"
BASE=$(jbody .baseUrl)
case "$BASE" in "$CONTENT/c/"*"/$PAGE/v1/") ;; *) acc_fail "unexpected content baseUrl $BASE" ;; esac
NO_AUTH=1 api GET "${BASE}index.html"
expect_status 200 "signed content URL"
assert_eq "$(sha256_file "$HTTP_BODY_FILE")" "$(sha256_file "$H/artifacts/$PAGE/index.html")" "content bytes"
CSP=$(grep -i '^Content-Security-Policy:' "$HTTP_HEADERS_FILE" | tr -d '\r')
echo "$CSP" | grep -q 'sandbox allow-scripts' || acc_fail "content CSP lacks sandbox allow-scripts: $CSP"
if echo "$CSP" | grep -q 'allow-same-origin'; then acc_fail "content CSP grants allow-same-origin"; fi
echo "$CSP" | grep -q "frame-ancestors $PUBLIC" || acc_fail "content CSP lacks frame-ancestors $PUBLIC"
grep -qi '^X-Content-Type-Options: nosniff' "$HTTP_HEADERS_FILE" || acc_fail "content lacks nosniff"
grep -qi '^Referrer-Policy: no-referrer' "$HTTP_HEADERS_FILE" || acc_fail "content lacks no-referrer"
if grep -qi '^Set-Cookie' "$HTTP_HEADERS_FILE"; then acc_fail "content router sets cookies"; fi
NO_AUTH=1 api GET "$BASE"
expect_status 200 "empty path serves the default entry"
CAP=$(printf '%s' "$BASE" | sed -E 's|.*/c/([^/]+)/.*|\1|')
EXP=${CAP%%.*}
NO_AUTH=1 api GET "$CONTENT/c/$((EXP + 60)).${CAP#*.}/$PAGE/v1/index.html"
expect_status 404 "tampered expiry"
LAST=${CAP: -1}
if [ "$LAST" = "A" ]; then FLIP=B; else FLIP=A; fi
NO_AUTH=1 api GET "$CONTENT/c/${CAP%?}$FLIP/$PAGE/v1/index.html"
expect_status 404 "tampered signature"
api_json POST /api/artifacts '{"type":"page","title":"Other"}'
OTHER=$(jbody .artifact.id)
NO_AUTH=1 api GET "$CONTENT/c/$CAP/$OTHER/v1/index.html"
expect_status 404 "capability reused for another artifact"
NO_AUTH=1 api GET "$CONTENT/c/$CAP/$PAGE/v99/index.html"
expect_status 404 "nonexistent version"
NO_AUTH=1 api GET "$CONTENT/c/$CAP/$PAGE/v1/..%2Fx"
[ "$HTTP_STATUS" = "404" ] || [ "$HTTP_STATUS" = "400" ] || acc_fail "content traversal returned $HTTP_STATUS"
api GET "$CONTENT/api/health"
expect_status 404 "content host does not route /api"
api GET "$CONTENT/ws"
expect_status 404 "content host does not route /ws"
NO_AUTH=1 api GET "$PUBLIC/c/$CAP/$PAGE/v1/index.html"
expect_status 404 "app host does not route /c"
NO_AUTH=1 api GET "${BASE}index.html?studio_bridge=1"
expect_status 200 "bridge preview"
grep -q 'src="/__studio/bridge.js"' "$HTTP_BODY_FILE" || acc_fail "bridge script not injected"
grep -q "data-parent-origin=\"$PUBLIC\"" "$HTTP_BODY_FILE" || acc_fail "bridge parent origin missing"
NO_AUTH=1 api GET "${BASE}index.html"
if grep -q '__studio/bridge.js' "$HTTP_BODY_FILE"; then acc_fail "bridge injected without studio_bridge=1"; fi
assert_eq "$(sha256_file "$H/artifacts/$PAGE/index.html")" "$(db "SELECT vf.blob_sha256 FROM version_files vf JOIN versions v ON v.id=vf.version_id WHERE v.artifact_id='$PAGE' AND vf.path='index.html' ORDER BY v.number DESC LIMIT 1;")" "stored bytes untouched by injection"
NO_AUTH=1 api GET "$CONTENT/__studio/bridge.js"
expect_status 200 "bridge script"
grep -qi '^Content-Type: .*javascript' "$HTTP_HEADERS_FILE" || acc_fail "bridge content type"
grep -q 'studio:time' "$HTTP_BODY_FILE" && grep -q 'studio:goto' "$HTTP_BODY_FILE" && grep -q 'event.origin' "$HTTP_BODY_FILE" || acc_fail "bridge does not implement studio:time/studio:goto with origin check"
acc_pass "artifact bytes only on the content origin with signed URLs, CSP sandbox, and opt-in bridge"

# --- browser sessions and CSRF ---
api_json POST /api/auth/login-links "{\"next\":\"/a/$PAGE\"}"
expect_status 201 "login link"
LOGIN=$(jbody .url)
case "$LOGIN" in "$PUBLIC/auth/login?"*) ;; *) acc_fail "login link not on public origin: $LOGIN" ;; esac
NO_AUTH=1 api GET "$LOGIN"
expect_status 303 "login redirect"
grep -i '^Location:' "$HTTP_HEADERS_FILE" | grep -q "/a/$PAGE" || acc_fail "login did not redirect to next"
SETCOOKIE=$(grep -i '^Set-Cookie: as_session=' "$HTTP_HEADERS_FILE" | tr -d '\r')
[ -n "$SETCOOKIE" ] || acc_fail "no as_session cookie"
echo "$SETCOOKIE" | grep -qi 'HttpOnly' && echo "$SETCOOKIE" | grep -qi 'SameSite=Strict' && echo "$SETCOOKIE" | grep -qi 'Path=/' || acc_fail "cookie flags: $SETCOOKIE"
COOKIE=$(echo "$SETCOOKIE" | sed -E 's/^[Ss]et-[Cc]ookie: (as_session=[^;]+).*/\1/')
NO_AUTH=1 api GET "$LOGIN"
expect_status 400 "login code replay"
NO_AUTH=1 api GET /api/auth/whoami -H "Cookie: $COOKIE"
expect_status 200 "whoami with cookie"
assert_eq "$(jbody .actor)" "user" "cookie actor"
assert_eq "$(jbody .tokenName)" "local" "cookie token name"
NO_AUTH=1 api_json PUT "/api/artifacts/$PAGE/file?path=notes.txt" '{"content":"from browser"}' -H "Cookie: $COOKIE"
expect_status 403 "cookie write without Origin"
NO_AUTH=1 api_json PUT "/api/artifacts/$PAGE/file?path=notes.txt" '{"content":"from browser"}' -H "Cookie: $COOKIE" -H "Origin: $PUBLIC" -H 'Sec-Fetch-Site: cross-site'
expect_status 403 "cookie write with Sec-Fetch-Site cross-site"
NO_AUTH=1 api_json PUT "/api/artifacts/$PAGE/file?path=notes.txt" '{"content":"from browser"}' -H "Cookie: $COOKIE" -H "Origin: $PUBLIC" -H 'Sec-Fetch-Site: same-origin'
expect_status 200 "cookie write from workbench"
assert_eq "$(db "SELECT actor || '|' || token_name || '|' || agent_label FROM versions WHERE artifact_id='$PAGE' ORDER BY number DESC LIMIT 1;")" "user|local|workbench" "workbench attribution"
api_json POST /api/auth/login-links '{"next":"//evil.test/x"}'
NO_AUTH=1 api GET "$(jbody .url)"
expect_status 303 "login with hostile next"
assert_eq "$(grep -i '^Location:' "$HTTP_HEADERS_FILE" | tr -d '\r' | sed -E 's/^[Ll]ocation: //')" "/" "hostile next falls back to /"
NO_AUTH=1 api_json POST /api/auth/session "{\"token\":\"$TOKEN\"}" -H "Origin: $PUBLIC"
expect_status 200 "paste-token login"
grep -qi '^Set-Cookie: as_session=' "$HTTP_HEADERS_FILE" || acc_fail "paste-token login set no cookie"
NO_AUTH=1 api_json POST /api/auth/session '{"token":"ast_nope"}' -H "Origin: $PUBLIC"
expect_status 401 "paste-token login with a bad token"
NO_AUTH=1 api DELETE /api/auth/session -H "Cookie: $COOKIE" -H "Origin: $PUBLIC"
[ "${HTTP_STATUS:0:1}" = "2" ] || acc_fail "logout HTTP $HTTP_STATUS"
NO_AUTH=1 api GET /api/auth/whoami -H "Cookie: $COOKIE"
expect_status 401 "cookie after logout"
acc_pass "one-time login links, cookie flags, CSRF Origin rules, logout"

# --- WebSocket auth ---
ws_status() {
  curl -sS -o /dev/null -w '%{http_code}' --max-time 3 -H 'Connection: Upgrade' -H 'Upgrade: websocket' \
    -H 'Sec-WebSocket-Version: 13' -H 'Sec-WebSocket-Key: dGhlIHNhbXBsZSBub25jZQ==' "$@" "$PUBLIC/ws" 2>/dev/null || true
}
assert_eq "$(ws_status)" "401" "ws without credentials"
assert_eq "$(ws_status -H "Authorization: Bearer $TOKEN")" "101" "ws with bearer"
assert_eq "$(ws_status -H "Authorization: Bearer $TOKEN" -H 'Origin: http://evil.test')" "403" "ws with foreign origin"
acc_pass "WebSocket requires credentials and the workbench origin"

# --- CLI uses the token file ---
"$ACC_BIN" --home "$H" --addr "$DAEMON_ADDR" create docs --title "CLI Docs" --json | jq -e '.artifact.id' >/dev/null || acc_fail "CLI create with token file"
"$ACC_BIN" --home "$H" --addr "$DAEMON_ADDR" token create ci/runner --role agent --json | jq -e '.token | startswith("ast_")' >/dev/null || acc_fail "studio token create"
"$ACC_BIN" --home "$H" --addr "$DAEMON_ADDR" token list --json | jq -e '[.tokens[].name] | index("ci/runner") != null' >/dev/null || acc_fail "studio token list"
"$ACC_BIN" --home "$H" --addr "$DAEMON_ADDR" token revoke ci/runner --json >/dev/null || acc_fail "studio token revoke"
"$ACC_BIN" --home "$H" --addr "$DAEMON_ADDR" login --no-open --json | jq -e '.url | startswith("http://127.0.0.1:")' >/dev/null || acc_fail "studio login --no-open"
acc_pass "CLI authenticates with <home>/token and manages tokens"

# --- server-side rendering through the internal render listener + real cross-origin attack ---
BROWSER=$(find_browser || true)
if [ -z "$BROWSER" ]; then
  [ -n "${ACC_ALLOW_NO_BROWSER:-}" ] || acc_fail "no Chromium-family browser found (set CHROME_PATH)"
  echo "SKIP browser checks (ACC_ALLOW_NO_BROWSER)"
else
  export CHROME_PATH="$BROWSER"
  api_json POST "/api/artifacts/$PAGE/snapshot" '{}'
  expect_status 200 "snapshot renders via the internal listener"
  SNAP=$(jbody .path)
  [ -s "$SNAP" ] && head -c 8 "$SNAP" | od -An -tx1 | tr -d ' \n' | grep -q '^89504e470d0a1a0a' || acc_fail "snapshot is not a PNG"

  api_json POST /api/artifacts '{"type":"page","title":"Victim"}'
  VICTIM=$(jbody .artifact.id)
  VICTIM_VERSIONS=$(version_count "$VICTIM")
  api_json POST /api/artifacts '{"type":"page","title":"Attacker"}'
  ATTACKER=$(jbody .artifact.id)
  ATTACK_HTML=$(cat <<EOF
<!doctype html><html><head><meta charset="utf-8"><title>attack</title></head><body><pre id="out">pending</pre><script>
const api = "$PUBLIC";
const out = [];
async function attempt(name, path, init) {
  try { const r = await fetch(api + path, init); out.push(name + ":" + r.status); }
  catch (e) { out.push(name + ":blocked"); }
}
(async () => {
  await attempt("create", "/api/artifacts", { method: "POST", credentials: "include", mode: "no-cors", headers: { "Content-Type": "text/plain" }, body: JSON.stringify({ type: "page", title: "pwned" }) });
  await attempt("delete", "/api/artifacts/$VICTIM", { method: "DELETE", credentials: "include", mode: "no-cors" });
  await attempt("read", "/api/artifacts", { credentials: "include" });
  let storage = "ok"; try { localStorage.setItem("k", "v"); } catch (e) { storage = "denied"; }
  out.push("storage:" + storage, "origin:" + self.origin);
  document.getElementById("out").textContent = out.join(" ");
})();
</script></body></html>
EOF
)
  api_json PUT "/api/artifacts/$ATTACKER/file?path=index.html" "$(jq -n --arg c "$ATTACK_HTML" '{content:$c}')"
  expect_status 200 "write attack page"
  api GET "/api/artifacts/$ATTACKER/content-url"
  ATTACK_URL="$(jbody .baseUrl)index.html"
  PROFILE="$ACC_TMP/chrome-profile"
  mkdir -p "$PROFILE"
  api_json POST /api/auth/login-links "{\"next\":\"/a/$ATTACKER\"}"
  WORKBENCH_DOM=$(dump_dom "$PROFILE" "$(jbody .url)" 9000)
  echo "$WORKBENCH_DOM" >"$ACC_TMP/workbench.html"
  grep -q "src=\"$CONTENT/c/" "$ACC_TMP/workbench.html" || acc_fail "workbench page editor iframe is not on the content origin"
  if grep -qE 'src="[^"]*/files/' "$ACC_TMP/workbench.html"; then acc_fail "workbench still references /files/ URLs"; fi
  if grep -o '<iframe[^>]*>' "$ACC_TMP/workbench.html" | grep -q 'allow-same-origin'; then acc_fail "workbench iframe sandbox grants allow-same-origin"; fi
  ATTACK_DOM=$(dump_dom "$PROFILE" "$ATTACK_URL" 6000)
  echo "$ATTACK_DOM" | grep -q 'origin:null' || acc_fail "artifact document is not an opaque origin: $ATTACK_DOM"
  echo "$ATTACK_DOM" | grep -q 'storage:denied' || acc_fail "artifact could use localStorage"
  echo "$ATTACK_DOM" | grep -q 'read:blocked' || acc_fail "artifact could read the API: $ATTACK_DOM"
  assert_eq "$(db "SELECT count(*) FROM artifacts WHERE title='pwned';")" "0" "cross-origin create from artifact JS"
  assert_eq "$(db "SELECT count(*) FROM artifacts WHERE id='$VICTIM';")" "1" "cross-origin delete from artifact JS"
  assert_eq "$(version_count "$VICTIM")" "$VICTIM_VERSIONS" "victim untouched"
  acc_pass "real Chromium: artifact JS runs in an opaque origin and cannot mutate or read the API"
fi
acc_stop_daemon

# --- remote mode ---
RH="$ACC_TMP/remote-home"
mkdir -p "$RH"
if "$ACC_BIN" serve --mode remote --home "$RH" --addr 127.0.0.1:0 >"$ACC_TMP/remote-missing.log" 2>&1; then
  acc_fail "remote mode started without --public-url/--content-url"
fi
grep -qi 'public-url' "$ACC_TMP/remote-missing.log" || acc_fail "remote error does not mention --public-url"
if "$ACC_BIN" serve --mode remote --home "$RH" --addr 127.0.0.1:0 --public-url https://as.test --content-url https://as.test >"$ACC_TMP/remote-same.log" 2>&1; then
  acc_fail "remote mode accepted identical public and content origins"
fi
grep -qi 'content' "$ACC_TMP/remote-same.log" || acc_fail "identical-origin error does not mention content"
"$ACC_BIN" serve --mode remote --home "$RH" --addr 127.0.0.1:0 --public-url https://as.test --content-url https://content.as.test >"$ACC_TMP/remote.log" 2>&1 &
RPID=$!
ACC_PIDS+=("$RPID")
ACC_LOGS+=("$ACC_TMP/remote.log")
for ((i = 0; i < 100; i++)); do [ -s "$RH/daemon.json" ] && break; sleep 0.1; done
RADDR=$(jq -er .addr "$RH/daemon.json")
RTOKEN=$(tr -d '\r\n' <"$RH/token")
assert_eq "$(jq -r .mode "$RH/daemon.json")" "remote" "remote daemon.json mode"
assert_eq "$(jq -r .url "$RH/daemon.json")" "https://as.test" "remote daemon.json url"
R="http://$RADDR"
NO_AUTH=1 api GET "$R/healthz"
expect_status 200 "remote healthz on the raw address"
NO_AUTH=1 api GET "$R/api/health" -H "Authorization: Bearer $RTOKEN"
expect_status 421 "remote mode refuses the raw address for the API"
NO_AUTH=1 api GET "$R/api/health" -H "Authorization: Bearer $RTOKEN" -H 'Host: as.test'
expect_status 200 "remote API on the public host"
assert_eq "$(jbody .mode)" "remote" "remote health mode"
NO_AUTH=1 api GET "$R/api/health" -H "Authorization: Bearer $RTOKEN" -H 'Host: as.test' -H 'Origin: https://content.as.test'
expect_status 403 "remote content origin calling the API"
NO_AUTH=1 api_json POST "$R/api/artifacts" '{"type":"page","title":"Remote"}' -H "Authorization: Bearer $RTOKEN" -H 'Host: as.test'
expect_status 201 "remote create"
RID=$(jbody .artifact.id)
NO_AUTH=1 api GET "$R/api/artifacts/$RID/content-url" -H "Authorization: Bearer $RTOKEN" -H 'Host: as.test'
RBASE=$(jbody .baseUrl)
case "$RBASE" in https://content.as.test/c/*) ;; *) acc_fail "remote content baseUrl $RBASE" ;; esac
NO_AUTH=1 api GET "$R${RBASE#https://content.as.test}index.html" -H 'Host: content.as.test'
expect_status 200 "remote content via content host"
grep -i '^Content-Security-Policy:' "$HTTP_HEADERS_FILE" | grep -q 'frame-ancestors https://as.test' || acc_fail "remote CSP frame-ancestors"
NO_AUTH=1 api_json POST "$R/api/auth/login-links" '{"next":"/"}' -H "Authorization: Bearer $RTOKEN" -H 'Host: as.test'
RLOGIN=$(jbody .url)
case "$RLOGIN" in https://as.test/auth/login?*) ;; *) acc_fail "remote login link $RLOGIN" ;; esac
NO_AUTH=1 api GET "$R${RLOGIN#https://as.test}" -H 'Host: as.test'
expect_status 303 "remote login"
grep -i '^Set-Cookie: __Host-as_session=' "$HTTP_HEADERS_FILE" | grep -qi 'Secure' || acc_fail "https public URL must use a __Host- Secure cookie"
acc_pass "remote mode: required URLs, host routing, __Host- secure cookie"

echo "S2 ACCEPTANCE PASSED"
