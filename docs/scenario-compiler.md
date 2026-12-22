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
