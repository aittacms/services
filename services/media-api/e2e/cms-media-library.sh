#!/usr/bin/env bash

set -uo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
SERVICE_DIR="$(cd "$SCRIPT_DIR/.." && pwd)"

if [[ -f "$SERVICE_DIR/.env" && -z "${MEDIA_API_E2E_API_TOKEN:-}" ]]; then
  set -a
  # shellcheck disable=SC1091
  source "$SERVICE_DIR/.env"
  set +a
fi

BASE_URL="${MEDIA_API_E2E_BASE_URL:-http://127.0.0.1:${COMPOSE_HTTP_PORT:-8080}}"
MEDIA_KEY="${MEDIA_API_E2E_API_TOKEN:-${MEDIA_ACCESS_APIKEY:-}}"

if [[ -z "$MEDIA_KEY" ]]; then
  echo "ERROR: set MEDIA_API_E2E_API_TOKEN or MEDIA_ACCESS_APIKEY" >&2
  exit 2
fi

if [[ "${MEDIA_API_E2E_ALLOW_REMOTE:-0}" != "1" ]]; then
  case "$BASE_URL" in
    http://127.0.0.1:*|http://localhost:*|http://\[::1\]:*) ;;
    *)
      echo "ERROR: refusing non-local E2E target $BASE_URL; set MEDIA_API_E2E_ALLOW_REMOTE=1" >&2
      exit 2
      ;;
  esac
fi

for command in curl jq shasum base64 dd; do
  if ! command -v "$command" >/dev/null 2>&1; then
    echo "ERROR: required command not found: $command" >&2
    exit 2
  fi
done

TMP_DIR="$(mktemp -d)"
RUN_ID="cms-e2e-$(date +%s)-$$"
PNG_FILE="$TMP_DIR/tiny.png"
BIG_FILE="$TMP_DIR/big.bin"
HTML_FILE="$TMP_DIR/evil.html"
FAILURES=()

printf '%s' 'iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAIAAACQd1PeAAAADElEQVR4nGP4z8AAAAMBAQDJ/pLvAAAAAElFTkSuQmCC' | base64 --decode >"$PNG_FILE"
PNG_SIZE="$(wc -c <"$PNG_FILE" | tr -d ' ')"
PNG_SHA256="$(shasum -a 256 "$PNG_FILE" | awk '{print $1}')"

# 150KB PDF payload for multipart E2E (passes default allowlist)
printf '%%PDF-1.4\n' >"$BIG_FILE"
dd if=/dev/zero bs=1024 count=150 2>/dev/null | tr '\0' ' ' >>"$BIG_FILE"
BIG_SIZE="$(wc -c <"$BIG_FILE" | tr -d ' ')"
BIG_SHA256="$(shasum -a 256 "$BIG_FILE" | awk '{print $1}')"

printf '<html><body><script>alert(1)</script></body></html>' >"$HTML_FILE"
HTML_SIZE="$(wc -c <"$HTML_FILE" | tr -d ' ')"

cleanup() {
  rm -rf "$TMP_DIR"
}
trap cleanup EXIT

req_status() {
  local body_file="$1"
  shift
  curl -sS -o "$body_file" -w '%{http_code}' "$@"
}

