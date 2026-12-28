# 停用、复核及重新启用本机站点

`site-retire` 面向当前数据库版本的 `setup` 受管站点。停用会创建一个空的私有标记目录。站点文件、账号、密钥、队列、程序和防火墙保持原状。命令不结束进程、不访问外部系统、不注销操作系统服务，也不清理数据。如需永久退役，还要由部署方处理服务自动启动、访问凭据、备份保管和经批准的数据销毁。

## 停用

1. 将流量入口下线，检查 `sahara storage check --site DIR` 和中心通知管理。等待采集端收到投递确认，处理通知死信及未结束的审批、撤回和重试。不能通过删除队列或忽略日志绕过检查。
2. 建议先按[登录启动说明](site-autostart.zh-CN.md)预览并移除当前用户的登记，暂停外部守护程序和计划任务，再到实际启动窗口正常停止各角色及维护任务。运行 `sahara doctor --site DIR`。若异常关机留下非空 WAL，按[受控恢复](site-runtime.zh-CN.md)处理，保留所有附属文件。
3. 按[整站快照](site-snapshots.zh-CN.md)准备站点以外的私有密钥和新的加密归档。密钥应独立保管并备有可验证副本。加密归档也应另存于独立介质。
4. 使用同一份归档和密钥执行检查，再明确确认。以下为示例，替换为实际私有路径。已有密钥时跳过第一条。

```sh
sahara site-snapshot keygen --key /srv/keys/local.key
sahara site-snapshot create --site /srv/local --key /srv/keys/local.key --output /mnt/backup/offline-001.tar.age
sahara site-retire check --site /srv/local --key /srv/keys/local.key --archive /mnt/backup/offline-001.tar.age
sahara site-retire disable --site /srv/local --key /srv/keys/local.key --archive /mnt/backup/offline-001.tar.age --confirm
```

`check` 和 `disable` 均会取得独占站点锁，检查各角色文件锁并临时保留三个回环端口。它们核验数据库、账户、已加密证据、HTTP 与 SSH 各自的普通和生命周期队列、通知投递状态。任何未送达记录或非终态通知都会阻止停用。未启动过的角色可能尚无队列文件。对已存在的队列文件还会校验完整性和深度。

在私有临时目录解开外部快照、核验身份和所有文件后，与现场文件清单逐一核对。最后重读归档散列、现场文件及标记。只有 `disable --confirm` 会创建标记。标记与站点审计密钥和归档原始字节绑定。即使包含相同数据，另一份重新加密的归档也不能代替原件。

## 复核和启用

**先单独检查停用标记。** 停用时 `status` 返回非零，使用 `set -e` 的终端可按下例查看结果。不要将非零返回值直接视为已停用。只有 JSON 同时包含 `"retirement":"disabled"` 和 `"ready":false` 时才进入下一步。缺少输出、状态为 `unknown` 或结果不符时，停止操作并查明原因。

```sh
if sahara status --site /srv/local --json
then
  printf '%s\n' '站点已就绪，请停止启用流程。'
else
  printf '%s\n' '请核对上方 JSON 中的 retirement 和 ready。'
fi
```

**核验原始归档和当前站点。** `verify` 成功时应有 `disabled=true`、`changed=false`。核对 `verified_archive_sha256` 和 `control_schema`，记录 `tls_renewal_required`、`current_user_autostart` 和后续提示。结果不含密钥、地址、账号或本地文件路径。

```sh
sahara site-retire verify --site /srv/local --key /srv/keys/local.key --archive /mnt/backup/offline-001.tar.age
```

**处理登录启动登记。** `current_user_autostart=registered` 时，`enable` 会拒绝重新启用。请用原登记用户预览下列操作，核对无误并获准后再执行带 `--confirm` 的命令。移除只影响当前用户的该项登记。随后重新执行上面的 `verify`，确认登记变为 `absent`，站点仍为停用状态。停用时已有登记的 `site-autostart status` 可能返回非零，不能代替这一步。

