# 告警通知策略与独立审批

控制台进入「诱饵」→「告警通知」。默认没有外送目标。只有站点管理员可以提交、修改、撤销或预览，独立审批员用自己的账号核准或驳回。兼容配置仍可使用单独审批令牌。本功能只管理通知队列，不改变告警级别、证据、来源处置或节点行为。

## 先做一次离线演练

```sh
sahara notification-preview --sample | sahara notification-preview
```

前一条命令生成一份策略样例，后一条从标准输入读取单个 UTF-8 JSON 对象，最大 4096 字节。策略字段名区分大小写，拒绝别名、重复成员、额外字段及字段值 `null`。无需站点目录、密钥或接收地址。可修改样例后重试。

```json
{
  "template": "webhook",
  "kinds": ["alert.raised", "agent.assessment", "decoy.hit"],
  "minimum_severity": "high",
  "minimum_agent_risk": 70,
  "window_seconds": 60
}
```

控制台「预览模拟事件」及管理员 `POST /api/v1/connectors/preview` 使用同一份输入。服务端只接收策略，拒绝额外字段，不读取真实告警，不排队，不访问网络。API 成功前写入预览审计，记录模板、类别数量和样例数量。

预览固定模拟中危、高危、35 分、70 分、100 分和蜜标命中六种情况，每种同时出现两次。以上示例预计合并后入队 4 条。`samples[].outcome` 给出原因，`queued` 是该组预计入队数量，`example` 仅在需要发送时显示。实际投递还受审批状态、积压、限频、时间边界及接收端响应影响。

## 筛选与合并

| 参数 | 可选范围 | 行为 |
| --- | --- | --- |
| `kinds` | 以上三个类别的非空子集，不可重复 | 未选择的类别记入 `filtered_kind` |
| `minimum_severity` | `medium` 或 `high` | 只作用于已生成的 `alert.raised` 通知 |
| `minimum_agent_risk` | 35 至 100 的整数 | 只作用于已生成的 `agent.assessment` 通知，等于门槛会通过 |
| `window_seconds` | 0、30、60、300、900 | 0 逐条投递，其他按 UTC 整段时间合并 |
| `mute_from`、`mute_until` | 同时省略，或填写 Unix 秒数 | 开始时刻包含在内，结束时刻恢复。最多 7 天，可提前 30 天安排。界面按浏览器时区输入和显示 |

先检查类别，再检查门槛，最后检查静默。静默期间的新通知只计数，不会事后补发。审核时已过期的静默配置需要重新提交。已经入队的投递、重试和更正消息不受后来进入静默时间段影响。

同一连接器同一版本内，告警按传感器和级别、Agent 按节点和决策及分数、蜜标按节点和诱饵及代次合并。不同主体可能落入同一组，不能据此认定同一来源。首条事件提供代表编号和时间，每个窗口结束后才允许发送，首次领取时冻结。需要即时通知或逐条下游关联时选 0。重复提交同一事件编号不会新增投递或增加分组计数。每次命中筛选、静默、合并或容量上限仍保留原始通知事件，数据照常受站点留存策略管理。

## 提交、审批、更新和撤销

接收方可先在本机运行 `sahara notification-fingerprint webhook`。用 `slack`、`teams_card` 或 `wecom` 替换末尾模板即可核对其他受支持的格式。按提示在隐藏输入的终端中填写原始 HTTPS 地址，企业微信只填 key。不要将地址放到命令行参数里。需要自动核对时仅在受保护的非交互管道中追加 `--stdin`，输入一行，可带 LF 或 CRLF 结尾。命令拒绝普通文件重定向和非管道设备。程序离线计算完整地址的 SHA-256，不发起 DNS 查询或网络请求。请通过独立渠道传递摘要和用途，审批时逐位比对。

