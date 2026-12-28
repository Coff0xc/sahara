# Sahara 第二轮工程交付与验收说明

**适用范围为本地 `2.14.0-dev` 开发快照，控制库 schema 23。** 首轮结论适用于[旧控制库 22](implementation.zh-CN.md)。预览可用于自有隔离设备上的合成任务和恢复试验，尚未签发正式稳定版。每次验收都应另存实际源码摘要、程序摘要、测试环境与失败记录。不得将较早构建的通过结果借给新构建。

## 先选一个要完成的任务

| 使用者 | 从哪里开始 | 什么时候算完成 |
| --- | --- | --- |
| 个人开发者 | [核对并取出预览包](../local-preview.zh-CN.md)，在 Windows 打开 `START-HERE.html`。需要将经核准的程序复制至新的私有目录时使用[离线安装向导](../wizard-install.zh-CN.md)，再通过[首次站点设置](../setup-wizard.zh-CN.md)建立独立站点。 | `local --sample` 明确写入一条示例事件，按编号找到会话并[立案、移交、复核](../first-investigation.zh-CN.md)。正常停止并重启后仍能查到，按[备份向导](../site-snapshots.zh-CN.md)试恢复到新目录。 |
| 站点负责人 | 先做[容量规划](../capacity-plan.zh-CN.md)和[权限分工](../operator-access.zh-CN.md)。独立 HTTPS 中心再考虑[设备交接](../fleet.zh-CN.md)、[组织登录](../operator-sso.zh-CN.md)、[告警](../notification-policy.zh-CN.md)及[外部交付](../siem-delivery.zh-CN.md)。 | 按角色核对接纳与拒收、复核审批和审计、备份及对账，在实际设备预登记[试点](../pilot-acceptance.zh-CN.md)。模拟环境的通过结果不批准现场上线。 |
| 安全研究员 | 查看[论文索引](README.md)、[源码基线](source-audit.zh-CN.md)、[独立试验](../../eval/study/README.md)与下文的可证伪问题。 | 对外报告给出预登记的版本、对照、分母、失访、未知、失败及误差区间，能用获准分享的汇总材料复算。 |

已有站点先确认拓扑和上次使用的控制库版本。由 `setup` 建立的站点请读[本机迁移](../site-upgrade.zh-CN.md)。独立控制中心请读[停机升级](../control-upgrade.zh-CN.md)。保留原库、原版本、独立密钥和可信的最新授权记录。**程序回退、数据库恢复、授权回退是三件不同的事。**

## 源码变动如何影响产品

[原审查](source-audit.zh-CN.md)逐项列出基线的 51 个 `internal` 一级目录。当前快照有 69 个。下表补充新增的 18 个，按职责说明如何接入原有代码。目录数不衡量功能完成度。

| 新增目录 | 与原有执行路径的关系 | 独立验收问题 |
| --- | --- | --- |
| `privatefile`、`siteprocess` | `app`、`sqliteutil`、`store` 调用平台私有文件检查及本机进程管理。 | 无关进程占用端口、状态库伴随文件权限异常、进程异常退出时是否明确拒绝或恢复？ |
| `operator`、`staffsso`、`serviceaccount` | 控制端分开校验具名操作员、组织身份和机器账号，`control` 在进入具体业务前再次分权。 | 权限变更、撤销、会话退出、独立审批和灾后旧记录是否可核对？ |
| `fleet`、`updates` | 批次登记、设备交付与程序安装共享本地校验和私有存储约束。设备身份和发行方身份分开管理。 | 错误设备、错误程序、过期批次、失败回退会不会被当成已交付？ |
| `aisynthetic`、`traffic` | 合成 AI 接口复用响应构造。控制端和采集端按监听器汇总流量，再随心跳报告。 | 哪些请求产生了持久记录？读到的是当前值、历史值还是过期样本？ |
| `sourcecontext`、`opsreport`、`siemexport` | 授权后的离线来源查询、只读汇总报告和分段交付分开运行。 | 哪些字段离开站点？从哪条记录恢复？接收证明能支持哪一层结论？ |
| `directoryreview` | 本机离线核对组织目录最小清单与当前操作员绑定，输出差异供管理员复核。 | 已停用、漏报、重复或过期的清单能否被辨别？复核前后授权和目录源文件是否相同？ |
| `analytics` | 从本机已确认交付的 ECS 分页建立独立按月分表的 SQLite 统计目录。导入核对连续账本、指纹和事务提交进度，查询采用只读快照，保留期独立于证据原件。 | 重复页、缺口、迟到记录和过期计划能否被识别？同一查询能否用原始分页独立复算？需要单列 10 万源事件的实际容量。 |
| `quarantine` | 由本机管理员显式导入已批准的文件。与中心库、网络监听器及通知隔离。 | 输入变化、错误密钥、错误事件、留置、已过期以及多次操作能否分别复核？ |
| `storage`、`pilot`、`testutil` | 存储检查和试点签收各自有独立输出。测试辅助代码为合成用例准备受控输入。 | 明确区分真实窗口、缺少的采样和测试夹具，复核是否能发现变化。 |

