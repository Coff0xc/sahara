# 独立控制中心整套停机备份与隔离试恢复

适用于一台独立控制中心管理外部采集节点的部署。一次加密保存控制配置、主库、人员授权库、服务账号和撤销记录。命令全程离线，不联系节点或外部身份服务，不启动中心、不改原件、不切换流量。

**先区分三种用途。** 只看归档完整性用 `verify`。离线查历史库用 `verify --inspect-at`。只有 `restore` 会在新目录保留可供后续人工评审的副本，必须有独立保管的最新授权签收记录。任何成功结果都不自动批准上线。

受管的 `setup` 站点请用[整站快照](site-snapshots.zh-CN.md)。外部采集端还有独立身份、待发送数据和设备文件，需要另行采用[设备冷备与核准恢复](fleet-cold-recovery.zh-CN.md)流程。单独保存 `control.db` 的定时检查点不涵盖这些独立授权文件。

## 范围和停机确认

| 对象 | 行为 |
| --- | --- |
| `.env`、`control.db` | 必需。只读取显式指定目录的配置，保存完整原始字节。检查标准结构版本 23、外键、完整性、非空审计链、证据验证、SIEM 偏移、高水位及非零规范 UUID 流标识。保留已有案件分派、证据审批、节点及密钥轮换历史。 |
| `operators.db` | 默认必需。核对人员身份、角色、修订、暂停、撤销和变更历史。 |
| `service-accounts` | 默认必需。包含认证注册记录和对应撤销标记。拒绝空目录、未知文件和孤立撤销标记。 |
| `control-backup-rehearsal.json` | 允许原中心留有这份私有健康记录。不会打包或在新机器上沿用旧检查结果。 |
| 外部配置及凭据 | TLS 证书、私钥、CA、OIDC 本机设置、邮件和工单配置、案件签名私钥、GeoIP 数据、另行保管的登录令牌等独立文件需要分别受保护地保存和复核。命令只打包 `.env` 本身，不自动遍历其引用。 |
| 其他文件或拓扑 | 不接收受管站点、配对恢复副本、共用状态目录的其他角色、自定义数据库结构、多余文件或 SQLite 伴随日志。旧版独立主库先按对应版本的升级流程单独评估。 |

1. 选择可信原件，确认已备份独立外部材料和授权台账。停止中心、写入者、定时任务和数据库客户端。程序尝试独占本机 `.env`，会与支持该锁的服务和账号操作互斥。旧程序和绕过应用直接写库的工具需要另行确认已停。不能确认时先保留现场，勿手动删除 WAL、SHM 或回滚日志。
2. 数清外部节点的待送达数据，评估停机期间的队列空间。该归档只覆盖中心已持久化的数据。建议在同一停机窗口完成归档和授权登记。恢复前确保原中心和旧设备实例隔离，保持恢复副本离线。
3. 预先创建互不包含的私有目录，分别保存归档密钥、归档、签收私钥、可信公钥和签名基线。源目录、检查目录和恢复目录也要独立。可用 `sahara private-dir create --dir NEW_ABS_DIR` 逐个建立所需父目录。Windows 使用私有 ACL，Linux 目录用 0700、文件用 0600。不要在控制目录里放备份或其他独立凭据。示例使用相对路径，实际可替换为绝对路径。

## 创建和独立签收

首次初始化分开生成加密口令文件与授权签名密钥。已有对应文件时直接使用，公钥固定值从独立登记取得。

```text
sahara site-snapshot keygen --key keys/control.key
sahara access-baseline keygen --signing-key signer/owner.baseline.key --trust trust/owner.baseline.pub
```

先执行无写入预检。检查成功会返回 `status=preview`、文件数量、明文字节数、人员及节点数量、证据和 SIEM 统计。预检不生成归档。

```text
sahara control-snapshot create --state-dir center --key keys/control.key --output archives/center-41.tar.age
```

确认范围后显式写入全新文件。示例假定两类账号都已启用。基线签收步骤见[授权基线操作说明](access-baseline.zh-CN.md)。

```text
sahara control-snapshot create --state-dir center --key keys/control.key --output archives/center-41.tar.age --apply
sahara access-baseline capture --state-dir center --trust trust/owner.baseline.pub --trust-sha256 PIN --signing-key signer/owner.baseline.key --sequence 41 --ttl 1h --output receipts/41.baseline.json
```

- 从未启用某类账号的部署，按实际情况在两次 `create` 和 `access-baseline capture` 中一致添加 `--no-operators` 或 `--no-services`。必须独立确认从未启用，且对应库或目录确实不存在。恢复时不能加这些参数绕过缺失检查。
- 如果配置了本机 OIDC，`control-snapshot create`、带 `--inspect-at` 的检查和 `restore` 都要另加 `--oidc-file ABS.oidc.json`。若该文件指定颁发方 CA，还要加 `--issuer-ca ABS_FILE`。必须是经独立确认且与原配置完全相同的本机绝对路径，相关文件不纳入归档。仅检查加密归档时不加这些参数。不会进行网络发现或请求。
- 实际创建采用标准 age 加密流，逐项核对清单及文件内容，读到认证流末尾，重查原件未变才发布。只有退出码为零且 `status=created` 的输出可进入登记。归档的 `archive_sha256` 对应下文 `ARCHIVE`，公钥的 `trust_sha256` 对应 `PIN`，授权基线的 `baseline_sha256` 对应 `RECEIPT`。三者均为 64 位小写十六进制值。
- 由独立保管方签收来源、归档摘要、可信公钥固定值、最新基线序号、基线摘要、时间和有效期。签收私钥不进入恢复机。不要从灾后待检查目录反推可信值。命令无法判定外部登记是否被一起回退。

