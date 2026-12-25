# media-api 业务对接文档

本文档面向前端、后端业务服务及 AI Agent 调用方，说明重构后双逻辑平面架构下 `media-api` 提供的全部核心功能，以及每个功能对应的 HTTP 控制面接口、数据面接口与 MCP 工具。

> 配合参考：[API.md](./API.md)（简明手册）与服务运行时 OpenAPI：`GET /v1/media/openapi.json` / Swagger UI：`GET /v1/media/swagger/`。

---

## 1. 架构总览与接入约定

`media-api` 采用**控制面 + 数据面分离**的单一 Go 服务架构：

1. **控制面（`/v1/media/*` + `POST /v1/media/mcp`）**：
   - 负责上传订单签发/续签/确认落库、媒体资产（Asset）与逻辑目录（Folder）管理、回收站（Trash）与异步清理任务（Operation）、能力与策略查询。
   - **不中转业务文件字节**，JSON 请求体体积维持轻量级限制。
2. **数据面（预签名直传与对象读取）**：
   - 根据后端存储配置自动切换为 `local`（内置本地对象引擎）、`tencent_cos` 或 `aliyun_oss`。
   - **上传直传**：客户端使用控制面签发的短期预签名 `PUT` URL，直接把文件字节发送到数据面（`local` 返回根相对绝对路径 `PUT /v1/media/objects/:visibility/:filename?...`，前端统一用 `new URL(url, apiOrigin)` 拼接；云存储返回完整 COS/OSS 预签名 URL）。
   - **对象读取**：公开资产返回持久可读 `url`；私有资产需通过控制面换取带签名的临时读取 URL（`local` 返回根相对绝对路径 `GET|HEAD /v1/media/files/:visibility/:filename?...`）。

### 1.0 跨域（CORS）与云存储桶最简规则

- **后端统一 CORS**：控制面、`/v1/media/objects/*` 与 `/v1/media/files/*` 均由 `github.com/aittacms/apikit/cors` 统一处理（通过 `MEDIA_CORS_ALLOWEDORIGINS` 与 `MEDIA_CORS_ALLOWCREDENTIALS` 配置），自动响应 `OPTIONS` 预检并暴露 `X-Trace-ID`、`Location`、`ETag`、`Retry-After`。
- **云存储直传（COS / OSS / Cloudflare R2）**：浏览器直传不经过后端，因此需要在目标桶配置 **1 条最简 CORS 规则**（后端签发已收敛至仅需标准 `Content-Type` 头）：
  - Allowed Origins：`https://你的前端域名`
  - Allowed Methods：`GET`, `HEAD`, `PUT`
  - Allowed Headers：`Content-Type`
  - Expose Headers：`ETag`
  - Max Age：`86400`

### 1.1 鉴权与公共请求头

| 平面 | 鉴权方式 | 说明 |
|---|---|---|
| 控制面 `/v1/media/*` | Header: `X-Media-Key: <apiKey>` | 除免鉴权路径（`GET /v1/media/healthz`、`GET /v1/media/openapi.json`、`GET /v1/media/swagger/`）外均强制校验 |
| MCP `/v1/media/mcp` | Header: `X-Media-Key: <apiKey>` | Streamable HTTP JSON-RPC 2.0 入口，与控制面共用访问密钥与上下文鉴权管线 |
| 数据面（`PUT` / `GET`） | URL Query 短期签名 | **禁止也不需要**携带 `X-Media-Key`，仅凭签发 URL 中的签名与约定头（如 `Content-Type`）直传或读取 |

常用控制面请求头：
- `Idempotency-Key`：用于 `POST /v1/media/uploads`、`DELETE /v1/media/trash/assets/:assetId`、`DELETE /v1/media/trash/folders/:folderId`、`POST /v1/media/trash-purges`。同 Key + 同请求体返回幂等结果；同 Key + 不同请求体返回 `409 IDEMPOTENCY_KEY_REUSED`。
- `If-Match`：用于 `PATCH/DELETE /v1/media/assets/:assetId` 与 `PATCH/DELETE /v1/media/folders/:folderId` 的乐观锁版本校验（支持 `"1"` 或 `W/"1"`，版本值来自 `GET`/`PATCH` 响应头 `ETag` 或响应体 `version` 字段）；版本冲突返回 `412 COMMON_VERSION_MISMATCH`。

