# E14 地区批次离线核验

在仓库根目录以 PowerShell 读取已脱敏的合成样例。只在本机校验输入和输出报告，不访问网络、不签发授权、不改动运行版本。

```powershell
Get-Content -Raw -Encoding utf8 eval/enterprise/region.synthetic.json | go run ./eval/enterprise region
```

原有多站状态命令用于读取各站健康状态，原有站内试用流程负责节点验证。此工具用于两者之间的地区版本复核。每个地区独立核验一个文档，地区暂停只影响该文档。示例对 3 个站的合成 E11 预览摘要逐一复算，选择 2 站，保留 1 站。第 0 批仅包含 `site-1`。在当地 14 时至次日 0 时的窗口之外，报告显示等待。

## 核验依据

1. `baseline` 包含总部批准引用、地区和网关、协议、版本、有效期、代表站、批量和明确目标。允许的变更类型为 `placement`、`scenario` 和 `policy`。审核下一版时，`previous_sha256` 必须等于已接受版本的 `accepted_sha256`。相同版本和摘要返回 `already_accepted`，同版不同内容、旧版、跳版和协议不兼容均阻塞。
2. `local` 由地区保留的限制和各站批准内容组成。核对企业、地区、驻留区域、权威代次、租期、本地版本、批准摘要，以及地区和站点均允许的变更类型。离线站须有 `package_review_ref`。该引用不能证明已核验实际交付包。
3. 各站 `maintenance` 采用当地时区、开始含结束不含的分钟区间。以窗口开始的本地日历日标识窗口。跨午夜仍用前一自然日，夏令时回拨重复小时产生相同操作号。若 `last_attempt` 指示同一窗口已有尝试，暂停重复操作。无窗口时等待。利用操作号与原始范围记录去重，不能仅依赖运行时间。
4. 一旦代表站的结果核对通过，剩余站点按站点 ID 排序分批。下一批最早开始时间是上一批全部回执中最晚完成时间。跨站、乱序、未来、矛盾或未通过的回执均暂停后续推广。没有核验过的状态不会晋升为已完成。
5. 操作号绑定总部基线、地区限制、本站批准、批次、窗口及资料来源。报告中的 `input_sha256` 可核对完整输入。每次重算需保留变更前的 `local` 快照，仅补充 `receipts`。输入最大 1 MiB，地区目录、目标清单各最多 512 站，回执最多 1024 条。

复核人员按实际回执填写 `site_id`、`operation_id`、`issued_at`、`completed_at`、`actual_revision`、`actual_plan_sha256` 和 `result`。仅当 `result` 为 `verified` 且 `loaded`、`self_test`、`business_verified` 均为真时推进。拒收和失败分别用 `declined` 和 `failed`。重复的相同回执不增加批次，异内容须复核。

`review` 表示当前批次可以提交人工复核，`waiting` 表示等待窗口，`complete` 表示输入中的全部目标回执符合核验条件。`field_authorized` 始终为假。工具退出码 0 表示生成有效报告，1 表示阻塞，2 表示输入或输出失败。`go run` 会包装非零退出码。

## 重现验证

```powershell
& scripts/test-windows.ps1 -Packages @('-v','-cover','-run','^TestRegion','-bench','^BenchmarkRegionReview$','-benchtime=100x','./internal/federation','./eval/enterprise')
```

2026-12-29 的本机结果为 8 项通过，`internal/federation` 在 E14 首版的包覆盖率为 85.5%。合成 5 站、4 目标的一次核验在覆盖率模式下测得 202031 ns/op，样本 100 次。该值不代表现场交付时延。

回退时保留原基线、当地限制快照、回执和报告。失败先停止该批，客户确认后对已改动站点另行走审阅和新修订。此工具没有写入动作，无需数据库回迁。真实审批签名、网关拉取、跨站下发、控制器持久化和实际回退仍待前置任务完成。
