# 使用 MITRE ATT&CK® 编号复核行为线索

调查员可在[事件检索](event-search.zh-CN.md)按战术和技术筛选，在会话中核对相应的留存事件。这里的规则由 Sahara 定义，版本为 `sahara-techniques-v1`。编号参照 [Enterprise 20.2](https://attack.mitre.org/resources/versions/) 和[战术目录](https://attack.mitre.org/tactics/enterprise/)。界面不会联网查询或发送事件，也没有引入自动处置。

## 从一条记录开始

1. 在「事件检索」先选战术或技术。可以同时指定协议、时间、节点、信号、风险及精确事件 ID。若战术与技术不兼容，界面清除之前选择的技术。使用关键词时也可检索编号及中文短名。审计只记录用过哪些筛选项和匹配数量等操作信息。
2. 点击「查看会话」，展开「MITRE ATT&CK® 行为复核」。核对留存条数、能否判读、其他解释与复核建议。例如普通登录页与合成配置页都可能产生相同的路径信号，仅前者不能支持配置文件的映射。
3. 展开「查看对应事件」。事件按中心接收顺序排列，最多显示各项最早的 20 条，另列总数。点击具体步骤返回精确检索。历史非 UUID 记录只提供脱敏引用。证据员可以根据原会话权限阅读摘要，不能借此进入调查员的检索入口。
4. 核对现场授权活动、日历、已有案件与证据缺口。要引用受限取证材料时需另走[证据审批](operator-access.zh-CN.md)。技术标签不会提升权限风险级别，不能代替案件复核或证明真实操作成功。

## 哪些线索会进入结果

下表只列本版本支持的交叉引用。每个编号在本站仅取与当前观察最接近的一种战术。一个技术在知识库中可以属于多个战术。分类和中文说明都是对本站有限观测范围的解释。

| 编号 | 本地战术 | 支撑记录 | 需要排除的正常情形 |
| --- | --- | --- | --- |
| [T1595](https://attack.mitre.org/techniques/T1595/) | TA0043 | HTTP 客户端自述 | 例行巡检或被复制的标识 |
| [T1190](https://attack.mitre.org/techniques/T1190/) | TA0001 | HTTP 输入语法提示 | 教学、业务样例、测试文本 |
| [T1078](https://attack.mitre.org/techniques/T1078/) | TA0001 | HTTP 或 SSH 仿真登录目标与已投放标记使用信号同时出现 | 演练回归或共享测试入口 |
| [T1059.004](https://attack.mitre.org/techniques/T1059/004/) | TA0002 | 输入中的终端相关语法提示 | 文档片段或普通文本处理 |
| [T1552.001](https://attack.mitre.org/techniques/T1552/001/) | TA0006 | 仿真配置文件目标及相应路径信号 | 获准的配置核对 |
| [T1033](https://attack.mitre.org/techniques/T1033/) | TA0007 | 虚拟终端的当前用户查询 | 技术支持核对操作环境 |
| [T1082](https://attack.mitre.org/techniques/T1082/) | TA0007 | 虚拟终端的系统信息查询 | 安装兼容性检查 |
| [T1083](https://attack.mitre.org/techniques/T1083/) | TA0007 | 虚拟终端的目录列表请求 | 正常浏览 |
| [T1087.001](https://attack.mitre.org/techniques/T1087/001/) | TA0007 | 对合成账户目录的请求 | 获授权的账户盘点 |

自述、语法、目标请求与合成标记是四类观察依据，未换算成恶意概率。规则只读取同一条中心留存记录的协议、请求方法、目标分类和允许的信号。不会读命令原文、网络地址、凭据值或响应正文。MCP 回执和恢复任务、单独 SSH 结束记录、没有支持规则的协议和无关信号均不据此推定技术。

## 统计与接口

- 原有 `GET /api/v1/sessions/{session_id}/analysis` 增加 `technique_review`。规则按查询时的实际留存重算。`mapped + unmapped + unreadable_metadata = retained`。同一记录最多计入一次 `mapped`，可以支持多条不同线索，所以各技术的 `count` 之和可以更大。`unavailable_steps` 是记录的会话步数与现存行数之差，下限为零。
- `items` 中的 `events` 只给出事件引用、中心会话序号和中心接收时间。`truncated` 为真表示未列出全部引用。`techniques` 兼容数组继续使用编号、名称和说明三个字段。旧汇总中的信号不能维持已经失去留存依据的技术映射。调查导出中的分析为本页生成时的会话摘要，可能包含其他页的事件引用。
- `POST /api/v1/event-search` 可传 `technique` 与 `tactic`，两者须指向同一条规则。忽略编号英文字母大小写。未知编号、冲突组合返回 422。只有覆盖的事件返回相应 `techniques` 编号数组。`technique_options` 给出选项，`mapping_version` 和 `catalog` 标记版本。筛选条件、规则版本和目录版本绑定分页游标，升级后旧游标需重新检索。
- 保留规则变更或数据到期后，历史报告与当前查询可能不同。已生成且受保护的报告保留当时的内容。复查差异时先核对生成时间、留存范围、编号和规则版本。

## 本地验证

用新建的合成测试库运行下列命令。启用本机浏览器的方法见[事件检索验收](event-search.zh-CN.md)。测试验证编号范围、协议限制、留存清理、同一事件的多个线索、异常元数据、界面跳转、访问边界及审计。没有从这些合成样本估计真实环境的检出率。

```text
go test -count=1 -run "Test(Technique|EventSearch|Assessment)" ./internal/model ./internal/investigation ./internal/store ./internal/control
```

运行 `go test ./internal/control -run TestNormalScriptControlsPreserveUnknownBehaviorAndTechniqueCoverage -count=1 -v` 可另外核对本机两个合成节点的普通首页、状态和 robots 请求。测试器事先固定四种正常任务模式、两种后留出的模式和实际普通重试，每个会话保留独立的真实接纳编号。它逐项核对会话的未知身份判断、技术线索空集合以及实际留存清理后的不可用步数。该正常脚本负样本不含真实人工或模型参与者，也没有用于估计正例检出率。

MITRE ATT&CK® 与 ATT&CK® 为 The MITRE Corporation 的注册商标。本地规则不代表其意见或认可。参见[使用条款](https://attack.mitre.org/resources/legal-and-branding/terms-of-use/)与[品牌说明](https://attack.mitre.org/resources/legal-and-branding/)。
