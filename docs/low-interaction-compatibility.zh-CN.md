# 低交互协议的兼容范围

Redis、MySQL、FTP、SMTP 是 HTTP 传感器内的四个可选 TCP 监听器。它们只返回本地固定的合成数据，不能用作真实数据库、缓存、文件或邮件服务。客户端请使用隔离的空配置，关闭自动登录、密码管理、默认凭据和消息投递。不要向这些端口发送真实口令或正文。

独立传感器另支持 [Telnet 和 v1 静态状态模板](status-template.zh-CN.md)，也可使用 [v2 多阶段模板](status-template-v2/README.zh-CN.md) 分连接浏览合成数据。这两个只读监听器不接收登录，使用相同的策略检查、共享连接预算和本机健康统计。

## 启用与升级

四个端口默认都是 0，表示关闭。沿用现有传感器配置，在需要的角色配置中分别设置 `TRAP_REDIS_PORT`、`TRAP_MYSQL_PORT`、`TRAP_FTP_PORT`、`TRAP_SMTP_PORT`。选择互不冲突的可用端口。无需启用所有协议。

- 原生 `sahara serve sensor` 的附加监听器随 HTTP 传感器的 `--host` 或 `SAHARA_BIND` 绑定，未指定时为 `127.0.0.1`。过去这些端口固定绑定全部网卡。既有部署如显式配置了通配地址，仍将遵循该地址。容器内的绑定范围和宿主机发布范围要分别核对。
- 启动时任一监听失败都会撤销本次已打开的附加端口。运行中的监听器意外失效会让该传感器退出并返回错误，运维系统应按进程退出处理。单个客户端断开不影响其他连接。
- 控制策略未就绪、过期、暂停、来源被阻止或连接频率超限时，不发送欢迎语。已建立连接也在处理下一条命令前重新检查策略。准备好控制平面且切到有效的观测模式后再做客户端验收。
- 本次变更取消 FTP 和 SMTP 的口令提示、认证解码及相关蜜标匹配。旧版依赖这些匹配的报表和规则需要调整。Redis 继续识别既有合成标记，不发送认证挑战。普通只读交互无需认证。

## 客户端契约

| 协议 | 可用操作 | 拒绝及边界 |
| --- | --- | --- |
| Redis | 行命令与 RESP 数组。支持 HELLO 2/3、PING、QUIT、CLIENT SETINFO 的库名和版本、INFO server、SELECT 0、DBSIZE 和下文的固定只读目录。原 `demo:status` 仍为 `ready` | 每连接最多一次独立 AUTH，只有有效的既有合成标记匹配时返回成功，权限始终只读。未匹配即结束会话。修改、其他数据库及未支持命令返回错误 |
| MySQL | 协议 4.1，用户名仅 `demo`，认证数据长度必须为零。连接可不选库或选择固定 `demo` 库，另有选库、探活、重置和关闭命令。固定文本查询可读取工单、工位两张合成表的目录、列定义、行数和有界分页，保留 SQL NULL 与空字符串的区别。完整范围见[MySQL 合成只读目录](mysql-compatibility.zh-CN.md) | 仅接受约定的无密码握手，不读取其他认证负载，不支持连接属性、TLS、认证切换、预处理或事务。非访客握手拒绝后断开。未选库、未知库和未支持命令分别返回相应的错误，按协议状态允许后续合法读取。没有通用 SQL 引擎 |
| FTP | 控制通道支持 FEAT、OPTS UTF8 ON、HELP、SYST、NOOP、QUIT、无路径参数的 STAT 和 REIN 会话重置。发送 `USER anonymous` 后直接返回 230，支持 TYPE A/I/L 8、MODE S、STRU F、ABOR、PWD、CWD、CDUP，目录仅有 `/` 和 `/public`，会话之间彼此独立 | 禁用 PASS 和其他账号。没有数据通道，不接受主动或被动传输，不提供目录列表、上传、下载或宿主机文件访问，REIN 不重置连接的时间和命令上限 |
| SMTP | HELO、EHLO、HELP、NOOP、RSET、QUIT。默认 EHLO 仅声明 HELP，独立传感器可额外启用 [STARTTLS](smtp-starttls.zh-CN.md) | 不宣告 AUTH。拒绝发件及收件操作。AUTH、DATA、BDAT 立即拒绝并结束会话，不切入认证或正文读取状态，不排队或转发邮件 |