1. 管理员选择模板和筛选条件，用预览检查风险边界。名称仅填公开的用途说明。完整 HTTPS 地址禁止用户名、口令、查询参数和片段。完整路径和签名密钥只在提交时输入。请使用受信的控制台连接。
2. `PUT /api/v1/connectors/{UUID}` 提交 `label`、`url`、`secret`、`policy` 和 `expected_version`。创建时版本为 0，更新时使用 `GET /api/v1/connectors` 返回的当前版本。最多 20 个连接器，已撤销项可编辑并重新审批。
3. 由另一名审批员在「待我审批」核对主机、完整地址原文的 SHA-256 指纹、格式、门槛、合并周期和静默时段。通过可信渠道独立核对指纹。`GET /api/v1/approvals` 显示待审版本，`POST /api/v1/approvals/connectors/{UUID}/approve` 或 `reject` 需提交仅含 `expected_version` 的 JSON。只有批准之后产生的新事件才会入队。
4. 修改立即停用旧版本并取消尚未完成的旧投递，需重新填写完整地址与适用的密钥。审批前存在通知空档。`POST /api/v1/connectors/{UUID}/revoke` 按版本停止后续通知。版本冲突返回 409，请刷新核对，勿自动覆盖。已在传输的消息和已送达的副本可能仍在接收端。
5. 死信重放依旧需要独立批准。发出后撤回会额外发送更正通知，并不能证明对方删除了信息。接收端已经收到请求但回执丢失时可能重复发送。签名接收端请用 `Idempotency-Key` 去重。

## 接收格式与边界