### 1.2 统一响应包络

控制面 HTTP JSON 响应统一包裹在以下结构中（`204 No Content` 与 `GET /v1/media/metrics` 等非 JSON 接口除外）：

```json
{
  "code": "OK",
  "message": "success",
  "data": {},
  "traceId": "01a22c08-1985-7bbb-8a08-dd224a1ff485"
}
```

---

## 2. 功能与接口总览映射表

### 2.1 系统探针、文档与能力发现

| 功能 | 说明 | HTTP 接口 | 状态码 | MCP 工具 |
|---|---|---|---|---|
| 存活探针 | 容器/K8s liveness 检查（免鉴权） | `GET /v1/media/healthz` | `200` | — |
| 就绪探针 | 检查存储驱动与 PostgreSQL 连接状态 | `GET /v1/media/readyz` | `200` / `503` | — |
| 能力与策略发现 | 获取当前 `provider`、`baseURL`、单文件上限、分片阈值/分片大小、凭证 TTL、MIME/扩展名黑白名单、高危安全告警 `securityWarnings`、图片派生规格 `formats` 及 `customFields` 定义 | `GET /v1/media/capabilities` | `200` | `media_get_capabilities` |
| 监控指标 | 暴露 Prometheus 文本格式指标（服务/存储/DB 状态、Format/Purge Worker 处理与失败计数） | `GET /v1/media/metrics` | `200` | — |
| 运行时 OpenAPI | 获取完整 OpenAPI JSON 规范（免鉴权） | `GET /v1/media/openapi.json` | `200` | — |
| Swagger UI | 交互式在线接口文档页面（免鉴权） | `GET /v1/media/swagger/` | `200` | — |
| MCP 协议入口 | AI Agent Streamable HTTP JSON-RPC 2.0 端点 | `POST /v1/media/mcp` | `200` | 承载全部 22 个 MCP 工具 |

### 2.2 类订单上传（单文件 / 批量 1~100 条 / 分片 / 部分成功）

| 功能 | 说明 | HTTP 接口 | 状态码 | MCP 工具 |
|---|---|---|---|---|
| 创建上传单并签发直传凭证 | 一次支持签发 `1..100` 个待上传文件，自动按文件大小（或 `multipart: true`）选择单文件直传 `single_put` 或分片 `multipart`，返回唯一 `uploadId`、子项 `itemId` 与直传 URL | `POST /v1/media/uploads` | `201` | `media_create_uploads` |
| 直传文件/分片字节到数据面 | 客户端直接将二进制内容 `PUT` 到签发返回的 `item.upload.url` 或 `item.upload.parts[i].url`；若为分片，记录响应头中的 `ETag` 供加速合并 | `PUT {item.upload.url}` / `PUT {part.url}`（`local` 为 `/v1/media/objects/:visibility/:filename`） | `200` | **无**（MCP 不传输文件内容，由客户端/宿主执行 PUT） |
| 分片 URL 按需签发 / 过期续签 | 当大文件部分分片上传签名过期或分批签名时，必须指定 `itemId` 与 `partNumbers` 重新签发 | `POST /v1/media/uploads/:uploadId/parts` | `200` | `media_sign_upload_parts` |
| 确认落库与部分成功处理 | 校验对象大小/SHA256、读取头部字节进行魔数与 XSS 嗅探、解析图片宽高；分片模式支持自动 `ListParts` 合并；为栅格图片创建异步缩略图任务。支持整单 `{}` 或子项 `items[]` 确认，存在部分成功时主单状态为 `PARTIAL` 并统一返回 `200 OK` | `POST /v1/media/uploads/:uploadId/complete` | `200` | `media_complete_uploads` |
| 查询上传单进度 | 获取订单主状态（`PENDING`/`PARTIAL`/`COMPLETED`/`ABORTED`/`EXPIRED`/`FAILED`）、统计摘要 `summary` 及各 `itemId` 详情 | `GET /v1/media/uploads/:uploadId` | `200` | `media_get_upload` |
| 取消订单并清理未完成项 | 清理状态为 `PENDING`/`FAILED` 的未完成临时对象或分片上下文；**已完成的 `item` 与 `MediaAsset` 绝对保留**（主单有已完成项时维持 `PARTIAL`，否则转为 `ABORTED`） | `DELETE /v1/media/uploads/:uploadId` | `200` | `media_abort_upload` |

