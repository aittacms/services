# 数据表设计规范

## 1. 范围

本文只定义数据表的通用系统字段、字段可空性和数据库迁移规则。API、Go 字段命名和后端映射规则由 [后端开发规范](./backend-development.md) 定义。

## 2. 系统字段表

“是否必填”表示字段值是否必须为非空；除第 5 节明确的结构例外外，无论是否必填，下列字段都必须存在于资源表中。

| SQL 字段 | PostgreSQL 类型 | 是否必填 | 值来源 | 规则 |
|---|---|---|---|---|
| `id` | `uuid`，PK | 是 | 服务端 | 使用 UUIDv7；创建后不可修改 |
| `owner` | `varchar(128)` | 否 | 业务上下文或可信身份上下文 | 允许为 `null`；具体用途和取值语义由业务定义 |
| `created_by` | `varchar(128)` | 是 | 可信认证边界或系统 actor | 创建后不可修改 |
| `updated_by` | `varchar(128)` | 是 | 可信认证边界或系统 actor | 每次成功修改时更新 |
| `created_at` | `timestamptz` | 是 | 服务端或数据库 | 创建后不可修改 |
| `updated_at` | `timestamptz` | 是 | 服务端或数据库 | 每次成功修改时更新，且不得早于 `created_at` |

创建时必须满足 `updated_by = created_by`、`updated_at = created_at`。

## 3. 按需字段

| SQL 字段 | PostgreSQL 类型 | 是否必填 | 使用场景 | 规则 |
|---|---|---|---|---|
| `deleted_at` | `timestamptz` | 否 | 回收站、可恢复删除 | 未删除时为 `null`；不需要恢复能力的表不添加 |

`version` 不是通用系统字段。只有领域模型明确需要乐观并发控制、CAS 或异步任务 fencing 时才单独添加，SQL 列名使用 `version`。

## 4. Atlas 迁移规则

| 项目 | 规范 |
|---|---|
| 迁移工具 | 统一使用 Atlas |
| Schema 变更 | 先修改项目的 Schema 定义，再由 Atlas 生成或校验 migration |
| 迁移应用 | 通过 Atlas 执行和记录，不直接对目标数据库手工执行 DDL |
| 变更审查 | 提交前检查 migration diff；破坏性变更必须单独说明数据影响和恢复方式 |

当前仓库尚未建立 Atlas 配置；本节只定义目标规范，不代表现有 SQL migration 已完成迁移。

## 5. 允许的结构例外

| 对象 | 允许的例外 |
|---|---|
| 无独立生命周期的纯关联表 | 可以使用复合主键并省略 `id`，但仍保留可空的 `owner` 列 |
| 隐私 Tombstone | 不保留原始主体信息时将 `owner` 置为 `null`，并由领域合同定义最小审计与重放字段 |
| 外部只读镜像 | 可以保留外部主键；仍保留可空的 `owner` 列，存在本地生命周期时增加本地 UUIDv7 `id` |
