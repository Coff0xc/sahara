# E48 扩容与区域灾备决策复算

用途是判断在本区降档、增加独立站点、分区或继续研究灾备的必要性。检查器只读本地已批准材料，复用[区域演练](../../scripts/verify_regional_ha.py)、[容量复算](../../eval/capacity/enterprise_tiers.py)和 [E41、E42 的分离签收](field-gates.zh-CN.md)。不会创建副本、修改写入权或发送数据。

## 复算步骤

在本机隔离目录准备原件。身份、原始事件和密钥留在站点。`ROOT` 下的 `budget.json` 与 `capacity/round-0.json` 等文件采用 [E24 原始输入](capacity-tiers.zh-CN.md)，不接受单独提交的汇总结果。`regional.ndjson` 采用 [E23 三轮核对格式](regional-integration.zh-CN.md)。该格式指向本机回环实验，只能佐证实验流程。`request.json` 是事先登记的需求，`trials/round-0.json` 等为连续采集的整区故障与回切记录。保存全部轮次，包括异常和失败。输入文件名仅限 `round-数字.json`。每个灾备轮次限 32 MiB。

```sh
python -B -X utf8 eval/recovery/enterprise_dr.py --root "$ROOT"
python -B -X utf8 eval/recovery/enterprise_dr.py --root "$ROOT" --trust "$TRUST" \
  --index-sha256 "$INDEX_PIN" \
  --site-evidence "east=$EAST_PIN" --site-evidence "west=$WEST_PIN" \
  --site-evidence "relay=$RELAY_PIN"
python -B -X utf8 -m unittest -v eval.recovery.enterprise_dr_test
```

先在独立渠道核查 E46 范围、站点、版本、负荷以及原始切换和观测复算，取得冻结索引和各受影响站点的证据摘要。`--site-evidence` 每站一次，包括目标站点。切勿用待检材料自带的成功标志或摘要补齐独立依据。验证 `TRUST/站点-rollout.pem` 和 `TRUST/站点/E46.json`、`E46.sig`。有目标时还须有不同的 `TRUST/dr-authority.pem`，并对 `TRUST/E48.json`、`E48.sig` 验签，决定采用 E41 的格式，阶段为 E48，site 填源地区，证据摘要填 `plan_sha256`。该摘要由需求原件、本地演练、预算和有序容量轮次原始摘要共同计算。E46 签收必须先于或等于目的地决定，决定须在登记截止前完成。材料改变需重新审批。工具不签发批准。

## 登记与决策

无整区失效要求时，用下列合成示例表达仅保护实例的需求。`registered_utc` 必须在容量测量结束后，`forecast_eps` 覆盖预算中的每个站点，按每秒新增量登记。报名时点和有效期均用 UTC 秒。

```json
{
  "format":"sahara-resilience-request-v1",
  "registered_utc":1750000000,
  "origin":"lab",
  "tier":"small",
  "forecast_eps":{"east":10,"west":4},
  "required_outage":"instance",
  "destination":null
}
```

- `scale_action` 区分容量材料不足、需求超出所选档位或连续达标档位、落在数值覆盖范围三类。超档应先比较独立站点和分区成本，不能因容量不足直接开始跨区恢复。`tier_results` 保留每档的比较轮次和缺口。
- `required_outage=instance` 时不接受目的地，建议暂缓。需要整区保护时改为 `region`。目的地为空时仍维持本区恢复。即使有三轮有效合成记录，缺独立 E46 签收或目的地批准都返回 `blocked`。
- `destination` 对象登记 `region`、`site`、源成员 `source_members`、唯一主写者 `primary_writer`、候选 `alternate_writer`、`until_utc`、`max_takeover_ms`、`max_return_ms`、`transient_loss_limit`、`duration_s`、`other_regions` 和 `permitted_fields`。其他地区按地区名登记 `eps` 和 `p99_ms`，必须至少有一个独立比较地区。目标地区不得与源地区重合，目标站点不得是原有源站。
- `permitted_fields` 按 `health`、`counts`、`versions` 三类登记。字段仅限健康计数和队列年龄 `registered_nodes`、`healthy_nodes`、`queue_age_seconds`，请求计数 `requests`、`rejected`，版本号 `actual_revision`、`target_revision`。禁止任意文本、事件原文、身份、案件和密钥。它只核对已脱敏合成副本字段，不能证明生产链路真实外送范围。

## 三轮证据和检查

完整结构见[可执行合成样例](../../eval/recovery/enterprise_dr_test.py)。样例暂时生成九份 E24 模拟曲线，使用仓库已有 E23 回环实验记录，三轮灾备读数和签名均为测试夹具，计时仅代表离线检查器开销。

1. 每轮 `format=sahara-region-loss-rehearsal-v1`，绑定 `plan_sha256`、唯一 `run_id` 和 `started_ms`。按同一需求至少三轮，不能重叠。每轮必须在登记后和目的地批准时限内完成。所有站点按相同的逐秒预定负荷验证。
2. `states` 依次记录 `home`、`outage`、`takeover`、`rejoin`、`fence`、`return` 六个观测点的相对毫秒、在线源成员与写者代次。整区失效和异地接管时源区在线集合必须为空。故障隔离及回切隔离阶段没有写入者。其余阶段最多一个有效写者，切换时执行代次递增。`stale_probes` 分别记录旧主、旧候选写入被拒的时间和代次。
3. `sites` 每站登记 `sent` 逐秒输入、`ledgers` 四份连续序号和内容摘要、`commits` 的首尾序号、回读时刻、写入者、执行代次及独立回读摘要。逐段核对实际写者和序号，未持久、跳号、重复、越代提交或重用回读摘要均阻断。按最慢站点从故障或回切隔离到新写者首次确认可回读计算时间。已确认、已持久数据不允许缺失。仅 `transient_before` 和 `transient_after` 中独立登记的未持久临时状态适用额外损失预算，按各站差集之和核算。
4. `other_regions` 每秒新送达和确认必须匹配预算，错误为零，按实际延迟频数复算 P99。`copies` 按去程、回程分别核实源、目的和每一类字段，未知字段直接拒绝。应保全仲裁、写端和跨域边界观测原件，六个点的快照不能单独证明全程没有并发旧写入。
5. 程序退出 2 表示阻断或缺证，1 表示数据、签名或演练条件错误。退出 0 仅表示 `deferred` 或 `lab_only`。所有状态下 `local_recovery_only=true`，`field_authorized=false`，`transfer_enabled=false`。不会替代 E46 的严格现场复算，不能将同机回环、合成时间或本地签收样例列为跨区容灾实测。

回退时保持本区接管和受控排队，停止拟议的跨区变更。归档各轮输入、批准、比较结果及失败原因。更换架构、候选、授权、负荷和目的地时重新登记，不拼接旧轮次。停用本工具不改变既有数据库和站点配置。