### 2.3 媒体资产（Asset）管理与文件读取

| 功能 | 说明 | HTTP 接口 | 状态码 | MCP 工具 |
|---|---|---|---|---|
| 资产列表、搜索、去重与过滤 | 支持按 `folderId`、`rootOnly`、`mediaType`、`mimeType`、`tag`、`visibility`、`checksumSha256`（秒传去重）、`customFilter`（JSON 子集匹配 `custom_fields`）、`query`（关键字）筛选，支持 `sortBy`/`sortOrder` 排序与 `cursor`/`limit` 游标分页 | `GET /v1/media/assets` | `200` | `media_list_assets` |
| 获取资产详情与派生规格 | 返回资产完整元数据、可读 URL（公开为持久 URL，私有为临时签名 URL）、当前 `version`（响应头带 `ETag`）及 `formats`（`thumbnail`/`small`/`medium`/`large`）处理状态与规格 URL | `GET /v1/media/assets/:assetId` | `200` | `media_get_asset` |
| 更新资产元数据与焦点裁剪 | 更新 `displayName`、`alt`、`caption`、`folderId`、`tags`、`customFields`、`focalPoint`（`x`/`y` ∈ `[0,1]`）；修改图片 `focalPoint` 会自动重新排队裁剪 `fit=cover` 规格（支持 `If-Match` 乐观锁） | `PATCH /v1/media/assets/:assetId` | `200` | `media_update_asset` |
| 软删除资产（移入回收站） | 将资产软删除至回收站，可随时还原，不立即删除底层物理文件（支持 `If-Match` 乐观锁） | `DELETE /v1/media/assets/:assetId` | `204` | `media_delete_asset` |
| 签发私有/临时读取 URL | 为指定资产签发有效期可控（`ttlSeconds`）的临时读取地址，私有资产读取必用 | `POST /v1/media/assets/:assetId/signed-url` | `200` | `media_create_signed_url` |
| 读取/下载媒体对象（本地数据面） | 当使用内置 `local` 存储时直接托管静态读取与下载，支持 HTTP `Range`（`206 Partial Content`）、`ETag` 缓存控制及安全响应头（`X-Content-Type-Options: nosniff` 等）；若配置 COS/OSS 则由其自身域名/CDN 承接 | `GET / HEAD /v1/media/files/:visibility/:filename` | `200` / `206` | — |

### 2.4 逻辑文件夹（Folder）管理

> 说明：目录为纯逻辑目录，移动或重命名目录**不会修改资产存储路径与对外 URL**；删除目录遵循 **Strapi 风格严格非空保护**，存在任意有效子目录或资产时禁止级联删除。

| 功能 | 说明 | HTTP 接口 | 状态码 | MCP 工具 |
|---|---|---|---|---|
| 目录平铺列表与检索 | 支持按 `parentId`、`rootOnly`、`query` 筛选与 `cursor`/`limit` 游标分页 | `GET /v1/media/folders` | `200` | `media_list_folders` |
| 获取完整目录树 | 一次性返回全量层级嵌套目录树 | `GET /v1/media/folders/tree` | `200` | `media_get_folder_tree` |
| 创建目录 | 在根目录或指定 `parentId` 下创建逻辑目录（同父目录下名称冲突返回 `409 FOLDER_NAME_CONFLICT`） | `POST /v1/media/folders` | `201` | `media_create_folder` |
| 获取目录详情 | 获取目录路径 `path`、版本号 `version` 及响应头 `ETag` | `GET /v1/media/folders/:folderId` | `200` | `media_get_folder` |
| 重命名或移动目录 | 修改 `name` 或变更 `parentId`（自动执行祖先成环校验 `409 FOLDER_CYCLE`，支持 `If-Match` 乐观锁） | `PATCH /v1/media/folders/:folderId` | `200` | `media_update_folder` |
| 软删除空目录 | 仅允许删除空目录；若目录下存在任何未删除子目录或未删除资产，拒绝删除并返回 `409 FOLDER_NOT_EMPTY`（支持 `If-Match`） | `DELETE /v1/media/folders/:folderId` | `204` | `media_delete_folder` |

### 2.5 回收站（Trash）与异步物理清理（Operations）

> 安全边界：永久物理删除操作（`DELETE /v1/media/trash/*` 与 `POST /v1/media/trash-purges`）**仅通过 HTTP 管理端提供**，MCP 端刻意不暴露不可逆物理删除工具，防止 Agent 误删底层对象。

