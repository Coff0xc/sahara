# 恢复与回退手册 / Recovery and rollback runbook

适用于 Sahara 单控制中心、一个或多个边缘节点和可选独立服务。执行迁移、还原和验收时使用独立目录和隔离网络。记录 UTC 时间、构建、schema、拓扑、备份检查点、队列变化及缺失数。公开报告仅保留脱敏汇总。

This runbook covers one Sahara control hub, one or more collectors, and optional independent services. Use fresh state directories in an isolated network for recovery and acceptance. Record UTC times, builds, schemas, enabled roles, checkpoint metadata, queue changes and missing records. Publish sanitized totals only.

## 1. 拓扑与密钥配对 / Inventory and key pairing

本机站点可使用[控制库检查点与自动试恢复](checkpoints.zh-CN.md)。在 Windows 上，中心、采集队列及副本应使用本机专用私有目录。程序创建新目录时只授权当前运行身份、本机管理员组及 SYSTEM。已有目录或 SQLite 附属文件权限过宽会导致启动失败。请先停机并保留原数据和密钥，核对服务实际身份与目录继承权限，在新建私有目录完成独立恢复验证。程序不会替用户重置现有 Windows 目录的访问控制。独立副本所在父目录应提前准备，备份及还原目标需支持同卷硬链接。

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

### 3.1 从 Python 1.2 的独立中心迁移 / Python schema 2

适用于原版 Python 1.2、`user_version=2` 的独立控制库。**先在原版备份，再让当前版 `restore` 迁移副本。** 直接把新版 `serve control` 或共享网关指向旧库会被启动保护拒绝。不要改写 `user_version`。`control-upgrade` 和 `site-upgrade` 有各自的 22 版适用范围，不能用于这个库。

1. 确认旧程序、原密钥和节点配置都可恢复。独立保存审计尾部检查点、节点代次、事件和证据数。冻结接入、节点补传和全部写入，正常停止旧服务。保留原目录及 SQLite 旁文件，切勿只复制正在写入的主文件。迁移与回退均先在禁止对外通信的环境中演练。
2. 使用已核准的 Python 1.2 解释器环境和 Go 工具。下例中 `PY12` 指向装有原版 `sahara` 包的解释器，`GO_SAHARA` 指向新程序。`PY_STATE` 是原站点，其他目录均为不同的全新本机绝对路径，父目录已存在且受信任。工作目录不得混入其他站点的 `.env`。通过受控进程环境加载原版所需的四项秘密 `TRAP_ADMIN_TOKEN`、`TRAP_SENSOR_TOKEN`、`TRAP_PRIVACY_KEY`、`TRAP_AUDIT_KEY`。不要在命令行输入这些值，也不要运行 `init` 重新生成它们。

以下 POSIX shell 示例仅创建新目录和备份。每条命令都要检查退出状态，失败时保留现场，换新路径重试。Windows 同样可用原版 `python.exe -m sahara` 和新版 `sahara.exe`。在独立终端为对应进程设置 `TRAP_STATE_DIR`，使用本地私有 ACL 和支持硬链接的卷。见[私有目录说明](private-dir.zh-CN.md)。

```sh
umask 077
"$GO_SAHARA" private-dir create --dir "$ARCHIVE_DIR"
"$GO_SAHARA" private-dir create --dir "$WORK_DIR"
TRAP_STATE_DIR="$PY_STATE" "$PY12" -m sahara verify-audit
TRAP_STATE_DIR="$PY_STATE" "$PY12" -m sahara backup "$ARCHIVE_DIR/before-go.db"
TRAP_STATE_DIR="$PY_STATE" "$PY12" -m sahara backup "$WORK_DIR/migration.db"
```

将两份原生备份分别与停机检查点核对。不同备份的文件字节可能不同，应分别记录、独立保护并复核各自摘要。原生 SQLite 快照未做整库加密，须另行加密保管。保留回退件，迁移只用工作件。备份不含独立配置、TLS 私钥或边缘节点队列。

```sh
"$GO_SAHARA" private-dir create --dir "$GO_STATE"
"$GO_SAHARA" restore --state-dir "$GO_STATE" "$WORK_DIR/migration.db"
"$GO_SAHARA" control-recovery-verify --database "$GO_STATE/control.db"
"$GO_SAHARA" verify-audit --state-dir "$GO_STATE"
```