## 离线核验和长期留存

```text
sahara control-snapshot verify --input archives/center-41.tar.age --archive-sha256 ARCHIVE --key keys/control.key
sahara control-snapshot verify --input archives/center-41.tar.age --archive-sha256 ARCHIVE --key keys/control.key --inspect-at rehearsal/inspection-41
```

第一种返回 `archive_only`，核对独立摘要、密钥、认证流、归档清单、文件范围和各文件内容摘要，明文不落盘。输出 `archive_sha256` 用于登记实际复核的密文标识。没有打开数据库，不能由此推断人员库可用、撤销记录最新或证据通过核验。

第二种返回 `inspected_without_authorization`，只在明确指定的全新私有目录内临时解密，额外核查实际数据库、账号记录和证据，输出脱敏统计。不提供持久化的恢复副本。正常结束时清理本次创建的临时子目录，保留空检查目录。下次检查请使用新的名称。

归档自身没有 24 小时过期机制。可以按组织留存策略长期保存密文及分离的密钥、签收记录、受信工具和必要外部材料。历史授权签名可另用 `access-baseline inspect` 复核。长期保存的价值在于审计和复核，**不能承诺多年后仍可用原授权恢复服务**。签收超过有效期时，历史检查仍可用，恢复命令会拒绝发布目录。

## 在全新目录试恢复

```text
sahara control-snapshot restore --input archives/center-41.tar.age --archive-sha256 ARCHIVE --key keys/control.key --restore-to recovery/center-41 --trust trust/owner.baseline.pub --trust-sha256 PIN --baseline receipts/41.baseline.json --latest-sequence 41 --baseline-sha256 RECEIPT --accept-identity-rollback
```

使用实际最新的签收序号和对应基线，哪怕基线比归档新。确认参数只表示理解旧备份可能带回旧身份。签名、公钥、外部摘要、序号、时效、部署类型和授权对账缺一不可。

1. 先验证独立回执和整个认证流。仅在新建私有目标内解密暂存，检查原 SIEM 流、配置、人员及服务账号、节点、授权策略、轮换和审计记录与签收时严格一致。
2. 只在暂存副本换新 SIEM 流标识。重新核对全部其他表、偏移和高水位，核实人员库、服务账号和配置字节未变。以新流预期再次比对授权，并在发布前后重查签收有效性。最后发布主库和 `.env`，不覆盖任何既有目标。若签收在写入期间过期，则报告失败，保持已创建的隔离目录停机并单独复核。
3. 仅退出码为零且结果为 `restored_isolated`、`siem_stream_renewed=true` 时，才可把新目录交给复核人员。结果仍为 `release_authorized=false` 和 `services_started=false`。在签收有效期内，可另用下面的命令核查最终落盘副本。

```text
sahara access-baseline verify --state-dir recovery/center-41 --trust trust/owner.baseline.pub --trust-sha256 PIN --baseline receipts/41.baseline.json --latest-sequence 41 --baseline-sha256 RECEIPT --expect-renewed-stream
```

人工检查签收后发生的撤权、外部目录成员变化、凭据轮换、TLS、外部文件、进程环境覆盖、通知积压及重复投递风险。切换前还需核实旧中心隔离、采集端身份及队列状态、SIEM 新流订阅和游标策略。核对成功不能排除未记录的撤权或证明现场数据零丢失。

## 失败与容量边界

- 授权签收默认一小时，最短一分钟，最长 24 小时。窗口从签收采集开始计，不因恢复操作延长。大型数据库要预留足够扫描与复核时间。最近有新审计记录时，即使是日常操作，也可能因链头不同而失败。此时不要退回旧基线来让归档通过。
- 若有可信原件，可在原件停机后重新登记，必要时重新归档，再从独立保管方取得最新签收。若原件丢失且签收已过期、授权无法证实或归档不匹配，保持隔离，仅做历史核验并由授权负责人另行制定身份重建方案。不得在旧副本上重签或调整系统时钟。
- 命令出错时按未通过处理。错误密钥、摘要不一致、截断和未知布局都不能发布。中断或存储错误可能留下新建空目录、私有暂存文件或未完成的部分文件。保留现场、保护访问权限，不要启动，不要复用该目录重试。使用加密本机卷保护临时明文，正常清理不保证介质安全擦除。
- 主库和人员库各不超过 8 GiB，`.env` 不超过 64 KiB，全归档最多 8192 个文件。创建时在归档卷检查明文总量、容器开销和保留空间。深检及恢复前至少预留密文大小两倍加 64 MiB，换流前还需满足原配置磁盘余量。核验会多次顺序读盘。所有操作均为显式一次性调用，不设置系统计划任务。
