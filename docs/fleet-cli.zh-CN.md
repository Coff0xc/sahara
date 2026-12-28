# 批量节点登记与核对

管理员可以在一个独立控制中心准备一批新节点，先核对每台设备的加密文件，再根据批次摘要确认启用。**准备成功时尚未登记节点。** 启用成功只表示中心已登记整个批次，设备是否已安装、启动并上报心跳还需分开核对。

## 使用前检查

- 控制中心以独立的 `sahara serve control` 运行。按[配置说明](configuration.md)直接设置 `TRAP_CONTROL_TLS_CERT` 和 `TRAP_CONTROL_TLS_KEY`，服务端提供完整的叶证书和所需中间证书。此流程不支持 setup 管理的本机站点、明文控制端或仅在代理处终止 TLS 的控制端。
- 使用一个准确的 `https://HOST[:PORT]`，域名用小写。不要带路径、末尾斜线、查询、片段或用户信息。证书必须覆盖该域名或 IP。控制端收到的 Host 和端口应与此地址完全一致。所有设备必须能经同一个地址访问该中心。下文使用保留示例域名 `hub.example.invalid`，请替换为自己管理的地址。
- 经可信渠道单独取得一个自签名根 CA 的 PEM 副本。它须在整个交付期内有效，限单张证书、最多 32 KiB，保存到 `private/root.pem`。管理命令仅信任该根，核对站点名称，忽略环境代理，拒绝所有跳转。各次调用使用同一份文件，连换行符也要保留。
- 将已获授权的控制中心管理员令牌单独保存为 `private/admin.token`，仅放单行令牌值，不含变量名、引号或 Bearer 前缀。接受 32 至 505 个非空白可打印 ASCII 字符，可带一个行尾。切勿把它放入计划、命令行、设备包或登记目录。命令只读取显式传入的令牌文件。
- 提前创建私有工作目录 `private`，位于独立控制状态、设备、其他批次和 setup 站点之外。Linux 和 macOS 用目录 0700、文件 0600，Windows 仅允许当前用户、SYSTEM 及本机管理员。文件使用本地单链接普通文件。准备前核对中心和设备时钟，预留审批、传送及安装时间。

## 1. 逐台准备设备公钥

在每台目标设备上分别生成独立身份。私钥始终保留在对应设备的私有目录中。通过可信渠道把输出的 `recipient` 公钥和预期节点 ID 交给管理员，逐台核对归属。

```text
sahara fleet keygen --key private/station-a.key
```

管理员将下列示例保存为私有的 `private/plan.json`，替换其中两个公钥占位符。文件采用 UTF-8 JSON，最多 96 KiB。只允许图示字段和大小写，不能写入 `origin`、`ca`、设备私钥、令牌或其他设置。

```json
{
  "format": "sahara-fleet-plan-v1",
  "minutes": 60,
  "nodes": [
    {"id": "station-a", "label": "测试节点甲", "recipient": "替换为设备甲的公钥"},
    {"id": "station-b", "label": "测试节点乙", "recipient": "替换为设备乙的公钥"}
  ]
}
```

交付期为 5 至 1440 整分钟。每批 1 至 20 台，中心已有节点也计入 `TRAP_MAX_NODES` 限额。ID 长 1 至 32 个字符，由小写英文字母、数字和连字符组成，首字符不能是连字符。标签为 1 至 64 个 UTF-8 字节，不含首尾空白及控制字符。批内 ID 和收件公钥均不可重复。已有 ID 不能用这一流程替换或轮换。

## 2. 准备、保存和核对

```text
sahara fleet prepare --origin https://hub.example.invalid:9000 --ca-file private/root.pem --token-file private/admin.token --plan private/plan.json --output private/batch-01
```

`--output` 必须是尚不存在的目录。中心检查可用容量并记录准备审计，但不会预留名额。管理命令核对生效时间、站点、根证书、节点数量、顺序、ID、标签、公钥及各文件摘要。命令在请求前固定所选父目录身份，写入时和回读后重新核实，目标位置发生变化会拒绝确认。它逐个写入 `node-<id>.fleet.age`，最后写入 `batch.fleet.json`。全部回读一致后，标准输出仅打印一个 64 位小写十六进制 SHA-256。

