# 文档导航

先看仓库根目录的[中文 README](../README_ZH.md)了解产品和快速开始，再按任务查阅下表。[法律说明](../LEGAL.md)和[安全策略](../SECURITY.md)适用于所有部署。英文入口见 [Documentation index](README.md)。

## 按目标阅读

| 目标 | 文档 | 适用范围 |
| --- | --- | --- |
| 了解已经实现什么、哪些只是调查线索 | [产品能力与验收边界](product-capabilities.md) | 当前能力、证据限制、与成熟产品的功能对照 |
| 理解运行结构与信任边界 | [架构说明](architecture.md) | 中心、节点、数据流与安全边界 |
| 部署单机或分布式实例 | [单机部署](../deploy/standalone.md)、[中心 Compose](../deploy/compose.hub.yaml)、[节点 Compose](../deploy/compose.node.yaml) | 部署拓扑和宿主配置 |
| 日常使用 | [操作手册](usage.md) | CLI 和运营流程 |
| 查看所有文档 | [英文总目录](README.md) | 完整主题清单 |

## 配置、API 与功能接口

| 文档 | 内容 |
| --- | --- |
| [配置参考](configuration.md) | 环境变量、默认值、角色范围和加载方式 |
| [控制端 API 参考](management-api.md) | 管理 API、节点内部 API、分页和敏感操作 |
| [指标字典](metrics.md) | Prometheus 指标与关联链字段 |
| [MCP 诱饵](mcp.md) | 探针侧可选 MCP 协议 |
| [OpenAI 兼容诱饵](public-ai-adapter.md) | 合成 `/v1/chat/completions` 接口 |
| [场景编译器](scenario-compiler.md) | 场景包的编写、校验和当前发布边界 |
| [终端内核](terminal.md) | SSH 实现与虚拟文件系统 |
| [来源调查](source-investigation.md) | 来源读取、白名单和处置边界 |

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

## 研究、验证与历史材料

| 范围 | 文档 |
| --- | --- |
| 产品与研究现状 | [综合评估](research-v2.5/assessment.md)、[功能覆盖](research-v2.5/function-coverage.md)、[厂商与项目对照](research-v2.5/vendor-landscape.md)、[蜜罐指纹审查](research-v2.5/fingerprint-review.md)、[研究与模块对应](reference-integration.md) |
| 后续计划 | [下一轮迭代](next-iterations.md) |
| 较早可靠性和验收 | [可靠性 v2.4](reliability-v2.4.md)、[部署验收记录](deploy-acceptance.md)、[验证记录](verification.md) |
| 历史版本记录 | `release-v2.*.md`、`acceptance-v2.*.md`、`quality-v2.*.md` 和 `*-2026-11-25.md` 是历史快照，可能引用未发布的外部或本地证据。 |

历史验收材料描述的是当时实际执行的环境与制品，不能证明另一台主机、另一个构建、后续版本或当前部署通过了相同检查。
