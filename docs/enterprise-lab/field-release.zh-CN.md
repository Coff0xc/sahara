# 逐站误报、分析员研究、连续观测和区域审批

本工具在隔离的复核机上读取原始材料，不采集流量，不改变站点配置。它只报告资料是否一致，始终输出 `field_authorized=false`。批准、延期、拒绝、停止和撤场由独立责任人办理。没有用模拟时钟替客户跑完试点的入口。

## 预登记和资料保管

1. 先按[候选封版和演练](field-gates.zh-CN.md)准备候选、站点标识、物理演练和独立信任目录。对 `full_enterprise` 核对 E01 至 E40。裁剪交付的 `scope.txt` 列明每一项未覆盖 P0 的理由、适用版本、客户范围、负荷、支持时段和禁止项。所有实际启用项必须在候选内登记。E38 自动共享保持关闭。
2. 在每站 `study/budget.json` 冻结 E43、E44 预算。`plan_digest` 和 `allocation_sha256` 使用该站已批准的研究摘要与名册原始字节摘要。`max_daily_normal_high` 为该站可承受的正常任务高危告警数，`daily_normal_tasks` 是每个单元批准的日任务数，不能用观测后实际流量改写预算。`cells` 与切换策略完全一致，至少包含 `cross-01`、`cross-02` 和 `cross-07`。每单元的 `roster_sha256` 对独立正常留出任务的去标识 `unit` 按字典顺序排列，每条后加 LF，按 UTF-8 计算 SHA256。登记在看见结果前完成。原始名册只在站内保存。
3. 各站填写 `scope.txt`，在根目录编制 `rollout.json`。冻结索引摘要、每站 `budget.json` 和 `scope.txt` 原始摘要、区域和站内次序必须独立核对。不同站点的名册、身份和审批材料不能互借。完整企业版须有全量清单，裁剪版的 `exclusions` 严格等于缺少报告的 P0 编号升序集合。
4. 使用独立复核人保管的公钥和分离签名。每个站点在观测开始前用 `TRUST/站点-research.pem` 核验 `TRUST/站点/E43.json` 和 `E43.sig`。签章格式沿用 E41，`phase` 填 `E43`，`site` 填本站，`index_sha256` 为规范化冻结索引的 SHA256，`evidence_sha256` 为整份 `rollout.json` 原始摘要。登记各语言区组、退出规则、工作台走查方式和预算后再取样。代码能核验签名和绑定，无法代替对真实独立人员、可信时间和有效同意的人工核实。

示意结构中的摘要文字不是实际证据，核验时会拒绝。站点 `north` 示例使用完整范围。

```json
{
  "version": 1,
  "plan_digest": "研究计划摘要",
  "allocation_sha256": "分配名册摘要",
  "max_daily_normal_high": 30,
  "cells": {
    "cross-01": {"daily_normal_tasks": 1000, "roster_sha256": "HTTP名册摘要"},
    "cross-02": {"daily_normal_tasks": 1000, "roster_sha256": "SSH名册摘要"},
    "cross-07": {"daily_normal_tasks": 1000, "roster_sha256": "MCP名册摘要"}
  }
}
```

```json
{
  "format": "sahara-rollout-v1",
  "index_sha256": "冻结索引摘要",
  "automatic_sharing": false,
  "sites": {
    "north": {
      "region": "west", "order": 1, "max_events_per_second": 500,
      "support_utc": [0, 24], "on_call": "watch", "rollback_owner": "restore",
      "retirement_owner": "retire", "emergency_owner": "stop",
      "budget_sha256": "预算原始摘要", "scope_sha256": "范围原始摘要", "exclusions": []
    }
  }
}
```

## E43 和 E44 原始输入

沿用[正常任务](../../eval/study/normal-risk.md)和[分析员登记](../../eval/study/analyst-registration.md)的采集约束。逐站 `study/` 放置 `observations.ndjson`、`labels.ndjson`、`predictions.ndjson`、`ledgers/`、`answers.ndjson`、`consent.csv`、`budget.json` 和 `walkthroughs.ndjson`。`allocation.csv` 留在站点根目录。密封账本由授权保管人提供原审计密钥给现有 study 程序，禁止写入项目、资料包或命令参数。

每一个同意且核实独立的完整配对都需要两行走查资料。行包含 `participant`、`order`（1 或 2）、`help_requests`（实测次数）、`workbench_completed`（布尔值）及 `walkthrough_sha256`。在盲测交卷后独立走查。原件放在 `study/walkthroughs/`，每行对应一份有唯一摘要的原件。没有记录不能填 0。逐站保留退出、未完成、求助、取证和实际耗时，核对身份分配、语言、实验顺序与完整配对数量。

