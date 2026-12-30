# 本地合成印制品订单和批次账本

本应用提供虚构纸张印制品的订单申请、批准、物料预约、虚拟工位排程、批次记账、质量评审、返工补产和交付记录。工位与物料仅是软件中的有限资源，不连接或控制真实生产设备、印刷参数、工业系统、运输、支付或客户数据。

## 创建本机合成生产世界

以下 `spec.json` 定义纸张张数、每件产品的固定耗料和模拟用时、虚拟格式和虚拟工位指定操作员。耗料单位是整数张，用时为整数分钟，时间为 UTC Unix 秒。

```json
{
  "version":1,"world_id":"world-printing","site":"synthetic-printing","clock_unix_seconds":1800000000,
  "materials":[{"id":"material-paper","sheets":100}],
  "products":[{"id":"product-paper","material_id":"material-paper","line_class":"format-a","sheets_per_unit":2,"minutes_per_unit":2}],
  "lines":[{"id":"line-a","class":"format-a","operator_id":"actor-operator"}],
  "actors":[{"id":"actor-customer","role":"customer"},{"id":"actor-planner","role":"planner"},{"id":"actor-operator","role":"operator"},{"id":"actor-quality","role":"quality"},{"id":"actor-dispatch","role":"dispatch"},{"id":"actor-scheduler","role":"scheduler"},{"id":"actor-administrator","role":"administrator"},{"id":"actor-auditor","role":"auditor"}]
}
```

这些操作员不是现实设备工作人员。每个虚构身份独立生成随机 32 字节令牌，以无填充 base64url 保存。`tokens.json` 将 actor ID 映射至令牌；角色凭证文件内容为 `{"actor":"actor-customer","token":"<生成值>"}`。凭证和 SQLite 权威文件全部存放在私有本机目录，业务输出不含令牌及其哈希。

```text
sahara world print init --state-dir state --spec spec.json --tokens tokens.json
sahara world print snapshot --state-dir state --credential auditor.json
```

本应用具有独立的 `printing-ledger.db` 和 SQLite 应用标识，不覆盖原状态，也不能从其他领域的同布局数据库错误打开。各领域仍复用共享事务、权限、历史复算和实际回环服务。

## 批次、物料和质量约束

| 动作 | 业务状态与授权 |
| --- | --- |
| `request` | customer 提交本人订单、产品和整数需求量，给定未来截止时间 |
| `approve` / `decline` | planner 批准或拒绝申请，批准为生产排程提供业务前置条件 |
| `schedule-batch` | planner 指定新批次、兼容虚拟工位、产量及开始时点；校验订单尚欠的合格数量、未结束批次占用量、纸张可用量、工位及指定操作员时段互斥。预约原纸而不消耗 |
| `start-batch` | 仅该虚拟工位的活动 operator 在实际预约开始时点启动批次；原纸预约转实际消耗，记录正在占用的批次 |
| `finish-batch` | operator 在实际预约结束时点登记作业结束，释放虚拟工位，批次转 awaiting_quality |
| `inspect` | 独立 quality 角色记录合格品整数数量（零亦有效），其余为检验废品；订单累计合格量，剩余需求可由后续批次补产 |
| `deliver` | dispatch 在累计合格品等于订单需求后完成虚构交付，登记实际交付数量 |
| `cancel-batch` | planner 取消尚未开工的批次，释放物料及虚拟工位预约 |
| `cancel-order` | customer 仅可取消本人的未批准订单；planner 可取消未运行且无待检批次的订单，并释放尚未开工预约，已验收的合格品留在未交付订单历史中 |
| `advance-clock` | scheduler 单调推进时间；错过开始时点的预约释放，跨过结束时点的运行批次中断并将已消耗的全批投入计为废弃。订单截止时未交付订单过期，未完成的批次释放预约或登记已消耗的未检废弃材料 |
| `revoke-actor` | administrator 撤销另一身份；operator 失效时其未开工预约释放，进行中批次终止并登记已投入材料的废弃量，不能再登入或重试 |

虚拟预约采用半开区间。相邻时段可预约，但下一批开始前同一操作员必须实际完成上一批，跨工位也不能同时运行。每批总用时按产品的 `minutes_per_unit` 与预约件数确定，至少为一分钟，至多 480 分钟，结束严格早于订单截止时点。

