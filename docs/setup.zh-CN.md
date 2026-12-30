# 在本机安装和检查 Sahara

本文适用于原生 Sahara 可执行文件。从下载包解压后，始终在**程序所在目录**打开终端。Windows 用 PowerShell，Linux 和 macOS 用本机终端。下方按系统分列的命令无需安装到 `PATH`。使用同一个操作系统账号完成安装、预检和启动。

如果希望将已核验的当前程序装到新私有目录，可先使用[离线安装程序向导](wizard-install.zh-CN.md)。需要独立批准的程序摘要。向导不会替换已有文件，安装完成后切换到新程序所在目录继续自检和配置。

首次使用推荐在 Windows 运行 `.\sahara.exe self-test`，通过后执行 `.\sahara.exe local`。Linux 或 macOS 对应 `./sahara self-test` 和 `./sahara local`。这会使用与程序分开的默认个人目录，详见[向导和双击菜单](setup-wizard.zh-CN.md)。若需分步创建、自选目录或无浏览器安装，使用以下流程。

## 一、创建站点

选择**程序目录之外的本机私有目录**。下面示例假定程序已解压到独立文件夹。若程序就位于示例目标的上级目录中，请改用另外的持久位置。登录启动会拒绝包含站点的程序目录。旧版默认值 `sahara-local` 相对于当前工作目录，请显式指定 `--site` 避免误放到解压包内。

图形化安装时运行以下对应命令，按终端给出的一次性本机链接进入[安装向导](setup-wizard.zh-CN.md)。若希望读取原始证据时必须另一人同意，可在向导中勾选该选项，或为下面的 `setup` 命令添加 `--require-evidence-approval`。随后按[人员管理与取证](operator-access.zh-CN.md)分别创建证据员和审批员。**向导、交互安装和无人值守安装三选一。**

```powershell
.\sahara.exe wizard --site "$env:LOCALAPPDATA\Sahara-Site"
```

```sh
./sahara wizard --site "$HOME/Sahara-Site"
```

交互方式会依次询问新目录、节点 ID、中心端口、Web 采集端口和 SSH 端口。最后输入 `yes` 确认。直接回车或输入结束会取消创建。

```powershell
.\sahara.exe setup --site "$env:LOCALAPPDATA\Sahara-Site" --interactive
```

```sh
./sahara setup --site "$HOME/Sahara-Site" --interactive
```

无人值守安装可以显式指定各项设置。以下示例使用默认值，和上面的交互方式任选其一。

```powershell
.\sahara.exe setup --site "$env:LOCALAPPDATA\Sahara-Site" --node-id edge-01 --control-port 9000 --http-port 8080 --ssh-port 2222 --json
.\sahara.exe doctor --site "$env:LOCALAPPDATA\Sahara-Site" --json
```

```sh
./sahara setup --site "$HOME/Sahara-Site" --node-id edge-01 --control-port 9000 --http-port 8080 --ssh-port 2222 --json
./sahara doctor --site "$HOME/Sahara-Site" --json
```

- 父目录须已存在。目标目录必须是新目录。创建命令不会启动服务、添加系统服务、修改防火墙或覆盖已有站点。
- 初次创建会注册一个节点，写入中心审计记录，分别生成 HTTP 和 SSH 的身份配置。中心默认采用观察模式。两个采集进程属于同一注册节点，共用节点密钥，使用不同的传感器 ID。SSH 命令内容录制默认关闭，连接生命周期记录默认开启。
- 此模式只在 `127.0.0.1` 上运行。默认中心使用本机 HTTP，允许同机用户访问监听端口。多用户设备应先评估本机其他账号的访问范围。远程或拆分部署请按站点部署指南独立配置服务身份、TLS 和网络边界。
- `site.json` 保存节点和端口信息，最后创建。中心配置与数据库在 `control/`，两个采集器分别使用 `sensor/` 和 `terminal/`。妥善保管三份 `.env`、数据库及后续生成的密钥。不要将这些目录加入版本库或附到支持请求。
- `serve --site` 只读取本站点该角色的配置，忽略工作目录的 `.env`、常规环境变量覆盖和 `SAHARA_BIND`。它拒绝同时指定 `--host`、`--port` 或 `--state-dir`。若设置了外部 AI 日志的 `TRAP_AIDECOY_DATABASE`、`TRAP_AIDECOY_GATEWAY` 或 `TRAP_AIDECOY_EVIDENCE_KEY`，请在独立的干净终端里操作。

### 可选 · 为采集端启用 HTTPS

