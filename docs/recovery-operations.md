# 恢复与回退手册 / Recovery and rollback runbook

适用于 Sahara 单控制中心、一个或多个边缘节点和可选独立服务。执行迁移、还原和验收时使用独立目录和隔离网络。记录 UTC 时间、构建、schema、拓扑、备份检查点、队列变化及缺失数。公开报告仅保留脱敏汇总。

This runbook covers one Sahara control hub, one or more collectors, and optional independent services. Use fresh state directories in an isolated network for recovery and acceptance. Record UTC times, builds, schemas, enabled roles, checkpoint metadata, queue changes and missing records. Publish sanitized totals only.

## 1. 拓扑与密钥配对 / Inventory and key pairing

| 角色 / Role | 同批保留 / Preserve together | 隔离校验 / Isolated verification |
|---|---|---|
| 控制中心 / Control hub | `control.db`、`hub.env` 中原审计及隐私密钥、与备份配套的镜像及 TLS 配置 | `sahara backup`、`sahara restore`、`sahara control-recovery-verify`。检查审计、普通事件、SSH 生命周期、Agent 证据和任务交接。 |
| 每个 HTTP/SSH 节点 / Each HTTP and SSH node | `outbox.db`、`terminal-outbox.db`、该节点的 `node.env`、中心 CA、原 SSH host key | 对应节点分别执行 `outbox-verify`。传入恢复后的控制数据库和该节点身份，以验证当前或历史密钥。核对 SSH 指纹和节点凭据所属关系。 |
| Public AI 采集器 / Public AI collector | 独立卷的 `outbox.db`、该节点配置和场景文件 | 走同一 outbox 验证和重放流程，按卷单列，保留独立待发数。 |
| 独立 AI 日志 / AI journal | `ai-events.db` 和原 `TRAP_AIDECOY_EVIDENCE_KEY` | 用 `ai-backup` 复制，再用 `ai-verify` 重验全部留存事件。 |
| 可选 Agent gateway | `agent-outbox.db`（包括死信）、`agent-state.db`、节点配置与原隐私密钥 | 在隔离环境启动相同版本。验证本地工作区可读、待发和死信数量相符、单条合成事件可确认。队列格式独立于 HTTP/SSH 的 `outbox-verify`。 |
| 独立试验账本 / Trial controller | `trials.db`、该控制器原审计密钥、独立留存的签名报告与适配器配置 | 用 `trial backup` 和 `trial restore`。重验已封存报告和顺序，必要时让已授权的适配器重新配对。 |
| 管理入口 / Management ingress | 域名、CA／证书配对、管理员与审批人配置、Caddy TLS 状态（若该拓扑启用） | 验证隔离域名证书、管理登录及授权恢复。 |

[四／五服务单机自动备份](backup-recovery-v2.4.md)只接受其支持的 Compose 拓扑。中心与节点分布在不同主机时，要按主机和节点分别取得一致备份，再汇总清单。用 SQLite 一致快照保留 WAL 中已提交的数据。不要直接复制正在写入的 SQLite 主文件。独立 Agent 和试验卷要单列。密钥与备份分权保管，恢复前核对清单或独立保存的摘要。

The existing Compose backup covers its four- or five-service topology. For distributed deployments, inventory and snapshot each node and its own keys independently. Archive Agent gateway and trial stores separately when enabled. Use SQLite's online backup mechanism or quiesce local writers before copying. Preserve an independent manifest checkpoint and store recoverable key material offline.

## 2. 断线与补传 / Outage and replay

1. 确认两节点的时钟和独立凭据。分别记录队列深度、最老待发时间和最后一次成功心跳。中心单点失效时，节点只能在持久队列配额内缓冲，依赖中心的实时回应、票据签发和活跃连接会中断。
2. HTTP 在节点回环 `/_sensor/healthz` 查询 `queue`。SSH 在本机 `terminal-health.json` 查询同形字段。记录 `queue.recovery.tracked_since`、`capacity_refusals`、`live_response_unavailable` 和 `last_live_response_unavailable`。时间字段为 UTC Unix 秒。活动请求没有拿到中心回应时，节点累计一次。它不证明客户端是否收到降级回应。计数尽力持久化，写入失败时查询节点日志中的 `collector_recovery_counter_unavailable`。
3. 恢复中心后观察每个节点重新握手、积压下降和最后确认状态。中心按原事件 ID 做幂等接纳。逐节点核对事件 ID 或脱敏计数。队列满拒绝的新观测、过去已返回的降级回应、失效的实时连接均需要单独记账。
4. 将仍有积压、重复返回 401/403、校验不通过或卡在死信状态的节点留在隔离环境。先核对对应节点的凭据代次、密钥、CA 和时钟。现场保留原队列。禁止通过删除队列来消除告警。

