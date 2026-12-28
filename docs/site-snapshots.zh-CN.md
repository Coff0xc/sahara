# 本机站点的加密备份与恢复

`site-snapshot` 用于 `setup` 或安装向导创建的单机三角色站点。它同时保留控制中心、HTTP 采集器与 SSH 采集器的本地状态。整个站点需要停机。运行时备份中心库可使用[检查点](checkpoints.zh-CN.md)，旧版站点升级参见[版本迁移和回退](site-upgrade.zh-CN.md)。

## 使用整站备份向导

Windows 双击 `sahara.exe` 选 **9**，或在程序目录打开 PowerShell，运行 `.\sahara.exe backup-wizard`。Linux 和 macOS 在程序目录运行 `./sahara backup-wizard`。向导需要本机交互终端，不接受管道和输入输出重定向。下文的 `sahara` 代表当前程序路径。

| 输入 | 操作 | 成功时留下什么 |
| --- | --- | --- |
| 1 | 停机备份并独立核验 | 一份 `.tar.age` 加密归档和一份同名前缀的 `.key` 随机密钥，分别存放 |
| 2 | 独立核验已有备份 | 显示归档时间、控制库版本、文件数、原始字节数与密文 SHA-256 摘要，不需要原站 |
| 3 | 试恢复到新目录并核对授权 | 单独的完整站点副本，含原身份及私有配置，保持停机。须有仍可信的原站 |

1. **准备。** 做 1 或 3 时，先停三个角色、登录启动及所有写入任务。用菜单 6 检查默认站点，或用菜单 8 检查指定站点。向导提供默认个人站点与指定站点两个选项。也可用 `sahara backup-wizard --site "/srv/sahara/local"` 直接指定已有站点，替换成包含 `site.json` 的绝对路径。此参数不会设置默认目录。向导不会创建原站、停掉进程、修改登录启动或切换服务。
2. **选择位置。** 在目录选择处输入 1 使用建议目录，或输入 2 逐个指定。Windows 建议目录位于 `%LOCALAPPDATA%` 下，Linux 与 macOS 位于用户主目录下，分别为 `Sahara-Backups`、`Sahara-Keys` 和 `Sahara-Copies`。需要能在已有父目录下安全新建一层，或选择符合[私有目录检查](private-dir.zh-CN.md)的已有目录。使用本机实际绝对路径，可含空格或用一对双引号包裹，不展开 `~`、环境变量或命令。目录须位于程序和站点之外，彼此不同且互不包含。已有文件不覆盖。若建议目录权限不适用，另选个人管理的本机私有目录，不要放宽原有权限。
3. **备份。** 核对显示的原站与两份新文件路径后，输入大写 `BACKUP`。程序再次检查停机状态和文件变化，生成独立密钥并创建归档，再用私有临时目录读回。等到“备份和独立核验完成”，把显示的 UTC 时间、密文摘要及对应站点另存到可信记录。两个本机目录仍可能同时丢失。请在受控条件下将归档和密钥分别另存至不同的受保护介质，核对副本，切勿把密钥内容粘贴进向导或聊天。
4. **独立核验。** 选 2，分别输入 `.tar.age`、`.key` 的文件绝对路径。与独立记录核对时间和密文摘要。验证只证明归档可解密、能通过站内检查。无法证明备份来自最新授权状态。原站可能丢失时，趁原站仍在，按[灾后授权状态证明](site-access-proof.zh-CN.md)独立登记与签收。原站已丢失时，先独立核验，再由获授权人员按下文恢复至隔离目录，依据可信公钥、最新独立签收序号和摘要复核见证。见证仅覆盖登记时刻。缺少最新撤销与变更记录，仍须隔离。
5. **试恢复。** 选 3，选择同机仍可信的停机原站，输入两份文件路径。核对时间和摘要，再选副本的存放目录。确认具备整站恢复权限且能接受身份回退风险后，输入大写 `RESTORE`。向导先在临时目录核对归档所属站点、流、审计链前缀、人员、服务账号、节点、管理配置和策略。检查通过后才在所选目录下创建全新的 `sahara-…` 子目录。程序会对新副本执行 `doctor` 和[严格授权核对](site-access-check.zh-CN.md)。即使显示“试恢复完成”，也须另行确认原站确属最新、外部身份和撤销、待发队列及 SIEM 换流。不要同时运行两份站点。

