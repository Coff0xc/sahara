# 场景编译器与验收（阶段 3）

日期：2026-11-30。代码：`internal/scenario`（`plan.go`）、`internal/store`（`deployments.go`）、
`internal/terminal`（受控下游路由）、`eval/scenario-01`。

## 领域对象

| 对象 | 位置 | 说明 |
|---|---|---|
| Spec / ScenarioRevision | `scenario.Spec.Revision` | 场景版本；内容与凭据一起版本化 |
| Role | `scenario.Role` | `ssh` / `web` / `ai` / `mcp`，2–4 个，恰一个 `ai` |
| Destination | `scenario.Destination` | 声明的可达边：from/to 角色、host、port、protocol |
| Placement | `scenario.Placement` | 角色内的投放路径，独立过期时间 |
| Credential | `scenario.Credential` | 每个 placement 独立 key 的哈希，不存明文 |
| Artifact | `scenario.Artifact` | 渲染后的文件/配置内容，属于某个 placement |
| NodePlan / Plan | `scenario.Compile` | 编译产物：每节点文件、凭据、目的地、统一 hosts |

`Compile` 在 `Generate` 之上做机器校验：引用完整、host 唯一解析到一个角色、端口范围、
每个持有凭据的角色必须有到 `ai` 的 `api` 目的地，否则拒绝编译。

## 生产期望状态与节点报告

schema 12 新增 `scenario_assignments`，通过管理员 API 为一个 scenario/node 记录单调递增的期望 revision、bundle SHA-256 和 CAS 版本。受管节点在常规同步时报告已加载 bundle 的 ID/revision/digest；中心从节点 bearer 身份而非请求体推断 node ID。只有报告摘要与期望 revision/hash 同时匹配时才记录 `applied`。这是一份已认证节点自报告，不是远程证明。

管理员可以用 `scenario-verify` 输出的 `bundle_sha256` 创建或更新 assignment，并用 API 查看 desired/reported/applied 差异。管理台现有“场景部署”页提供只读状态浏览与刷新；它不创建、撤销或清理 assignment。场景 bundle 仍需操作员按部署方式分发，接口不推送/回滚文件。assignment 本身不能证明探针已启动或端到端路径有效。

Assignment lifecycle 现在支持管理员 CAS 撤回和清理确认：`POST .../revoke` 会清空中心 applied 报告并让后续加载报告返回冲突；它不会撤销节点凭据、禁用 key、停止 listener 或删除文件。`POST .../cleanup` 只允许已撤回的 assignment 进入 `cleanup_requested`。操作员本地移除场景后，节点用自己的 Bearer token 将精确 revision 和 `removed:true` 提交到 `/internal/v1/scenario/cleanup-report`，中心记录 `cleaned`。提交更高 desired revision 会重新进入 active 并清除旧生命周期标记。所有阶段均写入审计链。节点报告仍是自报告，不能证明文件已在磁盘消失。

## 存储层部署状态

`scenario_deployments(scenario_id,node_id,stage,revision)` 独立记录：

- `applied`：该版本已应用
- `health`：节点自检通过
- `verified`：路径校验实际产生认证/连通事件
- `cleanup`：撤回完成

节点注册输出 env **不**产生任何 stage。

原 `scenario_deployments` 表及 `RecordDeployment` 仍是存储层契约，由 `scenario-01` 合成验收直接写入；其中的 `health`、`verified`、`cleanup` 没有生产 API，不可作为实际节点证明。新 assignment 的 `applied` 自报告也不会写入这些旧 stage。当前没有生产 health 或真实路径验证闭环；完整剩余范围见[下一轮迭代](next-iterations.md)。

## 跨节点路径

`Runtime.ScenarioRoutes` 只包含编译期声明的 host。虚拟 `curl` 命中路由时：

1. 校验端口；
2. 从目标角色的 Artifact 返回内容；
3. 记录一条真实事件，摘要形如 `GET /backups/application.env route=portal`。

未声明的 host 仍返回 `curl: (7) Failed to connect to host`，不可能访问任意网络目标。

## 验收

`go run ./eval/scenario-01`（进程级，合成数据）：

- 3 角色：`ops`(ssh) → `portal`(web) → `inference`(ai)
- 每条检查输出布尔值与细节，任何失败程序退出码非 0：
  1. 编译出 3 个节点与统一 host 表；
  2. 三个节点各自 `applied/health/verified` 独立记录；
  3. portal 凭据在 portal 与 inference 两个节点形成一条 `complete=true`、`derived_v1` 的链；
  4. 跳过 portal 直接访问 inference 只产生单事件链，不获得跨节点归因；
  5. 伪造 key 不匹配任何凭据；
  6. 场景 revision 2 换 key 后旧 key 不再匹配；
  7. cleanup 后 placement 不再可用。

