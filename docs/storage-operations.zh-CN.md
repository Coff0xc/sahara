# 本地数据留存与容量核查

`sahara storage report` 向标准输出写入一份 `sahara-storage-v1` JSON。它只读检查指定目录，不清理、重试、迁移、解密证据或启动服务。报告不返回路径、节点或账号名称、网络来源、请求正文、令牌和密钥。容量、积压和时间信息仍属于运维数据，须限制访问。

## 选择范围

```sh
sahara storage report --site /srv/sahara/local
sahara storage report --state-dir /srv/sahara/agent
sahara storage report --state-dir /srv/sahara/control --config-dir /etc/sahara/control --backup-dir /mnt/backups/sahara --replica /mnt/replica/center.db
```

- `--site` 用于 `setup` 创建的站点，核对清单和控制中心、HTTP、SSH 三个角色的私有配置。`--state-dir` 用于一个独立的数据目录。分机、独立 Agent、AI 或实验节点各自执行一次。
- 独立目录从本地 `.env` 读取限额。分离配置时，显式指定该节点的 `--config-dir`。不继承当前进程环境，也不根据配置跳转到其他数据目录。配置缺失会出现 `deployment_limits_unknown`，相关容量和过期计数为 `null`。实际进程如另有参数或环境覆盖，以运行中的配置为准。
- 默认仅覆盖所选目录树。识别 `backup/`、`backups/`、`checkpoints/`、`archive/`、`archives/` 和常规控制库备份命名。另有独立介质时用 `--backup-dir` 加入一个不重叠的目录。恢复副本用 `--replica` 指定主文件，自动计入附属文件。已配置或检测到配对而未指定副本时会报告 `paired_replica_not_measured`。副本和备份只计大小，配对和内容验证另见[健康监控](health-operations.zh-CN.md)与[检查点及试恢复](checkpoints.zh-CN.md)。
- 路径须为本机私有目录，拒绝选中目录或树内的链接、硬链接文件、特殊文件和不安全权限。Unix 目录与文件应仅所有者可访问，Windows 遵循 Sahara 私有 ACL 检查。备份历史与报告输出应放在独立私有目录，避免计入运行库。

## 判读结果

先检查退出码、`complete`、`warnings` 和每项 `status`。退出成功表示在指定范围内采样完成。没有检测到某个库，只说明当前范围没有该文件。单库采样失败时仍会输出已测大小，返回非零退出码，`statistics` 为 `null`。路径、配置或历史样本验证失败时不输出报告。

- `runtime`、`backups_and_archives`、`replica`、`supporting_and_unclassified` 之和为 `total`。参看 `backup_scope` 和 `replica_scope`，范围外不可推测。每个域的 `logical_bytes` 包含主文件及 WAL、SHM、回滚日志，三种附属文件的字节数已计入总数。不要重复加总。
- `allocated_bytes` 是文件系统报告的已分配字节，Unix 按已分配块计算，Windows 取文件数据流的分配大小。不含目录元数据，压缩、快照、去重和共享块会影响实际可回收空间。`available_bytes` 是对应路径所在卷对当前用户的可用量，同一卷上的不同路径不可相加。嵌套挂载点应独立采样。
- `buckets` 记录当前条数、容量、剩余名额、已到期条数和最旧记录年龄（秒）。`object_bytes` 以对象逻辑字节计量。没有时限、未知限额或空队列无年龄均为 `null`。到期数是清理规则的候选数，不能作为已删除或预计回收空间的证明。`reusable_pages` 表示 SQLite 可复用空页，释放记录后数据库文件未必缩小。

## 接入巡检与预警

`storage check` 支持与 `storage report` 相同的采样参数。可以在任务调度器中周期运行。下列命令适用于已启用[中心备份试恢复回执](checkpoints.zh-CN.md)的站点。

```sh
sahara storage check --site /srv/sahara/local --backup-age 24h
sahara storage check --site /srv/sahara/local --baseline /srv/ops/yesterday.json \
  --backup-dir /mnt/backups/sahara --warn-percent 80 --critical-percent 95 \
  --queue-age 15m --min-free-mib 256 --warn-days 7 --format prometheus
```

