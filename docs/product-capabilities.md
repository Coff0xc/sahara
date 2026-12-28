# Sahara 产品能力与验收边界

本文件区分“代码已实现”“本地测试可验证”和“正式部署效果”。Sahara 是面向 AI Agent、脚本和人工攻击者的防御型蜜罐；交互信号是调查线索，不是 AI 身份证明。接口测试里的 20 个节点不是 20 台物理服务器；容器测试里的模拟攻击也不是已捕获的真实 AI 攻击。

2026-11-29 的逐项能力审计和当时改进见 [2.5 综合评估](research-v2.5/assessment.md)、[22 项功能矩阵](research-v2.5/function-coverage.md) 与 [发布说明](release-v2.5.md)；它们先于 2.10.1 Agent 边界试验，不包含该试验平面的功能。当前试验能力、代码入口和限制见本文开头的 [Agent 边界试验](agent-boundary-trials.md) 概述及[完整中文指南](agent-boundary-trials.zh-CN.md)。其他历史验收记录不替代本机和目标部署的实际验证。

## 当前开发版的操作范围

控制库 schema 23 仍处于预览阶段。下表给出当前入口，后文保留研究依据与历次验收。跨平台、现场容量和第三方平台的结果需要分别核对。完整进展见[工程交付说明](production-readiness-research/round2.zh-CN.md)。

| 目标 | 可执行的操作 | 验收边界 |
|---|---|---|
| 个人设备 | [离线程序安装](wizard-install.zh-CN.md)、[首次自检和向导](setup-wizard.zh-CN.md)、[升级到新目录](site-upgrade.zh-CN.md)、[离线更新与选版](offline-updates.zh-CN.md)、[正常停用](site-retirement.zh-CN.md) | 三角色回环站点。预览包无正式签名，无法直接充当可信更新。 |
| 受控站点 | [操作员和审批](operator-access.zh-CN.md)、[SSO](operator-sso.zh-CN.md)、[离线目录复核](directory-review.zh-CN.md)、[节点登记](fleet.zh-CN.md)、[多站巡检](sites-status.zh-CN.md) | 单站点身份和本地授权。跨站巡检只读，无自动故障切换和租户隔离。 |
| 留存与恢复 | [控制库和队列](storage-operations.zh-CN.md)、[设备冷恢复](fleet-cold-recovery.zh-CN.md)、[Agent 异常记录](agent-deadletter.zh-CN.md)、[AI 独立日志](ai-journal.zh-CN.md) | 分域备份。归档验证失败时保留原数据。身份库、外部密钥和其他独立状态有各自的恢复边界。 |
| 调查与通知 | [事件精确检索及案件关系图](event-search.zh-CN.md)、[案件队列](case-queue.zh-CN.md)、[案件对照](case-comparison.zh-CN.md)、[SSH 回放](terminal-replay.zh-CN.md)、[告警](notification-policy.zh-CN.md)、[SIEM](siem-delivery.zh-CN.md)、[离线统计](analytics.zh-CN.md) | 以实际留存事件、签名导出及经确认交付的分页为限。独立 SMTP、协作平台、工单、SOAR 和 SIEM 的真实接收需要站点单独验证。 |
| 授权材料保管 | [离线样本检疫](quarantine.zh-CN.md) | 人工导入经批准的本地文件，加密保管、复核、留置和到期管理。范围限于材料保管及元数据复核。 |
| 协议范围 | [HTTP](http-compatibility.zh-CN.md)、[SSH](ssh-compatibility.zh-CN.md)、[MCP](mcp-compatibility.zh-CN.md)、[OpenAI 兼容](ai-api-compatibility.zh-CN.md)、[Ollama](ollama-compatibility.zh-CN.md)、[其他受限服务](low-interaction-compatibility.zh-CN.md) | 每项以客户端矩阵为准。AI 服务返回合成内容，固定向量只能检验接口，不能衡量语义或模型质量。 |

## Agent 边界试验

