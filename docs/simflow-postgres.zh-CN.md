# 跨主机共享演练账本

仅用于隔离网络中的虚构业务。默认会话各自使用内存。单机多进程可继续使用[本机 SQLite 配置](configuration.md)。跨主机时，各端显式连接同一个专用 PostgreSQL 主库，通过[合成续办码](simflow.zh-CN.md)共享一个工作区的订单、行业操作、历史和幂等回执。不同工作区不会自动合并，切换存储后端不会搬迁数据或双写。

## 准备专用库

使用已有的隔离演练数据库、专用非管理员角色及 SCRAM-SHA-256 随机密码。每个租户使用独立角色和专用 schema，收紧数据库连接、网络和 schema 权限。以下示例假定管理员已创建角色 `simflow_lab`，只在新的空演练库内执行一次。

```sql
CREATE SCHEMA sahara_simflow_lab AUTHORIZATION simflow_lab;
REVOKE ALL ON SCHEMA sahara_simflow_lab FROM PUBLIC;
```

首次启动的角色需具备该 schema 的 USAGE 和 CREATE。应用在指定 schema 创建带格式标记的持久表 `workspaces_v1`，不创建数据库、账户或 schema。保留表注释，已有同名表缺少标记时启动失败。同一租户的其他节点若使用不同数据库角色，先由建表角色初始化，再为每个参与角色授权该 schema 的 USAGE 和该表的 SELECT、INSERT、UPDATE、DELETE。不同租户不共享这些权限。

保持 PostgreSQL 的持久化设置和授权的备份策略。数据库主备由运维管理，连接指向可写主库的固定私网 IP。服务只接受可写连接，不自行选主。此账本不修改控制库、证据链或主备复制。

启用节点间共享范围确认时，先让有建表权限的节点完成受管心跳，再为参与角色授予同一 schema 内 `ledger_scope_v1` 表的 SELECT、INSERT、UPDATE、DELETE。该表单独保存短时随机见证，不占用工作区。控制端依据节点在同一范围内近期互相读取见证的结果判断可否跨节点续办。权限不足或心跳过期时不能确认共享，仍应单独核对工作区和发布状态。

## 配置每个参与进程

在 sensor 和需要跨机续办的 terminal 上分别设置。各端保持完整企业绑定、站点和代次相同。本地文件路径可不同。启用新行业操作前统一升级参与共享的进程，旧程序重新保存快照时可能丢弃不认识的行业字段。

```dotenv
TRAP_SIMFLOW_ENABLED=true
TRAP_ENTERPRISE_SITE=tenant-a/region-a/site-a/region-a
TRAP_SIMFLOW_SITE=lab-a
TRAP_SIMFLOW_GENERATION=run-1
TRAP_SIMFLOW_POSTGRES_FILE=/srv/sahara-private/simflow.json
```

勿同时设置 `TRAP_SIMFLOW_DIR`。企业绑定依次为租户、区域、站点、归属区域。演练站点和代次均为 1–32 个小写字母、数字或连字符，首位为字母或数字。更换任一范围字段后旧码不可见，切回原范围时仍受原过期时间限制。不同站点和代次共用同一 schema 的容量。

用服务账户准备[本机私有目录](private-dir.zh-CN.md)，文件与目录均须私有，Unix 可用 0600 与 0700，Windows 使用固定盘上的私有 ACL。路径须为规范绝对路径，不用网络共享或链接。文件是最多 64 KiB 的 UTF-8 JSON，拒绝未知字段和重复键。以下占位符必须替换，密钥只保存在每台主机的私有文件中，勿写入命令行、日志、仓库或模型输入。

```json
{
  "host": "10.24.1.18",
  "port": 5432,
  "database": "simulation",
  "user": "simflow_lab",
  "schema": "sahara_simflow_lab",
  "password": "<本机专用随机密码>",
  "ca_pem": "-----BEGIN CERTIFICATE-----\n<演练 CA 的 PEM 正文>\n-----END CERTIFICATE-----\n"
}
```

- 只接受 RFC 1918、IPv6 ULA 或回环 IP 字面量。端口为 1024–65535。远端必须提供 CA，使用 TLS 1.2 或以上，证书的 IP SAN 必须匹配目标 IP。只信任文件中的 CA。回环可省略 CA，此时无 TLS，仍强制 SCRAM。提供 CA 后验证失败不会转为明文。
- 库名、用户名和 schema 限 1–63 个小写英文字母、数字或下划线，首位不能为数字。schema 必须以 `sahara_simflow_` 开头。密码为 20–1024 字节，不含换行或 NUL。不使用外部连接串或服务配置，须取消 `PGSERVICE`。
- 更换配置或轮换密码、证书后重启参与进程。初始化失败会阻止启动，已绑定工作区在断线时返回不可用，不会自动切换到 SQLite 或内存。每个账本连接池最多 4 个连接，单次数据库操作超时 8 秒。

