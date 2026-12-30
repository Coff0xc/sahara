# Sahara 企业版隔离实验与恢复记录

最新补充包括[四进程混合故障演练](process-mixed.zh-CN.md)、[本机模型和预算](local-ranking.zh-CN.md)、[双语任务登记与盲评](capability-study.zh-CN.md)、[影子评测失败与撤回](r7-shadow.zh-CN.md)和[审批与现场材料](field-release.zh-CN.md)。这些工具只能支持后续核验，不能签发现场批准。

本轮可直接复核[任务投影](workflow-timeline.zh-CN.md)、[区域数据库与三轮回迁](regional-integration.zh-CN.md)、[合成草案](ai-drafts.zh-CN.md)、[受限修复](ai-remediation.zh-CN.md)、[虚构身份](identity.zh-CN.md)、[资源能力评测](capability.zh-CN.md)、[独立任务价值](value.zh-CN.md)、[分级协查](inquiry.zh-CN.md)和[研判调度](fairness.zh-CN.md)。下文的旧版交付记录按其原始代码摘要保留。

这份记录供本地开发和验证使用。当前基于 `2.14.0-dev`、提交 `5a5703b58c586907a03e85a19c74c5fb8fd3ec10` 及工作树，保留 Go 单程序和 schema 23 的单站模式。开发构建没有签发。没有向客户环境部署、发送摘要或接入实际身份目录。所有命令都应在获准的独立副本与私有临时目录中执行。

[任务清单](../enterprise-honeynet-worklist.json) 记录逐项变更、检查、证据、阻塞和回退。[原始入口核查](baseline-map.json) 覆盖 48 项任务。源码核对时有 111 个已修改文件与 97 个未跟踪文件，28 项任务直接涉及这些已有改动。初始保留了文件摘要、差异、白名单源码及回退件。已有验收表没有进入构建。实施期间工作区另出现 `internal/lureproto/ftp.go` 和 `internal/lureproto/protocol_test.go` 两处改动，未调整或归入本次开发。以每份构建清单的文件摘要确定实际输入。

## 第五次冻结的专项复查

E20 在固定代次完成万任务 500 页逐项对照。E21–E23 对应[七组区域联测](regional-chain.zh-CN.md)，单站物理主备与同库六站分开核验。全仓回归另发现 E36 新建实验库与查询并发时可能遇到锁冲突。修正限定在新库启用 WAL 的时段，单独复测并重新取样。后续证据按[任务清单](../enterprise-honeynet-worklist.json)中不同轮次的来源区分。

## 早期可复查版本

[开发构建](delivery-comparison.json) 和 [本轮回归与跳过项](delivery-checks.json) 对应 1,819 文件的白名单快照。源清单 SHA-256 为 `9af1f3fb979893f34d7834fb85c416f500fbc54a91e69072f6a52d674079039b`。Windows amd64 主程序 SHA-256 为 `e5cf5e2aaafb1bfbfe39d357d1a80cbdb9405aa3498d959a07230ff4f2b7fff5`。本机目录为 `dist/_enterprise-lab-01/delivery-build/`，`source.zip` 摘要为 `314def1400a983aaca375044179a3269a08934bc11cdf18071d18c61ec326fdf`。完成后可在仓库根目录执行以下只读核查。脚本按保留的开发记录核对两包每个成员、当前及回退件和离线工具，不能证明签名者或现场授权。

```powershell
python -B docs/enterprise-lab/verify_delivery.py dist/_enterprise-lab-01/delivery-build
```

| 本轮验证 | 通过 | 顶层跳过 | 嵌套跳过 | 失败 |
|---|---:|---:|---:|---:|
| 全仓覆盖率 | 1,505 | 68 | 7 | 0 |
| 浏览器、旧版本、协议客户端和 SDK 扩展回归 | 1,567 | 6 | 3 | 0 |

覆盖 53,082 / 72,731 条语句，即 72.984%。扩展回归的 9 个无测试包单列。上述两行重复覆盖相同测试，不相加。三种断联和 PostgreSQL 子测试另有同版本证据。其余 3 个顶层和 2 个嵌套项与下文的控制台阶段相同，仍未取得通过证据。42 项 Python 测试和交付核验器的独立合成负例通过。实际 Go 测试开始时的 [复算快照](replay-comparison.json) 与开发构建逐文件对比，差别仅在 `scripts/check_guides.py` 及其测试，全部 Go 输入和 8 件编译产物一致。两次构建共享本地缓存。

## M0 复现与退回