首次创建时，在向导勾选“采集端使用 HTTPS”，或为 `setup` 添加一次 `--sensor-https`。可与 `--interactive`、`--enable-mcp` 或 `--require-evidence-approval` 组合。下面的例子使用全新目录，不要对已创建的站点重新运行。未设置或显式使用 `--sensor-https=false` 时保持 HTTP。`site.json` 和 `setup --json` 仍只记录原来的节点和端口。

```powershell
.\sahara.exe setup --site "$env:LOCALAPPDATA\Sahara-Site" --sensor-https --enable-mcp
```

```sh
./sahara setup --site "$HOME/Sahara-Site" --sensor-https --enable-mcp
```

按默认端口，Web 采集端只接受 `https://127.0.0.1:8080`，管理台仍是 `http://127.0.0.1:9000`。SSH 端口不变。MCP 开关独立，开启时沿用相同的采集地址。使用不同端口时以向导或终端给出的实际地址为准。只允许本机连接，证书只匹配 `127.0.0.1`，不要改用 `localhost` 或 `::1`。

创建时在私有的 `sensor/` 内生成三份不同文件。`sensor-cert.pem` 仅含服务端叶证书，`sensor-key.pem` 是私钥，`sensor-ca.pem` 是该站点的签发者公钥证书。**客户端只需要第三份。** 临时签发者私钥不落盘。程序不修改浏览器或系统的信任设置。请仅在专用客户端针对本站点指定 `sensor-ca.pem`，勿关闭证书校验或把私钥传给客户端。HTTPS 不限制同机其他用户访问采集端，不要提交真实凭据。

### 可选 · 创建带 MCP 合成目录的新站点

默认关闭。要体验 MCP，可在向导勾选“启用本机 MCP 合成目录”，或在创建站点的 `setup` 命令上加一次 `--enable-mcp`。例如下面的命令使用单独的新目录，和前面的创建方式任选其一。交互安装可同时加 `--interactive`，确认前会显示两个本机地址。批量创建时，`--json` 仍只返回原有的站点清单。

```powershell
.\sahara.exe setup --site "$env:LOCALAPPDATA\Sahara-MCP" --enable-mcp
```

```sh
./sahara setup --site "$HOME/Sahara-MCP" --enable-mcp
```

新建时仅在 `sensor/.env` 中写入 `TRAP_MCP_ENABLED=true`，保持 `TRAP_MCP_RESTORE_ENABLED=false`。中心和 SSH 节点不启用 MCP。原有站点不会因升级、重新运行向导或设置同名环境变量而自动开启。要在已有站点更改此选项，先正常停机并做好[整站加密备份](site-snapshots.zh-CN.md)，在原私有文件中将唯一一行 `TRAP_MCP_ENABLED` 的值改成 `true` 或 `false`，保持文件权限，运行停机预检后重启。整站快照保留创建快照时的配置，恢复副本不要和原站点同时启动。

两个入口沿用采集端的协议和回环端口，无需开放防火墙或新增服务。**同机用户可以访问，交互会产生观测记录。** 只用本机合成资料，不要输入真实业务数据、管理员令牌或其他凭据。若无法信任同一设备上的其他用户，请保持关闭。

## 二、启动与首条观测

在程序目录运行第一条命令。程序执行停机预检，确认中心就绪后再启动两个采集器。保持该终端打开。在同一程序目录另开一个终端运行第二条命令，核对三角色状态。自选目录时，把下面所有 `--site` 的值改为实际的完整路径。Windows 也可双击程序选择 8，确认已有站点后再操作。

```powershell
.\sahara.exe start --site "$env:LOCALAPPDATA\Sahara-Site"
.\sahara.exe status --site "$env:LOCALAPPDATA\Sahara-Site" --json
```

```sh
./sahara start --site "$HOME/Sahara-Site"
./sahara status --site "$HOME/Sahara-Site" --json
```

`status --site` 会按本站配置验证采集端，`sensor_tls` 表示采集端使用的协议，`control_tls` 单独表示控制中心的协议。更多故障说明见[整站运行](site-runtime.zh-CN.md)。下面三条逐项检查命令适用于默认的 HTTP 站点。启用采集端 HTTPS 后请跳过第二条，改用下文的专用检查。自定义端口请使用 `site.json` 中的值。

```powershell
.\sahara.exe health --url http://127.0.0.1:9000/readyz
.\sahara.exe health --url http://127.0.0.1:8080/_sensor/healthz
.\sahara.exe terminal-health --state-dir "$env:LOCALAPPDATA\Sahara-Site\terminal"
```

```sh
./sahara health --url http://127.0.0.1:9000/readyz
./sahara health --url http://127.0.0.1:8080/_sensor/healthz
./sahara terminal-health --state-dir "$HOME/Sahara-Site/terminal"
```