resolve_url() {
  local u="$1"
  if [[ "$u" == http://* || "$u" == https://* ]]; then
    printf '%s' "$u"
  else
    printf '%s%s' "$BASE_URL" "$u"
  fi
}

assert_status() {
  local label="$1" expected="$2" actual="$3" body_file="$4"
  if [[ "$actual" == "$expected" ]]; then
    return 0
  fi
  echo "FAIL [$label]: expected HTTP $expected, got $actual" >&2
  cat "$body_file" >&2
  echo >&2
  FAILURES+=("$label (http=$actual)")
  return 1
}

assert_jq() {
  local label="$1" body_file="$2" expr="$3"
  if jq -e "$expr" "$body_file" >/dev/null; then
    return 0
  fi
  echo "FAIL [$label]: jq assertion failed: $expr" >&2
  cat "$body_file" >&2
  echo >&2
  FAILURES+=("$label (jq)")
  return 1
}

echo "==> 1. Health, Ready, Capabilities, OpenAPI"
B="$TMP_DIR/resp.json"
S=$(req_status "$B" "$BASE_URL/v1/media/healthz")
assert_status "healthz" 200 "$S" "$B" && assert_jq "healthz_ok" "$B" '.data.status == "ok"'

S=$(req_status "$B" "$BASE_URL/v1/media/readyz")
assert_status "readyz_unauth" 401 "$S" "$B"

S=$(req_status "$B" -H "X-Media-Key: $MEDIA_KEY" "$BASE_URL/v1/media/readyz")
assert_status "readyz_auth" 200 "$S" "$B" && assert_jq "readyz_ready" "$B" '.data.status == "ready"'

S=$(req_status "$B" -H "X-Media-Key: $MEDIA_KEY" "$BASE_URL/v1/media/capabilities")
assert_status "capabilities" 200 "$S" "$B" && assert_jq "cap_provider" "$B" '.data.provider == "local"'

S=$(req_status "$B" "$BASE_URL/v1/media/openapi.json")
assert_status "openapi" 200 "$S" "$B" && assert_jq "openapi_paths" "$B" '.paths["/v1/media/uploads/{uploadId}/complete"] != null'

echo "==> 2. Folder CRUD, Tree & Cycle Detection"
S=$(req_status "$B" -X POST "$BASE_URL/v1/media/folders" -H "X-Media-Key: $MEDIA_KEY" -H "Content-Type: application/json" -d "{\"name\":\"$RUN_ID-root\"}")
assert_status "create_root_folder" 201 "$S" "$B"
ROOT_FOLDER_ID="$(jq -r '.data.id' "$B")"

S=$(req_status "$B" -X POST "$BASE_URL/v1/media/folders" -H "X-Media-Key: $MEDIA_KEY" -H "Content-Type: application/json" -d "{\"name\":\"$RUN_ID-sub\",\"parentId\":\"$ROOT_FOLDER_ID\"}")
assert_status "create_sub_folder" 201 "$S" "$B"
SUB_FOLDER_ID="$(jq -r '.data.id' "$B")"

S=$(req_status "$B" -H "X-Media-Key: $MEDIA_KEY" "$BASE_URL/v1/media/folders/tree")
assert_status "folder_tree" 200 "$S" "$B" && assert_jq "folder_tree_has_sub" "$B" ".. | objects | select(.id? == \"$SUB_FOLDER_ID\")"

S=$(req_status "$B" -X PATCH "$BASE_URL/v1/media/folders/$ROOT_FOLDER_ID" -H "X-Media-Key: $MEDIA_KEY" -H "Content-Type: application/json" -d "{\"parentId\":\"$SUB_FOLDER_ID\"}")
assert_status "folder_cycle" 409 "$S" "$B" && assert_jq "folder_cycle_code" "$B" '.code == "FOLDER_CYCLE"'

echo "==> 3. Single Presigned PUT -> Complete (200 OK) -> Range Read -> Format READY -> SHA256 Dedup"
S=$(req_status "$B" -X POST "$BASE_URL/v1/media/uploads" -H "X-Media-Key: $MEDIA_KEY" -H "Content-Type: application/json" \
  -d "{\"folderId\":\"$SUB_FOLDER_ID\",\"tags\":[\"e2e\"],\"customFields\":{\"campaign\":\"$RUN_ID\"},\"items\":[{\"clientId\":\"single\",\"fileName\":\"tiny.png\",\"mimeType\":\"image/png\",\"sizeBytes\":$PNG_SIZE,\"checksumSha256\":\"$PNG_SHA256\"}]}")
assert_status "create_single_upload" 201 "$S" "$B"
SINGLE_UPLOAD_ID="$(jq -r '.data.uploadId' "$B")"
SINGLE_PUT_URL="$(resolve_url "$(jq -r '.data.items[0].upload.url' "$B")")"

S=$(req_status "$TMP_DIR/put.out" -X PUT "$SINGLE_PUT_URL" -H "Content-Type: image/png" --data-binary @"$PNG_FILE")
assert_status "single_presigned_put" 200 "$S" "$TMP_DIR/put.out"

S=$(req_status "$B" -X POST "$BASE_URL/v1/media/uploads/$SINGLE_UPLOAD_ID/complete" -H "X-Media-Key: $MEDIA_KEY" -H "Content-Type: application/json" -d '{}')
assert_status "complete_single" 200 "$S" "$B" && assert_jq "complete_single_status" "$B" '.data.status == "COMPLETED" and .data.items[0].asset.checksumSha256 == "'"$PNG_SHA256"'"'
ASSET1_ID="$(jq -r '.data.items[0].assetId' "$B")"
ASSET1_URL="$(resolve_url "$(jq -r '.data.items[0].asset.url' "$B")")"

S=$(req_status "$TMP_DIR/dl.bin" -H "Range: bytes=0-7" "$ASSET1_URL")
assert_status "public_range_get" 206 "$S" "$TMP_DIR/dl.bin"

# Wait up to 5s for FormatWorker thumbnail READY
THUMB_READY=0
for _ in $(seq 1 20); do
  S=$(req_status "$B" -H "X-Media-Key: $MEDIA_KEY" "$BASE_URL/v1/media/assets/$ASSET1_ID")
  if [[ "$S" == "200" ]] && jq -e '.data.formats.thumbnail.status == "READY" and (.data.formats.thumbnail.url | length > 0)' "$B" >/dev/null; then
    THUMB_READY=1
    THUMB_URL="$(resolve_url "$(jq -r '.data.formats.thumbnail.url' "$B")")"
    S=$(req_status "$TMP_DIR/thumb.png" "$THUMB_URL")
    assert_status "get_thumbnail" 200 "$S" "$TMP_DIR/thumb.png"
    break
  fi
  sleep 0.25
done
if [[ "$THUMB_READY" != "1" ]]; then
  echo "FAIL [format_worker_ready]: thumbnail did not reach READY" >&2
  jq -c '.data.formats' "$B" >&2 || true
  FAILURES+=("format_worker_ready")
fi

# Dedup by checksumSha256 & customFilter
S=$(req_status "$B" -H "X-Media-Key: $MEDIA_KEY" "$BASE_URL/v1/media/assets?checksumSha256=$PNG_SHA256")
assert_status "sha256_lookup" 200 "$S" "$B" && assert_jq "sha256_hit" "$B" ".data.items | map(.id) | index(\"$ASSET1_ID\") != null"

echo "==> 4. Multi-Item Order PARTIAL (200 OK) + Abort Preserves Completed Asset"
S=$(req_status "$B" -X POST "$BASE_URL/v1/media/uploads" -H "X-Media-Key: $MEDIA_KEY" -H "Content-Type: application/json" \
  -d "{\"folderId\":\"$SUB_FOLDER_ID\",\"items\":[{\"clientId\":\"p1\",\"fileName\":\"p1.png\",\"mimeType\":\"image/png\",\"sizeBytes\":$PNG_SIZE},{\"clientId\":\"p2\",\"fileName\":\"p2.png\",\"mimeType\":\"image/png\",\"sizeBytes\":$PNG_SIZE}]}")
assert_status "create_partial_order" 201 "$S" "$B"
PARTIAL_UPLOAD_ID="$(jq -r '.data.uploadId' "$B")"
P1_URL="$(resolve_url "$(jq -r '.data.items[0].upload.url' "$B")")"

S=$(req_status "$TMP_DIR/p1.out" -X PUT "$P1_URL" -H "Content-Type: image/png" --data-binary @"$PNG_FILE")
assert_status "put_p1" 200 "$S" "$TMP_DIR/p1.out"

S=$(req_status "$B" -X POST "$BASE_URL/v1/media/uploads/$PARTIAL_UPLOAD_ID/complete" -H "X-Media-Key: $MEDIA_KEY" -H "Content-Type: application/json" -d '{}')
assert_status "complete_partial" 200 "$S" "$B" && assert_jq "partial_state" "$B" '.data.status == "PARTIAL" and .data.summary.completed == 1 and .data.summary.pending == 1 and .data.items[1].error.code == "UPLOAD_OBJECT_NOT_READY"'
PARTIAL_ASSET_ID="$(jq -r '.data.items[0].assetId' "$B")"

S=$(req_status "$B" -X DELETE "$BASE_URL/v1/media/uploads/$PARTIAL_UPLOAD_ID" -H "X-Media-Key: $MEDIA_KEY")
assert_status "abort_partial_order" 200 "$S" "$B" && assert_jq "abort_preserves_completed" "$B" '.data.status == "PARTIAL" and .data.items[0].status == "COMPLETED" and .data.items[1].status == "ABORTED"'

S=$(req_status "$B" -H "X-Media-Key: $MEDIA_KEY" "$BASE_URL/v1/media/assets/$PARTIAL_ASSET_ID")
assert_status "completed_asset_survives_abort" 200 "$S" "$B"

echo "==> 5. Multipart Upload + /:uploadId/parts (itemId) + Auto-ListParts Merge"
S=$(req_status "$B" -X POST "$BASE_URL/v1/media/uploads" -H "X-Media-Key: $MEDIA_KEY" -H "Content-Type: application/json" \
  -d "{\"items\":[{\"clientId\":\"big\",\"fileName\":\"big.pdf\",\"mimeType\":\"application/pdf\",\"sizeBytes\":$BIG_SIZE,\"checksumSha256\":\"$BIG_SHA256\",\"visibility\":\"private\"}]}")
assert_status "create_multipart_order" 201 "$S" "$B"
MP_UPLOAD_ID="$(jq -r '.data.uploadId' "$B")"
MP_ITEM_ID="$(jq -r '.data.items[0].itemId' "$B")"
PART_COUNT="$(jq -r '.data.items[0].upload.partCount' "$B")"

# Test re-signing part 2 with itemId
S=$(req_status "$TMP_DIR/resign.json" -X POST "$BASE_URL/v1/media/uploads/$MP_UPLOAD_ID/parts" -H "X-Media-Key: $MEDIA_KEY" -H "Content-Type: application/json" \
  -d "{\"itemId\":\"$MP_ITEM_ID\",\"partNumbers\":[2]}")
assert_status "resign_part_2" 200 "$S" "$TMP_DIR/resign.json"
RESIGNED_P2_URL="$(resolve_url "$(jq -r '.data.parts[0].url' "$TMP_DIR/resign.json")")"

for idx in $(seq 0 $((PART_COUNT - 1))); do
  PNUM=$(jq -r ".data.items[0].upload.parts[$idx].partNumber" "$B")
  POFF=$(jq -r ".data.items[0].upload.parts[$idx].offsetBytes" "$B")
  PLEN=$(jq -r ".data.items[0].upload.parts[$idx].sizeBytes" "$B")
  PURL="$(resolve_url "$(jq -r ".data.items[0].upload.parts[$idx].url" "$B")")"
  if [[ "$PNUM" == "2" ]]; then
    PURL="$RESIGNED_P2_URL"
  fi
  dd if="$BIG_FILE" of="$TMP_DIR/part.bin" bs=1 skip="$POFF" count="$PLEN" 2>/dev/null
  PS=$(req_status "$TMP_DIR/part.out" -X PUT "$PURL" --data-binary @"$TMP_DIR/part.bin")
  assert_status "put_part_$PNUM" 200 "$PS" "$TMP_DIR/part.out"
done

S=$(req_status "$B" -X POST "$BASE_URL/v1/media/uploads/$MP_UPLOAD_ID/complete" -H "X-Media-Key: $MEDIA_KEY" -H "Content-Type: application/json" -d '{}')
assert_status "complete_multipart_auto_merge" 200 "$S" "$B" && assert_jq "multipart_sha_match" "$B" '.data.status == "COMPLETED" and .data.items[0].asset.checksumSha256 == "'"$BIG_SHA256"'"'
PRIVATE_ASSET_ID="$(jq -r '.data.items[0].assetId' "$B")"
PRIVATE_KEY="$(jq -r '.data.items[0].asset.storageKey' "$B")"

# Unsigned private access must return 403; signed-url must return 200
S=$(req_status "$TMP_DIR/priv_unauth" "$BASE_URL/v1/media/files/$PRIVATE_KEY")
assert_status "private_unsigned_forbidden" 403 "$S" "$TMP_DIR/priv_unauth"

S=$(req_status "$B" -X POST "$BASE_URL/v1/media/assets/$PRIVATE_ASSET_ID/signed-url" -H "X-Media-Key: $MEDIA_KEY" -H "Content-Type: application/json" -d '{"ttlSeconds":120}')
assert_status "create_signed_url" 200 "$S" "$B"
SIGNED_PATH="$(resolve_url "$(jq -r '.data.url' "$B")")"
S=$(req_status "$TMP_DIR/priv_ok" "$SIGNED_PATH")
assert_status "private_signed_read" 200 "$S" "$TMP_DIR/priv_ok"

echo "==> 6. Upload Security Blocklist & Disguised HTML Rejection"
S=$(req_status "$B" -X POST "$BASE_URL/v1/media/uploads" -H "X-Media-Key: $MEDIA_KEY" -H "Content-Type: application/json" \
  -d '{"items":[{"fileName":"xss.svg","mimeType":"image/svg+xml","sizeBytes":100}]}')
assert_status "blocked_svg" 400 "$S" "$B" && assert_jq "blocked_svg_code" "$B" '.code == "INVALID_FILE"'

S=$(req_status "$B" -X POST "$BASE_URL/v1/media/uploads" -H "X-Media-Key: $MEDIA_KEY" -H "Content-Type: application/json" \
  -d "{\"items\":[{\"fileName\":\"fake.jpg\",\"mimeType\":\"image/jpeg\",\"sizeBytes\":$HTML_SIZE}]}")
assert_status "create_disguised_upload" 201 "$S" "$B"
FAKE_UP_ID="$(jq -r '.data.uploadId' "$B")"
FAKE_PUT_URL="$(resolve_url "$(jq -r '.data.items[0].upload.url' "$B")")"
S=$(req_status "$TMP_DIR/fake.out" -X PUT "$FAKE_PUT_URL" -H "Content-Type: image/jpeg" --data-binary @"$HTML_FILE")
assert_status "put_disguised_html" 200 "$S" "$TMP_DIR/fake.out"
S=$(req_status "$B" -X POST "$BASE_URL/v1/media/uploads/$FAKE_UP_ID/complete" -H "X-Media-Key: $MEDIA_KEY" -H "Content-Type: application/json" -d '{}')
assert_status "complete_disguised_html" 200 "$S" "$B" && assert_jq "disguised_rejected" "$B" '.data.status == "FAILED" and .data.items[0].error.code == "UPLOAD_CONTENT_MISMATCH"'

echo "==> 7. Folder Non-Empty Protection, Asset PATCH If-Match, Trash & Purge"
S=$(req_status "$B" -X DELETE "$BASE_URL/v1/media/folders/$SUB_FOLDER_ID" -H "X-Media-Key: $MEDIA_KEY")
assert_status "non_empty_folder_409" 409 "$S" "$B" && assert_jq "non_empty_code" "$B" '.code == "FOLDER_NOT_EMPTY"'

S=$(req_status "$B" -X PATCH "$BASE_URL/v1/media/assets/$ASSET1_ID" -H "X-Media-Key: $MEDIA_KEY" -H "If-Match: 99" -H "Content-Type: application/json" -d '{"alt":"stale"}')
assert_status "asset_patch_stale_412" 412 "$S" "$B"

S=$(req_status "$B" -X PATCH "$BASE_URL/v1/media/assets/$ASSET1_ID" -H "X-Media-Key: $MEDIA_KEY" -H "If-Match: 1" -H "Content-Type: application/json" -d '{"alt":"updated-alt","focalPoint":{"x":0.2,"y":0.8}}')
assert_status "asset_patch_ok" 200 "$S" "$B" && assert_jq "asset_patch_ver" "$B" '.data.version == 2 and .data.alt == "updated-alt"'

# Soft-delete assets -> now sub & root folders are empty -> delete & purge
for AID in "$ASSET1_ID" "$PARTIAL_ASSET_ID" "$PRIVATE_ASSET_ID"; do
  S=$(req_status "$B" -X DELETE "$BASE_URL/v1/media/assets/$AID" -H "X-Media-Key: $MEDIA_KEY")
  assert_status "soft_delete_asset_$AID" 204 "$S" "$B"
done

S=$(req_status "$B" -X DELETE "$BASE_URL/v1/media/folders/$SUB_FOLDER_ID" -H "X-Media-Key: $MEDIA_KEY")
assert_status "delete_empty_sub_folder" 204 "$S" "$B"
S=$(req_status "$B" -X DELETE "$BASE_URL/v1/media/folders/$ROOT_FOLDER_ID" -H "X-Media-Key: $MEDIA_KEY")
assert_status "delete_empty_root_folder" 204 "$S" "$B"

S=$(req_status "$B" -X DELETE "$BASE_URL/v1/media/trash/assets/$ASSET1_ID" -H "X-Media-Key: $MEDIA_KEY")
assert_status "purge_asset_202" 202 "$S" "$B"
OP_ID="$(jq -r '.data.operationId' "$B")"
PURGED=0
for _ in $(seq 1 20); do
  S=$(req_status "$B" -H "X-Media-Key: $MEDIA_KEY" "$BASE_URL/v1/media/operations/$OP_ID")
  if [[ "$S" == "200" ]] && jq -e '.data.status == "SUCCEEDED"' "$B" >/dev/null; then
    PURGED=1
    break
  fi
  sleep 0.25
done
if [[ "$PURGED" != "1" ]]; then
  echo "FAIL [purge_op]: operation $OP_ID did not succeed" >&2
  FAILURES+=("purge_op")
fi
S=$(req_status "$TMP_DIR/purged_get" "$ASSET1_URL")
assert_status "purged_object_404" 404 "$S" "$TMP_DIR/purged_get"

echo "==> 8. MCP Streamable HTTP Workflow"
S=$(req_status "$B" -X POST "$BASE_URL/v1/media/mcp" -H "X-Media-Key: $MEDIA_KEY" -H "Content-Type: application/json" -H "Accept: application/json, text/event-stream" \
  -d '{"jsonrpc":"2.0","id":1,"method":"tools/list","params":{}}')
assert_status "mcp_tools_list" 200 "$S" "$B" && assert_jq "mcp_no_purge" "$B" '([.result.tools[].name | select(test("purge|proxy"; "i"))] | length) == 0 and ([.result.tools[].name] | index("media_create_uploads") != null)'

S=$(req_status "$B" -X POST "$BASE_URL/v1/media/mcp" -H "X-Media-Key: $MEDIA_KEY" -H "Content-Type: application/json" -H "Accept: application/json, text/event-stream" \
  -d "{\"jsonrpc\":\"2.0\",\"id\":2,\"method\":\"tools/call\",\"params\":{\"name\":\"media_create_uploads\",\"arguments\":{\"items\":[{\"clientId\":\"mcp\",\"fileName\":\"mcp.png\",\"mimeType\":\"image/png\",\"sizeBytes\":$PNG_SIZE}]}}}")
assert_status "mcp_create_uploads" 200 "$S" "$B"
MCP_UPLOAD_ID="$(jq -r '.result.structuredContent.data.uploadId' "$B")"
MCP_PUT_URL="$(resolve_url "$(jq -r '.result.structuredContent.data.items[0].upload.url' "$B")")"

S=$(req_status "$TMP_DIR/mcp_put.out" -X PUT "$MCP_PUT_URL" -H "Content-Type: image/png" --data-binary @"$PNG_FILE")
assert_status "mcp_direct_put" 200 "$S" "$TMP_DIR/mcp_put.out"

S=$(req_status "$B" -X POST "$BASE_URL/v1/media/mcp" -H "X-Media-Key: $MEDIA_KEY" -H "Content-Type: application/json" -H "Accept: application/json, text/event-stream" \
  -d "{\"jsonrpc\":\"2.0\",\"id\":3,\"method\":\"tools/call\",\"params\":{\"name\":\"media_complete_uploads\",\"arguments\":{\"uploadId\":\"$MCP_UPLOAD_ID\"}}}")
assert_status "mcp_complete_uploads" 200 "$S" "$B" && assert_jq "mcp_completed" "$B" '.result.structuredContent.data.status == "COMPLETED"'

# Clean up remaining E2E assets/folders via trash purge ALL
S=$(req_status "$B" -X DELETE "$BASE_URL/v1/media/assets/$PARTIAL_ASSET_ID" -H "X-Media-Key: $MEDIA_KEY") || true
S=$(req_status "$B" -X DELETE "$BASE_URL/v1/media/assets/$PRIVATE_ASSET_ID" -H "X-Media-Key: $MEDIA_KEY") || true
MCP_ASSET_ID="$(jq -r '.result.structuredContent.data.items[0].assetId' "$B" 2>/dev/null || true)"
if [[ -n "$MCP_ASSET_ID" && "$MCP_ASSET_ID" != "null" ]]; then
  req_status "$TMP_DIR/del_mcp" -X DELETE "$BASE_URL/v1/media/assets/$MCP_ASSET_ID" -H "X-Media-Key: $MEDIA_KEY" >/dev/null || true
fi
req_status "$TMP_DIR/purge_all" -X POST "$BASE_URL/v1/media/trash-purges" -H "X-Media-Key: $MEDIA_KEY" -H "Content-Type: application/json" -d '{"scope":"ALL"}' >/dev/null || true

if (( ${#FAILURES[@]} > 0 )); then
  echo "E2E FAILED (${#FAILURES[@]} failures): ${FAILURES[*]}" >&2
  exit 1
fi

echo "ALL E2E SCENARIOS PASSED!"