- `webhook` 为签名摘要 v2。`data` 只含告警级别、Agent 分数或空的蜜标摘要。顶层含事件编号、类别、产生时间和版本，合并时另有 `aggregation` 计数及时间范围。更正事件 `event.retracted` 通过原事件与投递编号建立联系。地址和密钥均不在正文中。
- `slack` 仅支持 `hooks.slack.com` 的标准 Incoming Webhook 路径。`secret` 留空。发送单个固定文本字段，只带类型、脱敏后的风险、UTC 时间、短编号及可选合并计数。无用户文本、签名头或原始编号。要求 HTTP 200 且正文去除边界空白后为 `ok`，异常 2xx、传输中断和进程退出后未确认的投递转入死信。先按短编号核查是否已送达，再申请重放。撤回会发送带同一短编号的更正消息。详见 [Slack Incoming Webhooks 官方文档](https://docs.slack.dev/messaging/sending-messages-using-incoming-webhooks/)。
- `teams_card` 为签名 HTTPS 网关提供 Teams Adaptive Card 1.2 消息，只有一个文本块。由接收网关负责验证签名、租户权限和后续路由。2xx 表示网关接收，Teams 实际呈现与租户认证均未联调。详见 [Microsoft Teams 连接器消息格式](https://learn.microsoft.com/en-us/connectors/teams/#when-a-teams-webhook-request-is-received)。
- `email` 使用[私有邮件中继](notification-mail.zh-CN.md)。管理员只能引用已有配置指纹，收发邮箱和登录资料不经浏览器。上述 HTTPS 地址与密钥输入要求不适用于邮件。
- `ticket` 和 `soar` 使用[版本化的工单与 SOAR 交接](notification-handoff.zh-CN.md)。只允许引用私有配置指纹。请求签名还绑定单次挑战，必须取得有效的接收方签名回执才能确认收到。实际处置状态由对方核查。
- `wecom` 使用[企业微信群机器人](notification-wecom.zh-CN.md)。每个中心只配置一个，`url` 留空，只在 `secret` 输入机器人 key。固定目标主机，无法核实接收时转入人工复核。
- Teams 租户直接授权与交互卡片均未提供。通用 HTTPS 地址仍禁止查询参数。

通用和卡片网关均要求 32 至 256 字节的 HMAC 密钥。用接收的时间戳头 `X-Sahara-Timestamp`、`Idempotency-Key` 和原始请求正文按顺序以单个英文句点分隔，校验 `X-Sahara-Signature` 中带 `sha256=` 前缀的小写十六进制 HMAC-SHA256。接收端自行校验时间和幂等键。通用和卡片网关保留 `X-Sahara-Event-ID`。HTTPS 模板沿用原有地址验证、禁重定向、重试、限频和队列容量约束。出站隔离环境不会自动获得联网权限。

## 兼容性、审计与验收

未传 `policy` 的旧 API 保留 [v1 消息和蜜标合并规则](siem-export.md)。列表与审批响应的 `url` 只返回主机及端口。历史库中的明文 URL 路径不会自动清除，`legacy_storage` 标记这类配置，建议在安排好通知空档后重新提交，并按站点要求处理旧备份。新写入使用现有列存放公开描述及分版本密封配置，绑定连接器 ID、版本、完整地址和策略。旧二进制无法向这种配置发出请求，不能在共享库上混跑新旧投递器。回退前恢复匹配版本的备份并核对队列。

`outcomes` 是每个连接器跨版本累计的筛选、合并、容量等计数。`sahara_notification_suppressed_total` 按固定原因划分未选类别、低于门槛、静默和配置异常。`sahara_notification_aggregated_total` 统计合并掉的额外事件数。多条分组首次领取时单独写入 `notification_group_frozen` 审计，保留版本、投递 ID、总数及合并数。提交和审批审计含目的地指纹和策略字段，不包含完整地址、响应正文和密钥。

### 投递领取、实际回执及恢复

领取事务在取得 SQLite 写入权之后读取本机时钟，登记当前连接器版本、30 秒租约及实际分钟配额，并写入签名 `notification_claimed` 回执后才允许发送。`lease_sha256` 可关联后续审计，原工作者令牌不对 API 或界面公开。时钟回退时保留已登记的较新分钟配额。通知发送前读取当前状态、连接器版本及领取令牌，已明确过期或失去权限的领取不会发起外送，请求上下文还受剩余租约时间限制。

连接器修改、审批和撤回在独立的实际写入事务中校验版本与权限，不等待该进程已有的网络请求完成。策略静默时间在取得写入权后再次校验。已交给网络的消息可能仍由接收端处理，既有撤回和后续接收方核查规则保持有效。

已明确尚未启动发送且领取令牌仍属当前行时，`notification_claim_released` 回执说明原因，释放此次尝试预约并安排再次领取。已扣减的限频名额保守保留。进程异常退出而无此回执时，不能确认是否已发送，仍适用各渠道原有的幂等重试或人工复核机制。`Retry-After` 从实际收到响应后的观察时间计算，上限一小时。

接收结果与原投递状态在同一写事务内结算，并用 `notification_attempt` 审计关联领取摘要、连接器版本、观察时间和是否进入发送路径。所有渠道在调用方取消后可使用独立的两秒结算预算保存已取得的结果。已被取消、撤回或其他工作者接管的旧领取，其实际已取得的结果记录为 `notification_attempt_superseded`，含当前行状态与观察到的结果，签名交接还保留已验证的回执摘要。这种观察不会覆盖现行投递状态，也不会重复计入成功交付、失败或重试。网络发送和数据库事务之间仍存在接收方已处理但回执未持久化的可能，因此签名接收端仍须按原幂等键去重，非幂等渠道仍需独立核查后审批重放。

`GET /api/v1/deliveries` 和运营工作台在 `sending` 行显示 `lease` 中读取时的有效、过期或无法核实状态、可核对的截止时间及摘要。租约行表示本地领取记录；对方是否接收以及工作者是否仍运行须结合持久回执独立核查。

```sh
go test ./internal/notify
go test ./internal/store ./internal/control ./internal/app -run 'Test(Notification|Connector|Delivery)'
```

设置 `SAHARA_UI_PYTHON` 指向安装 Playwright 的 Python，`SAHARA_UI_CHROMIUM` 指向本机 Chrome，可启用 `TestNotificationPolicyBrowser` 和 `TestNotificationLeaseBrowser`。测试在临时站点使用合成数据，生产传输拒绝回环地址，只有测试专用传输连接本机 TLS 接收端。未向第三方平台投递，未验证真实网络连通性或投递服务等级。
