#!/usr/bin/env bash
# S5 acceptance: workbench UI driven in a real headless Chromium through the
# UI contract in docs/design/platform-v2.md §11.1 — login, projects, artifact
# lists (search/filter/deleted/restore), canvas with live version updates,
# history drawer (group, preview, change list, compare, line diff) and
# rollback, plus UI-created projects/artifacts recorded with user identity.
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
CONTENT="http://localhost:$PORT"
SYNC="$ACC_TMP/sync"
mkdir -p "$SYNC"

as_label() { local label="$1" m="$2" p="$3" b="$4"; shift 4; api_json "$m" "$p" "$b" -H "X-Studio-Agent: $label" "$@"; }
login_link() {
  api_json POST /api/auth/login-links "$(jq -n --arg n "$1" '{next:$n}')"
  expect_status 201 "login link for $1"
  jbody .url
}
page_html() { printf '<!doctype html><html><head><meta charset="utf-8"><title>Landing</title></head><body><h1>%s</h1></body></html>' "$1"; }

# --- seed through the HTTP API ---
as_label "codex 7" POST /api/projects '{"name":"Brand Site","slug":"brand"}'
expect_status 201 "create project"
as_label "codex 7" POST /api/artifacts "$(jq -n --arg c "$(page_html 'Hello v1')" '{project:"brand",type:"page",title:"Landing",message:"first draft",files:[{path:"index.html",content:$c}]}')"
expect_status 201 "create page"
PAGE=$(jbody .artifact.id)
as_label "claude-code 2" POST "/api/artifacts/$PAGE/versions" "$(jq -n --arg c "$(page_html 'Hello v2')" '{baseVersion:1,message:"second draft",files:[{path:"index.html",content:$c},{path:"notes.txt",content:"todo\n"}]}')"
expect_status 201 "publish v2"
as_label "codex 7" POST "/api/artifacts/$PAGE/versions" "$(jq -n --arg c "$(page_html 'Hello v3')" '{baseVersion:2,message:"third draft",files:[{path:"index.html",content:$c}],delete:["notes.txt"]}')"
expect_status 201 "publish v3"
as_label "codex 7" POST /api/artifacts '{"project":"brand","type":"docs","title":"Spec Doc"}'
expect_status 201 "create docs"
DOC=$(jbody .artifact.id)
assert_eq "$(current_version "$PAGE")" "3" "seeded page version"

# --- SPA routes are served without auth (static shell), API is not ---
for route in / /login /p/brand "/a/$PAGE"; do
  NO_AUTH=1 api GET "$route"
  expect_status 200 "SPA shell for $route"
  grep -q '/assets/' "$HTTP_BODY_FILE" || acc_fail "$route did not return the workbench shell"
done
NO_AUTH=1 api GET /api/projects
expect_status 401 "API without auth"
acc_pass "deep links serve the SPA shell; API still requires auth"

# --- A: paste-token login keeps the requested route; logout ---
cat >"$ACC_TMP/a-login.json" <<EOF
[
  {"nav": "$PUBLIC/a/$PAGE"},
  {"waitSelector": "[data-testid=login-form]"},
  {"waitURL": "/login"},
  {"input": "[data-testid=token-input]", "value": "ast_this_is_not_a_valid_token"},
  {"click": "[data-testid=login-submit]"},
  {"waitSelector": "[data-testid=login-error]"},
  {"input": "[data-testid=token-input]", "value": "$TOKEN"},
  {"click": "[data-testid=login-submit]"},
  {"waitURL": "/a/$PAGE"},
  {"waitSelector": "[data-testid=version-badge][data-version='3']"},
  {"click": "[data-testid=logout]"},
  {"waitSelector": "[data-testid=login-form]"},
  {"nav": "$PUBLIC/p/brand"},
  {"waitSelector": "[data-testid=login-form]"}
]
EOF
probe_run a-login "$ACC_TMP/profile-a"
acc_pass "login page: bad token error, paste-token login returns to the deep link, logout"