主要入口是 [`cmd/sahara`](../../cmd/sahara/main.go) 和 [`internal/app`](../../internal/app/run.go)。页面来自 [`internal/control/web`](../../internal/control/web/index.html)。本机三角色由 `site_runtime*.go` 协调，独立部署分别启动各角色。采集端、持久化队列、中心接纳、可检索事件、授权证据读取和外部接收方回执分别需要证明。例如，合成页面已经回复，不代表中心已经保存事件。节点断线时先检查本地持久化和拒绝原因，恢复后再按编号核对中心记录和新确认。

## 逐条对照产品路线图

编号对应[路线图](roadmap.zh-CN.md)，字母与数字对应[原始文献](sources.zh-CN.md)。以下列出代码、操作入口及可重复检查。表中测试名是验收定位线索。某次运行是否通过，以对应源码和程序的验收记录为准。

原始功能清单保持 85 项，按原八组顺序分别为 12、8、7、12、12、12、11、11 项。[协议与场景](coverage-protocols.zh-CN.md)、[Agent 安全](coverage-agent.zh-CN.md)、[调查与集成](coverage-operations.zh-CN.md)及[部署与交付](coverage-deployment.zh-CN.md)的源码判定现为已有实现 26 项、部分实现 51 项、仅限试验 5 项、尚未实现 3 项。四份表中的 241 个不同 Go 测试引用均可静态定位。本节判定描述功能范围，实际运行证据另列在下文相应批次中。

### P0 · 安装、运行、恢复和权限

| 项目与文献 | 已有实现和核对方法 | 必须保留的边界 |
| --- | --- | --- |
| P0-01 平台，D5、A26 | `private-dir check/create`、`internal/privatefile` 与 `sqliteutil` 检查目录、数据库、副本和 WAL。用 [Windows 私有目录](../private-dir.zh-CN.md)、`TestSiteRuntimeLocalExecutable` 及 [Linux 客体矩阵](../../eval/guestcheck/README.md)验证。 | 本机 ACL 与 Linux 内存盘各有覆盖范围。macOS、Windows ARM64 交叉编译不能代替实机安装、恢复和退役。 |
| P0-02 就绪，A4、A17、D9、D25 | [管理台健康](../health-operations.zh-CN.md)分开显示进程、接纳、限额、积压、备份和过期状态。[本机排障报告](../support-report.zh-CN.md)区分站点在线、停机与无法核对，`TestHealthConsole`、`TestSupportReportExecutable`、`TestSupportReportBrowser` 覆盖故障及离线查阅。 | 进程存在、站点就绪、业务观测成功三者分别验证。在线排障不会打开运行库，也不能证明当前进程的完整版本。 |
| P0-03 生命周期，D5、D15、D25、B24 | [`storage report/check/retain`](../storage-operations.zh-CN.md)按存储域核对余量、趋势、留存与归档，`capacity-plan` 拆分各卷、积压与轮替。另有 [AI 日志](../ai-journal.zh-CN.md)、[Agent 隔离队列](../agent-deadletter.zh-CN.md)、证据留置和[二级统计留存](../analytics.zh-CN.md)。 | 不同库的恢复粒度和保留策略不同。缺少字节样本时容量未知。单个归档成功不能证明所有外部库和设备都在其中。统计保留期不改变原证据。 |
| P0-04 恢复，D5、D25、A18 | [受管整站](../site-snapshots.zh-CN.md)、[独立中心](../control-snapshot.zh-CN.md)、[冷恢复](../fleet-cold-recovery.zh-CN.md)分别演练。`site-backups` 清点并复核多份归档，按站点区分已验证恢复点、已改变的输入和过期记录。[三类计时试验](../../eval/guestcheck/drills.md)核对原始记录、积压、拒收、恢复后新事件、缺失与重复。 | 40 秒只检查流程。1800 秒要实测完整窗口。离线归档、独立授权核查和站点流量切换互相独立。没有自动主从切换。 |
| P0-05 权限，B5、B23、B24、B29 | 五类[业务操作员](../operator-access.zh-CN.md)、独立中心的组织管理员及单独的[服务账号](../service-accounts.zh-CN.md)。独立 HTTPS 中心支持 [OIDC 与 MFA 声明](../operator-sso.zh-CN.md)，可先执行 `operator oidc-check`，再启用仅限组织登录的人员策略。[授权基线](../access-baseline.zh-CN.md)与[离线目录复核](../directory-review.zh-CN.md)分别支持恢复授权比对与最小目录清单差异检查。`TestPersonalInvestigationBrowser`、`TestOrganizationLoginPolicy`、`TestDirectoryReviewOfflineAndBoundaries` 定位相应流程。 | 主机所有者仍能管理密钥。MFA 要求以已配置且验证过的提供方声明为准，机器接口另受服务身份规则约束。目录差异由人工处理，不自动撤权。暂无直连 LDAP/AD、目录组同步、站点内多租户或跨中心授权继承。 |
| P0-06 交付，D9、A26 | [离线程序安装](../wizard-install.zh-CN.md)、[首次设置](../setup-wizard.zh-CN.md)、[升级向导](../site-upgrade.zh-CN.md)、[自检](../self-test.zh-CN.md)、[按用户启动](../site-autostart.zh-CN.md)、[离线更新](../offline-updates.zh-CN.md)、[退役](../site-retirement.zh-CN.md)。`TestWizardInstallBrowser` 和 `TestWizardInstallConcurrent` 定位独立安装、核验和冲突场景。[历史程序矩阵](../../eval/clientcheck/README.zh-CN.md)以 `TestControlSchemaDowngradeMatrix` 核对 11 到 22 版的 13 个旧程序，含两条 19 版分支。`TestControlWriterLegacyPrograms` 核对旧库写入保护，另用 `TestSiteUpgradePreviewBinary` 和 `TestControlUpgradePreviewBinary` 对照上一版。 | 预览包附校验表、源码及软件物料清单，未获官方签名。安装要求操作者先取得可信程序摘要，验证副本后仍需启动。尚无系统级图形安装器、自动联网更新和跨平台系统服务验收。 |