FTP 未识别或格式错误的命令返回 500，已识别但未实现的命令返回 502，需要匿名会话的已知操作在登录前返回 530，客户端可根据响应继续正常协商。控制命令、命名参数及固定匿名用户名仅按 ASCII 规则匹配大小写，UTF-8 路径保留其原始字节。

FTP 路径按 RFC 2640 解码控制通道的转义，合法的路径数据与命令结束符分别处理。固定虚拟目录以外的路径返回 550，逻辑字节大小按 RFC 959 的十进制整数语法解析。

会话上限为所有附属协议合计 64 个。每条连接从建立起最多 8 秒、最多处理 32 条命令，达到任一上限即关闭。文本行须以 CRLF 结束、含结束符不超过 512 字节。RESP 数组最多 16 项，每个值最多 512 字节，整个请求最多 8192 字节。MySQL 单包负载最多 8192 字节，校验序号。畸形或超限帧结束连接，回复错误以协议状态及链路允许为限。仅 SMTP 可选 STARTTLS，切换前后共享时间和命令预算。

## Redis 合成队列

仅用于已授权的本机只读客户端兼容验证。独立传感器的 `TRAP_REDIS_PORT` 仍默认关闭。启用后数据库 0 固定提供六个键，旧版 `DBSIZE` 为 1，现返回 6。键与字段名区分大小写。所有值为固定的虚构业务数据，不随客户输入、磁盘状态、其他连接或真实设备变化。Web 入口启用 HTTPS 也不会为此独立端口启用 TLS。

| 键 | 类型与示例 | 只读操作 |
| --- | --- | --- |
| `demo:status` | 字符串 `ready` | GET、STRLEN、MGET |
| `demo:version` | 合成业务版本 `2.0.0`，与协议服务版本分开 | GET、STRLEN、MGET |
| `demo:summary` | 哈希。状态 ready，队列长度 3，容量 8，当前工位 press-01 | HGET、HMGET、HGETALL、HLEN、HEXISTS、HKEYS、HVALS |
| `demo:queue` | 列表。依次为 job-021、job-023、job-024 | LLEN、LINDEX、LRANGE |
| `demo:stations` | 集合。包含 press-01、press-02、press-03 | SCARD、SISMEMBER、SMEMBERS |
| `demo:priority` | 有序集合。按分值依次为 job-023（1）、job-021（2.5）、job-024（4） | ZCARD、ZSCORE、ZRANGE，可附 WITHSCORES |

### 核对一次只读任务

1. 用 HELLO 选择 RESP 2 或 3。在同一连接里读取状态，再核对 `demo:summary` 的 `jobs` 与列表长度、优先级集合大小均为 3。字段 `station` 的值应在工位集合内。列表顺序和分值顺序有意不同，两个序列中应有同样的三张合成工单。
2. LRANGE、ZRANGE 只接受十进制序号，区间两端均包含，负数从末尾计数。超出一端时截取可用范围，空区间返回空数组。LINDEX 超出范围返回空值。按键或字段批量读取时保留请求顺序、重复项及空位。
3. TYPE 返回类型，键不存在时为 `none`。EXISTS 对重复出现的已知键重复计数。TTL 和 PTTL 对持久键返回 -1，缺失键返回 -2。MGET 中的非字符串和缺失项均占一个空位。GET 读取列表会得到 WRONGTYPE，连接仍可继续读取。RESP 3 对空值、哈希、集合及分值使用对应的类型，RESP 2 使用空批量字符串、数组和文本分值。
4. SCAN 仅遍历以上固定目录。初始游标为 0，返回 0 表示完成。默认一页，COUNT 只接受 1 至 16，表示过滤前最多检查几个目录位置。例如 COUNT 为 2 时，依次返回游标 2、4、0。MATCH 可用精确名称或末尾单个星号的字面前缀，TYPE 可选表中五类。带过滤的空页仍可能有后续页。参数重复、超限或无效游标会拒绝，连接可继续使用。