## 从旧版账本升级

先停止共享同一账本的旧进程并保留一致备份。由表所有者对应的节点率先启动。PostgreSQL 在事务内把原表的快照限制从 256 KiB 放宽到 5 MiB，更新格式注释至 `sahara.simflow.v2`，表名和授权不变。其他角色随后启动。若提示需要所有者升级，核对启动顺序和原表约束，勿删除或手改格式标记。

SQLite 也在首次打开时升级，先验证原有库标识和完整表结构，在同一事务内重建表并复制原始字节，需为副本和事务日志预留空间。两种升级均保留有效工作区的续办码摘要、版本、原过期时间、行业历史和请求号摘要。失败时事务回滚，不回退到空白账本。升级后不要混跑旧版本。

## 续办与故障处理

1. 在甲端执行 `workspace_create`，通过参与端专用输入将一次显示的码交给乙端执行 `workspace_open`。已有绑定时须先 `workspace_leave`。未绑定的会话仍独立。不要把续办码放入网址或工单。
2. 在甲端提交带请求号的合成操作，在乙端查询相同工作区的业务记录。账本只存范围绑定后的续办码摘要、过期时间、版本、合成快照及校验和。请求号保存为摘要。同步场景由控制端另行发布，保持各端时钟同步。
3. 证据回调在数据库事务外执行。拒绝回调不写账本。成功回调后才按版本、数据库时钟和过期时间提交。并发冲突不会自动重复回调。若冲突、超时或提交结果不明确，先查询，再使用原请求号和相同参数重试。不同参数会产生请求冲突。
4. 每个 schema 最多 512 个工作区，每个快照上限 5 MiB。固定有效期为创建后 24 小时，访问不续期。启动和创建时清理到期行，创建时通过事务级锁串行复核余量。到期后访问立即失效，备份、WAL 和磁盘回收遵循数据库保留策略。容量已满时等待到期，勿清空共享表。
5. 无法连接时检查私有文件权限、网络、证书、主库状态、角色及 schema。仅在专用库内做只读检查，例如 `SELECT count(*) FROM sahara_simflow_lab.workspaces_v1 WHERE expires > clock_timestamp();`。校验失败时保存现场并按授权恢复流程排查。

### 容量、并发和状态

- 一个工作区共用 1,024 条已操作行业记录和 4,096 份行业回执的预算。每个主资源及其别名共用 32 条记录和 96 份回执，包含记账的业务拒绝。旧版缺少资源标识的拒绝回执仍按原请求重放并占用全局额度。列表中的剩余回执取全局和主资源剩余数的较小值。单个主资源用满仍可查看历史或重放已提交请求，也可继续办理其他未满资源。工作区不会为腾出空间静默删除旧回执。
- 例如，两个节点同时质检不同批次，后提交者可在最新完整快照上重新核验，最多两次。除剩余回执数外，业务结果、修订、场景时刻和资源余量都必须与已通过证据回调的预览相同。同时入库若改变可用库位，或同一单据修订已变化，均返回冲突。新建单据仍须处理编号竞争。旧修订不会覆盖已提交的更新。
- HTTP 行业列表中的 `workspace_health` 提供后端类型、状态和固定期限。检查结果缓存 5 秒，`ready` 表示本次本地检查通过，`full` 表示不能创建工作区但可打开有效旧码，`unavailable` 表示检查失败。它不能证明另一节点已接入、目标资源已投放或某张单据已提交。确认跨机续办时，请在已获授权且有相应资源的乙端打开同一工作区，核对单据修订和历史。

## 受限验证

普通配置、SQLite 升级和并发可运行 `go test -p 1 -run 'TestSimFlow|TestLedger(PostgresSettings|IsolationAndDelivery|SQLiteUpgrade|IndependentDocuments)' ./internal/config ./internal/simflow`。

真实事务测试仅限一次性回环实例。参照 `scripts/test_regional_postgres.py` 的 `temporary_postgres`，使用新建集群、随机非 5432 端口、库 `postgres` 和测试角色 `sahara_lab`，由夹具仅给子进程传递 `SAHARA_TEST_PG_PORT`、`SAHARA_TEST_PG_PASSWORD` 和 `SAHARA_SIMFLOW_DISPOSABLE=1`。在夹具内运行 `go test -p 1 -count=1 -run '^TestLedgerPostgresIsolated$' -v ./internal/simflow`。测试会新建并清理随机 schema，夹具随后关闭并清理临时集群。未显式启用时该项跳过。
