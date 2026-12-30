# 可选的 SIEM 接收端交付

[脱敏分段导出](siem-delivery.zh-CN.md)和交付分别执行。只有带 HTTPS 接收端参数的 `sahara siem deliver` 才会发送已发布的事件。首次交付前先确认导出目录、数据范围、接收端、索引隔离和站点授权。命令会从目录最早的未交付记录开始，后续按本地台账续传。

## 1. 检查本地数据与凭据

```text
sahara siem status --directory private/elastic
sahara siem delivery-status --directory private/elastic
```

两个检查命令均不发起网络请求。首次使用时交付状态为 `not_configured`。仅允许 `--format elastic` 或 `--format splunk` 产生的私有目录。若有 `pending_publication`，先用原 `siem pull` 命令完成分段发布。不要同时在多个目录副本上执行交付。

目录内 `siem-export.db` 会增加接收端绑定、按事件记录的交付状态和结果历史。导出数据与投递台账应一起受限、备份和恢复。首次交付时，目录绑定 HTTPS 地址摘要。绑定后不能改成其他接收端。同一台服务迁移 IP 时要核对 TLS 证书与目标站点。若使用另一个导出目录，旧目录的接收记录不会自动继承。

接收端凭据文件和自定义信任文件都放在导出目录之外，文件和所在目录都须为私有。不得用中心的服务账号或管理员凭据代替。

