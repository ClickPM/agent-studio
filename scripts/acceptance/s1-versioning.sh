#!/usr/bin/env bash
# S1 acceptance: versioned data model, content-addressed blobs, single write
# path, materialized work tree, legacy v1 migration. Real binary, real disk,
# real SQLite; isolated homes and random ports only.
source "$(dirname "${BASH_SOURCE[0]}")/lib.sh"

acc_build
H="$ACC_TMP/home"
acc_start_daemon "$H"
DB_HOME="$H"

assert_eq "$(db 'PRAGMA user_version;')" "4" "schema user_version"
assert_eq "$(db "SELECT count(*) FROM projects WHERE slug = 'default';")" "1" "default project exists"
acc_pass "fresh home has schema v2 and the default project"

# --- creation is exactly one version (scaffold + DS generate + DS install) ---
api_json POST /api/artifacts '{"type":"design-system","title":"Acceptance DS"}' -H 'X-Studio-Agent: acc-agent/1.0'
expect_status 201 "create design-system"
DS=$(jbody '.artifact.id')
assert_eq "$(version_count "$DS")" "1" "design-system create version count"
assert_eq "$(db "SELECT kind FROM versions WHERE artifact_id='$DS' AND number=1;")" "create" "create kind"
assert_eq "$(db "SELECT agent_label FROM versions WHERE artifact_id='$DS' AND number=1;")" "acc-agent/1.0" "agent label recorded from X-Studio-Agent"
assert_eq "$(jbody '.artifact.currentVersion')" "1" "currentVersion in create response"
[ -n "$(jbody '.artifact.projectId')" ] || acc_fail "projectId missing from artifact JSON"
for f in project/tokens.json project/tokens.css project/manifest.json project/DESIGN.md; do
  assert_eq "$(db "SELECT count(*) FROM version_files vf JOIN versions v ON v.id=vf.version_id WHERE v.artifact_id='$DS' AND v.number=1 AND vf.path='$f';")" "1" "DS v1 contains $f"
done

api_json POST /api/artifacts "{\"type\":\"design\",\"title\":\"Acceptance Design\",\"designSystemId\":\"$DS\"}"
expect_status 201 "create design with design system"
DESIGN=$(jbody '.artifact.id')
assert_eq "$(version_count "$DESIGN")" "1" "design create (with DS install) is one version"
assert_eq "$(db "SELECT design_system_id || ':' || design_system_version FROM artifacts WHERE id='$DESIGN';")" "$DS:1" "design records installed DS id and version"
assert_eq "$(db "SELECT count(*) FROM version_files vf JOIN versions v ON v.id=vf.version_id WHERE v.artifact_id='$DESIGN' AND v.number=1 AND vf.path IN ('project/design-system/tokens.css','project/design-system/manifest.json','project/tokens.css');")" "3" "design v1 contains installed DS files"
check_invariants
acc_pass "artifact creation produces exactly one version including DS generate/install"

# --- every mutation route produces exactly one version of the right kind ---
api_json PUT "/api/artifacts/$DESIGN/file?path=project/notes.txt" '{"content":"hello"}'
expect_status 200 "put file"
assert_eq "$(jbody '.version')" "2" "put file returns new version"
assert_eq "$(db "SELECT kind FROM versions WHERE artifact_id='$DESIGN' AND number=2;")" "file" "put file kind"
assert_eq "$(db "SELECT vf.blob_sha256 FROM version_files vf JOIN versions v ON v.id=vf.version_id WHERE v.artifact_id='$DESIGN' AND v.number=2 AND vf.path='project/notes.txt';")" "$(sha256_string hello)" "notes.txt blob hash"

api_json PUT "/api/artifacts/$DESIGN/file?path=project/notes.txt" '{"content":"hello"}'
expect_status 200 "identical put"
assert_eq "$(version_count "$DESIGN")" "2" "identical content does not create a version"
assert_eq "$(jbody '.version')" "2" "identical put reports current version"

