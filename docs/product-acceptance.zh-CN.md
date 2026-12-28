# Sahara 2.14.0-dev 产品操作与验收清单

本清单针对控制库 23 的本机试点。运行前核对随包 PREVIEW.json、SHA256SUMS 和另行保管的清单摘要。未签名预览只适合在授权隔离环境验证。下表给出可复查的操作入口与测试位置，执行结果以同一源码摘要的运行记录为准。

工作台入口见[撒哈拉控制台](swarm-console.zh-CN.md)。[站点治理与数据](swarm-data.zh-CN.md)、[业务场景与本机模型](swarm-business.zh-CN.md)、[接收端回执](swarm-receivers.zh-CN.md)和[同条件对照](swarm-benchmark.zh-CN.md)分别给出验证步骤与适用范围。

## 新站点和首宗调查

使用专用账户和[私有目录](private-dir.zh-CN.md)。以下示例在 Windows 解压目录执行，站点目录必须尚不存在，公钥文件放在另一个已有私有目录中。在 Linux 包目录将程序名换成 `./sahara` 并使用对应绝对路径。

```powershell
.\sahara.exe version --json
.\sahara.exe setup --site D:\Pilot\site --enable-mcp
.\sahara.exe case-key --site D:\Pilot\site --public D:\Trust\site.pub
.\sahara.exe start --site D:\Pilot\site
```

1. 依照[首次连接](setup-wizard.zh-CN.md)使用站点实际输出的地址和登录材料。保持启动窗口打开。在另一窗口运行[站点自检](self-test.zh-CN.md)，记录返回的事件编号。管理台按 Ctrl+K 搜索当前角色允许的工作区。
2. 从事件检索打开会话，按[第一宗调查](first-investigation.zh-CN.md)建立案件。在证据覆盖中查看留存、来源、权限结果和复核。普通自检事件不带企业业务快照，从该案创建防御回归应得到未知。
3. 在[场景管理](scenario-management.zh-CN.md)选择制品目录、数据目录或设备维护。检查角色、依赖、权限和时区，编辑后重新预检。审批前核对摘要、部署节点和有效期，发布后等节点报告已加载的版本。回退后同样复核实际版本。
4. 要验证跨协议业务回归，先将带工作流绑定的合成清单与场景一起审批。用正常客户端读取对象、完成受控交接和只读复核，并保留不同业务修订的读取与拒绝记录。以早于拒绝的成功读取为回放起点。仅有同一来源、无绑定、断开的交接或缺少对照须保留缺口。可执行用例见下方。
5. 调查员创建回归，由另一位具名审批员批准运行。运行后由审计员核验，审批员签收。发布登记只关联已获批版本，后续人工观测单独记录。可下载冻结案卷和结果，在独立机器用预先信任的公钥复算。

```powershell
.\sahara.exe case-verify --public D:\Trust\site.pub --coverage case.json
.\sahara.exe case-verify --public D:\Trust\site.pub --manifest index.json --sign-site D:\Pilot\site part1.json part2.json
.\sahara.exe case-verify --public D:\Trust\site.pub --manifest index.json part1.json part2.json
.\sahara.exe defense-review verify-regression --case case.json --case-public D:\Trust\site.pub --report result.json
```

签名登记只在停机时进行，已登记的站点不能重复覆盖。将示例中的站点目录换为实际路径，在站外私有目录存放分段案卷和新清单。`--sign-site` 原地使用已登记的控制端密钥，独立签名方可改用 `--sign-seed FILE`，两者互斥。复验时省略签名参数，按原顺序提交全部案卷。把公钥从可信渠道交付给核验员。私钥、试验登记文件、适配器身份和日志不得放在项目目录或共享下载目录。

## 功能与可重复检查

