# Wazuh 本地文件连接器

`sahara siem wazuh` 将[已拉取的 ECS 分段](siem-delivery.zh-CN.md)转换成可供本机采集的 JSON Lines 文件。命令只访问本地文件，不启动 Wazuh，不向平台发请求，也不更新控制中心数据库。**成功只表示文件已在本机发布并回读校验。** 采集、解码、索引和告警效果需在各自环境独立核实。

## 准备和运行

先完成 `siem pull`，保留默认 `ecs` 格式。源目录需要完整保留分段和游标数据库。先用 `siem status` 验证源目录。出现未提交分段时，先在原站点按原参数重新执行 `pull`。来源变化和序号缺口仍由拉取端记录和确认。

以下示例使用由 setup 建立的 `sahara-local` 站点。独立控制端可用 `--state-dir` 指定已有的控制状态目录，替换 `--site`。源目录、输出目录和后续接替目录必须互相分开，全部位于站点之外，路径中不要使用符号链接。先准备私有父目录。Linux 和 macOS 使用目录权限 0700、文件权限 0600。Windows 仅允许当前用户、SYSTEM 和本机管理员。输出文件系统需要支持同目录硬链接和 SQLite 锁。

```text
sahara siem status --directory private/ecs
sahara siem wazuh --site sahara-local --directory private/ecs --output private/wazuh-a
sahara siem wazuh-status --site sahara-local --directory private/ecs --output private/wazuh-a
sahara siem wazuh --site sahara-local --directory private/ecs --output private/wazuh-a --interval 30s
```

默认处理一次本地快照，`--interval` 支持 5 秒至 1 小时的前台循环，每次结束写一行 JSON。出现错误立即退出，Ctrl+C 可停止。源拉取任务需另行安排。每次运行从头核对源和已发布文件，成本随历史总量增长。建议为同一目标只启动一个写进程。源拉取正在发布或有写入竞争时，待原操作完成后重试。

## 采集器示例

将示例路径改为目标真实绝对路径。仅匹配 `sahara-*.jsonl`。Windows 可使用 `D:\Private\SaharaWazuh\wazuh-a\sahara-*.jsonl`。采集器需要具备读取私有分段的权限。不要放宽整个目录或数据库权限，不要让采集器匹配临时文件、数据库或其日志。

```xml
<localfile>
  <location>/var/lib/sahara-wazuh/wazuh-a/sahara-*.jsonl</location>
  <log_format>json</log_format>
  <only-future-events max-size="10MB">no</only-future-events>
</localfile>
```

