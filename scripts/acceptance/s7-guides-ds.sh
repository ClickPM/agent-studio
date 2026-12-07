#!/usr/bin/env bash
# S7 acceptance (design doc §9.4, §12): quickstart guides for all 9 types whose
# starter files pass check, intent-based type recommendation, design systems as
# first-class project defaults (auto-install, versioned installs, outdated +
# sync incl. the workbench button), and check coverage on every HTML entry.
source "$(dirname "${BASH_SOURCE[0]}")/lib.sh"

TYPES="data design design-system docs motion page sheets slides whiteboard"
DS_TYPES="data design motion page slides"

acc_build
acc_build_probe
BROWSER=$(find_browser || true)
[ -n "$BROWSER" ] || acc_fail "no Chromium-family browser found (set CHROME_PATH)"
H="$ACC_TMP/home"
acc_start_daemon "$H"
DB_HOME="$H"
PORT=${DAEMON_ADDR##*:}
PUBLIC="http://127.0.0.1:$PORT"

has_code() { jq -e --arg c "$1" --arg f "$2" '[.diagnostics.diagnostics[]? | select(.code == $c and .file == $f)] | length > 0' "$HTTP_BODY_FILE" >/dev/null; }
no_code() { jq -e --arg c "$1" '[.diagnostics.diagnostics[]? | select(.code == $c)] | length == 0' "$HTTP_BODY_FILE" >/dev/null; }
publish_files() { # <id> <files-json> [extra jq object merged into the body]
  local id="$1" files="$2" extra="${3:-}"
  [ -n "$extra" ] || extra='{}'
  api_json POST "/api/artifacts/$id/versions" "$(jq -n --argjson b "$(current_version "$id")" --argjson f "$files" --argjson x "$extra" '{baseVersion:$b, files:$f} + $x')"
  expect_status 201 "publish to $id"
}

api_json POST /api/projects '{"name":"Plain"}'
expect_status 201 "create plain project"
assert_eq "$(jbody .project.slug)" "plain" "derived slug"
api_json POST /api/projects '{"name":"Branded","slug":"branded"}'
expect_status 201 "create branded project"

# --- quickstart guides and starter files for every type ---
mcp_init guide-reader 1.0
for type in $TYPES; do
  tool_ok studio_quickstart "{\"type\":\"$type\",\"project\":\"plain\"}"
  assert_eq "$(tj .typeSpec.id)" "$type" "quickstart $type typeSpec"
  assert_eq "$(jq -r .designSystem "$TOOL_JSON")" "null" "quickstart $type in a project without DS"
  GUIDE=$(tj .guide)
  for heading in "## Entry" "## Layout" "## Design system" "## Checks" "## Example"; do
    printf '%s\n' "$GUIDE" | grep -qx "$heading" || acc_fail "$type guide lacks the '$heading' section"
  done
  FILES=$(jq -c '[.starterFiles[] | select(.content != null) | {path, content}]' "$TOOL_JSON")
  [ "$(printf '%s' "$FILES" | jq length)" -gt 0 ] || acc_fail "$type quickstart returned no starter file contents"
  BODY=$(jq -n --arg t "$type" --argjson f "$FILES" '{project:"plain", type:$t, title:("Starter " + $t), files:$f}')
  api_json POST /api/artifacts "$BODY"
  expect_status 201 "publish $type starter files"
  jq -e '.diagnostics.passed == true' "$HTTP_BODY_FILE" >/dev/null || acc_fail "$type starter files fail check: $(jq -c .diagnostics "$HTTP_BODY_FILE")"
done
for pair in "investor slide deck:slides" "quarterly budget spreadsheet:sheets" "brand color tokens design system:design-system" "animated product intro video:motion"; do
  tool_ok studio_quickstart "$(jq -n --arg i "${pair%%:*}" '{intent:$i}')"
  assert_eq "$(tj .recommendedType)" "${pair##*:}" "recommendedType for '${pair%%:*}'"
done
acc_pass "quickstart: 9 guides with Entry/Layout/Design system/Checks/Example, starter files pass check, intent recommendations"

# --- design system as a project default ---
api_json POST /api/artifacts '{"project":"branded","type":"design-system","title":"Brand DS"}'
expect_status 201 "create DS"
DS=$(jbody .artifact.id)
api_json POST "/api/artifacts/$DS/design-system/generate" '{}'
case "$HTTP_STATUS" in 200 | 201) ;; *) acc_fail "generate DS: HTTP $HTTP_STATUS $(body)" ;; esac
DSV=$(current_version "$DS")
[ -f "$H/artifacts/$DS/project/tokens.css" ] || acc_fail "DS generate wrote no tokens.css"
api_json PATCH /api/projects/branded "{\"designSystemId\":\"$DS\"}"
expect_status 200 "set project default DS"
for type in $DS_TYPES; do
  api_json POST /api/artifacts "{\"project\":\"branded\",\"type\":\"$type\",\"title\":\"Branded $type\"}"
  expect_status 201 "create branded $type"
  ID=$(jbody .artifact.id)
  assert_eq "$(jbody .artifact.designSystemId)" "$DS" "$type auto-installs the project DS"
  assert_eq "$(jbody .artifact.designSystemVersion)" "$DSV" "$type records the installed DS version"
  assert_eq "$(version_count "$ID")" "1" "$type create + install is one version"
  assert_eq "$(sha256_file "$H/artifacts/$ID/project/design-system/tokens.css")" "$(sha256_file "$H/artifacts/$DS/project/tokens.css")" "$type installed tokens.css"
  head_manifest "$ID" | grep -q '^project/design-system/tokens.css ' || acc_fail "$type DS files are not in the v1 manifest"
  jq -e '.diagnostics.passed == true' "$HTTP_BODY_FILE" >/dev/null || acc_fail "branded $type scaffold fails check: $(jq -c .diagnostics "$HTTP_BODY_FILE")"
  eval "BRANDED_$(printf '%s' "$type" | tr - _)=$ID"