用于第二条命令的历史文件必须来自相同 `--site` 和 `--backup-dir` 参数的 `storage report`。建议先在与站点分离的私有目录建立基线。若监控任务也输出 JSON，`sample` 是本次报告，`findings` 给出告警级别、固定原因代码、受影响区域和处置建议。保留并解析失败时的输出。

| 级别 | Prometheus 状态值 | 处理 |
| --- | --- | --- |
| `ok` | 0 | 所选范围内未触发规则。不会证明所有节点都已部署或所有备份均可恢复。 |
| `warning` | 1 | 关注配额、容量预测、积压时长、死信、到期归档或试恢复超时。 |
| `unknown` | 2 | 数据不完整、未找到应有的试恢复回执、拒收计数无法与基线对齐等，先恢复可观测性。 |
| `critical` | 3 | 空间触线、配额达到严重阈值，或本次与历史样本之间新增容量拒收。 |

总状态采用最高级别。只有 `ok` 返回成功，其他状态和无法生成样本的命令错误均返回非零。Prometheus 输出中的 `sahara_storage_check_status` 是状态指标，`sahara_storage_check_issue` 标识具体告警。可用空间、已分配容量、剩余名额分别由 `available_bytes`、`allocated_bytes`、`remaining` 后缀的同前缀指标给出。监控同时检查 `sahara_storage_check_timestamp_seconds` 的新鲜度。外部采集程序应在完整输出后再替换上次的指标文件，避免把失败时的空内容误报为恢复。

- 默认配额预警为 80%，严重为 95%。主目录保留线取 `--min-free-mib`（默认 256）与中心配置两者中的较高值，备份和副本目录按前者检查。不会改写实际接纳阈值。公共 API 活跃配额检查扣减已失效行，原始统计仍展示物理计数。
- 未确认记录和受保护通知的最旧记录达到 `--queue-age`（默认 15 分钟）告警。始终检查死信及节点、实验、账号、案件的单对象限额。此处不重放任何记录。
- `--backup-age` 默认关闭。设置后要求中心通过 `checkpoint --record-status` 写入的有效回执，并检查其年龄。它只证明此前完成过试恢复，不用于批准删除。
- 有可验证的历史样本时，按 `--warn-days`（默认 7 天）检查卷剩余空间及普通事件、Agent 事件、SSH 生命周期、独立 AI 日志的预计名额。改变容量上限、净增长非正或超过一年时不预测名额。队列的 `queue_refusal_increases` 仅比较相同计数起点的累计值，瞬时队列深度不参与预测。

## 让归档成为清理的前置条件

控制中心默认每分钟尝试一次在线留存维护，每次使用当时的固定截止时间，最多提交 32 个独立事务，每个删除批次最多包含 2,048 个已有主库逻辑行（含已知级联），另以同一数值限制本批调查对账新增修订。在线维护使用 30 秒调用预算。在 **setup 管理的单站点** 的 `control/.env` 或 **独立控制中心** 的状态目录 `.env` 中显式设置下列项并重启控制中心后，自动清理会停用。先规划存储余量、停机窗口和独立备份介质。该开关会延长过期数据的实际保存时间，需按组织留存要求安排以下维护操作。

```ini
TRAP_RETENTION_ARCHIVE_REQUIRED=true
```

在受保护的健康页面确认“中心自动清理已停用”，也可检查 `sahara_retention_archive_required` 为 1。普通事件、SSH 生命周期或 Agent 事件达到 80% 时页面提示容量压力。阈值触发后独立检查各节点和磁盘，容量接近上限时须在清理或扩容之前预留足够排队空间。

自动清理、整站归档清理和独立中心归档清理共用保护规则。等待审批或已批准且仍在有效期内的请求会保留被查阅的会话、来源身份对应的会话及其事件、SSH 连接及其生命周期或 Agent 事件。审批过期、驳回或撤销后，相关数据再次按保留期限判定。待投递、重试中和死信通知及其关联的通知事件受保护。未结束的撤回投递还会保留所引用的原投递。AI 证据另存，独立库的留存策略需分别设置。