- E01 用同一本地工具链独立取源和构建两次。六个主程序覆盖 Windows、Linux、macOS 各 amd64 和 arm64，另有两个 Linux 辅助程序。升级前白名单保留 1,693 个文件，M0 是 1,707 个。两次八件摘要相同，另有六个旧主程序。清点过程和制品比对见 [M0 构建摘要](m0-comparison.json) 和 [M0 测试记录](m0-checks.json)。共享本机编译缓存，未在独立主机签发。
- E02 将公共任务注册从界面加载顺序中拆开。Node 22 和 24 均从旧脚本的五个用例扩展至七个。旧 QA 产物只在两个已知 Go 文件与摘要均匹配时设置独立模块，原件保留。新产物使用独立目录。全目录检查仍运行 `./...`。
- E03 普通和覆盖率模式各运行写入预算 30 次。每次 120 条、120 批，0、4.9、5、5.1 秒分别记录 120、120、122、122 次事务启动。多出的两次分别对应首次账本初始化和刷新。未归因的额外事务会被拒绝。原 WAL、索引检查及一万条种子保留，另有并发与刷新失败后恢复用例。
- E04 范围检查只处理离线受控资料，缺少驻留、位置、维护窗或容量声明都会给出阻塞。输出的 `field_authorized` 始终为假。不得将示例中的批准引用当作授权。
- E05 发布和规则持久化经 `internal/store` 统一提交。校验计划版本、节点代次和审批条件，审计、待处理标记和业务变更同事务写入。按精确修订确认本地装载。并发 24 次仅一次生效，旧版仅计划表恢复后可续写。旧单例规则在成对库上仍要离线迁移。消息外送须另取接收方回执。

**Windows 复验。** 使用项目所需 Go 1.27.5、Python 3.12 及已准备的依赖缓存。运行离线脚本前应将项目实际 Go 工具链前置，否则 Windows 包装脚本会禁止自动下载工具链。对于全新工作副本，先在隔离的构建环境按锁文件预取依赖，再离线验证。全量命令在干净副本和生成 QA 产物后的同一副本各运行一次。原始运行每轮 1,418 通过，62 个顶层跳过，0 失败。两个覆盖率结果均为 50,242 / 68,993 条语句。嵌套跳过另列。

```powershell
$env:GOROOT = go env GOROOT
$env:PATH = (Join-Path $env:GOROOT bin) + ';' + $env:PATH
$env:GOTOOLCHAIN = 'local'
$env:GOWORK = 'off'
gofmt -l cmd internal pkg eval
go mod tidy -diff
go vet ./...
node --test scripts/test-aidecoy-ui.cjs
python -B -X utf8 scripts/check_guides.py
& ./scripts/test-windows.ps1 -Packages @('-json','./...')
$cover = Join-Path $env:TEMP ("sahara-" + [guid]::NewGuid() + ".out")
& ./scripts/test-windows.ps1 -Packages @('-json',"-coverprofile=$cover",'./...')
& ./scripts/test-windows.ps1 -Packages @('-count=30','-run','^TestOrdinaryIngestWriteBudget$','./eval/capacity')
& ./scripts/test-windows.ps1 -Packages @('-cover','-count=30','-run','^TestOrdinaryIngestWriteBudget$','./eval/capacity')
```

在测试副本执行 `python -B scripts/swarm-qa.py` 生成 QA 产物后重复全量检查。仅存有旧版两个辅助程序的开发目录，可先执行 `python -B scripts/swarm-qa.py --isolate-legacy`。浏览器复验还需将 `SAHARA_UI_PYTHON` 与 `SAHARA_UI_CHROMIUM` 分别指向装有 Playwright 的 Python 和隔离测试浏览器。

**取源与核对。** 在任何改动之前，先在仓库外未占用的私有路径用 `python -B scripts/preview_source.py OLD` 保留旧件。改动后执行 `python -B scripts/enterprise_baseline.py NEW --original OLD` 和 `python -B scripts/enterprise_baseline.py NEW --verify`，其中 OLD、NEW 是不同的绝对路径。两次构建必须在同一工作树状态完成，缺件、多件和摘要不符均应停止。不要拿当前快照反向充作升级前快照。

**回退。** 先停止新写入和任务领取，保留现有程序、数据库、配置、签名审计、密钥、操作员登记和未处理队列。核对新增和撤销事项再恢复到另一私有目录。验证版本、审计和单一写权后才切换。旧程序只与配套数据使用。发生保全时先复核保全范围，不能用旧版清理带新保全记录的库。开发实验目录及源快照不包含客户恢复授权。

