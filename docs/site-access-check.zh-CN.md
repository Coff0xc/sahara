# 整站恢复后的授权核对

**在恢复副本第一次启动之前运行。** [整站恢复](site-snapshots.zh-CN.md)会把人员、节点、服务账号和撤销记录一起带回备份时刻。`site-access-check` 在同一台机器上只读比较仍保有的权威站点与刚恢复的隔离副本。它不启动角色、不重新启用账号、不轮换、删除或改写任何输入材料。

## 四项输入

如需防范原站将来丢失，可在仍能确认权威状态时单独登记[灾后授权状态证明](site-access-proof.zh-CN.md)。这种记录只覆盖登记时点，无法用于当前授权的严格放行。

| 参数 | 所需材料 |
| --- | --- |
| `--current` | 组织确认仍是最新权威来源的原站点，已停止全部进程 |
| `--restored` | 从同一站点的指定备份恢复、尚未经任何修改的独立新目录 |
| `--archive` | 此次恢复使用的私有 `.tar.age` 整站归档 |
| `--key` | 单独保管的原 `.key` 文件 |

两站应是当前程序支持的同版本 `setup` 站点，监听配置相同。停止所有站点角色、守护程序、自动启动、定时任务及外部写入者。隔离两站的生产流量。原站配置中的节点即使已在中心撤销，也应保持原样用于核对。不要把任何用户凭据、备份密钥或归档放进站点。

```text
sahara site-access-check --current /srv/local --restored /srv/isolated --archive /vault/site-01.tar.age --key /keys/local.key --strict
sahara site-access-check --current /srv/local --restored /srv/isolated --archive /vault/site-01.tar.age --key /keys/local.key --strict --json
```

命令独占两份站点，临时保留共同的三个回环端口，不向其发送请求。它在系统临时目录内新建私有目录，独立解密并核验整份归档。预留可容纳一次全量恢复的空间和至少 64 MiB 余量。临时目录须位于两站之外。正常结束时只清理本次私有暂存，异常断电后应按原站点敏感级别保管残留明文。命令耗时与站点总量、证据验证量和磁盘读取速度有关。

### 恢复时为采集端换了证书

仅当这份副本由 `site-snapshot restore --renew-sensor-https` 创建时，追加一次 `--sensor-https-receipt`。把下面的 `RENEWAL_HEX` 换成**此次成功恢复**输出的 `sensor_https_receipt`，共 64 位小写十六进制字符。请在两站以外保管回执。演练用的 `site-snapshot verify` 不产生此回执。

```text
sahara site-access-check --current /srv/local --restored /srv/isolated --archive /vault/site-01.tar.age --key /keys/local.key --sensor-https-receipt RENEWAL_HEX --strict --json
```

回执将原归档清单与本次恢复的文件清单绑定，包括新 SIEM 流所在的控制库和新签发的三份采集端文件。同一归档再次恢复会得到另一份回执。漏填、混用、修改副本或输入格式错误都会阻止核对通过。持有备份密钥的人也能计算回执，仍需独立确认原站的权威性。普通恢复不要加此参数。

只有核对回执后，程序才按归档创建时间检查归档内的采集端证书。原站、恢复站以及归档里的控制证书仍按当前时间核验。原站证书已经过期会得到 `unknown`，请先按[本机证书维护步骤](setup.zh-CN.md)修复权威原站。若无法再核实原站，可用事先独立签收的[授权状态证明](site-access-proof.zh-CN.md)复核登记时点，继续隔离至人工核清最新授权。

## 如何判读

| `status` | 含义 | 普通模式退出 | `--strict` 退出 |
| --- | --- | --- | --- |
| `matched` | 指定时间、指定参照和下表已核范围内一致 | 零 | 零 |
| `changed` | 检出需要人工复核的差异 | 零，已完成比较 | 非零 |
| `unknown` | 至少一项无法核验 | 非零 | 非零 |

生产放行请同时要求 `--strict` 返回零、完整报告 `format` 为 `sahara-site-access-v1`、总状态与五组状态均为 `matched`，且有独立记录证明参照源确属最新。参数错误、进程中断或输出失败可能没有完整报告，均需停止放行。`checked_at` 为评估凭据有效性的统一 UTC 时刻，`backup_at` 为已核归档的 UTC 创建时间。账号即使在两站都已过期，也会比较所存记录。

| `groups` | 关注项 |
| --- | --- |
| `operators` | 人员角色、暂停、撤销、登录方式、期限、版本和签名记录。核对完整变更链，并比较登录凭据记录。 |
| `services` | 服务账号角色、期限、注册文件及撤销标记。轮换后可同时出现旧账号撤销回退和新账号只存在于当前站点。 |
| `nodes` | 节点撤销、版本、令牌摘要、取证密钥和身份材料。`current_node_mismatch` 表示当前采集配置已不匹配中心注册，包括最后一个本地节点撤销或轮换的情形。 |
| `control` | 管理员、独立审批者、证据双人审批开关及三个角色的配置文件。普通配置调整也可能产生差异。 |
| `policies` | 全局和节点策略、Agent 基线、来源规则、证据审批记录、节点历史取证密钥表。任一表记录或排列不同都会触发复核。审批记录变化不表示旧登录会话可以复活。 |