## 未做到

- 真实多机部署、真实网络隔离、跨主机防火墙：未测。
- 真实 SSH 客户端穿越多节点的完整会话：验收用进程级记录，不是公网 TCP。
- `mcp` 角色尚未参与验收链。

## Read-only workflow releases (v2.13 development)

A scenario may declare a `workflow` with HTTP, SSH and MCP roles, protocol capabilities, a bounded stage sequence, explicit cross-protocol links and synthetic business data. Version 1 selects only the installed review operations. `submit_denied` represents an authorization decision, and the submitted object stays unchanged. Existing specifications without a workflow keep the built-in review.

Two synthetic specifications are available in [docs/scenarios](scenarios/). Preview and compare them offline. Preview emits only the effective workflow, its version and its definition digest. It does not generate a bundle or issue credentials.

```sh
sahara scenario preview --spec docs/scenarios/artifact-search.json
sahara scenario preview --spec docs/scenarios/data-catalog.json
sahara scenario diff --against revision-1.json --spec revision-2.json
```

Set each example placement expiry within the next 365 days before using it as a live deployment. Generate and verify the bundle with `sahara scenario generate` and `sahara scenario-verify`. An authenticated administrator publishes its explicit definition using `POST /api/v1/scenario-workflow-releases` with `{"spec":{...},"bundle_sha256":"..."}`. Use the digest printed by `scenario-verify`. Publishing is immutable by scenario ID and revision. Load and deploy the same bundle for HTTP, SSH and MCP processes of a node using `TRAP_SCENARIO_BUNDLE`. The bundled examples use `portal` for the HTTP sensor and `terminal` for the SSH process in `TRAP_SCENARIO_ROLE`; MCP shares the HTTP sensor listener. Workflow roles and links must resolve to matching scenario roles and destinations. The actual handoff addresses are the operator-configured `TRAP_WORKFLOW_SSH_ADDRESS` and `TRAP_WORKFLOW_MCP_URL`. The compiler does not open connections to declared hosts. For separate hub and node deployments, the hub TLS ingress routes the authenticated load report to the control plane. Mount the original bundle read-only in each assigned protocol process and retain it for recovery.

To canary or promote a published workflow, assign the revision and bundle digest to individual nodes through `PUT /api/v1/scenarios/{scenario_id}/nodes/{node_id}/deployment` with the current `expected_version` (zero for initial assignment). Each node may have a single active workflow assignment. Confirm `desired_revision`, `reported_revision` and `applied_revision` with `GET /api/v1/scenario-deployments?scenario_id=...`. Matching bundle and workflow digests in an authenticated load report are required. Self-reports do not attest to remote paths or health. Workflow requests additionally carry the authenticated sensor's local bundle digest and fail closed while a new assignment is unapplied or a process still uses an older bundle.

To revert, assign a lower published revision using `"rollback":true` and the current assignment version, then load that bundle again. Every assignment advances the generation, including a rollback to the same artifact used previously. Previous tickets and handoffs cannot resume in that generation. Existing task sessions receive a version-change response on further operations and must start a new task. A previously issued handoff from another generation is unavailable.

## Synthetic enterprise histories

The enterprise generator accepts a bounded synthetic identity, template, IANA time zone, explicit working days, display language and event budget. Start with the [English artifact template](scenarios/enterprise-artifact-search.json), [Chinese catalog template](scenarios/enterprise-data-catalog.json) or [equipment inspection template](scenarios/enterprise-device-handoff.json). To change the schedule, set the first date to a listed working day and keep the placement expiry between the end of the calendar and one year after it. For active deployments, the ordinary placement expiry limits also apply.

```sh
sahara scenario synthesize --input docs/scenarios/enterprise-artifact-search.json --revision 1 > enterprise.json
sahara scenario preview --spec enterprise.json
sahara scenario generate --spec enterprise.json --output enterprise-release
```

Publish and assign the generated spec with the bundle digest using the route documented above. For the enterprise examples, set HTTP `TRAP_SCENARIO_ROLE=web` and SSH `TRAP_SCENARIO_ROLE=terminal`. Keep the exact release bundle in restricted storage. History and workflow digests are deterministic for a canonical input and this generator version. Generating a second bundle intentionally issues fresh synthetic credentials and produces a different bundle digest.