## M1 单站控制台

### E06 至 E09

1. 在独立测试中心按既有流程登记合成节点和具名账号。`TRAP_ENTERPRISE_SITE` 接受 `tenant/region/site/residency`。每个控制库只绑定一个站点。`TRAP_ENTERPRISE_ZONES` 是逗号分隔的允许区，默认 `dmz,office,business,identity`。未配置的新单机保留原有路径，不能从 HTTP 输入选择绑定。
2. 管理员在目录页查看企业、区域、站点、安全区、节点及服务实例。先从 `GET /api/v1/enterprise/inventory` 核对目录版本、计划版本、登记代次与允许区。把带操作号及批准引用的分配提交到 `POST /api/v1/enterprise/inventory/preview`。核对差异后携带原请求与返回摘要 `PUT /api/v1/enterprise/inventory`。409 时重读目录预览，不能用旧摘要覆盖。重复操作核对回执。
   具名 OIDC 组织管理员可以在节点管理页或已确认归属的目录页单独更名。企业模式需要当前站点的目录读取及分配授权。先核对节点 ID、当前名称、登记代次和名称修订，确认新显示名称。名称限 64 UTF-8 字节，不含控制字符，请使用不含密钥或人员隐私的业务别名。更名事务仅更新显示标签，完整签名历史和原目录修订保留；节点凭据、登记代次、实例 ID、已有事件和服务分配持续使用原引用。下次确认目录修订时记录新的名称。`GET /api/v1/nodes/{node_id}/label` 核对名称历史，`node_renamed` 审计含原名称、新名称、独立名称修订、具名操作人、授权修订、站点范围和请求编号。跨区域、站点或驻留归属迁移仍需独立研发与验收。
3. 已确认的分区、已装载业务依赖和双端留存的交接分别展示。未确认归属不计入覆盖，缺少代次不自动猜测。交接视图限最近 128 个引用，严格授权模式下隐藏行为视图。
4. 按 [区域授权与保全](authorization.zh-CN.md) 设置绝对私有路径 `TRAP_ENTERPRISE_POLICY_FILE`。启用记录持久化后，删变量不能绕过权限检查。证据保全与操作员停用需单独确认。按 [事件信封](event-envelope.zh-CN.md) 核查来源和历史谱系，旧记录来源可为未知。生产采集仍走原处理链。

### E10 至 E13

```powershell
foreach ($mode in 'scope','plan','lifecycle','region','offline') {
    Get-Content -Raw "eval/enterprise/$mode.synthetic.json" | go run ./eval/enterprise $mode
    if ($LASTEXITCODE -ne 0) { throw "检查未通过 $mode" }
}
```

导入前阅读 [单站画像和差异](planner.zh-CN.md)。输入仅允许授权位置及范围，不自动寻找运行位置。`POST /api/v1/enterprise/plan/preview` 只做预检。以下发布动作限与合成节点配套的隔离控制端，需要两个独立账号。

| 执行人 | 请求及复核 |
|---|---|
| 区域审批员，`review/placement` | `POST /api/v1/enterprise/releases/review` 使用 `action=preview` 及 `request`。核对版本、目录、差异、节点及摘要。再次提交 `action=review`、原 `request`、`plan_sha256` 与 `confirm=true`，保留审批编号。 |
| 站点发布员，`publish/placement` | 在 `POST /api/v1/enterprise/releases` 独立预览，再送 `action=trial`、`review_id`、`plan_sha256`、原 `request`、`confirm=true`。审批最多有效 15 分钟，不能超过画像期限。 |
| 当前有权的发布员 | 试用核对后，以相同编号、摘要和确认提交 `promote` 或 `rollback`，不带 `request`。审批过期后仍可按当前授权停止试用。对账成功前不要降级程序。 |

服务器重新生成计划，检查审批人、权限、节点、修订与原始输入。403 先核对账号和授权。409 后检查实际修订及已有收据。422 要修正输入。纯退役按 [生命周期复核](lifecycle.zh-CN.md) 单独完成保全、撤销和清理证据。离线工具不会执行安装、停机或卸载。

## M2 地区与总部