保留原始目录，单独保存打印出来的批次摘要并核对计划。可用系统工具复核文件。PowerShell 默认显示大写十六进制，确认启用时仍用准备命令最初输出的小写值。

```powershell
Get-FileHash -Algorithm SHA256 -LiteralPath private/batch-01/batch.fleet.json
Get-FileHash -Algorithm SHA256 -LiteralPath private/batch-01/node-station-a.fleet.age
```

**批次摘要**是 `batch.fleet.json` 整个文件的 SHA-256，用于管理员确认。**设备摘要**是单个 `.fleet.age` 文件的 SHA-256，应与清单中该 ID 的 `sha256` 一致，只用于该设备安装。不要编辑、重新排版或向批次目录添加其他文件。清单包含登记票据及全部密文，留在管理员一侧。

## 3. 确认启用并查询

先查状态。核对批次 ID、摘要、节点和交付时限。确认计划后，将下列 `BATCH_SHA256` 替换为已单独核实的批次摘要，再执行启用。

```text
sahara fleet status --origin https://hub.example.invalid:9000 --ca-file private/root.pem --token-file private/admin.token --directory private/batch-01
sahara fleet activate --origin https://hub.example.invalid:9000 --ca-file private/root.pem --token-file private/admin.token --directory private/batch-01 --confirm-sha256 BATCH_SHA256
```

两个命令都先核对本地清单和整套设备文件，再向指定控制中心提交同一批次。控制中心校验票据、准备审计和当前登记状态，启用时在一个事务中登记全部节点。每次状态查询也会留下审计。控制端开启后的相同批次重复确认不会生成新凭据。

成功返回 JSON，含 `batch_id`、`digest`、`state`、`created`、`expires` 和 `nodes`。时间为 Unix 秒。只有收到全部节点一致的 `active` 回执，启用命令才成功。状态命令可以正常返回其他结果，自动化应检查 `state`。

| 批次状态 | 含义和操作 |
| --- | --- |
| `prepared` | 节点未登记且当前允许启用。确认此前的独立摘要仍匹配。 |
| `active` | 整批原始登记有效。继续检查安装、设备状态和心跳。 |
| `expired` | 未登记且已超出有效时间范围。先检查时钟，再按需要准备新批次。 |
| `conflict` | 出现登记冲突、变更、撤销或可用容量不足。先核对中心节点列表和审计，不要继续分发旧包。 |

节点的 `state` 为 `unregistered`、`active`、`changed` 或 `revoked`，`version` 分别为 0、1、至少 1 或至少 2。控制中心原有登记即使在交付期结束后仍可保持有效，过期的设备包不能用于新安装。

## 4. 交付及恢复

每台设备仅取得与其 ID 对应的加密文件。通过独立可信渠道确认预期站点、ID 和单个设备摘要，按[设备安装与运维](fleet-device.zh-CN.md)完成安装和本机检查。管理员命令不连接设备，不代替设备启动服务。

| 异常 | 处理 |
| --- | --- |
| 准备时断线、磁盘不足或未打印摘要 | 仅准备不会启用节点。将残留文件私下保留，停止使用该目录。确认磁盘和权限后改用全新目录重新准备，旧票据仍需保密至过期。 |
| 启用时断线、回执丢失或输出中断 | 使用原目录执行 `status`。`active` 表示已经生效。`prepared` 时可在有效期内按原摘要再次确认。未知状态先核实，命令不会自动重复提交。 |
| 文件缺失、混入其他设备文件或摘要不一致 | 停止分发，保留现场。从受信备份恢复完整目录并比对原始批次摘要。不根据残缺文件猜测登记结果。 |
| TLS 校验失败或换根 | 检查时间、域名、端口、根证书字节及服务端证书链。不要关闭校验。若原根已经失效，改由控制中心本地记录和审计核对旧批次。 |
| HTTP 401、403、409、422 或 429 | 依次检查管理员授权、独立中心的原生 TLS 模式、ID 或容量冲突、批次及证书匹配、限流。启用结果不明时先查状态。 |

集成测试使用临时目录、一次性自签名 CA、本机回环 TLS 控制中心和合成设备。覆盖批量登记、错误输入、跨批次文件核对、回执丢失恢复、重复确认、登记变化以及本机安装与检查。尚未用真实跨设备网络、生产证书或外部平台验收。
