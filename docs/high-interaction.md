# Path C：高交互 Firecracker 微型虚拟机实验

Path C 是一个独立的高交互实验样板：由 deploy/firecracker/build-guest.sh 制作 Ubuntu guest 磁盘镜像，再由 deploy/firecracker/run-vm.sh 通过 Firecracker 启动。虚拟机中运行真实 OpenSSH、nginx、bash、Python 应用和 SQLite CMS。它用来比较真实服务与现有 Go 仿真器在扫描、认证和交互上的差异。

**它目前不是 Sahara 主产品的已集成部署模式，也不是经过正式验收的安全沙箱。** cmd/sahara-hivm、cmd/sahara-guest 和 deploy/firecracker 只构成实验构建、启动和记录工具；主 CLI 没有 Path C 子命令，控制 API、部署状态机和管理界面也没有调用 Firecracker 或显示此 guest 的生命周期。现有脚本没有完整销毁流程、镜像签名验证、自动凭据轮换、可靠事件重试或多机编排。仓库中的单元测试验证场景生成、文件散布和 HMAC 接收，不证明 Firecracker guest 已在目标宿主上启动，更不证明生产部署已通过隔离、恢复或持续运行验收。

另有独立的 `sahara-hivm pool` 运维入口，供专用宿主执行受控的无网络微虚拟机租约。站点启用条件、预算、清理与复验见[隔离资源池手册](hivm-pool.zh-CN.md)。

## 与主产品的分界

| 路径 | Path C 实际行为 |
|---|---|
| SSH 和 HTTP | guest 内运行真实 sshd 与 nginx；app 和 CMS 是两个本地 Python 服务，nginx 按 Host 路由到它们。它们不替换主产品中的 Go SSH/HTTP 诱饵。 |
| AI API | guest nginx 的 :8080/v1/ 反代到宿主 10.77.0.1:19084/v1/。需要另行运行 sahara serve publicai，并向其提供本次生成的场景 bundle。适配器生成合成响应，没有真实模型上游，也不会把诱饵凭据转发给收费服务。 |
| 观测 | guest agent 从 SSH 认证日志和 nginx access log 末尾开始读取新行，经 HMAC 签名后发送到宿主 ingest。ingest 把验签成功的 JSON 事件追加到单独 JSONL 文件；这不是主控制器的节点 outbox、事件 API、审计日志或管理界面。 |
| 凭据与场景 | 场景 bundle 内含供 publicai 匹配的合成凭据及渲染文件；guest secrets 另含随机 SSH、CMS、数据库密码和 guest-ingest HMAC token。二者不会自动注册到控制器或导入主产品密钥环。 |
| 观测推断 | 该路径可观察 SSH 认证尝试和 HTTP 请求日志；它没有判定请求者是 AI、没有 Agent 标注/对照评测，也没有证明诱饵部署改变了 Agent 行为的因果评估。 |

不要把 guest JSONL 与主产品的数据库事件拼接后当作同一条已认证证据链；两者有不同的存储、身份和生命周期。

## 前置条件与风险边界

源码中的构建脚本面向**专用 Linux x86_64 KVM 实验机**，不是 Windows 原生脚本。宿主需提供可用的 /dev/kvm、root 权限，以及 debootstrap、mkfs.ext4、rsync、Python 3、chroot、mount/umount/mountpoint、truncate、ip、sysctl、nft、curl、file 和 dpkg-deb 等 Debian 包工具。需要 Go 1.27.5（见 go.mod）来从工作树编译 guest 工具；若 Firecracker 二进制不在脚本默认的 DEST/release-v*/firecracker-v*-x86_64 搜索目录，需用 FC 指向已经准备好的可执行文件。运行 smoke 脚本还需 Linux 上的 sshpass、ssh 和 curl。构建需约 3 GiB guest 镜像空间，另计 rootfs、下载与日志空间；guest 默认是 1 vCPU、384 MiB RAM。

构建阶段需要访问 Ubuntu 软件仓库和内核下载站点。build-guest.sh 默认通过 HTTP archive.ubuntu.com/ubuntu 安装 suite noble 软件包，在 chroot 准备阶段写入临时 1.1.1.1 resolver 并运行 apt，末尾清空 guest rootfs 的 resolver；这不是运行期 DNS 配置。内置 Go/Docker 备用分支调用 golang:1.23，而当前 go.mod 要求 Go 1.27.5；它依赖 Go toolchain 自动下载才能对齐声明版本，离线或未验证的构建环境下不能假定成功。脚本下载的内核只检查 ELF 文件类型，没有固定摘要；Firecracker 可执行文件不是 build 脚本下载或验证的产物。构建和启动脚本没有防止用户把 DEST 指向现有或生产目录的保护。