每条 Redis 回复最多 2 KiB，仍受每连接 32 条命令和 8 秒限制。HELLO、客户端库元数据、错误命令及翻页都计入预算。不同连接各自协商协议版本，版本不支持时保持原协商结果。读操作只增加聚合运行计数，不写登录事件，不回显请求内容。无通用键空间、任意模式匹配、脚本、事务、写入或外部数据源。

## 观察与排障

启用附加协议时，传感器每分钟及退出时输出一次 `lure_stats`。进程内 `Server.Stats()` 返回各协议独立快照。同机访问 `GET /_sensor/healthz` 可见 `lure_protocols.listeners` 中按协议划分的统计。除 `Active` 表示当前会话数外，其余计数均从本次启动累计。

| 字段 | 含义 |
| --- | --- |
| Accepted、Active、Rejected | TCP 接入数、当前占用数、并发或策略拒绝数。Accepted 含随后拒绝的连接 |
| Commands、Refused | 完整且通过策略检查的命令数、协议层拒绝次数。MySQL 登录握手不计为命令，拒绝握手计入 Refused |
| Limited、Malformed、TimedOut、IOErrors | 用满命令预算的会话、帧格式错误、会话超时、其他连接读写错误 |
| Recorded、Queued、RecordErrors | 登录事件提交时已到中心、仅在本地排队、未能记录的次数。Queued 为累计入队量，不表示当前积压 |

默认情况下，登录类交互沿用控制面 login 事件。只读命令不伪造登录事件。登录证据摘要和输入摘要值仅由协议与固定结果派生，合成标记命中沿用场景 ID 关联。原始用户名、认证字段、命令、键名、SQL、邮件地址及正文不进入证据、日志或指标。原有加密证据仍按传感器策略包含对端 IP，按既有权限和留存规则管理。显式启用 SMTP STARTTLS 后，该监听器在升级前后均只汇总拒绝次数，AUTH 不再生成登录事件、证据或来源地址记录。停机时取消会话、关闭空闲连接并等待处理协程退出，再关闭共享传感器运行时。

## 本机复验

默认执行 `go test ./internal/lureproto`，使用回环动态端口、临时数据库、合成策略和 Go 标准库客户端，覆盖协议响应、拒绝、并发、暂停、超时及关停。

额外的真实客户端回归独立于生产模块。需要 Python 3 和 `internal/lureproto/testdata/clientcheck/go.mod` 固定的客户端模块已在本机 Go 缓存中。测试以 `GOPROXY=off` 运行客户端，不访问外部服务。PowerShell 命令如下。

```powershell
$env:SAHARA_TEST_LURE_CLIENTS = '1'
go test ./internal/lureproto -run TestLowInteractionClients -v -count=1
```

回归入口固定 go-redis v9.11.0 与 go-sql-driver/mysql v1.10.0，并记录测试时 Python 标准库的实际版本。Redis 两种协议版本下核对批量读取、五类返回值、三个固定分页、类型过滤和拒绝后的恢复。MySQL 核对选库、列定义、空值、分页及回收结果集后复用连接，SMTP 另行核对默认控制对话和启用 STARTTLS 的回环协商。默认测试 `TestRedisCatalogValues`、`TestRedisCatalogPagesAndBounds`、`TestRedisCatalogConnection`、`TestMySQLCatalogResults`、`TestMySQLCatalogConnection` 和 `TestSMTPStartTLSClient` 可定位线上的字节格式、边界与连接行为。具体通过情况与版本以同一候选的运行记录为准。其他版本、跨网部署及持续高负载仍需单独验收。