### P1 · 交互深度和调查运营

| 项目与文献 | 支持路径及如何检查 | 功能和验证边界 |
| --- | --- | --- |
| P1-01 HTTP，A20、D18 | [本机 HTTPS 与独立根证书](../setup.zh-CN.md)、[合成门户与评审](../http-review.zh-CN.md)、[资源缓存及单范围读取](../http-compatibility.zh-CN.md)。`sensor` 处理请求，`scenario` 核查作用域和修订，`TestScenarioReviewReleaseChangeAndOutage` 对照发布变化与停机。 | 表单、资源、错误路径和已登记业务流程均有明确作用域。静态资源通过不代表任意业务 API 或 TLS 前端兼容。 |
| P1-02 SSH，A21–A23、D29 | [虚拟命令与文件树](../ssh-compatibility.zh-CN.md)、`TestSSHParamikoLoopback`、`TestPTYCanonicalInputAndEcho`、`TestSSHPTYResizeDuringShell` 和 `TestSSHPTYInputLimitClosesOnlyItsChannel`；[命令级证据回放](../terminal-replay.zh-CN.md)及 `TestTerminalReplayConsole`。分开核对 exec、PTY 行编辑、换行、窗口、退出码、拒绝、缺失片段与可见期限。 | 临时文件仅在当前连接可见，PTY 只处理声明的终端模式。没有宿主 Shell、逐键录像或任意文件传输。连接统计和录制覆盖率分开解释。 |
| P1-03 MCP，B1、B5、B6、B8、B11、B17 | 新站点通过向导或 `setup --enable-mcp` 显式开启，复用本机采集端口。`--sensor-https` 将该端口上的网页、MCP 和健康检查切换为 HTTPS。`TestSetupMCPExecutable` 核对默认关闭、启用和恢复。[有状态服务](../mcp-compatibility.zh-CN.md)处理资源、提示、工具、会话、SSE 和结束。[独立只读入口](../mcp-readonly.zh-CN.md)处理无状态发现和订阅。检查 `TestMCPReadOnlySDK`、`TestMCPResourceFeedSDK` 及[节点运行状态](../protocol-health.zh-CN.md)。 | 两条路径版本和功能不同。不得把只读端点当成旧版工具执行端。各 SDK 的已测协议以实际用例为准。 |
| P1-04 合成 AI，A17–A19、A24 | [兼容表](../ai-api-compatibility.zh-CN.md)列明两类服务的模型、对话、Responses、流式响应、占位嵌入及[额外的 Ollama 接口](../ollama-compatibility.zh-CN.md)。对照 [publicai 预算](../publicai-budget.zh-CN.md)、节点队列与 `decoyjournal` 独立加密日志。 | 返回固定合成内容。向量无语义质量保证。请求完成、流中止、用量估计、中心确认与独立日志落库分别计量。 |
| P1-05 低交互服务，D4、D6、D26、D27 | [Redis、MySQL、FTP 和 SMTP](../low-interaction-compatibility.zh-CN.md)按命令、帧、会话独立限额。Redis 覆盖五种合成类型，[MySQL 合成目录](../mysql-compatibility.zh-CN.md)提供固定两表的选库、列定义、行数和有界分页。独立传感器支持[可选 SMTP STARTTLS](../smtp-starttls.zh-CN.md)。[Telnet 和只读状态模板](../status-template.zh-CN.md)支持[多阶段查询](../status-template-v2/README.zh-CN.md)。`TestMySQLCatalogConnection`、`TestSMTPStartTLSClient`、`TestSMTPStartTLSSensorLoopback` 定位连接和升级边界。 | FTP 无数据通道，SMTP 不收正文或转信，升级分项仅本机汇总。MySQL 无通用查询、持久写入、TLS 或预处理。状态查询只产生汇总，不能推断登录。尚无 SMB、RDP 及第三方可执行协议插件。 |
| P1-06 运营与调查，A26、D15、D23 | [离线编辑场景、资产、依赖、角色和工作流](../scenarios/README.zh-CN.md)、[模板预览、版本对比及回滚前核对](../scenario-management.zh-CN.md)、[脱敏检索及案件图](../event-search.zh-CN.md)、[战术与技术复核](../technique-review.zh-CN.md)、[多人分派与交接](../case-queue.zh-CN.md)、[离线来源归属与 IP 情报](../offline-source-context.zh-CN.md)、[样本检疫](../quarantine.zh-CN.md)、[监听器统计](../listener-traffic.zh-CN.md)、[日、周、月运营报告](../operations-reports.zh-CN.md)。按站点时区只结算完整周期，支持显式补报和验签复用。用 `TestScenarioEditorContract`、`TestScenarioEditorBrowser`、`TestCaseQueueBrowser`、`TestEventSearchAndCaseGraphBrowser`、`TestOpsReportCalendarConsole`、`TestScenarioImpactReviewedRollback` 检查。 | 检索范围是允许显示的元数据。连接统计不等于逐流抓包。名单仅按获准的单一来源比对当前版本，不能据此归因或处置。离线场景草稿须交回本机编译器并另行审批。场景管理和批量交接不替管理员在远端安装。检疫只接收本机授权材料，核对 `TestQuarantineExecutable`、`TestQuarantineReportBrowser`。未提供自动捕获、内容导出和动态分析。独立新用户现场验收尚待完成。 |
| P1-07 外部集成，A17、D25、B24 | [筛选、合并与双人审批](../notification-policy.zh-CN.md)、[邮件](../notification-mail.zh-CN.md)、[企业微信](../notification-wecom.zh-CN.md)、Slack、Teams 卡片网关、[工单及 SOAR 交接](../notification-handoff.zh-CN.md)。SIEM 可[拉取分段](../siem-delivery.zh-CN.md)、[向 Elastic 和 Splunk HEC 交付](../siem-receivers.zh-CN.md)、[发布 Wazuh 本地文件](../siem-wazuh.zh-CN.md)。确认后的 ECS 分页可用于[独立时段与协议统计](../analytics.zh-CN.md)。 | 回环服务能校验限流、断线、拒绝、回执、重放和凭据边界。各厂商真实租户、后续处置和接收侧查询仍需联合验收。更正不能抹除已送达副本。 |