On an outage, use each node's loopback status and record the durable recovery counters. After reconnect, reconcile accepted IDs and queue depth by node. A queued observation can be recovered later. Live replies, open connections, and events refused at capacity require separate accounting. The center remains a single writer and has no automatic failover.

## 3. 还原、验收、切换 / Restore, verify, resume

以下命令在隔离环境执行。仅使用提前提供的私有环境文件加载原密钥。不要把密钥放进命令参数、报告或 shell 历史。

```sh
sahara restore --state-dir "$RESTORE_DIR" "$CONTROL_BACKUP"
sahara control-recovery-verify --database "$RESTORE_DIR/control.db"
sahara outbox-verify --database "$NODE_OUTBOX_COPY" --control-database "$RESTORE_DIR/control.db"
sahara ai-verify --database "$AI_DB_COPY"
sahara trial restore --input "$TRIAL_BACKUP" --state-dir "$TRIAL_RESTORE_DIR"
```

- 核对备份上记录的 schema 与二进制。离线校验器要求数据库已通过当前二进制的正常迁移。任何版本、审计、密钥、外键或证据绑定错误都阻断切换。结果中 `audit_key_exercised=false`、空密文或无交接记录表示对应检查缺少证据。已兑换但目的事件超出留存的交接另列，不能按完整链计。
- 检查最后能与外部核对的审计检查点。历史签名报告和证据使用原密钥及密钥代次。抽查可追溯的 HTTP → SSH → MCP 正常链和未完成链。独立 Agent gateway 若启用，先在隔离中心确认恢复的工作区、待发及死信，再将其接回。
- 回退时停止所有写入并封存节点队列。回到 schema 15 时遵循下文的终态导出步骤。其他版本缺少已验证的逆向转换，优先保留现库并向前修复。
- 上线前由值班负责人记录可接受的 RPO 和 RTO。正常断线恢复目标为已持久入队的记录无丢失。备份回退的 RPO 上界受最近可用备份、快照间隔、异地保留和已从队列确认删除的事件共同约束。用独立传感器或入口清单量化检查点后的缺口。需要零丢失切换时先停接并核对最终一致检查点。
- 将缺失的检查点、已确认事件与快照不一致、证据无法验证、旧版拒绝、中心无法接受原节点或无法确定丢失窗口列为人工介入条件。保留原数据和审计记录，使用新目录重试。

A failed schema, key, integrity or evidence-binding check blocks cutover. Keep both recovery and original state available for human review. Measure RTO until the restored system accepts traffic and its queues reconcile. Measure RPO from the verified checkpoint and account for acknowledged events absent after rollback. A short lab result does not establish a production service objective. For an independently captured event cohort, check the restored backup against the [offline receipt ledger](../eval/recovery/README.md).

## 4. 值班验收清单 / Cutover checklist

- [ ] 已记录原版和恢复版构建、schema、UTC 检查点、启用角色及备份清单。
- [ ] 两节点保持独立鉴权。待发、拒绝和实时降级均有据可查，重放没有重复入库。
- [ ] 恢复后的审计、证据密钥、任务交接及所有已启用的独立存储均通过隔离校验。留存缺口已登记。
- [ ] 旧版通过配套检查点恢复。已测量可重新接流的用时和已确认数据的缺口，并由值班负责人批准。
- [ ] 原库、节点队列和配对密钥可用。已记录回退触发条件、负责人与交接记录。

可复验命令、范围与审计结果见 [演练记录](../eval/recovery/RESULTS.md)。

## 5. 主卷丢失与副本恢复

`compose.yaml`、`deploy/compose.hub.yaml` 和 `deploy/compose.standalone.yaml` 挂载独立的 `control-recovery` 卷。裸进程须显式设置 `TRAP_RECOVERY_REPLICA`。未配置的未配对中心只有普通快照保护。同一宿主机上的两个 Docker 命名卷仍可能共用同一物理磁盘。要求主卷损坏后无确认损失的站点，需将副本放在独立、支持本机 SQLite WAL 和可靠同步写入的块存储，单独监控空间并验证断盘恢复。不要使用不支持 WAL 锁的网络文件系统。整机、双卷同时损坏、误删除和恶意篡改需另行备份与演练。

