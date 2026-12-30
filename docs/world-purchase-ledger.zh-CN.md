# 本地合成采购世界账本

`sahara world ledger` 在独立私有 SQLite 数据库中维护合成的采购单、仓库库存、预算、参与者权限和逻辑时钟。它提供真实的正常业务状态转换、独立授权客户端、持久事务、幂等回执及历史复算。当前是本地采购领域内核的一个可运行入口，不代表已经接入全部协议、形成完整的行业资源包或通过高交互资源验收。

## 建立私有合成世界

通过 `sahara private-dir create --dir ABS_NEW_DIR` 创建独立的工作目录。下例是 `spec.json`，所有组织名称、身份、记录和数量均为虚构数据。货币为人民币分，库存单位为整数，时间用 UTC Unix 秒表示。

```json
{
  "version": 1,
  "world_id": "world-paperco",
  "site": "paperco",
  "clock_unix_seconds": 1800000000,
  "budget_cents": 100000,
  "items": [{"id":"item-notebook","on_hand_units":50,"unit_cents":125}],
  "actors": [
    {"id":"actor-buyer","role":"buyer"},
    {"id":"actor-finance","role":"finance"},
    {"id":"actor-warehouse","role":"warehouse"},
    {"id":"actor-scheduler","role":"scheduler"},
    {"id":"actor-admin","role":"administrator"},
    {"id":"actor-auditor","role":"auditor"}
  ]
}
```

在该私有目录内为每个参与者分别生成 32 字节随机值，用无填充的 Base64URL 编码保存。`tokens.json` 是以参与者 ID 为键、随机值为值的 JSON 对象。单角色凭证文件包含 `actor` 和 `token` 两个字段，供授权本地客户端读入。初始化只保存凭证哈希，领域快照、事件和验证结果不会包含凭证或凭证哈希。Unix 下应使用 `umask 077`，Windows 下使用私有 ACL 目录。切勿在命令行传递凭证明文、使用正式身份凭证或上传这些本地文件。

在工作目录执行以下命令。`state` 必须为空闲的私有本地目录，初始化不会覆盖既有数据库，也不会把数据插入中心控制库。

```text
sahara world ledger init --state-dir state --spec spec.json --tokens tokens.json
sahara world ledger snapshot --state-dir state --credential buyer.json
```

## 普通业务客户端

每个业务命令包括唯一的 `cmd-` 开头 ID、操作类型和当前世界版本。订单操作还要带对应的对象版本。以 `draft.json` 为例：

```json
{
  "id":"cmd-draft-notebook",
  "action":"draft",
  "expected_world_revision":0,
  "order_id":"order-notebook",
  "item_id":"item-notebook",
  "units":4,
  "deadline_unix_seconds":1800003600
}
```

```text
sahara world ledger preview --state-dir state --credential buyer.json --command draft.json
sahara world ledger apply --state-dir state --credential buyer.json --command draft.json
sahara world ledger snapshot --state-dir state --credential finance.json
```

预览只返回该参与者在当前版本上的预计领域结果和摘要，使用与真实事务相同的角色检查、状态机及约束。预览不改变数据库、预留资源、记录事件或保证后续执行成功。正常业务执行须另行提交 `apply`，实际执行时再次检查版本、身份及约束。

后续提交的命令需要读取当前状态，依次使用对应的角色凭证和实际版本。合法各路径的状态与资源条件如下。

| 操作 | 角色 | 状态与资源变化 |
| --- | --- | --- |
| `draft` | 采购人 | 创建唯一草稿，锁定该笔采购的商品价格 |
| `submit` | 原采购人 | 草稿转待审批 |
| `approve` | 财务 | 校验可用预算并保留金额 |
| `reject` | 财务 | 待审批单进入拒绝终态 |
| `allocate` | 仓库 | 已审批单按实有可用库存预留数量 |
| `receive` | 仓库 | 已分配单入收货终态，消耗对应库存和保留金额 |
| `cancel` | 草稿或待审批由原采购人，审批后由财务，分配后由仓库 | 撤销未完成采购并返还已预留资源 |
| `advance-clock` | 合成调度员 | 通过 `advance_to_unix_seconds` 单调推进世界时钟，以稳定订单 ID 顺序过期未完成单据并释放相关资源 |
| `revoke-actor` | 合成管理员 | 通过 `target_actor` 撤销其他参与者，随后拒绝其读写和重试 |

`submit`、`approve`、`reject`、`allocate`、`receive`、`cancel` 命令使用 `order_id` 和 `expected_order_revision`。时钟及撤销命令不含订单字段。每次成功事务推进世界版本；涉及订单状态改变时推进订单版本。预算不足、库存不足、版本冲突、终态重入、非本人提交和越权都会拒绝并保持业务状态与事件条数不变。原参与者在授权仍有效时以完全相同的 ID 与命令重试会得到最初的回执，重用 ID 更改命令则拒绝。

## 本地正常业务 HTTP 客户端

同一合成世界可通过实际本地 HTTP 服务支持多个授权客户端和连接重建。服务端只接受明确的 `127.0.0.1` 或 `::1` 字面量及端口，端口 `0` 表示由本机分配。不会开启外部监听、代理或浏览器跨站接口。启动时返回 JSON，包含实际的 `address`。

```text
sahara world ledger serve --state-dir state --bind 127.0.0.1:0
```

保持服务运行，在另一个本机 PowerShell 窗口使用已授权角色凭证。将 `$endpoint` 设为启动回执的实际地址，从私有凭证文件读取角色 ID 和 token，切勿将 token 写入 URL、共享日志或命令参数明文。

