# 多中心只读巡检

在一台受信任的运维机上运行 `sites-status`，一次并发检查 1 至 16 个已获授权的控制中心。每个中心使用自己的 [monitor 服务账号](service-accounts.zh-CN.md)。命令只访问固定健康接口，不读取事件或证据，不修改策略，不发起故障切换。各中心仍有各自的身份、存储、备份和时钟。

## 准备凭据

1. 在各自的控制中心主机上，使用该中心的服务身份和原配置，分别签发独立的短期账号。以下命令以北区独立中心为例。若用 `setup` 创建了启用 HTTPS 的本地站点，可改用 `--site DIR`，仍受站点回环地址约束。

   ```text
   sahara service-account issue --state-dir DIR --id read-north --role monitor --ttl 720h --output private/north.token
   ```

2. 按组织认可的保密通道将令牌文件交给巡检机。经独立渠道核对各中心的 TLS 根证书，存为单张自签名 CA 的纯 PEM 文件，最大 32 KiB。服务端负责提供叶证书和所需中间证书。每个中心只信任对应文件，不回退到操作系统证书库。巡检机无需中心管理员令牌、数据库、审计密钥或 TLS 私钥。
3. 在巡检机的私有本地目录里保存配置、令牌和根证书。目录应在各站点、数据库、设备安装目录及批量注册目录之外。Unix 建议目录权限 `0700`，文件 `0600`。Windows 使用仅运维身份及必要系统管理身份可读写的目录和文件。输入文件须是单链接普通文件，避免使用共享盘、同步盘或链接。运维人员应同时保护这些文件及其上级目录，未经核对不要接收或替换整套配置。

## 配置与运行

将以下示例保存为 UTF-8 的 `private/ops.sites.json`。示例使用文档专用地址和保留域名。部署时逐项替换为经过授权和核对的值。

```json
{
  "format": "sahara-sites-v1",
  "sites": [
    {
      "alias": "north",
      "origin": "https://north.example.invalid:8443",
      "address": "192.0.2.10",
      "ca_file": "north.pem",
      "account": "read-north",
      "token_file": "north.token",
      "timeout_seconds": 5
    },
    {
      "alias": "south",
      "origin": "https://south.example.invalid",
      "address": "198.51.100.20",
      "ca_file": "south.pem",
      "account": "read-south",
      "token_file": "south.token",
      "timeout_seconds": 8
    }
  ]
}
```

- 所有字段必填。配置最大 64 KiB，不接受重复、未知或大小写不同的字段。`alias` 和 `account` 长 1 至 32 字符，以小写字母开头，其余可含小写字母、数字及连字符。只用无敏感含义的别名，避免使用人员、组织或节点名称。别名不得与任一账号 ID 相同。
- `origin` 必须是小写、规范 HTTPS 源，可带端口，默认 443。禁止路径、尾斜杠、账号、参数或片段。`address` 为固定 IPv4 或 IPv6 连接地址，不加端口或方括号。连接不查询 DNS，不使用代理，不跟随跳转。TLS 校验证书链及 `origin` 的主机名或 IP。IP 形式的源必须与 `address` 一致，`localhost` 只能连回环地址。
- `ca_file` 和 `token_file` 只填同目录的简单文件名，分别以 `.pem` 和 `.token` 结尾。`account` 必须与令牌中的 ID 一致。各中心的别名、规范化源、令牌文件名和有效令牌内容必须分别唯一。请勿把令牌写入配置、命令行或日志。
- `timeout_seconds` 取 1 至 20 的整数，每站独立计时，包括连接、TLS、响应头和读取正文。命令并发检查各站一次，按原始配置顺序显示。单站失联、证书或令牌不可用不影响其他站。
- 若中心经过反向代理，代理必须透明传递身份请求头和对应响应头，禁用缓存及响应压缩。中心和代理均应禁止记录授权令牌。只允许受信网络访问该管理入口。

```text
sahara sites-status --config private/ops.sites.json
sahara sites-status --config private/ops.sites.json --json --html private/shift-01.html
```

默认打印每站的中文状态、耗时和原因。`--json` 将标准输出换为 `sahara-sites-report-v1`，可与 `--html` 同用。HTML 文件须在已有私有目录中且尚不存在，写入前后会复核所选父目录身份和范围。可离线打开或打印，页面不执行脚本、不加载远程资源、不自动刷新。文本、JSON 和 HTML 都只输出别名和预定义读数或原因，不转发中心域名、IP、账号、令牌、目录、节点明细、证书内容或错误正文。保存报告仍需限制访问，容量、时间、故障分布也属于运行信息。重定向 JSON 时由调用方保护目标文件。

