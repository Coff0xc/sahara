# E25 站点合成业务日历与修订重放

本地实验使用合成采购订单与构建制品两个模板。命令只读本地合成 JSON，只有显式 `publish` 会在指定的私有实验目录增加一代数据包。不会联系节点、改动运行中的场景或赋予现场权限。接口报告始终带 `field_authorized=false`。

## 复核首个包

从仓库根目录运行。以下 PowerShell 以受限目录为例，`SAHARA_CALENDAR_LAB` 需指向预先授权、独占且已存在的私有本机目录。目录绝对路径不能通过符号链接、重解析点或者共享路径转发。Windows 使用项目的私有 ACL 检查，Unix 要求目录权限隔绝其他用户。程序不会替换现有权限。一次实验只使用一个站点和一条修订链。

```powershell
$homeKey = 'synth/east/northwind/east'
$labDir = $env:SAHARA_CALENDAR_LAB
$sample = go run ./eval/enterprise calendar sample $homeKey
$preview = $sample | go run ./eval/enterprise calendar preview $homeKey
($preview | ConvertFrom-Json).package | Select-Object sha256,history_sha256
```

检查站点范围、种子、日期、节假日、对象关系和修订。独立保存已核准的摘要。下例只适用于本页的固定合成样例。不得把新预览的输出自动送入发布命令。审核标签和摘要不证明已取得客户授权。

```powershell
$approved = '9ab7ad877826f1b12c272e09fad57445bdcdd70bc2b015b6d5f549e1ca10b587'
$sample | go run ./eval/enterprise calendar publish $homeKey $labDir $approved
go run ./eval/enterprise calendar show $homeKey $labDir
```

编译后的程序退出码为 0 时成功。退出码 1 表示发现损坏或断代，返回最近一个有效包且 `frozen=true`。退出码 2 表示输入、作用域、审批摘要、存储或输出校验失败，或者没有可安全返回的版本。`go run` 可能将子进程的非零退出码统一映射为 1。自动化应使用 `go build -o` 编译出的独立程序。

## 业务规则与查询

- `binding` 从外部按企业、地区、站点和归属地区四段传入，须与包内声明一致。`source` 只接受 `synthetic`。模板、资产、角色、依赖和金额均由内置规则生成。输入没有任意业务正文、客户身份、金额或文件路径字段。拒绝未知字段、重复键、大小写别名及显式空值。
- `scenario.SynthesizeEnterprise` 与 `scenario.PrepareInventory` 校验既有场景和 `world.Frozen` 目录。检查、复核和备份读取分别绑定独立角色。对象 ID 由站点范围、模板、主资产和原业务对象 ID 导出。更换种子不会改变对象身份。角色与依赖在每个对象的冻结目录内并受包摘要约束。
- `start_date` 与 `through` 都包含当天。起始日须为业务日。`authorized_through` 最远到起始日后一周年，日期范围为 2020 至 2099 年。使用显式 IANA 地区时区和本地自然日，排除节假日。若时区变更使本地午夜无法按整日表示，编译停止。跨午夜的夏令时特殊地区需单独确认。跨日不按固定 24 小时累加。
- `job.Enterprise.ProjectAt` 提供批准前缀与后续滚动修订，逐日从最后一个生效时点回溯，保留来源事件摘要。节假日不生成状态变化。底层业务引擎已有的版本标号可能跨过被排除日期。每个对象的 `revision` 在本包内按修订顺序连续编号。展示与调查关联应使用对象、修订和摘要。
- 时间字段统一落为 UTC。合成日程把生效、观察、接收、修订记为同一模拟时点。事实可晚到，四个时间必须依次非递减。按 `revised_at` 排列的 `history` 保留每个对象的上一修订摘要。`days` 以实际生效的业务日聚合修订摘要，晚到更正只改变涉及的历史日期及新包。
- `CompileCalendar(b, spec)` 构建候选。`PublishCalendar(dir, b, spec, approvedSHA256)` 重新编译并比对外部摘要。`LoadCalendar(dir, b)` 只从落盘历史恢复，验证规范编码、金额、对象修订链、每日和包摘要，不根据当前时间重新生成历史。外部候选可再调用 `p.Validate(b)` 逐字段重放核对。调用方仍需比对独立保存的审批摘要，并在冻结时阻止后续发布。
- `p.At(template, effectiveAt, knownAt)` 同时限制生效时间和当时已知信息。`knownAt` 不能早于 `effectiveAt`。只有 `[p.Start, p.End)` 内已发生的修订可返回。到期后能读取 `expired` 记录，超出数据包时间范围返回不可用。返回的采购订单复制后交付。SSH 先取原引擎的快照时点，HTTP 与 MCP 按实时生效点读取。
- 默认种子 37，纽约时区。2027 年 2 月 22 日当地 08:52 批准，48 件 × 65 元，预留 3,120 元。09:04 撤回后预留和分配数归零，订单面额保留。09:49 再次批准，18:00 过期。SSH 快照每 6 分钟刷新，09:04 到 09:06 之间保留上个快照。

## 晚到与撤销

