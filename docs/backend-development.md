# 后端开发规范

## 1. 范围

本文只定义 API、Go 与 SQL 之间的字段命名和系统字段写入边界。数据表字段是否存在、是否必填及 Atlas 迁移规则由 [数据表设计规范](./data-design.md) 定义。

## 2. 字段命名映射

| 字段语义 | API / JSON | Go | SQL |
|---|---|---|---|
| 资源标识 | `id` | `ID` | `id` |
| 所有者 | `owner` | `Owner` | `owner` |
| 创建者 | `createdBy` | `CreatedBy` | `created_by` |
| 最后修改者 | `updatedBy` | `UpdatedBy` | `updated_by` |
| 创建时间 | `createdAt` | `CreatedAt` | `created_at` |
| 最后修改时间 | `updatedAt` | `UpdatedAt` | `updated_at` |
| 删除时间（按需） | `deletedAt` | `DeletedAt` | `deleted_at` |

## 3. 命名规则

1. API / JSON 使用 camelCase，Go 导出字段使用 PascalCase，SQL 使用 snake_case。
2. Go 缩写使用 `ID`、`URL` 等标准形式，不使用 `Id`、`Url`。
3. 同一语义不得跨层改名，例如 SQL 统一使用 `owner`，不使用 `owner_id`；API 统一使用 `createdBy`，不使用 `createBy`。
4. 业务字段也遵循相同映射规则；无法直接映射时必须在后端边界显式转换。

## 4. 系统字段写入边界

1. 普通客户端请求不得直接写入 `id`、`owner`、创建/更新 actor 和创建/更新时间。
2. 业务使用 `owner` 时，其值由可信认证上下文、数据库身份上下文或受控业务逻辑确定。
3. 后台任务使用稳定的系统 actor，例如 `service:media-api`。
4. API 时间统一使用 RFC 3339 UTC，Go 使用 `time.Time`，PostgreSQL 使用 `timestamptz`。

## 5. 服务路由前缀、资源路径与 CORS 规范

1. **单一路由前缀收口**：每个微服务 `services/<domain>-api/` 对外暴露的**全部** HTTP 路由（控制面 API、探针、OpenAPI/Swagger、MCP 以及内置本地数据面）必须统一收口在 `/v1/<domain>/*` 前缀下，确保 Cloudflare Tunnel 或网关对每个服务只需配置 1 条前缀规则（例如 `/v1/media* -> http://media-api:8080`）。
2. **根相对绝对路径**：由服务同源托管的资源与直传端点（如 `local` 存储的 `/v1/media/files/...` 与 `/v1/media/objects/...`）必须返回以 `/` 开头的根相对绝对路径，禁止在后端硬编码或猜测反代 `Host`/`Proto`；外部云存储（COS / OSS / Cloudflare R2）返回完整 `https://` URL。前端统一使用 `new URL(url, apiOrigin)` 解析。
3. **多前端代理优先与统一 CORS**：多前端场景下，控制面请求应优先由各前端的同源代理 / BFF 转发（后端保持 `CORS.AllowedOrigins` 为空），避免把静态 API Key 暴露到浏览器并消除频繁维护域名白名单带来的散弹式修改（`Shotgun Surgery`）。确需浏览器直接跨域访问时，统一复用 `github.com/aittacms/apikit/cors`（对齐 `contracts/api-contract/protocol.json` 中 `corsExposed: true` 的响应头），挂在认证中间件与路由器之前，保证 `OPTIONS` 预检返回 `204` 且携带 `Vary: Origin`；无 Cookie 场景优先使用 `AllowedOrigins: ["*"]`（`AllowCredentials: false`），而非逐个维护前端白名单。
