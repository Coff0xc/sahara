# 文档导航

先看仓库根目录的[中文 README](../README_ZH.md)了解产品和快速开始，再按任务查阅下表。[法律说明](../LEGAL.md)和[安全策略](../SECURITY.md)适用于所有部署。英文入口见 [Documentation index](README.md)。

## 按目标阅读

| 目标 | 文档 | 适用范围 |
| --- | --- | --- |
| 新事件与场景联动 | [攻击框架标记](agent-markers.zh-CN.md) · [自动研判](automation.zh-CN.md) · [本机工业协议](industrial-local.zh-CN.md) | HTTP 被动标记、披露时间复核、场景任务与合成工业读数 |
| 对话运维与蜜罐群 | [双语运维助手](assistant.zh-CN.md) · [仿真资源与编排](swarm-resources.zh-CN.md) · [会话研判](session-triage.zh-CN.md) | 对话技能、探针回执、匿名关联和通告复核 |
| 双击或命令行首次启动 | [离线程序安装](wizard-install.zh-CN.md) · [个人模式与向导](setup-wizard.zh-CN.md) · [运行与恢复](site-runtime.zh-CN.md) · [停用与恢复](site-retirement.zh-CN.md) | 本机个人目录、三个回环服务、停机核对 |
| 从安装到首次调查 | [目录权限](private-dir.zh-CN.md) · [示例事件与第一宗案件](first-investigation.zh-CN.md) · [协议状态](protocol-health.zh-CN.md) | 验证单机采集、案件流转及实时读数 |
| 选择升级路线 | [本机三角色站点](site-upgrade.zh-CN.md) · [独立控制中心](control-upgrade.zh-CN.md) | 从控制库 22 升级到 23，保留原库及回退资料 |
| 恢复与独立留存 | [本机演练](managed-outage-acceptance.zh-CN.md) · [双节点中断](split-outage-acceptance.zh-CN.md) · [设备冷恢复](fleet-cold-recovery.zh-CN.md) · [异常队列](agent-deadletter.zh-CN.md) · [AI 证据](ai-journal.zh-CN.md) | 核对已确认记录、积压、隔离与恢复后的新接纳 |
| 确认试点结果 | [管理台健康](health-operations.zh-CN.md) · [多站巡检](sites-status.zh-CN.md) · [30 天试点](pilot-acceptance.zh-CN.md) · [本轮交付说明](production-readiness-research/round2.zh-CN.md) | 监控采样、证据和现场验证范围 |
| 管理设备与站点数据 | [批量接入](fleet.zh-CN.md) · [存储](storage-operations.zh-CN.md) · [全站备份](site-snapshots.zh-CN.md) · [独立中心备份](control-snapshot.zh-CN.md) · [授权基线](access-baseline.zh-CN.md) · [离线更新](offline-updates.zh-CN.md) | 独立 HTTPS 中心的设备登记、本机站点维护 |
| 团队审查与取证 | [角色及审批](operator-access.zh-CN.md) · [组织登录](operator-sso.zh-CN.md) · [离线目录复核](directory-review.zh-CN.md) · [分派](case-queue.zh-CN.md) · [检索](event-search.zh-CN.md) · [案件对照](case-comparison.zh-CN.md) · [回放](terminal-replay.zh-CN.md) · [离线来源](offline-source-context.zh-CN.md) · [样本检疫](quarantine.zh-CN.md) | 个人身份、权限、审批、证据及可见范围 |
| 告警、报告与外部平台 | [策略和消息](notification-policy.zh-CN.md) · [邮件](notification-mail.zh-CN.md) · [企业微信](notification-wecom.zh-CN.md) · [工单和 SOAR](notification-handoff.zh-CN.md) · [SIEM](siem-receivers.zh-CN.md) · [Wazuh](siem-wazuh.zh-CN.md) · [运营报告](operations-reports.zh-CN.md) · [离线统计](analytics.zh-CN.md) | 已实现的交接方式、重试和确认边界 |
| 场景与其他协议 | [图形管理](scenario-management.zh-CN.md) · [企业门户](http-review.zh-CN.md) · [Ollama](ollama-compatibility.zh-CN.md) · [低交互协议](low-interaction-compatibility.zh-CN.md) | 受支持的协议、业务操作和状态 |
| 安装和运营单机站点 | [本机安装](setup.zh-CN.md) · [容量规划](capacity-plan.zh-CN.md) · [本机排障](support-report.zh-CN.md) · [健康与通知](health-operations.zh-CN.md) · [备份演练](checkpoints.zh-CN.md) · [服务账号](service-accounts.zh-CN.md) | 原生回环部署、独立监控和导出、中心恢复与故障排查 |
| 确认当前协议支持范围 | [HTTP](http-compatibility.zh-CN.md) · [SSH](ssh-compatibility.zh-CN.md) · [MCP](mcp-compatibility.zh-CN.md) · [AI API](ai-api-compatibility.zh-CN.md) | 已验证的客户端操作、错误处理和剩余限制 |
| 查找版本路线与试点资料 | [GitHub 路线图](https://github.com/Coff0xc/sahara/issues/13) · [资料索引](agent-pilot/README.md) | 各批次里程碑、功能清单、PDF、合成截图与复验包 |
| 判断专项蜜罐能否扩大部署 | [AI Agent 蜜罐能力评审](agent-capability-assessment.zh-CN.md) | 试点分支 2e0e6e8 的实测、代码质量、发布风险、11 个同类项目与验收建议 |
| 复核跨协议入口的可用性 | [入口与观测复验](../eval/protocol-chain/review/README.zh-CN.md) | SSH 通道差异、灰度采样、错误配置和计数分母 |
| 了解已经实现什么、哪些只是调查线索 | [产品能力与验收边界](product-capabilities.md) | 当前能力、证据限制、与成熟产品的功能对照 |
| 理解运行结构与信任边界 | [架构说明](architecture.md) | 中心、节点、数据流与安全边界 |
| 部署单机或分布式实例 | [单机部署](../deploy/standalone.md)、[中心 Compose](../deploy/compose.hub.yaml)、[节点 Compose](../deploy/compose.node.yaml)、[节点出口隔离](../deploy/node-egress.md) | 部署拓扑、宿主防火墙和分布式节点出站白名单 |
| 日常使用 | [操作手册](usage.md) | CLI 和运营流程 |
| 规划开发与验收 | [未来 12 个月的产品与工程规划](roadmap.zh-CN.md) | 现有任务、动态场景、高交互、调查取证、评测与上线条件 |
| 查看所有文档 | [英文总目录](README.md) | 完整主题清单 |

## 配置、API 与功能接口

| 文档 | 内容 |
| --- | --- |
| [配置参考](configuration.md) | 环境变量、默认值、角色范围和加载方式 |
| [完整 CLI 参考](cli.md) | 全部命令、参数、密钥来源、输出与写入边界 |
| [控制端 API 参考](management-api.md) | 管理 API、节点内部 API、分页和敏感操作 |
| [指标字典](metrics.md) | Prometheus 指标与关联链字段 |
| [MCP 恢复工单](agent-recovery.md) | 本地演示、工具、信号含义、部署与回退 |
| [Agent 蜜罐评审](agent-honeypot-review.zh-CN.md) | 代码评审、六个同类项目对照及评估建议 |
| [MCP 诱饵](mcp.md) | 探针侧可选 MCP 协议 |
| [OpenAI 兼容诱饵](public-ai-adapter.md) | 合成 `/v1/chat/completions` 接口 |
| [独立 AI 诱饵与证据库](ai-decoy-v2.4.md) | `serve aidecoy`、哈希凭据和持久化加密观测 |
| [多步业务叙事链](narrative-chains.md) | `ops-portal` 发现链、策略切换和凭据交接 |
| [场景编译器](scenario-compiler.md) | 场景包的编写、校验和当前发布边界 |
| [终端内核](terminal.md) | SSH 实现与虚拟文件系统 |
| [来源调查](source-investigation.md) | 来源读取、白名单和处置边界 |
| [发现链与连接记录](capture-completion.md) | 文本命令、SSH 生命周期与响应结果 |
| [实验性高交互 VM](high-interaction.md) | 独立 Firecracker staging 路径及集成、验收限制 |

Agent 边界试验使用独立可选服务与账本，不属于管理 API。其协议也不同于 MCP 和 OpenAI 兼容诱饵。

## Agent 边界试验

| 文档 | 用途 |
| --- | --- |
| [完整中文指南](agent-boundary-trials.zh-CN.md) | 准备、创建试次、事件、适配器、封存和验收 |
| [英文概述](agent-boundary-trials.md) | 产品模型、协议概览和证据边界 |
| [协议 v1](trial-protocol-v1.md) | HTTP/JSON 契约、签名、时间和错误码 |
| [运维手册](trial-operations.md) | 服务暴露、权限、容量、备份、恢复和事故处置 |
| [Go 参考客户端](../pkg/trialclient/client.go) | 外部 Go 适配器接口 |
| [离线验证器](../pkg/trialverify/verify.go) | 不连接控制器数据库的报告校验入口 |

报告只能证明所含适配器签名观测和控制器回执的完整性；不能证明运行时完整性、观测覆盖率、AI 身份、总体检测率或因果效应。

## 运维、升级和证据

| 文档 | 内容 |
| --- | --- |
| [单机部署](../deploy/standalone.md) | 单机生产配置与宿主准备 |
| [HTTPS 管理入口](../deploy/admin-https.md) | 可选的公网管理网关 |
| [备份恢复说明](backup-recovery-v2.4.md) | 产品数据库的恢复约束及验证范围 |
| [schema 8 → 11 升级](upgrade-2.9.md) | schema 升级与兼容说明 |
| [证据发布边界](evidence/README.md) | 为什么不公开生产与原始证据包 |
| [第三方声明](third-party.md) | 运行和打包依赖许可清单 |
| [变更记录](../CHANGELOG.md) | 公开变更历史 |
| [源码维护](source-maintenance.md) | Go 运行时、Python 兼容基准和发布范围 |
| [贡献指南](../CONTRIBUTING.md) | 构建、格式、检查和贡献规则 |

## 研究、验证与历史材料

| 范围 | 文档 |
| --- | --- |
| v2.5 历史评估 | [综合评估](research-v2.5/assessment.md)、[功能覆盖](research-v2.5/function-coverage.md)、[厂商与项目对照](research-v2.5/vendor-landscape.md)、[蜜罐指纹审查](research-v2.5/fingerprint-review.md) |
| 设计参考 | [研究与模块对应](reference-integration.md)、[早期研究](research.md)、[日期化研究记录](research-2026-11-25.md) |
| 离线行为评测 | [评测器用法与边界](../eval/README.md#offline-scorer)、[行为对照集 v1](../eval/corpus/README.md) |
| 升级与回退 | [当前试点与 schema 23](recovery-operations.md) · [本机站点升级](site-upgrade.zh-CN.md) · [历史构建从 schema 11 到 12](upgrade-2.10.1.md) |
| 后续计划 | [下一轮迭代](next-iterations.md) |
| 可靠性与归档 | [节点 outbox 加密归档](outbox-archive.md)、[早期可靠性 v2.4](reliability-v2.4.md)、[部署验收记录](deploy-acceptance.md)、[验证记录](verification.md) |
| v2.4 记录 | [发布](release-v2.4.md)、[验收](acceptance-v2.4.md)、[AI 质量](quality-ai-v2.4-review.md)、[生产复核](production-review-v2.4.md) |
| v2.4.1 记录 | [质量](quality-v2.4.1.md)、[验收](acceptance-v2.4.1.md) |
| v2.5 记录 | [发布](release-v2.5.md)、[验收](acceptance-v2.5.md)、[密钥生命周期](research-v2.5/evidence-key-lifecycle.md)、[HTTP 复审](research-v2.5/review-http.md)、[keyring 复审](research-v2.5/review-keyring.md)、[终端复审](research-v2.5/review-terminal-status.md) |
| 更早实现复核 | [Go 迁移](refactor.md)、[定向复核](review-2026-11-25.md)、[实现复核](implementation-review-2026-11-25.md) |
| 采集与对照快照 | [采集诊断](capture-diagnosis-2026-11-25.md)、[诱饵对照](decoy-comparison-2026-11-25.md)、[外部兼容性教训](true-referees.md) |
| 未执行采集计划 | [公网采集窗口](public-window-plan.md) |

历史验收材料描述的是当时实际执行的环境与制品，不能证明另一台主机、另一个构建、后续版本或当前部署通过了相同检查。

未公开证据的引用统一指向[公开证据说明](evidence/README.md)，原归档位置保留在链接标题中；这些原始文件不随仓库发布。
