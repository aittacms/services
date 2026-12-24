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
