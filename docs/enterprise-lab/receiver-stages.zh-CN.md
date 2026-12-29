# E37 接收端五阶段离线复算

[原有接收端对账](../receiver-reconcile.zh-CN.md)已经支持跨文件合并、独立阶段证据、重投、更正和撤回。其历史接口按原统计口径继续工作。本实验仅调用 [combineReceivers 和 receiverBatch.reconcile](../../internal/control/receiver_reconcile.go) 的本地归并逻辑，不启动控制服务，不读站点和生产数据库，不触碰通知路由，也不向任何接收端发送数据。

## 操作

在独立本机目录内运行。示例使用 PowerShell，两个目录必须是尚不存在的绝对路径，其父目录已存在。样例命令仅生成合成材料和一次性测试密钥，拒绝已有目录。核对时分开保存签名材料和公钥文件，复算时保留原件。

```powershell
$clean = Join-Path $PWD 'receiver-clean-lab'
$issues = Join-Path $PWD 'receiver-issues-lab'
$material = go run ./eval/enterprise receiver-stages sample $clean
$material | go run ./eval/enterprise receiver-stages check $clean
$faults = go run ./eval/enterprise receiver-stages sample-issues $issues
$faults | go run ./eval/enterprise receiver-stages check $issues
```

`sample` 和 `sample-issues` 在各自新建的私有目录中生成 `sahara-receiver-pins.json`，记录接收端清单、授权范围摘要、核对截止时刻、三方公钥及完整发送材料摘要。合成材料通过标准输出交付，格式为 `sahara-synthetic-receiver-stages-v1`。核对命令仅读取独立公钥文件和标准输入。命令行工具本身退出码 0 表示成功，1 表示合成门槛未满足，2 表示材料、授权绑定、目录权限、签名或输入输出失败。`go run` 可能将非零退出码统一返回为 1，需精确区分时使用已编译程序。

每个合成接收端有 100 项应走全程且已到期的独立事件和 1 项尚未到期事件。两个接收端使用相同的事件编号序列，分开统计。两套材料均含首次投递后重试、一次接收凭据重放、一份不同的接收副本、一条可查时间更正、一次超过接收时限 1 毫秒的确认。正常材料的接收阶段为 99/100，其他三个阶段为 100/100。异常材料的第二个接收端另有重复建单、签收指向错误工单、缺少签收和撤回可查凭据各一件。其余接收端不应受到影响。

## 核验与统计

1. 每个接收端各有三个独立的 Ed25519 公钥。发送方 `sender` 只签 `sent`，接收方 `receiver` 只签 `received`、`queryable`、`ticket`，签收方 `signoff` 只签 `signed`。验签覆盖角色、接收端、授权范围、截止时刻、所有记录及其顺序。签名和发送清单摘要使用同一份带格式前缀的序列化内容。不同角色及接收端不能复用密钥。预登记清单上任何接收端或任一方材料缺失都会阻止输出整份结果。公钥文件限 64 KiB、1 至 16 个接收端，材料限 4 MiB、合计 10,000 行。
2. 发送方清单固定单一截止时刻，不允许撤回已发送事实。每个接收端的事件 UUID 独立去重，所有期限均从首次发送算起。重发不能刷新期限。相同证明重复提交只计 `replayed_rows`，不同证明的多份接收凭据计 `duplicate_receipts`。不同工单摘要才计重复建单。同一工单跨事件复用、签收时间早于建单或工单引用不符单独列为异常。更正与撤回必须指向同一事件同一阶段之前仍有效的证明。`changes` 保留变化记录，`active_signoff_receipts` 只列当前未撤回的签收凭据，签收是否有效还要查对应 `events` 与 `exceptions`。
3. 接收、可查、建单、签收各自期限依次为 30 秒、60 秒、120 秒和 1 小时。等于期限时已到期，恰好在期限完成算按时。每阶段满足 `due = on_time + late + missing + conflict` 和 `sent = due + not_due`。未到期项不进分母，其中仍无凭据的为 `pending`。已到期但缺凭据的按缺失保留，后续阶段不能补足缺失的上一阶段。四个 `on_time_rate` 分别使用本阶段到期的完整发送集合，分母为零返回 `null`。
4. 各接收端必须至少 100 个签收期限已到的事件，四阶段分别达到 99%，重复建单和未解释差异均为 0。迟到有时间证据，影响达标率。超时缺失、无发送记录的孤立收据、时序冲突、签收无法关联和工单冲突按事件去重计入 `unexplained_events`。按接收端逐项检查，禁止用一个接收端的余量抵消另一个的缺口。

## 验收边界和回退

签名样例由同一实验程序生成，私钥仅在本轮内存中使用，不接收外部密钥。角色分离验证只证明测试材料和预登记公钥一致。程序不能证明真实收件、独立真人签字、客户授权或完整发送台账的来源。所有结果中的 `field_authorized`、`human_acceptance` 和 `external_delivery_enabled` 固定为 `false`。生产人员应保全原始发送清单、接收端导出、更正和签收原件，独立核实事件资格、区域范围、来源及时间。正式复验依赖 E09、E16、E35 和 E41 冻结候选，现场结果再计入 E42。

发现缺口时保留原件和本轮报告，停止自动外送并转本地案件跟进。此工具不会代替管理员改变路由。修复后以新目录和独立材料重新核对，禁止改写原件或用删去失败记录的清单重算。工具回退仅停用该命令，归档私有材料，原有离线核对接口及通知策略不变。

```powershell
& ./scripts/test-windows.ps1 -Packages @('-count=1','-v','-run','^TestReceiverStage','./internal/control','./eval/enterprise')
```