人员、服务账号、节点三组给出两边的注册数量，包含已撤销记录。`differences` 是按原因计数，同一条注册可命中多项，不能相加当作人数。`revocation_undone`、`suspension_undone` 表示副本未保留当前撤销或暂停状态。`inactive_to_active` 和 `active_without_reference` 表示副本内有效但当前已停用或查无同名注册。`role_changed` 表示角色不同，`approval_weakened` 表示当前已强制双人审批但副本没有。未知组的 `differences` 为 `null`，不输出虚构的零数量。报告不列账号、节点名、路径、密钥、摘要、证据或审批事由。

## 恢复数据差异

通过归档与来源核验后，`--json` 的 `recovery` 对每组给出仅原站、仅副本、双方共有和共有中发生变化的行数。即使所有授权组均一致，已核数据出现差异也会令总状态变为 `changed`。严格核对仍需保持两站停机。

| 核对项 | 解释 |
| --- | --- |
| `retained_events` | 按事件编号核对留存信息，包括事件序号、时间、结构化状态、权限判断、请求记录、入库序号及响应状态。报告不输出原文。 |
| `center_committed_events` | 按中心交互序号核对同时有留存事件和有效格式请求指纹的记录。SIEM 换流后仍保留原有序号。`current_without_commit_proof` 和 `restored_without_commit_proof` 单列缺少这些依据的事件。`client_receipts` 固定为 `not_assessed`。只有接收端独立证据才能确认客户端签收。 |
| `node_generations` | 按节点比较注册代次。节点、人员和服务账号的撤销、停用及重新生效风险仍列在相应授权组。 |
| `open_cases` | 按未结案件比较锚点、修订、分派版本与负责人。 |
| `effective_policy_records` | 比较全局和逐节点策略记录。 |

`center_committed_events.gap.max_consecutive_missing` 表示按原站交互序号顺序读取，副本连续缺少这些已入库记录的最大条数。相同序号的内容冲突计入变化行。`max_missing_span_ms` 取每段缺口内最晚与最早事件时间差的最大值。两项最大值可以来自不同段，单条缺失跨度为零。该指标仅覆盖仍有入库依据的范围，不推算两边均已清理的记录、站外队列或实际停机时长。

`unexplained_retained_event_rows` 合计时间不晚于备份却仅见于原站的留存事件、仅副本记录及同编号变化。请核对补传台账、留存清理和历史版本。备份之后的新记录也计入差异，但不重复计为原因待查的历史行。`comparison_ms` 仅含数据对账。向导另报从确认恢复到预检和写入、以及到停机检查和严格差异核对结束的实测用时，均不含人工确认时间或业务切换。

## 来源校验与处置

- 站点清单及审计密钥必须一致。原站 SIEM 流应与归档相同，副本应按恢复流程取得新流。除 SIEM 流及 SQLite 物理布局外，副本控制库结构及表内容应与归档一致。原站的受验证审计链必须包含归档所在的前缀。其他站内文件必须与归档相符，只有通过上述换证核验时，`sensor/` 内的 `sensor-cert.pem`、`sensor-key.pem`、`sensor-ca.pem` 才须同时换新。命令结束前复查输入清单与归档。`site_mismatch`、`lineage_mismatch`、`restore_mismatch` 或 `inputs_changed` 均需先核实来源并重新制作未改动的隔离副本。
- `offline_required` 时检查进程、退役标记、端口及目录权限。`current_invalid`、`restored_invalid`、`archive_invalid` 或 `registry_invalid` 时保存现场，分别检查版本、私有权限、数据库完整性、角色配置、归档和密钥，切勿手动移除 WAL、SHM、撤销标记或变更记录。
- `changed` 时继续隔离。结合原站的[操作员变更记录](operator-access.zh-CN.md)、[服务账号注册](service-accounts.zh-CN.md)、中心审计及独立审批记录确定具体对象。优先从仍可完整使用的权威站点生成新的受控备份，再恢复到新目录复核。若必须保留历史数据，应由授权管理员单独制定凭据失效、重新签发和节点重建方案。修改过的副本无法继续作为原归档的未改动恢复点。
- 原站遗失、已回退、与归档属于不同流、独立集成系统或外部身份提供方的状态都超出本模式。两份相同的旧材料无法证明没有更新的撤销。命令不能代替独立保管的最新变更记录、备份交接历史和人工切换决策。请勿同时启动新旧站点。
