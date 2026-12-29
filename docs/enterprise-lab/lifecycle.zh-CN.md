# E13 设备交付与退役离线复核

本工具按单个位置、登记代次和服务实例复核脱敏材料。输入来自已批准的材料副本或隔离实验。它不验证原始签发者，不会接收密钥、打开设备目录、运行安装命令、探测端口、下发配置或删除证据。正式实施仍需 E12 审批、区内执行和独立现场核验。

```powershell
Get-Content -Raw eval/enterprise/lifecycle.synthetic.json | go run ./eval/enterprise lifecycle
```

示例的四份合成回执覆盖安装、装载、回环检查和业务检查。`recorded_business_seconds` 仅为输入时间戳相减。它不能证明实际安装耗时或满足 30 分钟目标。所有结果均为 `field_authorized=false`、`executed=false`、`external_reachability=unknown`。回环自检和业务检查都不会自动证明外部可达。

## 输入对照

|字段|材料与限制|
|---|---|
|`placement`|E10/E11 的脱敏画像和站点目录快照。调用同一编译器复算计划，确认服务位于获准安全区、位置和登记代次。|
|`target`|从已审核资料取得 `position_id`、实例编号、计划摘要、设备批号、批次和设备包摘要。只接受精确匹配的计划目标。|
|`registration`|使用已有 `fleet.Status` 格式，须为 active 批次和当前代次。prepared 不代表已登记。|
|`materials`|位置、材料、注册三个 Unix 秒时间戳，获准位置记录的 CPU 数、可用 MiB 和独立核对的设备包 SHA-256。不得以总部设备读数代替。|
|`receipts`|按时序导入 `installed`、`loaded`、`loopback_checked`、`business_checked`。每份材料带唯一操作号、时间、阶段结果、目标摘要和独立证据摘要。安装回执可取自已有 fleet doctor 校验后脱敏的记录，禁止把包含地址的原始报告直接导入。|
|`retirement`|仅限 `retire`。从既有 site-retire verify 输出取 `action`、`disabled`、`verified_archive_sha256`、`undelivered`、`current_user_autostart`，另附独立核对的期望归档摘要、退役审批时段与编号、目标摘要、保全数量、撤销后的节点状态与代次、归档/撤销/核对时间和剩余实例、管理授权计数。|

## 操作与拒绝条件

- `goal=preflight` 使用空回执列表，复核材料、窗口和登记状态。安装窗口到期后不能再次安装。已安装设备可用历史安装回执核对当时的窗口。
- `goal=business` 需要四个顺序正确的成功阶段。`target_sha256` 取自通过预检时输出，由固定结构的 `target` 生成。中断后按原顺序重放材料，完全相同的操作只计一次，同号异内容、乱序、失败、复用证据摘要都会阻断。
- `goal=retire` 需要独立退役许可。历史安装按原授权时间复核，退役许可按当前时间复核。活动保全、积压、无法确定的计数、未撤销代次、未卸载实例、有效管理权限或未核实的自动启动项都会阻止退役确认。
- 原生程序退出码 0 表示当前目标的资料一致，1 表示有明确阻塞项，2 表示输入输出或结构错误。`go run` 会包装非零退出码。遇到不一致时保留原件，纠正脱敏投影后重新复核。没有持久化变更需要回滚。
- 建议回归命令为 `go test -v -count=1 -run '^TestLifecycle' -bench BenchmarkLifecycleReplay -benchtime=100x ./eval/enterprise`。证据保全与撤销读取权限的区别见[区域授权手册](authorization.zh-CN.md)，设备原始检查见[设备交付手册](../fleet-device.zh-CN.md)。
