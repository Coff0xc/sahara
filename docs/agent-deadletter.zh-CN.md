# Agent 隔离队列的复核和处置

本流程适用于已注册、使用独立私有状态目录的 `serve agent`。本机命令只操作一条明确选定的隔离记录。**先归档，再验证，再决定是否结束保留或请求一次回队**。控制台只显示聚合健康，不能下载原件或远程处置。

## 先判断队列状态

- 管理员可查看“内部代理 / Agent 隔离队列”。管理员或审计员可查看“运营报告 / Agent 隔离队列”。这里是当前快照，离线运营报表不导出这些数据。
- 在网关本机访问已有的 `GET /_sensor/healthz`。原有 `pending`、`dead_lettered` 继续有效。`agent_dead` 增加原因和隔离时长分布。只要有待投递或隔离条目，网关健康仍显示降级。
- 新网关首先发送原格式心跳。中心明确回应 `agent_dead_version=1` 后，已注册 Agent 的后续心跳才包含聚合字段。旧中心拒绝扩展字段时，网关用原格式再试一次。中心只在内存保留最新汇总，超过 90 秒、撤销、身份版本变化、旧版覆盖或中心重启后不展示旧计数。缺失和过期都不能当作零。
- 中心指标前缀为 `sahara_agent_deadletter_`。先看 `report_fresh` 和 `timestamp_seconds`，再看 `depth`、`limit`、`by_reason` 和 `by_age`。它们是当前值，标签只使用已注册节点和固定类别。

| 汇总 | 字段及含义 |
| --- | --- |
| 库存 | `total` 是隔离表行数，`limit` 是隔离上限，来自 `TRAP_SPOOL_LIMIT`。下调配置后库存可能暂时超过新上限 |
| 原因 | `invalid` 表示本地损坏或身份绑定异常，`control_400`、`control_409`、`control_422` 表示明确拒绝，`other` 包括无法确认的人工投递及未知原因 |
| 年龄 | 从本机隔离失败时间计算。`under_hour` 小于 1 小时，`under_day` 为 1 小时至不足 24 小时，`older` 至少 24 小时，`unknown_age` 表示无效或未来时间 |

原因与年龄是两种分别合计到 `total` 的分类。心跳必须恰好包含这 11 个小写整数字段，不接收未知字段、重复字段、空值或不一致的总数。心跳不包含隔离记录编号、请求内容、主体、地址、自由文本和令牌。

## 本机权限和文件

1. 将当前版本的网关至少正常启动一次，以启用本地队列的投递状态、待隔离记录和处置审计表。中心数据库无需为本流程迁移。复核命令只打开已有的 `agent-outbox.db`，不会创建空队列或升级旧库。清单、审计使用只读连接。
2. 用服务账号操作私有目录。`--state-dir` 必须指向实际网关目录，含私有 `.env` 和已注册的 `TRAP_NODE_ID`、`TRAP_SENSOR_ID=<节点名>-agent`、令牌、证据密钥、隐私密钥、场景种子和相同的控制地址。CLI 仅读取该目录的配置。请勿依赖当前目录或进程环境中的覆盖值。不要混用新旧版本网关并发访问同一队列。
3. 为本机处置单独配置 `TRAP_APPROVER_TOKEN`。使用 32 至 512 字节的独立随机值，不含空白，禁止复用中心、管理员、节点、隐私、审计或证据密钥。将同一值放在状态目录外的私有 `*.token` 文件，交由授权复核者保管。不要通过命令行明文传入。只有 `resolve` 读取该文件。此机制复用本机令牌检查，能读取整个 Agent 配置的账号也能读取该值，无法单独保证双人分权。
4. 准备两个受限目录，分别保存归档和独立密钥。Unix 目录及文件建议为 0700 和 0600，Windows 仅授予服务账号及受信主体 ACL。使用普通本机文件，避免共享目录、链接或额外硬链接。密钥、归档和审批文件均置于网关状态目录外。例中使用预先准备的授权本机目录。

```sh
sahara site-snapshot keygen --key /srv/review-keys/agent.key
sahara agent-deadletter list --state-dir /srv/agent --limit 20
```

`site-snapshot keygen` 仅复用密钥格式。请为此用途独立生成和保管密钥。丢失密钥将导致对应归档无法验证。

## 清单与归档

`list` 返回 `summary`、`held_pending`、`items`，还有下一页时给出 `next`。使用 `--after` 传入上一页的 `next`，每页 1 至 50 条，默认 20。游标按节点、用途和位置校验，不能跨队列或审计列表使用。单页是一致性读事务，页间有新处置时应从第一页重新核对。

- `ref` 是绑定原件和本机身份的复核引用。每次只选一个，不能批量选择。原始事件 ID、原始原因文本和内容都不出现在清单中。
- `requires_center_review=true` 仅表示本机检查通过，仍需要中心实时预检。只有 `control_422` 的一小部分记录可能符合条件。
- `requires_offline_review=true` 表示单条原始字段合计超过 1 MiB 或时间列类型损坏。此类记录没有可处置引用。保留原库，按授权的离线恢复流程核查，其他记录仍可分页。
- `held_pending` 表示隔离库已满或存在同 ID 冲突时，仍保存在待发送库内的受阻条目。它们计入 `pending`，不再次投递，也不计入隔离表库存。腾出空间并解决旧冲突后，后续同步会按批次转入隔离。正常记录仍可继续投递。待发送库本身满时，网关继续对新增记录实施背压。

从清单选择 `REF` 后，使用一个全新的归档文件名。下面的变量仅表示从本机安全输出中手工核对的引用和摘要。