归档预览、在线边界预览和每次实际清理事务会检查控制审计链，复算签名审批的有效保护，并与短期审批表核对。任何仍保护本控制库的签名申请或批准缺失、修订或范围不一致，均拒绝该次清理。历史表中其他保守保护行继续阻止相关删除，证据读取仍需通过独立的签名审批核验。企业保全和未结束的通知投递仍使用各自的保护规则。核验审计链所需时间计入维护预算。遇到保护不一致时保留数据和备份，依据独立签名历史核对短期投影后重新预览。

若最近活动时间已过期的会话仍包含保留期内的事件，自动维护和归档预览会拒绝这次清理。自动维护在首个删除语句之前核验该关系，事务不会产生清理审计或级联删除。可在 `sahara_control_retention_prune_errors_total` 中观察自动维护失败，保留原数据与快照并独立复核时间线及恢复记录后再次预览。

### 在线清理的分批边界预览

开发和合成库验收可以调用 `Store.PreviewRetentionBoundary(ctx, at, days, maxRows, archiveRequired)`。在同一个一致性读事务内，工具使用当前留存规则和冻结截止时间，核对原整次清理范围、各表的已有行标识摘要及一个后续候选批次。候选行数包含可确定的外键级联和删除触发器影响。保全中的会话及独立 SSH、Agent 证据受到原规则保护，调查历史按完整分组选择。JSON 仅返回计数及 SHA-256 摘要。

`scope_verified=true` 表示此读快照中候选批次的已有行集合位于原清理范围内，且满足 `maxRows` 上限。归档必需、未知关联或触发器、无法核实的计数及无法容纳的原子分组会阻止验收。实际在线维护每次使用新写事务重新检查结构、外键、保全和符合规则的候选；删除选中主键后，核对实际直接删除数以及已证明级联关键行消失，并在同一事务写入签名 `retention_pruned` 回执。回执包含规则、逻辑行数、各表删除数、边界和 schema 摘要、截止时间和调查更新数，无需保留待删除的主键明文。独立调查历史的原子组不可拆分；既有待审核变化可以先限额对账，删除引起的调查变化必须与本批一起提交。取消、超时或拒绝后重新扫描当前合法根，实际成功的早期事务及回执保留，未提交事务可以重试。

每个批次的行上限覆盖预先存在的逻辑删除键集合，候选集超过上限时缩小根选择，单个不可容纳的原子组将拒绝清理。SQL 索引扫描、计数更新、调查新修订及审计、副本和 WAL 写入具有独立的成本。遇到批次预算、I/O 耗时或原子组拒绝，后续维护可能仍有到期积压，实际清理滞后须依据独立测量和已确认回执。离线归档先行维护保留原整组事务与验档要求。

### 整站归档

停止三个角色。首次使用先按[整站快照](site-snapshots.zh-CN.md)生成独立密钥，长期保存在与归档分开的私有目录。以下路径仅为示例，归档必须选用新文件名。

```sh
sahara site-snapshot keygen --key /srv/keys/retention.key
sahara storage retain --site /srv/sahara/local --key /srv/keys/retention.key \
  --archive /mnt/backups/sahara/pre-retention-001.tar.age
sahara storage retain --site /srv/sahara/local --key /srv/keys/retention.key \
  --archive /mnt/backups/sahara/pre-retention-001.tar.age --apply
```

