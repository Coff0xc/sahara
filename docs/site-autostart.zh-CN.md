# 本机站点的当前用户登录启动

通过 [setup 或安装向导](setup-wizard.zh-CN.md) 创建的本机站点可以选择登录时启动。默认关闭。只支持 Windows 当前用户和 Linux 的 systemd 用户管理器。控制中心、HTTP、SSH 沿用三个回环端口，不开放额外端口，不提升权限。

第一次使用请先手工运行一次 [整站启动](site-runtime.zh-CN.md)，确认 `sahara status --site DIR` 能看到三个角色，然后正常关停。执行登记的账号应当与使用站点的账号相同。若使用默认个人站点，可先用 `sahara local --show-path` 确认绝对路径。

## 查看、预检和登记

以下示例的 `DIR` 替换成站点目录。含空格的路径要放在引号内。请从准备长期使用的 Sahara 程序位置运行。

```sh
sahara site-autostart status --site DIR --json
sahara site-autostart plan --site DIR
sahara site-autostart enable --site DIR
sahara site-autostart enable --site DIR --confirm
sahara site-autostart status --site DIR
```

| 命令 | 实际动作 |
|---|---|
| `status` | 只读查询当前用户、该目录对应的登记。已登记时核对程序和站点配置。运行中也可查询 |
| `plan` 或 `enable` | 停机预览，要求站点可独占并通过限次重启的启动前检查。没有 `--confirm` 不写登记 |
| `enable --confirm` | 重做停机预检，仅创建缺失的登记。相同登记重复执行不产生第二项。遇到其他内容拒绝覆盖 |
| `remove` | 只预览卸载范围，可在站点运行中或退役后执行 |
| `remove --confirm` | 仅移除原样匹配的当前用户登记，保留程序、站点文件、备份及当前进程。登记已缺失时无需操作 |

所有管理命令均支持 `--json`。输出包含 `scope=current_user`、管理器、登记名、登记状态、站点停用标志、是否预览及实际变更。`offline_preflight_passed` 只在成功完成停机预检时为真，`status` 和 `remove` 不执行该预检。目录标为 `active` 表示看到有效清单且无退役标记。**登记、站点启用、当前进程就绪是三个不同状态。** 判断运行情况请另用 `sahara status --site DIR --json`。

登记不调用外部脚本、不写登录凭据，不保存管理员令牌。系统启动管理器会持有可执行文件和站点的绝对路径及一段变更校验值。不要将秘密放入文件名或目录名。命令输出只含由路径计算的登记名，不显示登记内容。路径需要稳定、程序目录与站点分开。拒绝不适合跨平台直接传参的双引号、控制字符、百分号和美元符号，避免网络共享、路径别名和临时目录。

## Windows

用普通用户窗口执行。选择固定本地盘，程序及其所在目录须通过 Sahara 私有 ACL 检查，站点继续使用安装时的私有目录。请先核验正式制品，再将其放在仅本人、系统和管理员能访问的位置。过长的命令会在登记前被拒绝，请选择较短的稳定路径。