| 平台 | `--credential-file` 需要的内容 |
| --- | --- |
| Elastic | 私有 `.token` 文件只包含单行 API Key 的 `encoded` 值。使用专门用于写入 `sahara-events` 的最小权限身份。凭据格式见 [Elasticsearch API Key](https://www.elastic.co/docs/api/doc/elasticsearch/v8/operation/operation-security-create-api-key)。 |
| Splunk Enterprise | 私有 `.token` 文件只包含单行 HEC 令牌，采用标准 UUID 格式。要求启用 Indexer Acknowledgment。必须为此来源选择允许写入的索引和适用的解析规则。参见 [Splunk HEC 回执](https://help.splunk.com/en/splunk-enterprise/get-started/get-data-in/10.0/get-data-with-http-event-collector/about-http-event-collector-indexer-acknowledgment)。 |

## 2. 执行一个受限批次

以下命令以本机 TLS 接收端为例。准备好经过授权的实际接收端及证书后再执行。首次可用 `--max-requests 1` 限制为一次 HTTP 请求。Elastic 单次请求可能包含多条记录。

```text
sahara siem deliver --directory private/elastic --url https://127.0.0.1:9200 --credential-file private/elastic.token --ca-file private/elastic-ca.pem --max-requests 1
sahara siem deliver --directory private/splunk --url https://127.0.0.1:8088 --credential-file private/splunk.token --ca-file private/splunk-ca.pem --max-requests 1
```

- `--url` 只允许 HTTPS 源地址，不含路径、查询参数、用户信息或片段。使用域名时还必须用 `--receiver-ip` 指定实际连接的 IP。TLS 仍按原域名校验证书。数字地址要求证书匹配接收端 IP。使用 TLS 1.2 或以上版本，不跟随跳转，也不读取环境代理。
- 默认信任系统证书。可选的 `--ca-file` 用私有 `.pem` 文件指定本次请求专用信任根。不要放入私钥。使用相同地址时仍须核对接收端 IP 和信任文件。
- `--rate` 默认每分钟 60 次，范围 1 至 120。每次写入和回执查询都消耗一个请求。每目录下一次可请求时间存入台账。`--max-requests` 默认 10，范围 1 至 1000。
- 仅对接收端明确表示暂时拒绝的写入自动重试。等待按指数增加，遵守最长一小时的有效 `Retry-After`。每条记录最多尝试写入 5 次。若下次可用时间超过 3 秒或达到本轮请求数上限，命令会退出，稍后重复原命令继续。服务没有后台自动发送任务。

## 3. 核对回执

`siem delivery-status --directory DIR` 输出本地累计计数。命令退出码为零时仍应检查 `state`。例如 `pending` 表示仍有待处理条目。最新一次接收端确认见 `last_receipt`。台账不记录认证串或对方返回的自由文本。HEC 的通道和凭据绑定摘要用于避免用新令牌查询旧接收请求。

| 字段 | 含义 |
| --- | --- |
| `local_events`、`not_scheduled` | 已发布的总事件数、尚未纳入交付队列的事件数 |
| `ready`、`sending`、`retry` | 待发送、请求进行中、等待明确拒绝后的重试 |
| `awaiting_ack` | 已取得 HEC 回执编号，尚未拿到肯定的确认 |
| `receiver_confirmed` | 收到符合协议的逐项成功响应或 HEC 肯定回执的事件数 |
| `manually_confirmed` | 操作员核实后人工确认的事件数，与协议确认分列 |
| `failed`、`review` | 已明确失败或重试耗尽的事件数、处理结果不明确的事件数 |
| `next_attempt_ms` | 下一次请求或当前占用到期的 Unix 毫秒时间戳。人工复核阻塞时还需先处理复核项。 |
| `first_unresolved` | 按时间列出前 20 条失败、待复核或待查询回执的条目。包含页号、页内事件位置、固定原因码与单次复核编号。 |

**Elastic Bulk** 使用 `POST /_bulk`，同一页每批最多 100 条。目标索引固定为 `sahara-events`，文档 `_id` 使用稳定的 `event.id`。请为不同站点隔离索引空间。此模式要求返回相同的具体索引名，不支持改写索引名的管道或滚动别名。逐项核对操作、位置、ID、状态和写入结果。已确认项不再发送。单项 429 或 503 可退避后重试，其他明确失败项单独保留。若应答缺项、顺序错误、分片失败或传输结果未知，进入人工复核。协议依据见 [Elasticsearch Bulk](https://www.elastic.co/docs/api/elasticsearch/operation/operation-bulk)。

**Splunk HEC** 每次只向 `/services/collector/event` 写入一个事件。接收端给出 `ackId` 后，后续只在同一通道请求 `/services/collector/ack`。返回 `false` 可能表示尚未处理或状态已过期。收到编号后的 5 分钟内最多查询 6 次，仍不明确则转人工复核。没有回执编号、写入后断线或回执丢失时不会自动重发事件。HEC 的肯定回执反映复制状态，无法保证解析后可搜索。具体语义见 [Splunk Indexer Acknowledgment](https://help.splunk.com/en/splunk-enterprise/get-started/get-data-in/10.0/get-data-with-http-event-collector/about-http-event-collector-indexer-acknowledgment)。不支持回执的 HEC 服务不适合此模式。

同一 HEC 通道再次返回已用过的编号时，后一次投递转入 `ack_reused` 人工复核。系统不会用第一次投递的肯定回执来确认后一次。升级旧台账时，旧版历史缺少通道信息，首次升级会保守地保留全部历史编号。更换接收身份并通过原有未决检查后，编号改按新通道独立计算。

## 4. 中断与复核

每次操作在联网前先持久标记为发送中。若进程在写入前后异常退出，已占用的记录保留 120 秒。到期后，写入结果未知的事件进入复核。未完成的 HEC 回执查询可以继续查询。调用时如果遇到认证错误、结果未知或另一进程占用，应先检查本机状态，避免开启并行发送。

1. 根据 `first_unresolved` 的 `page` 和 `position` 找到对应 `part-*.ndjson`。位置从 1 开始，Elastic 每项占两行。按事件 ID 在接收端核对目标索引、文档内容和接收记录。确认是否需要修复权限、格式、容量或证书。
2. 若仍可查询 HEC 回执，优先携原凭据重复交付命令继续查询。换令牌前应处理完旧通道的未决条目。若旧令牌已不可用，按接收端的独立记录人工核对。
3. 仅在独立核实后，使用该条目的 `review_id` 二选一。接收端已处理时用 `received`。确认未处理且已解决故障时用 `retry`。无法确定时继续保留，人工误判可能引起重复写入。

```text
sahara siem deliver --directory private/splunk --review-id REVIEW_UUID --decision received
sahara siem deliver --directory private/elastic --review-id REVIEW_UUID --decision retry
```

复核命令只写本地决定，仅接受 `--directory`、非空 `--review-id` 和 `--decision`。同时传入接收端、凭据或其他交付参数均会拒绝，包括传入空值。编号使用后失效。`retry` 将记录放回队列，需另行调用带 HTTPS 参数的命令才会传输。新状态与历史回执保存在本地 `delivery_jobs` 和 `delivery_history`。确认计数不代表下游告警已触发，也无法跨台账恢复保证绝无重复。恢复旧备份前请对照接收端记录。

## 验证范围

```sh
go test -count=1 ./internal/siemexport
go test -count=1 -run SIEM ./internal/app
```

本机受控 TLS 用例覆盖 Elastic 混合成功和失败、明确限流、HEC 首次回执及后续查询、重启续传、拒绝错误凭据格式和证书、跳转、断线、无回执、人工决定及命令入口。测试未向外部系统发送数据。实际平台版本、代理、授权配置、接收端吞吐、查询可用性及高可用切换仍需在授权部署环境验收。

另有 `Elastic Receiver Contract` 独立CI，仅在接收端、测试脚本或相应正式接口变更时触发，也可人工触发。它使用固定官方镜像摘要的 [Elasticsearch 8.19.27](https://www.elastic.co/guide/en/elasticsearch/reference/8.19/release-notes-8.19.27.html)，仅绑定临时环境本机回环 HTTPS，通过独立CA及具体索引最小写权限API Key。实际正常中心接纳的三条脱敏记录经原 `siem pull/deliver` 入口进入真实索引，测试对一个确定记录实施隔离索引的明确拒绝，独立查询先核对两条文档、再经单项人工复核重试并核对最终三条原始文档及重复请求数。该验收对应实际执行的远端作业及其工件，默认本机单元测试不会连接接收端。
