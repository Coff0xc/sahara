# MySQL 合成只读目录

独立 `sensor` 可通过协议 4.1 的文本结果集展示固定工单和工位目录。所有数据在进程内生成，不读取本机数据库、文件或其他服务，不转发语句。只支持下面列出的固定操作。版本字符串 `8.0.36-demo` 是合成标记，不能据此判断支持完整 MySQL 服务器功能。

## 授权的本机试用

1. 使用独立登记的测试节点，在 `sensor` 的私有配置里将 `TRAP_MYSQL_PORT` 设为一个空闲端口，例如 13306。默认 0 表示关闭。该端口须与其他监听器不同，受管 `setup` 站点不开放此端口。
2. 从该角色目录运行 `sahara serve sensor --host 127.0.0.1`。确认中心策略已加载、未过期且允许观测。选择隔离客户端，关闭自动填充、真实登录信息和自动执行的初始化语句。仅在可信、隔离的本机使用，此端口没有 TLS。Web 端启用 HTTPS 不会改变这一点。
3. 使用固定的合成访客 `demo`，认证字段长度为零。可不指定库，也可在握手时指定唯一的库 `demo`。不使用真实账号或口令。客户端需要允许这一种无密码协议协商。不支持连接属性、认证切换和其他初始库。无需为测试更改日常客户端的安全设置。
4. 在同一条连接上完成下列只读操作。连接池可能更换物理连接，建议直接在连接时选择 `demo`，或使用 `demo.jobs` 等限定名。独立 Go 驱动验证使用的两个连接串为 `demo@tcp(127.0.0.1:13306)/` 和 `demo@tcp(127.0.0.1:13306)/demo`，示例端口需替换为测试端口。

下面每行分别发一次，不能合并成多语句请求。示例从未选库开始。

```sql
SELECT DATABASE();
SHOW DATABASES;
SHOW TABLES FROM demo;
USE demo;
DESCRIBE jobs;
SELECT COUNT(*) FROM jobs;
SELECT * FROM jobs ORDER BY job_id LIMIT 2;
SELECT * FROM jobs ORDER BY job_id LIMIT 2 OFFSET 2;
SELECT * FROM stations ORDER BY station;
```

首次 `SELECT DATABASE()` 应为 SQL `NULL`，成功选库后为 `demo`。目录或限定表查询不会改变连接的默认库。两页工单分别有两行和一行。按主键升序，第一条的 `note` 为 SQL `NULL`，第二条为空字符串，第三条为 `shift-b`。

## 固定表与分页

| 表 | 列（按返回顺序） | 内容 |
| --- | --- | --- |
| `jobs` | `job_id` 主键、`station`、`priority`、`status`、`note` | `job-021`、`job-023`、`job-024` 各关联一台工位。优先级依次为 2.5、1.0、4.0 |
| `stations` | `station` 主键、`capacity`、`status` | `press-01`、`press-02`、`press-03` 的容量依次为 3、3、2 |

`priority` 为 `DECIMAL(4,1)`，`capacity` 为 `INT`，其他列为 `VARCHAR(64)`。两表中仅 `note` 可空。工单、工位、优先级和总容量与 [Redis 合成队列](low-interaction-compatibility.zh-CN.md)的固定数据对照。两种服务不相互连接，不必同时启用。这组数据不跟随控制台场景版本或业务日历变化。

| 类别 | 可用形式 |
| --- | --- |
| 基础查询 | `SELECT 1`、`SELECT VERSION()`、`SELECT DATABASE()`、`SHOW DATABASES` |
| 选库与目录 | `USE demo`、`SHOW TABLES`、`SHOW TABLES FROM demo` |
| 表结构 | `DESCRIBE jobs`、`DESC demo.jobs`、`SHOW COLUMNS FROM jobs`、`SHOW COLUMNS FROM jobs FROM demo`。返回 Field、Type、Null、Key、Default、Extra 六列 |
| 行数 | `SELECT COUNT(*) FROM jobs`，固定为 3，不接分页或排序 |
| 内容 | `SELECT * FROM jobs`。可附 `ORDER BY job_id` 或 `ORDER BY job_id ASC`，未指定顺序时也是固定主键升序 |
| 分页 | 内容查询末尾可用 `LIMIT n`、`LIMIT n OFFSET m` 或 `LIMIT m,n`。计数 n 和从零起的偏移 m 分别限 0–1000 的一至四位十进制数。零条或越过末尾保留列元数据并返回空结果 |

