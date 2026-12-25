# media-api HTTP & Data-Plane API 手册

## 1. 认证与响应规范

- **控制面入口**：`/v1/media/*` 除 `healthz`、`openapi.json`、`swagger/` 外，均需携带 `X-Media-Key`。
- **数据面入口（仅 `Provider=local`）**：`/v1/media/objects/:visibility/:filename` 与 `/v1/media/files/:visibility/:filename` 不携带 `X-Media-Key`，由 URL Query 中的短期 HMAC 签名鉴权；返回根相对绝对路径，前端统一用 `new URL(url, apiOrigin)` 解析。
- **统一包络**：控制面 JSON 统一返回 `{ "code": "OK", "message": "success", "data": ..., "traceId": "..." }`；错误响应返回对应 `code` 与 `traceId`。

## 2. 系统与能力发现

| 方法 | 路径 | 说明 |
|---|---|---|
| `GET` | `/v1/media/healthz` | 存活探针 |
| `GET` | `/v1/media/readyz` | 就绪探针（校验存储驱动、Postgres、Key） |
| `GET` | `/v1/media/metrics` | Prometheus 指标 |
| `GET` | `/v1/media/capabilities` | 返回当前 `provider`、`baseURL`、大小/分片阈值、黑白名单、`securityWarnings`、`formats`、`customFields` |
| `GET` | `/v1/media/openapi.json` | 运行时 OpenAPI 3.1 |
| `GET` | `/v1/media/swagger/` | Swagger UI |
| `POST` | `/v1/media/mcp` | MCP Streamable HTTP JSON-RPC |

## 3. 类订单上传流程（单文件 / 批量 / 分片）

### 3.1 签发上传单 `POST /v1/media/uploads` (`201 Created`)

```bash
curl -X POST http://127.0.0.1:8080/v1/media/uploads \
  -H 'X-Media-Key: your-key' \
  -H 'Content-Type: application/json' \
  -d '{
    "folderId": "...",
    "visibility": "public",
    "tags": ["kv"],
    "customFields": {"license": "cc0"},
    "items": [
      {"clientId": "hero", "fileName": "hero.jpg", "mimeType": "image/jpeg", "sizeBytes": 12345}
    ]
  }'
```

返回 `UploadOrder`（含唯一 `uploadId`、`status: "PENDING"`、`baseURL` 与每个子项 `itemId` 的 `upload.url` / `upload.parts[]`）。

### 3.2 直传数据面 `PUT {item.upload.url}` (`200 OK`)

```bash
curl -X PUT "$PRESIGNED_URL" \
  -H 'Content-Type: image/jpeg' \
  --data-binary @./hero.jpg
```

### 3.3 分片补签 `POST /v1/media/uploads/:uploadId/parts` (`200 OK`)

请求体必须指定 `itemId` 与 `partNumbers`：

```json
{"itemId": "...", "partNumbers": [2, 3]}
```

### 3.4 确认落库 `POST /v1/media/uploads/:uploadId/complete` (`200 OK`)

- **整单确认**：请求体传 `{}`。
- **渐进子项确认**：请求体传 `{"items": [{"itemId": "...", "alt": "..."}]}`（`itemId` 必须归属于该 `:uploadId`）。
- **部分成功**：当单内既有完成项又有未就绪项时，主单流转为 `PARTIAL`，HTTP 状态码统一返回 **`200 OK`** 并携带完整订单快照。

### 3.5 查询与取消 `GET | DELETE /v1/media/uploads/:uploadId` (`200 OK`)

- `DELETE` 取消订单时仅清理 `PENDING`/`FAILED` 子项，已完成 `Asset` 保留，主单保留 `PARTIAL`（若存在已完成项）或转为 `ABORTED`。

## 4. Asset / Folder / Trash / Operation 接口

- **Asset**：`GET /v1/media/assets`（支持 `folderId`、`rootOnly`、`mediaType`、`mimeType`、`tag`、`visibility`、`checksumSha256`、`customFilter`、`query`、`sortBy`、`sortOrder`、`cursor`、`limit`）、`GET /v1/media/assets/:assetId`、`PATCH /v1/media/assets/:assetId`（`If-Match`）、`DELETE /v1/media/assets/:assetId`（`If-Match`）、`POST /v1/media/assets/:assetId/signed-url`。
- **Folder**：`GET /v1/media/folders`、`POST /v1/media/folders`、`GET /v1/media/folders/tree`、`GET /v1/media/folders/:folderId`、`PATCH /v1/media/folders/:folderId`、`DELETE /v1/media/folders/:folderId`（非空返回 `409 FOLDER_NOT_EMPTY`）。
- **Trash & Purge**：`GET /v1/media/trash/assets`、`GET /v1/media/trash/assets/:assetId`、`POST /v1/media/trash/assets/:assetId/restorations`、`DELETE /v1/media/trash/assets/:assetId`（202）、`GET /v1/media/trash/folders`、`GET /v1/media/trash/folders/:folderId`、`POST /v1/media/trash/folders/:folderId/restorations`、`DELETE /v1/media/trash/folders/:folderId`（202）、`POST /v1/media/trash-purges`（202）、`GET /v1/media/operations/:operationId`。
