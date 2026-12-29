# E35 合成案卷交付与离线复算

本地命令只生成和核验 E26 合成材料，复用 `casework.Sign`、`SignManifest`、`VerifyManifest` 以及签名段内的 `casework.Verify`。现场操作员、跨区协查回执、生产控制台与客户签收不在本次验证范围内。当前线上认领、并拆预览、审批、撤销和导出逻辑保持原状，另跑已有回归；本地页面仅作只读核验。

## 最短演练

在仓库根目录用 PowerShell 7 执行。真实密钥、客户材料和网络连接均不需要。

```powershell
$lab = 'dist/_enterprise-lab-02'
[void][IO.Directory]::CreateDirectory($lab)
$exe = "$lab/e35-enterprise.exe"
go build -o $exe ./eval/enterprise
& $exe delivery demo 1
& $exe delivery export 1 | Set-Content -Encoding utf8NoBOM "$lab/e35-export.json"
$issued = Get-Content -Raw "$lab/e35-export.json" | ConvertFrom-Json
$site = $issued.site_public_hex
$receiver = $issued.receiver_public_hex
Get-Content -Raw "$lab/e35-export.json" | & $exe delivery verify 1 $site $receiver
Get-Content -Raw "$lab/e35-export.json" | & $exe delivery page 1 $site $receiver | Set-Content -Encoding utf8NoBOM "$lab/e35-page.html"
```

只在本次受控生成时记录两个公钥。离线核验应使用另行保管的原始公钥，禁止从待验件重新选择信任依据。每次生成使用两对独立的临时 Ed25519 密钥，不持久化私钥。`unsigned` 与 `export` 的区别是只生成站点签名和清单，保留应签未签状态。每次新生成应独立保管对应公钥。站点号 1 至 6 对应 E18 的 site-1、site-2、eu-1、eu-2、na-1、na-2。

- `verify` 和 `page` 返回 0 表示材料及签收状态符合该演练，仍有 7 例按设计拦截。返回 1 表示存在应签未签的案件。返回 2 表示结构、公钥、签名、材料或复算不一致，整批暂停。报告始终 `field_authorized=false`。
- 先验证固定顺序的签名案件和附件，再重新生成对应站点的 E25 日历和 E26 事件。逐项检查保留事件、业务修订、已知时间、缺口、判断和前版摘要。只有最新视图有一次可核实的业务回执且缺口为空，才可附独立接收方签名。接收签名绑定案件、证据修订、清单摘要和模拟签收时间。错误材料即便重新取得站点签名，也会被复算阻断。
- 证据修订与操作员复核修订分开。历史版保留当时可见材料。E26 只有合成读取记录，本工具按记录分配独立的本地演练会话，不据此推断跨区交接或人员归属。业务回执与接收人签收分开计数。重投不重复签收。
- 时间为 2027-02-22 起的模拟业务时间。采购 03 保留纽约 09:04 的实时撤回和 09:00 旧快照，09:06 刷新至零。制品 03 在首个水位缺原件，第二版补证。两线 05 在清理原件后均禁止签收。

## 复验与回退

```powershell
./scripts/test-windows.ps1 -Packages @('-count=1','-v','-run','^Test(Delivery|CaseGroupingRechecksBothSnapshotsAndWithdraws|CaseAssignmentConcurrencyAndAuditRollback|CaseManifestDetachedSourcesAndTampering|RedactedCaseVerify|EnterpriseRegionalSignedRecovery|ReviewMatrix)','-bench','^BenchmarkDeliveryVerify$','-benchmem','-benchtime=3x','./internal/enterprise','./eval/enterprise','./internal/casework','./internal/control','./internal/store')
```

本次 12 案共 16 个视图，HTML 记录、导出及复算逐项相等。采购 01、06 和制品 01、03、06 共 5 份模拟签收，其余 7 份保留缺口。三地区六站生成 72 案，欧洲一站第二版回执恢复后，其他五站材料摘要及当地旧版均未改写。该测试为六个本地副本，未验证真实网络或客户身份。

忽略目录 `dist/_enterprise-lab-02` 的 `e35-delivery-01.log` 和 `e35-delivery-02.log` 分别保留初测和优化后结果。Windows amd64 上 3 次复算每批 12 案，平均 207,447,967 ns/op 和 116,573,725 B/op。只编译所需两天的业务观测后，平均 31,333,367 ns/op 和 16,617,741 B/op。完整日历和两日投影的逐案对照已通过，授权截止和时区未改变。`e35-cli.log` 记录独立进程的签收、缺签、公钥不符分别退出 0、1、2，页面输出在 `e35-export-page.html`。无数据库迁移。回退时停用 `delivery`，保留原始签名段、附件、历史版本和公钥，人工核验后再决定是否共享。
