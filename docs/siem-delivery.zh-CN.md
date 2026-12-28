# 增量导出脱敏事件

`sahara siem pull` 从授权控制中心的 [SIEM 事件流](siem-export.md) 拉取已脱敏的事件，保存为本机受限的 NDJSON 分段。此命令只向指定控制中心发起只读 GET 请求。Elastic 和 Splunk 选项只生成离线文件。需要交付时另行执行 [HTTPS 接收端命令](siem-receivers.zh-CN.md)。文件写入成功无法证明外部平台已接收或处理数据。

## 首次使用

如需接入本机 Wazuh 采集器，使用默认的 ECS 格式，再按 [Wazuh 文件连接器](siem-wazuh.zh-CN.md) 操作。它只读取本机已校验的 ECS 分段，不需要第二份服务令牌。

使用独立的 [siem 服务账号](service-accounts.zh-CN.md)。先准备仅服务用户可访问的 `private` 目录。Linux 和 macOS 使用目录权限 0700 和文件权限 0600。Windows 限制为当前账户、SYSTEM 和本机管理员。令牌文件放在导出目录之外。下面假定本机站点为 `sahara-local`，控制端口为 9000。实际地址以该站点为准。

```text
sahara service-account issue --site sahara-local --id export-01 --role siem --ttl 168h --output private/export-01.token
sahara siem pull --url http://127.0.0.1:9000 --token-file private/export-01.token --directory private/ecs
sahara siem status --directory private/ecs
```

首次使用空目录或尚未创建的目录。导出器会创建私有目录和 `siem-export.db`。目录绑定控制中心地址及输出格式，后续操作继续指定原地址和格式。同一地址切换成另一个站点时应另建目录。建议为每个目录保留一个采集进程。目录需要支持 SQLite 锁和同卷硬链接。

所有 SIEM 子命令拒绝重复指定同一参数。选错参数时只返回固定诊断，避免把误填的凭据值写入终端日志。可以用对应子命令的 `--help` 查看可用参数。

- `--url` 只能包含协议、主机和可选端口。明文 HTTP 只接受数字回环地址，如 `127.0.0.1` 或 `[::1]`。远程地址必须使用 HTTPS，最低 TLS 1.2 并验证系统信任链和主机名。无跳转、无环境代理、无跳过证书检查选项。
- `--token-file` 仅接受符合本项目服务账号格式的私有 `.token` 文件。每次请求重新读取。不要使用管理员令牌，也不要将凭据放入命令行或 URL。轮换时先签发新账号和新文件，停止原进程，携新文件沿用同一导出目录，确认接续后撤销旧账号。
- `siem status` 只读本地台账和文件，无需令牌。可在停止采集后或另一终端执行。它检查每个已发布段的 SHA-256、事件计数、游标连续性和目录内是否混入额外文件。检查成本随现有导出量增长。

## 选择文件格式

每个 `part-*.ndjson` 文件由一个或多个以换行结尾的 JSON 对象组成。命令会重新检查版本、序号、受限枚举和标识符，按已知字段重新编码，忽略未知可选字段。每个目录只能使用一种格式。

