# 控制中心备份、试恢复与保留

适用于开发版的 `sahara checkpoint`。它从已有控制库读取一致快照，在私有目录完成一次还原，验证审计、节点密钥、留存证据和任务交接。通过后才发布检查点。未产生过可验证的审计记录或节点密钥时，命令会报错。对未初始化的路径，普通 `backup` 与 `checkpoint` 都会拒绝创建空控制库。

## 本机站点

在站点目录的上一级运行。命令只读取 `--site` 对应站点的中心配置。下列备份目录可由程序新建。实际使用时应选择独立的备份介质，保持访问权限受限。

```text
sahara checkpoint --site sahara-local --directory control-backups --keep 7 --record-status
```

每次成功时输出一行 JSON。保存其中的 `name`、`verified_at`、`recovery`、`pruned` 和 `unverified_retained` 作为运行记录。恢复核对中的 0 条表示没有对应留存数据可验。不要将报告内的文件名改成自定义名称，文件名包含与时间和文件内容绑定的认证码。请单独保管原审计密钥。

以下命令立即执行一次，此后每轮结束 24 小时后再执行。进程需保持运行。按 Ctrl+C 可以结束等待。失败会以非零状态退出，使用进程管理器时应配置失败告警和重试。也可用系统调度器运行上方的单次命令。同一备份目录通过私有文件 `.checkpoint.lock` 加排他锁，覆盖快照生成、试恢复、发布、轮换及可选的回执更新。已有任务持锁时，新任务报忙并退出，运维稍后重试。这个私有标记始终保留，任务退出后操作系统自动释放锁。

```text
sahara checkpoint --site sahara-local --directory control-backups --interval 24h --keep 7 --record-status
```

- `--interval` 最小为 1 分钟。循环执行须设置 `--keep`，范围 1 至 1000。单次执行省略 `--keep` 表示全部保留。
- 保留数量包含本次备份。仅轮换较早、原始文件名和完整内容均能用当前审计密钥验证的检查点。文件损坏、非本密钥生成或名称不匹配时保留原文件。请关注 `unverified_retained` 及实际空间，密钥轮换后需要另行管理旧备份。
- 建议使用支持同卷硬链接的文件系统。单个控制库备份上限为 8 GiB。峰值空间包括既有备份、一份新快照、一次还原和 SQLite 临时文件。运行中断可能留下私有暂存目录。检查任务、文件和已发布检查点后再处理残留。
- 可选的 `--record-status` 在控制目录写入带认证码的 `control-backup-rehearsal.json`。管理总览、`GET /api/v1/health` 中的 `control_backup` 和指标 `sahara_control_backup_rehearsal_timestamp_seconds` 报告最后一次上报的成功时间。记录缺失时为 `unreported`，无法验证或时间超前时为 `unknown`。时间只反映这次演练，无法保证介质今天仍然可读，也无法检测整套文件被回退。轮换或回执失败时新备份可能已经发布，重试前先核对目录。

## 从指定检查点独立验证和还原

将下方 `FILE` 替换为原始文件的完整路径。仅使用第一条时，核验和还原都在临时私有目录完成。第二条将已验证的控制库发布为新目录下的 `control.db`，要求父目录已存在，目标目录尚未创建。两条命令均不启动服务、不修改原站点和当前备份回执。

```text
sahara checkpoint --site sahara-local --verify FILE
sahara checkpoint --site sahara-local --verify FILE --restore-to recovered-control
```

核验器先把主文件复制到私有暂存区，同时校验认证码。SQLite 只读取已核对的副本，原目录中的附属文件不参与恢复。还原使用独立的 SIEM 流标识，恢复副本需重新配对。若原站点不可用，可在隔离环境中通过原有受保护的配置提供 `TRAP_AUDIT_KEY`，省略 `--site`。常规部署也可以使用 `--state-dir DIR` 选择控制目录。不要将密钥写入命令参数。

**范围仅为中心数据库。** `--restore-to` 不会恢复 `operators.db`、`service-accounts/` 及其中的降权和撤销记录。控制库内的节点状态也只反映备份时点。试恢复成功不能证明当前授权有效。缺少最新独立签收材料时，保持副本隔离，不要直接启动或从旧目录拷回账号。需要整套恢复时，应提前按部署方式准备[受管整站快照](site-snapshots.zh-CN.md)或[独立中心快照](control-snapshot.zh-CN.md)，并按[授权基线](access-baseline.zh-CN.md)核对撤销、降权和轮换。

另行保留站点清单、各角色配置及密钥、TLS 材料、SSH 主机身份、各采集队列、独立 AI 日志和试验账本。按[恢复手册](recovery-operations.md)完成隔离验证、补传对账和切换，绝不直接覆盖运行中的文件。原有 `backup` 与 `restore` 仍适用于传统未加检查点文件名的快照。

底层快照采用 SQLite 的 [VACUUM INTO](https://www.sqlite.org/lang_vacuum.html#vacuuminto)。Windows 的私有目录和文件采用显式权限，参见 [Microsoft 文件安全与访问权限](https://learn.microsoft.com/en-us/windows/win32/fileio/file-security-and-access-rights)。