BEFORE=$(cat "$H/artifacts/$DESIGN/project/home.dc.html")
api_json POST "/api/artifacts/$DESIGN/dc/patch" '{"path":"project/home.dc.html","mode":"text","oldText":"<main class=\"canvas\">","newText":"<main class=\"canvas\" data-acceptance=\"s1\">"}'
expect_status 200 "dc text patch"
assert_eq "$(jbody '.version')" "3" "dc patch version"
assert_eq "$(db "SELECT kind FROM versions WHERE artifact_id='$DESIGN' AND number=3;")" "dc_patch" "dc patch kind"
AFTER=$(cat "$H/artifacts/$DESIGN/project/home.dc.html")
EXPECTED=${BEFORE/<main class=\"canvas\">/<main class=\"canvas\" data-acceptance=\"s1\">}
[ "$AFTER" = "$EXPECTED" ] || acc_fail "dc patch changed bytes outside the patched range"

api_json POST /api/artifacts '{"type":"whiteboard","title":"Acceptance Board"}'
expect_status 201 "create whiteboard"
BOARD=$(jbody '.artifact.id')
api_json PUT "/api/artifacts/$BOARD/data?path=db/acc/item.json" '{"value":{"a":1}}'
expect_status 200 "data set"
assert_eq "$(jbody '.version')" "2" "data set version"
api_json PATCH "/api/artifacts/$BOARD/data?path=db/acc/item.json" '{"patch":{"b":2}}'
expect_status 200 "data patch"
assert_eq "$(jq -c . "$H/artifacts/$BOARD/db/acc/item.json")" '{"a":1,"b":2}' "data patch materialized"
api_json POST "/api/artifacts/$BOARD/data/batch" '{"operations":[{"action":"set","path":"db/acc/one.json","value":1},{"action":"set","path":"db/acc/two.json","value":2}]}'
expect_status 200 "data batch"
assert_eq "$(version_count "$BOARD")" "4" "data batch is exactly one version"
api "DELETE" "/api/artifacts/$BOARD/data?path=db/acc/one.json"
expect_status 200 "data delete"
assert_eq "$(version_count "$BOARD")" "5" "data delete version"
[ ! -e "$H/artifacts/$BOARD/db/acc/one.json" ] || acc_fail "deleted data file still in work tree"
assert_eq "$(db "SELECT group_concat(kind) FROM (SELECT kind FROM versions WHERE artifact_id='$BOARD' AND number>1 ORDER BY number);")" "data,data,data,data" "data kinds"

api_json POST /api/artifacts '{"type":"sheets","title":"Acceptance Sheet"}'
expect_status 201 "create sheets"
SHEET=$(jbody '.artifact.id')
api_json POST "/api/artifacts/$SHEET/sheets/import-csv" '{"csv":"a,b\n1,2\n","sheetName":"Imported"}'
expect_status 200 "csv import"
assert_eq "$(db "SELECT kind FROM versions WHERE artifact_id='$SHEET' AND number=2;")" "csv_import" "csv import kind"

TOKENS=$(jq '.themes.light.colors.primary = "#0b57d0"' "$H/artifacts/$DS/project/tokens.json")
api_json PUT "/api/artifacts/$DS/file?path=project/tokens.json" "$(jq -n --arg c "$TOKENS" '{content:$c}')"
expect_status 200 "update DS tokens"
api_json POST "/api/artifacts/$DS/design-system/generate" '{}'
expect_status 200 "DS generate"
assert_eq "$(current_version "$DS")" "3" "DS generate creates a version when output changes"
assert_eq "$(db "SELECT kind FROM versions WHERE artifact_id='$DS' AND number=3;")" "ds_generate" "generate kind"
grep -q '#0b57d0' "$H/artifacts/$DS/project/tokens.css" || acc_fail "generated tokens.css does not contain the new primary color"
api_json POST "/api/artifacts/$DS/design-system/generate" '{}'
expect_status 200 "DS generate (no change)"
assert_eq "$(current_version "$DS")" "3" "regenerating identical output creates no version"

DESIGN_V=$(current_version "$DESIGN")
api_json POST "/api/artifacts/$DESIGN/design-system/install" "{\"designSystemId\":\"$DS\"}"
expect_status 200 "DS install"
assert_eq "$(current_version "$DESIGN")" "$((DESIGN_V + 1))" "DS install is one version"
assert_eq "$(db "SELECT kind FROM versions WHERE artifact_id='$DESIGN' AND number=$((DESIGN_V + 1));")" "ds_install" "install kind"
assert_eq "$(db "SELECT design_system_version FROM artifacts WHERE id='$DESIGN';")" "3" "installed DS version updated"
grep -q '#0b57d0' "$H/artifacts/$DESIGN/project/design-system/tokens.css" || acc_fail "installed tokens.css is stale"

api_json POST "/api/artifacts/$DESIGN/comments" '{"body":"looks good"}'
expect_status 201 "add comment"
assert_eq "$(db "SELECT version_number FROM comments WHERE artifact_id='$DESIGN';")" "$(current_version "$DESIGN")" "comment pinned to current version"
check_invariants
acc_pass "put/dc/data/batch/csv/DS generate/DS install each produce exactly one version"

# --- path safety: rejected and nothing written ---
V=$(version_count "$DESIGN")
for bad in '../escape.txt' 'project/../../escape.txt' '/etc/passwd' 'project\evil.txt' 'C:evil.txt' '.studio/x' 'project//double.txt' 'project/./dot.txt'; do
  api_json PUT "/api/artifacts/$DESIGN/file?path=$(urlenc "$bad")" '{"content":"x"}'
  [ "$HTTP_STATUS" = "400" ] || acc_fail "unsafe path [$bad] accepted with HTTP $HTTP_STATUS"
done
api_json PUT "/api/artifacts/$DESIGN/file?path=project/NOTES.txt" '{"content":"x"}'
expect_status 400 "case-folding collision with project/notes.txt"
assert_eq "$(version_count "$DESIGN")" "$V" "rejected writes create no versions"
[ ! -e "$H/artifacts/escape.txt" ] && [ ! -e "$H/escape.txt" ] || acc_fail "path traversal wrote outside the artifact"
assert_eq "$(cat "$H/artifacts/$DESIGN/project/notes.txt")" "hello" "case collision did not overwrite notes.txt"
NFC_NAME=$(printf 'caf\303\251.txt')
NFD_NAME=$(printf 'cafe\314\201.txt')
api_json PUT "/api/artifacts/$DESIGN/file?path=$(urlenc "project/$NFC_NAME")" '{"content":"nfc"}'
expect_status 200 "NFC file name"
V=$(version_count "$DESIGN")
api_json PUT "/api/artifacts/$DESIGN/file?path=$(urlenc "project/$NFD_NAME")" '{"content":"nfd"}'
expect_status 400 "Unicode normalization collision (NFD vs existing NFC)"
assert_eq "$(jbody .code)" "unsafe_path" "normalization collision code"
assert_eq "$(version_count "$DESIGN")" "$V" "normalization collision creates no version"
assert_eq "$(cat "$H/artifacts/$DESIGN/project/$NFC_NAME")" "nfc" "NFC file untouched"
check_invariants
acc_pass "unsafe paths, case-folding and Unicode-normalization collisions are rejected without writes"

# --- concurrency: 20 parallel writers, no lost updates ---
V=$(version_count "$DESIGN")
PAR_PIDS=()
PAR_AUTH=()
if [ -n "${TOKEN:-}" ]; then PAR_AUTH=(-H "Authorization: Bearer $TOKEN"); fi
for i in $(seq 1 20); do
  curl -sS -o /dev/null -w '%{http_code}\n' -X PUT -H 'Content-Type: application/json' ${PAR_AUTH[@]+"${PAR_AUTH[@]}"} \
    --data-binary "{\"content\":\"parallel $i\"}" "$DAEMON_URL/api/artifacts/$DESIGN/file?path=project/par/$i.txt" >"$ACC_TMP/par-$i.status" &
  PAR_PIDS+=($!)
done
wait "${PAR_PIDS[@]}"
for i in $(seq 1 20); do assert_eq "$(cat "$ACC_TMP/par-$i.status")" "200" "parallel write $i"; done
assert_eq "$(version_count "$DESIGN")" "$((V + 20))" "20 parallel writes produce 20 versions"
assert_eq "$(db "SELECT count(*) FROM version_files vf JOIN versions v ON v.id=vf.version_id WHERE v.artifact_id='$DESIGN' AND v.number=$((V + 20)) AND vf.path LIKE 'project/par/%';")" "20" "HEAD keeps all 20 parallel files"
check_invariants
acc_pass "concurrent writers serialize without lost updates"

# --- restart persistence and materialization repair ---
acc_stop_daemon
rm -f "$H/artifacts/$DESIGN/project/notes.txt"
echo junk >"$H/artifacts/$DESIGN/project/junk.txt"
sqlite3 "$H/studio.db" "UPDATE artifacts SET materialized_version = 0 WHERE id = '$DESIGN';"
acc_start_daemon "$H"
assert_eq "$(cat "$H/artifacts/$DESIGN/project/notes.txt")" "hello" "repair restored a deleted work-tree file"
[ ! -e "$H/artifacts/$DESIGN/project/junk.txt" ] || acc_fail "repair left a stray work-tree file"
check_invariants
acc_pass "daemon restart re-materializes stale work trees from HEAD"

# --- single daemon per home ---
FIRST_PID=$DAEMON_PID
"$ACC_BIN" serve --home "$H" --addr 127.0.0.1:0 >"$ACC_TMP/second.log" 2>&1 &
SECOND=$!
ACC_PIDS+=("$SECOND")
sleep 2
if kill -0 "$SECOND" 2>/dev/null; then acc_fail "second daemon on the same home kept running"; fi
grep -qi 'lock' "$ACC_TMP/second.log" || acc_fail "second daemon did not report the home lock"
jq -e --argjson pid "$FIRST_PID" '.pid == $pid' "$H/daemon.json" >/dev/null || acc_fail "second daemon clobbered daemon.json"
kill -0 "$FIRST_PID" 2>/dev/null || acc_fail "first daemon died when a second one started"
acc_pass "a second daemon on the same home is refused"
acc_stop_daemon

# --- MCP/CLI never open studio.db; no local fallback creation ---
if (cd "$ACC_ROOT" && go list -deps ./internal/mcp) | grep -qx 'github.com/artifact-studio/studio/internal/store'; then
  acc_fail "internal/mcp still depends on internal/store"
fi
OFF="$ACC_TMP/offline-home"
mkdir -p "$OFF"
if "$ACC_BIN" --home "$OFF" --addr 127.0.0.1:1 create page --title offline --json >"$ACC_TMP/offline.out" 2>&1; then
  if [ -e "$OFF/studio.db" ] && [ "$(sqlite3 "$OFF/studio.db" 'SELECT count(*) FROM artifacts;' 2>/dev/null || echo 0)" != "0" ] && ! [ -s "$OFF/daemon.json" ]; then
    acc_fail "CLI created an artifact without a daemon (local fallback still present)"
  fi
fi
for pid in $(pgrep -f "serve --home $OFF" || true); do kill "$pid" 2>/dev/null || true; done
acc_pass "MCP package no longer imports the store; no daemon-less creation"

# --- legacy v1 migration (baseline binary ccdb577) ---
OLD_SRC="$ACC_TMP/old-src"
mkdir -p "$OLD_SRC"
git -C "$ACC_ROOT" archive ccdb577 cmd internal skills go.mod go.sum | tar -x -C "$OLD_SRC"
(cd "$OLD_SRC" && go build -o "$ACC_TMP/studio-v1" ./cmd/studio)
LH="$ACC_TMP/legacy-home"
mkdir -p "$LH"
v1() { "$ACC_TMP/studio-v1" --home "$LH" --addr 127.0.0.1:1 "$@"; }
L_DESIGN=$(v1 create design --title "Legacy Design" --json | jq -er '.artifact.id')
L_DOCS=$(v1 create docs --title "Legacy Docs" --json | jq -er '.artifact.id')
L_PAGE=$(v1 create page --title "Legacy Page" --json | jq -er '.artifact.id')
L_GONE=$(v1 create page --title "Legacy Missing" --json | jq -er '.artifact.id')
head -c 4096 /dev/urandom >"$LH/artifacts/$L_DESIGN/project/extra.bin"
printf 'direct write' >"$LH/artifacts/$L_PAGE/notes.md"
ln -s /etc/hosts "$LH/artifacts/$L_DOCS/doc/linked"
rm -rf "$LH/artifacts/$L_GONE"
v1 comments add "$L_DESIGN" --body "legacy comment" --author user --json >/dev/null
BEFORE_DESIGN=$(tree_manifest "$LH/artifacts/$L_DESIGN")
BEFORE_DOCS=$(tree_manifest "$LH/artifacts/$L_DOCS")
BEFORE_PAGE=$(tree_manifest "$LH/artifacts/$L_PAGE")
# v1 crash leftovers and names that violate §5.3: never imported, quarantined byte-for-byte
printf 'partial page write' >"$LH/artifacts/$L_PAGE/.studio-write-123"
printf 'partial data write' >"$LH/artifacts/$L_DESIGN/project/.studio-tmp-456"
printf 'colon' >"$LH/artifacts/$L_DESIGN/project/odd:name.txt"

acc_start_daemon "$LH"
DB_HOME="$LH"
assert_eq "$(db 'PRAGMA user_version;')" "4" "migrated schema version"
ls "$LH"/backups/studio-v1-*.db >/dev/null 2>&1 || acc_fail "no pre-migration backup"
[ "$(sqlite3 -readonly "$(ls "$LH"/backups/studio-v1-*.db | head -n1)" 'SELECT count(*) FROM artifacts;')" = "4" ] || acc_fail "backup does not contain the legacy rows"
REPORT="$LH/migrations/v2-report.json"
[ -s "$REPORT" ] || acc_fail "missing migration report"
jq -e '.artifacts == 4' "$REPORT" >/dev/null || acc_fail "report artifact count"
jq -e --arg id "$L_GONE" '[.missingRoots[] | tostring | contains($id)] | any' "$REPORT" >/dev/null || acc_fail "report does not list the missing root"
jq -e '[.skippedSymlinks[] | tostring | contains("doc/linked")] | any' "$REPORT" >/dev/null || acc_fail "report does not list the skipped symlink"
for id in "$L_DESIGN" "$L_DOCS" "$L_PAGE" "$L_GONE"; do
  assert_eq "$(db "SELECT count(*) || ':' || min(kind) || ':' || min(actor) FROM versions WHERE artifact_id='$id';")" "1:migrate:system" "legacy $id has one migrate version"
  assert_eq "$(db "SELECT p.slug FROM artifacts a JOIN projects p ON p.id=a.project_id WHERE a.id='$id';")" "default" "legacy $id in default project"
done
assert_eq "$(db "SELECT count(*) FROM version_files vf JOIN versions v ON v.id=vf.version_id WHERE v.artifact_id='$L_GONE';")" "0" "missing root migrates as an empty version"
assert_eq "$(head_manifest "$L_DESIGN")" "$BEFORE_DESIGN" "legacy design files imported byte-for-byte (incl. binary)"
assert_eq "$(head_manifest "$L_PAGE")" "$BEFORE_PAGE" "legacy page includes directly written file"
assert_eq "$(head_manifest "$L_DOCS")" "$(printf '%s\n' "$BEFORE_DOCS" | grep -v '^doc/linked ' || true)" "legacy docs imported without the symlink"
assert_eq "$(tree_manifest "$LH/artifacts/$L_DESIGN")" "$BEFORE_DESIGN" "legacy work tree keeps every valid file, only quarantined files leave it"
assert_eq "$(tree_manifest "$LH/artifacts/$L_PAGE")" "$BEFORE_PAGE" "legacy page work tree without the temp leftover"
Q="$LH/migrations/v2-quarantine"
assert_eq "$(cat "$Q/$L_PAGE/.studio-write-123")" "partial page write" "top-level v1 temp file quarantined"
assert_eq "$(cat "$Q/$L_DESIGN/project/.studio-tmp-456")" "partial data write" "nested v1 temp file quarantined"
assert_eq "$(cat "$Q/$L_DESIGN/project/odd:name.txt")" "colon" "invalid file name quarantined"
for qp in "$L_PAGE .studio-write-123" "$L_DESIGN project/.studio-tmp-456" "$L_DESIGN project/odd:name.txt"; do
  set -- $qp
  jq -e --arg id "$1" --arg p "$2" '[.errors[] | select(.artifactId == $id and .path == $p and (.quarantinedTo | type == "string") and (.reason | length > 0))] | length == 1' "$REPORT" >/dev/null \
    || acc_fail "report.errors lacks quarantined entry for $1:$2"
done
assert_eq "$(db "SELECT version_number || ':' || actor || ':' || body FROM comments WHERE artifact_id='$L_DESIGN';")" "1:user:legacy comment" "legacy comment migrated"
check_invariants
acc_stop_daemon
acc_start_daemon "$LH"
assert_eq "$(db "SELECT count(*) FROM versions;")" "4" "second start does not re-migrate"
acc_stop_daemon
acc_pass "v1 data migrates with backup, report, byte-identical files and comments"

echo "S1 ACCEPTANCE PASSED"