用原 `eval/study cutover` 增加 `--enterprise-budget <站点>/study/budget.json --enterprise-walkthroughs <站点>/study/walkthroughs.ndjson --require-ready`。仍须传递四份原始研究输入、名册、同意、答卷、现场演练和独立站点证据。聚合结果不能代替原始资料。各组至少 400 份且高危误报双侧 Wilson 95% 上界不超过 1%。分别将上界乘以本组日任务量并向上取整，逐站相加后核对负荷预算。这个量用于保守排班，不是全站同时置信区间。缺人、漏报、补采或跨组复用不抵扣。

中英文分开报告。时间线误判数不能高于原始侧。仅在各语言至少 30 个完整配对、任务和顺序均衡、走查齐全且正确率未下降的情况下，用同一批配对计算 `1 − 时间线中位秒数 / 原始侧中位秒数`。错误和未知提交也计时。未知回答可能是正确答案，两个计数分别报告。低于 25% 或失衡时 `time_threshold_met=false`。达到建议值仍需独立复核才可宣传。

## E45 观测与签收

沿用[连续观测手册](../pilot-acceptance.zh-CN.md)，仅在获批的未来 UTC 零点开始。站点 `ledger/plan.pilot.json` 与已冻结 `pilot.json` 逐字节一致，`receipts/review-00.pilot.json` 与 `day0.json` 一致。每 300 秒一次，连续 30 天共 8640 个时段，维护期间继续。每 UTC 日结束 24 小时内复核签收。`sahara pilot verify --strict` 必须返回 0 且状态为 `observations_within_budget`。逐日索引另核对 288 个实测时段、签收头、日期、签名和记录摘要。不能跨计划拼接。停机至多 4 段，未知至多 2 段，拒收与缺样必须为 0，更严格的已批预算照常执行。

`proofs/` 下独立保管 `runtime.evidence`、`event-integrity.evidence`、`receiver-review.evidence`、`regional-summary.evidence` 和 `retirement.evidence`。这里记录受信程序实物、逐事件核算、接收端复核、地区汇总和退役演练。程序检查文件摘要及其签收绑定，文件内容由独立证明人复核，不能从监控可用率推导。这些材料不能替代 E37 缺失的现场接收证明，也不能让不支持的新集群拓扑冒充既有单站。集群适配器未经认可时保持阻断。

## E46 只读复核与撤场

在独立保管的构建目录准备与候选匹配的 `eval/study` 和 `cmd/sahara`，从独立渠道取得对应可执行文件的摘要。核验程序不执行证据目录内的候选程序。示例中的绝对路径由操作员在站内选择。

```text
python -B eval/recovery/enterprise_release.py --root ROOT --index INDEX --trust TRUST --study ABS_STUDY --study-sha256 STUDY_SHA --sahara ABS_SAHARA --sahara-sha256 SAHARA_SHA
```

缺件退出 2，签名、材料或严格检查失败退出 1。退出 0 只表示材料一致。站点独立复核人使用 `witness.pem` 按上一步返回的 `e45_evidence_sha256` 签收 `E45`。再次运行取得 `evidence_sha256`，由独立审批人以 `站点-rollout.pem` 对应身份签收 `E46`。每次均用相同的分离文件格式，签名人独立于操作、观察和值班人员。区域有多个站点时，第一站签收后取得地区摘要，再用 `region-地区.pem` 复核 `TRUST/region-地区/E46-region.json` 及同名 `.sig`。其余站点按次序签收，任何缺件都会阻止依赖它的扩展。不同区域各自保留复核结果，不能用均值或其他地区的成功越级批准。

发现版本漂移、证据缺口、越界或回执丢失时停止相应推广，保留两端、原件和复核记录，由预登记的应急负责人执行停用、回退负责人恢复已验版本，退役负责人按[撤场手册](../site-retirement.zh-CN.md)核对资源、授权和留存期。已投入实测的计划不得重写或补签。需重新开始时单独封版，保留旧计划和中止原因。

## 实验室证据边界

`go test ./internal/study ./eval/study ./internal/pilot` 和 `python -B -m unittest -v eval.recovery.enterprise_release_test` 覆盖合成计数、错签、漏样、旧件、名册漂移、时限、审批顺序和恢复。合成实验仅检验实现。没有提交真人研究、现场故障数据、30 天连续观测或正式审批，禁止据此放行。