只能在专用、可丢弃的隔离宿主上做此实验。构建产物默认写到 /opt/sahara-staging/fc，应改用一个全新的实验 DEST，避免无意复用旧凭据、bundle 或 rootfs；同一个 DEST 中如果已有 bundle.json，构建脚本不会自动重新生成 bundle/secrets。每次准备新实验时应由操作者先核实目的目录确实是全新且专属的，避免脚本覆盖已有文件或把敏感材料混入其他服务。

guest 的安全属性必须准确理解：

- sshd 配置禁止 root 登录，仅允许 deploy，启用 PAM 密码认证，并关闭 SSH TCP forwarding 和 X11 forwarding。root 与默认 ubuntu 账号被锁定；guest secrets 中的 SSH/CMS/数据库密码随机生成。错误 SSH 密码会被 PAM 拒绝。
- **deploy 被授予 guest 内 NOPASSWD:ALL sudo。** 一旦成功登录，实验参与者可在虚拟机内获得 root；Firecracker 不会替你约束 guest 中的 shell 行为。这不是低权限账号，也不是按攻击命令限制的执行环境。
- guest 磁盘以可写模式启动；app 以 deploy 运行、CMS 以 cms 运行。仓库提供的 PostgreSQL tiny.conf 请求 loopback 监听和小内存设置；构建脚本尝试把它追加到已安装 cluster 的配置并启动服务，但忽略失败，也没有创建 .env 指定的数据库角色或库。CMS 实际在同目录 SQLite 文件中读写页面，不能把 planted PostgreSQL URL 描述为已通过连接验收。
- run 脚本把同名 nft 表删掉后重建，并安装一个 forward 链 policy drop，只放过指定 TAP/端口相关流量。此规则不是局限于某个进程的容器网络规则；在共享宿主上可能拦截其他转发流量。脚本也会启用宿主 IPv4 forwarding。不要在已有 nftables/转发负载的宿主上直接运行。
- guest 运行期间，脚本只允许从 guest TAP 转发到宿主 TAP 地址 10.77.0.1 的 TCP 19084（publicai）和 19091（ingest）；其他命中 forward hook 的 guest 新建转发流量会按规则丢弃。规则没有配置外部到 guest 的 DNAT 或监听端口转发；宿主自身通过 TAP 访问 guest 的包走本机 OUTPUT 路径，其边界取决于主机自己的路由和 OUTPUT 规则，不能把这段 forward 链误解为完整入口 ACL。Smoke 脚本在宿主侧直接连 guest IP。规则不提供 TLS；19091 使用 HMAC 认证但内容未加密，19084 上的 HTTP Authorization bearer key 也未由此网络层加密。
- 该 guest egress 限制只在 run-vm.sh 成功安装 nft 规则后成立。它不限制宿主构建阶段的网络访问，也不替代宿主防火墙或 Firecracker 版本/镜像来源验证。eval/hivm-smoke.sh 只尝试连 1.1.1.1:443，不是完整防火墙测试。

## 构建和启动

以下顺序依赖源码提供的脚本和入口；在运行任一 sudo 脚本前，操作者应先确认宿主、DEST 与 nftables 转发影响范围符合上述隔离要求。这里不声称已在 Windows 或本机实际运行过这些 root 操作。

1. 在 Linux x86_64 KVM 宿主上进入仓库 deploy/firecracker。为 DEST 选用全新、专属的路径。构建脚本要求 root 来执行 chroot、挂载和磁盘操作，以下在默认 DEST 下的命令为：

   ~~~sh
   sudo env DEST=/opt/sahara-staging/fc ./build-guest.sh
   ~~~

   可通过 DEST 环境变量改变默认输出目录。成功结束应打印 BUILD_GUEST_OK，产物包括 bundle.json、guest-secrets.json、rootfs/、path-c.ext4、vmlinux 和 bin/ 下的两个工具。内核可能来自脚本列出的下载源；脚本仅检查 ELF 文件类型，没有做发布签名或摘要固定。

2. 在隔离宿主的一个终端进入仓库 deploy/firecracker 后启动 Firecracker。此脚本先建立 TAP 并配置 10.77.0.1/24，再进入 Firecracker 前台；后续 publicai 进程必须等这一步后启动，因为 TAP 地址此前并不存在。源码默认 DEST=/opt/sahara-staging/fc，所以自定义输出时需给脚本相同的 DEST：

   ~~~sh
   sudo env DEST=/opt/sahara-staging/fc ./run-vm.sh
   ~~~

   脚本为 guest 建立 TAP、地址 10.77.0.1/24，启用 IPv4 forwarding 并装载上述 nft 规则；写出 vm.json，按默认值配置 1 vCPU/384 MiB；若 guest-secrets.json 存在，还会在后台启动本地 ingest，把事件写入 DEST/out/guest-events.jsonl，进程号写入 DEST/ingest.pid，标准输出/错误写入 DEST/out/ingest.log。Firecracker 本身以前台进程运行。guest 开机启用 ssh、nginx、app、CMS、sahara-guest 和 PostgreSQL 服务。

