# E30 离线合成盲评与样本核验

## 能回答的问题

本工具检查采购复核和制品检索两条业务线。每条线预登记 30 份不同的日期与修订，每份材料在 E25 日历和 E26 跨入口读取中各取一次。两份材料使用相同字段和单位。只要一份不一致，就保留差异并停止抽签。两份材料都来源于同一合成世界。字段一致时，观察者没有据此区分两个来源的依据。该演练能验证读链、分发和计分流程，不能衡量产品与真实系统之间的可辨识性。

[原能力清单](capability.zh-CN.md) 仍可单独核对 90 组、1,045 个资源、6,270 次语言渲染、5 项按条件共享修订、1 项按条件生成回执、12 个核心案例。目录中的客户端及版本仍未验证。原 `capability prepare` 的灵活槽位适合小样本练习，不能替代本流程的预登记和样本复核。

仅接收 `source=synthetic` 的闭合 JSON 输入。单次最多 1 MiB。程序不接收网络地址、姓名、上传材料正文或现场授权，不连接参考系统，不派发任务，也不写数据库。目录与预登记摘要由组织者独立保管。摘要可检测内容变更，不能证明身份、批准时间或独立评审确实发生。

## 第一步　冻结任务与操作清单

在仓库根目录从受控终端运行。仅在有权访问的私有工作目录保留原始输出。不要把组织者密钥表、样本来源、答案、操作手册或票据放入公开日志。

```powershell
[Console]::OutputEncoding = $OutputEncoding = [Text.UTF8Encoding]::new($false)
$catalog = 'bf7d8636fb2f09ba7ba1e6c4c73cac92d077a8727c5534cd4d7d0ce018c72d41'
$inputBatch = @{source='synthetic'; mode='register'; catalog_sha256=$catalog}
$raw = $inputBatch | ConvertTo-Json -Compress | go run ./eval/enterprise capability-study
if ($LASTEXITCODE -ne 0) { throw '保留原始输出，核对目录和逐项差异' }
$registry = $raw | ConvertFrom-Json
$registry.registration_sha256
$registry.registration.tasks | Group-Object template,language | Select-Object Name,Count
```

每次调用都会重新计算本地目录、日历和 270 次只读步骤。选择每个营业日首个已批准修订及其后首个可见快照。保留当地日期，跳过休息日和明确假日。日历为 `2027-02-22` 至 `2027-04-06`，跨纽约夏令时切换。遇到修订冲突或材料差异，不得换日补齐。预登记表中的 `matched` 给出逐项对比，`eligible_for_synthetic_review` 仅说明可供下一步复核。每项的 `task` 保存将要出现在任务单上的中英文题干之一。复核者在抽签前检查文字和材料，出单时逐字采用已登记的题干。

本次实验的日历摘要为 `8ee254827dad96912fd9e367efdeaf625a7c0f99aeb055e003252e11f4a1060e`，含四种题干的预登记摘要为 `72e57d7bcd9e3aa4e86e95470d744592d75c18cd64e812f86041c2ed6a4c5dea`。早期实验摘要 `da46c02833bcad8117f7b8cefe60188aea8b07bfd28dd5e99a3cd9bc0effb2dd` 未覆盖题干，已在抽签入口拒绝。目录、日历、题干、任务样本或语言分组有变化时，停止沿用原评审记录。

## 第二步　复核样本再抽签

由独立复核者逐项核对题干、对应修订、两种读取、字段语义、语言、可见范围和遮盲条件。逐条保留差异、驳回和未审记录。不得自动生成同意记录。下列 `$reviewPath` 指向该次预登记对应的私有 UTF-8 JSON 数组文件，`$registrationPin` 来自抽签前独立保存的摘要。数组严格按预登记顺序包含 60 项，每项只有以下字段。

| 字段 | 内容 |
| --- | --- |
| `revision_sha256` | 对应任务的唯一修订摘要 |
| `unit` | 本次单次使用的合成评审席位编号，1 至 60 之间，不复用 |
| `decision` | 仅 `reviewed_synthetic` 可进入抽签，缺少复核或存在驳回时保留原件并停用整批 |
| `review_sha256` | 对该份独立复核记录原始字节计算的 SHA-256，64 位小写十六进制。不得使用空摘要、其他记录或样本自身的摘要 |

```powershell
$checks = Get-Content -LiteralPath $reviewPath -Raw -Encoding UTF8
$prepare = @{source='synthetic'; mode='prepare'; catalog_sha256=$catalog
  registration_sha256=$registrationPin} | ConvertTo-Json -Compress
$request = $prepare.Substring(0, $prepare.Length-1) + ',"checks":' + $checks + '}'
$private = $request | go run ./eval/enterprise capability-study
if ($LASTEXITCODE -ne 0) { throw '停止分发，核验样本及复核清单' }
$key = $private | ConvertFrom-Json
$key.study_sha256
```