**只看到「2 自选目录」时**，建议位置没有通过预检。可选 2，在自己管理的本机私有父目录下分别指定新的同级文件夹，例如 `D:\Personal\Sahara-Archives` 和 `D:\Personal\Sahara-Keys`。示例假定 `D:\Personal` 已存在且可安全使用，程序和站点均位于这两个目录之外。若程序直接放在用户主目录或 Windows 本机应用数据目录中，建议先按回车取消，再把程序单独解压到独立子目录重试。无需挪动已有站点、删除文件或放宽权限。

在提示处直接回车可取消，确认词不匹配也会取消。取消不代表备份完成。中断或失败后保留现场，按下文检查空间、权限、端口和版本。密钥可能已生成，副本可能已写入但未通过最后核对。请保护已有文件，不启动未通过核对的副本，重试使用新名称。向导只对当前版本站点执行创建和试恢复。自动化、旧版归档及需要自定义文件名的场景请使用下文命令。

## 从多份备份中找出可演练的恢复点

`site-backups` 只读已有备份，原站运行、停机或丢失时均可用。它不会创建缺失的归档或密钥目录、修改输入文件、连接服务、切换站点或清理旧备份。检查时请让备份和密钥目录保持不变，先确认本机时钟可信。

### 先清点，再核验

Windows 使用向导建议位置时，在程序目录打开 PowerShell。第一条只计算密文摘要，第二条在本机逐份核验，并标出最近七天内的当前版本恢复点。

```powershell
.\sahara.exe site-backups --personal
.\sahara.exe site-backups --personal --check full --max-age 168h
```

`--personal` 使用向导建议的 `Sahara-Backups`，解密时默认使用 `Sahara-Keys`。如果当时选择了自定义目录，请用 `--directory` 和 `--key-dir` 指向实际位置。下例检查两个归档目录。第三条中的 `SAVED_SHA256` 须来自备份时另存的可信密文摘要，不能从待核验介质上临时抄取。

```sh
./sahara site-backups --directory /srv/vault/week-a --directory /srv/vault/week-b
./sahara site-backups --directory /srv/vault/week-a --directory /srv/vault/week-b \
  --key-dir /srv/offline/keys --check decrypt --json
./sahara site-backups --directory /srv/vault/week-a --directory /srv/vault/week-b \
  --key-dir /srv/offline/keys --check full --sha256 "$SAVED_SHA256"
```

| 检查 | 通过后确认什么 | 下一步 |
| --- | --- | --- |
| `list`，默认 | 读取第一层后缀为小写 `.tar.age` 的候选文件，核对私有文件条件，计算密文字节数和 SHA-256。无需密钥，不能判断备份日期或内容。 | 与独立保管记录核对。 |
| `decrypt` | 用指定密钥解密，通过整站必需文件检查，逐文件核对归档清单和内容摘要，认证到加密流末尾。此层不把明文写入文件。 | 查看归档时间和控制库版本。数据库、身份和队列仍待核验。 |
| `full` | 另在私有临时目录重建每份站点，核对配置、数据库、审计、证据及队列等整站检查和文件清单，读取原 SIEM 流用于分组。 | 对照独立摘要选定原件，在新目录试恢复并核对授权。 |

