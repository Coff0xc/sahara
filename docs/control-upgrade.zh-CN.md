# 独立控制中心从 22 到 23 的停机迁移

**先保留受信的原版程序和原目录，停机演练成功后再切换。** 本构建的 `sahara serve control`、`sahara serve gateway` 和独立的 `sahara-gateway` 会在打开写连接前检查库版本，拒绝直接启动旧库。旧开发构建可能显示同样的版本号却仍会原地升级。旧程序无法再打开 23 版库。`control-upgrade` 不启动服务、不下载或运行旧版本，也不替换原目录。

这里的版本指 `control.db` 的 SQLite `user_version`。命令只处理一个未配对中心，允许多个已注册节点。`setup`、安装向导和个人站点请使用[整站迁移](site-upgrade.zh-CN.md)。已配对主库、恢复副本、分机安装目录和混合角色目录不能使用此流程。

## 选对入口

| 已核实的原始状态 | 处理方式 |
| --- | --- |
| 独立、未配对、标准 22 版控制库 | 按下文先做 `control-upgrade` 预检，再决定是否加 `--apply`。 |
| `setup` 三角色站点的 22 版控制库 | 使用 `site-upgrade`，不要单独替换 `control/control.db`。 |
| 独立的较早版本，例如 7、11、15、19、21，或旧版已配对主库 | 用匹配原版制作一致的主库原生备份，在新版空目录执行 `restore` 和 `control-recovery-verify`。见[恢复流程](recovery-operations.md)。原生数据库备份含明文数据，须另行加密保管。 |
| 只有旧版同步副本 | 先在独立目录用匹配旧版恢复并核对，再从已验证主库制作原生备份。不要把副本当作普通备份。 |
| 当前 23 版或全新独立安装 | 无需迁移。确认启动命令指定了预期目录。没有现有库且无遗留日志时，独立中心仍允许初始化。 |
| 高于 23、布局不明、日志不全或无法核实的库 | 保留原文件、配置和日志，使用匹配版本核对。不要改写版本号、删除日志或用空库替代。 |

早期独立中心的原生备份路线示例如下。先按下节停机，准备独立私有目录和匹配的原始配置。`control-recovery-verify` 只从受控进程环境读取 `TRAP_AUDIT_KEY`。命令中不填入密钥。若原版本的备份命令不同，按原版手册制作主库一致备份。

```sh
./old-sahara backup --state-dir "../private/old" "../private/archives/legacy.db"
./sahara restore --state-dir "../private/empty" "../private/archives/legacy.db"
./sahara control-recovery-verify --database "../private/empty/control.db"
```

普通 `restore` 对非空、不超过 8 GiB、版本 1 到 23 的原生备份先检查完整性，再在新目录暂存副本上执行当前迁移、审计核对和换流。版本号在范围内不能证明定制结构兼容。检查失败、不符合原库计数或缺少密钥证明时，停止切换。该流程不提供下文加密归档、逐表对账或原版回退副本，必须独立保留旧程序、旧数据和旧备份。禁止把 `.tar.age` 交给普通 `restore`。

### 日志与维护锁