done
api_json POST /api/artifacts '{"project":"branded","type":"docs","title":"Branded docs"}'
expect_status 201 "create branded docs"
assert_eq "$(jq -r '.artifact.designSystemId // "none"' "$HTTP_BODY_FILE")" "none" "docs does not take a DS"
tool_ok studio_quickstart '{"type":"design","project":"branded"}'
assert_eq "$(tj .designSystem.id)" "$DS" "quickstart designSystem id"
assert_eq "$(tj .designSystem.version)" "$DSV" "quickstart designSystem version"
assert_eq "$(tj .designSystem.name)" "Brand DS" "quickstart designSystem name"
for var in $(jq -r '.designSystem.cssVariables[]' "$TOOL_JSON"); do
  case "$var" in --*) ;; *) acc_fail "cssVariables entry $var is not a custom property" ;; esac
  grep -q -- "$var:" "$H/artifacts/$DS/project/tokens.css" || acc_fail "cssVariables lists $var which tokens.css does not define"
done
[ "$(jq '.designSystem.cssVariables | length' "$TOOL_JSON")" -ge 5 ] || acc_fail "quickstart lists too few cssVariables"
MD_BYTES=$(jq -j '.designSystem.designMd' "$TOOL_JSON" | wc -c | tr -d ' ')
[ "$MD_BYTES" -gt 0 ] && [ "$MD_BYTES" -le 4096 ] || acc_fail "designMd must be 1..4096 bytes, got $MD_BYTES"
acc_pass "project default DS auto-installs into data/design/motion/page/slides in v1; quickstart exposes it"

# --- DS evolves: outdated, then sync ---
DES=$BRANDED_design
TOKENS=$(jq '.themes.light.colors.primary = "#0b6e4f"' "$H/artifacts/$DS/project/tokens.json")
publish_files "$DS" "$(jq -n --arg c "$TOKENS" '[{path:"project/tokens.json", content:$c}]')"
api_json POST "/api/artifacts/$DS/design-system/generate" '{}'
case "$HTTP_STATUS" in 200 | 201) ;; *) acc_fail "regenerate DS: HTTP $HTTP_STATUS $(body)" ;; esac
NEWDSV=$(current_version "$DS")
[ "$NEWDSV" -gt "$DSV" ] || acc_fail "DS did not get a new version"
api GET "/api/artifacts/$DES"
expect_status 200 "get dependent design"
assert_eq "$(jq -c '.designSystem | {designSystemId, installedVersion, latestVersion, outdated}' "$HTTP_BODY_FILE")" "{\"designSystemId\":\"$DS\",\"installedVersion\":$DSV,\"latestVersion\":$NEWDSV,\"outdated\":true}" "DSStatus after the DS moved on"
tool_ok studio_design_system "{\"action\":\"status\",\"artifact_id\":\"$DES\"}"
assert_eq "$(tj .outdated)" "true" "studio_design_system status outdated"