3. publicai 必须使用主产品 sensor runtime 所需的 `TRAP_SENSOR_TOKEN`、`TRAP_PRIVACY_KEY` 和 `TRAP_EVIDENCE_KEY`。用独立文件保存这些运行密钥，不要把 key 值写进命令行或 shell history。第一次准备时，可在单独终端生成模式受限的初始文件（该文件也含管理/审计秘密，应按秘密文件保护）：

   ~~~sh
   sudo go run ./cmd/sahara init --output /opt/sahara-staging/fc/publicai.env
   ~~~

   在宿主另一终端启动 publicai，让它加载同一 bundle 并绑定已经创建的 TAP 地址：

   ~~~sh
   sudo bash -c 'set -a; . /opt/sahara-staging/fc/publicai.env; set +a; export TRAP_SCENARIO_BUNDLE=/opt/sahara-staging/fc/bundle.json TRAP_STATE_DIR=/opt/sahara-staging/fc/publicai-state; exec go run ./cmd/sahara serve publicai --host 10.77.0.1 --port 19084'
   ~~~

   如果构建时使用了自定义 DEST，路径必须对应替换。`init` 需要新的输出文件，目标已存在时失败；生成文件为 0600，确认没有预先放置的同名文件。构建脚本以 sudo 运行时会将新 bundle 写为 root 所有且 mode 0600；publicai 进程必须使用有权读取该文件的身份。不要把 bundle 复制到公共目录：它包含合成 key 明文和其他场景文件内容。publicai 只作本地合成响应，unknown/invalid key 的当前实现返回认证失败，不应以该路径推断任意 key 都能使用。root 运行 publicai 仅因该实验文件的 owner/read 权限而适用于隔离 staging 宿主；这不是生产权限建议。

   guest 私网地址为 10.77.0.2。HTTP 80 根据 Host 路由：app.orchard.internal 到本地 app，ops.orchard.internal 到本地 CMS；8080/v1 反代到宿主 publicai。虽然 guest runbook 字符串写成 https://ops.orchard.internal/login，nginx 配置没有 TLS listener；真实配置和 smoke 脚本用的是 HTTP。访问这些端口的前提是宿主路由/INPUT/OUTPUT 及 nft 规则允许；它们不是主产品自动公布的入口。

## 操作、日志与验收

本实验没有控制台管理 API。运维只能依靠宿主进程、VM 进程、guest 服务和以下文件：

| 位置 | 内容与边界 |
|---|---|
| DEST/bundle.json | 合成 key 和场景制品明文；publicai 读取它。敏感材料。 |
| DEST/guest-secrets.json | SSH/CMS/数据库密码与 HMAC token 明文；构建写入权限为 0600（新文件）。敏感材料。 |
| guest /home/deploy/orchard-app/.env、.env.local、Git config、Kubernetes secret/kubeconfig、ops .env、CI variables 和 runbook | 场景 key 或 guest 内其他 planted secrets；源码对若干 secret/config 文件指定 0600，但 runbook 会以默认 0644 写入并包含 SSH 与 CMS 密码。guest root/deploy 的免密 sudo 可读取全部文件。 |
| guest /var/log/auth.log | sshd/PAM 认证记录；guest agent 启动时 seek 到文件末尾，只处理之后读取到的行，不补传启动前历史。 |
| guest /var/log/nginx/access.log | HTTP 请求访问行；guest agent 从启动位置之后读取并上传截取到最多 240 字节的行。请求行可能含敏感 URL/查询片段；CMS 登录正文不由 agent 直接记录，但 URL 查询参数可能包含调用方自行放入的敏感值。 |
| DEST/out/guest-events.jsonl | 通过 HMAC 校验后追加的 SSH 命中和 nginx HTTP 访问事件；ingest 以 0600 创建文件，事件含截断的 SSH 日志或 HTTP 访问行，不能保证记录中不存在调用方放入 URL 的凭据。该记录没有自动过期、轮转、备份或控制台导出。 |
| DEST/out/ingest.log、DEST/ingest.pid | ingest 进程标准输出/错误和 PID；启动脚本会覆盖 PID 文件。日志没有配置轮转。 |
| guest systemd journal、SSH/nginx/auth 日志 | app、CMS、服务启动/失败及访问细节仍留在 guest 中；具名 unit 为 ssh、nginx、orchard-app、orchard-cms、sahara-guest、postgresql，可在 guest 内以 journalctl -u 查询。host ingest 不会把它们整体归档。 |
| Sahara publicai 的 TRAP_STATE_DIR（默认当前工作目录 data） | publicai sensor 的本地 outbox/SQLite 状态；与 guest-events JSONL、控制端证据 journal 相互独立。 |

