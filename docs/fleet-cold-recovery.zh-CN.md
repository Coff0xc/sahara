# 拆分部署的设备冷备与隔离恢复

适用于[批量签发](fleet-cli.zh-CN.md)并用 `fleet install` 安装的设备、原批次及同一个独立 HTTPS 中心。每台设备有 HTTP 和 SSH 两个角色。**只恢复两条设备队列，启用替代设备前须重新获准。** 普通重启、原目录 WAL 恢复优先按[设备手册](fleet-device.zh-CN.md)操作。中心数据库单独使用[检查点](checkpoints.zh-CN.md)。本流程不会启动任何站点或设备。

## 1. 平时保管权限记录和中心备份

在可信中心正常运行时，由管理员使用原批次目录登记一次审计位置，随后保存包含该位置的控制库检查点。命令示例中的路径均在现有私有本机目录中。Windows 需受限 ACL，Unix 使用目录 0700 和文件 0600。替换示例中心、目录、批次及节点。证书和管理员令牌文件必须独立保管。管理员参数只传文件路径。

```text
sahara fleet witness --origin https://hub.example.invalid --ca-file admin/root.pem --token-file admin/center.token --directory batches/first --output custody/first-001.fleet.json
sahara checkpoint --state-dir center --directory checkpoints
```

- 将见证文件送交独立保管。通过可信的另一渠道保存输出中的 `witness_sha256`、序号、签发和到期时间、对应批次以及中心检查点标识。下一次为同批次登记会使较旧记录失效。若中心已登记但本地写入或签收失败，立即暂停该批次的恢复授权。核实当前中心和授权历史后重新登记并备份。
- 见证只在 72 小时内有效。对正常运行的中心，宜至少每天更新。设备授权发生变化后更新独立撤销记录、见证和检查点。不得在来源不明的回退副本上补签。**缺少外部最新记录，或无法确认最后一次登记后是否撤销了权限时，禁止启用恢复设备。** 仅凭一台已经回退的中心及其本机文件，无法证明丢失时段内未发生撤权。
- 同一批次中不同设备可以共用同一份有效见证。恢复第一台后审计链继续增长，第二台仍须核对完整链和见证所在的已验证前缀。同一设备完成恢复后，下次须重新保存该设备的冷备并登记新的见证。不要在上一轮仍有待确认设备时提前替换该批次的见证。
- 另存完整签发批次、安全配置、TLS 材料、原审计密钥和其他独立账本。设备原始 `.key` 由设备保管人独立离线保存。丢失对应私钥无法从队列备份恢复设备。密钥疑似泄露时先隔离并走撤销流程，切勿借恢复继续使用原始密钥。

## 2. 设备端停机备份

先停止本设备的两个采集角色。执行普通离线检查，发现已提交 WAL 时按设备手册用 `fleet doctor --recover` 演练后恢复，再重新检查。保留原文件，禁止删除日志或让其他进程同时写入。

```text
sahara fleet doctor --node devices/edge-01 --key keys/edge-01.key
sahara fleet backup --node devices/edge-01 --key keys/edge-01.key --archive cold/edge-01-001.tar.age
```

命令独占两个角色锁、检查回环端口及 SSH 指纹，核对事件归属、证据、普通与生命周期队列。仅归档设备回执、HTTP 队列和 SSH 队列，合计最多 2 GiB。备份使用外置设备身份作为独立域的 age scrypt 口令，工作因子 18。工具会试解包到私有临时目录，完整读取加密流至 EOF，再核对文件摘要、原始队列和身份，验证通过后才发布新归档。建议备份卷预留两份队列大小及额外 64 MiB，恢复卷预留一份完整队列及额外空间。scrypt 还需要约 256 MiB 内存和程序运行余量。

独立保存 `archive_sha256`、`backup_utc`、`pending` 及设备归属。归档中没有签发包、设备解密私钥、SSH 主机私钥、策略缓存或可复用的设备令牌。队列内仍含受保护的证据和关联数据。私有临时目录在异常关机后可能残留，应按敏感介质处理。

## 3. 离线试恢复

在受控恢复环境准备原始批次、原设备私钥、固定的 HTTPS 根和单独签收的归档摘要。该命令不发起网络请求，也不会发布可运行目录。签发包的原始交付期限可以已过，当前固定根证书仍必须有效。更换根、迁移域名或授权归属不明时停止操作。

```text
sahara fleet verify-backup --origin https://hub.example.invalid --ca-file admin/root.pem --directory batches/first --key keys/edge-01.key --archive cold/edge-01-001.tar.age --confirm-sha256 ARCHIVE_SHA256 --id edge-01
```

核对输出 `state=verified`、两角色的积压量和备份时间。解包时对实际读取的密文字节重新计算摘要并与独立确认值核对。它表示本地介质可回读，尚未检验中心当前授权。不要仅用收到的文件自行生成确认摘要。

## 4. 恢复到全新目录

1. 在网络和主机管理层隔离旧中心与旧设备。确认旧采集进程完全停止，失联设备无法接入。此程序无法代替异机断网或证明异机已停。若仍能使用原始目录，先查清归档后新增或已送达的事件，避免用旧归档覆盖更新的事实。
2. 中心丢失时，先在隔离环境按检查点手册将控制库恢复到新目录。配置原有独立 HTTPS 地址及 TLS 材料，核验人员和其他授权清单、审计、证据与原有外部签收记录。检查点恢复会变更 SIEM 流标识，需另行核对。仅恢复控制库不会自动补齐检查点之后已确认但设备已出队的事件。
3. 由授权的管理员和设备保管人在可信的替代设备上完成操作。私钥不发送给中心，管理员凭据不得留在设备工作目录。只有在独立确认**旧实例已隔离且授权历史完整**后才使用确认开关。将两段 `SHA256` 占位符替换为独立保存的真实摘要。