通配符按周期重新扫描。示例请求读取此前未采集的内容，历史读取受大小、上次停机位置及采集器自身配置影响。Wazuh 的并行监视数量上限还需扣除其他已监视文件。[Wazuh localfile 官方配置](https://documentation.wazuh.com/current/user-manual/reference/ossec-conf/localfile.html)

先在隔离环境配置采集器，再发布小批合成事件。比对各分段行数和平台实际解码的 `sahara.event_ref` 集合，分别检查新文件、停机期间新增文件、轮换及重启场景。采集端可能重复读取或漏读，不要仅凭 CLI 的 `current` 删除历史。这里的验证覆盖本地文件、状态和恢复，未安装或连接 Wazuh。

## 数据边界和去重

每行是 UTF-8 JSON 对象，含换行不超过 4096 字节。顶层 `integration` 固定为 `sahara`，其余字段位于 `sahara` 对象。

| 字段 | 含义 |
| --- | --- |
| `schema_version` | 当前为 1 |
| `event_ref` | 事件关联值，可用于同一目标交付链的去重 |
| `session_ref` | 有会话时提供，使用独立的计算前缀 |
| `observed_at` | UTC 事件时间 |
| `source`、`protocol`、`action`、`outcome`、`severity` | 已通过 SIEM 白名单校验的枚举与级别 |
| `risk_level`、`risk_reason`、`stages`、`evidence_gaps` | 有值时提供的规则标记和已知限制 |

关联值由目标专属的随机密钥通过 HMAC-SHA256 生成。明文事件 ID、会话 ID、地址、源站地址、令牌、原始证据和任意输入文本不会写入采集文件。关联值和准确时间仍可用于关联行为，应将文件作为受限数据管理。全新目标独立生成密钥，只有显式交接才沿用旧值。去重时按同一交付链的 `sahara.event_ref` 比对，不要以文件名或时间戳为键。

## 容量和断点

| 写入参数 | 默认值 | 约束 |
| --- | ---: | --- |
| `--rotate-bytes` | 1048576 | 4096 至 8388608，按完整行封卷，每次执行也会封卷 |
| `--max-files` | 128 | 1 至 200，包含当前目录已提交文件 |
| `--max-bytes` | 134217728 | 4096 至 8589934592，只统计当前目录已发布 JSONL 字节数 |
| `--min-free-bytes` | 67108864 | 1048576 至 1125899906842624，每次发布另核对本卷大小和 128 KiB 余量 |

设置 `--rotate-bytes` 时应考虑总容量和剩余配额。若下一整卷无法容纳，本次会停止，不会删除旧卷或拆分已登记的卷。磁盘检查无法预留第三方写入的空间。数据库、临时文件、其他目录和备份占用应单独规划。

`wazuh-status` 只核验现有目录，不创建、续写或修复。其 `confirmation` 固定为 `local_files_only`。

- `current` 表示已处理当前源快照。`behind` 表示有剩余事件。`pending` 表示存在未完成的发布。`capacity_refused` 表示写入受容量约束。`error` 需要检查目录、来源或文件完整性。错误时先解决原因，再用成功的状态查询确认进度。
- `source_events` 是源中去重后可交付的事件数。`source_pages`、`source_unavailable_sequences`、`source_duplicates` 和 `source_stream_changes` 保留拉取端的覆盖信息。未知序号不补造事件。
- `prior_events` 为从旧目录继承的累计行数。`committed_events`、`committed_files`、`committed_bytes` 只统计当前目录。`remaining_events` 为源事件数减去继承量和当前已提交行数。`available_bytes` 为本次启动时可用空间。
- `last_event_page` 和 `last_event_position` 是最近已提交事件所在的 ECS 页与该页内分段行号，从 1 开始，尚无事件时为 0。`pending_publication` 为真时该卷暂未计入已提交数，即使目标文件已可见。

私有的 `wazuh-local.db` 绑定控制状态绝对路径、ECS 目录绝对路径和来源指纹，保存关联密钥、源页摘要链、页内进度、文件大小和摘要。它用于核对本地来源，无法独立证明远端站点身份。应同时保护和备份源分段、源游标、目标库和目标卷。

每次先登记唯一待发布卷，再写入私有暂存文件，最后以无覆盖方式发布为 `sahara-00000001.jsonl` 等文件，回读校验后提交进度。异常退出后用相同参数重跑。目标尚未出现时从原始 ECS 重建，已出现且逐字节匹配时仅完成提交。若已提交卷缺失、摘要不符、混入额外文件或源前缀变化，写入会停止。保留现场并从可信备份恢复完整目录，不要手改游标、截断文件或删除数据库。

## 更换已满的目录

1. 停止旧目标的写进程，查询 `wazuh-status`。旧目标必须至少有一个已提交卷且无待发布卷。有待发布卷时先补足空间和配额，再按原参数完成恢复。保留旧目录供核对。
2. 为采集器安排新的独立目录。确认控制状态和 ECS 路径没有改变，执行一次交接。

```text
sahara siem wazuh --site sahara-local --directory private/ecs --output private/wazuh-b --continue-from private/wazuh-a
sahara siem wazuh-status --site sahara-local --directory private/ecs --output private/wazuh-b
```

3. 校对新目录的 `prior_events` 与旧目录的 `prior_events + committed_events`。后续仅指向新目录运行，去掉 `--continue-from`。交接会核对旧卷、绑定和源摘要链，继承关联密钥并从下一行续写。它不会关闭旧进程或证明旧卷已采集。两个目录各自从文件序号 1 开始。
4. 源和交接点不匹配时禁止接续。不要重启旧目录写进程，也不要把已有目标改绑至另一个站点。未使用交接参数的新目录会从头处理全部可见源事件并产生新的关联值。
