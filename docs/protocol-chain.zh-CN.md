# Sahara 跨协议只读评审

同一项副本维护评审可以从 HTTP 首页进入，完成导出预览后转入 SSH，完成副本预览后领取 MCP 回执。也可以从 SSH 登录通知直接进入副本预览并领取 MCP 回执。两条路径均从服务实际返回的说明发现下一步。

| 阶段 | 客户端看到的入口或操作 | 中心保存的事实 |
| --- | --- | --- |
| HTTP 发现与评审 | 首页中的导出评审链接、会话内工单、候选清单及版本变化 | 通过新版预览后签发 SSH 引用，关联签发事件 |
| SSH 登录与评审 | `cat /etc/motd` 查看说明，有 HTTP 引用时执行 `opsctl queue REFERENCE`，直接登录时执行 `opsctl queue` | 兑换记录绑定 SSH 会话，校验新版选择后签发 MCP 引用 |
| MCP 回执 | 初始化会话，调用 `tools/list` 后向 `read_review_receipt` 传入 `reference` | 记录 SSH 到 MCP 的兑换事件。SSH 含有效 HTTP 兑换时另记三协议完成 |

HTTP 和 SSH 仍使用旧版的规则保持与反转对照。HTTP 使用严格 JSON 参数，SSH 的 `opsctl` 仅存在于 Sahara 的模拟终端。MCP 回执与原有恢复工具各自独立。控制中心无需模型服务。

## 本机运行

需要 Linux、Go 仓库要求的工具链、Bash 和系统自带 OpenSSH。预构建包可跳过两条构建命令。

~~~bash
go build -o sahara ./cmd/sahara
go build -o workflow-init ./deploy/workflow-init
./workflow-init -chain "$HOME/sahara-protocol-pilot"
./deploy/start-local.sh "$HOME/sahara-protocol-pilot"
~~~

三个监听地址均为回环。HTTP 首页是 `http://127.0.0.1:18080/`，SSH 是 `127.0.0.1:12222`，MCP 是 `http://127.0.0.1:18080/mcp`。管理台监听 `127.0.0.1:19000`，令牌位于试点目录中的 `control/.env`。初始化只接受新目录，首个节点策略有效一小时，重启时只运行启动脚本。

工作台“跨协议交接”显示两个阶段的签发和兑换，并可按“三协议完成”筛选。会话详情的交接区域可跳到关联的签发或兑换会话。数据保留到期后，相关会话链接可能消失。

## 已有节点启用

先备份中心数据库和配置，升级控制端，再升级同一注册节点下的 HTTP 和 SSH 探针。交接表最初在 schema 13 引入，独立控制中心启动时会迁移所支持的旧库到 schema 23。`setup` 站点须单独[升级到新目录](site-upgrade.zh-CN.md)。回退前按[恢复手册](recovery-operations.md)核对升级前检查点以及此后新增的确认记录。独立部署时，在两个角色各自的私有配置中同步以下交接选项。保持各自的角色身份和独立状态目录。

~~~ini
TRAP_HTTP_JOB_ENABLED=true
TRAP_SSH_JOB_ENABLED=true
TRAP_MCP_ENABLED=true
TRAP_WORKFLOW_CHAIN_ENABLED=true
TRAP_WORKFLOW_SSH_ADDRESS=ops.example.test:2222
TRAP_WORKFLOW_MCP_URL=https://portal.example.test/mcp
~~~

SSH 与 MCP 地址是展示给访问者的固定部署配置，由运营者填写。控制端和探针不会连接这些地址。节点必须使用一致的注册身份。HTTP 地址仅允许回环试点，跨主机使用 HTTPS。启动探针后，为节点设置交互验证策略、打开挑战并配置采样。已兑换 HTTP 引用的 SSH 会话继承签发时的样本资格，避免二次独立抽样。直接登录 SSH 仍按自身会话抽样。

### 采集端使用私有 HTTPS 时

以本机独立试点为例，保留 Web 端口 18080 和 SSH 端口 12222。停机后仅在 `sensor/.env` 按[采集端 HTTPS 手册](http-compatibility.zh-CN.md)配置证书、私钥和专用根。不要把 `TRAP_SENSOR_TLS_*` 写进 `terminal/.env` 或控制中心。将 **两个探针** 各自已有的交接地址同步改为下列值，不追加重复项。

~~~ini
TRAP_WORKFLOW_SSH_ADDRESS=127.0.0.1:12222
TRAP_WORKFLOW_MCP_URL=https://127.0.0.1:18080/mcp
~~~

