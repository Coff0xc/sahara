# 单机公网节点部署

部署前用 `sahara version --json` 对照发布清单 `release-provenance.json` 中的版本和控制库 schema。在隔离目录用经过验证的备份演练[升级与回退](../docs/recovery-operations.md)。目标 Linux 主机的 Docker、systemd、防火墙和公网入口需要现场验收。

`compose.standalone.yaml` 默认在专用 Linux VM 上运行 `control`、HTTP `sensor`、SSH `terminal` 和 `aidecoy` 四个服务。完整首次部署使用下述 provision 脚本，同时启动 `compose.admin.yaml` 中的访问门禁与 TLS 入口。可选 `public-ai` profile 会额外启动 `serve publicai`，它与 `aidecoy` 是两个不同实现，见[公开 AI 适配器](../docs/public-ai-adapter.md)。生产备份脚本支持默认四服务拓扑，或加上正在运行的 `public-ai` 后形成五服务拓扑；后者的独立 outbox 也会进入一致快照。其他扩展服务（包括根目录 `compose.yaml` 的 Trial `trials` profile）不在支持拓扑中，见[备份恢复说明](../docs/backup-recovery-v2.4.md)与[试验运维手册](../docs/trial-operations.md)。备份验证会在隔离目录检查制品，不会把数据库安装到生产卷，也不替代真实恢复演练。

配置项见[配置参考](../docs/configuration.md)，命令见 [CLI 参考](../docs/cli.md)。schema 8 到 11 的迁移边界见[升级手册](../docs/upgrade-2.9.md)，早期发布/回滚约束见 [v2.4 发布说明](../docs/release-v2.4.md)。

| 服务入口 | 默认端口 | 边界 |
| --- | --- | --- |
| 宿主管理 SSH | 22 | 仅管理网，业务地址不应接受宿主登录 |
| HTTP 蜜罐 | 80 | 对外提供合成内容 |
| SSH 蜜罐 | 2222 | 虚拟终端及配置诱饵 |
| 低交互诱饵 | 6379／2121／3306／2525 | Redis／FTP／MySQL／SMTP，当前 standalone 模板随 sensor 启动并发布 |
| HTTPS 管理入口 | 443 | 默认回环，独立账号门禁和中心管理员令牌 |
| HTTPS AI API | 8443 | 合成模型列表和 chat completions，固定响应 |
| 中心／AI 内部上游 | 9000／9083 | 仅宿主 `127.0.0.1`，不直接公开 |

## 上线前核对来源

业务地址必须是宿主已配置的专用 IPv4。将下文的 `BUSINESS_IPV4` 换成该地址。原生进程分别指定 `serve control --host 127.0.0.1 --port 9000`、`serve sensor --host BUSINESS_IPV4 --port 80` 和 `serve terminal --host BUSINESS_IPV4 --port 2222`，沿用各自的角色配置和状态目录。非特权 HTTP 可改用 8080。不要全局设置 `SAHARA_BIND`。`serve --site` 固定使用回环，公开部署应切换至分角色配置。普通 socat 转接会让探针看到转接端，不能靠客户端传入的 XFF 恢复历史来源。

已有 Compose 部署在 `release.env` 和 `admin.env` 中分别设置相同的 `TRAP_PUBLIC_BIND`，清除 shell 中同名覆盖，按变更流程重建对应服务。不要重跑首次部署脚本。管理 HTTPS 默认回环，单独管理地址用 `--admin-bind MANAGEMENT_IPV4`。先确认独立运维通道和证书方案，默认 ACME 要求验证方能到达 443，内网或回环部署需另行安排 TLS 验证，否则共用证书的 8443 也会受影响。

在对外开放前检查本地监听快照。下例仅解析标准输入，不连接网络、不修改规则。Docker 仅通过端口映射发布时可能没有监听进程，此时应另核对端口映射。宿主 22 由 sshd 或其 socket 管理，Compose 不会隔离它。先确认备用管理通道，再限制管理监听地址并复核 IPv4、IPv6。

新部署必须用 `--management-cidr` 指定主机实际看到的管理客户端 IPv4 网段，单个固定出口可用 /32。宿主规则仅允许该网段新建到 22、443 的外部连接，拒绝外部 IPv6 管理连接。通过 sudo 时未必保留 SSH_CONNECTION，务必从独立控制台核对出口地址。升级旧部署时先用 `python3 deploy/apply-network-policy.py host --management-cidr MANAGEMENT_CIDR --render` 离线检查，再同步更新 sahara-host-firewall.service 的 ExecStart 和 ExecReload 参数。不要直接加载缺少管理规则的 nft 模板。使用内部证书或 DNS 验证，公网验证方无法经管理端口完成证书验证。