```sh
sahara site-autostart remove --site /srv/local --json
```

```sh
sahara site-autostart remove --site /srv/local --json --confirm
```

若本来就是 `absent`，跳过移除。遇到 `conflict`、`incomplete`、`unverified` 或 `unsupported`，先根据[登录启动说明](site-autostart.zh-CN.md)人工核对。此项检查无法覆盖其他用户、手工配置的服务和外部守护程序。

**确认后重新启用。** `enable --confirm` 再次验证归档和现场，只移除完全匹配且为空的标记目录，不启动服务。启用后若要求续期，先按下一节更新证书。证书有效时执行 `sahara doctor --site /srv/local`，复核服务账号和访问授权，确认同一节点身份没有在其他位置运行，再启动。

```sh
sahara site-retire enable --site /srv/local --key /srv/keys/local.key --archive /mnt/backup/offline-001.tar.age --confirm
```

如果命令中断或没有收到完成回执，先使用 `status` 核对标记。已停用时执行 `verify`，确认未停用且仍停机时执行 `check`，避免重复变更。创建和移除空目录各使用单次文件系统操作。停用期间普通 `doctor` 会提示停用。

### 停用期间证书过期

`verify` 和 `enable` 对于内容完全匹配的已停用站点，可以核对归档创建时的证书有效链、服务器用途、回环 IP、密钥配对和两个采集端的 CA。只有证书自然过期且历史验证通过时才会返回 `tls_renewal_required=true`。普通启动预检和整站恢复仍按当前时间检查。

在 `enable` 成功前不要修改证书文件。启用后保持所有角色停机，按下列顺序更新。

1. 经已有可信签发流程取得包含 127.0.0.1 IP SAN、允许 TLS 服务器用途的证书链和对应私钥。使用新密钥时要一起更换证书和私钥。
2. 按 `control/.env` 的 `TRAP_CONTROL_TLS_CERT` 和 `TRAP_CONTROL_TLS_KEY` 对应的站点内路径更新。若可信根已轮换，同时按 `sensor/.env` 和 `terminal/.env` 的 `TRAP_CONTROL_CA` 更新两个采集端的私有 CA 副本。相对路径以角色目录为基准，保留严格的私有权限。
3. 确认 `doctor` 完整通过，使用新文件名重新创建并验证一份快照，再按[本机运行说明](site-runtime.zh-CN.md)启动。不要使用旧快照覆盖刚续期的站点。

## 失败处置及边界

| 现象 | 处置 |
| --- | --- |
| 无法确认停机或端口忙 | 查明外部守护程序、现有服务或维护任务，确认停机后重试。不会接管端口或强制停止。 |
| 版本不符 | 使用与数据库匹配且支持退役的程序。旧版受管站点先按[升级说明](site-upgrade.zh-CN.md)在新目录验证升级。 |
| 归档核验失败或与当前站点不符 | 核对原始密钥、操作回执中的归档 SHA-256 和独立副本。尚未停用时重新创建快照。已停用后禁止改写现场文件，先从匹配副本恢复缺失材料。 |
| 标记异常、原密钥遗失、现场发生变化 | 保留完整目录，包括隐藏目录和归档。核查权限与原始备份。若无法原地验证，按照整站恢复流程恢复到新目录并隔离原站点，核对身份回退风险。缺失密钥且没有其他可验证副本时没有自动解锁入口。 |

当前程序会阻止已停用站点的 `start`、`serve --site`、直接使用角色状态目录的 `serve`、常规写入维护及队列归档操作。只读容量统计仍可运行。标记用于防止受管命令误启动。旧程序、直接数据库客户端、可写入站点目录的特权人员和不遵守站点锁的外部程序可能绕过标记。恢复独立快照不会携带此后创建的退役标记，须由管理方确保同一身份不会并行运行。