| 功能 | 说明 | HTTP 接口 | 状态码 | MCP 工具 |
|---|---|---|---|---|
| 查看回收站资产列表 | 查询已软删除资产，过滤/分页参数与资产列表一致 | `GET /v1/media/trash/assets` | `200` | `media_list_trash_assets` |
| 查看单个回收站资产 | 获取回收站中单个资产详情 | `GET /v1/media/trash/assets/:assetId` | `200` | — |
| 还原回收站资产 | 将软删除资产恢复为活跃状态；若原目录已删除，可通过 `targetFolderId` 指定新目录 | `POST /v1/media/trash/assets/:assetId/restorations` | `200` | `media_restore_asset` |
| 永久物理清理单个资产 | 创建异步物理清理任务，清除 DB 记录、原文件及全部 `formats` 衍生文件（支持 `Idempotency-Key`） | `DELETE /v1/media/trash/assets/:assetId` | `202` | **不提供** |
| 查看回收站目录列表 | 查询已软删除目录列表 | `GET /v1/media/trash/folders` | `200` | `media_list_trash_folders` |
| 查看单个回收站目录 | 获取回收站中单个目录详情 | `GET /v1/media/trash/folders/:folderId` | `200` | — |
| 还原回收站目录 | 恢复已软删除目录；可通过 `targetParentId` 指定新父目录 | `POST /v1/media/trash/folders/:folderId/restorations` | `200` | `media_restore_folder` |
| 永久物理清理单个目录 | 创建异步物理清理任务（支持 `Idempotency-Key`） | `DELETE /v1/media/trash/folders/:folderId` | `202` | **不提供** |
| 批量永久物理清理 | 按 `scope` 批量触发清理：`SELECTED`（指定 `assetIds`）、`DELETED_BEFORE`（指定 RFC3339 时间戳 `deletedBefore`）或 `ALL`（清空全部回收站资产）（支持 `Idempotency-Key`） | `POST /v1/media/trash-purges` | `202` | **不提供** |
| 查询异步清理任务状态 | 轮询 `operationId` 执行进度（`PENDING` / `RUNNING` / `SUCCEEDED` / `FAILED`）与清理数量 `result` | `GET /v1/media/operations/:operationId` | `200` | `media_get_operation` |

---

## 3. 典型业务对接流程与请求示例

### 场景 A：接入初始化与能力探测（前端 / 宿主必备）

在渲染上传组件或校验表单前，先拉取服务端实时配置与约束：

```bash
curl -sS -H "X-Media-Key: $MEDIA_KEY" \
  "http://127.0.0.1:8080/v1/media/capabilities"
```

调用方可根据响应中的以下字段自动适配 UI 与校验逻辑：
- `provider` / `baseURL` / `maxFileSizeBytes` / `multipartThresholdBytes` / `multipartPartSizeBytes`
- `allowedMimeTypes` / `blockedMimeTypes` / `allowedExtensions` / `blockedExtensions` / `securityWarnings`
- `formats`（会生成哪些派生规格图）
- `customFields`（`strict` 模式与字段 `type`/`required`/`values` 定义）

---

### 场景 B：单文件 / 批量上传与 `PARTIAL` 部分成功处理

**第 1 步：签发上传订单（单条或批量 1~100 条）**

```bash
curl -sS -X POST "http://127.0.0.1:8080/v1/media/uploads" \
  -H "X-Media-Key: $MEDIA_KEY" \
  -H "Idempotency-Key: req-batch-001" \
  -H "Content-Type: application/json" \
  -d '{
    "folderId": "019f0000-0000-7000-8000-000000000010",
    "visibility": "public",
    "tags": ["banner", "home"],
    "customFields": {"license": "cc0"},
    "items": [
      {"clientId": "item-1", "fileName": "hero.png", "mimeType": "image/png", "sizeBytes": 12345},
      {"clientId": "item-2", "fileName": "detail.png", "mimeType": "image/png", "sizeBytes": 67890}
    ]
  }'
```

返回 `201 Created`，订单内包含 `uploadId`、主状态 `"PENDING"` 以及每个子项的 `itemId` 与直传信息 `upload`。

**第 2 步：客户端直接向数据面执行 `PUT` 直传**