表名可替换为 `stations`，其排序键只能是 `station`。未选库时使用 `demo.jobs`、`demo.stations` 或明确指定 `FROM demo` 的目录语句。允许 ASCII 大小写变化、词间空白、上述固定标识符外的反引号和一个末尾分号。没有通用解析器。未声明的投影、条件、表达式、注释、多语句、写入、事务、预处理、参数绑定及 TLS 均不支持。

## 连接、错误及留存

- 使用 `COM_QUERY`、`COM_PING`、`COM_QUIT`，`COM_INIT_DB` 仅接受小写 `demo`。`COM_RESET_CONNECTION` 返回确认，没有临时对象、事务或语句句柄可清理，保留当前库及原连接预算。新连接独立选库。
- 未选库就请求不带限定名的固定表或目录，返回 1046。`COM_INIT_DB` 请求其他库返回 1049，保留原选库。未支持的请求通常返回 1290，错误消息不回显输入。客户端可在同一连接继续读取。未通过访客协商或帧长度、顺序不合法时连接结束。
- 单包负载最多 8192 字节。文本查询另限 512 字节，每条连接最多 32 条命令和 8 秒，附加服务合计最多 64 个连接。选库、重置、拒绝均不补充预算。单个文本结果集最多 2048 字节、6 列、6 行，每个固定单元最多 64 字节。实际数据表最多 3 行。
- [本机与中心计数](protocol-health.zh-CN.md)中的 Commands 和 Refused 是命令及拒绝累计值。沿用访客握手的固定登录结果摘要和原有受权限控制的加密来源证据。查询不会另建登录记录，不持久化 SQL、结果行、访客输入或认证字段。登录数不能代替成功读取的行数。
- 协议依据见 MySQL 官方的[访客使用的 4.1 握手格式](https://dev.mysql.com/doc/dev/mysql-server/latest/page_protocol_connection_phase_packets_protocol_handshake_response.html)、[选库](https://dev.mysql.com/doc/dev/mysql-server/latest/page_protocol_com_init_db.html)、[连接重置](https://dev.mysql.com/doc/dev/mysql-server/latest/page_protocol_com_reset_connection.html)、[文本结果集](https://dev.mysql.com/doc/dev/mysql-server/latest/page_protocol_com_query_response_text_resultset.html)、[列定义](https://dev.mysql.com/doc/dev/mysql-server/latest/page_protocol_com_query_response_text_resultset_column_definition.html)与[行编码](https://dev.mysql.com/doc/dev/mysql-server/latest/page_protocol_com_query_response_text_resultset_row.html)。上面的表、读法和限制由本产品定义。

## 复验

在源码根目录运行。默认测试只用已有 Go 依赖、临时回环服务和合成数据。

```text
go test -p 1 -count=1 -v -run "^Test(MySQL.*|BoundedFraming)$" ./internal/lureproto
```

- `TestMySQLGuestReadOnly`、`TestBoundedFraming` 继续检查旧访客、基础查询和边界拒绝。
- `TestMySQLCatalogGreeting` 检查访客选库、可选插件名和长度约束。`TestMySQLCatalogResults` 从实际包中独立解码列、行、空值、页序和结束标志，并与合成队列核对。
- `TestMySQLCatalogBounds` 检查不受支持的形式和结果大小。`TestMySQLCatalogConnection` 用两条连接核对选库隔离、拒绝后恢复、命令总数和加密证据摘要。

可选的驱动回归复用独立测试模块，需要本机已有其固定的 MySQL 和 Redis 客户端模块缓存。PowerShell 示例只访问本轮测试创建的回环服务。

```powershell
$env:SAHARA_TEST_LURE_CLIENTS = '1'
go test -p 1 -count=1 -v -run '^TestLowInteractionClients$/^RedisAndMySQL$' ./internal/lureproto
```

确认子测试实际通过且输出 `go-sql-driver/mysql v1.10.0`。第一条连接先不选库，依次检查查询、选库、结构、部分读取后关闭结果集、跨页复用、越界拒绝与恢复。第二条连接在握手时直接选择 `demo`。案例未验证其他驱动版本、图形工具自动发现、跨机器部署或长期负载。