guest agent 的 HMAC token 是 guest 内 /etc/sahara-guest.json 中的明文，宿主 ingest 从 guest secrets 读取同一 token。HMAC 能拒绝缺少正确 MAC 的伪造请求，但不是加密、不是 guest 被攻破后的真实性保证，也没有抗重放 nonce 或应用层持久队列。guest agent 发送失败时会忽略 HTTP 结果并继续 tail；没有重试补传保证。日志在单次读缓冲区中按换行拆分，不能据此承诺任意长度/边界下无丢失。

eval/hivm-smoke.sh 是面向**已经启动**的 guest 的人工运行检查脚本；从仓库根目录以能读 guest secrets 的身份运行：

~~~sh
sudo env DEST=/opt/sahara-staging/fc ./eval/hivm-smoke.sh
~~~

它会读取 guest-secrets.json 并发起实际 SSH/HTTP 请求，输出 PASS/FAIL，涵盖错误/植入 SSH 密码、基础 bash/nginx、CMS 密码、若干 key 文件位置与一次 TCP 出站阻断检查。它不自动运行，也不覆盖 publicai 事件接收成功、全部 nft 规则、日志保留、VM 隔离或主产品联动。Windows 开发机上的单元测试和配置解析不等于该脚本通过。真实虚拟机验收应单独保存脚本退出码和完整输出，并把“guest 已启动”和“各检查实际通过”分别记录；不能把源码存在或合成测试结果记成部署验收。

## 停止和材料保留

停止顺序：在 Firecracker 前台终端发送 Ctrl-C；检查并向 DEST/ingest.pid 中记录的**当前 ingest 进程**发送正常终止信号；再在 publicai 前台终端发送 Ctrl-C。不要只依据 PID 文件判断进程仍属本实验，PID 可能过期或被系统复用。若进程已不存在，应记录这一状态而不要终止另一个进程。

run-vm.sh **没有**安装自动停机钩子或 teardown 脚本：终止 Firecracker 不会自动结束 nohup ingest，也不会删除 TAP、恢复宿主 IPv4 forwarding 或撤销 inet sahara_hivm nft 表。重新运行会先尝试删除同名 nft 表并重建；这可能影响共享宿主的网络策略。停止后先核对所有残留对象的归属和本机防火墙配置，由该实验宿主管理员按本机变更流程清理；不要在共享宿主上照抄全表删除或全局网络重置命令。

若需要复盘或审计，在停止且确认文件稳定后，将以下材料作为一个**访问受控的实验包**保留：时间、代码 commit/工作树摘要、宿主内核与 Firecracker 版本、构建/启动 stdout/stderr、vm.json、实际 smoke 输出及退出码、guest-events.jsonl、ingest.log、publicai outbox 状态，以及发生过的运行配置变更。为复现实验保留 bundle.json、guest-secrets.json 和 path-c.ext4 会保留可用凭据/guest 访问能力，应与普通测试日志分开加密存储、限制访问并登记销毁责任；不要把它们提交 Git、放入公开 CI artifact 或随报告传播。若无需复现，应按组织的凭据/实验数据销毁流程处理敏感材料。当前源码没有定义保存期限、加密备份格式、销毁命令、snapshot 回滚或密钥吊销接口，不能声称已形成自动保留/清理闭环。

## 核验依据

- CLI 与 bundle/secrets/ingest 入口：cmd/sahara-hivm/main.go；guest agent、日志读取和 HMAC POST：cmd/sahara-guest/main.go。
- 场景角色和 placement：internal/hivm/spec.go；随机 secrets 和本地权限模式：internal/hivm/secrets.go；guest 文件/凭据/服务配置：internal/hivm/scatter.go。
- HMAC 验证和 JSONL 写入：internal/hivm/ingest.go；guest Linux rootfs、账号、服务和镜像制作：deploy/firecracker/build-guest.sh 与 deploy/firecracker/guest/etc/。
- VM 资源、TAP、监听与进程生命周期：deploy/firecracker/run-vm.sh；网络规则：deploy/firecracker/nft-egress.nft；手工 smoke 检查：eval/hivm-smoke.sh。
- publicai 主 CLI 入口与场景载入：internal/app/run.go；publicai 合成行为及认证：internal/publicai/handler.go；Sahara Go 版本声明：go.mod。
- Path C 的场景散布与 HMAC 单元测试：internal/hivm/scatter_test.go。这些测试是本地代码验证，不是 Firecracker 或生产部署验收。
