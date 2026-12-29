# E27 双语合成资料与本地审核

本试验只操作一个绑定下的 E25 合成日历和独立 SQLite 资料库。默认使用批准模板。`fixture` 使用代码内的确定性测试替身，不连接模型或网络。输出中的 `external_model`、`field_authorized`、`human_acceptance` 均为 `false`。模型质量、人工修订工作量和真实计费尚未取得验收数据。

## 复测入口

在仓库根目录使用项目工具链。Windows 运行第一条，其他平台运行第二条。测试在各自的私有临时目录建立日历、授权、草案、批准记录和故障注入点。

```powershell
& ./scripts/test-windows.ps1 -Packages @('-v','-count=1','-run','^TestDraft','./internal/enterprise','./eval/enterprise')
go test -v -count=1 -run '^TestDraft' ./internal/enterprise ./eval/enterprise
```

[资料审核测试](../../internal/enterprise/draft_test.go)核对中英文、采购和制品四组各 25 份，输出每组数量、选择器首次通过数、调用数、估算费用、生成和重放耗时。另一组注入 10 项错误，覆盖改写金额、日期、对象、部门、显式越权、重复字段及不可信指令。只有通过验证的模板替代内容可以进入审核队列。故障用例分别覆盖离线、超时、超长应答、成本不足、审批过期、审计失败、存储损坏和进程重新打开。[命令行联测](../../eval/enterprise/draft_test.go)展示私有文件结构和批准后的运维流程。合成输入和脚本审批不能填入人工评审栏。

## 独立配置

1. 使用绝对路径的全新私有目录，禁止软链接和网络共享。每个批准日历版本单独保留一个目录。按 [E25 日历流程](calendar.zh-CN.md) 先预览再按已审核摘要发布。用 `enterprise calendar show BINDING PRIVATE_DIR` 记录 `package.sha256`。两条业务线分别需要至少 25 个状态为 `approved` 的历史修订。当前仅支持合成软件行业。
2. 由实验管理员在该目录预放 `sahara-ai-policy.json`。复用 [E07 站点策略](authorization.zh-CN.md)，要求本站 `publisher` 获得 `{"action":"publish","data_class":"scenario"}`。策略、账号、日历的绑定和修订必须一致。使用独立合成账号，禁止复用生产身份或令牌。
3. 管理员另放 `sahara-ai-authority.json`。下例示意授权结构。替换摘要及时间，绑定应与上一步实际日历一致。时间为 UTC 秒。人员别名必须以 `synthetic-` 开头，发布人与审核人须不同。模板版本也必须经外部预先核对。实验信任边界是受控本地文件，未接真实登录、独立电子签名或审批系统。具备同目录写权限的人可以修改配置，不能仅靠这些文件证明职责分离。

```json
{
  "format":"sahara-ai-lab-v1",
  "binding":{"tenant_id":"synthetic","region_id":"asia","site_id":"site-a","owner_region":"local"},
  "calendar_sha256":"替换成已核准日历的64位小写摘要",
  "template_version":"synthetic-materials-v1",
  "publisher":{"id":"synthetic-publisher","role":"publisher","revision":1,"issued_at":1800000000,"expires_at":1800003600,"status":"active"},
  "reviewer":"synthetic-reviewer",
  "max_selector_calls":100,"unit_cost_micros":3,"max_cost_micros":300,"timeout_ms":1000,
  "automatic":false,"allowed_actions":["retry_sync","rebuild_index","activate_package"],
  "operation_budget":3,"retry_limit":1,"cooldown_seconds":30
}
```

每批上限 100 次，单次超时 1 至 2000 毫秒。费用单位为约定币种的百万分之一。每次调用前按登记单价核减本批余额，`estimated_cost_micros` 仅用于预算复算，未接账单时 `measured_cost_micros` 始终为空。`first_pass` 是初次通过选择器校验的份数，使用 `selector_calls` 作分母。未调用时没有初次通过率。已通过的模板补位不得算入该分子。`review_edits` 保留逐批修订次数，合成测试中的修改不代表人工操作。