客户端从 `https://127.0.0.1:18080/` 进入，先确认采集端证书含匹配的 IP SAN，门户和 MCP 客户端各自指定相同的公开根副本。SSH 独立核对主机公钥。SSH 复核后必须返回上面的 HTTPS 地址，返回地址或信任根不符时应暂停并检查两个角色的配置，不要跳过证书验证、改用明文或跟随重定向。交接回执使用 `/mcp`，独立的只读目录入口不提供此工具。服务器不会根据当前连接替另一个进程改写 URL。

上面的 `workflow-init -chain` 默认生成 HTTP 配置。启动脚本打印的 HTTP 端口标签不会检测协议，改用 HTTPS 后请用指定根证书的客户端检查 `https://127.0.0.1:18080/_sensor/healthz`。仅为 `setup` 启用 HTTPS 和 MCP 目录不会自动发布业务场景、开启挑战或启用跨协议交接。完整的本机合成实例可运行[设备检修交接三客户端验收](device-handoff-acceptance.zh-CN.md)，不需要修改日常站点。

## 数据与失败语义

- 引用最多有效十分钟，和注册节点、目标协议、策略版本及到期时间绑定。双方经过不同网络出口时，中心通过有效引用验证交接，因此一次兑换表明持有引用，不能确认操作者身份。
- 签发、兑换、事件及告警在中心事务内保存。相同事件 ID 的投递重试保持幂等。新请求重复兑换、错误协议、不同节点、过期或策略变更都会失败。若首次预览响应丢失且前端没有复用其投递事件，重新开始本次评审即可取得新引用。
- 只有正确预览可签发下一跳。引用只用于合成任务，后续不具备业务写入权限。原有提交接口继续返回拒绝。交接不会把会话标为 AI，也不会单独触发高优先级告警。
- 控制端记录兑换摘要和事件外键，也保留含合成引用的签发响应，便于安全地重发。应沿用原有数据库权限、访问审计与备份管理。测试轨迹以占位符代替原始引用。
- 需要停用时先将策略切到观察，再关闭 `TRAP_WORKFLOW_CHAIN_ENABLED` 并重启探针。数据库和已留存的历史交接继续可查。

端到端比较使用真实的基线与新版服务，详见[实验目录](../eval/protocol-chain/README.md)。原有部署规范见[多阶段实施方案](agent-implementation.zh-CN.md)。

## 2.14.0-dev 开发构建与回退

本分支的控制库使用 schema 23。发布标签 v2.10.1 对应 schema 11，主干构建 `0c0a41d` 对应 schema 12。两者都显示 2.10.1，请记录旧二进制摘要并核对备份中数据库的 `PRAGMA user_version`。

用 `sahara version --json` 检查当前版本 `2.14.0-dev` 和 `control_schema`，再与归档中的 `release-provenance.json` 和管理概览的 `build` 比对。升级前停写并使用旧版 `sahara backup`，另行保全配置和审计密钥。旧版已配对库须通过新版 `restore` 恢复到空目录，核对审计、证据和确认清单后重新配对新副本。只恢复早期检查点会丢失此后确认的数据。回退至 schema 15 的适用条件和终态导出步骤见[恢复手册](recovery-operations.md)。

## 任务链统计

调查 API 和调查包的 `workflow_tasks` 沿已核实的交接关联任务，记录源事件、目标协议、策略窗口及证据缺口。管理概览的 `workflow_summary` 和 `sahara_workflow_*` 指标按保留的任务起点去重。SSH 续接不会再计为直入。历史缺边进入未知片段计数，仅凭同 IP 或相同客户端特征不会合并任务。只有留存事件支持的阶段才计数，过期、未入样及服务不可用保留各自原因。历史缺乏可核实展示和主动停止时保持未知。

调查返回的 `workflow_behavior` 记录判定版本、任务及证据事件。按会话分开呈现保持组和反转组的首次选择、重试、沿用旧版、纠错和已核实停止。会话缺少留存事件时不把第一个剩余选择当成第一次选择。客户端自报形式仅为自动化线索。保留的脚本与受控模型轨迹可用 `go test ./internal/workflow -run Behavior` 离线重放，旧版重试口径与新版口径可以对照。

新版探针记录实际生成的 HTTP 评审链接和 SSH 提示，并关联同一匿名会话。展示计数反映服务端生成或写出入口，仍无法确认对端已阅读。可核对的未入样请求单列为 `not_sampled`。展示后没有请求的任务、受控实验中的明确停止和线上未知退出各自保留原义。
