# Sahara 专项蜜罐试点资料

[版本路线与模块进度](https://github.com/Coff0xc/sahara/issues/13) · [隔离试点部署与回退](../protocol-chain.zh-CN.md) · [跨协议实验结论](../../eval/protocol-chain/RESULTS.zh-CN.md)

这些资料记录了三次迭代，截图取自临时本地实例的合成任务。发布标签 v2.10.1 使用 schema 11，后续主干构建 `0c0a41d` 使用 schema 12。早期跨协议试点使用 schema 13，当前试点 2.14.0-dev 打开控制库即迁移到 schema 18。先备份，再在独立目录按[部署与回退说明](../protocol-chain.zh-CN.md)验证副本。

## 阅读顺序

| 主题 | 在线阅读 | 离线资料 |
| --- | --- | --- |
| MCP 恢复与 HTTP、SSH 多阶段任务 | [实施方案](../agent-implementation.zh-CN.md) · [早期对照](../../eval/agent-lab/README.md) | [实施方案 PDF，12 页](Sahara-Agent-Implementation.zh-CN.pdf) |
| HTTP 到 SSH 再到 MCP 的只读交接 | [部署手册](../protocol-chain.zh-CN.md) · [运行方法](../../eval/protocol-chain/README.md) | [跨协议对照汇总](../../eval/protocol-chain/results/summary.json) |
| 能力边界、同类项目与工程质量 | [技术评审](../agent-capability-assessment.zh-CN.md) · [入口复验](../../eval/protocol-chain/review/README.zh-CN.md) | [评审 PDF，14 页](Sahara-Agent-Review.zh-CN.pdf) · [复验材料 ZIP](../../eval/protocol-chain/review/Sahara-Review-Evidence.zip) |

评审对应提交 `2e0e6e8`。复验包内含复现脚本、合成测试日志、统计结果、两次评审文档的补丁及完整性清单。解压后先阅读 `README.zh-CN.md`。迁移断言的临时修改只用于分离失败原因。实际测试状态和后续修复以对应提交及 Issue 为准。

在仓库根目录运行 `sha256sum -c docs/agent-pilot/SHA256SUMS` 可校验两份 PDF、六张截图和复验包。源码与实验结果保存在 Git 历史中。试点构建产物不作为正式版本发布。

## 工作台演进

| 阶段 | 总览 | 调查 |
| --- | --- | --- |
| MCP 恢复，`02b3c96` | [恢复任务分布](sahara-workbench.png) | [恢复与拒绝记录](sahara-investigation.png) |
| HTTP 与 SSH，`b1e23e8` | [多阶段任务分布](sahara-jobs-workbench.png) | [任务选择与修订](sahara-jobs-investigation.png) |
| 跨协议试点 | [交接统计](sahara-protocol-chain-overview.png) | [跨会话证据](sahara-protocol-chain-evidence.png) |

![交接总览包含从 HTTP 开始和从 SSH 直接开始的两类任务](sahara-protocol-chain-overview.png)

两类任务的分母不同。统计 HTTP 全链完成率时，只计入能查回同一 HTTP 起点的两次兑换。直接 SSH 路径单列。只读回执可以由脚本获得，不能单凭回执判断操作者身份。
