# 独立 AI 证据库的加密归档、恢复与提前扩容

适用于 `sahara serve aidecoy` 使用的 `ai-events.db`。本流程保留全部历史记录，在停机窗口创建独立加密归档，恢复到全新的私有目录。原数据库不清空、不覆盖，不会自动切换服务。容量仍有余量时即可提前扩容。

| 任务 | 命令 | 适用范围 |
| --- | --- | --- |
| 在线一致快照 | `ai-backup` | 原有 SQLite 文件快照，载荷已加密，索引等元数据仍可读，按敏感文件管理 |
| 检查现有库 | `ai-verify` | 原有逐条解密与索引检查，不需要归档密钥 |
| 已满库直接扩容 | `ai-migrate` | 原有独立数据库副本迁移，要求源库已满 |
| 整库加密与恢复 | `ai-journal archive / verify / restore` | 索引和既有证据密文一起封装。支持带独立检查点的验证、停机逐项对账、新目录恢复和提前扩容 |

**恢复只产生日志库。** 归档没有原始证据密钥、归档密钥、`.env`、`gateway.json`、场景包、服务定义、反向代理、TLS 配置、控制中心、传感器发件箱或 `publicai` 的额度数据库。重新启动时必须单独准备这些适用于当前服务的配置。不要把此流程作为整站备份。

## 一、维护窗口与密钥准备

1. 确认运行的组件为独立 `aidecoy`。在服务主机的回环地址查询原有 `GET /_aidecoy/healthz`，查看 `events`、`capacity` 和 `remaining`。按本地写入速率和维护时长提前预留余量。达到上限后，必须记录证据的请求会返回 503，历史条目不会自动淘汰。
2. 确认可以从现有密钥管理系统取回**该库历史上使用的** `TRAP_AIDECOY_EVIDENCE_KEY`。它是原有 32 字节 Fernet 密钥的带填充 URL-safe Base64 编码。不能用新的随机值替代。新命令直接读取进程环境，不自动加载 `.env`。如服务原来依赖私有环境文件或编排系统，请使用相同的受信任注入方式单独提供这个变量。不要执行来源未知的环境脚本。
3. 单独备份当前经批准的网关注册文件、场景版本、密钥版本引用和原服务参数。恢复前检查合成注册信息是否过期或已撤销。恢复日志不会延长有效期或重新授权任何身份。
4. 在独立的私有位置准备归档和密钥目录。Unix 建议目录 0700、文件 0600。Windows 配置仅限服务账号等受信主体的 ACL。文件必须是本机普通私有文件，不使用网络共享、符号链接或多重硬链接。归档、独立密钥应在源状态目录之外，归档和恢复目标卷应支持本地锁及硬链接。不要把两个密钥与归档一起分发。
5. 通过现有服务管理器排空入口，停止所有访问该证据库的写入实例，暂时关闭自动拉起。当前版本写入进程持共享锁，归档和带源库比对的验证要求独占锁。Windows 使用数据库文件上远离数据区的字节锁，支持的 Unix 平台使用目录锁，因此同目录内其他独立 AI 日志写入者也需停机。老版本或其他 SQLite 程序可能不参与此协议，仍需人工确认。普通 `ai-backup`、`ai-verify` 不要求停机锁。

以下示例使用 PowerShell。替换路径，确认或预先创建私有父目录，恢复目标 `$NewState` 必须尚不存在，并位于现有受管站点、日志、控制库及其他组件状态目录之外。若密钥管理器已为进程安全注入原证据密钥，跳过从文件读取的两行。这里的证据密钥文件只含一行原值，没有变量名。

```powershell
$State = 'D:\Sahara\aidecoy'
$NewState = 'D:\Sahara\aidecoy-restored'
$Archive = 'E:\SaharaArchives\cycle-001.ai-journal.age'
$ArchiveKey = 'F:\RestrictedKeys\ai-cycle-001.key'
$Gateway = 'D:\SaharaConfig\gateway.json'
$EvidenceKeyFile = 'F:\EvidenceKeys\original.fernet'
$env:TRAP_AIDECOY_EVIDENCE_KEY = (Get-Content -LiteralPath $EvidenceKeyFile -Raw -ErrorAction Stop).TrimEnd([char[]]"`r`n")
```

首次归档时生成独立的归档密钥，复用现有 `site-snapshot keygen` 的文件格式。使用已经保管的归档密钥时跳过此步。不得复用证据密钥，不能重新生成同名密钥来恢复已有归档。

```powershell
sahara site-snapshot keygen --key $ArchiveKey
if ($LASTEXITCODE -ne 0) { throw '归档密钥未就绪' }
```

## 二、归档并保存外部检查点

```powershell
$Receipt = sahara ai-journal archive --state-dir $State --archive $Archive --key $ArchiveKey
if ($LASTEXITCODE -ne 0) { throw '保持停机并检查原库和归档目录' }
$Summary = $Receipt | ConvertFrom-Json
$Expected = $Summary.archive_sha256
$Summary
```

归档成功返回 `status=archived`、`compared=true`、格式 `sahara-ai-journal-v1`、`schema=1`、原容量、事件数、序列高水位和密文文件的 `archive_sha256`。没有事件 ID、场景标识、请求内容或路径。将此摘要通过独立、受保护的运维记录保存，关联站点、时间及两个密钥的版本引用。异机恢复时从该记录取得 `$Expected`，不要临时对待验证的文件重新计算后直接信任。

