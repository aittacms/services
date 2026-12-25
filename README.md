# AittaCMS Services

`github.com/aittacms/services` 是 **AittaCMS** 组织的后端微服务 Monorepo，采用**单一根 Go Module** 统一管理公共契约、横切基础设施、各业务微服务及本地联调编排。

前端控制台仓库独立演进（当前开发期位于 `v-esm-single`），前后端仅通过 `contracts/` 与各服务产出的 OpenAPI 3.1 契约协作。

## 目录结构

```text
services/
├── AGENTS.md                   # AI Agent 协作硬约束与验证门禁
├── go.mod                      # 单根 Go Module: github.com/aittacms/services
├── go.sum
├── contracts/
│   ├── api-contract/           # 跨服务/跨仓唯一公共 wire contract（contract.json / protocol.json）
│   └── contract_sync_test.go   # 强制校验外部 github.com/aittacms/apikit 与公共契约对齐
├── docs/
│   ├── backend-development.md  # API / Go / SQL 命名、路由前缀、资源路径与 CORS 规范
│   └── data-design.md          # PostgreSQL 通用系统字段与迁移规范
├── services/
│   └── media-api/              # CMS 媒体库微服务（控制面 + 本地数据面均在 /v1/media/* 下，含 MCP）
└── deploy/
    ├── .env.example            # 多服务部署环境变量模板（复制为 deploy/.env，严禁提交 .env）
    └── compose.yml             # 多服务编排（cloudflared Tunnel + migrate + services）
```

## 架构与边界规则

1. **编译器强制服务隔离**：所有服务实现置于 `services/<name>/internal/` 下，禁止跨服务直接 `import`；服务间通信只走 HTTP/OpenAPI 或 gRPC/proto。
2. **Database-per-Service**：每个服务独占自己的 PostgreSQL 表/Schema 与 `services/<name>/migrations/`，不共享数据库 Repository。
3. **公共基础库独立仓库**：响应信封、错误码、追踪、幂等、ID 生成与 CORS 统一维护在 `github.com/aittacms/apikit`，严禁在其中放入业务领域模型。
4. **单一契约真源**：公共响应信封、错误码目录与公共 Header 以 `contracts/api-contract/contract.json` 与 `protocol.json` 为准，由 `contracts/contract_sync_test.go` 强制对齐。

## 快速开始与校验

```bash
# 本地校验
make build
make check            # go vet + go test -race + openapi-check

# 校验 Docker Compose 配置（需设置 MEDIA_POSTGRES_DSN 与 CLOUDFLARE_TUNNEL_TOKEN）
MEDIA_POSTGRES_DSN="postgres://user:pass@localhost:5432/media?sslmode=disable" CLOUDFLARE_TUNNEL_TOKEN="dummy-token" make compose-config
```

单独开发或启动某个服务（如 `media-api`）：

```bash
cd services/media-api
cp .env.example .env
# 配置 MEDIA_ACCESS_APIKEY 与 MEDIA_POSTGRES_DSN
make up
```

## Cloudflare Tunnel 部署与路由配置

多服务统一通过 `deploy/compose.yml` 中的 `cloudflared` 暴露，无需在源站开放公网端口：

```bash
cp deploy/.env.example deploy/.env
# 填写 CLOUDFLARE_TUNNEL_TOKEN、MEDIA_POSTGRES_DSN、MEDIA_ACCESS_APIKEY 等配置
# 注意：deploy/.env 已被 .gitignore 忽略，严禁提交到仓库
docker compose -f deploy/compose.yml --env-file deploy/.env up -d --build
```

在 **Cloudflare Zero Trust Dashboard → Networks → Tunnels → Public Hostname** 中，每个微服务只需配置 **1 条**路径前缀规则：

| Path 前缀 | Service 目标地址 | 说明 |
|---|---|---|
| `/v1/media*` | `http://media-api:8080` | `media-api` 全部路由（控制面、探针、OpenAPI/Swagger、MCP、本地数据面 `/v1/media/objects` 与 `/v1/media/files`） |
| `/v1/<domain>*` | `http://<domain>-api:<port>` | 后续新增微服务模板（单前缀收口） |

> **多前端接入与 CORS 建议**：
> - **推荐（控制面）**：各前端通过自身的同源代理 / BFF（如 Cloudflare Pages Functions / Workers / Next.js rewrites / Vite proxy）转发 `/v1/*` 控制面请求。这样既避免把 `X-Media-Key` 暴露到浏览器端，也免去在后端维护多个前端域名白名单（`MEDIA_CORS_ALLOWEDORIGINS` 保持留空即可）。
> - **无状态直连**：仅在需要浏览器直接跨域调用且不依赖 Cookie 凭据（`MEDIA_CORS_ALLOWCREDENTIALS=false`）时，再配置 `MEDIA_CORS_ALLOWEDORIGINS=*`（或按需指定域名）。

## 新增微服务

1. 在 `services/<domain>-api/` 下创建服务目录（保持业务代码在 `internal/` 内、迁移在 `migrations/` 内，独立提供 `Dockerfile` 与 `Makefile`）。
2. 复用 `github.com/aittacms/apikit` 处理响应、错误码、追踪、幂等与 CORS。
3. 如对外暴露 HTTP API，定义 `<domain>.api` 并提供 `openapi-check` 校验，再在根 `Makefile` 的 `openapi-check` 中挂载。
4. 所有对外 HTTP 路由必须收口在 `/v1/<domain>/*` 下，并在 Cloudflare Tunnel 中新增对应前缀规则及在 `deploy/compose.yml` 中接入服务定义。