- 本构建的独立中心和两个网关写入口在运行期间共享本地 `.env` 的维护锁，升级需独占。没有该文件的历史环境变量安装仍可运行，无法靠此锁证明已停机。旧进程、其他主机和外部工具也可能不参与锁定。请在维护窗口停止所有写入和自动重启。
- 启动前先检查主库版本。程序在建立写连接前拒绝旧版主库。已是 23 版的主库带 WAL 时，程序通过 SQLite 只读事务核实当前可见版本，无需复制在线主库。SQLite 可能新建或更新用于读者协调的 SHM 索引，程序不会因此忽略 WAL 中已提交的版本变更。详见 [SQLite 官方 WAL 文档第 5 节](https://www.sqlite.org/wal.html)。
- 初次初始化可能只把版本写入 WAL。独立主库非空但版本仍为 0 且有非空 WAL 时，程序只在私有临时目录试回放主库和 WAL，总输入上限 64 MiB。临时卷需有主库加两倍 WAL 再加 64 MiB 的余量。无法核实、缺少空间、日志残缺或读取期间发生变更时拒绝启动。请保留现场，停止其他写入并用匹配版本处理，切勿自行删除 SQLite 附属文件。
- 对满足停机条件的未配对 22 版控制库，`verify-audit` 和 `backup` 会在持有私有 `.env` 独占锁并确认主库旁无日志时使用只读固定视图，前后核对来源，避免核验后生成阻碍迁移的空 WAL。已有 WAL 的在线核验和备份保留 SQLite 读事务，可见已提交但尚未写回主库的数据。在线备份成功仍须另外确认已停机，不能据此放行迁移。

## 停机和备份准备

1. 约定停机窗口，停止接收新流量。先核对各节点待发量、死信、容量和停机期间本机缓存余量，暂停通知外发与下游消费。停掉控制中心、共用库的网关、维护任务、备份工具和数据库客户端，防止守护程序拉起。安排一个操作人独占整个演练和切换窗口。
2. 确认旧中心私有目录含 `control.db` 和不超过 64 KiB 的 `.env`。配置应包含原中心实际使用的控制密钥。程序只加载这个文件，忽略当前目录和进程里的配置覆盖。原部署依赖环境变量时，须先由运维人员核对原始密钥与有效配置，准备匹配的隔离副本。不要重新生成原中心密钥。
3. 除上述两项，只允许私有的 `operators.db`、`service-accounts/` 和 `control-backup-rehearsal.json`。程序只迁移 **`control.db`**。身份库、服务账号及撤销记录、环境配置、TLS 证书和密钥、登录设置、签名材料、通知配置、场景、节点本地队列和外部系统状态均应另行备份、验收。禁止为通过检查而删除原文件。
4. `control.db` 和 `operators.db` 旁不能留有 `-wal`、`-shm`、`-journal`，即使它们是空文件。用原部署的正常停机和恢复流程处理，不要手工删除。程序持有本地 `.env` 的独占锁，检查边车文件并多次核对来源。早期版本、环境变量启动的进程、第三方工具等可能不遵守此锁，检查通过无法证明全网都已停写。
5. 为密钥、备份、目标和回退分别准备本机私有父目录，放在旧数据库和其他站点之外。Unix 目录通常使用 `0700`、文件 `0600`，Windows 使用仅授权本机用户和系统访问的 ACL。使用支持硬链接的本机卷。备份和密钥分离保管。确保系统临时目录位于可信、可用、最好已加密的本机卷，迁移会在新建的私有临时目录中短时保存明文副本。预留归档、试恢复和写日志所需空间。单库上限 8 GiB，目标卷按约三份原库外加至少 64 MiB、配置保留量及归档开销预检。

## 预检再执行

以下示例假设在程序所在目录运行，`../private` 下各父目录已按上述要求准备。Windows PowerShell 用 `.\sahara.exe` 替换 `./sahara`。第一次创建独立备份密钥。已有合规私钥时保留原文件，跳过第一行。

```sh
./sahara site-snapshot keygen --key "../private/keys/control-22.key"
./sahara control-upgrade --state-dir "../private/old" --output "../private/copies/new-23" --key "../private/keys/control-22.key" --backup "../private/archives/before-23.tar.age"
```

默认 `action=preview` 只读检查原库。它检查本机构建支持的 22 版表、索引、触发器等精确结构，核对完整性、外键、审计链、节点封装密钥、留存加密证据、跨协议交接、SIEM 事件序号对应关系及非零规范 UUID 流标识。必须能用至少一条审计记录或节点密钥验证审计密钥。混合结构、其他版本和经过手工修改的结构会被拒绝。位于设备、批次或角色目录之下的源中心同样被拒绝。历史上逐级升级后 DDL 不同的库也可能被拒绝。不要改写版本号、删表或强行绕过检查。预检不验证介质最终可写性，执行会重新检查当时的源库。每个命令选项只接受一次，执行及确认开关必须显式为真。

确认预检成功后，使用同一组参数并明确追加 `--apply`。

```sh
./sahara control-upgrade --state-dir "../private/old" --output "../private/copies/new-23" --key "../private/keys/control-22.key" --backup "../private/archives/before-23.tar.age" --apply
```

执行顺序如下。

1. 私有暂存区按原始字节复制已停机的 22 版库。用原审计密钥绑定检查点时间和内容。生成 age 加密归档并完整读回验证后发布。备份名和目标目录均须全新。
2. 从已发布的归档独立解密到新私有目录，核对密文摘要、清单、检查点 HMAC、22 版结构及逐表列名和行值摘要，再次检查外键、审计链与证据。只在这个副本上应用当前迁移。
3. 核对 23 版结构与审计、所有原表和 `sqlite_sequence`。仅允许出现 3 张新空表 `investigation_case_assignments`、`investigation_case_assignment_history`、`evidence_access_requests`，并为 `siem_stream` 换新流标识。再次检查原库、配置、密钥及归档未变化后发布 `new-23/control.db`。不会修改原审计链来追加迁移说明，须把操作人、变更单、命令回执和摘要保存在独立的受保护运维记录中。

命令成功输出 JSON 且退出码为 0。以下字段用于判断是否能够进入下一步。

| 字段 | 含义 |
| --- | --- |
| `action` | `preview` 只读预检，`upgraded` 新 23 版副本已发布，`verified` 归档独立复核完成，`restored` 新 22 版回退副本已发布。 |
| `source`、`registered_nodes` | 源版本、审计、事件、证据与交接核对计数。节点总数包括保留的撤销记录。 |
| `direct_start_can_upgrade_original`、`staged_upgrade_required` | 本构建依次为 `false`、`true`。当前三个服务写入口会拒绝原地升级。旧构建和第三方程序的行为须另行核实。 |
| `control_database_only`、`external_identity_and_config_review_required`、`services_started` | 仅包含中心库，外置身份和配置仍需核对，未启动服务。 |
| `source_tables`、`matched_tables`、`new_empty_tables` | 发布成功时，逐表摘要一致数应等于原表数减一。唯一单独核对的是换流的 `siem_stream`。升级新增 3 张空表，回退不新增。 |
| `siem_retained_offsets`、`siem_high_water`、`siem_stream_renewed` | 留存的序号条数与历史分配上界。清理可能留下空洞。新发布副本使用不同的流标识。 |
| `encrypted_backup_verified`、`backup_at`、`backup_sha256` | 加密备份的验证结果、生成时间和密文摘要。把摘要独立留存，不要仅保存在备份旁。 |

执行失败时停止切换。已发布的归档会保留，后续对账失败时标准错误也会提示摘要。仅凭该摘要无法证明原库此前未发生审计链尾部丢失，还要比对已有的外部检查点。若进程异常中断或磁盘、权限出错，隔离未确认的目标和暂存文件，使用全新路径重试。缺少可信原始摘要、密钥或成功回执时不要启动副本。

## 独立试恢复和回退

预先在 `../private/auth` 私有目录中单独放置私有 `.env`，只需原始 `TRAP_AUDIT_KEY`。不要将其值写入命令行。核对独立记录，把下面的 `SAVED_SHA256` 替换为已保存的 64 位小写十六进制密文摘要。无需原中心目录或原库。

```sh
./sahara control-upgrade --state-dir "../private/auth" --verify --backup "../private/archives/before-23.tar.age" --key "../private/keys/control-22.key" --backup-sha256 SAVED_SHA256
```

仅 `--verify` 在独立临时目录解密和核验 22 版原始数据库，完成后清除临时副本。需要保留可交给原程序的 22 版数据库时，显式确认节点身份、通知等数据将回到备份时点，并输出到另一个从未存在的目录。

```sh
./sahara control-upgrade --state-dir "../private/auth" --verify --backup "../private/archives/before-23.tar.age" --key "../private/keys/control-22.key" --backup-sha256 SAVED_SHA256 --restore-to "../private/copies/rollback-22" --accept-identity-rollback
```

这里直接保留 22 版结构，只更新 SIEM 流标识。不要用当前版普通 `restore` 替代。使用与原中心匹配、已验证的旧程序在隔离环境核对 `control-recovery-verify --database`，通过受控进程环境提供原审计密钥。双向演练都应在接收新写入前完成。

## 切换检查单

- 全程只允许一个中心接收写入。停用旧中心的自启和重启策略后，按变更单在选定副本单独恢复必要的配置和身份。核对运行时环境覆盖、TLS、对外地址、授权审批、用户停用状态、服务账号撤销、节点轮换及通知连接器策略。切勿把目标目录当作已完成配置的服务直接启动。
- 核对每个节点的排队事件、已确认序号、撤销时间和证据密钥历史。回退不会合并备份后的事件、账号或审批变化。原先撤销的访问可能恢复，外部已投递的通知可能再次进入队列。先隔离并对账，再逐项恢复外部接收和节点上报。保留切换后但回退前的新数据。
- 新副本沿用历史事件 ID 和偏移量，更换 SIEM 流标识。保留旧流游标记录，按[SIEM 导出](siem-export.md)从新流重新读取并在接收端用稳定事件标识去重。不要直接套用旧流游标或清空接收端历史。
- 在新中心重做[检查点和试恢复](checkpoints.zh-CN.md)，复核审计链、节点、待发和死信总数。迁移命令不会发布变更、切换流量、修复旧数据或证明生产容量。

## 回归范围

`TestControlUpgradeStandalone` 使用双节点、合成审计、历史序号空洞和通知队列演练。`TestControlUpgradeRefusals` 等覆盖版本混合、配对、目录冲突、锁、残留边车文件、外键、审计、账户密钥、空间、损坏归档和对账失败。`TestControlWriter` 系列及独立网关回归检查启动拒绝、维护锁、已提交 WAL 数据可见性及只读操作后继续迁移。

`TestControlUpgradePreviewBinary` 仅在显式设置 `SAHARA_V22_BINARY` 时启用。它逐次校验受信的旧 Windows 预览程序摘要，在全新临时目录生成旧版合成库。原程序可验证源库、新版生成的 22 版原生备份及回退副本，并拒绝 23 版。

### 历史程序双向回归

只在隔离测试机上使用已独立核准的原版程序或从指定历史源码单独构建的程序。程序文件及其摘要须来自可核实的构建记录。不要对真实站点执行旧程序的 `verify-audit`。这些版本会以写入方式打开数据库，部分版本会在目录为空时初始化数据库。

| 开关 | 需要的测试程序 | 运行范围 |
| --- | --- | --- |
| `SAHARA_TEST_SCHEMA_MATRIX=1` | `SAHARA_V11_BINARY`、`SAHARA_V11_SHA256` 和对应的 `V15` 两项。另提供 `SAHARA_V22_BINARY`，测试内固定受信 Windows 预览程序的摘要 | 两组均测 11、15。降级拒绝组额外测 22。 |
| 在上述基础上设置 `SAHARA_TEST_SCHEMA_HISTORY=1` | 另提供 12、13、14、16、17、18、19、19_alt、20、21，每份均需独立指定程序和摘要 | 两组各增加 10 个子用例，共 12 个原生备份及恢复子用例、13 个降级拒绝子用例。 |

每个 `SAHARA_V数字_BINARY` 填本机程序绝对路径，`SAHARA_V数字_SHA256` 填独立记录的 64 位小写十六进制摘要。库版本 19 有两条历史分支，不能只看版本号。`schema19` 对应 `e84fa18`，使用 `SAHARA_V19_BINARY`、`SAHARA_V19_SHA256`。`schema19_alt` 对应 `9bf8c0f`，使用 `SAHARA_V19_ALT_BINARY`、`SAHARA_V19_ALT_SHA256`。前者有交接撤销表、无恢复配对表，后者相反。两组测试均会核对这两张表的实际存在情况。

准备上述环境后，在源码目录运行以下命令。保留每个子用例的结果，检查是否有跳过。两组中同一历史程序的 `binary_sha256` 须一致。摘要日志只表明已核对程序和初始库，仍须核对后续测试结果。

```sh
go test -p 1 -count=1 -v ./internal/store ./internal/app -run '^(TestControlSchemaDowngradeMatrix|TestControlWriterLegacyPrograms)$'
```

- `TestControlSchemaDowngradeMatrix` 先在全新的测试目录核实历史程序创建的实际库版本。22 版额外运行 `version --json` 与只做回环配置的 `setup`，不启动服务。随后核对原程序拒绝当前 23 版库、主库字节保持不变，重新打开后来源规则和审计链仍能核验。
- `TestControlWriterLegacyPrograms` 使用旧程序初始化的空库，核对新版控制中心与网关拒绝原地启动。仅对该测试自建、已关闭、无附属文件的空库制作独立工作副本，在其上执行旧程序的原生 `backup`。校验备份的库版本、完整性以及第 17 版起的 SIEM 流保持，再用当前版 `restore` 到空目录，检查恢复后换流。只向新副本写入一条合成审计，关闭重开后执行 `control-recovery-verify`，核对原空库和备份未被更改。
- 版本 7 由 `TestSourceRulesLegacyReleaseRefusesKeyringSchema` 单独覆盖降级拒绝，`TestRestoreMigratesSchema7AndPreservesCurrentKey` 单独使用合成材料检验迁移。空库测试无法证明真实站点的全部旧记录、凭据、配对状态、定制变更或历史审计可迁移。上线前仍须按匹配版本对自己的备份做隔离演练。