```powershell
$credential = Get-Content -LiteralPath 'buyer.json' -Raw | ConvertFrom-Json
$headers = @{'Authorization' = "Bearer $($credential.token)"; 'X-World-Actor' = $credential.actor}
Invoke-RestMethod -Uri "http://$endpoint/v1/snapshot" -Headers $headers
Invoke-RestMethod -Uri "http://$endpoint/v1/preview" -Headers $headers -Method Post -ContentType 'application/json' -InFile 'draft.json'
Invoke-RestMethod -Uri "http://$endpoint/v1/apply" -Headers $headers -Method Post -ContentType 'application/json' -InFile 'draft.json'
```

每次 HTTP 请求均需凭证，不存在跨连接的隐含授权。`expected_world_revision` 在命令中必须显式出现，创世版本也不例外。仅允许精确的 JSON 字段和类型，拒绝重复、未知、大小写别名及 `null` 字段。请求体最多 8 KiB，服务有限额、连接超时和身份校验。Host 必须匹配实际绑定地址端口，拒绝 Origin、Referer 和跨站代理头，响应不暴露底层数据库错误或凭证。

| HTTP 入口 | 方法 | 能力 |
| --- | --- | --- |
| `/v1/snapshot` | GET | 当前授权领域状态 |
| `/v1/preview` | POST | 执行只读领域候选检查 |
| `/v1/apply` | POST | 独立认证并实际提交正常领域命令 |
| `/v1/history?after=0&limit=100` | GET | 审计及管理员按事件序号分页查阅 |
| `/v1/verify` | GET | 审计及管理员复算全部当前历史 |

业务返回 `403` 表示不具备权限，`409` 表示版本或命令冲突，`422` 表示领域条件拒绝。缺少有效格式的凭证返回 `401`，非法请求格式返回 `400`，过大的请求体返回 `413`。并发客户端争用同一版本时只有一个提交生效；并发精确重试只产生一个事件，各客户端均取得原始回执。关闭连接及重新连接后仍读取同一 SQLite 权威状态。停止服务后可用原有 CLI 重新打开数据库验证，不生成额外状态副本。

## 查阅与复算

```text
sahara world ledger history --state-dir state --credential auditor.json --after 0 --limit 100
sahara world ledger verify --state-dir state --credential auditor.json
```

审计及管理员角色可按事件序号查阅历史或完整验证。每个事件绑定调用者、命令、实际业务有效时间、真实观察时间、原状态和新状态摘要、前一事件摘要和改变的订单标识；事件和实际状态在同一事务提交。复算从规范化创世数据开始，按事件序列再次执行领域规则，并由独立的资源不变量核对实际库存和预算余额。已存在的数据库文件关闭并重新读取不需要再次初始化，历史和状态仍以该数据库为权威。

摘要链用于发现本地完整性异常，不构成独立签名或对操作系统私有目录所有者的防篡改证明。SQLite 禁止可信 schema 执行，按精确的账本三张表及隐式索引进行布局核验，出现额外触发器、未知表、额外索引或布局修改时拒绝打开及正常事务。当前状态、身份和事件容量有明确限制，事件到达上限时继续发起写命令会被拒绝。完整的正式备份恢复、独立领域专家评审、实际隔离宿主及跨协议运行尚需对应验收，不能将本入口计为新增高交互资源。

## 本地验收命令

```text
go test ./internal/world -run '^TestLedger' -count=1 -v
go test ./internal/app -run '^(TestWorldLedgerCLI|TestWorldLedgerServeCLI|TestWorldCommandsReviewImportAndVerifyBundle)$' -count=1 -v
```

验收检查真实持久数据库的三类不同正常流程、两种资源约束、取消和合成时间推进、访问权限、命令重试与冲突、独立连接并发、重新打开世界、候选预览无写入、历史损坏和 schema 漂移拒绝、实际回环 HTTP 客户端并发及重连、错误 Host 或跨站请求拒绝、停止 HTTP 后从 CLI 独立复算以及旧 `world preview/import/diff` 入口兼容性。

## AI 辅助业务候选

在本机已配置获准的模型服务后，可通过购买、财务或仓储角色的私有凭证，提交仅含合成业务信息的目标，获取单条待审查的领域命令。

```text
sahara world ledger advise --state-dir state --credential buyer.json --goal "Draft a purchase for three units of item 1" --endpoint http://127.0.0.1:8080/v1/chat/completions --model LOCAL --timeout 5s
```

模型接收当前角色的业务上下文、编号化资源、数量及逻辑时间。凭证和本地账本标识不会自动传给模型，目标中检测到当前凭证或已知本地标识时直接拒绝。返回内容必须符合精确的候选命令结构，并由现有领域内核以实际角色与版本执行只读预览。结果包含 `proposal`、`preview`、输入与输出摘要、实际报告的用量以及用量状态。业务约束不满足、权限不足、版本变化或模型响应非法时拒绝候选。

操作员独立审查后可将 `proposal` 保存为命令 JSON，并通过 `world ledger apply` 提交。提交会重新核验权限、领域条件和版本。候选生成及预览均不提交状态或历史事件。

`go test ./internal/app -run '^TestWorldLedgerAdviceCLI$' -count=1 -v` 使用实际回环 HTTP 夹具验证模型调用、权限、版本竞态、输入限制、预览无写入及人工提交的状态等价性。真实模型的质量、成本和长期稳定性需要在获准的实际模型环境中另外验收。