[客户端复核器](../../eval/clientcheck/README.zh-CN.md)逐项核对五个包的 24 个指定叶子用例，分别要求普通 HTTP 与 HTTPS 设备交接的客户端版本和源摘要。它能区分遗漏、跳过和通过。另有 21 个包的 [Linux 隔离客体矩阵](../../eval/guestcheck/README.md)，主机独立核对每个指定顶层测试的开始和终止及不允许的跳过。版本标记证明的是受控的源码测试范围。解包运行、整站复验及其他平台使用单独记录。

### P2 · 能否验证研究结论

| 项目与文献 | 可以复验的环节 | 仍然缺少什么 |
| --- | --- | --- |
| P2-01 合成业务，A14、A23、A25、D26 | `world`、`job`、`workflow`、`scenario` 在构建制品、数据目录和[检修交接](../scenario-management.zh-CN.md)中统一对象、修订、可见性和时区。`TestDeviceHandoffReadOnlyWorkflow` 核对并发、重开和撤销，另用 `TestReviewProjectionHistoryAndAccess` 和 `TestScenarioReviewReleaseChangeAndOutage` 检查。 | 需要更多彼此独立的业务领域、未见种子和跨站点验证。比较时要先固定时点和访问主体，再逐字段核对协议投影。合法旧快照单列。 |
| P2-02 证据，A3、A18、B12、D15、D23 | `evidence`、`casework`、`trial`、`trialreport` 区分看到的事件、中心接纳、人工关联、修订和签名复核。取证审批、关联撤销、留存缺口以及试验账本都保留各自约束。 | 签名能核对绑定材料，不能证明源环境完整、来源身份无误或者所有事件均被观测。应由独立人员抽查遗漏、重复与迟到样本。 |
| P2-03 对照，A13、A15、B17、B23、D18 | [离线防御验证](../defense-lab.md)及[人工复核](../defense-review.md)分开记录当时可见事实与后续更正。[成对重试评估](../../eval/study/benchmark-attempts.md)分别计算首次、任一次、全部尝试和配对成本。 | 新策略须从同一检查点对照复跑，保留未完成与正常效用损失。结果不能自动触发现场处置。 |
| P2-04 风险与归因，A3、A7–A9、A15–A16、C17–C19 | [正常任务误报](../../eval/study/normal-risk.md)、[复核人一致性](../../eval/study/agreements.md)、[模型与框架开放集评估](../../eval/study/attribution.md)可分别登记和计分。`TestAgreementFreezeAndScoreCLI` 和 `TestAttributionCLIExample` 使用合成输入。 | 每站点每个 HTTP、SSH exec、MCP 组至少 400 个独立正常任务，95% Wilson 高危误报上界须 ≤1%。模型归因还要区分未见组合、未见家族、未见框架、拒判和缺失。无真实分类器效果结论。 |
| P2-05 调查效率，A26、D21、D23 | [中英文调查配对](../../eval/study/analyst-registration.md)记录分配、同意、任务、用时、查询、正确性与中断。`TestAnalystScoreUsesFrozenBilingualPacketFormat` 检查登记和计分。 | 中英文各需至少 30 个完整、独立且顺序平衡的配对。浏览器自动化只验证流程，不能代替参与者。 |
| P2-06 容量，D5、D25、A24 | [固定压测入口](../../eval/capacity/production.md)用同一候选、10 万历史会话、24 并发、常态/高峰/回落各 60 秒并核对补传。`summarize-acceptance.py` 在独立多轮原始记录上重复判读。另有[离线二级统计库](../analytics.zh-CN.md)，`TestAnalyticsLocalECSAndQuery`、`TestAnalyticsRefusesFutureLedgerGap`、`TestAnalyticsParallelReaders` 定位账本与读者边界。 | 每轮每阶段端到端 P99 预算 500 ms，分别报告设备、队列、拒收与恢复。中心负载与二级库 10 万事件的导入、查询、增长基准须分开实测。尚无分布式分析存储。 |