归档按序流式写入 age，包含原序号、接收时间、索引、内容摘要、Fernet 密文及原库密钥校验值。使用原证据密钥再保护归档头和有序记录摘要。写入结束后重新读取整个文件并与停机源库逐字段比较，通过后才以不覆盖的方式发布。写入预留 64 MiB 空间。若检查点记录和文件一起回滚，或首次建立检查点前源库已被整体替换，单次校验无法证明它是最新版本。

## 三、独立验证与对账

```powershell
sahara ai-journal verify --archive $Archive --key $ArchiveKey --sha256 $Expected
if ($LASTEXITCODE -ne 0) { throw '归档验证失败' }
sahara ai-journal verify --archive $Archive --key $ArchiveKey --sha256 $Expected --state-dir $State
if ($LASTEXITCODE -ne 0) { throw '源库已变化或逐项核对失败' }
```

第一条只需归档、两个密钥和受信任的外部摘要。检查外层认证、归档和数据库版本、原密钥、序号连续性、原证据解密、规范内容摘要、索引绑定、有序记录检查点及文件末尾，返回 `compared=false`。空库也验证原密钥。

第二条要求源库仍处于停机状态，额外检查 SQLite 完整性、表与索引结构、原密钥校验值、计数、序列和每条原始存储字段。返回 `compared=true`。已经扩容的恢复库允许容量增加，数量和记录必须完全一致。继续写入后，旧归档与当前库的严格对账应失败。异机灾难恢复、原库已丢失时，可省略源库比对。

## 四、恢复到新目录

```powershell
$Restored = sahara ai-journal restore --archive $Archive --key $ArchiveKey --sha256 $Expected --restore-to $NewState
if ($LASTEXITCODE -ne 0) { throw '未确认恢复成功，请保护原件并检查目标路径' }
$Active = $Restored | ConvertFrom-Json
$Active
sahara ai-journal verify --archive $Archive --key $ArchiveKey --sha256 $Expected --state-dir $NewState
if ($LASTEXITCODE -ne 0) { throw '恢复库与归档不一致' }
sahara ai-verify --database (Join-Path $NewState 'ai-events.db')
if ($LASTEXITCODE -ne 0) { throw '日志独立验证失败' }
```

如要提前扩容，在上面第一条 `restore` 命令中加 `--max-events 200000` 等符合规划的数值，**只选择一种恢复方式**。省略该参数保留原容量。指定时不得低于原容量，最高 10,000,000 条。原库已满时直接按原容量恢复，恢复库仍无可写空间。达到最大上限后应停止继续接收，保全归档并规划后续存储，不能通过删除行释放容量。

恢复卷预检要求至少有三倍归档大小再加 64 MiB 的可用空间。实际空间还取决于 SQLite 索引、临时日志和并发磁盘使用。先检查受信任摘要，再在新建的本机私有暂存目录中按原顺序写入，全程保留证据密文。事务完成后执行 WAL 检查点，重新打开主库并重新解密归档逐项核对。通过后只向新私有目录发布 `ai-events.db`。恢复没有原地覆盖模式，原路径、原始证据和归档继续保留。

## 五、重启与回退

确认 `effective_capacity` 是恢复库的实际容量，`remaining` 是剩余条数。`capacity` 始终是归档记录的原容量。继续使用原证据密钥，并为服务指定与恢复库完全相同的实际容量。下面示例只绑定本机，使用另行准备的网关文件，默认不保留摘录。

```powershell
if ($Active.remaining -lt 1) { throw '新库没有可写容量' }
sahara serve aidecoy --state-dir $NewState --gateway $Gateway --max-events $Active.effective_capacity --host 127.0.0.1 --port 9083 --excerpt-bytes 0
```

从另一个本机终端执行 `Invoke-RestMethod -Uri 'http://127.0.0.1:9083/_aidecoy/healthz'`。先核对事件数、容量、网关凭据覆盖及健康，再恢复正式入口和服务管理配置。手动临时注入变量的维护进程结束时，使用 `Remove-Item Env:TRAP_AIDECOY_EVIDENCE_KEY -ErrorAction SilentlyContinue` 清理该进程变量。不得将密钥写入启动参数、截图或支持工单。

- 归档或恢复中断且没有成功回执时，保留原件。确认进程已结束，检查是否有未完成的 `.ai-seal-*` 或 `.ai-restore-*` 私有目录。不要把暂存库直接接到服务上。若已出现最终文件或目录，先校验，失败时改用新名称重试。
- 新库尚未接纳任何新记录且需回退时，停止新实例，通过原配置、原容量和原目录重启。已有新记录时先停止入口并分别归档两个版本，按授权流程核对分叉。工具不自动合并或丢弃任何一方。
- 发现错误密钥、未知版本、缺行、明细或接收时间对不上时，保留归档和原库，核对独立摘要、配置版本及来源。不要手工编辑 SQLite 表、递增序列或归档文件。

## 回归范围

```powershell
go test -count=1 ./internal/decoyjournal
go test -count=1 ./internal/app -run '^Test(AIJournal|AIDecoyHealth|AIVerify|AIMigrate)'
```

Windows 私有临时目录合成测试包括空库、满库、1,001 条记录、旧版本兼容性、锁冲突、在线快照、密文篡改、缺行、接收时间漂移、错误密钥、重复提交、容量约束和取消。命令行测试用独立生成的合成网关在本机回环启动两次，确认恢复后新增一条模型目录查询记录并在重启后保留。没有使用真实请求或网关，没有做跨机长期运行、千万级容量或断电耐久验收。
