# 合成业务世界快照与恢复

`world resource backup` 和 `restore` 支持当前采购、设施维护、酒店预订、职业培训及印制品生产五个本机合成业务应用。备份和恢复均要求对应世界当前有效的管理员角色凭证。审计员仍可通过各领域的 `verify` 独立复算历史。凭证文件须使用项目既有私有文件权限，不得在命令行传递明文 token。

## 创建快照

先在本机创建独立私有归档目录。以下命令在既有合成采购世界运行；维护和酒店分别使用 `local-facility-maintenance-v1`、`local-hospitality-booking-v1` 作为资源 ID。

```powershell
sahara world resource backup --id local-purchase-ledger-v1 --state-dir 'D:\private\purchase-state' --artifact 'D:\private\snapshots\purchase.db' --credential 'D:\private\credentials\purchase-admin.json'
```

备份使用 SQLite `VACUUM INTO` 在目标卷的私有临时目录产生独立单文件状态。它可以与另一连接的正常业务事务同时运行，获得某个完整提交版本。输出前会对实际快照重新认证管理员，核验精确 SQLite 布局、物理完整性及全部事件，并从创世状态重新执行每次领域命令。快照验证前后的文件字节需一致，然后以不覆盖已有文件的方式发布。普通业务客户端可以继续独立使用源世界。备份回执记录世界身份、实际版本、事件数、创世/状态/链头摘要、文件字节数及 `artifact_sha256`。

单文件快照包含该合成世界的状态、事件、角色配置及凭证摘要，须作为私有数据保管。回执和数据库不含凭证明文。不要把快照文件当作在线数据库使用。其支持上限为 1 GiB。与快照同名的 WAL、共享内存或日志伴随文件会导致拒绝。已存在业务数据库的目录中，所有已注册领域的主库及 SQLite 伴随文件名均保留给实际业务库使用。

## 独立固定摘要并恢复

在保管环境中独立核算文件摘要，将结果与快照回执及批准的恢复版本核对。保留经过授权的摘要，不依赖恢复时重新接受未知文件的自报摘要。

```powershell
(Get-FileHash -LiteralPath 'D:\private\snapshots\purchase.db' -Algorithm SHA256).Hash.ToLowerInvariant()
```

`--state-dir` 必须是尚不存在的新世界目录，其父目录须为现有私有目录。`--sha256` 是上述经独立核对的 64 位小写十六进制摘要。下面的变量 `$approvedDigest` 应来自独立保管的已批准摘要。

```powershell
sahara world resource restore --id local-purchase-ledger-v1 --state-dir 'D:\private\purchase-recovery' --artifact 'D:\private\snapshots\purchase.db' --credential 'D:\private\credentials\purchase-admin.json' --sha256 $approvedDigest
sahara world ledger verify --state-dir 'D:\private\purchase-recovery' --credential 'D:\private\credentials\purchase-auditor.json'
```

恢复先在新世界父目录的私有同卷位置复制、核对精确摘要，再检查独立文件、SQLite 布局、领域类型、管理员权限及完整历史。验证结束后只占用一个新的私有目录，并安装该份验证过的原始字节。错误摘要、其他领域、损坏历史、额外布局、未完成数据库或既有目标都会拒绝。两个并发恢复调用不能覆盖或合并一个世界。普通错误及主动取消将清理本次私有暂存；异常退出可能保留私有暂存或尚未安装数据库的空目录，此时应停止相关恢复操作，核对并确认现场后再处理这些遗留路径。

恢复保留快照时点的身份、权限、撤销状态、业务状态、幂等回执及历史。快照产生后发生的业务变化并不自动合并，源世界仍有独立状态。恢复副本可继续合法的采购、维修或预订业务，业务与权限由原领域状态机重新验证。恢复权限和批准的快照版本还需要运维人员独立核对，尤其要注意之后发生的身份撤销。SHA-256 和领域内部摘要链是本地完整性证据，不替代独立签名或异地容灾演练。

## 本机回归

```powershell
& ./scripts/test-windows.ps1 -Packages @('./internal/world','./internal/app','-run','^Test(Domain|WorldResourceBackupRestoreCLI)','-count=1','-v')
```

回归实际创建独立 SQLite 世界及文件，验证采购预算和库存延续、进行中的维修任务续行、酒店真实房态与内部信用的退房清洁续行、角色拒绝、撤销后权限、原幂等回执、损坏及异领域拒绝、多个连接并发写入时的完整历史前缀和两个竞争恢复只产生一个世界。现场部署、独立签名、加密异地保管及长周期断电演练仍属另外的验收范围。
