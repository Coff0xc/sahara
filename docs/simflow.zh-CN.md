# 续办合成订单

默认情况下，每个 HTTP 会话、MCP 会话和虚拟 SSH 连接各有一份临时业务记录。同一 IP 不会合并记录。工作区共享合成订单、库存、历史和回执，也保存[多行业演练](bizsim.zh-CN.md)中已办理的业务。各入口继续执行原有的访问、暂停与证据检查。

## 在隔离演练中启用

按[同机合成业务续办配置](configuration.md#同机合成业务续办)为 `serve sensor` 和 `serve terminal` 设置相同的私有目录、企业站点绑定、演练站点和代次。HTTP 需要已分配 `fulfillment-orders` 或 `fulfillment-reservations` 服务。MCP 另需 `TRAP_MCP_ENABLED=true`。启用账本不会自动分配服务或启用 MCP。SQLite 仅限同机使用。若多台主机需要共用同一账本，按 [PostgreSQL 续办配置](simflow-postgres.zh-CN.md)为各端配置同一个专用数据库和模式。

## 新建、续办与解除

`workspace_create` 新建空工作区并绑定当前会话，原临时订单留在原会话。系统只在创建成功时返回一次随机续办码。请由演练参与者私下保管，仅在有效期内通过 `workspace_open` 显式续办。不要把码放进 URL、命令行参数、模型上下文或日志。它不能用于登录，也不改变角色权限。

| 入口 | 操作 |
| --- | --- |
| HTTP | 在 `/fulfillment/v1/orders` 或 `/fulfillment/v1/reservations` 打开业务页。接口先 GET `?action=list` 建立 Cookie，再同源 POST JSON，字段为 `action`，打开时另传 `resume_code`。建议带上最新的 `workspace_version`，切换后重新读取。创建成功从响应的 `resume_code` 取码。 |
| MCP | 在 `/mcp` 完成初始化，调用 `fulfillment_workspace_create`、`fulfillment_workspace_open` 或 `fulfillment_workspace_leave`，`arguments` 均为 `{}`。仅由私有客户端从 `result._meta["sahara.local/resume_code"]` 取码，续办放入 `params._meta` 的同名字段。客户端必须将该字段与模型隔离。 |
| 虚拟 SSH | `orderctl workspace_create` 返回一次续办码。在交互式 shell 输入 `orderctl workspace_open`，等独立无回显提示后再输入码。用 `orderctl workspace_leave` 解除。 |

`workspace_leave` 仅解除当前会话的绑定，返回原临时空间，不删除共享订单。换空间前要先解除。创建回执丢失后，系统无法重新显示原码。HTTP 查询时同时看响应体中的 `status` 和 `workspace_shared`，SSH 可用 `orderctl list` 查看绑定。MCP 如尚未写入业务，可先调用 `fulfillment_workspace_leave`，确认解除或收到 `workspace_detached` 后再新建。过期后须显式解除。重启后需建立新协议会话并重新续办，临时数据不会随账本恢复。

## 复现一笔订单

在仓库根目录运行 `go test ./internal/terminal -run '^TestSimFlowCrossProtocolRestart$' -count=1 -v`。测试使用临时私有目录、两个独立运行时、HTTP/MCP 处理器和回环虚拟 SSH 服务。测试控制端只下发模拟服务并确认事件。

| 入口 | 操作 | 预期 |
| --- | --- | --- |
| HTTP | 新建工作区，创建 5 件 SKU-1001 | ORD-0001，版本 1 |
| MCP | 续办，确认后全量发运 | 版本 3，在途 5 件 |
| SSH | 续办，分批签收 2 件和 1 件，退回余下 2 件，按实收结算 | 版本 7，3 × 1299 = 3897 分，可用库存 21 件 |
| 关闭两个运行时后重开 | 异站点或异代次续办失败。原站点和代次续办后，HTTP 原样重放 SSH 的第一次签收 | 返回版本 4 的原回执，当前订单仍为版本 7，历史共 7 条 |

新动作 `dispatch`、`receive`、`return`、`settle`、维护工单的 `start` 与 `complete` 均需订单 ID、当前版本和请求号。只有签收要提供本批数量。遇到提交结果不明时，用原请求号及原参数重试业务写入。查询当前结果以最新 `list` 为准。控制台的预检事件不能证明最终提交成功。

## 容量与期限

每个 SQLite 库或 PostgreSQL 专用模式最多 512 个有效工作区，创建后固定有效 24 小时，访问不续期。账本只保存续办码和请求号的摘要。合成订单和历史以明文保存在私有数据库中，切勿输入真实业务数据。每个工作区最多 32 笔订单，保留最近 64 条操作历史。常规回执上限为 128，部分失败也会占用额度。每单另留一次成功取消、结算或完工的回执。常规剩余额度 `receipts_remaining` 含履约预留的 `receipts_reserved`。未预留的常规额度少于 4 个时停止接收新订单。遇到 `receipt_limit`，刷新 `list`，按最新 `next_actions` 和 `receive_min` 继续。余量紧张时可能只能全收或退回全部在途余量。已有回执仍可按原请求重放。
