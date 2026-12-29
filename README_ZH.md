<p align="center">
  <img src="internal/control/web/mark.svg" alt="" width="64">
</p>

<h1 align="center">Sahara · 撒哈拉</h1>

<p align="center"><strong>编排蜜罐群，追踪跨协议任务，离线核验证据。</strong></p>

<p align="center">
  <a href="https://github.com/Coff0xc/sahara/actions/workflows/verify.yaml"><img alt="CI" src="https://github.com/Coff0xc/sahara/actions/workflows/verify.yaml/badge.svg"></a>
  <a href="go.mod"><img alt="Go 1.27.5" src="https://img.shields.io/badge/Go-1.27.5-137768"></a>
  <a href="LICENSE"><img alt="AGPL-3.0" src="https://img.shields.io/badge/License-AGPL--3.0-c94b21"></a>
  <a href="https://github.com/Coff0xc/sahara/stargazers"><img alt="GitHub stars" src="https://img.shields.io/github/stars/Coff0xc/sahara?style=flat&amp;color=e99b4a"></a>
</p>

<p align="center">
  <a href="README.md">English</a> · <strong>简体中文</strong> &nbsp; / &nbsp;
  <a href="docs/showcase/sahara-tour.mp4"><strong>▶ 27 秒演示</strong></a> &nbsp;·&nbsp;
  <a href="#快速开始">快速开始</a> &nbsp;·&nbsp;
  <a href="#架构与数据流">架构图</a> &nbsp;·&nbsp;
  <a href="docs/README.zh-CN.md">文档</a>
</p>

**Sahara 是一个可以自托管的开源蜜罐平台。** 你可以搭建一套虚拟企业环境，让来访者在网页、SSH 终端和 MCP 工具之间完成任务。随后，沿着工单和回执逐步还原操作过程，研判其中可能存在的脚本或 AI 智能体活动。

[![撒哈拉中文总览，8 个会话共留下 49 条事件，2 次提交被拒绝](docs/showcase/overview-zh.png)](docs/showcase/overview-zh.png)

**从一条告警开始。** 两个会话都试图提交一份只读计划，写入均被拒绝。它们分别看到了什么？哪一步跟随了诱饵？从哪里开始尝试修改状态？截图中的案例可以在本机复现，全程使用合成数据，无需模型密钥。

## 快速开始

安装 [Go 1.27.5 或更新版本](go.mod)，在终端启动临时工作台。

```bash
git clone https://github.com/Coff0xc/sahara.git
cd sahara
go run ./eval/agent-lab -workbench
```

1. 打开终端中 `Workbench` 后的本机地址。读取 `Token file` 指向的临时文件，用里面的令牌登录。右上角可切换中英文。
2. 在 **总览** 查看两条告警，进入 **会话** 对照 HTTP 和 SSH 记录。打开 **任务时间线**，查看工单发放、只读操作和提交被拒绝的先后顺序。
3. 按 **Ctrl+C** 退出并清理临时数据。工作台最长运行 15 分钟，只监听本机回环地址。

**当前开发版 · 2.14.0-dev · schema 23**

