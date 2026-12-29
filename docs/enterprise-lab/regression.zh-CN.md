# E39 双线签收回归

现有 `defensereview.CheckBuild` 会核对签名、固定输入、已签收结果和实际策略差异。生产 `defense-regressions/check` 会核对当前案件修订。E35 的合成交付视图只证明业务记录，缺少该回归所需的授权读取与拒绝对照。这里保留 E35 原件，单独生成 E25 投影支持的合成对照案卷，两套材料分别验签，均须通过。

## 固定材料与命令

六个逻辑站点各取一份已签收的 `case-purchase-01` 和 `case-build-01`。同编号分属不同站点和任务，按槽位及模板固定顺序。每线六个正例不含缺证、未签收或重复案件。同一合成场景跨六站复算，不能据此宣称覆盖六种业务环境或六家客户。

每个对照案卷有初始批准、五秒后的模拟拒绝以及随后撤回的真实日历投影。读取与拒绝是显式构造的规范化测试输入，未向服务发请求。独立临时密钥分别代表实验室签发方和复核方，`MakeAudit` 复核证据，`NewRegression` 和 `Advance` 依次执行模拟创建、批准、运行、核验、签收。这些步骤不能替代真人独立审批。未调用发布或共享。

PowerShell 7 在仓库根目录执行以下命令。首次生成后将固定清单摘要、两把公钥与材料分开留存。旧文件必须保留，复核时从原始信任记录取值。

```powershell
$lab = 'dist/_enterprise-lab-02'
[void][IO.Directory]::CreateDirectory($lab)
$exe = "$lab/e39-enterprise.exe"
go build -o $exe ./eval/enterprise
$frozen = "$lab/e39-" + [guid]::NewGuid().ToString() + ".json"
& $exe regression freeze | Set-Content -Encoding utf8NoBOM $frozen
$approval = Get-Content -Raw $frozen | ConvertFrom-Json
$pin = 'da87e0fa4858b5e30cf44e66894624df0a9c25508fbfac40e0fc6939200e2dec'
$site = $approval.site_public_hex
$reviewer = $approval.review_public_hex
Get-Content -Raw $frozen | & $exe regression verify $pin $site $reviewer
```

信任的摘要是 `BuildPlan` 紧凑 JSON 的 SHA-256，变化阈值 0。此摘要固定输入及预期结果，完整材料另验签，整包字节会随临时密钥改变。CI 测试固定摘要，禁止用待验文件中的摘要覆盖。`freeze` 仅生成独立候选。正常更新应另行保管新材料，说明差异、重新复核审批后再切换基准；本工具没有自动换基准操作。

`verify` 退出 0 表示离线基准通过，1 表示已得出阻断结论，2 表示参数、结构、信任或处理失败。清单、两个公钥、嵌套 JSON 表示均独立检查。过期、撤销、缺件及缺证均阻断。结果包含复算摘要、审核依据、正常任务及损失数，变化时保留 `CheckBuild` 提供的首个差异。试验固定 2027-02-23 15:00 UTC，过期测试使用模拟起点后 30 天的边界，与现场连续运行证明无关。

## 当前修订

离线永远报告 `live_source_checked=false`。`CheckRegression` 的第二条路径要求调用端提供已绑定的本地控制库存储。每站同一只读事务重查 `enterprise_inventory` 归属、两套 `investigation_cases` 的锚点、创建时间与修订，以及 `defense_regressions` 的签名归档和修订号。任一变化阻断同站成对材料，其他站仍单独复核。当前修订不接受外部文件自报。跨站实时一致性、客户预发布环境及生产页面接线尚未验收。

```powershell
./scripts/test-windows.ps1 -Packages @('-count=1','-v','-run','^Test(RegressionCLIAndCurrentRevisions|RegressionFreeze|RegressionReproducibleAndIndependentlyChecked|DefenseRegressionsAPI|DefenseRegressionVerifyCLI)$','./internal/enterprise','./eval/enterprise','./internal/defensereview','./internal/control','./internal/app')
```

本地六个独立 SQLite v23 临时库已通过初始复核。使用 `Store.ReviewCase` 在一站建立关联后，10 项保持通过，2 项因修订变化阻断。撤回关联产生新修订，旧签收仍不能自动复用。档案原字节保持不变。回退时停用本地候选，保留此前获准的清单、签名、摘要和审计，继续既有回归核验。

证据在忽略目录 `dist/_enterprise-lab-02`。`e39-freeze-01.log`、`e39-freeze-02.log` 的独立密钥材料得到同一计划摘要。`e39-cli.log` 中独立进程首次生成 4,971 ms，复算 1,207 ms，采购、制品各 6 份通过，变化 0，阻断 0，错置公钥返回 2。每案策略目录重复核验相同的 19 个正常控制，额外损失 0，不累加为独立用户任务。`e39-regression-01.log` 与 `-02.log` 保留并行接线期的编译错误，第二轮本项核心、CLI、数据库和签收策略测试已通过。

第三轮 `e39-regression-03.log` 保留并行开发中 `factbench` 缺少 `split.incident` 的编译错误。在另一份隔离的冻结源码副本中仅替换 E35、E39 新增实现、测试和当时的分发入口，原命令五包全部通过，见 `e39-regression-04-frozen.log`。这次复验不代表全工作树通过。
