# 给首次备份和自检准备私有目录

`private-dir create` 只在已有父目录下新建一层空的私有目录。`private-dir check` 只读检查已有目录。两个命令都不启动站点、不读取密钥内容、不修改已有权限、不清空目录。请使用日常运行 Sahara 的本机账号。

**先准备存放位置，再让具体命令创建文件或站点。** 例如先准备 `Sahara-Backups`，让快照命令在里面创建新的 `first.tar.age`。迁移时只准备 `Sahara-Copies`，让迁移命令创建里面尚不存在的 `next`。把程序放在独立文件夹，避免直接放在个人主目录下，否则示例中的子目录也可能被判定为程序目录的一部分。

## Windows PowerShell

在解压后的程序目录打开 PowerShell。建议在本机个人应用数据目录下分别准备备份、密钥、报告和迁移副本。下列命令每次运行一行。若已有同名目录，跳过相应 `create`，改用 `check` 检查。

```powershell
$backup = Join-Path $env:LOCALAPPDATA "Sahara-Backups"
$keys = Join-Path $env:LOCALAPPDATA "Sahara-Keys"
$reports = Join-Path $env:LOCALAPPDATA "Sahara-Reports"
$copies = Join-Path $env:LOCALAPPDATA "Sahara-Copies"
.\sahara.exe private-dir create --dir "$backup"
.\sahara.exe private-dir create --dir "$keys"
.\sahara.exe private-dir create --dir "$reports"
.\sahara.exe private-dir create --dir "$copies"
.\sahara.exe private-dir check --dir "$backup"
```

若 `LOCALAPPDATA` 已重定向到共享盘，或其权限未通过检查，请改用自己的本机私有父目录。不要为了通过检查修改个人资料、共享目录或系统目录的权限。

## Linux 和 macOS

在程序目录打开终端。常见的个人主目录即使对其他人可读，只要属于当前用户、允许本人读写访问且组和其他人均不可写，也能作为新目录的父目录。若主目录路径包含符号链接，请先核实实际本机路径。

```sh
backup="$HOME/Sahara-Backups"
keys="$HOME/Sahara-Keys"
reports="$HOME/Sahara-Reports"
copies="$HOME/Sahara-Copies"
./sahara private-dir create --dir "$backup"
./sahara private-dir create --dir "$keys"
./sahara private-dir create --dir "$reports"
./sahara private-dir create --dir "$copies"
./sahara private-dir check --dir "$backup"
```

## 使用已准备好的位置

以下是 Windows PowerShell 示例。Linux 和 macOS 用户把 `.\sahara.exe` 改为 `./sahara`，并把文件路径中的反斜杠换成 `/`，例如 `"$reports/first.self-test.json"`。目录变量沿用上面的定义。每条命令运行成功后再继续。

1. 报告使用全新的绝对路径，以 `.self-test.json` 结尾。自检用单独的临时站点完成本机演练。

   ```powershell
   .\sahara.exe self-test --output "$reports\first.self-test.json"
   ```

2. 首次备份时先生成独立密钥。已有备份密钥请继续妥善保管，切勿覆盖。这里只展示同一设备上的分目录使用方法。正式备份还应将密钥及归档分开保管在受保护的独立介质上，验证设备损坏后仍能恢复。

   ```powershell
   .\sahara.exe site-snapshot keygen --key "$keys\site.key"
   ```

3. 确认站点已正常停机。`local --show-path` 仅显示默认个人站点路径。手工指定过其他站点时，以实际目录为准。把 `SITE_ABS_DIR` 替换为真实站点绝对路径，然后按[整站快照手册](site-snapshots.zh-CN.md)创建并验证快照。

   ```powershell
   .\sahara.exe local --show-path
   .\sahara.exe site-snapshot create --site "SITE_ABS_DIR" --output "$backup\first.tar.age" --key "$keys\site.key"
   .\sahara.exe site-snapshot verify --input "$backup\first.tar.age" --key "$keys\site.key"
   ```

4. [版本迁移](site-upgrade.zh-CN.md)、[独立中心迁移](control-upgrade.zh-CN.md)和试恢复使用 `"$copies\next"` 等从未存在的目标。不要提前创建 `next`。其他需要私有父目录的导出命令仍会检查各自的文件后缀、权限、可用空间、密钥和业务要求。

## 检查范围和失败处理

- 只接受规范的本机绝对路径，支持中文和空格。拒绝盘根目录及其直接子目录、相对路径、点号或上级路径段、末尾分隔符、通配符、网络路径、链接和目录重定向。避免使用程序目录、系统目录、桌面同步文件夹、个人主目录本身、登录和密钥配置目录、站点和受管安装目录。
- Windows 使用固定本机卷，要求持久 ACL 和硬链接支持。父目录与目标目录均须通过 Sahara 的私有访问检查。创建时使用受保护的 ACL。检查会请求读取目录和添加子项的权限，期间不会添加文件。Linux 和 macOS 新目录按 `0700` 创建并检查本人所有权及读写访问。若系统策略额外收紧权限，复核仍可能失败。
- Linux 当前识别常见 ext、XFS、Btrfs、F2FS、ZFS、overlay 和 tmpfs 类型，macOS 检查本机挂载标志。网络卷、FUSE 或无法确认的挂载可能被拒绝。通过文件系统类型或权限检查不能证明底层介质独立、持久、已加密或未被同步。不要把临时目录、内存盘、容器临时层当作唯一备份。
- 检查只查看路径及权限、已知受管状态标记和当前可用空间。不试写，不验证已有文件、完整备份容量、未来可写性或恢复结果。操作期间不要移动或替换父目录。
- 已存在的同名文件或目录会使 `create` 失败。父目录不存在时先准备上一级。若提示权限不足，另选受自己管理的已有父目录。若创建后复核失败，程序保留已创建的目录，不会自动删除内容。停止写入并重新检查。

## 自动化

```powershell
.\sahara.exe private-dir check --dir "$backup" --json
```

成功时退出码为 0。失败时退出码非零。`--json` 向标准输出写入单个 `sahara-private-dir-v1` 对象，不回显路径、用户名、文件名或密钥。检查 `ok`，不要只依据 `created` 判断成功。`free_mib` 是当前卷剩余容量的整数 MiB，不代表可恢复的备份大小。

| `code` | 处理建议 |
| --- | --- |
| `created`、`checked` | 创建或检查成功，继续对应业务命令。 |
| `missing`、`missing_parent`、`exists` | 核对目标及父目录，按需切换检查或新建。 |
| `usage`、`path`、`link`、`not_directory` | 核对命令参数和绝对路径，避开文件、链接、别名和设备名。 |
| `reserved`、`managed` | 改到程序、系统和站点之外的个人目录。 |
| `permissions`、`access`、`parent` | 使用有权管理的本机目录，排查共享权限或只读策略。 |
| `volume`、`space` | 更换支持权限和所需容量的本机磁盘。 |
| `changed`、`cancelled` | 现场已变化或操作中断，重新检查。 |