# the workbench shows the outdated state and syncs with one click
api_json POST /api/auth/login-links "{\"next\":\"/a/$DES\"}"
LOGIN=$(jbody .url)
BEFORE=$(current_version "$DES")
cat >"$ACC_TMP/ds-sync.json" <<EOF
[
  {"nav": "$LOGIN"},
  {"waitSelector": "[data-testid=ds-status][data-outdated=true]"},
  {"click": "[data-testid=ds-sync]"},
  {"waitSelector": "[data-testid=ds-status][data-outdated=false]"},
  {"waitSelector": "[data-testid=version-badge][data-version='$((BEFORE + 1))']"}
]
EOF
probe_run ds-sync "$ACC_TMP/profile-ds"
assert_eq "$(db "SELECT kind || ':' || actor FROM versions WHERE artifact_id = '$DES' AND number = $((BEFORE + 1));")" "ds_install:user" "workbench sync version"
assert_eq "$(db "SELECT design_system_version FROM artifacts WHERE id = '$DES';")" "$NEWDSV" "design_system_version after sync"
assert_eq "$(sha256_file "$H/artifacts/$DES/project/design-system/tokens.css")" "$(sha256_file "$H/artifacts/$DS/project/tokens.css")" "synced tokens.css"
grep -q '0b6e4f' "$H/artifacts/$DES/project/design-system/tokens.css" || acc_fail "synced tokens.css lacks the new primary color"

# API install without designSystemId uses the project default's latest version
PG=$BRANDED_page
api_json POST "/api/artifacts/$PG/design-system/install" '{}'
case "$HTTP_STATUS" in 200 | 201) ;; *) acc_fail "install project default DS: HTTP $HTTP_STATUS $(body)" ;; esac
assert_eq "$(jbody .version.kind)" "ds_install" "install version kind"
assert_eq "$(jbody .artifact.designSystemVersion)" "$NEWDSV" "install picks the latest DS version"
api GET "/api/artifacts/$PG"
assert_eq "$(jbody .designSystem.outdated)" "false" "page no longer outdated"
acc_pass "DS versions: outdated status over HTTP and MCP, one-click workbench sync, default install"

# --- check coverage on HTML entries once a DS is installed ---
RAW='<p style="color:#ff0000">raw</p>'
publish_files "$PG" "$(jq -n --arg c "<!doctype html><html><head><link rel=stylesheet href=project/tokens.css></head><body>$RAW<img src=\"missing.png\" alt=\"gone\"></body></html>" --arg m '{"version":1,"capabilities":["dom","local-storage"]}' '[{path:"index.html",content:$c},{path:".artifact.json",content:$m}]')"
has_code ds.raw_color index.html || acc_fail "page raw color not reported: $(jq -c .diagnostics "$HTTP_BODY_FILE")"
has_code design.missing_asset index.html || acc_fail "page missing asset not reported"
jq -e '[.diagnostics.diagnostics[] | select(.code == "page.local_storage" and .severity == "warning")] | length == 1' "$HTTP_BODY_FILE" >/dev/null || acc_fail "page local-storage capability warning missing"
DATA=$BRANDED_data
publish_files "$DATA" "$(jq -n --arg c "<!doctype html><html><body>$RAW</body></html>" '[{path:"project/dashboard.html",content:$c}]')"
has_code ds.raw_color project/dashboard.html || acc_fail "data dashboard raw color not reported"
MOTION=$BRANDED_motion
publish_files "$MOTION" "$(jq -n --arg c "<!doctype html><html><body>$RAW</body></html>" '[{path:"project/scenes/scene-01.html",content:$c}]')"
has_code ds.raw_color project/scenes/scene-01.html || acc_fail "motion scene raw color not reported"
publish_files "$MOTION" "$(jq -n --arg c "<!doctype html><html><body><p style=\"color:var(--color-primary)\">ok</p></body></html>" '[{path:"project/scenes/scene-01.html",content:$c}]')"
no_code ds.raw_color || acc_fail "token-based scene still reported a raw color"
api_json POST "/api/artifacts/$PG/edits" '{"path":"index.html","edits":[{"oldString":"#ff0000","newString":"var(--color-primary)"}]}'
expect_status 201 "edit away the raw color"
no_code ds.raw_color || acc_fail "edit result still reports the raw color"
jq -e '.diagnostics | has("passed")' "$HTTP_BODY_FILE" >/dev/null || acc_fail "edit result carries no check diagnostics"
publish_files "$PG" '[{"path":"notes.txt","content":"x"}]' '{"check":false}'
assert_eq "$(jq -r '.diagnostics // "absent"' "$HTTP_BODY_FILE")" "absent" "check:false skips diagnostics"
api_json POST /api/artifacts "$(jq -n --arg c "<!doctype html><html><body>$RAW</body></html>" '{project:"plain",type:"page",title:"No DS",files:[{path:"index.html",content:$c}]}')"
expect_status 201 "page without DS"
no_code ds.raw_color || acc_fail "raw colors must only be checked when a DS is installed"
check_invariants
acc_pass "check covers page/data/motion HTML entries, local-storage warning, runs on publish/edit, check:false"

echo "S7 ACCEPTANCE PASSED"