1. 不加 `--apply` 仅预演。验证私有文件、停机独占锁、端口、版本、配置、账户、证据和队列，输出按表选中的 `planned` 数量。不会创建归档或修改源库。预演不会测试归档介质是否可写。
2. 显式执行时重新按当次 `selected_at` 固定截止时间。生成全站加密归档，重新解包已发布文件，复核站点清单、各文件散列、审计链和证据，重新检查源站点。归档使用与整站快照相同的密钥和身份保护要求，试恢复需要安全的私有临时空间。
3. 仅对中心库启动一次 SQLite 写事务，核对主文件、日志状态和选中行数。删除超过配置时限的普通、Agent 和 SSH 事件、旧会话、无剩余阶段的 SSH 连接、过期审批、旧预算、过期终态通知及失去关联的旧通知事件。终态仅含 delivered、canceled、retracted。受保护通知和死信、节点待发队列、账户及其操作历史保持原状。常规外键级联仍会同步清理关联的索引、派生行等，`event_evidence` 单独统计。
4. 对照实际 `removed` 与计划，写入带归档散列和删除计数的审计记录，复核外键及归档散列后才提交。归档验证失败、来源变化或行数不符时禁止提交。保留已发布的归档，使用新归档名重试。若在提交后出现异常，应先核对审计记录并执行 `doctor` 及 `storage report`，禁止假定操作已回滚。
5. 执行成功后单独验证保留的归档，确认权限和异地副本。确需恢复时按整站恢复流程处理身份回退、撤销记录与旧站点隔离，使用新的目标目录。恢复到较早时间会缺少后续写入，不能直接覆盖运行站点。

`--site` 继承整站快照的范围，只接受当前数据库版本的停机站点。独立中心请按下一节操作。两种方式都拒绝已配对的恢复副本。

### 独立控制中心

`--state-dir` 面向单独部署的中心，只归档和清理 `control.db`。它不会复制控制中心的 `.env`、TLS 文件、外部身份配置、其他数据库或节点文件。请单独保护这些恢复所需的材料。不要用 `--state-dir` 指向 `setup` 站点的 `control` 子目录或已登记的设备目录。

1. 停止控制中心及所有使用该数据库的进程，包括检查点任务。维护期间停用自动拉起。当前版本使用状态目录 `.env` 作为服务与维护的互斥依据。历史的纯环境变量部署仍能启动。归档清理必须使用该状态目录中不超过 64 KiB 的私有 `.env`，包含完整的原控制中心配置、原审计密钥、实际保留天数和归档开关。命令只读取该配置，不继承进程环境中的覆盖值。核对运行时配置与文件一致。
2. 只接受当前结构版本、未配对、可通过审计链或节点密钥验证的控制库，大小上限为 8 GiB。配置了恢复副本、库内已有配对、存在 `-wal`、`-shm` 或 `-journal` 文件时均拒绝，空日志也会阻止操作。先让原版本完整正常关停，禁止手工删除日志。操作系统文件锁无法代替对旧版本或其他数据库客户端的停机管理。
3. 状态、归档和密钥均使用私有本地路径。归档和密钥放在状态目录外，分别保管。确认临时目录所在卷有约三份数据库及至少 64 MiB 余量，归档卷能容纳完整加密副本及余量，控制库所在卷能容纳一份数据库及 `TRAP_MINIMUM_DISK_MB` 指定的余量，至少预留 64 MiB。共用卷时要考虑同时占用。空间预检不会预留磁盘块。工作期间有短暂存在的私有明文临时副本，使用受保护的本地卷，异常中断后按组织流程检查残留。

```sh
# 首次使用时选用新的密钥路径。后续应保留原密钥。
sahara site-snapshot keygen --key /srv/keys/control-retention.key
sahara storage retain --state-dir /srv/sahara/center --key /srv/keys/control-retention.key \
  --archive /mnt/backups/sahara/control-001.tar.age
# 核对 scope、retention_days、selected_at 和 planned 后明确执行
sahara storage retain --state-dir /srv/sahara/center --key /srv/keys/control-retention.key \
  --archive /mnt/backups/sahara/control-001.tar.age --apply
```

预演只读，不生成归档。执行时重新计算截止时间和计划。程序把停机时的数据库原始字节与带审计密钥认证的检查点名称写入加密归档。先核对临时密文，再解密已发布的文件到独立私有目录，用检查点恢复流程重建数据库，核验结构版本、完整性、外键、审计链、节点密钥及证据覆盖。只有恢复结果与原库一致、原库及配置未变化时，才允许进入写事务。

