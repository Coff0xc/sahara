# 站点画像预检和变更预览

这份说明对应 E10、E11 和 E12 的合并校验。预览只处理单站脱敏画像。它不会连接节点、写入配置或创建发布修订。样例中的授权引用和运行位置均为虚构数据。

## 在本地复算

在仓库根目录执行以下 PowerShell 命令。请使用已批准的本地工作目录。离线命令只检查当前目录所在卷的可用空间。

```powershell
Get-Content -Raw eval/enterprise/plan.synthetic.json | go run ./eval/enterprise plan
```

Linux 或 macOS 可以用 `go run ./eval/enterprise plan < eval/enterprise/plan.synthetic.json`。输入文件上限为 1 MiB。需要分辨原始退出码时，先用 `go build -o <本地工具路径> ./eval/enterprise` 构建，再向该工具的 `plan` 子命令提供标准输入，`go run` 会包装子进程退出码。

| 工具退出码 | 结果 | 处置 |
| --- | --- | --- |
| 0 | 预览成功，或空输入进入 `isolated_demo` | 先核对 `source`。演示仅返回虚构服务，不绑定节点，无计划摘要 |
| 1 | 授权时窗、本机资源、位置、能力、依赖或槽位缺口 | 检查 `blockers` 及各区 `gaps`。工具不返回部分变更或计划摘要 |
| 2 | 格式、白名单、范围、修订、重复项、矛盾引用或输出错误 | 原输入不回显。保留上一份有效画像，单独修订副本再复算 |

[合成样例](../../eval/enterprise/plan.synthetic.json) 分开存放 `request` 和 `directory`。前者是约束和变更意图，后者是离线回放用的脱敏目录。目录中不接受非空显示名。本站点工具不维护画像数据库，也不将导入结果写进合成场景。保留经核准的输入文件、工具版本和返回 JSON 即可复算。不要覆盖上次已经复核的文件。

在有效期和资源门槛内，样例输出两个新增、一个迁移、一个保留和一个显式撤下。业务区槽位占用由 1 变为 2，DMZ 由 0 变为 1，办公区由 2 变为 1。槽位只计入已声明位置的服务分配。这里没有测量运行吞吐、服务可达性或客户环境容量。

## 输入约束

- 使用 `sahara-placement-v1`，`source` 取 `synthetic` 或 `proposal`。提供企业、区域、站点、驻留区域、目录修订和当前计划修订。授权窗口按本机时间判定，含起点，不含到期时间。工具不校准本机时钟。
- `profile` 只接收修订、授权引用、有效期、最低 CPU 数量、可用磁盘下限和位置清单。CPU 取 Go 运行时可见逻辑 CPU 数。磁盘门槛取画像与本地配置的较大值，未知磁盘空间按不足处理。队列和保留容量仍用既有 `capacity-plan` 核对。
- 每个位置必须指定唯一位置 ID、区 ID、节点 ID 及登记代次。允许服务与声明能力只支持 [现有服务目录](../../internal/swarm/catalog.go) 的 ID。二者取交集。单站最多 20 个登记节点，单节点最多 24 个服务。`slots` 为包含现有服务的总上限。不得提交地址、用户名、口令、路径、业务正文或客户标识。提交者需在导出前将标识替换为无个人信息的代号，字段校验无法判断任意代号的现实含义。
- `targets` 的 `asset_id` 属于合成业务对象，不能使用运行位置或节点 ID。`requires` 指向其他合成对象，`co_locate_with` 只能引用其依赖。显式建议节点和同机要求按硬约束检查，跨区同机请求被拒绝。一般业务依赖不授予网络访问权限。
- `from_instance_id` 仅用于已有实例。没有此字段时按新增处理。撤下必须在 `withdraw` 明列当前实例 ID。同一旧实例不得重复引用。遗漏的实例原样保留。
- 编译器先按依赖和稳定对象 ID 排序，候选节点按同机依赖数、保留原位置、槽位利用率和稳定节点 ID 选择。它按顺序保守分配，不求全局最优。已满节点的相互置换或复杂依赖可能需要拆成多次审核。缺少可行位置时不会改投别的安全区。

## 站点接口和故障恢复

使用现有管理员鉴权。若启用了区域策略，还要具备本站 `plan` 对 `inventory` 的权限。向 `POST /api/v1/enterprise/plan/preview` 发送样例中的 `request` 对象，媒体类型为 `application/json`，上限 64 KiB。接口不接受客户端目录、本地资源测量或查询参数。实际目录来自控制库，磁盘检查针对本地状态目录所在卷。

站点未绑定返回 404，范围或区越界返回 403，修订冲突、节点撤销或目录未确认返回 409，结构或业务校验不通过返回 422。收到 409 后重新读取站点清单，复核节点代次和归属，按原目录流程确认新修订，再重新生成预览。禁止沿用旧摘要。

HTTP 200 仍须查看 `blockers`。`ready` 表示声明条件满足，`needs_position` 表示尚无区内承载位置，`unavailable` 表示当前约束无法覆盖。`field_authorized` 始终为假。输入摘要、目录摘要和预览摘要只供内容比对。独立批准、位置真实性、远端运行能力、人员授权及发布时事务校验必须另行核对。

控制接口另返回 `verification_available: false` 和 `verification_reason: "planning_constraints_only"`，用于说明当前结果只有位置、能力、容量及其他规划条件的核对依据。现有计划摘要继续按原 `PlanPreview` 内容计算。管理台显示规划条件满足及实际业务验证未知的状态。

`GET /api/v1/enterprise/inventory` 在同一次数据库读取中返回 `coverage`。`assignment_scope` 为 `current_plan_service_instances`，以下数量只统计当前计划中已登记的目录服务实例。

- `configured_service_instances` 为当前计划服务实例数。
- `confirmed_service_assignments` 为与最后一次确认的目录、节点代次、安全区和当前计划一致的服务归属数。
- `unconfirmed_service_assignments` 为尚未获得上述归属确认的计划服务实例数。两类归属数之和等于当前计划服务实例数。

当前目录缺少可用于确认覆盖率的适用资产清单与逐资产独立业务验证材料，`coverage.state` 为 `unknown`，`eligible_assets`、`independently_verified_assets` 和 `confirmed_asset_coverage_ratio` 均明确返回 `null`。即使归属全部确认且节点上报监听就绪，实际覆盖率仍为未知。归属变更预览及保存后的即时响应不返回 `coverage`，重新读取目录获取当前归属统计。

局部合并只接受服务端重新编译的完整差异，复核旧实例、节点代次、归属及摘要。未选节点的服务顺序、语言、坐标及业务验证要求保持不变。首批试用选有新增或迁入服务的最小稳定节点 ID。纯撤场应走退役流程。任何拒绝均保留当前修订。仅执行预览后无需恢复数据库，丢弃草案即可。已发布内容应使用正式发布流程生成回退修订。

## 隔离回归

```powershell
& scripts/test-windows.ps1 -Packages @('-count=1','-v','-run','^(TestEnterprisePlanPreview|TestEnterpriseMerge|TestPlan)','-bench','BenchmarkPlacement|BenchmarkEnterpriseMerge','-benchtime=100x','./internal/enterprise','./eval/enterprise','./internal/control')
```

覆盖空输入、失效时窗、重复及禁止字段、缺区、容量超限、同机越界、陈旧登记、目录变更与恢复、重复编译、异区保留、首次发布合并和拒绝隐式删除。满配样例仅编译 20 节点的 480 个服务分配，不启动服务。基准计时局限于内存编译和合并。
