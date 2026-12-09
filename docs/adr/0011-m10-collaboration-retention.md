# ADR 0011：M10 协作闭环、多 Git 提供商凭证隔离与非 WORM 批量清理

状态：已采纳（M10 / v1.4.0）。

## 背景

在 v1.3.0 之后，ACCP 仍存在三类影响日常生产使用的缺口：

1. **多 Git 提供商与写权限隔离**：F6 已支持 GitLab 只读同步与核验，但 Web 端创建 GitLab Context 时误用 GitHub 的 `/blob/` 路径、缺少仓库令牌轮换入口，且 MCP Gateway 的受审批 `git.merge` 工具只支持 GitHub。
2. **上下文版本漂移闭环（M07）**：发布新 Context 版本时，历史任务快照保持不可变是核心不变量，但任务 Owner 无法在站内通知与任务详情页直观发现哪些执行依据已经漂移并一键回草稿升级。
3. **非 WORM 投影/缓存表长期增长**：`event_feed`、`notifications`、`idempotency_records`、`organization_idempotency` 与已终态的 `webhook_deliveries` 会随运行时间增长；v1.2 引入了只读 `accp-ops retention-plan`，但缺少受控的物理清理执行路径。

## 决策

### 1. Gateway `git.merge` 多提供商与独立写凭证

- `internal/gateway/registry.go` 为 `git.merge` 工具配置新增可选 `provider`（`"github"` 默认，或 `"gitlab"`），在启动校验时强制要求独立的 `credential_env`（不可复用仓库登记时的只读拉取令牌）。
- `internal/controlplane/governance.go` 校验受审批合并证据时，GitHub 匹配 `/pull/{n}`，GitLab 匹配 `/-/merge_requests/{n}`，并沿用既有 `commit_sha` 绑定与人工独立审批流程。
- 新增 `POST /api/v1/projects/{id}/repositories/{rid}/changes` 允许项目 ADMIN 更新仓库元数据与轮换只读访问令牌（`If-Match` 乐观锁，令牌以 AES-256-GCM 密文落库且永不回显；`deploy/production/grants.sql` 为 `accp_api` 增加 `UPDATE ON repositories`）。

### 2. Context 漂移通知保持执行快照严格不可变

- 迁移 `013_m10_collaboration.sql` 将 `notifications.type` 约束扩展加入 `'CONTEXT_DRIFT'`。
- 在发布新 Context 版本（`publishedEvent`）的同一事务内，为仍绑定该 Context 旧版本的未完结、未归档任务 Owner 投影 `CONTEXT_DRIFT` 通知（单次发布上限 500 条，仅面向有效成员）；同时提供只读 `GET /api/v1/tasks/{id}/context-drift`。
- **绝不自动修改既有 Task 输入或已冻结的 `ContextSnapshot`**：若存在活跃 Run，仅提示冻结快照不变；仅当任务处于 `DRAFT`/`READY`/`BLOCKED` 且无活跃 Run 时，允许 Owner 或 ADMIN 显式带原因调用 `POST /tasks/{id}/edit` 升级版本并回到草稿重新提交。

### 3. 本地受控 `accp-ops retention-apply` 与 17 张 WORM 表红线

- 仅通过本地运维工具 `accp-ops retention-apply --confirm --actor ... --reason ...` 执行清理，**绝不**通过 HTTP API 暴露，也**绝不**向运行时角色（`accp_api` / `accp_worker`）授予 `DELETE` 权限。
- 清理范围限定在静态白名单的 5 张非 WORM 投影与缓存表：超 7 天读窗的 `event_feed` 与 `notifications`、已过期（`expires_at < now()`）的 `idempotency_records` 与 `organization_idempotency`，以及终态（已送达或已放弃）超过 30 天的 `webhook_deliveries`。
- 执行前强制校验有效管理员身份、`notifications` 零外键依赖守卫、以及白名单与 17 张 WORM 保护表完全不相交；使用有界 CTID 分批事务删除避免长锁，并在不可变表 `maintenance_records` 中写入 `action='retention.apply'` 审计留证。

## 替代方案

1. **由 API 或 Worker 后台定时自动清理投影表**：需要向 `accp_worker` 授予多张表的 `DELETE` 权限，扩大运行时破坏半径且缺少显式人工确认与运维审计留痕。
2. **复用仓库登记时的 GitLab 只读 PAT 执行 `git.merge`**：违反最小权限原则，会让只读同步凭证具备合并受保护分支的写能力。
3. **发布 Context 时自动升级任务或快照**：破坏 M07 不可变执行快照与来源可追溯性。

## 后果与重新评估条件

- 升级到 v1.4.0 必须执行迁移 `013_m10_collaboration.sql` 并重跑 `deploy/production/grants.sql`（为 `accp_api` 增加 `UPDATE ON repositories` 与 `UPDATE ON webhook_deliveries`，仍不授予 `DELETE`），经 `accp-ops check` 验证后放行流量。
- 运维团队可按周期以 cron/systemd timer 在本机工具容器运行 `accp-ops retention-plan` 与 `accp-ops retention-apply --confirm`，同时完整保留全部 17 张 WORM 审计与证据表。
- **重新评估条件**：若未来引入法律保留（Legal Hold）或可配置的按项目留存策略，应在 `retention-apply` 之前增加显式保留锁表而非放宽 WORM 保护或下放运行时 `DELETE` 权限。