写事务重新核对原库散列、配对状态与选中行数。逐表比对删除量，把 `retention_pruned` 和归档 SHA-256 写入同一事务，提交前复核外键、归档及凭据。提交后复验审计与覆盖计数。成功结果含 `scope=standalone_control`、`archive_verified=true`、`archive_sha256`、`planned`、`removed` 和清理前试恢复的 `recovery` 汇总。请将摘要与执行回执独立保管。权限、备份损坏、来源变化、计划不符或空间预检失败时不会批准删除。若提交后检查或输出失败，保留归档，核对审计记录后再做决定，不要盲目重试。

### 独立复验与恢复

在隔离主机准备一个私有目录 `PROFILE`。其私有 `.env` 只需提供原始 `TRAP_AUDIT_KEY`，不需要原数据库。`KEY` 指向归档密钥，`ARCHIVE` 指向归档，`SHA` 从独立保管的回执取得。以下示例使用 POSIX shell。

```sh
sahara storage retain --state-dir "$PROFILE" --key "$KEY" --archive "$ARCHIVE" \
  --verify --archive-sha256 "$SHA"
# 仅在需要提取时指定尚不存在的检查点目录
sahara storage retain --state-dir "$PROFILE" --key "$KEY" --archive "$ARCHIVE" \
  --verify --archive-sha256 "$SHA" --checkpoint-dir "$EXPORT"
```

`--verify` 不运行清理。加上 `--checkpoint-dir` 会在新私有目录中导出**未加密的完整数据库检查点**，保持回执中 `checkpoint` 文件名不变。只在受保护的本地卷上使用，按制度管理明文副本。接下来将返回的名称赋给 `CHECKPOINT`，使用现有[检查点恢复流程](checkpoints.zh-CN.md)发布到另一个新目录，避免环境变量覆盖原始审计密钥。

```sh
sahara checkpoint --state-dir "$PROFILE" --verify "$EXPORT/$CHECKPOINT" --restore-to "$NEW_DIR"
```

恢复产生新的 SIEM 流标识。隔离原中心及其外发通道，核对待投递通知，避免重复处理。此处只恢复 `control.db`，不包括备份后写入、`operators.db`、`service-accounts/` 及其中的授权变更。检查点验证成功不能放行旧身份。需要整套恢复时，应提前准备[独立中心快照](control-snapshot.zh-CN.md)或[受管整站快照](site-snapshots.zh-CN.md)，并独立保管[最新授权基线](access-baseline.zh-CN.md)。缺失或不符时保持隔离。此命令不自动启动服务，也不支持整站归档与独立中心归档混用。

独立 Agent、AI 日志、实验、账号、预算及节点队列按各自策略管理。中心归档开关不改变这些独立库的过期、接纳或确认规则。归档及私钥不会自动轮换或清理。

| 数据域 | 限额与留存规则 | 运维动作 |
| --- | --- | --- |
| `control` | 普通事件与 Agent 事件分别受事件数限制，SSH 生命周期独立计总量及单节点上限。事件按创建时间、会话按末次活动时间计留存。终态通知按更新时间，未结束投递及死信受保护。审计、案件和账号另行保留。 | 同时查看事件剩余量、SSH 已达上限的节点数、受保护积压、死信、通知容量遗漏和最低磁盘空间。核对策略、归档验证及备份后再做独立维护。 |
| `http_outbox`、`ssh_outbox` | 普通与生命周期两个通道分别计深度、年龄、容量、延后数和重试次数。`capacity_refusals`、`live_response_unavailable` 是同一队列自 `tracked_since_unix` 以来的累计数。 | 先恢复上游接纳和确认。拒收计数不能分摊到各通道，禁止按年龄直接删除未确认记录。 |
| `agent_outbox`、`agent_state` | 待发与死信分别限额，死信年龄从隔离时间起算。执行上下文及虚拟对象按有效期检查，失去有效上下文的对象也会过期。 | 核对死信及上游结果，检查对象数和逻辑字节上限。 |
| `ai_journal`、`publicai_budget` | AI 证据日志有持久条数上限。公共 API 日预算按 UTC 换日，密钥和来源合计占用名额，调用量只取密钥维度。模型与推理各有 60 秒窗口。 | 日志满前可[停机加密归档并扩容](ai-journal.zh-CN.md)。预算过期行可能仍在库中，实际清理由服务处理。 |
| `trials` | 每场实验限制事件数。仅检查尚未结束实验的到期时间。 | 保留实验记录和签名报告，超期不等于允许丢弃。 |
| `operators`、`service_accounts` | 操作员及变更历史独立持久化，仅统计总量及达限数。服务账号验证本地签名，分别计有效、过期、已撤销和未生效数。 | 单独保护注册库和撤销标记。账号过期后仍需留存必要审计记录。 |

