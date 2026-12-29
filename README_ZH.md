<p align="center"><img src="internal/control/web/mark.svg" width="76" alt="Sahara"></p>
<h1 align="center">Sahara · 撒哈拉</h1>
<p align="center"><strong>搭建可调查的虚拟网络，让每一次访问都有迹可循。</strong></p>
<p align="center"><a href="README.md">English</a> · 简体中文 · <a href="docs/README.zh-CN.md">使用文档</a> · <a href="https://github.com/Coff0xc/sahara/releases">下载</a></p>
<p align="center"><a href="https://github.com/Coff0xc/sahara/actions/workflows/verify.yaml"><img src="https://github.com/Coff0xc/sahara/actions/workflows/verify.yaml/badge.svg" alt="CI"></a> <a href="LICENSE"><img src="https://img.shields.io/badge/License-AGPL--3.0-blue" alt="AGPL-3.0"></a> <a href="go.mod"><img src="https://img.shields.io/badge/Go-1.27.5-00ADD8" alt="Go"></a></p>

## 产品介绍

撒哈拉是一个可以自己安装、管理和使用的开源蜜罐平台。蜜罐是一套专门用于观察访问行为的模拟服务。它看起来像网站、服务器或企业内部应用，但其中的业务记录是虚构的，供安全研究、教学和防御验证使用。

传统日志通常告诉我们哪个地址在什么时候访问了某个接口。撒哈拉希望进一步回答：一次访问经历了哪些步骤？用户看过什么内容？不同服务上的记录是否属于同一项任务？哪些操作通过了，哪些被拒绝了？管理员能在控制台查看记录、还原过程并导出证据。

它适合安全运营人员调查事件，开发人员验证权限和接口边界，学生在本机学习网络协议、日志分析和访问控制。对脚本和 AI 智能体活动的判断来自行为线索，需要与原始记录一起复核。

![中文控制台总览](docs/showcase/overview-zh.png)

上图为本地合成演示，展示会话、访问事件、告警和节点状态。

## 操作演示

[![实际操作录像：查看控制台和编排蜜罐群](docs/showcase/sahara-tour.gif)](docs/showcase/sahara-tour.mp4)

点击动图可打开原始 27 秒 MP4。录像中的节点、事件和回执均为本地演示数据。

## 产品功能与截图

### 蜜罐管理

通过可视化工作台管理不同场景的模拟服务，查看节点状态、配置版本和发布回执。可按行业组织虚构业务资源，方便在自己的实验网络中学习和验证。

![蜜罐编排工作台](docs/showcase/swarm-zh.png)

### 会话调查与案件管理

在控制台按事件、时间和会话查看记录。案件页面可以集中整理调查线索、相关记录以及人工复核结论，供团队交接。

![案件调查页面](docs/screenshots/case-zh.png)

### 证据与回执

任务时间线把各服务产生的记录按顺序展示，便于核对一次操作在不同系统间的流转。调查人员还可以导出脱敏证据包，交给另一位同事离线校验。

![证据回执页面](docs/screenshots/receipt-zh.png)

| 功能 | 能解决的问题 |
| --- | --- |
| 控制台总览 | 集中查看会话、事件、告警和节点健康状态 |
| HTTP 与虚拟 SSH | 观察网站访问和模拟终端交互 |
| MCP 与合成 AI API | 在隔离实验中观察工具接口和 AI 客户端行为 |
| 低交互协议 | 通过有限的只读模拟了解常见网络服务 |
| 场景管理 | 使用合成业务数据，统一管理实验配置 |
| 节点管理 | 登记设备、检查心跳及发布版本 |
| 事件检索 | 按时间、会话和事件条件定位记录 |
| 任务时间线 | 按顺序核对多服务记录及回执 |
| 案件管理 | 归集证据、分派调查与复核 |
| 行为分析 | 发现重复步骤和自动化活动线索 |
| 运维助手 | 用自然语言检索信息、整理调查结果 |
| 权限与审计 | 管理操作员、审批敏感操作、记录访问 |
| 通知与 SIEM | 向团队或安全日志平台交付事件 |
| 防御实验室 | 使用既有实验数据比较防御策略 |
| 健康、备份与恢复 | 检查服务可用性及数据恢复结果 |

更多界面和当前验收边界见 [产品能力](docs/product-capabilities.md) 与 [使用文档](docs/README.zh-CN.md)。

## 完整产品架构

![撒哈拉产品架构](docs/showcase/architecture-zh.svg)

系统由模拟服务、采集节点、中心控制器和管理台组成。模拟服务产生访问记录，采集节点整理并保护记录，中心控制器统一管理节点和事件。管理员通过浏览器调查会话，而持久化存储用于留存证据、配置和审计。

部署结构、信任边界和数据流详见 [架构文档](docs/architecture.md)。

## 运行时状态图

```mermaid
flowchart TD
    A["启动服务"] --> B["检查配置与存储"]
    B --> C{"中心和节点就绪？"}
    C -->|是| D["接收实验访问"]
    C -->|否| E["报告健康异常"]
    E --> B
    D --> F["生成并持久化事件"]
    F --> G{"中心接收成功？"}
    G -->|是| H["入库、去重及会话关联"]
    G -->|否| I["保留待发送记录"]
    I --> G
    H --> J["管理台检索与人工调查"]
    J --> K["导出证据或归档"]
    D --> L["停止服务并检查待发记录"]
```

节点网络暂时中断时，待发记录通过本地队列保留；实际服务在异常状态下可拒绝请求。管理者需要检查健康、积压和交付回执，确认记录是否最终入库。