### 四个值得检验的增量

1. **同一事实跨协议可重建。** A14、A23 和 D26 已覆盖不同形式的连贯状态。Sahara 可验证的增量是能否在带授权、修订和时区的跨协议任务中减少矛盾。比较静态、单协议和跨协议三组，固定任务与模板，分别报告可见字段一致率、完成率和错误授权数。
2. **调查关系可以撤回和复算。** A18、D15 和 D25 已讨论来源、关联及采集。让独立调查员分别使用原始事件与带签名的时间线，核对误关联、遗漏、撤销后残留和调查成本。只有在准确性、缺失和时间一起改善时才有充分依据主张收益。
3. **能区分当时决策和事后解释。** A13、B17、B23 说明需要对照与独立真值。保持同一输入，分别在当时和更正后的视图复算。若新策略的收益只在使用事后信息时出现，记录为历史解释，不能外推为实时能力。
4. **可核对的实验接纳记录。** B12、A27、C21 涉及观察层级与监督。对同一任务保留适配器签署、控制器接受及两臂结果。独立复核重复、丢失、撤销和被拒材料，按层统计证据缺口。签名通过不代表任务本身成功。

对照产品的原始能力说明、比较范围和链接见[成熟产品对照](source-audit.zh-CN.md)。Cowrie 提供终端操作和回放的参照，T-Pot 提供多服务及分布式运营参照，OpenCanary 提供低资源部署参照。这些是功能比较。尚未得到相同硬件、相同样本和独立操作员下的优劣排名。

## 验收材料怎样对应同一版本

以下是 2026-12-28 续接中已核对的独立本地提交记录。每行只适用于相应提交树，当前候选的完整普通和竞态回归、跨平台客体矩阵、长时恢复及三轮容量仍须统一重新验收。

