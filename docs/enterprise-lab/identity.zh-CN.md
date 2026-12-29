# E29 独立合成身份演练

本地模拟器只接受 `synthetic` 数据。主体由组织槽位 1–8 与成员槽位 1–9,999 共同定位。不同组织可以出现相同的 `sim-person-0001` 显示名。组织、目录、审批槽位和业务对象分开处理，不接受外部姓名、邮件、账号、目录地址、登录参数、凭据或信任关系。原有 [目录复核](../directory-review.zh-CN.md)、企业管理登录、操作者授权和会话均保持独立。

## 在隔离工作副本复算

```powershell
$journal = '{"source":"synthetic","mode":"sample"}' | go run ./eval/enterprise identity
$journal | go run ./eval/enterprise identity
```

样例时钟从 2027-02-22 14:00 UTC 开始。`mode=replay` 接受 `sahara-synthetic-identity-v1` 的时序日志，最大 1 MiB 和 2,048 条。唯一操作号为 `id`，目录版本按组织递增。相同操作重投只增加重投计数，同号变化、时间倒退、重复审批人、跨组织审批或版本过期的写入使本批整体失败。写入必须同时提供本组织审批号、不同的提议和批准角色槽位 1–8。它们仅表现合成审批流程，不能证明真实独立签字。

| 操作 | 要求 |
| --- | --- |
| `appoint` | 初次任职、撤回或到期后重新任职。 |
| `role` | 本部门内改岗。 |
| `transfer` | 转入不同部门，旧权限同时终止。 |
| `revoke` | 仅撤回当前有效任职，保留历史审批。 |
| `read` | 指定对象所属组织和 E26 步骤。按操作时刻、当前版本和当前岗位判断。 |

`reader` 可查看本部门的普通步骤。`reviewer` 可查看普通及复核步骤。有效期为左闭右开区间，单次不超过 90 天。

| 部门 | 普通步骤 | 复核步骤 |
| --- | --- | --- |
| `purchasing` | `portal`、`summary` | `approval`、`purchase_receipt` |
| `warehouse` | `inventory` | 无 |
| `finance` | 无 | `budget` |
| `artifacts` | `search`、`manifest` | `artifact_receipt` |

识别出有效岗位后，使用 E25 合成日历和 E26 读取规则复核对象、快照与修订。只返回允许读取的修订编号和摘要。访问回执步骤不签发业务回执。`allowed_reads` 和 `denied_reads` 分列，`field_authorized` 恒为假。退出码 0 表示重放完成，含预期拒绝，2 表示输入或输出失败。

## 复核与回退

按接纳顺序保留原始日志、历史条数和 `head_sha256`，另行保管已核准摘要。Go 调用方可用 `CheckIdentityPrefix` 对扩展批次重新核验以前的审批前缀。摘要只用于发现变化。命令行不保存长期状态，跨次提交时由调用方保管原日志和核准记录。恢复时重放完整原日志，不合并两份独立历史。关闭该命令可继续原有只读演示，无控制库变更。

### 撤销后复核已批准的读取

`mode=review` 复用原有日志和身份规则。复核人先从独立保管的合成审批档案取得两份检查点。一份覆盖当时已获准的读取，另一份覆盖本次复核时最新的完整记录。每份都要提供去重后的条数和链尾摘要。仅提供旧摘要无法发现后来撤回记录被截断。如果两份摘要都由送审者自行提供，工具只能判断内部一致性，无法证明历史完整、当前性或审批人独立。

下面使用固定的实验室样例检查点。PowerShell 7.5 及以上可直接保留原始时间字符串。

```powershell
$request = $journal | ConvertFrom-Json -AsHashtable -DateKind String
$request.mode = 'review'
$request.review = @{
    approved = @{count=11; head_sha256='e5f0192bd2ea804d6de9648db35f74bb1532eec8be43c24add2292510f858233'}
    current  = @{count=16; head_sha256='93345a9b7de2c18a1107d4b8b8edae9ae20754ffac90e12c3e4a34bb496316ab'}
    read_id  = 11
    as_of    = '2027-02-22T14:00:15Z'
}
$request | ConvertTo-Json -Depth 12 -Compress | go run ./eval/enterprise identity
```

本次模拟在第 9 条任职后允许第 11 条读取，第 12 条撤销任职。复核输出 `historical_decision=allowed`、`original_ended_by=12`、`current_decision=revoked`。原任职结束原因分别保留改岗、调岗、撤销或自然到期。重新任职后，当前决策改按新授权、当前组织版本及 E25/E26 快照计算，原记录继续显示其原有结束原因。复核只输出审批槽位、历史读取摘要、授权变化及模拟决策，既不返回业务对象，也不写入新读取记录。现场授权始终为假。

`read_id` 必须落在已核准前缀内，且原读取成功。`as_of` 不得早于最后一条已接纳记录。任一检查点不匹配、旧记录被改写或撤销后缀缺失时，编译后的程序退出 2，标准输出为空。请恢复完整的原始日志并从保管人处核对两份检查点，切勿根据待复核的副本重算替换。停用 `review` 即可回到原来的 `sample` 和 `replay` 流程。

```powershell
& ./scripts/test-windows.ps1 -Packages @('-v','-count=1','-run','^TestIdentity','-bench','^BenchmarkIdentity','-benchmem','-benchtime=3x','./internal/enterprise','./eval/enterprise')
```

Windows 隔离合成回归通过三项。16 条时序记录含 5 次岗位操作、5 次允许读取和 6 次拒绝，覆盖同名跨组织、过期、调岗、撤回、无授权及历史一致性。三次复算平均 22.150 毫秒，含两套合成日历生成。早期两次编译分别遇到并行开发中尚未定义的 `DraftAuthority` 及 `timelineRead`、`readProjection`，依赖就绪后同一命令完整通过。未接入客户身份系统，未执行现场验收。

补充复测中 E29 内核与命令行共六项通过。三次历史复核平均 26.437 毫秒，含完整历史重放。独立启动命令行核实第 11 条的原授权已在第 12 条撤回。将日志截断到第 11 条并保留当前检查点时，程序退出 2 且未输出复核结果。记录保存在本机 `dist/_enterprise-lab-02/e29-review-01.log`、`e29-review-result-01.log` 和 `e29-review-truncated-01.log`。
