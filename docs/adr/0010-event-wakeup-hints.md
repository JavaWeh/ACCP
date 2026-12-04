# ADR 0010：PostgreSQL NOTIFY 仅作事件唤醒提示

状态：已采纳（M9 / v1.3.0）。

## 背景

在 W0 50 个不同用户与 200 个活跃 Agent 会话的压测下，读/写 P95 与 5xx 均满足 SLO，但事件可见延迟出现两类瓶颈：

1. **真实延迟**：`eventbus.Worker.Run` 固定按 250 ms ticker 轮询 `outbox_events`，API 的 `streamEvents`（SSE）固定按 2 s ticker 轮询 `event_feed`。
2. **测量口径**：压测脚本 `scripts/loadtest-w0.mjs` 原本每次采样都从 `cursor=''` 翻页扫描整个 7 天留存窗口，导致延迟随历史事件累积不断放大。

需要在不改变事务 Outbox、JetStream 至少一次投递、Inbox 去重、全局顺序锁和 SSE 逐页重新鉴权的前提下，降低事件从提交到可见的延迟。

## 决策

在 PostgreSQL 迁移 `012_event_wakeup.sql` 中增加两处 `AFTER INSERT` 触发器，通过 `pg_notify` 发送**轻量唤醒提示（doorbell）**：

1. `outbox_events` 语句级 `AFTER INSERT` 触发器发送 `pg_notify('accp_outbox_ready', '')`。Worker 用一条不占用 `pgxpool` 的独立连接执行 `LISTEN accp_outbox_ready`，收到提示后立即启动一轮 `relayBatch` + `consumeBatch`；250 ms ticker 保留作兜底。
2. `event_feed` 行级 `AFTER INSERT` 触发器发送 `pg_notify('accp_event_feed', NEW.project_id)`。每个 API 进程维护一条独立的 `LISTEN accp_event_feed` 连接和内存中的 `feedHub`，按 `project_id` 唤醒对应项目的 SSE 流；2 s ticker 保留作兜底，单个流两次查询之间保持 100 ms 最小间隔以防通知风暴。

核心约束：

- **非权威存储，不传递业务内容**：`NOTIFY` 仅在事务提交后投递（回滚事务不发送），payload 只含空串或 `project_id`，绝不承载任务正文、Token 或事件体。
- **不改变授权与一致性不变量**：被唤醒的 Worker 仍按原 advisory lock 与 `MaxAckPending:1` 逐行提交；被唤醒的 SSE 流仍经 `s.execute` 逐页重新核验成员资格与 Session 撤销状态。
- **断线安全**：监听器断开时按指数退避重连，重连成功后发出一次全量补追信号；断开期间完全由原有 ticker 兜底，不丢事件、不引入新单点。
- **最小权限不变**：PostgreSQL `LISTEN`/`NOTIFY` 不需要额外表权限，`deploy/production/grants.sql` 无需变更。

## 替代方案

1. **单纯缩短 ticker（例如 Worker 20 ms、SSE 100 ms）**：空载或 200 并发下会对 PostgreSQL 产生持续无用轮询，增加连接池争用。
2. **取消 Worker 全局 advisory lock 或改为并发消费**：会破坏单项目/全局 `event_feed` 序列单调性与重放去重假设，风险高于收益。
3. **让 API 直接订阅 NATS JetStream push consumer**：会把事件权限边界扩散到消息层，且仍需处理与数据库 `event_feed` 序列号、回读游标的一致性；违反「数据库为权威存储」的原则。

## 后果与迁移触发条件

- 每个 Worker 进程与每个 API 进程各多占用 1 条长期 PostgreSQL 连接（独立于 `ACCP_DATABASE_MAX_CONNS`）；规划 `max_connections` 时需预留这 2 条连接。
- `NOTIFY` 只在同一数据库实例内生效，完美契合 ACCP 当前单机/单主库部署边界。
- **重新评估条件**：如果未来引入只读副本承载 SSE、PgBouncer 事务级连接池（不支持 `LISTEN`）或跨项目吞吐超过单 Worker 串行上限，应再评估基于项目分片的 Worker 或独立的事件广播层，而非弱化本 ADR 的权威状态边界。