| 提交 | 批次 | 已取得的局部验证 |
| --- | --- | --- |
| `2ccfa97` | 第 44 批，整站快照、授权复核、续期、退役与检查点 | 既有独立暂存树的应用包测试 133.456 秒通过。续接时重新核对相同树摘要、文件名单、测试报告和最终提交树。 |
| `a5be128` | 第 45 批，具名监控及 SIEM 服务账号命令 | 独立应用包测试 144.898 秒、服务账号包测试 0.392 秒通过。 |
| `9e29f05` | 第 46 批，存储巡检及先验归档的留存策略 | 独立定向验证 17 个顶层测试通过。 |
| `fe8f50d` | 第 47 批，离线程序安装向导 | Windows amd64 定向回归（含 Chrome）17 个顶层测试通过，13.516 秒。安装并发的定向竞态测试通过，2.987 秒。 |
| `b191515` | 第 48 批，独立中心停机迁移和旧程序写入保护 | 16 个顶层测试通过，使用 11 到 22 版的 13 个实际旧程序，含两条 19 版分支。应用包 25.113 秒、存储包 6.175 秒。 |
| `b5693c5` | 第 49 批，强制组织登录及独立管理员职责 | 定向验证共 34 个顶层测试通过，计入服务账号补跑和三个竞态用例。实际 Chrome 组织登录验证包含在内，控制包普通回归 27.381 秒、竞态 12.322 秒。 |
| `da1bb00` | 第 50 批，灾后授权的离线基线与复核 | 应用包定向验证 11 个顶层测试通过，21.336 秒。 |
| `3e126ef` | 第 51 批，独立中心快照与授权见证 | 定向验证 5 个顶层及 14 个范围子项通过，28.821 秒。 |
| `13ebea4` | 第 52 批，容量规划与断线积压预算 | 定向验证 6 个顶层测试通过，0.237 秒。 |
| `1878a83` | 第 53 批，离线目录清单与本地组织授权复核 | 定向验证 8 个顶层测试通过，应用包 4.553 秒、目录复核包 1.010 秒，包含实际候选可执行程序的回归。 |
| `3344d22` | 第 54 批，停机备份向导与隔离恢复 | 普通及 Windows 私有目录定向验证 6 个顶层测试通过，52.618 秒。菜单 ConPTY 交互的后续独立证据见第 58 批。 |
| `3f77203` | 第 55 批，受管站点离线升级终端向导 | 独立定向验证 5 个顶层测试通过，31.203 秒。 |
| `6d8ebb6` | 第 56 批，原生设备自检入口及脱敏报告 | 定向验证 4 个顶层测试通过，0.423 秒。该批独立候选的首次实际自检报告为 `passed=true`。 |
| `dc09d09` | 第 57 批，个人首次运行与浏览器调查闭环 | 4 个顶层测试通过，28.139 秒。真实三角色和 Chrome 完成两轮个人调查，每轮一条事件、一宗已结案案件，验证独立取证与审计。 |
| `c3d659e` | 第 58 批，Windows 双击菜单与终端向导 | 7 个顶层测试通过。隔离 ConPTY 实际备份和升级测试分别通过，10.70 秒、12.14 秒。 |
| `be3279d` | 第 59 批，授权设备批量登记、运行与冷恢复 | 9 个顶层测试通过，23.616 秒。覆盖实际回环 TLS 中心、双角色与队列冷恢复。 |
| `1c46254` | 第 60 批，当前用户显式登录启动管理 | 7 个顶层测试通过，7.974 秒。覆盖模拟 Windows 登记和 Linux 单元文件生命周期。 |
| `4aea84f` | 第 61 批，固定候选的完整子进程运行矩阵 | 2 个顶层测试及全部运行子项通过，90.915 秒。 |
| `7cbb1ad` | 第 62 批，三种隔离短窗口故障演练 | 三类演练各运行 40 秒，3 个顶层测试通过，总计 175.427 秒。三份原始报告均为零缺失、零重复，恢复至完成对账分别为 11632、11669、9385 毫秒。此批覆盖短窗口流程。 |
| `949c3f8` | 第 63 批，获授权多站只读巡检与认证历史 | 普通定向验证 12 个顶层测试通过，11.803 秒，定向竞态验证通过，4.455 秒。 |
| `84b080b` | 第 64 批，试点监控与完整登记窗口的逐日签收 | CLI 合成验收 6 个顶层测试通过，4.015 秒，核心合成验收 3 个顶层测试通过，0.925 秒。 |
| `0207407` | 第 65 批，脱敏支持报告与本机诊断 | 独立应用包 12 个顶层、3 个子项通过，20.726 秒，含实际候选 HTTP、HTTPS 和 Chrome 报告核验。此前不同树的一次编译因未使用的导入失败，通过记录经修复后单独生成。 |
| `85522b1` | 第 66 批，签名离线更新、预检与安装回退 | 应用包 13 个顶层、5 个子项通过，51.851 秒。更新核心 1 个顶层通过，0.502 秒。覆盖实际候选预检及合成签名资料。 |
| `a01227f` | 第 67 批，独立网关库写入租约与版本防护 | 实际网关程序定向验证 2 个顶层、3 个子项通过，0.477 秒。使用合成旧版、未来版和无确认的控制库核对启动拒绝及原文件不变。 |
| `b4f707a` | 第 68 批，部署备份 schema 23 结构与快照保真 | 8 个 Python 合成数据库测试通过，1.924 秒，0 跳过。逐项核对新对象和快照保真。 |
| `89200bb` | 第 69 批，可选 SMTP STARTTLS 控制对话 | 11 个顶层、1 个子项通过，配置包 0.441 秒、协议包 4.253 秒、应用包 0.561 秒。另行验证 Python 3.12.10 的真实 `FTPAndSMTP` 客户端组，协议包 0.686 秒。 |
| `a3fa0f1` | 第 70 批，MySQL 固定合成只读目录 | 6 个协议顶层测试通过，0.340 秒。真实 `RedisAndMySQL` 客户端组使用 go-sql-driver/mysql 1.10.0、go-redis 9.11.0，通过时间 6.417 秒。 |
| `794b94b` | 第 71 批，虚拟 SSH PTY 编辑、窗口与取消 | 11 个顶层、27 个子项通过，2.005 秒，含本机隔离的 Paramiko 5.1.0 客户端。窗口、输入限额及关闭通道的定向竞态验证 3 个顶层、2 个子项通过，3.089 秒。 |
| `def43f4` | 第 72 批，两版声明式状态模板、私有路径与离线编辑器 | 13 个顶层、3 个子项通过，协议包 1.284 秒、应用包 8.833 秒。真实 Python 3.12.10、curl 8.21.0 和 Chrome 验证包含在内，重定向祖先拒绝子项实际通过。 |
| `528e4e9` | 第 73 批，离线场景编辑器及候选编译复核 | 3 个顶层测试通过，19.397 秒。Chrome 核对三套模板、r1/r2、1360/390/320 像素视口及 52 次实际候选编译，包含预期拒绝。 |
| `08b26fc` | 第 74 批，获准离线来源复核及私有文件末次核验 | 15 个顶层通过、5 个子项通过、1 个子项明确跳过。应用包 1.353 秒、来源核心包 1.201 秒、控制包 6.549 秒，含实际候选和 Chrome。Windows 跳过 POSIX 权限变更子项 `TestOfflineReferenceFinalFileCheck/changed_permissions`，新增硬链接与目录别名检查通过。 |
| `80719d9` | 第 75 批，本机签名案件对照 | 9 个顶层、2 个子项通过，案件核心 0.486 秒、应用包 5.686 秒。真实候选及 Chrome 核对合成签名导出的范围匹配和脱敏报告。 |
| `d8c6c79` | 第 76 批，本机证据检疫与脱敏报告 | 9 个顶层、8 个子项通过，检疫核心 2.501 秒、应用包 9.435 秒。使用无害合成文件核对实际候选、Chrome 报告及核心人工复核、留置和到期边界。 |
| `3136e03` | 第 77 批，独立 AI 日志的保管、归档验证与恢复 | 应用包 4 个顶层、2 个子项通过，10.594 秒。日志核心全量 19 个顶层、15 个子项通过，10.111 秒，实际 OpenAI Python SDK 3.60.0。该次运行的 Node SDK 子项明确跳过，随后对同一提交树使用真实 OpenAI Node SDK 6.16.0 单独补验，1 个顶层及该子项通过，0.876 秒。 |
| `edf849c` | 第 78 批，本机 Agent 隔离队列的人工复核与归档 | 12 个顶层、14 个子项通过。应用包 12.179 秒、交付包 0.578 秒、网关包 0.613 秒、控制包 0.349 秒。覆盖合成队列、归档、历史记录与未知回执的复核。 |
| `b81c072` | 第 79 批，严格通知策略、本机预览和目标指纹 | 定向 10 个顶层通过，存储包 0.513 秒、应用包 0.214 秒、控制包 10.412 秒，包含真实 Chrome 浏览器。通知核心全量 30 个顶层、39 个子项通过，6.405 秒，使用隔离接收端和合成凭据。 |
| `bb7f832` | 第 80 批，通知连接器本机站点与快照隔离 | 12 个顶层、23 个子项通过。应用包 4.422 秒、控制包 2.128 秒、通知包 3.216 秒。核对受管回环站点、快照排除与本机接收回执契约。 |
| `911b97b` | 第 81 批，本机运营报告、日历窗口及留存核验 | 应用包 15 个顶层、3 个子项通过，3.942 秒。运营报告核心 6 个顶层通过，0.275 秒。覆盖合成日历窗口、并发状态、收据绑定和冷态复核。 |
| `887db1a` | 第 82 批，获授权的脱敏 SIEM 导出与本机回执复核 | 应用包 3 个顶层通过，2.375 秒。导出核心 17 个顶层、16 个子项通过，10.825 秒。使用隔离接收端与合成事件核对中断、重启、轮替和回执。较早不同树的失败保留为独立尝试。 |
| `d2a7e09` | 第 83 批，离线分析库汇总、留存与规模基准 | 12 个顶层、18 个子项通过，应用包 0.342 秒、分析核心 2.341 秒。Windows 的 `TestAnalyticsIntakeRefusals/segment_changed_after_open/changed_permissions` 为 POSIX 权限变更，明确跳过；同组新增硬链接检查通过。本机单轮离线分析基准完成 100000 条合成记录、200 页、4 批的独立分母对账。规划 4998 毫秒、导入 8914 毫秒（11219 条/秒），月和季汇总查询均值分别为 18.18 和 55.65 毫秒，状态查询 114.5 毫秒。NDJSON 为 54813895 字节，分析库为 9805824 字节，基准总计 14.3958193 秒/次。该记录仅覆盖本机离线分析工作负载，三阶段容量验收仍独立进行。 |
| `aef6eb9` | 第 84 批，获准的离线行为评测报告与分数复核 | 应用包 4 个顶层通过，4.943 秒，含实际 Chrome 及空分母、零值显示检查。研究核心 5 个顶层通过，0.431 秒。均使用合成材料，无跳过。 |
| `176a6a3` | 第 85 批，双语 CLI 帮助与公开命令索引 | 应用包 2 个顶层通过，0.733 秒，无跳过。实际候选程序的 `help --json` 输出符合 `sahara-command-index-v1`，包含 74 个不同公开命令。 |