`restore` 在空目录暂存副本、执行迁移并核对审计链。原生备份上限 8 GiB。`control-recovery-verify` 直接读取进程环境中的原审计密钥，再检查外键、证据解密和事件绑定。即使审计有效，也可能存在损坏的证据。检查 `schema=23`，并逐项对照 `audit_entries`、`retained_events`、`encrypted_evidence` 与原始检查点。`audit_key_exercised=false` 或没有可验证证据时，应明确记录未验证项目，不能据此宣布密钥或证据可用。恢复会新建 SIEM 流，外部接收方须单独记录新起点，按原事件 ID 去重。

在隔离环境仅向新目录启动中心。核对已获授权节点的策略读取、原会话和签名报告。可用 `verify-report --state-dir "$GO_STATE" "$REPORT"` 验证旧版报告文件。待核准后再切换接入和节点队列，避免两个中心同时接受写入。

**回退演练** 使用原 Python 版本还原保留件。确认新中心已停、写入及补传已冻结，并另行封存新中心状态。不要用 Go 的普通 `restore` 制作旧版库。

```sh
"$GO_SAHARA" private-dir create --dir "$ROLLBACK_STATE"
TRAP_STATE_DIR="$ROLLBACK_STATE" "$PY12" -m sahara restore "$ARCHIVE_DIR/before-go.db"
TRAP_STATE_DIR="$ROLLBACK_STATE" "$PY12" -m sahara verify-audit
```

回退只恢复原检查点。之后的事件及凭据轮换不会自动合入，旧凭据可能重新有效。重新开放前须独立核对授权、吊销和轮换记录，并确认缺失事件及可接受的损失窗口。不可让 Python 直接打开新版库继续写入。

可在已安装开发依赖的隔离环境用 `python -m pytest tests/test_go_migration.py` 复核。[合成回归](../tests/test_go_migration.py)比对 Python 12 张表的原字段及行值，验证原件不变、重复事件、审计与报告、凭据轮换、损坏证据拒绝及旧版回退。逐表对账由测试执行，普通 `restore` 不会代替现场对账。

For the original Python schema 2, stop writers and keep an independent native backup. Migrate only a working backup into a separate empty Go directory. Verify the restored evidence and audit chain before cutover. Roll back with the Python release and the retained checkpoint in a third directory. Account for subsequent events and credential changes before reconnecting.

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

## 独立中心升级至 schema 23

通过 `setup` 建立的旧版站点按[整站升级步骤](site-upgrade.zh-CN.md)迁移到新目录。未配对的标准 22 版独立中心优先使用[独立中心停机迁移](control-upgrade.zh-CN.md)生成可验证的加密归档和新目录。当前控制中心和两个网关写入口都拒绝原地启动旧库。`verify-audit` 可对已经存在的私有控制库执行只读核验。

较早的独立中心和旧版已配对主库需要先用原程序制作一致主库备份，再在新版私有空目录用 `restore` 恢复。用原始审计密钥执行 `control-recovery-verify --database "$RESTORE_DIR/control.db"`，对照独立记录核对版本、审计、证据和接纳量。保留原库及原生备份，任何不一致都应暂停切换。

两条开发线曾复用 schema 19。凭据归属、签名案件和工作流索引需按实际表结构补齐。先停写，记录节点积压并用原版备份。旧版已配对的主库会拒绝直接升级。使用新版 `restore` 把经过验证的主库备份恢复到空目录，旧配对保护仅在私有还原副本上解除。仅有旧版同步副本时，先用配套旧版还原并校验，再生成主库备份。保留原始两卷和匹配的旧二进制。确认审计、证据、会话与确认清单一致，再为新主库指定全新副本目录，检查就绪状态，最后恢复节点补传。禁止让旧写入进程连接新库。

### 区域历史离线迁移与独立核对 / Regional history import and verification