| 工作 | 真实入口和检查内容 | 自动化证据入口及边界 |
| --- | --- | --- |
| 构建与版本 | version、setup、start、独立安装、旧库升级和停机恢复 | scripts/build-preview.py 两次构建，verify-preview.py 核对归档，eval/clientcheck 复查记录。编译成功不能代替相应操作系统上的运行 |
| 站点与治理 | 节点拓扑、监听、策略代次、实际回执、批次审批、[设备管理](fleet-cli.zh-CN.md)、[人员](operator-access.zh-CN.md)、[组织登录](operator-sso.zh-CN.md) | TestSiteTopologyCurrentRegistration、TestFleetEnrollmentReceiptsVerified。心跳、监听和策略匹配分开显示。组织目录联调依赖获准租户 |
| 遥测和查询 | 运营报告中的遥测、窗口及时区、汇总文件对照、analytics 离线导入 | TestTelemetryRestartAndReceiptWindow、BenchmarkTelemetryLedger、BenchmarkAnalyticsPipeline。进程计数最多保留 65536 条请求回执，持久批次见 TestTelemetryDurableIngressRestartAndBoundary。缺失时段不能计作零，签名快照见 TestTelemetrySignedSiteAndRestoredLineage |
| 客户端和服务 | [协议目录](protocol-catalog.zh-CN.md)、HTTP、SSH、MCP、Redis、MySQL、FTP、SMTP、Telnet、文件与云清单、本机 DNS 和 PostgreSQL | 正常客户端矩阵及 TestNormalModelsLoopback、TestDNSNormalResolver、TestPostgresNormalClient。限定业务操作和版本范围，独立回环模型需要单独启停，受管模式见 TestManagedLoopbackLifecycle |
| 场景 | 资源清单、合成业务日历、模板、预检、审批、版本核对和回退 | TestEnterpriseWorkflowRetainsViewsAcrossProtocols 覆盖三协议、旧快照、权限拒绝、从实存事件导出签名案件、重复执行与验签。TestDeviceHandoffReadOnlyWorkflow 检查维护流程 |
| 调查和证据 | 案件分派、交接、覆盖、[来源复核与撤回](swarm-evidence.zh-CN.md)、独立验签、[静态检疫](quarantine.zh-CN.md)和分析报告 | TestCaseSourcesRetainedConflictPrunedAndWithdrawn、TestCaseQueueBrowser。外部引用单独核对。[离线关联对照](swarm-association.zh-CN.md)仅使用合成档案 |
| 管理台 | 七组导航、角色筛选、键盘检索、窄屏操作、注销清理 | TestOperatorConsole、TestOpsReportConsole、TestScenarioManagementBrowser 等使用 Chrome 和实际控制 API |
| 防御验证 | 案件内选择回放起点，防御验证页审核、复验、登记、跟踪 | TestDefenseRegressionsAPI、TestRegressionReproducibleAndIndependentlyChecked、TestRegressionRetainsLegacyCatalog。19 项合成正常任务、30 个权限标签，现场观察另计 |
| AI 应用 | 另一窗口运行 `sahara serve trial --site SITE`，在 AI 试验页登记，依照[适配器演示](managed-ai-trials.md)生成正常观察并提交，封存、评分、独立标注、查看模型用量 | TestAITrialConsole、TestNormalAITrialRegistrationAndVerifiedPairedScore、TestOwnedApplicationRegistrationBindsPlan。8 域共 200 项合成任务，未观测的配对保留在分母中，费用缺失显示未知。实际模型质量与独立人审仍需补足 |
| 运营和对接 | 外部观测、siem import、接纳及缺口、周报月报、[通知和接收端矩阵](operations-integration.zh-CN.md) | TestExternalObservationsConsole、TestExternalObservationAPI。只接收明确授权的脱敏导出；正式租户和独立人员对照另行验收 |

## 升级、备份与回退

先停止采集和试验监听，再停止管理端，保留原目录和匹配的程序。停机后运行以下命令，新文件和恢复目录必须尚不存在。恢复可能使旧身份重新有效，只有在确认该风险、隔离验证并准备重新核对撤销名单后才使用最后一个参数。

```powershell
.\sahara.exe site-snapshot keygen --key D:\Trust\recovery.key
.\sahara.exe site-snapshot create --site D:\Pilot\site --key D:\Trust\recovery.key --output D:\Backups\site.tar.age
.\sahara.exe site-snapshot verify --input D:\Backups\site.tar.age --key D:\Trust\recovery.key
.\sahara.exe site-snapshot restore --input D:\Backups\site.tar.age --key D:\Trust\recovery.key --restore-to D:\Pilot\recovered --accept-identity-rollback
.\sahara.exe verify-audit --site D:\Pilot\recovered
```

恢复后逐项核对节点状态、审批、案件公钥、回归报告、试验记录、已授权外部观测及最近的留存检查。站点之外的独立样本库、适配器身份和 CLI 指定目录单独备份。先隔离原站再启动恢复站，避免同一身份并行运行。

控制库 22 使用[新目录升级](site-upgrade.zh-CN.md)，独立中心使用[停机迁移](control-upgrade.zh-CN.md)。回退应停新站并使用升级前完整备份与匹配程序，核对并单列切换后产生的新增记录。禁止让旧版打开已启用新账本的目录。

## 验收范围

按源码和程序摘要分开保存普通测试、竞态、浏览器、短时故障恢复、历史升级及容量记录。离线聚合吞吐和在线接纳容量分别报告。现场长期运行、多副本共享状态、企业存储、真实硬件与租户、独立人员效率、签名发行均须匹配实际授权和环境。详见[试点验收](pilot-acceptance.zh-CN.md)。