**退出状态**　仅所有中心均正常时返回零。若某站需关注、发生严重问题或无法核验，命令先输出有效报告再返回非零。结构错误、目标文件已存在、取消或写入失败也会返回非零，此时不能假设报告可用。自动化消费时同时检查退出状态、完整 JSON、`format`、`generated_at`、中心数量和预期的别名集合。不要将缺少报告解释为没有异常。

## 判读和处置

| 状态 | 条件与处理 |
| --- | --- |
| `ok` 正常 | 本次新鲜读数未触发下列条件。仍需按站点复核业务功能、数据完整性和恢复演练。 |
| `warning` 关注 | 事件配额使用率达到 80%，有离线或暂停节点、无采集角色、队列未报或过期、有待送达、通知死信或撤回失败。也包括 TLS 叶证书剩余不超过 14 天、中心试恢复未确认或已超过 7 天、已启用归档先行且需人工清理。 |
| `critical` 严重 | 存储未就绪、可用空间低于中心阈值、已配置的副本未就绪，普通事件、Agent 事件或 SSH 生命周期任一总配额耗尽，或最新队列中有通道已满。按 `issues` 逐项处置。 |
| `unknown` 未核验 | 身份、连接、证书、时效或响应核验失败，或中心运行查询失败。保留已独立核实的存储故障时，`critical` 优先，其次是 `unknown`，最后是 `warning`。 |

- 每站只发 `GET /api/v1/health`，要求 `X-Sahara-Service-Role: monitor`。新版中心仅在监控账号授权成功时返回同名确认头，显式角色请求不会回退到人员或管理员身份。无此请求头的既有调用继续使用原授权方式。`role_unconfirmed` 常见于旧中心或代理剥离响应头，需核对升级与转发设置，禁止改用管理员令牌。`authorization_denied` 请核对账号角色、期限和撤销状态。轮换时先签发新 ID，验证新配置，再撤销旧账号。
- `checked_at` 为中心采样的 Unix 秒，`generated_at` 为巡检机生成报告的 UTC 时间。采样比本机早超过 120 秒或晚超过 30 秒即标记 `stale_sample`。检查双方时钟及代理缓存。`invalid_response` 包括核心字段缺失、计数矛盾、重复 JSON 键、压缩响应及超出 1 MiB 的正文。核对中心版本和规模，必要时回到单站诊断。
- `snapshot` 无法核验时为 `null`。若仅运行查询失败，`readings` 为 `null`，仍可看到本次存储和试恢复状态。`storage_ready` 仅覆盖中心存储检查。三类配额均为中心总量，不能排除某个节点已达到自己的限制。节点可同时处于离线和暂停状态，两个数不能相加当成去重节点数。
- 每个未撤销节点期望 HTTP、SSH 两个采集角色。当前中心把收到满 90 秒的上报视为过期。`pending_observed` 和 `full_lanes` 只汇总新鲜样本里的普通与生命周期通道，无新鲜样本时均为 `null`。只启用一个角色的部署也会提示另一角色缺报。前端证书有效期取实际 TLS 连接看到的叶证书，代理与中心之间的链路需另行检查。
- `backup_verified_at` 反映中心上一次有受信记录的试恢复，不能证明当天备份存在或整站可以切换。按[健康运维](health-operations.zh-CN.md)、[检查点与试恢复](checkpoints.zh-CN.md)和[存储留存](storage-operations.zh-CN.md)回到受影响中心核实。`archive_required` 是归档先行的人工维护提醒，不代表归档失败。

## 保存多次巡检和离线对照

当班只看一次状态，使用上面的 `sites-status`。需要对照几个时段的空间、配额、积压和恢复情况，使用 `sites-history`。两者共用相同的授权、证书和固定地址检查。旧 `sites-status --json` 文件缺少历史核验所需的数据，不能直接转成历史记录。

### 开始一轮巡检

先准备 `private` 和单独保管密钥的 `custody` 两个已有私有目录，确保本机文件系统支持文件锁和同目录硬链接。下面按 15 分钟一个时段、最多 96 个时段示例。只在已获授权的配置上执行。

```text
sahara sites-history init --config private/ops.sites.json --history private/shift-a --key custody/shift-a.sites-history.key --every 15m --slots 96
sahara sites-history sample --config private/ops.sites.json --history private/shift-a --key custody/shift-a.sites-history.key --json
```