```sh
sahara agent-deadletter archive --state-dir /srv/agent --item "$REF" \
  --archive /srv/isolated/review-001.agent.age --key /srv/review-keys/agent.key

sahara agent-deadletter verify --archive /srv/isolated/review-001.agent.age \
  --key /srv/review-keys/agent.key
```

归档包含原编号、原消息字节、原拒绝原因字节、创建和失败时间，使用 age 加密。即使消息不是合法 JSON 或 UTF-8，也不修改原字节。写入使用私有独占文件并回读核对。成功栏位为 `status`、`ref` 和 `archive_sha256`，摘要是密文文件的 SHA-256。归档不移除原记录。已有目标不会覆盖。

`verify` 无需连接控制端或读取站点数据库，可以在另一个受控环境独立验证解密、认证和封装结构。它不会输出明文，也不代表原消息符合投递要求。归档来自何处、是否仍与本机库存一致，由处置时的本机签名回执和逐字节比对核实。

## 明确选择处置

**结束本机保留**适用于已经完成授权审查并满足本单位留存要求的记录。先确认能从独立保存的加密归档完成验证，再填写 `REF` 和 `SHA256`。

```sh
sahara agent-deadletter resolve --state-dir /srv/agent --item "$REF" \
  --archive /srv/isolated/review-001.agent.age --key /srv/review-keys/agent.key \
  --confirm-sha256 "$SHA256" --decision retire --approval-file /srv/review-keys/approval.token
```

`retire` 移除明确选定的隔离行并登记审计，保留密文归档，不向中心发送原记录。再次提交相同事件 ID 会被拦截。同 ID 的另一条冲突数据继续隔离，需单独复核。删除 SQLite 行不能保证介质上的历史副本被安全擦除。

**请求一次回队**仅限首次明确收到 422、原始内容合法且唯一问题是短时时钟偏差的记录。在中心校时后 10 分钟内复核。中心需要在当前进程中见过该节点和凭据版本的原始拒绝，当时观察时间领先中心超过 2 分钟且不超过 10 分钟，且当前已到达观察时间。还需满足本机失败时间和观察时间窗口。中心只暂存至多 4096 个短期候选，重启、过期或候选缺失时保留归档，不会自动重发。

```sh
sahara agent-deadletter resolve --state-dir /srv/agent --item "$REF" \
  --archive /srv/isolated/review-001.agent.age --key /srv/review-keys/agent.key \
  --confirm-sha256 "$SHA256" --decision requeue --approval-file /srv/review-keys/approval.token
```

1. 本机检查审批文件、密文摘要、归档回执、当前行是否仍匹配，以及初次投递前写入的身份与原件校验值。400、409、损坏、旧记录、间接隔离、曾有不确定投递、身份变化或已人工回队过的记录均不得回队。
2. 回队前和网关实际发送前各调用一次已注册节点的 `POST /internal/v1/agent-actions/preflight`。请求体只含传感器 ID、事件 ID 和观察时间。使用配置的 HTTPS 控制端，或已明确允许的数字回环 HTTP。禁止代理和跳转。中心检查节点、凭据版本、时钟拒绝记录、策略、接收能力和 ID 冲突。只接受明确匹配的 200 肯定响应。
3. 回队事务重新核对来源、签名回执、可用容量和确认时效。完整保留原事件 ID、创建时间及载荷字节，移出隔离与处置审计在同一 SQLite 事务中完成。`requeued` 仅代表本机回队成功。
4. 网关把本次人工投递开始状态先写入磁盘。实际发送须取得 202 及相同事件 ID 才登记 `accepted`。明确拒绝登记 `rejected`，超时、重新预检未通过、回执不匹配、进程中断等登记 `unconfirmed`，重新隔离且不再自动发送。普通队列原有的暂时性故障重试保持不变。

## 操作审计和中断恢复

```sh
sahara agent-deadletter audit --state-dir /srv/agent --limit 20
```

审计分页与清单参数相同。只返回操作时间、固定操作类别、复核引用与密文摘要。通过本机密钥逐条校验。它记录成功归档、处置和人工投递回执，不记录每次只读查看或错误口令尝试。签名不能证明整个数据库未被回滚或删除，应按本单位制度独立保存归档及核对记录。

- 归档写入中断或回读验证失败时原件保留。若只有文件而没有有效的 `archive` 回执，改用新文件名重新归档。不要覆盖旧文件。
- 处置时中断、磁盘不足、容量已满、原件变化或确认失败时，先查看清单和审计再决定下一步。同一行只允许一个事务完成处置。已提交但终端未收到输出时，以审计记录为准。
- 遇到 `unconfirmed` 时应保留新隔离件和原归档，按授权流程核对中心是否接纳。不要更改 ID、时间或数据库来强制重发。身份和隐私密钥轮换前应完成已有归档的收尾并保留旧审计校验能力。
- 本地原有 SQLite 队列仍依赖目录权限和设备存储保护。加密范围为导出的单条归档。私有目录也应纳入磁盘加密、容量和备份管理。

## 本机回归

```sh
go test -count=1 ./internal/delivery ./internal/agentgateway ./internal/storage
go test -count=1 ./internal/app ./internal/control -run '^TestAgent(Dead|Quarantine)'
```

测试覆盖私有临时队列、真实 CLI 与 age 文件、合成回环 HTTP 接收端、中心处理器的时钟与权限检查、心跳协商和撤回、隔离满载、混合损坏、身份轮换、重复与并发处置、事务中断、重启及不确定回执。没有使用真实节点、真实请求内容或外部接收端，未进行跨机长时负载验收。