```sh
sudo ss -H -lntp | python3 deploy/check-listeners.py --business-ip BUSINESS_IPV4 --http-port 80 --ssh-port 2222
```

验收时用两个不同出口的授权客户端分别访问 HTTP、SSH，逐探针对照新会话的匿名来源标识。若仍相同，检查中间代理或源地址转换，保留限速并暂停按地址处置。探针看到回环或共享出口时，未归属的 SSH 登录不能按相同地址补归到某个会话。

## 首次部署

先在专用 Debian bookworm／trixie 主机核对软件与防火墙现状，将已审查发布目录放入 `/opt/sahara/releases/RELEASE_ID`，构建或导入已验证镜像并记录 digest。`bootstrap-host.sh` 安装宿主依赖，要求现有 sshd 监听 22；`provision-production.py` 需要 root、Docker、nftables 和 Python bcrypt。以下占位值必须替换为实际发布路径、固定镜像摘要、TLS 主机名或 IP：

```sh
sudo bash /opt/sahara/releases/RELEASE_ID/deploy/bootstrap-host.sh
sudo python3 /opt/sahara/releases/RELEASE_ID/deploy/provision-production.py \
  --release /opt/sahara/releases/RELEASE_ID \
  --image REGISTRY/IMAGE@sha256:VERIFIED_DIGEST \
  --host TLS_HOST --public-bind BUSINESS_IPV4 --management-cidr MANAGEMENT_CIDR
```

provision 会安装宿主与出口规则、配置 Docker 启动依赖、生成受限环境文件和独立证据密钥、编译初始场景、注册节点、发布 Web 诱饵并启动服务。它保留已有 secrets，但会写部署配置及宿主规则；已有业务安装应按发布说明逐项迁移，不能把首次部署脚本当作无条件升级器。

默认配置保存在 `/opt/sahara/release.env`、`/opt/sahara/admin.env` 和 `/opt/sahara/secrets/`。`hub.env` 提供中心密钥，`node.env` 保存注册返回的节点配置，`aidecoy.env` 提供独立 `TRAP_AIDECOY_EVIDENCE_KEY`，`access.env` 提供外层登录配置。密码文件、原始 key 和环境文件应只在受限运维路径读取，不输出到报告或版本库。

## 登记名额和分批扩容

新中心默认 20 个登记名额，可用 `--max-nodes` 设置 1 至 64。首次安装仍只创建一个节点。旧中心不会自动扩容，需在受控配置中核对 `hub.env` 的 `TRAP_MAX_NODES` 并按维护流程重建中心。其他设备应独立登记、安装并确认 HTTP 心跳。不要在多台设备复用同一份节点配置。

在“蜜罐群”按领域或关键字筛选目录，选择“分批扩容”，核对目标节点、每项服务的目标副本数、新增上限和每批节点数。每个实例是一个节点上的一条合成 HTTP 路由。相同服务只能在不同节点增加副本。以各探针实际声明的容量为准，缺省为 24，0 表示停用。普通容器监听 `0.0.0.0`，不能使用超过 24 的槽位。仅隔离回环探针可在自己的角色配置中设置 `TRAP_SWARM_SLOTS` 至 64，监听端口必须与 `TRAP_HTTP_PORT` 一致。

预览只计算计划。逐批批准并核对当前版本回执、策略与本机自检。就绪不代表外部可达。停止后续批次不会撤销已提交的版本。撤回时在画布移除对应服务或节点，核对发布差异，并等待探针确认新版本。离线节点在重新连接前无法确认回收。

## 场景与必需配置

`release.env` 用于 Compose 插值，至少包含下列实际值；容器的 `env_file` 由这些路径分别指定：

```dotenv
SAHARA_IMAGE=REGISTRY/IMAGE@sha256:VERIFIED_DIGEST
TRAP_HUB_ENV_FILE=/opt/sahara/secrets/hub.env
TRAP_NODE_ENV_FILE=/opt/sahara/secrets/node.env
TRAP_AI_ENV_FILE=/opt/sahara/secrets/aidecoy.env
TRAP_SCENARIO_DIR=/opt/sahara/secrets/scenario-v1
TRAP_NODE_ID=public-01
TRAP_PUBLIC_BIND=BUSINESS_IPV4
TRAP_HTTP_PORT=80
TRAP_SSH_PORT=2222
```

