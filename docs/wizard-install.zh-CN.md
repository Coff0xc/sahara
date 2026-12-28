# 离线安装 Sahara 程序

使用已取得并核验的 Sahara 原生程序，可以通过浏览器向导将它安装至全新的本机私有目录。安装命令只复制当前运行程序，校验新文件并设置相应的平台文件权限。已有程序和站点无需迁移，可直接按[本机运行手册](setup.zh-CN.md)使用。

## 准备程序和安装位置

1. 根据设备的操作系统和架构取得相应的 Sahara 程序。从独立可信来源取得**该程序文件本身**的 SHA-256 值（64 个十六进制字符），例如由可信发行方核准的文件校验清单。如果是开发预览，按[预览包核对手册](local-preview.zh-CN.md)确认来源及材料的适用范围。摘要一致仅证明文件字节一致，发行方身份和签名需要独立核验。不要用压缩包、校验清单或本机自行计算的值代替可信来源的预期摘要。
2. 选择自己管理的本机磁盘。上级目录已存在且通过所有权、权限和卷检查，目标目录尚未创建。安装目录须与程序当前目录、默认站点、其他受管数据及密钥目录独立。请避开网络卷、符号链接、重定向目录、系统目录、同步文件夹及已有文件夹。Windows 目标卷还须支持本机 ACL 和硬链接。Linux 和 macOS 目标卷不能禁止执行程序。
3. 确认父目录有足够空间。安装需要至少当前程序大小再加 1 MiB，并且安装过程在新目录内二次核验文件。可用 `sahara private-dir check --dir ABS_PARENT` 检查上级目录的私有权限与容量；该命令不会创建目录。如果该位置不适合，请选择另一处已有私有目录。

Windows 在已解压程序所在位置打开 PowerShell。以下示例要求 `LOCALAPPDATA` 是符合向导检查条件的本机私有目录，且示例中的目标尚不存在。根据实际情况替换目标路径。预期摘要由你从独立批准的材料复制粘贴。

```powershell
$expected = Read-Host '独立批准的 sahara.exe SHA-256'
$target = Join-Path $env:LOCALAPPDATA 'Sahara-Program-2.14'
Get-FileHash -LiteralPath '.\sahara.exe' -Algorithm SHA256
.\sahara.exe wizard --install-dir "$target" --program-sha256 "$expected"
```

Linux 或 macOS 从已解压程序目录打开本机终端。下面使用主目录下一个尚未创建的程序目录，也可以按实际设备改为其他合规的绝对路径。路径须直接指向本机目录，不能经符号链接访问。

```sh
printf '独立批准的 sahara SHA-256: '
read -r expected
target="$HOME/Sahara-Program-2.14"
sha256sum ./sahara   # Linux
# macOS 使用 shasum -a 256 ./sahara
./sahara wizard --install-dir "$target" --program-sha256 "$expected"
```

终端中自行计算的摘要应与可信来源给出的值相同。向导会独立执行摘要检查。不允许在安装程序时同时指定 `--site`、其他程序、URL 或数据导入参数。

## 使用浏览器完成安装

1. 终端初查成功后会显示 `127.0.0.1` 的完整链接。请使用支持 Web Crypto 的现代本机浏览器打开链接，保留 `#` 后的校验信息。链接十分钟内有效，不应转发或截图分享。浏览器收到校验信息后会清除地址栏的片段。刷新或关闭页面时可从原终端重新打开尚有效的完整链接。
2. 点击「开始检查」。核对程序版本、平台、完整目标文件路径和 SHA-256。目标和摘要由终端命令固定，浏览器不能修改。需调整路径时取消后重新运行命令。
3. 勾选「我已核对目标和独立批准的程序摘要，同意安装」，点击「确认安装」。确认前向导只读检查。确认时重新核对源、目录、程序摘要、来源标记和空间，使用排他方式创建目标目录、写入暂存文件并读回复核，再发布程序。已有目录或文件出现冲突时拒绝安装。
4. 浏览器和原终端都应报告「程序已安装并核验」。任务完成后监听器退出。关闭页面，并在新程序所在的目录中打开终端。

取消或临时退出必须发生在确认之前，才能保证这次没有创建目录。安装开始后请等待终端给出明确结果。如果浏览器显示另一个页面已重新检查，请只保留一个页面并重复核对。没有完成许可、最终确认或收到确定结果时，不要尝试使用目标目录中的文件。

## 核实安装并创建站点

Windows 安装完成后可从前面终端执行以下检查，核对安装目录中的新文件摘要、版本和控制库版本。