- `--key-dir` 对 `example.tar.age` 只取 `example.key`。若原来使用其他文件名或同一密钥，用 `--key /srv/offline/keys/local.key` 替代 `--key-dir`，只指定原密钥文件。不同密钥不能靠猜测匹配。切勿传入密钥内容或用签名私钥替代。
- `--sha256` 可重复指定最多 64 个不同的 64 位十六进制密文摘要。程序先计算候选文件的摘要，只对命中项继续解密。相同密文的多个副本分别核验。`digest_number` 和 `missing_digest_numbers` 从 1 开始，对应摘要的输入顺序。没有独立摘要仍能核验，但无法据此确认来源。摘要相符只证明与指定记录一致，归档持钥者也能重新封装备份。
- `--max-age` 仅用于解密和整站核验。允许 `1s` 至 `8760h` 的整秒时长，默认 `168h`。以检查结束时间 `evaluated_at` 减去归档内部的 UTC 时间 `backup_at` 计算，恰好到期仍计入。文件名、修改日期和复制时间不参与。时间在未来的归档不能入选，超出归档格式容差时会直接判为无效。

### 怎么读结果

1. **找原件。** `D2-003` 表示第二个指定目录按候选文件名的字节顺序排列后的第三项。序号只对本次检查有效。用 `archive_sha256` 再核对实际文件。PowerShell 可运行 `Get-FileHash -Algorithm SHA256 -LiteralPath 'D:\Personal\Sahara-Archives\example.tar.age'`，Linux 可运行 `sha256sum < /srv/vault/week-a/example.tar.age`，macOS 可运行 `shasum -a 256 < /srv/vault/week-a/example.tar.age`。`same_ciphertext_as` 表示相同密文的另一份副本，不会增加独立恢复时间点。
2. **在同一来源中选择。** 只有 `full` 通过的项目才参与分组。同一 `site.json` 内容及原 SIEM 流的归档归在一起。试恢复后换流的副本会单独成组。`S1` 等编号本次有效，不能替代站点身份。`latest_verified` 为该组本次通过核验的最新一份，`latest_current_within_age` 为其中时限内、当前库版本的最新一份。时间相同取本次第一项。版本 22 归档保留版本信息，请按[旧版升级与回退](site-upgrade.zh-CN.md)处理。若有缺失、失败、超限或未选项，不能推断指定范围外还有哪些恢复点。
3. **核对退出状态。** `--json` 输出 `sahara-site-backups-v1`。`status=ok` 且退出码为零仅代表完成所选层级。空目录、读取失败、材料变动、缺少指定摘要、没有选中任何文件等均会得到 `review` 和非零退出。`decrypt` 还要求至少一份未超龄。`full` 要求至少一份整站核验通过，且每个已核验来源组均有时限内的当前版本。旧备份与同组新备份可以并存。单项失败不隐藏其他成功项。参数错误或中断可能没有完整报告，须重新执行。
4. **排查并保留原件。** `key_missing` 时按原记录找回匹配密钥。`archive_invalid` 时核对原密钥、格式和介质。`site_invalid` 表示已能解密但未通过整站核验。`inputs_changed` 或 `directory_changed` 时停止写入后重查。`environment_conflict` 时改用未配置外部 AI 日志的本机终端。`workspace` 时检查临时目录和空间。如果 `temporary_cleanup_unconfirmed=true` 或发生断电，请按原站敏感级别保护临时目录，排查完毕前停止恢复。旧备份超龄时应另做新备份，不要删除旧件或修改时间。

**使用限制。** 最多 8 个已有、相互独立的本机私有目录，使用规范绝对路径。密钥目录与归档目录互不包含，均置于程序和站点之外。遵循[私有目录的位置和本机卷限制](private-dir.zh-CN.md)，包括不接受网络共享、链接、只读挂载或不受支持的卷。每个目录第一层最多 1024 个条目，含非备份文件。一次最多检查 64 个候选，超出数量预算的目录整组跳过。单个密文最多 8 GiB，一批累计最多 32 GiB，按候选密文大小计算，实际复读量会更大。请按目录分批，或改用单份 `site-snapshot verify`。`full` 逐份核验，系统临时目录不得置于备份或密钥目录内，须容纳最大一份站点并预留至少 64 MiB 余量。

报告不列文件名、目录、站点和流标识、账户、密钥或业务内容。仍含检查时间、数量、次序、失败类别、密文摘要与大小、已解密归档的时间和库版本、来源组关系，应按内部运维记录保管。

### 试恢复后怎样核对授权