`TRAP_SCENARIO_DIR` 是必填完整编译目录。默认场景 `northstar` 有 `ops`（SSH）、`portal`（Web）、`inference`（AI）三个角色，诱饵 key 有效期 90 天。SSH 服务固定读取 `ops` 的虚拟文件；Web 发布后的真实地址保存在 `secrets/publications.json`，不等于场景声明的文件路径。修改场景应部署新的完整版本并校验相关文件与发布映射。

所有单机 Compose 操作使用随版本交付的 `standalone-compose.sh`。原生 Docker Compose 优先使用宿主 shell 中的同名变量，可能覆盖站点显式配置的 0。脚本在启动 Compose 前清除继承的 `TRAP_AIDECOY_EXCERPT_BYTES`，保留站点 `release.env` 的取值。请在该文件直接填写十进制整数，避免引用外部变量。私有的 `aidecoy.env` 仅用于服务环境。

AI 服务只读挂载 `gateway.json` 中的哈希凭据，独立写入 `ai-events.db`；中心以只读挂载查看证据。standalone 默认关闭正文摘录。经站点审批后，可在 Compose 使用的 `release.env` 中设定 `TRAP_AIDECOY_EXCERPT_BYTES` 为 1–512，再重建 `aidecoy`。设为 0 并重建可停止新摘录，既有记录按站点留存流程处理。journal 默认容量 100000 且初始化后固定，满额返回 503 `journal_capacity_reached`，没有自动清理／轮换或在线扩容。一般持久化失败返回 503 `recording_unavailable`。容量耗尽时保留原库、密钥和一致快照，不要改库中容量或删除事件来恢复健康。容量和恢复流程见[AI 诱饵说明](../docs/ai-decoy-v2.4.md)。调用 key 可证明使用了某个投放材料，不能直接证明操作者是 AI。

## 网络和启动

`br-sah-public`（172.30.80.0/24）承载中心、HTTP 和 SSH；`br-sah-ai`（172.30.81.0/24）单独承载 AI API。宿主 Caddy 通过回环 9083 提供 8443 入口；中心无需跨桥访问 AI 服务。public 桥内可通信，应用认证仍是必要边界。

出口规则允许 public 桥内部必要通信和已建立连接的回复，拒绝来自两个桥的新宿主、跨桥和外部连接。所有运行容器显式配置本地 DNS，防止通过 Docker 的宿主 DNS 转发绕过边界。网络名称、子网、挂载或代理地址变化必须同步调整并重新验收。不要把无关工作负载加入这些桥。

只有完成配置与网络校验后，才按已保存 release 配置启动或重启：

```sh
sh /opt/sahara/deploy/standalone-compose.sh --env-file /opt/sahara/release.env config --quiet
sh /opt/sahara/deploy/standalone-compose.sh --env-file /opt/sahara/release.env up -d --wait
docker compose --env-file /opt/sahara/admin.env \
  -f /opt/sahara/deploy/compose.admin.yaml up -d --wait
```

防火墙必须先于诱捕服务生效；停止或维护出口服务前先停止诱捕服务。当前默认部署不启用真实模型外调或通知外送，也没有无缝故障转移。

## 验收、备份与回滚

宿主运行 `scripts/verify-deployment.py`，独立测试机运行 `scripts/verify-scenario.py`，再核对管理端证据及访问审计。验证 22 与 2222 分工、443／8443 的 TLS、9000／9083 无法外部直连，以及主机／Docker 重启后的隔离。详见 [部署复核及验收范围](../docs/production-review-v2.4.md) 和 [发布门禁](../docs/release-v2.4.md)。

升级前保存中心一致快照、独立 AI journal、HTTP／SSH 队列、以及启用 `public-ai` 时的独立 public-ai outbox、SSH host key、env 与证据密钥、场景／发布映射和镜像配置清单，并复制到独立受限存储及验证恢复。中心 `backup` 不会自动包含其他卷；活动 WAL 数据库也不能只复制 `.db` 文件。

回滚先暂停新流量并保存升级后证据；只有验证兼容时才让旧镜像读取现有数据。不兼容时将旧快照恢复到新空卷，保留升级后数据。正常停止保留卷，不使用 `down --volumes`。完整顺序与生命周期队列降级限制见 [v2.4 回滚说明](../docs/release-v2.4.md#备份与回滚)。