```bash
curl -X PUT "$ITEM_1_UPLOAD_URL" \
  -H "Content-Type: image/png" \
  --data-binary @./hero.png
```

**第 3 步：确认落库（支持局部确认与部分成功）**

- 假设 `item-1` 已上传完成，`item-2` 暂未上传完或上传失败，此时调用确认接口：

```bash
curl -sS -X POST "http://127.0.0.1:8080/v1/media/uploads/$UPLOAD_ID/complete" \
  -H "X-Media-Key: $MEDIA_KEY" \
  -H "Content-Type: application/json" \
  -d '{}'
```

- 服务端对所有场景统一返回 **`200 OK`**：
  - `data.status` 为 `"PARTIAL"`（`summary.completed = 1`, `summary.pending = 1`）。
  - `item-1` 已生成真实 `assetId` 与 `asset` 详情，并开始异步处理图片派生规格（如 `thumbnail`）。
  - `item-2` 返回对应 `error`（如 `code: "UPLOAD_OBJECT_NOT_READY"`, `retryable: true`）。
- 后续客户端既可补传 `item-2` 后只针对该子项再次调用 `complete`（`{"items": [{"itemId": "$ITEM_2_ID"}]}`），也可调用 `DELETE /v1/media/uploads/$UPLOAD_ID` 放弃 `item-2`（**`item-1` 已入库资产不受任何影响**）。

---

### 场景 C：大文件分片上传 + 过期补签 + 自动合并

1. 当文件体积 >= `multipartThresholdBytes`（或请求显式指定 `"multipart": true`）时，`POST /v1/media/uploads` 返回 `strategy: "multipart"` 以及按 `partSizeBytes` 切分好的 `upload.parts[]`。
2. 客户端并发对每个 `part.url` 执行 `PUT`（注意按 `offsetBytes` 和 `sizeBytes` 切片）。
3. **分片补签**：若某些分片 URL 过期或此前未一次签全，调用续签接口（请求体必须携带 `itemId`）：

```bash
curl -sS -X POST "http://127.0.0.1:8080/v1/media/uploads/$UPLOAD_ID/parts" \
  -H "X-Media-Key: $MEDIA_KEY" \
  -H "Content-Type: application/json" \
  -d '{
    "itemId": "019f0000-0000-7000-8000-000000000099",
    "partNumbers": [2, 3]
  }'
```

4. **自动合并确认**：调用 `POST /v1/media/uploads/$UPLOAD_ID/complete`（可传 `{}` 或 `{"items":[{"itemId":"...","parts":[...]}]}`）；若未传 `parts`，服务端会自动向存储驱动调用 `ListParts` 拉取已上传分片并执行合并与内容校验。

---

### 场景 D：SHA256 秒传去重与 CustomFields 检索

上传签发前先在前端/客户端计算文件 SHA256，调用列表接口查重：

```bash
curl -sS -H "X-Media-Key: $MEDIA_KEY" \
  "http://127.0.0.1:8080/v1/media/assets?checksumSha256=$SHA256"
```

若 `data.items` 非空即可直接复用已有 `asset`，跳过直传。此外支持传入 URL 编码后的 JSON 字符串进行自定义字段过滤：

```bash
curl -sS -G -H "X-Media-Key: $MEDIA_KEY" \
  --data-urlencode 'customFilter={"license":"cc0"}' \
  --data-urlencode 'tag=banner' \
  "http://127.0.0.1:8080/v1/media/assets"
```

---

### 场景 E：私有资产临时签名访问

当资产 `visibility` 为 `"private"` 时，不要缓存或拼接固定 URL，请在展示前按需签发短期读取地址：

```bash
curl -sS -X POST "http://127.0.0.1:8080/v1/media/assets/$ASSET_ID/signed-url" \
  -H "X-Media-Key: $MEDIA_KEY" \
  -H "Content-Type: application/json" \
  -d '{"ttlSeconds": 300}'
```

---

### 场景 F：并发安全更新（`If-Match`）与安全删除目录

**1. 乐观锁更新资产（含修改焦点坐标重算缩略图）：**

```bash
# 先从 GET /v1/media/assets/$ASSET_ID 的响应头 ETag（或 data.version）获取版本号，例如 "1"
curl -sS -X PATCH "http://127.0.0.1:8080/v1/media/assets/$ASSET_ID" \
  -H "X-Media-Key: $MEDIA_KEY" \
  -H 'If-Match: "1"' \
  -H "Content-Type: application/json" \
  -d '{
    "displayName": "新版首图",
    "focalPoint": {"x": 0.25, "y": 0.6}
  }'
```