以下为第 2 代追加至 `facts` 的单项示例。保留原批准日程，将 `generation` 加一，`parent_sha256` 填上一包的摘要，并使用新的合成审核标签。单条事实的 `effective_at` 必须落在原日程的获批区间。每个区间只允许一次撤回及对该撤回的一次撤销。

```json
{
  "id": "synthetic-hold",
  "approval_ref": "synthetic-review",
  "template": "purchase-review",
  "action": "withdraw",
  "effective_at": "2027-02-22T14:00:00Z",
  "observed_at": "2027-02-22T14:01:00Z",
  "received_at": "2027-04-06T23:00:00Z",
  "revised_at": "2027-04-06T23:05:00Z"
}
```

第 3 代保留原事实并追加 `action=revoke`，新 ID 与新的合成审核标签均以 `synthetic-` 开头，`target=synthetic-hold`。保持相同模板和生效时间。观察时间不得早于被撤销修订，修订时间必须严格递增。程序从原日程恢复该区间的状态。按 4 月 6 日 23:00、23:05 和撤销修订完成后的知识时点查询 2 月 22 日 14:00，预留先后为 3,120、0 和 3,120 元。4 月 6 日已经结束的当日状态仍为过期。

## 落盘与回退

单目录最多 64 代，每包最大 4 MiB，单份输入最大 1 MiB，最多 256 条审核事实。发布先写私有暂存文件并刷新，再以同卷独占硬链接发布为 `sahara-calendar-000001.json` 等文件。要求本地文件系统支持硬链接。相同当前包再次发布幂等，竞争不同摘要时只允许一个写入成功。下一代只可延展获批日期范围或附加修订。会改变既有修订前缀的重排、撤销原记录、换种子、换时区及跳代均被拒绝。

重启忽略尚未发布的临时文件。若发现中间断代或文件损坏，冻结后续发布，保全现有目录，核对外部审批记录。将已知良好的连续版本复制至另一预置私有目录，复核 `show` 的历史与审批摘要，再切换实验目录。回退程序无需迁移生产数据库。目录内的校验和用于发现损坏，独立审批摘要仍须另存，防止整条链被替换或末尾版本丢失后误认旧版本为最新版。

## 实验记录

2026-12-29，Windows amd64、Go 1.27.5、`GOMAXPROCS=2`。下列命令使用独立的临时数据库和私有目录。

```powershell
$env:GOMAXPROCS = '2'
& scripts/test-windows.ps1 -Packages @('-count=1','-v','-run','^TestBusinessCalendar','-bench','^BenchmarkBusinessCalendar','-benchtime=20x','./internal/enterprise','./eval/enterprise')
& scripts/test-windows.ps1 -Packages @('-count=1','./internal/world','./internal/job','./internal/scenario','./internal/enterprise','./eval/enterprise')
go vet ./internal/enterprise ./eval/enterprise
```

- 六项顶层日历用例通过，五个兼容包全部通过。主样例从 2027 年 2 月 22 日至 4 月 6 日，排除 3 月 1 日和 29 日两个合成假日，共 30 个业务日、两个对象、240 次修订，每条都有来源。逐日和完整重放一致。另验证纽约与柏林秋季时差变化及加德满都的非整小时时差。
- 覆盖晚到与撤销、重启读取、历史前缀不可修改、并发发布、临时文件中断、损坏和断代回退。独立进程按相同输入完成预览、发布和重读。错误摘要返回 2，同摘要重发后仍只有一个已发布文件。
- 每项运行 20 次，编译平均 12.934 毫秒，累计分配平均 6,461,484 字节。单代落盘恢复平均 5.134 毫秒，累计分配平均 2,752,811 字节。该小样本不反映现场端到端时延或 64 代全部加载的峰值内存。Windows 本机关闭 CGO，未执行竞态检测。
- 早期样例把检查和复核放在同一角色，旧业务规则拒绝了该输入。拆成两个独立角色后首轮包摘要为 `356791e26395bfed6492fec74d8e692e98c56f06771838e2e4b3211594cc31eb`，历史摘要为 `65e96f1aaedfa9176196fc7e6541c4d1f8554c8705e42a64dce4359d5f3aa65b`。后续把滚动日的来源单列为 `inventory_rolling_schedule`。当前包使用本页命令所示的新摘要，历史摘要为 `2a8747891b228f74380d392ad38ef2f5524853e8b1792534218acc6f9c3c0324`。旧实验件需保留原样，重新审核新包并用独立目录重放。
- 本机证据位于 `dist/_enterprise-lab-01/`。`e25-tests.log` 和 `e25-diagnosis.log` 保留初次失败。`e25-tests-two.log` 保留首轮有效样例。`e25-final.log` 包含当前全部逐日摘要、目标回归与基准。`e25-compat.log` 记录兼容性。`e25-calendar.synthetic.json`、`e25-cli-show.json` 和 `e25-cli.log` 记录跨进程实测。

本轮仅覆盖隔离实验中的本地合成目录。未接入真实客户资料或独立审批系统，未改变线上发布路径，未完成 30 天连续运行或现场验收。