清单的 `signature_verified`、`current_access_verified` 和 `release_authorized` 均为 `false`。选定原件后，按下文的 `site-snapshot verify` 和 `restore` 在全新隔离目录复核，保持副本停机。原站仍可信且已停机时，可用备份向导选项 3 完成试恢复和核对，或执行下文的 [`site-access-check --strict`](site-access-check.zh-CN.md)。

若原站丢失，只能使用原站尚在时登记、仍有效且独立签收的[灾后授权状态证明](site-access-proof.zh-CN.md)。下面的 `PIN` 是独立固定的公钥指纹，`42` 和 `RECEIPT_SHA256` 须替换为独立登记簿的最新序号和**证明文件摘要**，此处不能使用归档密文摘要。路径均替换为实际材料位置。

```sh
sahara site-access-proof verify \
  --restored /srv/isolated --archive /srv/vault/week-a/example.tar.age --key /srv/offline/keys/example.key \
  --trust /srv/trust/ops.access.pub --trust-sha256 "$PIN" \
  --proof /srv/records/example-42.access.json \
  --latest-sequence 42 --proof-sha256 "$RECEIPT_SHA256"
```

即使登记时相符，仍须另查登记后的撤销、轮换和外部身份变更。没有可靠的最新见证、记录不全或无法核对时，保持副本隔离。不要用恢复副本补签或直接上线。

## 准备工作

选择本机现有的私有目录。Unix 下建议目录权限 0700，文件权限 0600。Windows 下需要只允许当前账号、SYSTEM 或管理员组访问的 ACL。备份介质应支持硬链接。密钥和归档必须位于原站点之外，建议放在不同受控介质，单独留存密钥的安全副本。

提前检查[实际存储占用](storage-operations.zh-CN.md)。备份不压缩，至少准备一份完整数据的空间，另外预留 tar、加密和文件系统开销。验证时系统临时目录须能容纳完整恢复站点。恢复和升级则在目标父目录内创建临时站点。程序在开始复制前检查至少 64 MiB 的额外余量，不能预留其他进程可能占用的空间。

```sh
sahara site-snapshot keygen --key /secure/keys/local.key
```

生成独立随机密钥，禁止覆盖已有文件。密钥文件和备份文件名分别要求以 `.key`、`.tar.age` 结尾。持有密钥及归档的人可以读取站点内的全部配置和数据。持有密钥的人也有能力重新封装备份。必须单独控制归档写入权限，独立记录备份时间和保管历史。密钥遗失无法从站点配置找回。

## 创建和核验

1. 停止三个角色、定时检查点、维护任务及外部数据库写入器。等所有进程正常退出。不要自行删除 SQLite 的 WAL、SHM 或回滚日志。
2. 对当前版本站点执行 `doctor`，确认站点配置、注册和监听端口正常。
3. 选择新的文件名，执行创建与独立验证。

```sh
sahara doctor --site /srv/sahara/local
sahara site-snapshot create --site /srv/sahara/local --key /secure/keys/local.key --output /mnt/offline/local-01.tar.age
sahara site-snapshot verify --input /mnt/offline/local-01.tar.age --key /secure/keys/local.key
```