1. `init` 离线校验本地配置、CA 和令牌文件，新建专用历史目录和一个 `*.sites-history.key` 密钥，拒绝已有目标。它无法确认账号仍有效，也不会开始采样。请在首个时段内执行一次 `sample`。
2. `sample` 只采一次，每站限一次健康请求。需要后续观测时，在下一个时段手动再次执行同一命令。没有驻留进程、补采、系统定时任务或重试循环。一个中心超时、失去授权或本地凭据文件不可用，其他站的结果仍会保存。已保存的未知状态也占用本时段，不允许替换。
3. `--every` 为 1 分钟至 24 小时之间的整分钟，`--slots` 取 2 至 1008，默认 168。以建账的 UTC 秒为起点，按固定秒数分段，序号从 1 开始。每段含起点、不含终点，按开始采样时刻归属，即使采样跨过分界也只占原时段。跨时区或夏令时不会延长时段。采样请求的起止窗口超过 30 秒、时钟倒退、目录被占用或本地记录无法核验时，不能认定本次写入成功。实际落盘和完整性复核还需本机文件读写时间。
4. 计划绑定整个别名集合、各站的 HTTPS 主机和端口、固定连接地址及根证书文件内容。可以调整列表顺序、超时，或按上文轮换监控身份。可用的新根证书即使只重新排版也需要另建计划。站点增减、改名或更换地址应保留旧轮次，核对授权与证书后用全新的目录和密钥开始下一轮。切勿在历史目录内另存报告、其他计划、密钥或备注。

### 离线查看

`report` 仅需历史目录和配套密钥，不读取站点配置或令牌，不访问中心。以下命令分别查看近期变化、导出静态页面及 JSON、回看已结束的前 8 个时段。最后一条需等到第 8 段结束或已有该段记录。

```text
sahara sites-history report --history private/shift-a --key custody/shift-a.sites-history.key
sahara sites-history report --history private/shift-a --key custody/shift-a.sites-history.key --last 24 --html private/shift-a-01.html --json
sahara sites-history report --history private/shift-a --key custody/shift-a.sites-history.key --last 8 --through 8 --language en
```

- `--last` 取 1 至 168，默认 24，按时段数计算，漏采也占位。`--through` 指定最后一个已结束或已采样的时段。默认到最近一个已结束或已采样时段。当前刚开始、尚未采样的时段单列在 `open_unsampled_slot`，不算作漏采。使用 `--through` 回看过去时，仍单列当前待采时段。`plan_closed` 表示整轮已经结束。
- 先核验整轮的目录、文件和顺序，再输出所选窗口。第一条可用读数只作窗口起点，不引用窗口外数据。文本显示末段实际状态，末段漏采时不会拿更早的读数填充。HTML 以从左到右的时间带和可横向滚动的明细表呈现。`--language zh|en` 切换文本和页面语言，默认中文，JSON 字段不变。`--html` 只接受历史目录外私有目录中的全新 `.html` 文件。
- `init --json` 或 `sample --json` 输出 `sahara-sites-history-receipt-v1` 回执，后者用 `recorded_slot` 确认已保存的时段。`report --json` 输出 `sahara-sites-history-report-v1`。`generated_at`、`history_start`、`history_end_exclusive` 使用 UTC 的 RFC 3339 时间。`interval_start`、`sample_start` 和 `snapshot.checked_at` 分别为该时段起点、实际采样起点和中心检查时间，以 Unix 秒计。`missing_slots` 是窗口内已结束却没有记录的时段序号。`unknown` 统计该站确实尝试观测但无法核验的次数。
- `sample` 保存后只要某站非正常、版本未确认或完整队列范围不可核对，先输出回执，再返回非零。`report` 仅在所选窗口至少有两个时段、所有中心均正常、无漏采且相邻读数都可比时返回零。其他有效报告标记 `needs_review: true` 并返回非零。某次故障已恢复仍会提示复核该段历史。写入、参数、锁或完整性错误也会返回非零。先核对是否有完整回执或报告，不能仅凭退出状态决定重复采样或宣告在线。

### 读懂变化量

| 页面或 JSON | 可以据此判断的内容 |
| --- | --- |
| `missing`、`unverified` | 前者没有这次巡检，后者有巡检但站点状态无法核验。随后重新取得读数时显示 `after_gap` 或 `after_unknown`，不跨过空白计算差值或恢复。 |
| `version_unknown`、`version_changed` | 缺少版本或数据库架构声明、两次声明不同，均只看单点。新版控制中心仅对明确选择 monitor 角色且已授权的健康请求增加 `X-Sahara-Control-Version` 和 `X-Sahara-Control-Schema`，并禁止缓存。旧中心两者均省略时仍可读单点。只收到其中一个、重复或与已有试点字段矛盾时，当前读数不可核验。版本是服务声明，无法据此确认程序摘要相同。 |
| `limited` 与 `limits` | 存储阈值、副本或配额变化，队列缺报、采集范围变化或心跳可能重复时，只计算仍可比字段。空值及页面的破折号均不表示 0。中心时间戳没有超过该站此前已核验的最新时间，会以 `stale_sample` 记录为未知。 |
| `change` | 当前减相邻上次。磁盘为卷剩余字节，事件为留存条数，含普通事件、Agent 和 SSH 生命周期。清理、其他程序写盘或卷更换都可能改变差值。无法直接换算成写入速率、丢失量或剩余天数。 |
| `change.pending`、`change.full_lanes` | 仅在 HTTP 和 SSH 角色均齐全、心跳新鲜、汇总可核对、采集范围及通道容量一致，且本次最早心跳晚于上次最晚心跳时比较。中心如提供节点登记版本也一并核对。未启用试点计数等导致缺少登记版本时，无法识别同名设备被重新登记。积压减少不能证明全部送达。 |
| `observed_clear`、`change.storage: ready_again` | 前者指相邻可比读数从关注或严重转为正常。后者只指已知相同存储判定条件下从未就绪变为就绪，其他问题可能仍存在。均无法证明停机起止时刻、恢复用时、拒收数量、备份可恢复性或多中心切换能力。 |

