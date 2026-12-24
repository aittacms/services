# media-api PostgreSQL Migrations

`000000_pg14_capability_preflight.sql` 验证 PostgreSQL 14+ 所需能力（局部唯一索引、JSONB、GIN、递归 CTE、Advisory Lock 与 `FOR UPDATE SKIP LOCKED`）。

`000001_cms_media_library.up.sql` 建立全新重构后的 6 张核心业务表，严格遵循 [数据表设计规范](../../../docs/data-design.md)：

1. `media_folders`：逻辑目录树，支持软删除与同级唯一名称约束。
2. `media_assets`：CMS 媒体资产主表，包含技术属性、`checksum_sha256` 查重局部索引、CMS 标准字段（`display_name`、`alt`、`caption`、`tags`、`focal_x`/`focal_y`）、`custom_fields`（JSONB + GIN 索引）、乐观锁 `version` 与软删除 `deleted_at`。
3. `media_asset_formats`：异步图片变体任务与状态表。
4. `media_upload_sessions`：订单头模型上传签发主单（支持 `PENDING`/`PARTIAL`/`COMPLETED`/`ABORTED`/`EXPIRED`/`FAILED`）。
5. `media_upload_items`：订单明细子表（`upload_id` 外键关联主单，支持单文件/批量/分片与部分成功）。
6. `media_operations`：回收站永久清理异步操作表。