从已停写中心取得闭合的 schema 23 原生快照。保留原备份，在本地私有目录内由独立复核人运行 `eval/recovery/enterprise_snapshot.py` 的 `pin_closed`，把输出保存为manifest JSON。通过独立渠道记录原始 manifest 文件的 SHA-256。复核人另签收 witness JSON 的 SHA-256，其 `scope` 对象包含 `tenant`、`region`、`site`、`residency` 和 `site_lineage`。`probes` 数组包含既有请求的 `input`（`enterprise.EventInput`）、历史 `reply`（`model.Reply`）、当时的 `directory`（`enterprise.Directory`）、`node` 与 `generation`。有接纳记录时至少携带一条独立见证；空库允许空数组。文件保存在区域内，原 `TRAP_AUDIT_KEY` 通过环境注入。

SQLite 目标可以是全新的私有离线文件或此前同一份已导入历史。PostgreSQL 目标由区域数据库责任人提前创建专用 `sahara_history_` 前缀的空 schema，并授予受限用户该 schema 的读写权限。`--postgres-config` 指向私有 JSON 文件，包含 `port`、`database`、`user`、`password`、`schema`。命令使用本机 `127.0.0.1` 直连，按指定 schema 核对对象布局和持久提交；目标不得混入其他应用对象。两个目标参数只选其一。

```sh
sahara regional-history import --source "$CLOSED_SOURCE" --manifest "$MANIFEST" --manifest-sha256 "$MANIFEST_SHA" --witness "$WITNESS" --witness-sha256 "$WITNESS_SHA" --postgres-config "$PRIVATE_PG_CONFIG" --isolated-target
sahara regional-history verify --manifest "$MANIFEST" --manifest-sha256 "$MANIFEST_SHA" --witness "$WITNESS" --witness-sha256 "$WITNESS_SHA" --postgres-config "$PRIVATE_PG_CONFIG" --isolated-target
```

首次导入与逐表读回、审计 MAC、原回复与历史确认点采用同一事务。后续相同导入重新核对全部内容，返回 `rechecked: true`。独立 `verify` 使用目标和原有的外部 manifest、witness 单独复算。保存摘要报告及退出状态，保全原始资料和失败目标以供核对。任何错误都暂停迁移；导入不会覆盖已有不同历史。此命令交付离线历史副本，中心运行期写权移交、现场主备和回迁须另经对应验收。

### 区域恢复证据审查 / Regional recovery evidence review

区域恢复审查使用专用事务权威。由区域责任人在站点私有目录准备配置 JSON，`format` 为 `sahara-regional-review-authority-v1`，`authority_id` 为预先登记的 UUID，`scope` 含 `tenant_id`、`region_id`、`site_id`、`owner_region` 和 `site_lineage`，`backend` 为 `sqlite` 或 `postgres`，`trust_dir` 为独立复核材料的私有绝对目录。SQLite 使用专用 `sqlite_path`。PostgreSQL 使用 `postgres` 对象，字段为 `port`、`database`、`user`、`password`、`schema`，在本机服务中提前准备 `sahara_review_` 前缀的专用 schema。原 `TRAP_AUDIT_KEY` 由受控运行环境提供。

```sh
sahara regional-review init --config "$REVIEW_CONFIG"
sahara regional-review verify --config "$REVIEW_CONFIG" --expect-head "$INDEPENDENT_CHECKPOINT_HEAD"
```

独立复核人将为各次审查签收的 `TakeoverTrust` JSON 保存于 `$trust_dir/<review_id>.json`。其中 `ReviewID` 对应独立审查 UUID，`CutSHA256` 对应独立保留的冻结切面，`FrozenAt` 为 Unix 秒，两个角色公钥 `SourceKey`、`CandidateKey` 为 Ed25519 公钥的 Base64 表示，`SourceFaultDomainSHA256`、`CandidateFaultDomainSHA256` 对应各自故障域。保留两位观察者原始签名以及其证据摘要所引用的现场材料。配置与信任均由区域本地负责人管理。