```powershell
Set-Location -LiteralPath $target
Get-FileHash -LiteralPath '.\sahara.exe' -Algorithm SHA256
.\sahara.exe version --json
.\sahara.exe help --list
```

Linux 或 macOS 使用以下命令。安装目录内的新文件只能由当前用户使用相应权限运行。

```sh
cd "$target"
sha256sum ./sahara   # Linux
# macOS 使用 shasum -a 256 ./sahara
./sahara version --json
./sahara help --list
```

如果所用构建的命令清单包含 `self-test`，请先运行 `sahara self-test` 检查设备。包含 `local` 时，可通过[首次设置向导](setup-wizard.zh-CN.md)创建或启动默认个人站点。各系统运行命令仍采用相应程序路径 `./sahara` 或 `.\sahara.exe`。

对于暂未提供上述命令的独立开发构建，可以手动使用 `sahara wizard --site NEW_DIR` 创建站点，选择程序目录以外的独立新路径，然后运行 `sahara doctor --site DIR`。预检成功后，以 `sahara start --site DIR` 明确启动并核对状态。已有站点无需重新创建。

程序安装只交付当前版本的一个可执行文件。没有修改系统 `PATH`、防火墙、签名信任或用户登录启动设置，未创建站点及授权配置。登录启动需按[当前用户登录启动](site-autostart.zh-CN.md)单独核准。升级已有数据或程序版本应按[离线更新](offline-updates.zh-CN.md)和[本机站点升级](site-upgrade.zh-CN.md)的适用范围办理。

## 安装失败和退出使用

| 向导或终端结果 | 操作 |
|---|---|
| 程序或摘要无法核验 | 从独立批准的发行材料核对所选平台、原始文件及其摘要。不要忽略检查或自行替换预期值。 |
| 上级目录或磁盘不合规 | 使用本人管理且符合本机权限要求的已有目录。按设备策略核对本地卷和可用空间。 |
| 系统来源标记或执行策略无法核验 | Windows 若源程序带有 `Zone.Identifier` 流、macOS 若带有 `com.apple.quarantine` 属性，向导拒绝字节复制，以免丢失来源标记。请遵循设备端安全审核流程取得获准使用的发行材料。向导不会删除标记、改变信任或放宽执行策略。 |
| 目标已经存在 | 保持原目录及其中所有文件，另选一个全新目录重新检查。两个向导尝试同一目标时，最多一个可以成功创建并安装。 |
| 确认前取消或链接过期 | 尚未写入时，新目录保持不存在。用另一次完整向导重新核对。 |
| 安装未完成或结果不明 | 本次已创建的目录可能留有 `.sahara.installing` 或未完成复核的程序。保留现场，检查空间和权限，不运行其中的文件。另选全新目录重试。 |

不再使用某一程序副本时，先检查是否有本站正在运行或登记了从该副本进行登录启动，正常停止站点，并按[登录启动管理](site-autostart.zh-CN.md)独立解除已登记的入口。按需要先完成[站点退役](site-retirement.zh-CN.md)和[加密备份及恢复核验](site-snapshots.zh-CN.md)。只有确认没有仍引用该程序的部署后，才通过操作系统移除不再使用的程序副本，站点数据、备份和独立密钥另行保管。这一流程不自动卸载、删除或切换现有站点。

## 验收范围

`TestWizardInstallCommand`、`TestWizardInstallPathScope`、`TestWizardInstallLinks`、`TestWizardInstallPolicy`、`TestWizardInstallLateChanges`、`TestWizardInstallIncomplete`、`TestWizardInstallConcurrent` 和 `TestWizardInstallConfirmation` 使用独立临时目录覆盖指定摘要、目标范围、权限、来源标记、输入变化、确认、冲突及并发。macOS 的扩展属性独立测试为 `TestWizardInstallDarwinQuarantine`。Windows 如当前账号无法创建符号链接，需将有关用例的跳过单列记录。

`TestWizardInstallBrowser` 使用固定 SHA-256 的实际候选程序与隔离 Chromium 浏览器，依次检查安装成功、核对后取消、核对后出现同名目录三个操作，在 1440、390、320 像素宽度检查页面布局，最后执行已安装副本的 `version --json`。各平台的通过证据仍须以相应的实际测试结果为准。此向导覆盖本机便携程序的离线安装，系统级安装器、自动联网更新、正式签名和不同硬件上的持续运行需按[产品验收](production-acceptance.md)另行验证。
