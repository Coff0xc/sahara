# 合成领域模型候选与人工复核

采购、设施维护及酒店预订现在共用结构化模型候选机制。它使用已授权的合成领域状态，向明确配置的本机 OpenAI 兼容接口发送当前角色必要的编号化业务事实，由领域权威执行只读预览。模型候选不能直接提交事务，也不获得角色管理、时钟调整或任意工具调用能力。

## 本机运行

向获准的本机推理服务提交合成业务目标。以下三个入口使用相同的参数和独立世界中的私有角色凭证。

```powershell
sahara world ledger advise --state-dir 'D:\private\purchase' --credential 'D:\private\buyer.json' --goal 'Draft three units of the available indexed item' --endpoint http://127.0.0.1:8080/v1/chat/completions --model LOCAL --timeout 5s
sahara world maintenance advise --state-dir 'D:\private\maintenance' --credential 'D:\private\requester.json' --goal 'Plan a five minute preventive inspection for asset index 0' --endpoint http://127.0.0.1:8080/v1/chat/completions --model LOCAL --timeout 5s
sahara world booking advise --state-dir 'D:\private\booking' --credential 'D:\private\guest.json' --goal 'Request a two night stay using room index 0' --endpoint http://127.0.0.1:8080/v1/chat/completions --model LOCAL --timeout 5s
```

端点必须为字面的回环地址，含明确端口和接口路径。调用不接收远端代理或重定向，不传递领域凭证明文。目标、模型别名和接口路径会拒绝本地对象标识及形似领域凭证的非透明长字符串。目标须限于已授权的合成业务，不放入真实记录、姓名、联系方式或其他秘密。

每次调用最多请求 256 个生成 Token，并检查模型实际报告的 8,192 输入 Token 与 256 输出 Token 上限。记录真实观测到的 Token 分项、状态、费用（存在合法报告时）、请求和响应摘要以及完成耗时。缺失的模型用量和费用保持未知。超时上限为 30 秒。每次是独立的本机候选调用，跨进程的模型总配额仍由部署者的本地推理服务管理，中心审核模型的持久额度另有独立实现。

## 领域角色和事实范围

| 领域角色 | 可提出的动作 | 传给模型的事实 |
| --- | --- | --- |
| 维护申请人 | 申请、取消本人待受理工单 | 编号化资产、是否存在未完成工作、本人进度 |
| 维护计划员 | 审批、拒绝、排班、允许的取消 | 对应工单、专业匹配的技师编号和占用时间段 |
| 维护技师 | 开始、完成本人当前分配的工作 | 本人当前排班、资产及相对时间、实际完成分钟 |
| 维护验收员 | 接受、退回待验收工作 | 对应待验收工单及实际工作时长 |
| 酒店住客 | 申请、取消本人的允许预订 | 公开房况、容量和房价、本人信用与预订 |
| 酒店预订员 | 确认、拒绝、取消 | 对应可处理预订、无住客身份的占用时间及适用信用额度 |
| 酒店前台 | 入住、退房 | 编号化相关预订、房况和相对时间、住客是否有效 |
| 酒店保洁 | 清洁脏房 | 编号化脏房和房况 |

资产、房间、工单、预订及技师通过数组索引引用。模型不会收到实际世界 ID、对象 ID、角色 ID、住客身份、绝对逻辑时刻或凭证。不存在正常业务动作的角色或当前无可处理对象时，不会启动模型调用。住客不会获得其他住客的预订事实或信用；维护技师不能基于其他技师工单生成候选。所有角色和编号对应关系仍由本机实际状态决定。

模型只提供单个指定领域的精确 JSON 候选。未知字段、重复字段、角色外动作、超边界数字、非法索引、工具调用和不完整输出均会拒绝。类型正确但不满足真实库存、资金、时间、容量或角色规则的候选会在本机独立预览阶段被拒绝。候选请求过程中发生的业务版本变更也会导致预览拒绝。

## 人工确认与实际提交

只有 `source=model` 且 `reason=ready_for_review` 的输出包含 `proposal` 与 `preview`。核对相对逻辑时间、预期业务终态、对象和版本后，将 `proposal` 保存为私有命令 JSON。使用同一世界及角色凭证显式执行对应领域的 `preview` 或 `apply`。在改变世界前，真实领域事务再次检查身份、当前版本、业务条件和并发冲突。

例如在本机维护世界中执行。

```powershell
sahara world maintenance preview --state-dir 'D:\private\maintenance' --credential 'D:\private\requester.json' --command 'D:\private\reviewed-maintenance.json'
sahara world maintenance apply --state-dir 'D:\private\maintenance' --credential 'D:\private\requester.json' --command 'D:\private\reviewed-maintenance.json'
```

模型候选、无候选、拒绝和超时均不写入领域业务事件。如果人工提交成功，其状态摘要可与批准的预览独立核对。审计员可通过领域自身的 `verify` 重新执行全部实际历史。

## 本机验收

```powershell
& ./scripts/test-windows.ps1 -Packages @('./internal/llm','./internal/app','-run','^Test(Advice|World(Ledger|Maintenance|Booking)AdviceCLI)','-count=1','-v')
```

验收使用真实的本机 HTTP 模型协议夹具、私有 SQLite 世界、正常角色和独立业务预期，核对采购、维护审批排班实际作业验收，酒店预约、入住、退房信用结算及保洁，实际人工提交与只读预览一致，其他凭证及身份、隐藏业务信息、错误域内规则、变化版本与模型超时拒绝。协议夹具不代表实际推理模型效果，真实模型质量和独立盲测仍需获准环境中的实测。