The artifact and catalog histories contain synthetic shift, failed build or ingest, successful run, approval, withdrawal, reapproval and expiry events. The assigned center derives each object view at request time from the history and server clock. This keeps service restarts and replicas with a shared database from advancing separate copies of the business state. HTTP and MCP read current facts. SSH reads the latest scheduled snapshot with the configured lag bound. Recorded views retain their source event, effective time, observation and snapshot times, content digest, and deployment generation. The task timeline displays the captured business revision, status and snapshot timing. Adaptive decision-board IDs retain the same contract independently of the business revision. After the business revision moves, the client must list again before previewing. A submit denial includes equal before and after revisions.

The `device-handoff` template gives each working day a new inspection order with six revisions. Reports are missing on one in five working days, determined by the seed. Complete orders can be reviewed during two local windows, 09:00–09:04 and 10:00–12:07, excluding each end time. Even when a previous SSH snapshot shows an open window, `business.preview_allowed` reflects the current eligibility of that order. Existing session, deployment, policy and handoff checks still apply. A supplied [inventory](scenarios/enterprise-device-inventory.json) must bind a service or record, an upstream report source and a readable backup. The record needs separate inspector and reviewer roles, each with its own metadata permission. See the [inspection walkthrough](scenario-management.zh-CN.md#设备检修交接).

The bounded schedule requires a new published scenario revision before its horizon when continued activity is desired. After the horizon the view reports unavailable. There is no background writer or model in the compiler or runtime path. A calendar can be replayed offline from its frozen events, and no organization records, credentials or external network access are needed to compile it. Dates, clocks and time zones describe synthetic schedules. Operators still provision and isolate the nodes using the existing installation process.

Administrators can inspect an issuance using `GET /api/v1/workflow-handoffs/{event_id}`. Send `POST /api/v1/workflow-handoffs/{event_id}/revoke` to revoke an unexpired, unused reference. Use the issuance event UUID from the task timeline. Revocation and redemption share the same database transaction boundary, and repeating a revocation returns the original timestamp. Visitors receive the same conflict as any unavailable reference. The retained task timeline identifies a known rejection as revoked or expired, while the administrative response and audit record contain no redeemable reference. Schema 19 adds the revocation records without rewriting issuance history. Restore a pre-upgrade database backup if rolling the control binary back to one that supports only schema 18.

### Rollout and rollback checklist

1. Choose a distinct `site` for each synthetic enterprise that should have independent object IDs. Use a lower-case DNS label for the site and an RFC 3339 placement expiry. Use the same site and template with a new release revision when publishing an updated history for the same enterprise.
2. Preserve the input, generated spec, workflow digest and original verified bundle together. Run `sahara scenario-verify --bundle enterprise-release/bundle.json --gateway enterprise-release/gateway.json` before assigning the digest.
3. Start with one assigned node. On the relevant protocol processes enable `TRAP_HTTP_JOB_ENABLED`, `TRAP_SSH_JOB_ENABLED`, `TRAP_MCP_ENABLED` and `TRAP_WORKFLOW_CHAIN_ENABLED`. Configure the published SSH address and MCP URL for that isolated network. The `.invalid` names in a generated spec are reserved synthetic destinations, and do not become listener addresses.
4. Wait for the node's authenticated load reports and verify protocol readiness separately. Run a test through the published service addresses. On the timeline, compare the offered HTTP revision, SSH snapshot time and MCP receipt's effective time. Check that an independent SSH session gets its own ticket and that a denied submit leaves equal revisions. If a destination is unavailable, keep the reported evidence gap.
5. Assign the verified release to the intended production cohort using each current assignment version. To roll back, assign the earlier frozen bundle with the rollback flag and load it again. The earlier business facts can reappear under a new deployment generation. Open a fresh workflow to verify rollback, since old tickets and handoffs remain invalid.

### 中文部署备注

合成制品与数据目录使用同一时区规则和业务修订机制，各站点通过 `site` 隔离业务对象。生产灰度先分配到一台节点，核对节点回报的包摘要和 HTTP、SSH、MCP 的实际就绪情况，再逐节点拓展。实际发布包和工作流摘要须一并留存。切换或回滚都会增加部署代次，验收时应从新工单开始。调查界面的业务生效时间和 SSH 快照时间使用 UTC。自动合成只使用显式输入，不导入企业真实记录或调用外部模型。超出日历范围后视图显示不可用，持续运行需要发布下一期日历。

To review and freeze pseudonymous asset, role and dependency relationships into a synthetic enterprise release, see the [offline world inventory workflow](world-inventory.md).