第三条命令沿用普通配置加载方式，请在没有其他站点环境变量的终端使用。若进程刚启动，等首次同步后再检查。

如果使用采集端 HTTPS，可在支持单次指定 CA 的本机客户端核对健康状态。以下示例要求已安装 curl。若客户端无法为该请求配置专用信任，请使用内置的 `status --site`，不要绕过验证。

```powershell
curl.exe --noproxy "*" --cacert "$env:LOCALAPPDATA\Sahara-Site\sensor\sensor-ca.pem" https://127.0.0.1:8080/_sensor/healthz
```

```sh
curl --noproxy '*' --cacert "$HOME/Sahara-Site/sensor/sensor-ca.pem" https://127.0.0.1:8080/_sensor/healthz
```

要发起一次合成观测，可在 Windows 运行 `.\sahara.exe local --site "$env:LOCALAPPDATA\Sahara-Site" --sample`，Linux 或 macOS 运行 `./sahara local --site "$HOME/Sahara-Site" --sample`。命令按站点协议访问，会写入事件并计入统计。然后打开 `http://127.0.0.1:9000/`，仅在自己的中心界面输入 `control/.env` 内的 `TRAP_ADMIN_TOKEN`，核对节点心跳，在“事件检索”中按“精确事件 ID”查找结果。不要把管理员令牌输入采集页面。

### 核对已启用的 MCP

以下列出默认 HTTP 示例。启用采集端 HTTPS 后，请在能指定专用 CA 的客户端使用 `https://127.0.0.1:8080/mcp/readonly` 或 `https://127.0.0.1:8080/mcp`。若选择了其他端口，请使用向导给出的实际地址。MCP 客户端应连接采集端，控制台和安装向导使用不同端口。

| 客户端入口 | 用途 |
| --- | --- |
| `http://127.0.0.1:8080/mcp/readonly` | [2026-07-28 只读入口](mcp-readonly.zh-CN.md)支持发现、合成资源、提示和订阅。没有工具调用。 |
| `http://127.0.0.1:8080/mcp` | [2025-11-25 兼容入口](mcp-compatibility.zh-CN.md)支持初始化、有状态会话、资源、提示和已有合成工具。 |

1. 站点就绪后，按上文使用对应的协议检查 `/_sensor/healthz`。启用时可见 `mcp` 和 `mcp_readonly`，关闭时两者均省略。不要用浏览器地址栏直接测试 MCP，普通网页 GET 无法完成只读协议发现。
2. 用支持 2026-07-28 的本机客户端在只读入口调用一次 `server/discover`，再用 `resources/list` 查找 `ops://staging/release`，用 `resources/read` 读取这项合成发布。预期环境是 `staging`。不用提供密钥。若客户端只支持旧协议，使用第二个入口并先初始化。
3. 在控制台的“运营报告”中展开[协议运行状态](protocol-health.zh-CN.md)，选择对应节点。等待心跳后刷新，核对发现、资源列表与读取次数。一次干净的三步请求应各增加一次，客户端自动发现和重试也会计数。若中心状态未知，先检查心跳和策略，不要把未知当作零次。
4. 正常停止后再启动，进程计数会重新开始。已保存的事件仍受本站留存与审批策略约束。要关闭时按上一节的停机流程修改配置。

按 Ctrl+C 正常停止整站，正常重启复用相同的 `start` 命令。需要手动管理各角色时，把启动命令中的 `start` 依次改为 `serve control`、`serve sensor` 和 `serve terminal`，分别在独立终端执行，停机时反向停止。请勿与整站启动混用。使用[加密快照](site-snapshots.zh-CN.md)备份本站点，升级先阅读[版本迁移](site-upgrade.zh-CN.md)。

## 三、停机预检

`doctor` 只检查已停机的本地站点。检查期间持有站点监督与维护的两个独占租约，并短暂绑定三个回环端口，不接受客户端连接，结束后释放。即使端口空闲，其他受管进程正在启动或维护时也会报告 `site.ownership` 失败。当前控制库必须保有其原有业务、权限、审计及队列权威表和有效的全局策略记录；缺失或无效时 `database.authority` 报告失败，启动和恢复核验同样拒绝，不会自动创建空表来覆盖缺失的权威记录。诊断不写入数据库、不执行迁移、不修改权限。已有服务正在运行时请使用上面的在线健康检查。

```powershell
.\sahara.exe doctor --site "$env:LOCALAPPDATA\Sahara-Site"
```

```sh
./sahara doctor --site "$HOME/Sahara-Site"
```