1. 停止所有旧写进程，包括网关，确认没有未完成的投递。保存控制库、配置和密钥，核对审计。准备仅服务用户能访问的目录，容器 UID 为 10001。首次使用不存在的绝对文件路径。不要复用旧副本或手工创建空文件。
2. 控制中心与所有共库写进程配置相同路径。首次配对建立全量副本。以后启动会核对提交标识、审计和表内容，按库大小安排启动窗口。每次成功确认前在两个 SQLite WAL 提交最终行状态，覆盖原请求指纹、回复、证据、策略、交接、告警、通知和审计。外部 webhook 仍需按投递 ID 去重。该机制不覆盖独立的 AI 日志、Agent 工作区或试验账本。
3. 监控 `sahara_control_replica_configured`、`sahara_control_replica_ready`、`/readyz` 和存储失败。副本丢失时暂停接入，保留节点队列。控制端返回 503、`replica_unavailable` 和 `Retry-After: 5`，并累积 `sahara_control_replica_refusals_total`。SQLite 的多个 WAL 在掉电时可能在最后一次未确认提交上分叉。提交标识不匹配时保持停写，封存两侧及 WAL、SHM，按确认清单和审计头判定可恢复的一侧。禁止删除配对信息、覆盖副本或同时启动两套中心。
4. 主卷不可用时停止全部写进程，保留副本文件及同目录 WAL、SHM，对一致副本执行下列命令。新状态目录必须为空且父目录可写。预留重建库、中间副本和临时排序空间。使用与备份匹配的原始审计密钥与部署环境。

```sh
sahara restore --from-replica --state-dir "$RESTORE_DIR" "$RECOVERY_COPY"
sahara control-recovery-verify --database "$RESTORE_DIR/control.db"
```

5. 校验后用新的独立副本路径重新配对。原副本保留到核对结束。若仅副本故障且主库经核对完整，停写后在主库执行 `backup`，按第 3 节用该终态快照恢复到空目录，再配对。恢复会更换 SIEM 流 ID，重新建立游标并按事件 ID 去重。逐节点核对退避、积压、拒收和已确认事件清单。此处没有自动主备切换。

## 合并分支后升级至 schema 22

两条开发线曾复用 schema 19。凭据归属、签名案件和工作流索引需按实际表结构补齐。先停写，记录节点积压并用原版备份。旧版已配对的主库会拒绝直接升级。使用新版 `restore` 把经过验证的主库备份恢复到空目录，旧配对保护仅在私有还原副本上解除。仅有旧版同步副本时，先用配套旧版还原并校验，再生成主库备份。保留原始两卷和匹配的旧二进制。确认审计、证据、会话与确认清单一致，再为新主库指定全新副本目录，检查就绪状态，最后恢复节点补传。禁止让旧写入进程连接新库。

## 6. 计划回退到 schema 15

适用范围为源 schema 22 和已演练的 schema 15 旧版。升级前保留真实的旧库检查点。回退前关闭外部接入，停止任务调度与网关，等待通知完结，核对每个节点的积压、死信、确认 ID 和密钥。排空或隔离新版队列，尤其是旧版无法解析的 `disclosures`。停止中心进程后取得终态快照。在受限目录执行，原 `TRAP_AUDIT_KEY` 通过环境注入。

```sh
sahara backup --state-dir "$QUIESCED_STATE" "$FINAL_NATIVE"
sahara control-recovery-verify --database "$FINAL_NATIVE"
sahara rollback-export --baseline "$PRE_UPGRADE_V15" --snapshot "$FINAL_NATIVE" --output "$FINAL_V15"
"$OLD_SAHARA" restore --state-dir "$EMPTY_V15_DIR" "$FINAL_V15"
"$OLD_SAHARA" verify-audit --state-dir "$EMPTY_V15_DIR"
```

导出仅以旧快照提供表结构和历史校验点。工具验证审计前缀、旧请求指纹、列定义、共同表的双向内容、外键及完整性。有未终结通知、已丢失历史请求、案件或审查记录、交接撤销记录、不兼容结构、错误密钥或输出已存在时中止。旧版无法执行撤销或接续案件审查，请保留新版修复，禁止通过删除相关记录强行回退。新版专属关联、计量、SIEM 与配对信息仍保存在 `FINAL_NATIVE`，须按现场保留策略保护。旧版没有事件级追踪和同步副本能力。继续调查时使用隔离的原生归档。旧版恢复服务前复核内容、鉴权、访问限制与实测损失，限制使用旧版凭据调查结果。其他 schema 暂不提供此投影。