- E14 至 E16 依次验证 [跨区批次](region.zh-CN.md)、[断联与检查点](offline.zh-CN.md) 和 [签名摘要](summary.zh-CN.md)。为合成实验新建私有演示目录，把 `TRAP_ENTERPRISE_OVERVIEW_DIR` 设为其绝对路径，核对同一租户的 `trust.json`、`window.json`、`summaries.json`。窗口失效需重新生成。任何签名或格式错误均不提供部分结果。
- E17 显式授予 `overview/summary` 后打开区域治理，读取 `GET /api/v1/enterprise/overview`。总部看到地区合计，区域仅见本区站点，站点仅见本地。只用有效分母与分子求比率。缺报、陈旧、冲突单列，无有效样本时不显示零值。重新登录刷新权限，退出后核对界面已清空。
- 值班交接由有 `handoff/cases` 的具名区域管理员执行。测试使用本地 TLS 和合成 OIDC 登录。`GET /api/v1/enterprise/duty?offset=0` 每次最多 20 个未结案件。只选择本站有 `investigate/observations` 的有效分析员。`POST /api/v1/enterprise/duty` 包含 `case_id`、UUID `operation_id`、`expected_version`、`assignee`、`task` 与 `due_at`。任务限 `triage`、`verify`、`handoff`，期限是未来 365 天内的 Unix 秒。重复发送相同操作不会重复指派。交接后重新读取版本并查审计。指派历史和配套期限保存在同一事务，未向接班人发送外部消息。
- E18 [六站联合演练](regional-drill.zh-CN.md) 分别连跑三次。24 个节点的目标站变更没有影响另五站。欧洲两站在总部从过期恢复，重放及更正后为 84 个合成请求和 8 个拒绝。时间为模拟，不能作为真实 24 小时演练或准确率。

## M3 容量与区域数据

- E19 运行 `python -B eval/capacity/enterprise_reconcile.py REPORT`，可传既有报告或演练目录。退出 1 表示证据不足，2 表示输入无效。缺少五席混合查询、10 万历史会话、持续三轮与断联序列时不得签发容量。保留原始报告，不改原统计。
- E20 见 [工作流分页与时延](workflow-timeline.zh-CN.md)。投影失效返回 409，重新取第一页。首次读取和常规翻页分别计时。优化后两组写入 P95 相对初版超过 10% 增幅，仍需固定到达率和内存测量。
- E21 至 E22 见 [v23 快照核对](migration.zh-CN.md) 与 [区域事务与接管](regional-store.zh-CN.md)。实验库没有接管控制中心、客户站点或真实待发队列。
- E23 现场负责人可按[接管与回迁手册](failover.zh-CN.md)准备故障域、验收输入和逐轮记录。同机临时主备已核验，跨主机故障域和外部仲裁仍待验证。

本机原始日志保存在 `dist/_enterprise-lab-01/`，仅供本地复查。测试故障目录可能含临时配置，禁止公开分发。M0 与后续集成测试均按实际源码分开记录。尚未取得三连跨平台 CI、竞态检测、现场授权、人工独立验收或连续 30 天证据。

## 控制台和旧版兼容性复验

[控制台快照](console-comparison.json) 包含 1,802 个文件。[集成记录](integrated-checks.json) 分开保留默认覆盖率、带浏览器和历史程序的回归、补测及失败尝试。覆盖率运行 1,489 项通过、68 项顶层和 7 项嵌套跳过、0 失败，覆盖 52,503 / 72,076 条语句。独立副本的扩展回归有 1,551 项通过、6 项顶层和 3 项嵌套跳过、0 失败。不同运行有重叠，不能相加。补测后仍有外部发现、公共规则源、schema 7 对应发行程序三个顶层用例，以及两项 POSIX 权限子测试缺少本机通过证据。