| `--format` | 文件内容 |
| --- | --- |
| `ecs`（默认） | 每条事件一行，保留现有 ECS 与 `sahara.*` 扩展。 |
| `elastic` | 每条事件两行，先写 `index` 操作及 `_index=sahara-events`、`_id=event.id`，再写 ECS 文档。格式依据 [Elasticsearch Bulk API](https://www.elastic.co/docs/api/elasticsearch/operation/operation-bulk)。 |
| `splunk` | 每行一个 HEC JSON 对象，`time` 为带毫秒的 Unix 秒，`source=sahara`，`sourcetype=sahara:ecs`，`event` 为 ECS 文档。格式依据 [Splunk HEC 事件格式](https://help.splunk.com/en/splunk-enterprise/get-data-in/collect-http-event-data/format-events-for-http-event-collector)。 |

```text
sahara siem pull --url http://127.0.0.1:9000 --token-file private/export-01.token --format elastic --directory private/elastic
sahara siem pull --url http://127.0.0.1:9000 --token-file private/export-01.token --format splunk --directory private/splunk
```

本机去重范围是单一目录，主键为稳定的 `event.id`。首次接收的版本保留不变。恢复后同一事件的任务上下文可能变化，重复 ID 不覆盖旧文件。下游应按站点隔离索引，并自行保存处理进度和去重键。重复导入 HEC 文件可能在下游产生重复事件。索引映射、平台接收许可、错误回执和生产吞吐需要另行验收。

## 分批执行与持续运行

| 参数 | 默认值与范围 |
| --- | --- |
| `--limit` | 每页 200 条，范围 1 至 500。单页 HTTP 响应上限 4 MiB。 |
| `--max-pages` | 每批最多 100 页，范围 1 至 100000。收到 `page_limit` 后用原命令继续。 |
| `--follow` | 持续运行，不能与显式 `--max-pages` 同用。追平后按 `--interval` 等待，默认 5s，范围 1s 至 1h。按 Ctrl+C 结束。 |
| `--rate` | 每进程每分钟最多 60 次请求，范围 1 至 120。重试和检查流 ID 的请求同样计入。 |
| `--retries` | 每页最多额外重试 3 次，范围 0 至 8。连接异常、读取中断、408、429 和 5xx 使用指数退避。有效的 `Retry-After` 可延长等待，超过一小时则停止本次拉取。401 与其他永久错误需先修正。 |
| `--max-bytes` | 每目录文件段总量默认 1073741824 字节。达到限制时拒绝整页且不推进游标。台账、索引和临时文件另占空间，需保留磁盘余量。单段上限 8 MiB。 |

```text
sahara siem pull --url http://127.0.0.1:9000 --token-file private/export-01.token --directory private/ecs --follow --interval 15s --rate 30
```

退出时输出一份 JSON 报告。`state=caught_up` 表示本次已追平中心返回的快照，`page_limit` 表示仍有更多页，`stopped` 表示已响应取消。`cursor` 与 `high_watermark` 分别代表已确认游标与最近提交页的上限。`local_segments`、`local_bytes`、`local_events`、`duplicates` 为本目录累计统计。`requests_this_run` 和 `retries_this_run` 仅计本次运行。离线检查正常时返回 `verified_local`。

## 出现缺口或恢复后的新流

1. 收到 `state=gap` 时，检查 `proposed_gap` 中的流 ID、游标和缺失序号区间。即使事件数组为空，也可能出现缺口。先查看中心留存策略、历史备份与其他归档。确认接受这组缺失范围后，在原命令中添加 `--accept-gap`，值取自本次 JSON 中的 `gap_approval`。摘要限定中心地址、流和具体区间。区间变化或出现下一组缺口时需要重新核对。
2. 收到 `state=stream_change` 时，先确认这是原站点恢复后的流，核对恢复记录和 `proposed_stream_id`。确认后在原命令中添加 `--accept-stream` 及这个 UUID。导出器从新流的 0 游标重读，用既有事件 ID 去重。若首个新页同时缺失数据，还需同时指定本页的 `--accept-gap`。同一流的上限倒退将停止拉取，需检查中心状态。
3. 上述确认仅用于本次对应的变更。确认缺口不会补造事件。`unavailable_sequences` 是历次已接受缺失序号的累计量，`last_accepted_gap` 给出最近一次范围和确认时间，`stream_changes` 给出变更次数。所有已确认页的流 ID、起止游标、缺口范围和时间保存在本地台账 `pages` 表。控制中心沿用既有服务账号导出审计。

## 崩溃恢复与移动目录

每页先将新事件 ID 和确切待发布内容写入本地事务，再把完整分段以独占方式发布，核对摘要后才确认新游标。仅包含重复项或已授权缺口的页可以推进游标而不生成文件，因此段号允许不连续。中断后沿用原命令即可。若已存在同名段且摘要一致，会接续确认。内容不一致时会停止并保留原文件。离线状态 `pending` 表示仍有未完成的发布，检查命令本身不会写入。

不要单独移除段文件或台账来释放空间。先停止进程，保留原目录的受限备份，再将整个目录复制到容量充足的本地卷，运行 `siem status` 并核对计数后继续。若遇权限变化、损坏或多余文件，停止使用该目录并核对完整备份。摘要用于发现损坏，无法抵御有权同时修改台账和文件的本地管理员。命令没有自动清理已发布段的机制。

## 本机复验

```sh
go test -count=1 ./internal/siemexport
go test -count=1 -run 'SIEM|ServiceAccount' ./internal/app ./internal/store
```

测试使用本机控制中心、合成记录及临时服务账号，覆盖签发和撤销、分页、流变化、空页缺口、文件损坏、重复发布、连接中断、限流退避、停止以及三种离线格式。交付用例另用本机 TLS 仿真接收端，没有向外部 SIEM 平台发送测试内容。