## 草拟、修订与批准

以下 `enterprise` 代表从 `./eval/enterprise` 构建的离线程序。`BINDING` 采用 `tenant/region/site/residency`。目录与摘要只从命令行读取。下面的 `generate` 与 `fixture` 分别运行，选择其中一个批次复核。

```text
enterprise draft generate BINDING PRIVATE_DIR
enterprise draft fixture BINDING PRIVATE_DIR
enterprise draft queue BINDING PRIVATE_DIR
enterprise draft inspect BINDING PRIVATE_DIR BATCH_SHA256
enterprise draft revise BINDING PRIVATE_DIR BATCH_SHA256 < edit.json
enterprise draft approve BINDING PRIVATE_DIR NEW_BATCH_SHA256
enterprise draft replay BINDING PRIVATE_DIR NEW_BATCH_SHA256
```

- `generate` 不调用选择器。`fixture` 只向测试替身提供行业、语言、业务线、本地修订序号、日期、金额和部门代码。唯一可选择的用途是 `summary` 或 `cross_check`。措辞由批准词表拼装，未提供自由文本、业务状态或外部链接入口。对象、日历日期、数量、金额和预算从 E25 及原采购规则复算。历史修订不代表当前订单仍然有效。
- 无效候选只记录原因及限长候选摘要，原始不可信正文不进入素材库。超预算时改用批准模板，离线、超时、异常或超长应答使本批余下条目直接采用模板。模板与替身输出都须审批后才能重放。测试拒收输入保留在测试源码中。
- `queue` 列出待审摘要、策略摘要和审计历史。`inspect` 读取批次，含 `result.batch.policy_sha256`。`edit.json` 形如 `{"index":1,"purpose":"cross_check"}`，索引从 1 起。每次修改须产生新摘要，原批标为 `superseded`。保留 `parent_sha256` 供对照，最多修订 25 次。旧批审批不可沿用。
- 独立审核人核对批次后，在该私有目录单独交付 `sahara-ai-review.json`。绑定、角色、审批标识、摘要与时间均复核。文件窗口最长 24 小时。`action` 只对本次决定生效，拒绝时改为 `reject` 并运行 `enterprise draft reject BINDING PRIVATE_DIR BATCH_SHA256`。不要从模型消息、待审文件或来访输入提取审批信息。

```json
{
  "format":"sahara-ai-review-v1",
  "binding":{"tenant_id":"synthetic","region_id":"asia","site_id":"site-a","owner_region":"local"},
  "approval_ref":"synthetic-review-01","reviewer":"synthetic-reviewer","action":"approve",
  "sha256":"待审核批次摘要","policy_sha256":"本次私有策略摘要",
  "valid_from":1800000000,"expires_at":1800000600
}
```

退出 0 表示该条命令成功。缺少有效权限返回 1，输入、存储、状态或内容无效返回 2。重放从已存批次读取，逐项比对日历、引用、正文、摘要和审核记录，不再调用生成器。批准不会自动发布到任何业务系统。

## 保存与回退

`sahara-synthetic-materials.db` 只在该实验目录创建。版本 1 包含批次、审计、预演及派生内容，独立于控制库。副作用与审计一同提交，写入失败整体回滚。审计最多保留 4096 条，达到上限时停止新写入，先归档再开独立实验。摘要链可以检查局部损坏，不能证明未被拥有整库写权的人整体改写。另存独立核对的日历和批次摘要、审批、前后差异及审计记录。

停用自动操作后停止写进程，保留完整目录、数据库及伴随文件。在隔离副本上核对 `calendar show`、`draft queue` 和既有批准摘要的 `draft replay`。不能核对时冻结该目录，不在损坏库上重建审批。继续使用先前核验的目录和同版程序。切回已批准版本的受限流程见[本地运维](ai-remediation.zh-CN.md)。

可选的[本机模型排序](local-ranking.zh-CN.md)使用预先核定的版本、端口和持久调用额度。原有模板与夹具命令保持离线。