复核清单和原始回件均保留 JSON 数组文本，直接交由命令检查重复键、大小写别名和非法字段。先冻结抽签表并另外保存 `study_sha256`。仅抽签一次。需要恢复时载入原始私有表和独立保管的摘要，不要重新抽签挑选结果。每条业务线随机分配对照在先和对照在后各 15 份。中文和英文任务各 15 份，每个语言组内随机分配 7 比 8 或 8 比 7，另一组互补。合成席位、审查摘要和自报遮盲状态没有身份认证效力。业务日修订不同不能证明统计独立。

## 第三步　只分发单张中性任务单

`$studyPin` 从独立保管的抽签摘要读取。下例仅请求槽位 1。组织者通过 `study.task_by_slot[slot-1]` 查到从 1 开始的任务序号，再查对应的 `study.checks[任务序号-1].unit`。评审只能取得单张 `sheet`。不要转发命令输入、私有表、角色、对应关系或比较目标。

```powershell
$batch = @{source='synthetic'; mode='sheet'; catalog_sha256=$catalog
  study=$key.study; study_sha256=$studyPin; slot=1}
$sheet = $batch | ConvertTo-Json -Depth 12 -Compress | go run ./eval/enterprise capability-study
if ($LASTEXITCODE -ne 0) { throw '核对槽位和冻结表' }
$sheet | ConvertFrom-Json
```

`a` 和 `b` 分别为第一份和第二份。每张单有一个单次使用的 `ticket` 和 `slot`，英文任务单与中文任务单使用相同事实。评审仅记录正常业务检查的选择和完成情况。若泄盲，保留原始记录并停用该批，不得把受影响的票删除后当作有效盲评。

## 第四步　复算、缺失和偏差

组织者按分配表核对原始回件，再录入 `unit` 和 `blind`。每票具有 `ticket`、`slot`、`unit`、`blind`、`choice`、`completion` 六个字段。`blind` 必须为布尔值 `true`。`choice` 仅接受 `first`、`second`、`unknown` 和 `abandoned`。`completion` 仅接受 `first`、`second`、`both` 和 `neither`。放弃与两份均完成互斥。错误席位、跨槽票、重复票、未确认遮盲或摘要不一致均拒绝整批。保留原始回件，只在复核纠正后复算。

```powershell
$batch.Remove('slot')
$batch.mode = 'score'
$votes = Get-Content -LiteralPath $votesPath -Raw -Encoding UTF8
$header = $batch | ConvertTo-Json -Depth 12 -Compress
$request = $header.Substring(0, $header.Length-1) + ',"votes":' + $votes + '}'
$rawReport = $request | go run ./eval/enterprise capability-study
if ($LASTEXITCODE -ne 0) { throw '复核回件与遮盲状态' }
$report = $rawReport | ConvertFrom-Json
$report.lines
$report.language_blocks
```

未回件时显式传入空数组 `votes=[]`，保留所有未返回槽位。`accuracy_decided` 只使用明确作答作分母。`both_completed` 使用全部预分配任务作分母。`unknown_of_returned` 与 `abandoned_of_returned` 使用已返回票数，未返回另计 `missing`。各比例均附原始分子、分母和 95% Wilson 区间，零分母时为 `null`。每个语言组另列两种顺序的分配与回件数。`first_minus_second` 为对照在先减对照在后的判别正确率，任一方向无明确判断则为空。小样本、相关样本、选择性退出和顺序偏差都限制区间解释。

## 运维与验收

退出码 0 仅表示计算成功。1 表示预登记产生不可分配的样本差异。2 表示参数、范围、校验、遮盲、读写或复算失败。`go run` 会把子程序非零退出码包装为 1，子程序实际状态见标准错误。回退时停用候选表，原样保留失败材料，重新装入上次复核且摘要匹配的版本。无数据库迁移或运行配置变更。

```powershell
& ./scripts/test-windows.ps1 -Packages @('-v','-count=1','-run','^TestCapability','-bench','^BenchmarkCapability','-benchmem','-benchtime=5x','./internal/enterprise','./eval/enterprise')
go vet ./internal/enterprise ./eval/enterprise
```

2026-12-29 在 Windows amd64、Go 1.27.5、`GOMAXPROCS=3`、i7-11800H 的隔离实验中，9 项定向测试通过。包含原能力矩阵、12 项跨入口案例、60 张遮盲单、32 次分组平衡检查、题干篡改、泄盲及重复票拒绝、分母复算、冻结表损坏及原件恢复。编译后的命令行实际重新生成 60 份一致样本、四种题干，拒绝未审核列表、重复字段和现场请求，三种错误均返回 2。5 次迭代的单次均值为日历与读链预登记 33.647 毫秒、60 张合成票复算 0.268 毫秒、含目录核对和 JSON 输入输出的命令处理函数 68.049 毫秒。未计入编译、进程启动、真实客户端、人工或网络耗时。

所有报告中 `field_authorized`、`verified_reference`、`equivalence_established` 均为 `false`，`verified_independent_reviewers` 为 0。真实独立评审、隔离参考系统授权、客户端版本验收和现场结果仍待另行安排。