- 旧工作流测试只装载少量脚本，漏掉操作员组件。修复夹具和案件清空逻辑后，用 Node 22.24.0 及 24.19.0 各复跑 7 项任务测试和 Chrome 的英文桌面、中文窄屏及键盘流程。确认真实注销时延迟的合成导出响应不会触发下载或回填数据。
- Windows 运行前通过 `Resolve-Path -LiteralPath` 取得私有程序的规范绝对路径，核对摘要后再赋给 `SAHARA_TEST_SITE_EXECUTABLE` 和 `SAHARA_TEST_SITE_SHA256`。原共享构建目录未通过场景编辑器权限检查，混用斜杠也导致模拟登录登记拒绝。保留原权限要求。另一次工作树编译正逢 FTP 文件调整而失败。重跑时在独立的白名单副本中执行。
- `python -B -I eval/clientcheck/history.py --output OLD_PROGRAMS` 要求保留完整本地 Git 历史和与老锁文件匹配的模块缓存。首轮依赖不齐，补齐后核对 `HISTORY.json` 的固定 SHA-256 值 `8e3d63907021b9442bad9898dc3a722c1cc1c58972bb6b17478a1257c77aacb2`。为每个版本配置 `SAHARA_V<版本>_BINARY`、`SAHARA_V<版本>_SHA256`，另配经核真的 `SAHARA_V22_BINARY`，设置 `SAHARA_TEST_SCHEMA_HISTORY=1` 和 `SAHARA_TEST_SCHEMA_MATRIX=1`。11 至 21 的写入测试 12 项，11 至 22 的降级矩阵 13 项，均包含两个 19 版本。22 版控制库、站点升级和 Windows 向导另有 3 项通过。拒绝错误降级的用例通过不代表可以让旧程序读取任意新版数据。
- `go test -race` 在 Windows 环境启动失败，临时提供编译器后仍遇到运行时地址分配错误。没有关闭系统防护或改测试门槛。还须在独立原生环境复核。

## M3 至 M5 本地工具

| 任务 | 本轮可执行入口 | 限制 |
|---|---|---|
| E24 | [区域容量复算](capacity-tiers.zh-CN.md) | 仅检查预算与输入证据。九份合成夹具预期退出 1，规格表为空。 |
| E25 | [业务日历与恢复](calendar.zh-CN.md) | 30 个模拟业务日、两类对象和 240 个修订。私有实验目录，未授权现场发布。 |
| E26 | [采购和制品核对](review-chain.zh-CN.md) | 12 个案例、16 次进程调用。跨区在线投影和跨批持久交接仍待实现。 |
| E32 | [七类事件与证据索引](classification.zh-CN.md) | 仅在站内复算。没有将离线推演计入生产告警。 |

可用 `go build -mod=readonly -trimpath -buildvcs=false -o enterprise.exe ./eval/enterprise` 从开发快照构建工具。此次 Windows 本地工具位于 `dist/_enterprise-lab-01/offline-tools/enterprise-windows-amd64.exe`。从两个隔离副本重建，SHA-256 均为 `4598eae4211db513cd10b2e2d0d663400fdeb6d36795940ddadf848e366e5481`。与合成目录配合使用，不能用它指向真实站点。

## 打包与回退核验

工作区中并行产生的 `docs/honeynet-consistency-upgrade.zh-CN.md`、`internal/lureproto/ftp.go`、`ftp_control.go`、`session.go`、`smtp.go`、`protocol_test.go` 保留其实际内容。文档校验器现在识别独立的 HTML 锚点，区分大小写并忽略围栏代码、注释和无效标记。没有改写该专项文档。开发取源清单按白名单收集当前工作树，不包含客户状态、独立审批、现场记录或许可签发。源码存档不替代完整仓库和历史依赖缓存。

`dist/_enterprise-lab-01/delivery-build/` 中的 `bin` 放置当前主程序及辅助程序，`rollback` 放置升级前六个主程序。`source.zip` 和 `original-source.zip` 分别保存当前与原始白名单源码，含 `source/`、`SOURCE-SHA256SUMS` 和 `capture.json`。先核对 `ARCHIVE-SHA256SUMS` 与独立保留的记录，逐件解压到两个新的私有目录，避免覆盖工作树。以下示例要求 `$out` 和 `$prior` 均为仓库外未占用路径，`$artifacts` 指向制品目录。

```powershell
$archive = Join-Path $artifacts 'original-source.zip'
$expected = 'f539a98c5574ef03f82ef7e152ef353e77909399653acae92a5437522f278464'
if ((Get-FileHash -LiteralPath $archive).Hash.ToLowerInvariant() -cne $expected) { throw '旧件摘要不符' }
if ((Test-Path -LiteralPath $prior) -or (Test-Path -LiteralPath $out)) { throw '请使用全新目录' }
Expand-Archive -LiteralPath $archive -DestinationPath $prior
python -B scripts/enterprise_baseline.py $out --original $prior
if ($LASTEXITCODE -ne 0) { throw '构建差异，停止切换' }
python -B scripts/enterprise_baseline.py $out --verify
if ($LASTEXITCODE -ne 0) { throw '核验失败，保留两侧' }
```

该操作按当前完整 Git 工作树重建并核对旧件。还须与独立保存的源清单及程序摘要逐项核对，避免工作区后续改动被当成本次版本。恢复服务须遵守本页 M0 的停写、保全和唯一写权要求，绝不能用压缩包直接覆盖运行库。
