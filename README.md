# AittaCMS Services

`github.com/aittacms/services` 是 **AittaCMS** 组织的后端微服务 Monorepo，采用**单一根 Go Module** 统一管理公共契约、横切基础设施、各业务微服务及本地联调编排。

前端控制台仓库独立演进（当前开发期位于 `v-esm-single`），前后端仅通过 `contracts/` 与各服务产出的 OpenAPI 3.1 契约协作。

## 目录结构

```text
services/
├── go.mod                      # 单根 Go Module: github.com/aittacms/services
├── go.sum
├── contracts/
│   └── api-contract/           # 跨服务/跨仓唯一公共 wire contract（contract.json / protocol.json）
├── docs/
│   ├── backend-development.md  # API / Go / SQL 字段命名与系统字段写入边界规范
│   └── data-design.md          # PostgreSQL 通用系统字段与迁移规范
├── pkg/
│   └── apikit/                 # 横切基础设施（envelope / apperror / tracing / idempotency / idgen）
├── services/
│   └── media-api/              # CMS 媒体库微服务（控制面 + 数据面分离，含 MCP）
└── deploy/
    ├── compose.yml             # 本地多服务联调编排（gateway + migrate + services）
    └── gateway/
        └── Caddyfile           # 统一边缘路由（/v1/media*、/media* -> media-api:8080）
```

## 架构与边界规则

1. **编译器强制服务隔离**：所有服务实现置于 `services/<name>/internal/` 下，禁止跨服务直接 `import`；服务间通信只走 HTTP/OpenAPI 或 gRPC/proto。
2. **Database-per-Service**：每个服务独占自己的 PostgreSQL 表/Schema 与 `services/<name>/migrations/`，不共享数据库 Repository。
3. **`pkg/` 仅放横切基础设施**：`pkg/apikit` 只包含公共协议、错误码、追踪、幂等与 ID 生成，严禁放入任何业务领域模型。
4. **单一契约真源**：公共响应信封、错误码目录与公共 Header 以 `contracts/api-contract/contract.json` 为准，由 `pkg/apikit/apperror/contract_sync_test.go` 强制对齐。

## 快速开始与校验

```bash
# 本地校验
make build
make check            # go vet + go test -race + openapi-check

# 校验 Docker Compose 配置（需设置 MEDIA_POSTGRES_DSN）
MEDIA_POSTGRES_DSN="postgres://user:pass@localhost:5432/media?sslmode=disable" make compose-config
```

单独开发或启动某个服务（如 `media-api`）：

```bash
cd services/media-api
cp .env.example .env
# 配置 MEDIA_ACCESS_APIKEY 与 MEDIA_POSTGRES_DSN
make up
```

本地多服务网关入口（`deploy/compose.yml`）：默认监听 `http://127.0.0.1:8000`，将 `/v1/media*` 与 `/media*` 转发至 `media-api:8080`。

## 新增微服务

1. 在 `services/<domain>-api/` 下创建服务目录（保持业务代码在 `internal/` 内、迁移在 `migrations/` 内，独立提供 `Dockerfile` 与 `Makefile`）。
2. 复用 `github.com/aittacms/services/pkg/apikit` 处理响应、错误码、追踪与幂等。
3. 如对外暴露 HTTP API，定义 `<domain>.api` 并提供 `openapi-check` 校验，再在根 `Makefile` 的 `openapi-check` 中挂载。
4. 在 `deploy/gateway/Caddyfile` 中按 `/v1/<domain>*` 前缀新增路由，并在 `deploy/compose.yml` 中接入服务定义。