控制中心启动配置 `TRAP_REGIONAL_REVIEW_CONFIG` 指向该已初始化的私有 JSON，并要求 `TRAP_ENTERPRISE_SITE`、`TRAP_ENTERPRISE_POLICY_FILE` 对应同一绑定。区域命名审批员须在站点策略中明确授予 `review` / `recovery` 权限。向 `PUT /api/v1/enterprise/recovery-reviews/{review_id}` 提交 `TakeoverReview` 的 `source` 和 `candidate` 两份独立签名观察，通过完整冻结切面、写隔离、期限、故障域和信任匹配后持久确认。`GET` 同路径可读取已确认收据。保存返回的序号及 `head`，独立 `verify` 核对 HMAC、签名、历史及外部检查点；相同请求只返回已有收据，冲突版本拒绝。该审查形成历史证据，现场激活和写权移交仍需独立授权、隔离与对账。

首次启用时控制中心在独立本地审计链签收该区域权威的标识、后端、站点绑定和已核验检查点。每次成功返回审查收据前，中心从区域账本复核此前签收的完整前缀与本次收据，并把新水位追加至原有本地签名审计。区域提交成功而本地确认失败时，请保全两侧并使用相同审查编号和内容重试；中心复查原区域收据后补写确认，已有确认不重复追加。已登记权威的中心启动时拒绝缺少配置、错绑定和缺少已确认前缀的旧区域副本。两侧同时恢复至较早快照时仍须使用独立保管的外部检查点进行复核。

独立 PostgreSQL 合约和正常控制路径可用 `python -B scripts/test_regional_postgres.py --bin ABSOLUTE_PATH_TO_PG_BIN --review-authority` 在自有临时服务器复验，启动器要求 SQLite 与 PostgreSQL 两组实际测试均通过。

### 区域内部状态活动权威 / Regional internal activity authority

已经确认本站绑定的独立 schema 23 中心可将内部 v2 状态活动的授权、首次接纳和冲突记录迁移至专用区域 SQLite 或本机 PostgreSQL 权威。先停控制中心与全部共库写者，包括网关，保留完整旧库及密钥备份。迁移要求闭合的独立中心及私有 `.env`。已配对的中心须同时保全闭合主库和配置的原同步副本；预览在两个不可变只读数据库中核对配对签名、提交标识、审计头、水位、计数及逐表双向行一致。遇到任何不一致应保持停写并按前述独立恢复流程处理。

先在已停写的原中心运行只读预览。使用输出中的 `scope`、`migration.source_head` 和记录计数准备区域配置并独立核对源审计头。私有配置 JSON 的 `format` 为 `sahara-regional-activity-authority-v1`，`authority_id` 为预先登记的唯一 UUID，`scope` 使用预览返回的完整站点绑定与谱系，`backend` 为 `sqlite` 或 `postgres`。SQLite 使用专用私有绝对 `sqlite_path`。PostgreSQL 使用 `postgres` 对象，字段为 `port`、`database`、`user`、`password`、`schema`，在区域本机责任人预先创建的 `sahara_activity_` 专用空 schema 内提交。连接固定为 `127.0.0.1`，使用原中心审计密钥，配置文件含私密数据库凭据。

```sh
sahara regional-activity preview --state-dir "$CONTROL_DIR"
sahara regional-activity init --config "$ACTIVITY_CONFIG"
```

在原中心私有 `.env` 中设置 `TRAP_REGIONAL_ACTIVITY_CONFIG` 为该配置的绝对路径，同时保留 `TRAP_ENTERPRISE_SITE` 和 `TRAP_ENTERPRISE_POLICY_FILE`。持有独立停机维护租约后执行迁移，使用预览核对的源审计头作为期望值；已有配对时另外提供预览输出的 `source_pair.commit_id`。仅在完整历史在区域单一事务中导入、独立读回签名检查点、且原控制库与配对源仍与预览一致时，中心签收新权威并安装持久旧活动写入与事件号共享保护。配对激活在原双提交机制下同步创建主库待确认表、副本对应表及保护并写入同一签名激活记录。失败时保留原权威和原配对提交，区域已经导入的候选可用原源和配置精确重试；来源内容改变时重新预览并准备新的专用目标。成功后的精确重试返回已核对的原激活记录及当前配对确认。

```sh
sahara regional-activity migrate --state-dir "$CONTROL_DIR" --config "$ACTIVITY_CONFIG" --expect-source-head "$SOURCE_AUDIT_HEAD"
sahara regional-activity migrate --state-dir "$CONTROL_DIR" --config "$ACTIVITY_CONFIG" --expect-source-head "$SOURCE_AUDIT_HEAD" --expect-pair-commit "$SOURCE_PAIR_COMMIT"
sahara regional-activity verify --config "$ACTIVITY_CONFIG" --expect-head "$INDEPENDENT_REGION_HEAD"
```