## 与其他产品对比

各项目的重点不同。下表根据仓库内记录的官方文档比较典型用途，便于选型。

| 产品 | 主要用途 | 典型特点 |
| --- | --- | --- |
| [Sahara](https://github.com/Coff0xc/sahara) | 多协议任务调查与防御教学 | 统一工作台、任务时间线、案件与证据复核 |
| [T-Pot](https://github.com/telekom-security/tpotce) | 综合蜜罐部署与监控 | 多种蜜罐集成、日志检索与可视化 |
| [Cowrie](https://github.com/cowrie/cowrie) | SSH / Telnet 交互观察 | 虚拟终端、命令记录与回放 |
| [OpenCanary](https://github.com/thinkst/opencanary) | 内网诱捕告警 | 轻量、多协议告警 |
| [Dionaea](https://github.com/DinoTools/dionaea) | 恶意样本捕获研究 | 网络协议模拟与样本捕获 |

详细依据、版本和实现范围见 [产品能力与对比](docs/product-capabilities.md)。

## Datasheet · 产品规格

| 项目 | 规格 |
| --- | --- |
| 当前开发版本 | 2.14.0-dev，控制库 schema 23 |
| 开发语言 | Go，版本要求见 go.mod |
| 管理界面 | Web，简体中文与 English |
| 数据存储 | SQLite WAL，节点本地持久投递队列 |
| 主要协议 | HTTP、SSH、MCP；可选合成 OpenAI/Ollama 兼容接口 |
| 附加协议 | Redis、MySQL、FTP、SMTP、Telnet 等有限模拟；Modbus/TCP 与 MQTT 有独立本机实验 |
| 管理规模 | 当前单中心配置上限 20 节点；单计划每节点最多 24 项资源。现场吞吐需独立验收 |
| 证据管理 | 加密存储、脱敏导出、审计、离线校验 |
| 部署形态 | 本机预览、单机容器、中心与节点分离 |
| 支持的预览平台 | Windows amd64、Linux amd64、Linux arm64 |
| 可选组件 | 本地或配置的模型复核，默认演示无需模型密钥 |
| 许可证 | AGPL-3.0 |

协议兼容范围见 [协议目录](docs/protocol-catalog.zh-CN.md)。性能和可靠性见 [容量规划](docs/capacity-plan.zh-CN.md)、[验收记录](docs/product-acceptance.zh-CN.md)。

## 部署方案

| 方案 | 适合谁 | 参考 |
| --- | --- | --- |
| 临时本机实验 | 初学者、开发者、课程演示 | 下方快速开始 |
| 长期本机站点 | 个人研究、隔离实验室 | [设置向导](docs/setup-wizard.zh-CN.md) |
| 单机容器 | 独立测试 VM | [单机部署](deploy/standalone.md) |
| 中心与节点分离 | 受控的多节点防御实验 | [部署运维参考](docs/operations-reference.zh-CN.md) |
| 备份与升级 | 已有站点的维护人员 | [备份恢复](docs/recovery-operations.md) · [升级](docs/site-upgrade.zh-CN.md) |

### 快速开始

在安装 Go 1.27.5 或更新版本的计算机上运行：

```bash
git clone https://github.com/Coff0xc/sahara.git
cd sahara
go run ./eval/agent-lab -workbench
```

打开终端打印的本机 Workbench 地址，使用 Token file 指向的临时令牌登录。进入总览、会话、任务时间线查看预先生成的合成数据。按 Ctrl+C 退出，临时工作台最长运行 15 分钟。

长期站点可按 [完整安装与运维指南](docs/operations-reference.zh-CN.md) 选择适合的平台和安装方式。预览版本需在隔离设备评估，真实部署应检查权限、网络隔离、备份与恢复。

## 推荐 PoC · 概念验证

以下实验使用本机合成数据，可以用来判断产品是否满足自己的需要。

| 实验 | 操作 | 验收标准 |
| --- | --- | --- |
| 第一次调查 | 启动临时工作台，打开总览和会话列表 | 每条事件可以追溯到会话 |
| 权限验证 | 查看样例中被拒绝的操作及时间线 | 能说明拒绝发生在哪一步 |
| 证据交接 | 在样例案件中整理证据并校验导出 | 另一位同学或同事能独立复核 |
| 运维恢复 | 在隔离测试站点检查健康和备份 | 恢复后记录与站点状态可核对 |

[首次调查指南](docs/first-investigation.zh-CN.md) · [实验与验收](docs/acceptance-workflows.zh-CN.md)

## 解决方案

- **企业安全运营**：把散落的访问事件整理成可交接调查的案件，供人工复核。
- **开发与测试**：在合成业务环境验证访问控制是否按预期工作，保留可复查记录。
- **高校课程与实验室**：通过网页和模拟终端学习协议、日志、会话及证据分析。
- **AI 安全研究**：在授权的受控环境研究自动化客户端行为，使用重复可验证的实验数据比较防御策略。

## 文档与社区

[中文文档目录](docs/README.zh-CN.md) · [English docs](docs/README.md) · [CLI](docs/cli.md) · [更新日志](CHANGELOG.md) · [贡献指南](CONTRIBUTING.md) · [路线图](docs/roadmap.zh-CN.md)

仅在自有或获得授权的隔离环境使用。请勿在公开议题中提交真实凭据、流量或个人信息。安全问题请见 [SECURITY.md](SECURITY.md)，使用范围见 [LEGAL.md](LEGAL.md)。

[AGPL-3.0](LICENSE) · [第三方声明](NOTICE)