长期使用可按[建站指南](docs/operations-reference.zh-CN.md#快速开始)编译并启动本地向导。已有版本 22 的站点需先停机、核对备份，再[升级到新目录](docs/site-upgrade.zh-CN.md)。

[40 项开发进展、入口和验收边界](docs/upgrade-40.zh-CN.md) · [防御回归、受控评测与试点](docs/acceptance-workflows.zh-CN.md) · [接收端对账](docs/receiver-reconcile.zh-CN.md)

「AI 试验」中的[蜜罐告警黑板评测](docs/fact-benchmark.zh-CN.md)可对照 R8 与历史策略，检查同流错例、补证前后终局变化、来源校准和关联警示。共同曾错、仅候选新增错误、终局错转对和错转拒分别统计。平票始终未判。使用 `sahara fact-benchmark --verify 报告.json --require-current-majority --require-improvement --require-safety --require-shared` 复验。

## 搭建你的蜜罐群

把服务拖到节点上，或按 **Alt + J** 打开助手，输入「为金融和云资产规划 3 台节点共 18 项服务」。本地规划器会从双语目录匹配资源。核对每台设备的清单，确认发布，再看节点心跳带回的版本回执。需要撤回时可以恢复上一版计划。

| 中文编排画布 | English builder |
| --- | --- |
| [![中文离线演示，已组合办公中心、云平台和算力集群](docs/showcase/swarm-zh.png)](docs/showcase/swarm-zh.png) | [![English editor showing office, cloud and compute nodes](docs/showcase/swarm-en.png)](docs/showcase/swarm-en.png) |

[**▶ 观看 27 秒中英字幕演示**](docs/showcase/sahara-tour.mp4) · [下载 MP4](https://raw.githubusercontent.com/Coff0xc/sahara/main/docs/showcase/sahara-tour.mp4) · [查看英文总览](docs/showcase/overview-en.png)

视频中的设备和回执为离线模拟，实际发布需要已登记的 HTTP 探针。[资源目录](docs/swarm-resources.zh-CN.md)覆盖金融、能源、通信、政务、开发者、Web3、云平台、Kubernetes 和 AI 算力等场景。**90 个分组、1,045 项只读 HTTP 资源**共享现有监听器，每项有独立路径和返回字段。单个计划最多编排 **20 个节点**，每个节点最多启用 **24 项资源**。

## 可以用它调查什么

| 想弄清的问题 | 在哪里看 |
| --- | --- |
| HTTP、SSH 和 MCP 的三段记录属于同一项任务吗？ | 打开[任务时间线](docs/workflow-workbench.md)，逐一核对一次性交接凭证、业务修订和回执缺口。相同来源地址只作关联线索。 |
| 客户端没有明显特征，怎么发现重复动作？ | [蜜罐群行为学习](docs/agent-markers.zh-CN.md#蜜罐群历史行为学习)从历史会话中提取 3 至 5 步的序列，再用较晚出现的独立来源核对。点击任一步即可回到对应会话。 |
| 智能体标签是从哪里来的？ | 在[智能体规则库](docs/agent-markers.zh-CN.md)查看命中渠道和规则版本。初始覆盖 39 个框架家族，可选启用公开源发现，查看待佐证项或回滚更新。 |
| 能否在本地完成日常研判？ | [运维助手](docs/assistant.zh-CN.md)内置 18 项技能，支持查看节点、检索事件、关联会话和拟定计划。[自动研判](docs/automation.zh-CN.md)按条件触发，本机模型复核可单独开启。 |
| 怎样让同事独立检查结论？ | 导出[签名脱敏案件包](docs/investigation-cases.md)，离线验证证据。在[防御实验室](docs/defense-lab.md)用同一批历史事件比较策略效果。 |

**如何看待研判结果**　交接凭证可以证明任务如何流转。重复节奏和框架标记只提示可能存在自动化行为，无法单独确认操作者身份、AI 自主决策或漏洞利用成功。

## 架构与数据流

[![撒哈拉九步架构图，从计划审批、探针采集和持久队列，到证据存储、行为学习与案件交付](docs/showcase/architecture-zh.svg)](docs/showcase/architecture-zh.svg)

- **管理与发布**　管理员在私有控制台确认计划。已登记节点通过心跳拉取分配，回报实际应用的版本。
- **采集与入库**　探针在本地加密证据，投递失败时保留队列。中心按事件 ID 去重，核对交接关系，将会话写入 SQLite，支持可选的同步恢复副本。
- **调查与交付**　学习标签与原始记录分开保存，读取来源地址会留下审计记录。可向 SIEM 交付[脱敏 ECS 事件](docs/siem-export.md)。
- **独立服务**　[AI 诱捕](docs/ai-decoy-v2.4.md)和[受控智能体试验](docs/agent-boundary-trials.md)各自保存记录。[Modbus/TCP 与 MQTT 仿真](docs/industrial-local.zh-CN.md)仅在回环地址独立运行。

[信任边界](docs/architecture.md) · [协议目录](docs/protocol-catalog.zh-CN.md) · [配置参数](docs/operations-reference.zh-CN.md#功能参数) · [容量与验收](docs/operations-reference.zh-CN.md#容量与验收) · [故障恢复](docs/recovery-operations.md)

## 一起完善撒哈拉

欢迎从一个**带预期时间线的合成场景**开始贡献。写清楚正常业务要走哪几步，哪一步应被拒绝，以及复核时应当看到哪些证据。[贡献指南](CONTRIBUTING.md) · [路线图](docs/roadmap.zh-CN.md) · [更新日志](CHANGELOG.md)

如果撒哈拉帮你复现了一次调查，欢迎给[项目点个 Star](https://github.com/Coff0xc/sahara)，让更多防守团队找到它。

仅限在自有或取得书面授权的隔离环境中使用。请勿在公开议题上传真实流量或凭据。[私下报告安全问题](SECURITY.md) · [使用边界](LEGAL.md) · [AGPL-3.0](LICENSE) · [第三方声明](NOTICE)