启动后的 `POST /api/v1/enterprise/activity-authorizations`、`POST /internal/v2/activity` 和已获授权的 `GET /api/v1/enterprise/events/{id}` 使用同一区域真实权威。沿用现有命名 OIDC 管理员、本站策略、节点身份、代次与授权时限。普通 v1 事件或 SSH 已先取得事件号时，区域活动记录冲突；区域活动先取得事件号时，同一号码被本地持久保留，包含后续区域写入或确认失败的情况。每次成功返回前，区域内的确切业务记录、序号和签名头经独立读回后写入本地签名确认。待确认期间本地保留唯一完整签名意图，成功确认后删除意图原文，仅保留其摘要、身份闸和水位。

若区域事务成功而本地确认失败，控制接口返回 503，保持原事件号。中心重启或相同合法请求可完成该已授权意图，精确重放返回首次收据。保留原区域数据库及控制库、配对副本，分别执行 `regional-activity verify` 与 `control-recovery-verify`，核对独立留存的确认序号与头。旧、错绑定、缺少目标或不能包含已确认前缀的区域库无法启动已激活中心。控制库本地恢复仅复核本地签名确认和待确认意图；区域业务状态须通过区域原生备份与独立区域校验恢复。两侧同时恢复到一致旧时点仍须使用外部保存的最新确认头识别回退。

本契约覆盖已有授权的内部非访客状态活动；普通交互采集、回复会话、证据、告警和其他业务事务仍由既有控制存储处理。区域原生备份、跨物理故障域切换和全中心区域事件事务迁移需要对应的独立验收。联合多租户服务在隔离合同完成前拒绝启用这一可选区域权威。可在自有临时服务器用 `python -B scripts/test_regional_postgres.py --bin ABSOLUTE_PATH_TO_PG_BIN --activity-authority` 复核区域事务、正常控制接口及离线迁移/配对恢复，启动器要求 SQLite 与 PostgreSQL 全部实际通过。

## 6. 计划回退到 schema 15

当前导出器使用源 schema 23 和 schema 15 的原始基线。案件分派、分派历史或取证申请存在记录时，旧版无法表示这些数据，导出器将拒绝转换。此前在 schema 22 上完成的回退演练不能证明本次构建已完成现场回退。升级前保留真实的旧库检查点。回退前关闭外部接入，停止任务调度与网关，等待通知完结，核对每个节点的积压、死信、确认 ID 和密钥。排空或隔离新版队列，尤其是旧版无法解析的 `disclosures`。停止中心进程后取得终态快照。在受限目录执行，原 `TRAP_AUDIT_KEY` 通过环境注入。

```sh
sahara backup --state-dir "$QUIESCED_STATE" "$FINAL_NATIVE"
sahara control-recovery-verify --database "$FINAL_NATIVE"
sahara rollback-export --baseline "$PRE_UPGRADE_V15" --snapshot "$FINAL_NATIVE" --output "$FINAL_V15"
"$OLD_SAHARA" restore --state-dir "$EMPTY_V15_DIR" "$FINAL_V15"
"$OLD_SAHARA" verify-audit --state-dir "$EMPTY_V15_DIR"
```

导出仅以旧快照提供表结构和历史校验点。工具验证审计前缀、旧请求指纹、列定义、共同表的双向内容、外键及完整性。有未终结通知、已丢失历史请求、案件或审查记录、交接撤销记录、不兼容结构、错误密钥或输出已存在时中止。旧版无法执行撤销或接续案件审查，请保留新版修复，禁止通过删除相关记录强行回退。新版专属关联、计量、SIEM 与配对信息仍保存在 `FINAL_NATIVE`，须按现场保留策略保护。旧版没有事件级追踪和同步副本能力。继续调查时使用隔离的原生归档。旧版恢复服务前复核内容、鉴权、访问限制与实测损失，限制使用旧版凭据调查结果。其他 schema 暂不提供此投影。
