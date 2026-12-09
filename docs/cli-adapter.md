# CLI Adapter 接入指南（`accp-bridge`）

面向需要让**非 MCP agent / 脚本 / 一次性进程**接入 ACCP 的集成者。本文记录
`accp-bridge` 的一次性 CLI 路径与托管执行（`exec`）路径。

- 二进制来源：`cmd/accp-bridge/`（`go build ./cmd/accp-bridge/`）。
- 契约：[`contracts/schemas/adapter.schema.json`](../contracts/schemas/adapter.schema.json)、
  [Adapter 握手与能力](protocol.md#adapter-握手与能力)。
- 参考 manifest：[`examples/cli-adapter/manifest.json`](../examples/cli-adapter/manifest.json)。

## 1. 三种接入模式（同一个二进制）

`accp-bridge` 用同一套 MCP 工具定义与租约逻辑提供三种接入形态：

| 模式 | 调用 | 用途 | 租约续期 |
| --- | --- | --- | --- |
| stdio / MCP | `accp-bridge` 或 `accp-bridge stdio` | 长连接 MCP 客户端（Claude Desktop、Codex CLI 等）；连接期自动续租 | **自动**（`NewWithAutoHeartbeat`，KeepAlive 20s，Run 工具空闲上限 30 分钟） |
| 一次性 CLI | `accp-bridge call <TOOL> < input.json` | 脚本 / CI / 非 MCP agent 以进程参数化方式调用单个工具 | **无**——调用者必须自管心跳（见 §5） |
| 托管执行 | `accp-bridge exec ... -- <cmd>` | 非 MCP CLI agent 持有 Run 执行一个子进程 | **自动**，子进程存活期间持续续租（见 §5.1） |

三种模式**启动即握手**：读取 `ACCP_ADAPTER_MANIFEST` 指向的 JSON（≤64 KiB）→
`POST /api/v1/adapters/handshake`。握手失败进程直接退出，不会执行任何工具。

## 2. 前置条件

1. **人类委托人已登记 agent manifest**。委托人（项目 MEMBER）以 `POST /api/v1/agents`
   提交 `{project_id, manifest}`（schema `M2AgentRegistration`，参考
   [`contracts/examples/valid/m2-register.json`](../contracts/examples/valid/m2-register.json)）。
   登记的 manifest 会被服务端原样保存在 `agents` 表。
2. **拿到一个委托 Session token**（`accp_s_` 前缀）。token 代表某个人类委托人授权的
   agent 会话，由控制面签发。
3. **本机能访问控制面**：loopback HTTP 或 HTTPS（客户端强制，见 §3）。

> 关键不变量：握手时提交的 manifest 必须与第 1 步登记在 `agents` 表的那份**内容一致**
> （服务端对双方 JSON 做规范化后逐字段比较，键顺序无关、值必须相同），否则返回
> `409 MANIFEST_MISMATCH`。实践上：**让 `ACCP_ADAPTER_MANIFEST` 指向登记时用的同一个文件**。

## 3. 环境变量

| 变量 | 含义 | 约束（来自 `pkg/client/client.go`） |
| --- | --- | --- |
| `ACCP_URL` | 控制面 origin | 只能是 scheme+host，**不含** path/query/fragment/凭证；非 loopback 必须 HTTPS，loopback 允许 HTTP。客户端自动追加 `/api/v1`。 |
| `ACCP_SESSION_TOKEN` | 委托 Session token | 必须 `accp_s_` 前缀，不含换行。 |
| `ACCP_ADAPTER_MANIFEST` | manifest JSON 文件路径 | 文件 ≤64 KiB，合法 JSON；缺失或超限直接报错退出。 |

示例（本地 compose，端口见 `compose.yaml` 的 `127.0.0.1:${ACCP_HTTP_PORT:-8080}:8080`）：

```sh
export ACCP_URL=http://127.0.0.1:8080
export ACCP_SESSION_TOKEN=accp_s_...        # 委托人授权签发，勿入库/日志
export ACCP_ADAPTER_MANIFEST=/abs/path/to/manifest.json
```

## 4. 一次性 CLI 调用

```sh
echo '{"id":"task_cafde1d3e90739e179fb3f8dac3c14e8"}' \
  | accp-bridge call accp_task
```

行为（`cmd/accp-bridge/main.go`）：

- stdin JSON 作为工具参数（≤1 MiB），经**内存 transport** 复用同一套 MCP 工具定义调用。
- stdout 输出一个 MCP `CallToolResult`（JSON）。
- 工具失败（`result.IsError=true`）时进程**退出码 1**；成功为 0。
- 调用前仍会先完成一次握手。

### 只读工具（适合作为验收 / 探活）

无需 Run 租约、不产生副作用，适合一次性调用验证接入：

| 工具 | 读取对象 | 典型输入 |
| --- | --- | --- |
| `accp_task` | 一个 Task 的权威状态 | `{"id":"task_..."}` |
| `accp_tasks` | 项目任务列表（只读，可按状态筛选与翻页） | `{"project_id":"project_...","status":"READY","cursor":""}` |
| `accp_dependencies` | 任务的前置依赖及已解析成果 ID（只读） | `{"id":"task_...","cursor":""}` |
| `accp_comments` | 任务的协作评论（只读不可信讨论文本，绝不授权状态变更） | `{"id":"task_...","cursor":""}` |
| `accp_run` | 一个属主 Run | `{"id":"run_..."}` |
| `accp_events` | 项目事件（可续 cursor） | `{"project_id":"project_...","cursor":""}` |
| `accp_snapshot` | 绑定 Run 的不可变 Context 快照 | `{"id":"snapshot_..."}` |
| `accp_context_version` | 快照条目指向的精确 Context 版本 | `{"context_id":"ctx_...","context_version_id":"cv_..."}` |
| `accp_context_content` | Context 正文（按 content ID） | `{"id":"content_..."}` |

写入 / 租约类工具（`accp_claim`、`accp_heartbeat`、`accp_report`、`accp_artifact_upload`、
`accp_artifact_register`）也可经 `call` 调用，但涉及租约语义，见 §5。

## 5. ⚠️ 一次性模式不自动续租

**只有 stdio 模式后台自动续租**（`internal/bridge/bridge.go` 的 `NewWithAutoHeartbeat`）。
`accp-bridge call` 是一次性进程，**不**后台续租。因此：

- 一旦用 `call accp_claim` 领到 Run，调用者**必须自己每 30 秒** `call accp_heartbeat`
  （携带返回的 Run `id` / `version` / `fencing_token`），否则 90 秒后租约到期、Run 标 LOST。
- 这一约束同样写在 `accp_claim` / `accp_heartbeat` 的工具描述里。租约丢失不可恢复。
- 因此一次性 CLI 路径最适合**只读探活 / 短读取**。需要持有 Run 执行的非 MCP 进程，
  **推荐用 `accp-bridge exec`**（§5.1）：Bridge 负责领取、续租、证据上传与报告；
  MCP 客户端走 stdio。只有确有需要时才自行实现心跳调度器。

### 5.1 推荐：托管执行（`accp-bridge exec`）

```sh
accp-bridge exec --project <id> --base-revision <sha> [--task <id>] \
  [--report-file <path>] [--test-report <path>] [--artifacts-file <path>] \
  [--grace 10s] -- <cmd> [args...]
```

流程（`internal/bridge/exec.go`）：

1. 参数校验 → 握手（同 §1）→ `POST /task-runs/claim`（`project_id`、`base_revision`、可选 `task_id`）。
2. 读取 Run 绑定的 Context 快照（`GET /context-snapshots/{context_snapshot_id}`），写入临时目录的
   `snapshot.json`（结束后删除）。
3. 启动子进程，追加环境变量 `ACCP_RUN_ID`、`ACCP_TASK_ID`、`ACCP_SNAPSHOT_FILE`；
   stdin/stdout/stderr 直通。
4. 子进程运行期间后台心跳（约每 20 秒，携带当前 `If-Match` 版本与 fencing token），
   复用 stdio 模式的租约逻辑；子进程存活即视为 Run 在用，不受 30 分钟空闲上限约束。若心跳返回
   `context_update_available: true`，向 `stderr` 输出一次性提示（不改变当前冻结快照）。
5. 子进程结束后按结果收尾（每个写步骤都使用独立的幂等键，传输不确定时以原请求重放）。若提供
   `--test-report <path>`（≤256 KiB UTF-8 文本），自动上传并登记为 `TEST_REPORT` 成果；若提供
   `--artifacts-file <path>`（≤64 KiB JSON 数组，最多 10 项），可附加本地上传成果
   （`DOCUMENT`/`TEST_REPORT`/`API_DOCUMENT`）或外部 Git 引用（`COMMIT`/`PULL_REQUEST`/`CODE_DIFF`），
   全部汇入 `COMPLETION_CANDIDATE` 供人工核验与验收（配置无效时 fail-closed 上报 `FAILURE`）。

| 情形 | Bridge 行为 | `exec` 退出码 |
| --- | --- | --- |
| 子进程退出码 0 | 上传合并 stdout/stderr 的**尾部**（≤256 KiB，超出时标注截断）为 `text/plain` 内容 → 登记 `DOCUMENT` Artifact → `COMPLETION_CANDIDATE`（`acceptance_report` 取 `--report-file` 内容，≤64 KiB；未提供时生成仅含命令名与退出码的摘要） | 0 |
| 子进程退出码非 0 | `FAILURE`，`error_code=EXEC_EXIT_NONZERO`，message 含退出码 | 子进程退出码 |
| 租约丢失 / 心跳被拒 / Run 被取消 | 停止子进程，**不**再报告 | 75 |
| `accp-bridge` 自身收到 Ctrl-C / SIGTERM | 停止子进程；租约仍有效时报告 `FAILURE`，`error_code=EXEC_INTERRUPTED` | 130 |
| 参数、握手、领取、快照或启动失败等 Bridge 错误 | 已领取 Run 时报告 `FAILURE`，`error_code=EXEC_SETUP_FAILED` | 1 |

- **停止子进程**：Unix 先发 SIGINT，等待 `--grace`（默认 10s）后强制终止；**Windows 无法向其他进程
  投递中断信号，直接强制终止**子进程。
- **Session token 不传给子进程**（最小权限）：子进程环境中会移除 `ACCP_SESSION_TOKEN`，需要访问 ACCP 的
  子进程只能通过 Bridge 写入的快照文件读取上下文。
- 成功只会进入人工验收（`COMPLETION_CANDIDATE` → `IN_REVIEW`），Agent 永远不能直接置 DONE。
- 子进程输出只作为 Artifact 证据保存，不进入报告正文或公共事件；摘要与失败消息只包含命令名
  （不含参数和环境变量）。
- 选用 `DOCUMENT` 而非 `TEST_REPORT`：契约没有 `LOG` 类型，而子进程输出不一定是测试结果，
  标为 `TEST_REPORT` 可能误满足 `ARTIFACT_ACCEPTED(TEST_REPORT)` 依赖条件。

## 6. 失败态

| 现象 | 原因 | 处理 |
| --- | --- | --- |
| `409 MANIFEST_MISMATCH` | 握手 manifest 与 `agents` 表登记的不一致 | 让 `ACCP_ADAPTER_MANIFEST` 指向登记时的同一文件 |
| `provide a bounded ACCP_ADAPTER_MANIFEST JSON file` | manifest 文件缺失或 >64 KiB | 修正路径 / 文件大小 |
| `a delegated ACCP Session token is required` | token 不以 `accp_s_` 开头 | 使用委托人签发的 Session token |
| `ACCP requires HTTPS or loopback HTTP` | `ACCP_URL` 非 loopback 却用了 http | 用 HTTPS |
| `ACCP tool failed` + 退出码 1 | 工具返回 `IsError` | 读 stdout `CallToolResult` 内容定位 |

## 7. 契约一致性

`contracts/schemas/adapter.schema.json` 已与服务端实现和 `m2.schema.json` 对齐（此前 F9 记录的两处漂移已修正）：

1. **`mcp_uri`**：`HandshakeResponse` 中保留为可选属性、不再列入 `required`，与服务端只回 `protocol_version` / `accepted_capabilities` / `api_base_uri` 一致。
2. **`protocol_versions` enum**：`Manifest.protocol_versions` 与 `HandshakeResponse.protocol_version` 均已对齐为 `"0.2"`；请求 `"0.1"` 在 schema 与服务端均被拒绝。

参考 manifest（[`examples/cli-adapter/manifest.json`](../examples/cli-adapter/manifest.json)）与服务端握手响应均由自动化测试校验，防止再次出现漂移。

## 8. 验收证据

一次性 CLI 握手 + 只读工具调用可复跑：

```bash
scripts/cli-adapter-acceptance.sh   # needs ACCP_URL + ACCP_SESSION_TOKEN + ACCP_ADAPTER_MANIFEST + ACCP_DEMO_TASK_ID
```