```text
sahara fleet restore --origin https://hub.example.invalid --ca-file admin/root.pem --token-file admin/center.token --directory batches/first --key keys/edge-01.key --archive cold/edge-01-001.tar.age --confirm-sha256 ARCHIVE_SHA256 --id edge-01 --node replacements/edge-01 --witness custody/first-001.fleet.json --witness-sha256 WITNESS_SHA256 --confirm-isolated-current
```

恢复只接受新路径及原端口。中心通过已固定的 HTTPS 身份及管理员授权，核验原始票据、最新独立见证、完整审计链、节点登记和所有代次。已撤销、手动轮换、版本与审计不符、批次不符或历史回退时拒绝。候选令牌在准备阶段无效。设备先保存受限队列、全新 SSH 主机密钥和经重新密封的候选凭据，同时核对原签发摘要、静态密钥材料和证书，与本次恢复的目标目录身份连续一致。中心在一次事务中按版本条件轮换设备令牌并记审计，旧登记立即失效。提交票据限时 10 分钟，绑定该设备、源代次、见证、归档及目标目录。只有中心再次确认当前代次和目标一致，设备重新核对本地加密包、主机指纹、角色锁及队列后，才写入与目录绑定的单独授权回执。

成功输出 `state=authorized`、`approved_version`、新 SSH 指纹和 `started=false`。核对指纹和积压后，用 `fleet doctor` 验收新目录，再按设备手册显式启动两个角色。原批次的 `fleet status` 可能显示 `changed`，因为这台设备已脱离最初的签发代次。核对 `fleet_recovered` 审计、两个角色的中心心跳和积压归零情况。SSH 指纹变化需要独立确认。

### 中断和故障

- 授权提交后响应丢失或本地授权回执尚未写入时，保持目录不动。使用上面完全相同的参数，将 `fleet restore` 改为 `fleet finish`。它重新验证归档和待确认目录，只核对已经提交的中心批准。不会再次轮换令牌。
- 未提交、确认已失效、撤销、校验失败或目录残缺时，保留现场并停止。核对中心的 `fleet_recovery_prepared`、`fleet_recovered` 和撤销记录。只有确认旧代次仍然有效且没有提交，才可按原有授权改用新目录重新开始。若已提交但丢失受封候选凭据，保留备份和独立记录，按管理流程撤销并重新登记，不得手工拼装回执、复制身份或跳过核验。
- 私有暂存目录的身份或清理结果无法确认时，命令会返回非零，即使其他回执已生成，也须检查实际设备及中心状态。保留剩余材料并按旧设备的敏感级别处理，未核实前不要继续恢复或启动。
- 旧设备离线时，即使中心已轮换令牌，旧机器仍可能运行本地服务。保持旧机器隔离，避免两个实例分别接纳不同的记录。恢复覆盖以实际保存的队列和中心检查点为界。任何未保存时段和无法核实的记录均应单列未知。

## 5. 双节点隔离验收

沿用[拆分中断演练](split-outage-acceptance.zh-CN.md)的环境和私有临时目录要求。此测试具有独立变量和报告格式，不启动真实站点。使用本次验收批准的程序及摘要，先短测，再以同一候选完成 1800 秒长测。每次报告必须使用全新绝对路径。

```powershell
$env:GOPROXY = 'off'
$env:SAHARA_SPLIT_COLD_BINARY = 'C:\private\candidate\sahara.exe'
$env:SAHARA_SPLIT_COLD_SHA256 = 'APPROVED_BINARY_SHA256'
$env:SAHARA_SPLIT_COLD_OUTAGE_SECONDS = '40'
$env:SAHARA_SPLIT_COLD_REPORT = 'C:\private\reports\cold-short.json'
go test ./internal/app -run '^TestSplitColdRecoveryAcceptance$' -count=1 -timeout 7m -v

$env:SAHARA_SPLIT_COLD_OUTAGE_SECONDS = '1800'
$env:SAHARA_SPLIT_COLD_REPORT = 'C:\private\reports\cold-1800.json'
go test ./internal/app -run '^TestSplitColdRecoveryAcceptance$' -count=1 -timeout 36m -v
```

程序在本机回环上运行一个真实 HTTPS 中心和两个独立 HTTP 采集进程。预热后登记外部见证并保存检查点。中心中断期间每 10 秒在每个节点正常读取一次状态，核对真实入队 ID 并中途重启采集进程。采样结束后停设备并分别创建、回读冷备。中心和两个设备都恢复到新目录。核对旧认证摘要在当前登记中已失效、启动前积压 ID 完全一致、后台补传后中心证据与 SIEM 位置完整、恢复后的新请求成功且没有迟到重复。

正式通过需 `format=sahara-split-cold-v1`、`passed=true`、`full_1800s_accepted=true`，采样时段至少 1800 秒。`cold_recovery` 中两项中心核验均为真，归档、启动前核对、轮换与旧登记替换各为 2。缺失、重复、异常、拒收、无法对账和最终积压均为 0。冷恢复模式下 `restart_to_*` 时间从采样完成、开始执行冷备时起算，包括停机备份、试恢复和核准。`verified_offline_before_center_start_ms` 包含停机备份和中心还原时间。短测不计入正式验收。演练的 SSH 队列为空，不覆盖真实 SSH 积压、跨机网络、断电、正式介质毁损或未经保存的记录。
