# E33 跨区任务归组的合成对照

本地回放复用 E09、E32 的授权观测和本地索引，E25 日历、E26 业务步骤和 `workflow.Build`。不读取客户档案，不访问网络，不回写原案。`source=synthetic` 是唯一允许的输入域。相同来源及一分钟内的观察只能提示。演练时间为 2027-02-22 14:00 UTC 起十分钟，默认判断水位 14:04。演练生成的许可和证据摘要只用于隔离试验，现场审批、跨区签名传输和真实主体归属均未验证。

## 运行

```powershell
'{"source":"synthetic","mode":"demo"}' | go run ./eval/enterprise association
'{"source":"synthetic","mode":"replay","trials":[{"slot":19,"template":"artifact-search","route":"http_ssh","variant":"confirmed","same_source_hint":true}]}' | go run ./eval/enterprise association
go run ./eval/study association --rounds 10
./scripts/test-windows.ps1 -Packages @('-count=1','-v','-run','^Test(Association|ReviewMatrix|Classification|UnresolvedParents)','-bench','^BenchmarkAssociation$','-benchmem','-benchtime=3x','./internal/enterprise','./eval/enterprise','./internal/workflow','./eval/study')
```

`replay` 接受 1 至 64 个互异的 `slot`，每个取值 1 至 65535。模板可选 `artifact-search` 或 `purchase-review`，路径可选 `http_ssh`、`ssh_mcp`、`http_mcp`。最后一项跳过直接交接，必须显示未知。`variant` 可选 `confirmed`、`denied`、`removed`、`lost_origin`、`lost_destination`、`bad_revision`、`missing`、`late_before`、`late_after`、`expired`、`repeated`、`withdrawn`。无效输入或输出失败退出 2。合法的未知状态退出 0，须另读 `decision`。

## 核验与运维

- `ReviewAssociation` 复核独立传入的两端范围和谱系、计划摘要、完整采集和精确事件证据。观测必须为演练、成功且时序可判。业务侧两个相邻步骤须为同根、同对象、同修订、同版次，且父事件与时间一致。拒绝仅同名、同源、近时、跳步、已清理及不一致的材料。
- 补证以水位重演，修订 1 提交补证，修订 2 引用前一摘要并撤销。完全重复的提交只记重放，同号冲突、顺序错误或前置摘要不符整批拒绝。新水位须从当前材料重算，旧的内存对象仅代表旧水位。过期或已撤销返回未知，缺口包含材料、角色、可补性和截止时间。
- E34 消费方在本地同时核验 `InScope(from,to)` 与 `VerifiedAt(at)`，只在通过时使用 `Reference()`。输出 JSON 省略事件、对象、根引用、谱系与内部核验状态，重新读回不能充当已核验凭据。该 JSON 不可直接跨区外发。
- 回退时停止使用自动归组，将本地原件、原案和补证链交人工复核。无需数据库回滚。原有 `eval/study`、线上采集和生产归组均未修改。

## 分组证据

原始合成输入与真值分别固定 SHA-256，测试先预测再打开真值文件，结束时逐字节对照。26 例中 2 例不可评分，24 例判对 18（同任务 10，分开 8），错并、错拆各 0，未知 6，含 5 份同任务真值。计时重复不扩大样本量。输入和真值在 LF 下的摘要分别为 `39e5ed7ca8d3d160c2cbf0550e2beed2ee6f92c1b83b45e815f41e37d2137cdc` 和 `2460bc99943257aabc5a11dfaa569c9971b65bc8e3ecd6713d6f6bbe161070b4`。

对六个未知项分别复制原图，按固定槽位单独生成一组虚构的 E26 交接证据。材料为新合成情景，不代表找回历史原件。以下编号均属原始 `eval/study` 档案。

| 副本 | 保留会话和交接 | 无补证 | 加入材料 | 撤销后 |
|---|---|---|---|---|
| case-19 | HTTP → SSH，同源 | 未知 | 关联 | 未知 |
| case-20 | HTTP → SSH，来源空 | 未知 | 关联 | 未知 |
| case-21 | SSH → MCP，异源 | 未知 | 关联 | 未知 |
| case-22 | HTTP → MCP，同源且缺中间步骤 | 未知 | 未知 | 未知 |
| case-23 | HTTP → SSH 已核验，补 SSH → MCP | 未知 | 关联 | 未知 |
| case-24 | HTTP → SSH，原会话已丢失 | 未知 | 未知 | 未知 |

五份同任务真值恢复四份，新增明确错误 0。另有 801 至 814 共 14 份开发者编写的合成留出对照，预期可核验的 4 份关联，其余 10 份未知。该组未独立盲测，不汇入前两组。单机 Windows amd64 测试含 E26 校验，预先编译日历，3 次平均 14,694,700 ns/op、6,995,592 B/op。仅供本次运行复现。

本次日志位于忽略目录 `dist/_enterprise-lab-02`，包括 `e33-original-26.json`、`e33-demo.json`、`e33-association-02.log` 和 `e33-association-03.log`。后者按三个独立测试轮次记录逐案图、补证和撤销修订摘要。原版本 CLI 曾在主程序接线前退出 2，接入后已复跑成功。