例如第 1 段队列积压 8 条，第 2 段少一个采集角色，第 3 段读到 0。报告会保留这些单点，但不会把跨段变化写成已送达 8 条。遇到 `authorization_denied` 先检查凭据，遇到漏采先核对巡检记录和时间，确认具体中心故障后再回到单站排查。

### 保管和中断处理

- 历史目录只允许 `plan.sites-history.json` 和按时段编号的 `*.sites-history.json`，每个文件最大 64 KiB。文件保留脱敏读数、版本、时间和本地核验标签，不保存原始响应、节点名、账号令牌、证书、连接地址或路径。HMAC-SHA256 串联各次记录。密钥在历史目录之外保管，历史和导出的 HTML、JSON 仍为明文，均需限制访问。导出的报告供查阅，复核时以原始历史目录和独立保管的密钥重算。
- 写入时使用独占锁，查看时使用共享锁。在接受采样及报告前复核目录身份、认证计划和已验证的历史文件，写入后再次复核，发现锁外编辑或文件变化则返回待核验错误。遇到占用先等待当前调用结束。采样被中断或写入结果不确定时，保留全部文件并运行 `report`。若对应序号已经存在则不重试。如果核验通过、该时段仍开放且尚未记录，可再执行一次 `sample`。若出现残留临时文件、密钥不匹配、目录核验失败或时钟异常，先隔离副本、核对来源与时钟，不删改旧文件。无法确认时另开一轮，注明观察空白。
- 本地密钥不能防止持钥者改写记录，也无法证明历史末尾没有被截短或整套目录没有随主机一起回退。保留独立的受控副本，按组织要求保管或归档。需要独立签收、30 天覆盖和拒收核验时，使用[现场试点验收](pilot-acceptance.zh-CN.md)。本工具不自动归档、清理、续期、切换或修复任何站点。

### English quick start

Use the private `*.sites.json` monitor profile described above. Prepare separate private parent directories for records and the local key. The following example observes up to 24 hourly slots. Run `sample` manually once in each desired slot. Only that command contacts the registered HTTPS health endpoints.

```text
sahara sites-history init --config private/ops.sites.json --history private/day-a --key custody/day-a.sites-history.key --every 1h --slots 24 --language en
sahara sites-history sample --config private/ops.sites.json --history private/day-a --key custody/day-a.sites-history.key --language en
sahara sites-history report --history private/day-a --key custody/day-a.sites-history.key --language en --html private/day-a-01.html --json
```

Reports are offline. Use `--through N --last K` to review up to 168 slots ending at N. A successful write can still return a nonzero exit status when observations require review. Check the receipt and `needs_review` before retrying. Missing slots, unknown observations, changed versions and overlapping heartbeats do not establish a recovery. Keep the complete private directory and key separately. The records are authenticated locally but unencrypted. The local key cannot detect a full rollback or prove that trailing records were preserved. There is no scheduler, automatic failover or remote administration.

## 本地验收

```text
go test ./internal/app -run "^TestSites(Status|History)" -count=1
```

测试只用回环 TLS、隔离的临时中心和合成凭据。覆盖实际监控账号的签发和撤销、旧客户端兼容、角色与授权头歧义、超时、错误根证书、跳转、响应上限、部分缺失、全正常退出、目标目录身份变化及报告脱敏。历史测试还核对 HTTP 与 SSH 实际心跳、旧版响应、轮换与变更、漏采、并发、时钟回退、缩容、跨时段恢复、文件改动和缺失，以及采样准备期间锁外编辑计划或旧记录。设置 `SAHARA_UI_PYTHON` 指向安装 Playwright 的解释器，必要时通过 `SAHARA_UI_CHROMIUM` 指定浏览器，即会额外在离线浏览器中复核 1440、390 和 320 像素宽度的 HTML。