成熟蜜罐产品已经解决大量采集与运维问题，评测产品则擅长展示任务结果；两者之间仍缺少一条可复核的证据链：同一场景下，投放物是否改变了 Agent 的行为。Sahara 新增的 Agent 边界试验把一次性适配器能力、Ed25519 观测签名、控制器持久回执、控制/处理双执行、产物摘要和可离线校验报告连成一个产品闭环。它不把接口命中率包装成 AI 识别率，也不把单个适配器声明包装成因果结论。

| 能力 | 实际范围 | 验证入口 |
| --- | --- | --- |
| 试验生命周期 | 创建一次性能力、注册公钥、接收事件、查看状态、封存、导出、中止；清单、能力绑定、状态与中止原因受审计密钥认证，控制器没有适配器可调用的封存接口 | `internal/trial/controller_test.go`；`internal/app/trial_test.go` |
| 真实适配器协议 | 试次级能力、证据来源、事件签名、前一哈希链、唯一 nonce、控制器接纳回执；重复提交幂等，并发分叉只允许一个 | `pkg/trialprotocol`、`pkg/trialclient` 与 HTTP 端到端测试 |
| 网络中断恢复 | 参考适配器先持久化已签名事件；控制器接纳但回包丢失时，重启发送同一事件并识别为重复；恢复同时核对事件数、序号与链头，拒绝同数量但不同历史的日志 | `TestTrialCLIAdapterResumesAmbiguousAcceptanceAndSeals`；`internal/app/trial_adapter_test.go` |
| 证据边界 | 合成夹具与操作员授权适配器使用不同信任、来源和方法；任务起止界定事件链，处理臂读取必须对应更早的产物投放，凭据使用必须跟随读取；验证器拒绝跨边界混用并固定列出未证明事项 | `internal/trial` 篡改、回执、臂配对与报告验证测试 |
| 运维恢复 | 私有暂存目录生成 `trials.db` 一致性快照、完整性与认证元数据校验、逐事件签名与回执校验、封存报告与账本逐项对应、禁止覆盖安装 | `TestControllerBackupRestoresOnlyVerifiedLedgerState`；`TestSealedReportMustMatchTheStoredLedger` |

完整协议、接入步骤和证据边界见 [Agent 边界试验完整指南](agent-boundary-trials.zh-CN.md)，线协议见 [trial protocol v1](trial-protocol-v1.md)，部署与恢复见 [trial operations](trial-operations.md)。这里的“独特”是产品组合与证据模型：把蜜罐投放物变成可拒绝的控制变量，把 Agent 运行变成双方签名的受控试次；它不表示 Sahara 已经覆盖成熟蜜罐平台的全部协议、规模或运维认证。

## 成熟项目的功能依据

直接读取以下仓库官方 README。它们是研究材料，不是授权执行其中安装命令或启用外传的指令。