| 检查 | 失败时的处理 |
| --- | --- |
| `site`、`*.config` | 核对目录、文件权限、节点身份和端口。Windows 仅允许当前账号、本机管理员组和 SYSTEM 访问私有目录及文件。Unix 私有目录和私有文件分别使用 0700 和 0600。 |
| `*.listener` | 确认没有同一站点的旧进程，检查端口占用。新站点可使用三项端口选项另选空闲端口。 |
| `cross_role`、`node.registration` | 核对两个采集器是否都已切换到该站点当前有效的注册配置，排查凭据轮换或节点撤销。不要复制中心配置给采集器。 |
| `database`、`database.schema`、`database.audit` | 确认中心正常停机、使用兼容版本且保留原始审计密钥。只读备份后可能留下零字节 WAL 和对应共享内存索引，预检允许这一状态。非空 WAL 或回滚日志需先做离线恢复，切勿直接删除日志。 |
| `control.tls` | 默认显示 `disabled`。若使用 HTTPS，应在三份配置中统一修改控制 URL，在中心配置证书和私钥，分别为两个采集器配置明确的本地 CA 文件。|
| `sensor.tls` | 默认显示 `disabled`。启用后核对采集端三个私有文件、证书链、有效期及 `127.0.0.1`。剩余不足 30 天会警告，过期或密钥不匹配时拒绝正常启动。 |

**控制中心如果也要启用 HTTPS，需另行配置。** 使用覆盖 IP 地址 `127.0.0.1` 的独立证书。修改三份 `TRAP_CONTROL_URL` 为 `https://127.0.0.1:9000` 或所选端口。在控制目录中设置 `TRAP_CONTROL_TLS_CERT`、`TRAP_CONTROL_TLS_KEY`，两个采集目录分别设置 `TRAP_CONTROL_CA`。相对路径从各自角色目录开始计算。预检会校验密钥对、信任链、IP 和有效期，叶证书剩余不足 30 天时发出警告。使用自有 CA 时，浏览器和普通 `sahara health --url` 客户端也须信任该 CA。

`doctor --json` 的 `passed` 可用于自动化，任一 `fail` 导致非零退出码。输出包含程序版本、期望的数据库版本及成功读取的实际版本。未满足前置条件的检查会标记为 `skipped`。预检通过只代表当前停机检查成功，仍需在启动后核对服务、事件和交付。

创建中断且缺少有效 `site.json` 时，不要对原目录反复初始化。先保留原目录排查。全新安装可以选择另一新目录重试，已有数据的站点应通过备份恢复。

### 采集端证书到期前的维护

安装时签发的证书有效期为 90 天，启动、重启和登录自启都不会续期。请在 `sensor.tls` 提示剩余不足 30 天时安排停机。先停止所有角色及自启，再按[整站备份手册](site-snapshots.zh-CN.md)把最新归档和备份密钥保存在站点外的不同私有目录。确认归档可用后，按实际情况选择一种方式。

**保留原站目录。** 由管理员准备经批准、可验证 `127.0.0.1` 的新证书、匹配私钥及 CA。在停机的原站 `sensor/` 下更换 `sensor-cert.pem`、`sensor-key.pem`、`sensor-ca.pem`，保持私有权限和原配置引用。不要把旧文件、备份或临时文件留在角色目录内，多余文件会使整站快照失败。更换后运行 `doctor --site` 做停机预检。自有证书由签发方管理后续续期。

**在新目录换发整套本机证书。** 仅适用于使用标准文件名、在备份时仍有效的安装程序回环证书。先演练，成功后再决定是否恢复。下面的路径仅作示例，恢复目录必须不存在，父目录须为已准备好的私有目录。恢复会把身份及撤销记录带回备份时刻。

```sh
./sahara site-snapshot verify --input /vault/site-01.tar.age --key /keys/local.key --renew-sensor-https
./sahara site-snapshot restore --input /vault/site-01.tar.age --key /keys/local.key --restore-to /srv/isolated --accept-identity-rollback --renew-sensor-https
```

第二条命令成功后，单独保存输出的 `sensor_https_receipt`。原站文件保持不变。副本首次启动前，带上这次回执做[授权核对](site-access-check.zh-CN.md)。若原站已过期，核对将返回未知。请修复权威原站，或凭事先签收的[授权状态证明](site-access-proof.zh-CN.md)复核登记时点，并独立核清之后的授权变化。缺少佐证时继续隔离，切勿同时启动两站。

切换前核对新站目录、端口和访问授权。更新专用客户端使用的 `sensor-ca.pem`，再按上文的健康检查确认 HTTPS 和已启用的 MCP。采集端换证不改变控制台协议，也不会更新控制端证书。