1. 用独立记录的总校验表摘要运行 [`verify-preview.py`](../../scripts/verify-preview.py)，保存源清单及各平台程序摘要。源码清单识别工作区实际内容，`base_commit` 只标识先前的提交。针对正式渠道还须验证发行签名及来源。
2. 在匹配的副本上跑 Go、客户端、浏览器、打包脚本及竞态检查。保留标准输出、错误、退出码、实际跳过项、版本和必要的受控输入。用[客户端复核](../../eval/clientcheck/README.zh-CN.md)检查主动启用的兼容用例。默认测试中跳过的项目不计入通过。
3. 将[三种恢复演练](../../eval/guestcheck/drills.md)绑定到验证后解包的程序。按平台分别报告中断时长、接纳条数、拒绝、缺失、重复、恢复窗口及新事件。Linux 模拟机仅使用内存盘与回环。Windows 原生结果分开记录。任一阶段故障保留原始尝试。
4. 单独在安静的设备运行[三轮容量验收](../../eval/capacity/production.md)。与其他密集工作并发时，结果只能作为受干扰观测。无物理独立存储、WAN 故障和真实设备数据时，不能据此给出商业站点容量承诺。
5. 试点记录需再绑定确切的配置、监控身份、政策和外部保管的签收。所有分享材料先做最小化复核。日志、私钥、本地目录、外部凭据和原始试验数据不进入公开交付包。