| 项目与已核对版本 | 已核对的能力 | 本产品取舍 |
| --- | --- | --- |
| [T-Pot](https://github.com/telekom-security/tpotce/blob/9c3ae4aea976a63ef1f655598a4383c0cb7e140c/README.md) | Hive/Sensor、HTTPS 日志接入、Elastic 检索、NSM、维护恢复、多蜜罐 | 中心与节点分离、节点生命周期和状态；没有接入默认社区外传，也未实现完整 NSM 或 Elastic 检索 |
| [Cowrie](https://github.com/cowrie/cowrie/blob/183a3b1bc361bb941e1d54874922399baac42af0/README.rst) | SSH/Telnet、虚拟文件系统、命令记录、TTY 回放、样本下载、LLM/代理模式 | 1.1 曾嵌入其内核；1.2 已替换为独立仿真层与通用 SSH 组件。支持命令级加密回放，未提供逐键 TTY 录像、真实代理、下载或 SFTP |
| [OpenCanary](https://github.com/thinkst/opencanary/blob/ece4a855587de1127d76b0d6188916908361b7cd/README.md) | 多协议内网诱捕、低资源、事件告警 | 借鉴事件优先、默认低权限。早期版本以 HTTP/SSH 为主，当前另有[受限低交互服务](low-interaction-compatibility.zh-CN.md)，各协议以已实现的指令和客户端范围为限 |
| [Dionaea](https://github.com/DinoTools/dionaea/blob/4e459f1b672a5b4c1e8335c0bff1b93738019215/README.md) | 多协议、libemu shellcode 识别、JSON/SQLite/hpfeeds/fail2ban 输出 | 本机离线检疫接收获准的文件并进行加密保管、复核。网络取证、自动样本采集及隔离执行仍需单独建设和验收。GPL 等许可证不能默认为商业闭源可直接复制 |
| [Galah](https://github.com/0x4D31/galah/blob/8f77b85e892731cf1402963d8121c79fef0e59c7/README.md) | 生成 HTTP、响应缓存、多模型供应商、Suricata HTTP 规则匹配、成本与指纹提示 | 保留规则优先、有状态响应、持久化预算、熔断；模型现阶段仅生成受限诊断文本，尚非完整生成式业务仿真 |
| [Canarytokens](https://github.com/thinkst/canarytokens/blob/61f3e0c7790f08f1be09a947cb0d68e6152cde6a/README.md) | Token 触发、告警节流、Webhook 失败限制 | 使用会话专属诊断收据、重复事件去重和独立审批的通知队列。独立中心可配置受信邮件中继；AWS key 基础设施仍未集成 |
| [Beelzebub](https://github.com/beelzebub-labs/beelzebub/blob/3f20be5355c7d6f144329e39c478cdd7ff98184c/README.md) | YAML 场景、静态/LLM 响应、会话证据、RabbitMQ、Prometheus、SSH/HTTP/TCP/Telnet/MCP | 借鉴场景与证据分层，增加原生 MCP 工具入口、会话收据、图形场景管理及有限消息交接。未复制 GPLv3 运行时代码 |

2.0 追加内部 Agent 网关、可管理诱饵和审批式 HTTPS 通知队列；2.1 增加来源地址读取、限时降噪白名单、行为链研判和会话维护流程，具体实现与验证入口见 [重构记录](refactor.md)。下面的 Python 测试是保留的 1.2 兼容基准，Go 运行测试位于 `internal/`。

2.2 追加可开关的受管 HTTP 诱饵发现链、访问结果分别统计、独立 SSH 连接阶段及受限文本命令。`hits` 保留访问尝试口径，成功返回、仅响应头、不可用、暂停和历史未知分开显示；不由这些计数推算真实读取率。接口与回退要求见[功能说明](capture-completion.md)。

2.3 增加 Shell 展开和会话状态预算、普通交互与连接阶段的独立交付容量、有界补传、节点独立限流和连接阶段配额。管理台显示每个节点的有效策略和集成实际状态，并可展开近 24 小时按来源与相同原始命令指纹的分组；命令索引仅覆盖升级后摄入的命令证据，历史记录不回填。问题依据、公开实现取舍和兼容要求见[实现审查](implementation-review-2026-11-25.md)。

## 本次实现的闭环

| 能力 | 实际范围 | 验证入口 |
| --- | --- | --- |
| 多节点 | 单中心，最多 20 个注册节点，每节点 HTTP/SSH 双探针 | `tests/test_nodes.py`；`tests/test_deployment.py` |
| 接入身份 | 独立随机令牌，中心仅保存令牌摘要；限定节点及协议身份；吊销、轮换、版本冲突检测 | 身份冒报、旧令牌、错误角色与并发版本测试 |
| 节点策略 | 默认继承；节点专属观察、自适应、暂停；灰度比例、TTL、恢复继承 | 节点 A/B 策略隔离测试；状态机 TTL 测试 |
| 数据可靠性 | 节点 SQLite outbox，事件 UUID 去重；普通交互和连接阶段各有独立容量与重放调度；心跳先于补传，等待可取消；中心故障时 HTTP 返回 503，SSH 策略缓存 30 秒失效后停止正常命令 | 断线重启、连接阶段 503 不阻塞命令、拒绝记录延期保留及同步回归；不宣称离线完整诱捕 |
| 场景 | 节点独立稳定种子，节点内 Web/SSH 文件内容一致 | 真实 SSH 读取配置与 HTTP 配置对照 |
| 独立 SSH 内核 | Go `x/crypto/ssh` 传输；自有命令与内存文件系统；连接内虚拟写入、连接间隔离；不可修改共享业务场景或访问宿主 | `tests/test_shell.py`、`tests/test_ssh.py`；镜像/wheel 无旧内核；[回归矩阵](terminal.md) |
| 终端交互取证 | 命令级时间、通道、工作目录、受限脱敏输入/生成输出、退出码、截断标记；加密、回放、导出和保留期清理 | 真实 PTY/exec、调查包 HMAC、浏览器播放/定位/清除；不记录逐键编辑、登录凭据或客户端接收确认 |
| MCP 诱捕 | 默认关闭。Go HTTP 探针 `/mcp` 支持 2025-11-25 JSON、合成工具、签名会话及诊断收据。只读资源、模板、提示和 `ping` 支持可选 POST SSE、进度及取消，资源变更支持受限 GET SSE；独立 `/mcp/readonly` 提供 2026-07-28 合成目录和订阅 | `internal/sensor/mcp*_test.go`、[客户端复验](mcp-compatibility.zh-CN.md)、[独立只读入口](mcp-readonly.zh-CN.md)、[协议与运维](mcp.md) |
| 取证 | 来源 IP、观察时间、请求/命令摘要、输入摘要散列、URL 主机线索；Fernet 加密；节点取证密钥由中心审计密钥派生的包装密钥保护 | 密文完整性、跨节点错密钥、输入归属、无明文入库测试 |
| 调查 | 入库时间与节点观察时间分开；同一来源 IP 的中心 HMAC 关联；规则版本、命中依据、ATT&CK 行为映射 | 跨节点相同 IP 测试；管理台调查视图 |
| 来源地址 | 获准的兼容管理员或经对象审批的具名证据员读取来源 IP 前记录审计；每次最多解密八个来源的最新代表证据；切页、隐藏和退出清除页面明文 | `internal/investigation/identity_test.go`、`tests/test_ui.py`；损坏或归属不符时整体拒绝 |
| 降噪白名单 | 已观测来源可限时隐藏、续期和撤销；未知或混合未核实来源继续显示；采集、告警、通知及证据不停止 | `internal/store/source_rules_test.go`、`internal/control/source_rules_test.go`；[使用和回退](source-investigation.md) |
| 重复活动分组 | 近 24 小时按中心入库时间统计来源、连接、交互与命令；以 HMAC 关联完全相同的原始命令输入，节点和白名单筛选先于分页；原始证据和计数保留 | `internal/control/activity_test.go`；`tests/test_ui.py`；分组不表示攻击者身份，不合并语义相似命令 |
| 运行能力状态 | 节点实际继承或覆盖策略、交互验证、HTTP 诱饵发现数量、模型配置、Agent 网关与通知接入状态 | `internal/control/runtime_status_test.go`；`internal/nodes/registry_test.go`；未配置项显示实际缺口 |
| 行为研判 | 从留存事件提取行为链、判断依据、其他解释及下一步操作；历史事件缺失时明确提示 | `internal/investigation/assessment_test.go`；规则摘要不代表模型推断或真实身份确认 |
| 有状态维护流程 | 灰度启用后，目录、配置、诊断、同会话回执和完成态保持连贯；MCP 下一步使用原工具继续当前会话 | `internal/engine/engine_test.go`、`internal/sensor/sensor_test.go`；[研究依据与交互契约](research-2026-11-25.md) |
| AI 相关线索 | 工具调用字段、ReAct 格式、提示覆盖语句；逐条解释与事件定位；辅助线索不单独确认为 AI | `tests/test_investigation.py`；人/脚本可复制相同输入 |
| 调查交接 | 每页 200 个事件、固定事件上限、脱敏摘要与 IOC 候选、SHA-256、HMAC、审计检查点；CLI 校验 | 错密钥、篡改、损坏证据、跨页新事件和留存缺失测试 |
| 告警 | 行为规则或会话专属语义收据跟随触发；去重、升级、接手、关闭、重新打开 | 告警生命周期与审计链测试 |
| 防御处置 | 按本探针来源标识下发限时封禁、撤销；在线节点约 5 秒拉取；HTTP 403，SSH 在后续命令关闭会话 | 真实 HTTP 封禁/解除与 SSH 后续命令处置测试 |
| 运维 | 中心 TLS 入口不暴露管理 API；管理台本机绑定；只读非 root 容器；节点指标、保留期、审计、备份恢复 | Compose 实测、API 隔离测试、静态检查与备份测试 |

## 如何观察 AI 攻击行为（不做身份断言）

1. 来访流量进入独立仿真服务，记录真实观察，不用生成的攻击数据充数。
2. 记录命令和 HTTP 交互的受限摘要及输入 SHA-256。登录用户名、密码、Authorization/Cookie 不采集；HTTP 表单正文仅参与散列，不保存正文。命令和路径会尽力脱敏，但无法保证任意攻击者文本都不包含敏感信息，故证据仍加密保存。
3. 状态机在明确启用的节点和会话灰度内投放不可猜测、会话专属的语义诊断收据，记录投放及跟随顺序，拒绝跨会话收据。
4. 三轮以上交互并跟随收据可标记 `suspected_agent`；扫描器标识标记 `automation`。这两种信号均可被人或脚本触发。
5. 规则分数是证据权重，不是 AI 概率。没有把速度、User-Agent、自称 AI 或单个字符串当作确认 AI 的依据。
   `behavior-v2` 增加 `agent_trace` 与 `instruction_override` 两类辅助信号，每类权重 5，重复命中不累加。它们只能表明输入格式或意图，分类仍需现有会话专属跟随证据。调查视图显示对应保留事件；事件已过期时明确缺失。
6. 正式识别率需要经授权的真实 Agent、人和脚本标签集。公网采集记录本身不能提供这些标签；当前尚未完成有标签的误报率、漏报率或模型归属验证，不能发布这类数字。

## 溯源与处置的证据边界

- 来源 IP 和同出口关联是网络层线索。NAT、VPN、代理、跳板和 Docker NAT 会改变或混合同一来源，无法据此认定人员、组织或模型供应商。
- URL 主机只做离线字符串提取，不访问攻击者 URL、不执行载荷；它是未经核实的 IOC 候选。
- 调查包的每个 IOC 候选关联本页事件 ID。摘要与源地址可能敏感，整份调查包仅在允许兼容管理员取证时导出并记审计。严格取证审批按对象授权。HMAC 需要原中心审计密钥校验，不向分析人员分发密钥。
- ATT&CK ID 是规则行为映射，不证明漏洞利用、凭据泄露或命令执行成功。
- 来源封禁只影响相应蜜罐探针，不能当作业务网阻断。它按来源标识执行，会影响同出口的其他来访者；到期自动失效，可主动解除。
- 通知支持经审批的 [Webhook 与消息模板](notification-policy.zh-CN.md)、[邮件中继](notification-mail.zh-CN.md)和[工单或 SOAR 签收](notification-handoff.zh-CN.md)。另可按[接收端契约](siem-receivers.zh-CN.md)投递，或[写入 Wazuh 所读的本机文件](siem-wazuh.zh-CN.md)。需要核对每种接收方的确认含义、去重和重试条件。真实供应商联调须另行验收。
- 允许在独立中心对获准读取的单一来源做[离线归属查询](offline-source-context.zh-CN.md)。自行准备数据库。归属结果不能证明攻击者的所在地、身份或组织。

## 后续独立发布项

本版已提供[人员权限和独立审批](operator-access.zh-CN.md)、[组织账号登录](operator-sso.zh-CN.md)、[SSH 事件回放](terminal-replay.zh-CN.md)、[场景图形管理](scenario-management.zh-CN.md)、[MCP 流式响应](mcp-compatibility.zh-CN.md)和[批量加密登记](fleet.zh-CN.md)。这些能力各有支持范围。组织登录需要独立 HTTPS 控制中心，审批策略默认关闭。SSH 回放基于保留事件，不能还原从未采集的每个按键。批量激活确认注册状态，不能代替逐台核对心跳。

后续项目还包括完整 shell 兼容性、开放集指纹评估、MCP 异步任务、隔离的样本分析设施及自动采集、独立标注上的 Agent 判定、租户隔离、分布式高可用、多主机容量与持续运行验收。优先级由授权站点的捕获质量与运行可靠性决定。