独立材料余额来自实际批次，不由客户指定：物料在排程时增加 reserved，开始时减少 reserved、减少 on_hand 并增加 consumed。质检拒绝的件数及中断、到期的已投入未检件数计为 waste。验收后的合格数量以订单累计、交付和保留历史表示，原纸不会由于产量拒绝、取消或结算而自动恢复。在当前模型中材料初始库存有限，没有外部材料采购或补货操作。

以下正常订单命令可写入 `request.json`。

```json
{"id":"cmd-first","action":"request","expected_world_revision":0,"order_id":"order-first","product_id":"product-paper","units":10,"deadline_unix_seconds":1800007200}
```

```text
sahara world print preview --state-dir state --credential customer.json --command request.json
sahara world print apply --state-dir state --credential customer.json --command request.json
```

每条命令需独立 `cmd-` ID 和当前 `expected_world_revision`。现存订单操作带 `order_id`、`expected_order_revision`，排程另有 `batch_id`、`line_id`、`units`、`start_unix_seconds`；修改现存批次带 `batch_id`、`expected_batch_revision`，质检另带 `accepted_units`（明确数值，包括 0）。时钟推进带 `advance_to_unix_seconds`，身份撤销带 `target_actor`。订单对象的 revision 在订单状态、合格数量和交付记录实际发生变化时推进；批次用独立 revision，所有成功事务推进共同世界 revision。

预览使用真正的事务授权和规则计算预计变化，不创建事件或写入数据。实际提交重新校验，并将业务状态和对应事件同时持久化；原身份、原命令和 ID 的精确重试返回原回执。拒绝重复键、未知键、大小写异名、`null` 及不属于动作的额外字段（即使值为零）。

## 真实本机 HTTP 与客户可见范围

```text
sahara world print serve --state-dir state --bind 127.0.0.1:0
```

就绪回执包含实际字面回环地址及 `mode=local_synthetic_printing`。真实 HTTP 和 CLI 共用同一事务权威，服务只接受 `127.0.0.1` 或 `::1` 字面回环及授权凭证，在每次请求检查来源、Host、内容类型、大小和跨站边界。

| 路由 | 方法 |
| --- | --- |
| `/v1/snapshot` | GET |
| `/v1/preview` | POST |
| `/v1/apply` | POST |
| `/v1/history?after=0&limit=100` | GET，审计员或管理员 |
| `/v1/verify` | GET，审计员或管理员 |

所有请求携带 `X-World-Actor` 与 `Authorization: Bearer ...`。客户 Snapshot 及 Preview.NextState 仅显示自身虚构身份、本人订单和公开产品记录；实际库存、虚拟工位和人员分配、内部批次及质检记录不显示。客户尝试其他或不存在订单的修改统一拒绝。运营和审计角色保留完整虚构业务视图。

预览和事件的前后 SHA-256 摘要绑定完整权威状态，即使实际返回的是角色最小投影视图。独立回放从规范化 genesis 执行每条命令，校验真实顺序、角色、逻辑时间和事件摘要，并独立重建历史的纸张预约和实际消耗、虚拟工位及操作员占用、订单累计合格和交付状态。

```text
sahara world print history --state-dir state --credential auditor.json --after 0 --limit 100
sahara world print verify --state-dir state --credential auditor.json
```

## 实施验证边界

```text
go test ./internal/world -run '^TestPrinting' -count=1 -v
go test ./internal/app -run '^TestWorldPrintCLI$' -count=1 -v
```

实际本地验收覆盖预约和原纸实际消耗、部分合格/零合格、不同批次补产直至交付、同操作员虚拟工位冲突、材料不足、正常取消和错过预约、运行超时和待检过期的废料记录、撤销操作员后的实际释放和中断、角色最小投影、独立多连接争用、精确重试和重新打开数据库后完整复算。合成记录使用固定尺寸和用时规则，真实印制品行业规范、专业复核、现场及隔离宿主验收和完整 v3 高交互资格仍需独立核验，未将该模型计入已完整通过 v3 资格的资源数量。
