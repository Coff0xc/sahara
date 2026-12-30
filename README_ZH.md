<p align="center"><img src="internal/control/web/mark.svg" width="64" alt="Sahara"></p>

<h1 align="center">Sahara · 撒哈拉</h1>

<p align="center"><strong>面向证据分析与安全研究的分布式蜜罐平台</strong></p>

<p align="center">
  <a href="https://github.com/Coff0xc/sahara/actions/workflows/verify.yaml"><img src="https://github.com/Coff0xc/sahara/actions/workflows/verify.yaml/badge.svg?branch=main" alt="CI"></a>
  <a href="https://github.com/Coff0xc/sahara/releases"><img src="https://img.shields.io/github/v/release/Coff0xc/sahara" alt="Release"></a>
  <a href="LICENSE"><img src="https://img.shields.io/badge/license-AGPL--3.0-334155" alt="AGPL-3.0"></a>
  <br><a href="README.md">English</a> · <strong>简体中文</strong>
</p>

**Sahara 3.1.0 · schema 23**

## 概述

Sahara 是一个开源、自托管的蜜罐系统，用于研究访问者与合成服务的交互。分布式探针、中心状态与证据账本、调查工作台共同构成观测链路，支持 HTTP、虚拟 SSH 与可选 MCP 接口之间的任务历史分析。

研究重点是受控条件下证据、策略决策、跨服务关联与调查结论的可复核性。行为指标用于辅助分析。AI 身份判定、总体检出率及因果效应需要独立证据与评估。

## 操作实录

<a href="https://github.com/Coff0xc/sahara/raw/refs/heads/main/docs/showcase/sahara-tour.mp4"><img src="docs/showcase/investigation-zh.gif" width="100%" alt="Sahara 本地合成工作台操作实录"></a>

*41 秒双语实录，使用独立回环实验环境中的合成数据。* [完整视频（MP4）](https://github.com/Coff0xc/sahara/raw/refs/heads/main/docs/showcase/sahara-tour.mp4) · [工作流实验](eval/agent-lab/README.md)

<a id="poc"></a>
## 快速开始

需要 [go.mod 指定的 Go 工具链](go.mod)及浏览器。请在自有或获授权的隔离环境中运行。

```bash
git clone https://github.com/Coff0xc/sahara.git
cd sahara
go run ./eval/agent-lab -workbench
```

打开终端输出的 `Workbench` 地址，使用 `Token file` 指向的临时令牌登录。查看**总览、任务时间线、调查时光机**。实验包含八个合成会话，运行 15 分钟或按 Ctrl+C 后结束。

<a id="features"></a>
## 研究能力

| 方向 | 范围 |
| --- | --- |
| 分布式采集 | 节点注册、策略同步、证据加密、本地持久队列 |
| 服务仿真 | HTTP、虚拟 SSH、可选 MCP、合成业务流与蜜罐编排 |
| 调查分析 | 事件检索、任务时间线、证据关联、历史回放、签名案件 |
| 运行管理 | 权限控制、审计、留存、健康监测、副本及恢复 |
| 试验评估 | Agent 边界试验、离线策略对照、可复现的合成实验 |
| 集成 | 脱敏 SIEM 事件流、通知、区域复核及投递对账 |

<a id="design"></a>
## 系统架构

[![Sahara 分层子系统架构](docs/showcase/architecture-zh.svg)](docs/showcase/architecture-zh.svg)

控制中心管理站点状态与运营入口。探针维护本地待发送队列并接收有版本的策略。可选服务与研究账本具有独立的执行及存储边界。

[完整 SVG](https://github.com/Coff0xc/sahara/raw/refs/heads/main/docs/showcase/architecture-zh.svg) · [架构参考](docs/architecture.md) · [管理接口](docs/management-api.md) · [配置](docs/configuration.md)

## 运行时状态

[![Sahara 运行时状态转换图](docs/showcase/runtime-zh.svg)](docs/showcase/runtime-zh.svg)

策略新鲜度、观测持久化及中心恢复是不同的状态机。中心有效回执确认事件交付。待发送队列保留记录用于重试，中心按事件 ID 去重。

[完整 SVG](https://github.com/Coff0xc/sahara/raw/refs/heads/main/docs/showcase/runtime-zh.svg) · [恢复运维](docs/recovery-operations.md) · [任务工作台](docs/workflow-workbench.md)

## 实验复现

```bash
go test ./...
python scripts/check_guides.py
```

| 材料 | 参考 |
| --- | --- |
| 评测方法与数据集 | [eval/](eval/README.md) |
| 边界对照试验 | [试验协议](docs/trial-protocol-v1.md) |
| 离线策略对照 | [防御实验](docs/defense-lab.md) |
| 企业实验结果 | [实验结果](docs/enterprise-lab/latest-results.zh-CN.md) |

<a id="deploy"></a>
## 部署与文档

使用 `go build ./cmd/sahara` 构建 Go 命令行程序。已发布的二进制、源码包及版本信息见 [Releases](https://github.com/Coff0xc/sahara/releases)。

- [运维参考](docs/operations-reference.zh-CN.md) · [部署](deploy/standalone.md) · [命令行](docs/cli.md)
- [文档索引](docs/README.zh-CN.md) · [变更记录](CHANGELOG.md) · [贡献指南](CONTRIBUTING.md)

部署前请阅读 [法律说明](LEGAL.md) 与 [安全说明](SECURITY.md)。仅在获授权环境中操作，共享实验材料时使用合成数据。

## 许可与引用

AGPL-3.0。参见 [LICENSE](LICENSE)、[NOTICE](NOTICE) 与 [CITATION.cff](CITATION.cff)。
