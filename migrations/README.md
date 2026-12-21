# Migrations — v0.2

`ent/schema/**` 是数据模型的唯一定义源（ADR-0012）。本目录不手工维护 DDL：
迁移由 `internal/adapter/persistence/ent/migrate.go` 在启动时通过 Ent
`client.Schema.Create(ctx)` 幂等执行（`migrate_on_start` 控制，失败启动失败）。

约束：

- 迁移可重复执行，重复执行不丢数据、Schema 结果一致（FR-0210-6 / AC-0210-2）。
- 仅创建缺失表/列/索引；`WithDropColumn(false)`、`WithDropIndex(false)`，不执行破坏性迁移或删除数据。
- 已发布快照 `published_tool_versions` 写入后不可变；`spec_versions` 内容不可覆盖。
- 任何 Schema 变更必须先做影响分析、迁移测试并更新设计/契约/ADR（AGENTS.md §8）。

真实 PostgreSQL 迁移幂等验证（T-0210-1）需要可用 PostgreSQL 实例，本任务未执行，记录为 BLOCKED。