管理器使用当前用户 `HKEY_CURRENT_USER\Software\Microsoft\Windows\CurrentVersion\Run` 下的单个 `Sahara-…` 值，设置普通字符串，不创建机器级服务、计划任务或强制启用策略。Windows 的命令行上限为 260 字符，本程序按 UTF-16 单元执行保守检查。系统可能延迟运行。[Microsoft Run 键说明](https://learn.microsoft.com/en-us/windows/win32/setupapi/run-and-runonce-registry-keys)

下次登录后，启动的 Sahara 控制台可见。使用 Ctrl+C 正常关闭。注销或强制关闭窗口可能中断有序退出，维护前请主动停止并检查。系统策略或用户的“启动应用”设置可以阻止运行，本程序不会覆盖这些设置。若启动窗口过早退出，在普通终端执行 `sahara doctor --site DIR` 和 `sahara start --site DIR --restart-limit 2` 查看停机原因。

## Linux

使用有 systemd 用户管理器的普通本地账号。程序应为当前账号或系统所有的普通可执行文件。程序、站点和用户配置目录及其上级目录不得允许组或其他用户写入。自定义 `SYSTEMD_UNIT_PATH` 的环境不支持新登记。请在登录会话和管理命令中使用同一个 `XDG_CONFIG_HOME`。该变量未设置时默认使用 `$HOME/.config`。[systemd 用户单元搜索路径](https://www.freedesktop.org/software/systemd/man/latest/systemd.unit.html)

登记会在用户配置目录的 `systemd/user` 下创建私有的 `Sahara-….service`，再在 `default.target.wants` 下创建指向它的相对链接。`default.target` 于用户管理器启动时拉起相应服务。已运行的用户管理器可能跨登录保留，本程序不设置 linger，不代替用户执行 `systemctl`。[systemd 用户默认目标](https://www.freedesktop.org/software/systemd/man/latest/systemd.special.html)

如需在当前会话中加载并启动，先从 `site-autostart status --json` 取得 `name`，将示例中的 `UNIT` 替换为完整单元名。进行后两步前，请确认没有手工启动同一站点。

```sh
systemctl --user daemon-reload
systemctl --user start UNIT
systemctl --user status UNIT
sahara status --site DIR --json
```

`Type=simple` 让父进程保持前台。`KillMode=mixed` 配合 125 秒停止期限，先由父进程协调采集器与中心关闭。用户管理器对服务的启动判断不能代表应用就绪。[systemd.service](https://www.freedesktop.org/software/systemd/man/latest/systemd.service.html)、[systemd.kill](https://www.freedesktop.org/software/systemd/man/latest/systemd.kill.html)

维护前使用 `systemctl --user stop UNIT` 并等到停止。移除登记后运行 `systemctl --user daemon-reload` 更新当前管理器看到的单元。用户配置目录、其他服务与共享目录都会保留。[systemctl 命令参考](https://www.freedesktop.org/software/systemd/man/latest/systemctl.html)

## 启动时会检查什么

1. 系统启动入口调用固定的 `site-autostart launch`。它要求当前用户的精确登记仍然有效。旧启动参数在登记移除后失效。没有任意程序路径、额外命令或脚本选项。
2. 站点持有整站组锁和停机维护锁。程序校验本机站点、三个角色的占用情况、端口、数据库版本、TLS、快照范围、审计历史及队列。正式启动前重读登记并核对程序、站点清单和三份角色配置的摘要。发现退役标记、旧版本或未处理 WAL 时停止。预览不会写入重启历史。
3. 通过后复用 `start --restart-limit 2` 的生命周期。每个父进程最多重启两次已经就绪后异常退出的子进程组。首次启动失败不会反复重试，不自动回放 WAL。父进程退出后，系统单元也不无限重启。按[整站运行与恢复](site-runtime.zh-CN.md)查看 `restart_history` 和检查点恢复要求。
4. 程序内容与本机配置变更校验用于发现漂移。它不是下载制品的真实性验证。程序路径下的文件一旦被替换，系统会先加载该文件，本机制不能保护已被控制的账户或阻止被替换的程序执行。请保护程序目录、用户配置和系统策略。预览不保证未来登录时的写权限、资源可用性或服务管理器设置。

## 卸载、退役、升级与故障恢复

```sh
sahara site-autostart remove --site DIR
sahara site-autostart remove --site DIR --confirm
sahara site-autostart status --site DIR --json
```

建议**先移除登录启动，再停止服务**，防止在维护中途被下一次登录唤起。按需完成[备份恢复](site-snapshots.zh-CN.md)、[整站升级](site-upgrade.zh-CN.md)或[停用](site-retirement.zh-CN.md)。系统登记位于站点之外，站点备份不会创建、迁移或删除它。若在同一路径恢复完全相同的配置，未曾移除的旧登记仍可能匹配。新目录恢复后先验证身份和数据，再从新目录重新预检并明确登记。

`site-retire` 报告 `current_user_autostart`，只核对当前用户的 Sahara 登记。停用保留登记，但阻止启动。检测到匹配的有效登记时，重新启用前须先移除。`unverified`、`incomplete`、`conflict` 表示需要核实系统状态。手写服务、其他用户、其他启动管理器和其他配置目录不在检查范围内。

| 状态或故障 | 操作 |
|---|---|
| `absent` | 当前用户的这个登记名没有对应内容。其他部署可能仍在运行 |
| `registered` | 存在匹配格式的登记。确认命令成功，再单独检查实际就绪 |
| `stale` | 程序、位置或配置改变。检查来源，预览移除，确认移除后再登记 |
| `incomplete` | Linux 单元已写入但没有目标链接。预览移除后清理本项，再重做登记 |
| `conflict` | 存在格式不符的同名内容、非预期链接或权限异常。保持原件，按登记名通过系统工具人工核对 |
| `unknown` 或写入中断 | 先重查状态。系统写入与报告输出可能在不同时间完成，不要根据输出丢失推断未变更 |
| 登记与实际运行不符 | 核对当前账号、程序路径、端口及系统策略，再执行 `doctor`。不要覆盖监听器或删除数据库附属文件 |

## 本次验证范围

在私有临时站点与模拟管理器上验证登记、重复操作、冲突、程序与配置变更、退役及重新启用。配套的三进程回环测试从模拟登记启动实际程序，并验证移除登记不会停止当前服务。测试不写真实注册表，不安装系统服务，不改变本机开机或登录设置。正式发布前仍需在隔离系统镜像验证真实登录、注销、系统策略、用户管理器重载与重新启动。

```sh
go test ./internal/app -run 'TestSiteAutostart|TestSiteRuntimeLocalExecutable/login_registration' -count=1
```
