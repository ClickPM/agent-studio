#!/usr/bin/env bash
# S3 acceptance: projects, publish (create/update) with inline and blob
# content, string edits, read, history, diff, rollback, optimistic locking,
# soft delete/restore, activity. Real binary + disk + SQLite.
source "$(dirname "${BASH_SOURCE[0]}")/lib.sh"

acc_build
H="$ACC_TMP/home"
acc_start_daemon "$H"
DB_HOME="$H"
PORT=${DAEMON_ADDR##*:}
PUBLIC="http://127.0.0.1:$PORT"

api_json POST /api/tokens '{"name":"linux/codex","role":"agent"}'
expect_status 201 "agent token"
AGENT=$(jbody .token)
as_agent() { local m="$1" p="$2" b="$3"; shift 3; NO_AUTH=1 api_json "$m" "$p" "$b" -H "Authorization: Bearer $AGENT" -H 'X-Studio-Agent: codex 7' "$@"; }
upload_as_agent() { local file="$1"; shift; NO_AUTH=1 api POST /api/blobs -H "Authorization: Bearer $AGENT" -H 'Content-Type: application/octet-stream' --data-binary "@$file" "$@"; }

no_root_dir() { if jq '[.. | objects | has("rootDir")] | any' "$HTTP_BODY_FILE" | grep -q true; then acc_fail "$1 still exposes rootDir"; fi; }

# --- projects ---
api GET /api/projects
expect_status 200 "list projects"
jq -e '[.projects[] | select(.slug=="default")] | length == 1' "$HTTP_BODY_FILE" >/dev/null || acc_fail "default project missing"
as_agent POST /api/projects '{"name":"Acme Site","slug":"acme","description":"marketing"}'
expect_status 201 "create project"
ACME=$(jbody .project.id)
as_agent POST /api/projects '{"name":"Dup","slug":"acme"}'
expect_status 409 "duplicate slug"
as_agent POST /api/projects '{"name":"Bad","slug":"Not Valid!"}'
expect_status 400 "invalid slug"
api GET /api/projects/acme
expect_status 200 "get project by slug"
assert_eq "$(jbody .project.id)" "$ACME" "slug resolves to id"
api_json PATCH "/api/projects/$ACME" '{"name":"Acme Website"}'
expect_status 200 "patch project"
assert_eq "$(jbody .project.name)" "Acme Website" "renamed project"
acc_pass "projects: list/create/get/patch, slug validation and uniqueness"

# --- create = scaffold ∪ files, PublishResult shape ---
as_agent POST /api/artifacts '{"project":"acme","type":"page","title":"Landing","files":[{"path":"index.html","content":"<!doctype html><title>L</title><h1>v1</h1>"}],"message":"first"}'
expect_status 201 "create with files"
ID=$(jbody .artifact.id)
no_root_dir "create response"
assert_eq "$(jbody .artifact.projectId)" "$ACME" "artifact in project"
assert_eq "$(jbody .version.number)" "1" "PublishResult.version.number"
assert_eq "$(jbody .version.kind)" "create" "PublishResult.version.kind"
assert_eq "$(jbody .version.message)" "first" "PublishResult.version.message"
assert_eq "$(jbody .version.tokenName)" "linux/codex" "PublishResult.version.tokenName"
assert_eq "$(jbody .version.agentLabel)" "codex 7" "PublishResult.version.agentLabel"
assert_eq "$(jbody .unchanged)" "false" "PublishResult.unchanged"
assert_eq "$(jbody .viewUrl)" "$PUBLIC/a/$ID" "PublishResult.viewUrl"
jq -e '.diagnostics.passed | type == "boolean"' "$HTTP_BODY_FILE" >/dev/null || acc_fail "PublishResult.diagnostics missing"
jq -e '.presented.mode | type == "string"' "$HTTP_BODY_FILE" >/dev/null || acc_fail "PublishResult.presented missing"
assert_eq "$(cat "$H/artifacts/$ID/index.html")" "<!doctype html><title>L</title><h1>v1</h1>" "inline content materialized"
[ -f "$H/artifacts/$ID/.artifact.json" ] || acc_fail "scaffold files not kept on create"
as_agent POST /api/artifacts '{"project":"acme","type":"page","title":"Bare","replaceAll":true,"files":[{"path":"index.html","content":"bare"}],"check":false}'
expect_status 201 "create replaceAll"
BARE=$(jbody .artifact.id)
assert_eq "$(head_manifest "$BARE" | cut -d' ' -f1)" "index.html" "replaceAll create keeps only given files"
if jq -e 'has("diagnostics")' "$HTTP_BODY_FILE" | grep -q true; then acc_fail "check:false still returned diagnostics"; fi
acc_pass "create overlays files on the scaffold and returns a full PublishResult"

# --- publish updates, optimistic locking, base64, delete, unchanged ---
as_agent POST "/api/artifacts/$ID/versions" '{"files":[{"path":"index.html","content":"x"}]}'
expect_status 428 "publish without baseVersion"
assert_eq "$(jbody .code)" "base_version_required" "428 code"
PNG_B64=$(printf '\x89PNG\r\n\x1a\nbinary\x00payload' | base64)
as_agent POST "/api/artifacts/$ID/versions" "{\"baseVersion\":1,\"message\":\"logo\",\"files\":[{\"path\":\"index.html\",\"content\":\"<h1>v2</h1><img src=img/logo.png>\"},{\"path\":\"img/logo.png\",\"content\":\"$PNG_B64\",\"encoding\":\"base64\"}]}"
expect_status 201 "publish v2"
assert_eq "$(jbody .version.number)" "2" "v2 number"
assert_eq "$(jbody .version.kind)" "publish" "v2 kind"
assert_eq "$(jq -c '.version.changes' "$HTTP_BODY_FILE")" '{"added":["img/logo.png"],"modified":["index.html"],"deleted":[]}' "v2 changes"
assert_eq "$(base64 <"$H/artifacts/$ID/img/logo.png")" "$PNG_B64" "base64 content decoded byte-for-byte"
V_BEFORE=$(version_count "$ID")
as_agent POST "/api/artifacts/$ID/versions" '{"baseVersion":1,"files":[{"path":"index.html","content":"stale"}]}'
expect_status 409 "stale baseVersion"
assert_eq "$(jbody .code)" "version_conflict" "409 code"
assert_eq "$(jbody .details.currentVersion)" "2" "409 reports current version"
assert_eq "$(version_count "$ID")" "$V_BEFORE" "conflict wrote nothing"
assert_eq "$(cat "$H/artifacts/$ID/index.html")" "<h1>v2</h1><img src=img/logo.png>" "conflict left HEAD intact"
as_agent POST "/api/artifacts/$ID/versions" '{"files":[{"path":"index.html","content":"<h1>v2</h1><img src=img/logo.png>"}]}' -H 'If-Match: "v2"'
expect_status 200 "unchanged publish via If-Match"
assert_eq "$(jbody .unchanged)" "true" "unchanged flag"
assert_eq "$(version_count "$ID")" "$V_BEFORE" "unchanged publish creates no version"
as_agent POST "/api/artifacts/$ID/versions" '{"baseVersion":2,"delete":["nope.txt"]}'
expect_status 422 "delete missing path"
assert_eq "$(jbody .code)" "path_not_found" "422 code"
as_agent POST "/api/artifacts/$ID/versions" '{"baseVersion":2,"files":[{"path":"extra.txt","content":"e"}],"message":"extra"}'
expect_status 201 "publish v3"
as_agent POST "/api/artifacts/$ID/versions" '{"baseVersion":3,"delete":["extra.txt"]}'
expect_status 201 "publish v4 delete"
assert_eq "$(jq -c '.version.changes.deleted' "$HTTP_BODY_FILE")" '["extra.txt"]' "v4 deleted list"
[ ! -e "$H/artifacts/$ID/extra.txt" ] || acc_fail "deleted file still materialized"
acc_pass "publish requires baseVersion, detects conflicts and no-ops, handles base64 and deletes"

# --- 10 racing publishers on the same base: exactly one wins ---
HEADV=$(current_version "$ID")
RACE_PIDS=()
for i in $(seq 1 10); do
  curl -sS -o /dev/null -w '%{http_code}\n' -X POST -H "Authorization: Bearer $AGENT" -H 'Content-Type: application/json' \
    --data-binary "{\"baseVersion\":$HEADV,\"files\":[{\"path\":\"race.txt\",\"content\":\"racer $i\"}]}" \
    "$DAEMON_URL/api/artifacts/$ID/versions" >"$ACC_TMP/race-$i" &
  RACE_PIDS+=($!)
done
wait "${RACE_PIDS[@]}"
assert_eq "$(cat "$ACC_TMP"/race-* | grep -c '^201$')" "1" "exactly one racing publish wins"
assert_eq "$(cat "$ACC_TMP"/race-* | grep -c '^409$')" "9" "the other racers get 409"
assert_eq "$(current_version "$ID")" "$((HEADV + 1))" "one new version from the race"
acc_pass "optimistic locking under concurrency"

# --- blobs ---
head -c 1048576 /dev/urandom >"$ACC_TMP/big.bin"
BIG_SHA=$(sha256_file "$ACC_TMP/big.bin")
upload_as_agent "$ACC_TMP/big.bin" -H "X-Content-SHA256: $BIG_SHA"
expect_status 201 "upload blob"
assert_eq "$(jbody .sha256)" "$BIG_SHA" "blob sha"
assert_eq "$(jbody .size)" "1048576" "blob size"
NO_AUTH=1 api HEAD "/api/blobs/$BIG_SHA" -H "Authorization: Bearer $AGENT"
expect_status 200 "HEAD existing blob"
NO_AUTH=1 api HEAD "/api/blobs/$(sha256_string nothing-here)" -H "Authorization: Bearer $AGENT"
expect_status 404 "HEAD missing blob"
upload_as_agent "$ACC_TMP/big.bin" -H "X-Content-SHA256: $(sha256_string wrong)"
expect_status 400 "blob digest mismatch"
HEADV=$(current_version "$ID")
as_agent POST "/api/artifacts/$ID/versions" "{\"baseVersion\":$HEADV,\"files\":[{\"path\":\"assets/big.bin\",\"blob\":\"$BIG_SHA\"}]}"
expect_status 201 "publish by blob reference"
assert_eq "$(sha256_file "$H/artifacts/$ID/assets/big.bin")" "$BIG_SHA" "blob materialized"
HEADV=$(current_version "$ID")
as_agent POST "/api/artifacts/$ID/versions" "{\"baseVersion\":$HEADV,\"files\":[{\"path\":\"assets/ghost.bin\",\"blob\":\"$(sha256_string ghost)\"}]}"
expect_status 422 "unknown blob"
assert_eq "$(jbody .code)" "blob_missing" "blob_missing code"
as_agent POST "/api/artifacts/$ID/versions" "{\"baseVersion\":$HEADV,\"files\":[{\"path\":\"a.txt\",\"content\":\"x\",\"blob\":\"$BIG_SHA\"}]}"
expect_status 400 "content and blob together"
acc_pass "blob upload with digest verification, dedupe lookup, publish by reference"

# --- edits ---
api_json POST /api/artifacts '{"project":"acme","type":"design","title":"Edit Me"}'
DES=$(jbody .artifact.id)
ORIG=$(cat "$H/artifacts/$DES/project/home.dc.html")
as_agent POST "/api/artifacts/$DES/edits" '{"path":"project/home.dc.html","edits":[{"oldString":"<main class=\"canvas\">","newString":"<main class=\"canvas\" data-edit=\"1\">"}],"message":"tweak"}'
expect_status 201 "edit"
assert_eq "$(jbody .version.kind)" "edit" "edit kind"
assert_eq "$(cat "$H/artifacts/$DES/project/home.dc.html")" "${ORIG/<main class=\"canvas\">/<main class=\"canvas\" data-edit=\"1\">}" "edit is byte-preserving"
V=$(version_count "$DES")
as_agent POST "/api/artifacts/$DES/edits" '{"path":"project/home.dc.html","edits":[{"oldString":"no such text","newString":"x"}]}'
expect_status 422 "edit no match"
assert_eq "$(jbody .code)" "edit_no_match" "edit_no_match code"
assert_eq "$(jbody .details.editIndex)" "0" "edit_no_match index"
assert_eq "$(jbody .details.occurrences)" "0" "edit_no_match occurrences"
as_agent POST "/api/artifacts/$DES/edits" '{"path":"project/home.dc.html","edits":[{"oldString":"<","newString":"<"}]}'
expect_status 422 "ambiguous edit"
[ "$(jbody .details.occurrences)" -gt 1 ] || acc_fail "ambiguous edit must report occurrences > 1"
as_agent POST "/api/artifacts/$DES/edits" '{"path":"project/home.dc.html","edits":[{"oldString":"data-edit=\"1\"","newString":"data-edit=\"2\""},{"oldString":"missing","newString":"x"}]}'
expect_status 422 "partially failing edit batch"
assert_eq "$(jbody .details.editIndex)" "1" "failing edit index"
grep -q 'data-edit="1"' "$H/artifacts/$DES/project/home.dc.html" || acc_fail "failed edit batch was partially applied"
assert_eq "$(version_count "$DES")" "$V" "failed edits create no version"
as_agent POST "/api/artifacts/$DES/edits" '{"baseVersion":1,"path":"project/home.dc.html","edits":[{"oldString":"data-edit=\"1\"","newString":"data-edit=\"3\""}]}'
expect_status 409 "edit with stale baseVersion"
as_agent POST "/api/artifacts/$ID/edits" '{"path":"img/logo.png","edits":[{"oldString":"PNG","newString":"GIF"}]}'
[ "$HTTP_STATUS" = "400" ] || [ "$HTTP_STATUS" = "422" ] || acc_fail "edit on binary file returned $HTTP_STATUS"
as_agent POST "/api/artifacts/$DES/edits" '{"path":"project/home.dc.html","edits":[{"oldString":"<section","newString":"<section","replaceAll":true}]}'
[ "$HTTP_STATUS" = "200" ] || [ "$HTTP_STATUS" = "201" ] || acc_fail "replaceAll no-op edit returned $HTTP_STATUS"
acc_pass "edits: exact-once, replaceAll, all-or-nothing, conflict, binary refusal, byte preservation"

# --- read surface ---
api GET "/api/artifacts/$ID"
expect_status 200 "get artifact"
no_root_dir "get artifact"
grep -qi "^ETag: \"v$(current_version "$ID")\"" "$HTTP_HEADERS_FILE" || acc_fail "artifact ETag"
jq -e '.files | map(select(.path=="img/logo.png" and (.sha256|length)==64 and .size>0 and (.contentType|startswith("image/png")))) | length == 1' "$HTTP_BODY_FILE" >/dev/null || acc_fail "FileMeta for logo.png"
jq -e '.version.number and .version.tokenName and .typeSpec.id == "page"' "$HTTP_BODY_FILE" >/dev/null || acc_fail "artifact detail shape"
api GET "/api/artifacts/$ID/file?path=index.html&version=1"
expect_status 200 "read v1 file"
assert_eq "$(jbody .content)" "<!doctype html><title>L</title><h1>v1</h1>" "historical content"
assert_eq "$(jbody .encoding)" "utf8" "utf8 encoding"
assert_eq "$(jbody .version)" "1" "read version"
api GET "/api/artifacts/$ID/file?path=img/logo.png"
assert_eq "$(jbody .encoding)" "base64" "binary encoding"
assert_eq "$(jbody .content)" "$PNG_B64" "binary content"
api GET "/api/artifacts/$ID/raw/img/logo.png?version=2"
expect_status 200 "raw download"
assert_eq "$(base64 <"$HTTP_BODY_FILE")" "$PNG_B64" "raw bytes"
grep -qi '^Content-Disposition: attachment' "$HTTP_HEADERS_FILE" || acc_fail "raw is not an attachment"
grep -qi '^Content-Security-Policy: sandbox' "$HTTP_HEADERS_FILE" || acc_fail "raw lacks CSP sandbox"
api GET "/api/artifacts/$ID/files?version=1"
assert_eq "$(jq -r '[.files[].path] | join(",")' "$HTTP_BODY_FILE")" ".artifact.json,index.html" "v1 file list"
api GET "/api/artifacts/$ID/versions/2"
expect_status 200 "version detail"
jq -e '.version.number == 2 and (.files | length) >= 3' "$HTTP_BODY_FILE" >/dev/null || acc_fail "version detail shape"
api GET "/api/artifacts/$ID/content-url?version=1"
NO_AUTH=1 api GET "$(jbody .baseUrl)index.html"
assert_eq "$(body)" "<!doctype html><title>L</title><h1>v1</h1>" "content URL for an old version"
acc_pass "read: detail+ETag, historical/binary file reads, raw attachment, version detail, old-version content URL"

# --- history and diff ---
TOTAL=$(current_version "$ID")
api GET "/api/artifacts/$ID/versions?limit=2"
expect_status 200 "history page 1"
assert_eq "$(jq -r '[.versions[].number] | join(",")' "$HTTP_BODY_FILE")" "$TOTAL,$((TOTAL - 1))" "newest first"
NEXT=$(jbody .nextBefore)
jq -e '.versions[0] | has("number") and has("kind") and has("message") and has("actor") and has("tokenName") and has("agentLabel") and has("createdAt") and has("fileCount") and has("totalBytes") and has("changes")' "$HTTP_BODY_FILE" >/dev/null || acc_fail "VersionMeta fields"
api GET "/api/artifacts/$ID/versions?limit=100&before=$NEXT"
assert_eq "$(jq -r '.versions | length' "$HTTP_BODY_FILE")" "$((TOTAL - 2))" "history page 2"
api GET "/api/artifacts/$ID/diff?from=1&to=3"
expect_status 200 "diff"
assert_eq "$(jq -c '[.added[].path]' "$HTTP_BODY_FILE")" '["extra.txt","img/logo.png"]' "diff added"
assert_eq "$(jq -c '[.modified[].path]' "$HTTP_BODY_FILE")" '["index.html"]' "diff modified"
assert_eq "$(jq -c '[.deleted[].path]' "$HTTP_BODY_FILE")" '[]' "diff deleted"
jq -e '.modified[0].from.sha256 != .modified[0].to.sha256' "$HTTP_BODY_FILE" >/dev/null || acc_fail "diff modified hashes"
acc_pass "history pagination and file-level diff"

# --- rollback ---
HEADV=$(current_version "$ID")
as_agent POST "/api/artifacts/$ID/rollback" "{\"toVersion\":1,\"baseVersion\":$((HEADV - 1))}"
expect_status 409 "rollback with stale baseVersion"
as_agent POST "/api/artifacts/$ID/rollback" '{"toVersion":999}'
expect_status 404 "rollback to missing version"
as_agent POST "/api/artifacts/$ID/rollback" '{"toVersion":1,"message":"back to v1"}'
expect_status 201 "rollback"
assert_eq "$(jbody .version.kind)" "rollback" "rollback kind"
assert_eq "$(jbody .version.restoredFrom)" "1" "restoredFrom"
assert_eq "$(jbody .version.number)" "$((HEADV + 1))" "rollback appends a version"
V1=$(db "SELECT group_concat(path || ' ' || blob_sha256, char(10)) FROM (SELECT vf.path, vf.blob_sha256 FROM version_files vf JOIN versions v ON v.id=vf.version_id WHERE v.artifact_id='$ID' AND v.number=1 ORDER BY vf.path);")
assert_eq "$(head_manifest "$ID")" "$V1" "rollback manifest equals v1"
assert_eq "$(tree_manifest "$H/artifacts/$ID")" "$V1" "rollback work tree equals v1"
assert_eq "$(version_count "$ID")" "$((HEADV + 1))" "history kept"
as_agent POST "/api/artifacts/$ID/rollback" '{"toVersion":1}'
expect_status 200 "rollback to identical content"
assert_eq "$(jbody .unchanged)" "true" "rollback unchanged"
acc_pass "rollback creates a new version restoring the old manifest; history preserved"

# --- metadata, soft delete, restore, listing ---
api_json PATCH "/api/artifacts/$BARE" '{"title":"Renamed","project":"default"}'
expect_status 200 "patch artifact"
assert_eq "$(version_count "$BARE")" "1" "metadata patch creates no version"
assert_eq "$(db "SELECT p.slug FROM artifacts a JOIN projects p ON p.id=a.project_id WHERE a.id='$BARE';")" "default" "moved project"
api GET "/api/artifacts?project=acme"
assert_eq "$(jq -r '[.artifacts[].id] | sort | join(",")' "$HTTP_BODY_FILE")" "$(printf '%s\n' "$ID" "$DES" | sort | paste -sd, -)" "project filter"
no_root_dir "list"
api GET "/api/artifacts?project=acme&type=design"
assert_eq "$(jq -r '[.artifacts[].id] | join(",")' "$HTTP_BODY_FILE")" "$DES" "type filter"
api GET "/api/artifacts?q=Landing"
assert_eq "$(jq -r '[.artifacts[].id] | join(",")' "$HTTP_BODY_FILE")" "$ID" "query filter"
api GET "/api/artifacts?limit=1"
C=$(jbody .nextCursor)
api GET "/api/artifacts?limit=1&cursor=$(urlenc "$C")"
expect_status 200 "cursor page"
[ "$(jq -r '.artifacts[0].id' "$HTTP_BODY_FILE")" != "" ] || acc_fail "cursor page empty"
api GET "/api/artifacts/$ID/content-url"
LIVE_URL="$(jbody .baseUrl)index.html"
NO_AUTH=1 api DELETE "/api/artifacts/$ID" -H "Authorization: Bearer $AGENT"
expect_status 200 "soft delete"
api GET "/api/artifacts/$ID"
expect_status 404 "deleted artifact hidden"
NO_AUTH=1 api GET "$LIVE_URL"
expect_status 404 "deleted artifact content no longer served"
api GET "/api/artifacts?project=acme"
if jq -e --arg id "$ID" '[.artifacts[].id] | index($id)' "$HTTP_BODY_FILE" | grep -qv null; then acc_fail "deleted artifact listed"; fi
api GET "/api/artifacts?project=acme&includeDeleted=true"
jq -e --arg id "$ID" '[.artifacts[] | select(.id==$id and .deletedAt != null)] | length == 1' "$HTTP_BODY_FILE" >/dev/null || acc_fail "includeDeleted listing"
[ -n "$(db "SELECT deleted_at FROM artifacts WHERE id='$ID';")" ] || acc_fail "deleted_at not set"
api_json POST "/api/artifacts/$ID/restore" '{}'
expect_status 200 "restore"
api GET "/api/artifacts/$ID"
expect_status 200 "restored artifact visible"
assert_eq "$(version_count "$ID")" "$((HEADV + 1))" "restore keeps versions"
acc_pass "metadata patch, filters, cursor paging, soft delete hides content, restore"

# --- comments are attributed to the principal ---
as_agent POST "/api/artifacts/$ID/comments" '{"body":"agent note","author":"user"}'
expect_status 201 "agent comment"
assert_eq "$(db "SELECT actor || '|' || token_name FROM comments WHERE body='agent note';")" "agent|linux/codex" "comment attribution ignores forged author"

# --- activity ---
api GET "/api/activity?limit=5"
expect_status 200 "activity"
jq -e '(.activity | length) > 0 and (.activity[0] | has("action") and has("tokenName"))' "$HTTP_BODY_FILE" >/dev/null || acc_fail "activity shape"

# --- blob size limit ---
acc_stop_daemon
acc_start_daemon "$ACC_TMP/limited" --max-blob-bytes 1024
head -c 2048 /dev/urandom >"$ACC_TMP/two-k.bin"
api POST /api/blobs --data-binary "@$ACC_TMP/two-k.bin" -H 'Content-Type: application/octet-stream'
expect_status 413 "blob over --max-blob-bytes"
assert_eq "$(jbody .code)" "too_large" "413 code"
[ -z "$(find "$ACC_TMP/limited/blobs" -type f 2>/dev/null | grep -v '/tmp/' || true)" ] || acc_fail "oversized blob persisted"
acc_stop_daemon
DB_HOME="$H"
acc_start_daemon "$H"
check_invariants
acc_pass "blob size limit; invariants hold after restart"

echo "S3 ACCEPTANCE PASSED"