# --- B: projects, artifact list, live list updates, create from the UI ---
LOGIN_B=$(login_link /)
cat >"$ACC_TMP/b-projects.json" <<EOF
[
  {"nav": "$LOGIN_B"},
  {"waitSelector": "[data-testid=project-card][data-slug=brand]"},
  {"waitSelector": "[data-testid=project-card][data-slug=default]"},
  {"waitEval": "document.querySelector('[data-testid=project-card][data-slug=brand]').innerText.includes('Brand Site')"},
  {"waitSelector": "[data-testid=connection-status][data-connected=true]"},
  {"expectAttr": "[data-testid=follow-toggle]", "attr": "aria-pressed", "contains": "true"},
  {"click": "[data-testid=project-card][data-slug=brand]"},
  {"waitURL": "/p/brand"},
  {"waitSelector": "[data-testid=artifact-row][data-id='$PAGE'][data-type=page]"},
  {"waitSelector": "[data-testid=artifact-row][data-id='$DOC'][data-type=docs]"},
  {"waitEval": "document.querySelectorAll('[data-testid=artifact-row]').length === 2"},
  {"input": "[data-testid=artifact-search]", "value": "Spec"},
  {"waitEval": "document.querySelectorAll('[data-testid=artifact-row]').length === 1 && !!document.querySelector('[data-testid=artifact-row][data-id=\"$DOC\"]')"},
  {"input": "[data-testid=artifact-search]", "value": ""},
  {"waitEval": "document.querySelectorAll('[data-testid=artifact-row]').length === 2"},
  {"click": "[data-testid=type-filter] [data-value=page]"},
  {"waitEval": "document.querySelectorAll('[data-testid=artifact-row]').length === 1 && !!document.querySelector('[data-testid=artifact-row][data-id=\"$PAGE\"]')"},
  {"click": "[data-testid=type-filter] [data-value='']"},
  {"waitEval": "document.querySelectorAll('[data-testid=artifact-row]').length === 2"},
  {"eval": "(() => { const t = document.querySelector('[data-testid=follow-toggle]'); if (t.getAttribute('aria-pressed') === 'true') t.click(); return true; })()"},
  {"waitEval": "document.querySelector('[data-testid=follow-toggle]').getAttribute('aria-pressed') === 'false'"},
  {"eval": "(window.__probe = 1)"},
  {"touch": "$SYNC/b-ready"},
  {"waitFile": "$SYNC/b-created", "timeoutMs": 30000},
  {"waitText": "Live Board"},
  {"waitFile": "$SYNC/b-deleted", "timeoutMs": 30000},
  {"waitEval": "!document.body.innerText.includes('Live Board')"},
  {"click": "[data-testid=show-deleted]"},
  {"waitSelector": "[data-testid=artifact-row][data-deleted=true]"},
  {"waitText": "Live Board"},
  {"click": "[data-testid=artifact-restore]"},
  {"waitEval": "!document.querySelector('[data-testid=artifact-row][data-deleted=true]')"},
  {"waitEval": "window.__probe === 1", "timeoutMs": 1000},
  {"nav": "$PUBLIC/"},
  {"click": "[data-testid=new-project]"},
  {"input": "[data-testid=project-name-input]", "value": "Field Notes"},
  {"click": "[data-testid=project-create-submit]"},
  {"waitURL": "/p/field-notes"},
  {"click": "[data-testid=new-artifact]"},
  {"click": "[data-testid=new-artifact-type] [data-value=docs]"},
  {"input": "[data-testid=new-artifact-title]", "value": "Trip Log"},
  {"click": "[data-testid=new-artifact-submit]"},
  {"waitURL": "/a/"},
  {"waitSelector": "[data-testid=version-badge][data-version='1']"},
  {"eval": "location.pathname", "label": "newpath"}
]
EOF
probe_start b-projects "$ACC_TMP/profile-b"
probe_await b-projects "$SYNC/b-ready"
as_label "grok 1" POST /api/artifacts '{"project":"brand","type":"whiteboard","title":"Live Board"}'
expect_status 201 "create live board"
BOARD=$(jbody .artifact.id)
touch "$SYNC/b-created"
sleep 1
api DELETE "/api/artifacts/$BOARD"
expect_status 200 "delete live board"
touch "$SYNC/b-deleted"
probe_finish b-projects
assert_eq "$(db "SELECT deleted_at IS NULL FROM artifacts WHERE id = '$BOARD';")" "1" "board restored from the UI"
NEWPATH=$(probe_value b-projects newpath)
NEW=${NEWPATH#/a/}
assert_eq "$(db "SELECT p.slug || '|' || p.name FROM projects p WHERE p.slug = 'field-notes';")" "field-notes|Field Notes" "UI-created project"
assert_eq "$(db "SELECT a.type || '|' || a.title || '|' || p.slug FROM artifacts a JOIN projects p ON p.id = a.project_id WHERE a.id = '$NEW';")" "docs|Trip Log|field-notes" "UI-created artifact"
assert_eq "$(db "SELECT number || ':' || kind || ':' || actor || ':' || token_name || ':' || agent_label FROM versions WHERE artifact_id = '$NEW';")" "1:create:user:local:workbench" "UI-created artifact version identity"
acc_pass "projects page, search/type filter, live create/delete, show-deleted + restore, UI-created project and artifact"

# --- C: canvas shows HEAD through the content origin and follows new versions ---
LOGIN_C=$(login_link "/a/$PAGE")
cat >"$ACC_TMP/c-canvas.json" <<EOF
[
  {"nav": "$LOGIN_C"},
  {"waitURL": "/a/$PAGE"},
  {"waitSelector": "[data-testid=version-badge][data-version='3']"},
  {"waitEval": "(() => { const t = document.querySelector('[data-testid=version-badge]').innerText; return t.includes('v3') && t.includes('local') && t.includes('codex 7'); })()"},
  {"waitEval": "document.querySelector('[data-testid=breadcrumb-project]').innerText.includes('Brand Site')"},
  {"waitSelector": "[data-testid=connection-status][data-connected=true]"},
  {"waitSelector": "[data-testid=canvas-frame]"},
  {"waitEval": "(() => { const f = document.querySelector('[data-testid=canvas-frame]'); return f.src.startsWith('$CONTENT/c/') && f.src.includes('/$PAGE/v3/'); })()"},
  {"waitEval": "!(document.querySelector('[data-testid=canvas-frame]').getAttribute('sandbox') ?? 'allow-same-origin').includes('allow-same-origin')"},
  {"eval": "document.querySelector('[data-testid=canvas-frame]').src", "label": "src3"},
  {"eval": "(window.__probe = 1)"},
  {"touch": "$SYNC/c-ready"},
  {"waitFile": "$SYNC/c-published", "timeoutMs": 30000},
  {"waitSelector": "[data-testid=version-badge][data-version='4']"},
  {"waitEval": "document.querySelector('[data-testid=version-badge]').innerText.includes('pi 1')"},
  {"waitEval": "document.querySelector('[data-testid=canvas-frame]').src.includes('/$PAGE/v4/')"},
  {"waitEval": "window.__probe === 1", "timeoutMs": 1000},
  {"eval": "document.querySelector('[data-testid=canvas-frame]').src", "label": "src4"},
  {"click": "[data-testid=breadcrumb-project]"},
  {"waitURL": "/p/brand"}
]
EOF
probe_start c-canvas "$ACC_TMP/profile-c"
probe_await c-canvas "$SYNC/c-ready"
as_label "pi 1" POST "/api/artifacts/$PAGE/versions" "$(jq -n --arg c "$(page_html 'Hello v4')" '{baseVersion:3,message:"live update",files:[{path:"index.html",content:$c}]}')"
expect_status 201 "publish v4 while the canvas is open"
touch "$SYNC/c-published"
probe_finish c-canvas
for n in 3 4; do
  SRC=$(probe_value c-canvas "src$n")
  NO_AUTH=1 api GET "$SRC"
  expect_status 200 "canvas iframe v$n URL"
  grep -q "Hello v$n" "$HTTP_BODY_FILE" || acc_fail "canvas iframe v$n does not serve version $n"
done
acc_pass "canvas: badge identity, signed content-origin iframe without allow-same-origin, live switch to v4 without reload"

# --- D: history drawer, grouping, preview, change list, compare, diff, rollback ---
LOGIN_D=$(login_link "/a/$PAGE?panel=history")
cat >"$ACC_TMP/d-history.json" <<EOF
[
  {"nav": "$LOGIN_D"},
  {"waitSelector": "[data-testid=history-panel]"},
  {"waitSelector": "[data-testid=version-item][data-number='1']"},
  {"waitSelector": "[data-testid=version-item][data-number='3']"},
  {"waitSelector": "[data-testid=version-item][data-number='4']"},
  {"waitEval": "(() => { const t = document.querySelector('[data-testid=version-item][data-number=\"2\"]').innerText; return t.includes('second draft') && t.includes('claude-code 2') && t.includes('local'); })()"},
  {"eval": "(window.__probe = 1)"},
  {"touch": "$SYNC/d-ready"},
  {"waitFile": "$SYNC/d-published", "timeoutMs": 30000},
  {"waitSelector": "[data-testid=version-group][data-count='2']"},
  {"eval": "(() => { const g = document.querySelector('[data-testid=version-group]'); if (g.getAttribute('aria-expanded') !== 'true') g.click(); return true; })()"},
  {"waitSelector": "[data-testid=version-item][data-number='5']"},
  {"waitSelector": "[data-testid=version-item][data-number='4']"},
  {"waitEval": "window.__probe === 1", "timeoutMs": 1000},
  {"click": "[data-testid=version-item][data-number='2']"},
  {"waitURL": "v=2"},
  {"waitEval": "document.querySelector('[data-testid=version-preview-frame]').src.includes('/$PAGE/v2/')"},
  {"waitEval": "!(document.querySelector('[data-testid=version-preview-frame]').getAttribute('sandbox') ?? 'allow-same-origin').includes('allow-same-origin')"},
  {"eval": "document.querySelector('[data-testid=version-preview-frame]').src", "label": "preview2"},
  {"waitSelector": "[data-testid=diff-file][data-path='notes.txt'][data-status=added]"},
  {"waitSelector": "[data-testid=diff-file][data-path='index.html'][data-status=modified]"},
  {"waitEval": "document.querySelectorAll('[data-testid=diff-file]').length === 2"},
  {"click": "[data-testid=version-item][data-number='3']"},
  {"waitSelector": "[data-testid=diff-file][data-path='notes.txt'][data-status=deleted]"},
  {"click": "[data-testid=version-item][data-number='1'] [data-testid=version-compare]"},
  {"click": "[data-testid=version-item][data-number='3'] [data-testid=version-compare]"},
  {"waitURL": "from=1"},
  {"waitURL": "to=3"},
  {"waitSelector": "[data-testid=diff-file][data-path='index.html'][data-status=modified]"},
  {"waitEval": "document.querySelectorAll('[data-testid=diff-file]').length === 1"},
  {"click": "[data-testid=diff-file][data-path='index.html']"},
  {"waitEval": "(() => { const d = document.querySelector('[data-testid=diff-view]'); return !!d && d.innerText.includes('Hello v1') && d.innerText.includes('Hello v3'); })()"},
  {"nav": "$PUBLIC/a/$PAGE?panel=history&from=1&to=2"},
  {"waitSelector": "[data-testid=diff-file][data-path='notes.txt'][data-status=added]"},
  {"nav": "$PUBLIC/a/$PAGE?panel=history&v=2"},
  {"waitSelector": "[data-testid=version-restore]"},
  {"click": "[data-testid=version-restore]"},
  {"waitSelector": "[data-testid=confirm-restore]"},
  {"click": "[data-testid=confirm-restore]"},
  {"waitSelector": "[data-testid=version-badge][data-version='6']"},
  {"waitSelector": "[data-testid=version-item][data-number='6']"},
  {"nav": "$PUBLIC/a/$PAGE?v=1"},
  {"waitSelector": "[data-testid=readonly-banner]"},
  {"waitEval": "document.querySelector('[data-testid=canvas-frame]').src.includes('/$PAGE/v1/')"}
]
EOF
probe_start d-history "$ACC_TMP/profile-d"
probe_await d-history "$SYNC/d-ready"
as_label "pi 1" POST "/api/artifacts/$PAGE/versions" "$(jq -n --arg c "$(page_html 'Hello v5')" '{baseVersion:4,message:"polish",files:[{path:"index.html",content:$c}]}')"
expect_status 201 "publish v5 while the history drawer is open"
touch "$SYNC/d-published"
probe_finish d-history
NO_AUTH=1 api GET "$(probe_value d-history preview2)"
expect_status 200 "history preview v2 URL"
grep -q "Hello v2" "$HTTP_BODY_FILE" || acc_fail "history preview does not serve version 2"
assert_eq "$(db "SELECT kind || ':' || restored_from || ':' || actor || ':' || token_name || ':' || agent_label FROM versions WHERE artifact_id = '$PAGE' AND number = 6;")" "rollback:2:user:local:workbench" "UI rollback version"
assert_eq "$(cat "$H/artifacts/$PAGE/index.html")" "$(page_html 'Hello v2')" "work tree restored to v2"
[ -f "$H/artifacts/$PAGE/notes.txt" ] || acc_fail "rollback to v2 did not restore notes.txt"
assert_eq "$(current_version "$PAGE")" "6" "page HEAD after UI rollback"
check_invariants
acc_pass "history drawer: identity, live append + grouping, preview, change list, compare + line diff, rollback, read-only ?v="

echo "S5 ACCEPTANCE PASSED"