## 运行中采样与失败处置

干净库按不可变只读方式打开。遇到非空 WAL，程序只在系统临时目录创建私有副本，复制主文件和 WAL，临时重建读索引，结束后清理。临时卷应位于采样范围外并启用相应数据保护。默认每库最多复制 128 MiB，另保留至少 64 MiB 临时空间。`--max-snapshot-mib 0` 禁用复制，最大可显式指定 8192。进程异常退出可能留下私有临时目录，应按敏感数据处理。

- `snapshot_limit`、`snapshot_space_low`、`snapshot_unavailable` 表示已跳过查询。可选择停机并正常关闭数据库后复查。不要删除 WAL、SHM 或回滚日志。
- `unclean_sidecars`、`source_changed`、`unsupported_schema`、`unreadable_database` 提示检查正常关闭、并发写入、版本及可读性。单库聚合查询限制为 15 秒。繁忙站点建议低峰期复测。
- 运行中采样通过文件身份、长度、修改时间及附属文件集合识别变化，无法保证跨库原子一致，也不能排除同尺寸并发更新。不能替代完整性核验或恢复演练。

## 用两次实测估算趋势

拥有私有审计密钥的完整样本会带 `sample_mac`。将第一份原始 UTF-8 JSON 保存在采样范围外的私有目录。下面以已存在的私有目录和新建文件为例。

```sh
umask 077
sahara storage report --site /srv/sahara/local > /srv/ops/sahara-samples/day1.json
# 至少一小时后，在相同站点、相同目录范围再次执行
sahara storage report --site /srv/sahara/local --baseline /srv/ops/sahara-samples/day1.json
```

历史样本最多 256 KiB，间隔须在 1 小时至 90 天之间。认证覆盖报告、所选目录路径、系统文件标识和显式副本。更换站点、移动目录、轮换密钥、改变备份范围或替换副本后应重新采样。无审计密钥的节点只提供当前统计。

`trend.domain_allocated_delta_bytes` 是各域已分配空间的净变化。`trend.volumes` 基于整卷可用空间下降速率，估算到达当前控制中心保留线的天数。独立备份和副本路径按零保留线计算。其他应用、文件系统配额和外部清理同样会影响结果。已经触线显示 0，未净消耗或预测超过一年时不输出天数。两次采样只能用于短期线性参考，建议以覆盖业务高峰及清理周期的多组样本复核。

### 事件接纳与去重边界

普通事件的去重记录与留存事件同生命周期。事件仍在中心时，同一有效事件的重复交付只返回已保存的结果，不重复计数；不一致的绑定或指纹拒绝。清理事件时其关联去重记录也清理，因此保障期限由实际中心留存、证据保留审批及恢复点决定，不提供永久性去重日志。Fernet 历史证据和离线队列保持可解密、可补传，不能用全局密文过期检查替代接纳策略。长期离线、恢复较早检查点或切换中心前，先核对积压与确认回执；如确需限制过期密文的新接纳，可在核对积压后启用 `TRAP_EVIDENCE_ADMISSION_DAYS`（默认 0，最大为留存天数）。它在普通事件与 SSH lifecycle 已有回执检查之后、生效写入之前核对加密证据的观察时间，超出窗口返回 409 `evidence_outside_admission_window`。允许最多 5 分钟时钟超前，已留存的相同重试仍按原机制确认。它不使历史密文过期，也不会删除未确认队列；长期离线节点可能需要受控处理拒收记录。无密封证据的旧观测保持原兼容路径。