创建时会独占锁定站点清单，并在本机保留三个回环端口。程序核对私有权限，检查配置与注册、控制库完整性、外键、审计链、加密证据、待发记录及其密钥、队列深度、服务账号注册和操作员变更历史。之后写入带 SHA-256 文件清单的 tar 并使用 [age 标准格式](https://age-encryption.org/v1) 加密。程序使用 [age Go 库的口令接口](https://pkg.go.dev/filippo.io/age@v1.4.0)，生成及接受的最大 scrypt 工作因子均为 2¹⁸。安排验收时要给密钥派生步骤留出约 256 MiB 内存。

临时归档必须完整读到 age 数据流末尾、校验每个文件和内容清单，并重核源文件身份、大小、时间与内容后才会发布。单独执行 `verify` 还会在私有临时目录中解密、重建并检验站点。它不启动服务，也不连接原站点。普通验证成功时的 JSON 仅包含格式、操作、版本、文件数、归档内原始字节数、创建时间及恢复标记。非零退出时保留原始材料并排查空间、权限、版本与密钥。私有临时目录会在正常退出时清理，异常断电可能留下明文暂存目录，应按原站点敏感级别处理。

## 恢复到全新目录

先让原站点和待恢复站点与生产流量隔离。恢复会让管理员凭据、节点身份、操作员权限、服务账号及撤销记录回到备份时刻。**备份后发生的撤销或权限收回可能失效。** 只由具备整站恢复权限的人员在核对恢复点及风险后执行。

```sh
sahara site-snapshot restore --input /mnt/offline/local-01.tar.age --key /secure/keys/local.key --restore-to /srv/recovery/local-check --accept-identity-rollback
sahara doctor --site /srv/recovery/local-check
```

如当前权威站点仍在同一台机器上，首次启动或修改恢复副本前执行[离线授权核对](site-access-check.zh-CN.md)。严格模式下，人员、服务账号、节点、管理员或所核策略有差异，或材料无法核验，都会返回非零。缺少原站时无法据此排除撤销回退风险。

```sh
sahara site-access-check --current /srv/sahara/local --restored /srv/recovery/local-check --archive /mnt/offline/local-01.tar.age --key /secure/keys/local.key --strict
```

- 目标目录必须不存在。原站点同一组端口须已释放。默认情况下，程序在独立私有目录复验数据后，只更新恢复副本的 SIEM 流标识，并核对原业务表内容与非控制库文件保持一致。主库和临时附属文件的物理字节可变化。最后发布 `site.json`，不自动启动服务。发布中断后不要手动补齐残留目录，请选用其他新目录重试。
- 程序保留备份的控制库版本。由 `site-upgrade` 创建的版本 22 归档应使用与其匹配的旧版程序执行 `doctor`，当前程序会提示需要升级。版本 23 归档可直接使用当前程序检查。
- 核对审计记录及备份后的账号、角色、撤销、凭据轮换和节点变更，必要时重新撤销或轮换。登录会话仅存内存，旧审批记录不会自动为新会话授权。旧版政策缓存仍须通过采集器的签名、身份和时效检查。不要同时启动新旧站点或混用其角色。
- 复核未确认队列和通知死信，留意重试导致的重复投递。按[SIEM 导出说明](siem-export.md)确认新流并从零重新拉取，按事件 ID 去重。旧流游标不再适用。

## 恢复时换发本机采集端 HTTPS 证书

仅适用于 `setup --sensor-https` 或向导生成的三份标准回环文件。证书约 90 天到期，不会自动续期。趁当前证书有效时先停机、创建快照并保留经核对的授权基线。常规 `verify`、`restore` 与启动均按当前时间检查证书。若原站已停机且证书过期，优先选用证书有效期内保存的加密快照。无法取得可信恢复点时，需要由站点所有者按[自管证书流程](site-runtime.zh-CN.md)处理。

先验证原快照并在隔离的临时目录演练换发。演练成功返回 `sensor_https_renewal=rehearsed`，不会安装站点，也不产生正式回执。

```sh
sahara site-snapshot verify --input /mnt/offline/local-01.tar.age --key /secure/keys/local.key --renew-sensor-https
```

确认恢复点和身份回退风险后，再恢复到**全新目录**。保留本次输出，并在恢复站点首次启动或改动前核对授权。

```sh
sahara site-snapshot restore --input /mnt/offline/local-01.tar.age --key /secure/keys/local.key --restore-to /srv/recovery/local-renewed --accept-identity-rollback --renew-sensor-https
sahara doctor --site /srv/recovery/local-renewed
```

- 只在已解密、完成清单与完整性校验的临时副本上，允许采集端按归档创建时间验证。该时间必须不晚于当前时间。仍要核对当时的密钥、用途、签发链、回环地址及标准配置。现有控制中心的 TLS 始终按当前时间验证。纯 HTTP、自管非标准证书、已损坏的材料和不符合范围的文件不会被换发。
- 成功返回 `sensor_https_renewal=installed` 和一个 64 位十六进制的 `sensor_https_receipt`。换发生成一套新的服务器证书、服务器私钥和 CA。原快照与原站点不变。除三份标准文件，继续核验非控制库文件一致、原业务表不变和新 SIEM 流标识。最后按当前时间重新验证。恢复不自动启服，旧客户端须独立核对并配置新副本的 `sensor/sensor-ca.pem`。
- 将**本次**回执通过 `--sensor-https-receipt HEX` 传给[权限核对](site-access-check.zh-CN.md)或[已签授权基线验证](site-access-proof.zh-CN.md)。回执用备份密钥认证原清单和完整恢复清单，不包含密钥。它不能证明备份后授权没有变化，也不代表独立第三方签名。未提供回执时仍要求原证书文件一致。原站已过期时，实时权限核对可能为 `unknown`。不得据此批准切换。
- `site-upgrade`、备份向导和批量备份清点不执行换发。标准备份创建也不会放宽过期检查。新旧站点不能共用监听端口并行运行。

## 适用范围和限制

| 包含的材料 | 边界 |
| --- | --- |
| `site.json`、三个角色的私有 `.env`、控制主库、现存的两种采集队列 | 只接受一个活跃注册节点。拒绝已配对的恢复副本、非空 WAL、孤立 SHM 和回滚日志。缺失的可选队列不会被凭空创建。 |
| 操作员注册库和变更、服务账号注册与撤销标记、中心检查点核验回执 | 不包含发给个人或外部系统的登录凭据文件。此类文件应始终单独保管。 |
| SSH 主机密钥、节点策略缓存、终端健康记录及配置明确引用的站内证书、签名密钥和场景文件 | 配置引用须使用站内可移植相对路径，分隔符为 `/`。文件校验不会延长缓存或证书有效期。 |
| 独立 Agent、AI、实验、分布式节点和外部归档 | 需要单独备份和验收。站点树内出现未支持的额外文件时会拒绝打包，以免遗漏材料或纳入外部凭据。 |

清单限 8192 个文件、2 MiB，路径限 8 层、240 个 ASCII 字符，单段为字母、数字、下划线、连字符或点，最长 100 个字符。禁止路径逃逸、软硬链接、重解析点、特殊文件和大小写冲突。空目录、原始 ACL 和文件修改时间不作为恢复内容。恢复文件使用新的私有权限。锁与端口占用不能替代停止其他进程、外部写入器和旧版二进制程序，跨主机切换需由运维侧隔离原环境。

## 开发者验收

`go test -p 1 ./internal/app -run '^TestSiteBackups' -count=1 -v` 覆盖个人与自选目录、混合失败、历史版本、跨流分组、过期、材料变动、权限和中断。`TestSiteBackupsExecutable` 用真实程序在私有临时目录中创建合成站点与归档，检查三种层级、独立摘要不符的非零退出和输入保持不变。支持下文同一组固定程序及摘要参数，无需开启交互终端测试。

在源码目录执行 `go test -p 1 ./cmd/sahara ./internal/app -run '^TestWindowsMenu$|^TestBackupWizard' -count=1`。通用测试使用临时合成站点，核对归档、权限、授权变化、中断、取消、占用和文件冲突。Windows 另测共享密钥目录拒绝写入。

如需验收真实 Windows 程序，在支持 [ConPTY](https://learn.microsoft.com/en-us/windows/console/creating-a-pseudoconsole-session) 的测试机上显式设置 `SAHARA_BACKUP_WIZARD_CONSOLE=1`，执行 `go test -p 1 ./internal/app -run '^TestBackupWizardWindowsConsole$' -count=1 -v`。用 `SAHARA_TEST_SITE_EXECUTABLE` 指定已核准程序的绝对路径，并用 `SAHARA_TEST_SITE_SHA256` 提供独立确认的 64 位小写十六进制摘要。未指定程序时从当前源码临时构建。测试在一次性私有目录中创建合成站点，自动操作独立终端并核对菜单备份、归档摘要、独立验证、指定站点试恢复及严格授权检查，不读取桌面输入，不启用登录启动。