**2. 严格非空保护下的目录删除：**
- 删除目录前，调用方需先移走或删除目录下的子目录及资产。
- 若目录非空直接调用 `DELETE /v1/media/folders/:folderId`，接口稳定返回 `409 Conflict`（`code: "FOLDER_NOT_EMPTY"`），不会产生误删风险。

---

### 场景 G：AI Agent 通过 MCP 接入

MCP 服务端点：`POST /v1/media/mcp`（Header 携带 `X-Media-Key`）。

典型 Agent 调用编排链路：
1. `tools/call` -> `media_get_capabilities`（确认 `provider`、大小限制与自定义字段规则）。
2. `tools/call` -> `media_create_uploads`（获取每个 `itemId` 的预签名 `PUT` URL 与 `baseURL`）。
3. 由宿主环境或客户端工具用 HTTP `PUT` 将本地/远端文件直接上传到该预签名 URL（不经过 MCP 请求体）。
4. `tools/call` -> `media_complete_uploads`（确认落库并获取 `MediaAsset` 与 `url`；若部分失败则根据返回的 `PARTIAL` 快照提示用户或重传失败子项）。
5. 其余组织/检索编排直接调用 `media_list_assets`、`media_update_asset`、`media_get_folder_tree`、`media_create_folder`、`media_delete_asset`（可逆移入回收站）等工具。

---

## 4. 核心错误码与对接处理建议

| 错误码 (`code`) | HTTP 状态码 | 触发场景与对接建议 |
|---|---|---|
| `COMMON_INVALID_ARGUMENT` | `400` | JSON 语法错误、缺失必填字段、分页 `limit` / `customFilter` / `If-Match` 格式非法 |
| `COMMON_VALIDATION_FAILED` | `400` | `customFields`、`tags` 或 `focalPoint`（须在 `[0,1]`）不符合校验规则 |
| `INVALID_FILE` | `400` | 文件名为空/非法、大小超限、命中禁止扩展名/黑名单 MIME 或未在白名单内 |
| `AUTH_UNAUTHENTICATED` | `401` | 缺失或错误的 `X-Media-Key` |
| `AUTH_FORBIDDEN` | `403` | 当前身份凭证/上下文 Hook 拒绝访问或缺少写入权限（如 MCP `media:write`） |
| `MEDIA_NOT_FOUND` | `404` | 资产、`operationId` 不存在或已被软删除（或无归属权限） |
| `FOLDER_NOT_FOUND` | `404` | 目录不存在 |
| `UPLOAD_NOT_FOUND` | `404` | `uploadId` 或请求体中指定的 `itemId` 不属于该上传单 |
| `UPLOAD_EXPIRED` | `410` | 上传单已超过签发有效期，需重新调用 `POST /v1/media/uploads` |
| `FOLDER_CYCLE` | `409` | 移动目录时将目录设为自身或其子孙目录的子级 |
| `FOLDER_NAME_CONFLICT` | `409` | 同级父目录下已存在同名目录 |
| `FOLDER_NOT_EMPTY` | `409` | 尝试删除非空目录，需先清空子目录与内部资产 |
| `UPLOAD_STATE_CONFLICT` | `409` | 上传单已处于 `ABORTED` / `EXPIRED` 状态，不允许继续补签或完成 |
| `IDEMPOTENCY_KEY_REUSED` | `409` | 相同 `Idempotency-Key` 传入了不同的请求体 |
| `COMMON_VERSION_MISMATCH` | `412` | `If-Match` 版本号与服务端当前 `version` 不一致，需重新拉取最新数据后重试 |
| `UPLOAD_OBJECT_NOT_READY` | `409` / 子项 `error` | 尚未向数据面完成 `PUT` 上传、分片缺失或 `ListParts` 结果不足，可提示客户端上传/补传后重试 |
| `UPLOAD_CONTENT_MISMATCH` | `422` / 子项 `error` | 实际上传文件大小、SHA256 与声明不符，或头部嗅探出伪装 HTML/SVG/JS 等高危内容 |
| `SERVICE_NOT_READY` | `503` | 数据库或底层存储后端暂不可用 |