## P3 与 P4 · 未获批准的范围

| 后续条件 | 可执行的下一步 | 停止条件 |
| --- | --- | --- |
| P3 个人、单机站点和拆分站点 | 每个受权站点独立冻结计划，确认监控凭据覆盖完整窗口，依次完成 `pilot plan`、`witness`、`sample`、逐日签收及 `verify --strict`。单中心拆分计划最多 20 个活动节点。 | 每种承诺形态连续 30 天。采样中断或配置变化保留原账，无法拼接不同计划补齐。 |
| P3 真实用户和基础设施 | 由项目作者以外的人员完成首次安装、故障处置、账号撤销、备份恢复、升级和退出。按设备实测峰值、增长、回退及恢复目标。 | 不能独立完成关键操作、授权状态倒退或存在无法说明的已确认事件丢失时，停止对该形态作稳定版声明。 |
| P3 企业对接 | 在获授权的隔离租户联调 OIDC、邮件、消息、工单和 SIEM，核对授权、回执、重放、撤销、数据留存与接收侧可查性。 | 单独评定每个接收端。没有真实联调证据时只能声明本地契约测试。 |
| P4 扩展及维护 | 在独立 Linux/KVM 设施进行高交互隔离、配额、清理和恢复验收。用实测再决定分布式存储、多租户和故障切换的架构。稳定发布前复核许可、SBOM、签名、支持周期和回退政策。 | 未完成上述工作前，保留单客户、有限规模站点和独立研究环境的边界。 |

论文依据按[交互与观测](deep-a.zh-CN.md)、[MCP 与 Agent 安全](deep-b.zh-CN.md)、[评测与监督](deep-c.zh-CN.md)、[部署与运营](deep-d.zh-CN.md)逐项列出。108 篇中 106 篇核对到相关正文，A20、D24 仅核对到可获取的出版或机构摘要。A17 存在正文与结构化表格转写差异，保留两种读法。书籍、演讲和合成用例不计作文献实测数据。
