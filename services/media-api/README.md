# media-api

`media-api` 是基于 `go-zero` 的独立 CMS 媒体库微服务，采用**控制面与数据面分离**架构：

- **控制面（`/v1/media/*` + MCP `/v1/media/mcp`）**：只处理元数据、目录、签发与确认，不中转任何文件字节流。
- **数据面（`local` / `tencent_cos` / `aliyun_oss`）**：全部统一走 **预签名 `PUT` 卡券 → 客户端直传数据面 → 订单式确认落库**。当 `Provider=local` 时，内置轻量 `localstore` 挂载于同一进程并统一收口在 `/v1/media/objects/*` 与 `/v1/media/files/*`（返回根相对绝对路径，前端统一用 `new URL(url, apiOrigin)` 解析），云存储返回完整 `https://` URL。

完整接口与接入规范见 [API.md](./API.md)、[INTEGRATION.md](./INTEGRATION.md)，平台级规范见 [后端开发规范](../../docs/backend-development.md) 与 [数据表设计规范](../../docs/data-design.md)。

## 核心能力

- **单文件 / 批量 / 大文件分片统一上传单（Order 模型）**：
  - `POST /v1/media/uploads` 一次签发 `1..100` 个上传子项，返回主单 `uploadId`、`baseURL` 与每个子项 `itemId` 的单文件或分片预签名 `PUT` 卡券。
  - `POST /v1/media/uploads/:uploadId/parts` 支持按 `itemId` 为分片子项补签分片卡券。
  - `POST /v1/media/uploads/:uploadId/complete` 支持整单确认与按子项渐进确认，分片支持服务端自动 `ListParts` 核验并原子合并；**部分成功统一返回 `200 OK` 订单快照（`PARTIAL`）**。
  - `DELETE /v1/media/uploads/:uploadId` 与过期 GC **只清理未完成子项**，已落库资产不受影响。
- **三大存储驱动全支持**：`local`（内置流式存储引擎 + `Range`/私密签名读取）、`tencent_cos`（离线预签名 + 分片）、`aliyun_oss`（离线 V1 签名 + 分片）。
- **CMS 资产管理与扩展字段**：支持 `displayName`、`alt`、`caption`、`tags`、`focalPoint`、`customFields`（配置化 Schema 校验与 `customFilter` JSONB 查询）、`checksumSha256` 查重、`visibility`（`public`/`private` + `signed-url`）。
- **严格逻辑 Folder 目录树**：支持创建、树查询、改名/移动、防循环（`409 FOLDER_CYCLE`）、非空禁删（`409 FOLDER_NOT_EMPTY`）。
- **焦点感知图片 Format**：异步 Worker 自动生成 `thumbnail/small/medium/large`，`fit=cover` 围绕 `focalPoint` 居中裁剪。
- **上传安全防护**：黑白名单配置（黑名单优先）、Confirm 真实文件头 32KB 魔数与 XSS 嗅探、高危类型显式安全风险告警、LocalStore 读取沙箱头隔离。
- **同进程 MCP Streamable HTTP**：`POST /v1/media/mcp` 提供完整能力发现、签发、确认、资产/目录/回收站恢复工具，禁止暴露永久物理清理。

## 快速开始

```bash
cd media-api
cp .env.example .env
# 配置 MEDIA_ACCESS_APIKEY 与 MEDIA_POSTGRES_DSN
make up
```

本地验证：

```bash
make openapi-check
go build ./...
go test -race ./...
make e2e
```
