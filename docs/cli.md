# Sahara 命令行参考

本页列出 `sahara` 的公开命令，按任务链接到操作手册。后半部分补充服务、备份、试验和独立网关的参数示例。Windows 使用 `sahara.exe`。配置见[配置参考](configuration.md)，运维流程见[操作手册](usage.md)。

## 通用调用规则

```text
sahara help --list
sahara help --find 备份
sahara help site-snapshot
sahara help --find recovery --json
sahara version --json
```

- 查看全部用法可执行 `sahara help`。`help COMMAND` 只列这个命令的摘要、参数和手册位置。`--find` 在命令名、分组、用途和手册名中按中英文关键词查找。加 `--json` 可获取 `sahara-command-index-v1` 结构。无匹配时退出码非零。帮助不会启动命令、读取现场配置、获取凭据或联系服务。
- 先写命令和子命令，再写选项，最后写位置参数。没有全局 `--config`、`--env-file` 或 `--state-dir`。例如 `sahara restore --state-dir DIR SOURCE` 中的选项必须在 `SOURCE` 前。路径含空格时加双引号。请勿把口令、令牌或其他秘密放进参数。
- 时长通常使用 Go 格式，如 `500ms`、`3s`、`1m`、`24h`。成功通常退出 0，错误写到标准错误。具体命令可能在非零退出时同时提供部分诊断结果。部分子命令的 `--help` 也会返回非零，不能据此判断服务健康。
- 通用配置从默认值开始。进程环境优先，然后是状态目录的 `.env` 和当前目录的 `.env`。已有的键不会被文件覆盖。站点专用与离线命令有各自的配置范围，按对应手册执行。
- 先确定站点类型，再选备份和恢复命令。原生主库备份只涵盖中心数据库。单机三角色站点、独立控制中心、外部采集节点和独立试验要分别核查。保留原件、匹配程序及独立的授权记录。验证审计链后仍需复核证据。

[新版站点签名登记、回归验签、安装及恢复](product-acceptance.zh-CN.md)

## 命令概览

### 基础与安装

| 命令 | 作用与操作说明 |
| --- | --- |
| `help` | [查看所有用法，按命令或关键词查找手册](cli.md) |
| `version` | [核对程序与控制库版本](local-preview.zh-CN.md) |
| `self-test` | [在独立临时站点测试设备](self-test.zh-CN.md) |
| `private-dir` | [检查或创建私有目录](private-dir.zh-CN.md) |
| `local` | [首次安装、启动、查询或向本机提交示例](setup-wizard.zh-CN.md) |
| `wizard` | [用浏览器安装已核验的程序或配置新站点](setup-wizard.zh-CN.md) |
| `setup-auto` | [新建本机演练站点和分层发布草案](setup-auto.zh-CN.md) |
| `setup` | [创建本机三角色站点，暂不启动](setup.zh-CN.md) |
| `init` | [为独立部署新建私有配置文件](configuration.md) |
| `capacity-plan` | [估算容量、离线积压及磁盘预算](capacity-plan.zh-CN.md) |

程序安装使用 `wizard --install-dir NEW_ABS_DIR --program-sha256 HEX`，见[离线程序安装](wizard-install.zh-CN.md)。站点设置使用 `wizard --site NEW_DIR`。

### 运行与巡检

| 命令 | 作用与操作说明 |
| --- | --- |
| `start` | [在前台启动已配置的受管站点](site-runtime.zh-CN.md) |
| `serve` | [启动一个指定的服务角色](cli.md) |
| `site-autostart` | [检查或管理当前用户登录后的自启](site-autostart.zh-CN.md) |
| `status` | [查看本机站点的运行状态](site-runtime.zh-CN.md) |
| `doctor` | [检查停机站点、配置和端口](site-runtime.zh-CN.md) |
| `health` | [对指定服务执行 HTTP 健康检查](health-operations.zh-CN.md) |
| `terminal-health` | [核实 SSH 终端快照或本机服务标识](terminal.md) |
| `support-report` | [生成脱敏排障报告](support-report.zh-CN.md) |
| `sites-status` | [按配置查询已授权的多个中心](sites-status.zh-CN.md) |
| `sites-history` | [采样并离线比较多站点历史趋势](sites-status.zh-CN.md) |
| `pilot` | [登记、签收和复核授权试点](pilot-acceptance.zh-CN.md) |
| `fleet` | [批量登记、设备交付、状态和冷恢复](fleet.zh-CN.md) |
| `site-retire` | [在验证备份后停用、检查或恢复使用](site-retirement.zh-CN.md) |

### 备份与升级

| 命令 | 作用与操作说明 |
| --- | --- |
| `backup-wizard` | [引导完成停机备份、核验和试恢复](site-snapshots.zh-CN.md) |
| `site-snapshot` | [加密备份、核验或整站恢复到新目录](site-snapshots.zh-CN.md) |
| `site-backups` | [清点多份备份并复核可用恢复点](site-snapshots.zh-CN.md) |
| `control-snapshot` | [备份、核验或恢复独立控制中心](control-snapshot.zh-CN.md) |
| `backup` | [生成中心主库的一致备份](recovery-operations.md) |
| `checkpoint` | [定期生成主库检查点或演练恢复](checkpoints.zh-CN.md) |
| `restore` | [将主库备份恢复到独立目录](recovery-operations.md) |
| `control-recovery-verify` | [复核已恢复主库的完整性、审计及证据](recovery-operations.md) |
| `regional-history` | [离线迁移和独立复核区域历史数据库](recovery-operations.md) |
| `regional-review` | [初始化专用区域恢复证据权威并独立复核确认](recovery-operations.md) |
| `regional-activity` | [停机预览、迁移并核验站内授权状态活动的区域权威](recovery-operations.md) |
| `site-recover` | [停机验证后将 WAL 写回原站点](site-runtime.zh-CN.md) |
| `upgrade-wizard` | [引导将旧站点迁移到新目录](site-upgrade.zh-CN.md) |
| `site-upgrade` | [备份并升级受管站点的副本](site-upgrade.zh-CN.md) |
| `control-upgrade` | [独立中心的停机预检、迁移与回退](control-upgrade.zh-CN.md) |
| `rollback-export` | [按指定的 15 版基准生成兼容回退副本](recovery-operations.md) |
| `update` | [核对离线签名版本、预检、安装和选版](offline-updates.zh-CN.md) |

### 人员与权限

| 命令 | 作用与操作说明 |
| --- | --- |
| `directory-review` | [离线核对目录清单与操作员授权](directory-review.zh-CN.md) |
| `operator` | [管理操作员、角色、登录资格和授权历史](operator-access.zh-CN.md) |
| `service-account` | [管理监控或 SIEM 服务账号](service-accounts.zh-CN.md) |
| `verify-audit` | [只读复核已有主库的审计链](recovery-operations.md) |
| `access-baseline` | [签收和复核灾备前后的授权状态](access-baseline.zh-CN.md) |
| `site-access-check` | [比较原站点、备份和已恢复副本的权限](site-access-check.zh-CN.md) |
| `site-access-proof` | [为指定站点备份签发或核对授权证明](site-access-proof.zh-CN.md) |

### 留存和队列

| 命令 | 作用与操作说明 |
| --- | --- |
| `storage` | [核查容量、留存、存储告警和归档清理](storage-operations.zh-CN.md) |
| `outbox-verify` | [核对节点待发队列及配套密钥](outbox-archive.md) |
| `archive-outbox` | [分段加密归档已持久化的待发队列](outbox-archive.md) |
| `verify-archive` | [用外部检查点核验分段归档](outbox-archive.md) |
| `prune-archived-outbox` | [复核归档后清理已覆盖的待发记录](outbox-archive.md) |
| `restore-archived-outbox` | [从已核验归档重建待发队列](outbox-archive.md) |
| `agent-deadletter` | [审查、封存或经审批处理 Agent 隔离队列](agent-deadletter.zh-CN.md) |
| `ai-journal` | [加密归档、核验或恢复独立 AI 日志](ai-journal.zh-CN.md) |
| `ai-backup` | [创建 AI 日志数据库快照](ai-journal.zh-CN.md) |
| `ai-verify` | [核验 AI 日志数据库及证据](ai-journal.zh-CN.md) |
| `ai-migrate` | [迁移 AI 日志容量到新文件](ai-journal.zh-CN.md) |

### 场景与通知

| 命令 | 作用与操作说明 |
| --- | --- |
| `scenario` | [合成、预览、比较和生成业务场景](scenario-management.zh-CN.md) |
| `world` | [预览或导入合成资产关系，运行和验收本地合成业务资源](world-inventory.md) |
| `scenario-verify` | [核验场景部署包及网关配置](scenario-compiler.md) |
| `status-template` | [生成样例或校验只读状态模板](status-template-v2/README.zh-CN.md) |
| `source-indicators` | [查看已批准离线来源情报的摘要和范围](offline-source-context.zh-CN.md) |
| `notification-preview` | [预览脱敏告警通知](notification-policy.zh-CN.md) |
| `notification-fingerprint` | [在本机计算通知目标的核对摘要](notification-policy.zh-CN.md) |

### 调查与交付

| 命令 | 作用与操作说明 |
| --- | --- |
| `case-key` | [新建独立的案件签名密钥和公钥](investigation-cases.md) |
| `case-verify` | [离线验签并复算案件导出](investigation-cases.md) |
| `case-compare` | [离线对照同案的两份签名导出](case-comparison.zh-CN.md) |
| `quarantine` | [对批准的本地样本做加密检疫、复核和到期管理](quarantine.zh-CN.md) |
| `report` | [生成日周月运营报告或验证已发布报告](operations-reports.zh-CN.md) |
| `verify-report` | [核验调查或独立试验报告](cli.md) |
| `analytics` | [汇总脱敏事件并按时段和协议查询趋势](analytics.zh-CN.md) |
| `siem` | [拉取、核对或交付脱敏 SIEM 数据](siem-delivery.zh-CN.md) |

### 独立研究

| 命令 | 作用与操作说明 |
| --- | --- |
| `fact-benchmark` | [离线复验合成蜜罐告警的事实与研判质量](fact-benchmark.zh-CN.md) |
| `study-baseline` | [用授权的正常任务汇总做离线行为评测](behavior-study.zh-CN.md) |
| `trial` | [登记、接纳、封存及核验独立签名试验](agent-boundary-trials.zh-CN.md) |
| `defense-lab` | [在隔离材料上复核防御策略和历史](defense-lab.md) |
| `defense-review` | [准备人工复核、检查队列及审计](defense-review.md) |
| `advise` | [为授权的本机候选建议排序](operator-advice.md) |

## 基础命令

```text
sahara help
sahara version [--json]
sahara init [--output FILE]
```

`version` 默认打印版本，`version --json` 输出 `version` 和 `control_schema`，供部署前与发布清单核对。`init` 的 `--output` 默认 `.env`，不接受位置参数。它创建密钥和初始部署环境文件，不注册节点或启动服务；目标存在则失败。新文件独占创建，父目录按 `0700`、文件按 `0600` 创建，受平台权限语义影响。stdout 不包含秘密值。

## 服务命令

### 通用服务角色

```text
sahara serve ROLE [--host HOST] [--port PORT] [--state-dir DIR]
sahara serve ROLE --site DIR
```

ROLE 为 control、sensor、terminal、agent、publicai、gateway 或 trial。

| 角色 | `--port` 缺省时 | 主要状态/秘密 | 服务作用 |
|---|---|---|---|
| control | `9000` | `STATE_DIR/control.db`；中心身份/审计配置 | 管理 API、UI、节点内部 API、metrics |
| sensor | `TRAP_HTTP_PORT`，默认 `8080` | HTTP outbox、证据/隐私密钥、可选 bundle | HTTP、可选 MCP 和低交互端口 |
| terminal | `TRAP_SSH_PORT`，默认 `2222` | 独立 outbox、SSH host key、可选 bundle | SSH 虚拟终端 |
| agent | `TRAP_AGENT_PORT`，默认 `9090` | Agent 状态和队列 | 内部 Agent gateway |
| publicai | `9084` | runtime/outbox、可选 bundle | 合成 OpenAI-compatible API |
| gateway | `9099` | 共享 `control.db` | Envoy ext_proc gRPC 决策入口 |
| trial | `TRAP_TRIAL_PORT`，默认 `9085` | 独立 `trials.db`；审计密钥 | 独立 Trial 协议 |

`--host` 默认读进程环境 `SAHARA_BIND`，空时为 `127.0.0.1`。`--port` 默认 `0`，表示选择表中端口；实际值须为 `1–65535`。`--state-dir` 默认空，沿用统一配置。没有位置参数。已有受管站点仅支持 `control`、`sensor`、`terminal` 三个角色使用 `--site`，该选项必须单独使用。日常启动整个站点请用 `start --site DIR`。Compose 发布端口与进程内监听端口是不同配置层。

### 共享多租户控制入口

```text
sahara serve control --tenant-manifest ABS_JSON --host 127.0.0.1 --port 9000
```

清单保存在本机私有文件中。每个条目指定独立私有状态目录及该目录 `.env` 中已配置的 `TRAP_ENTERPRISE_SITE`。进程环境中的其他站点配置不会继承到租户。

```json
{
  "version": 1,
  "tenants": [
    {"host": "tenant-a.sahara.localhost", "state_directory": "/private/tenant-a/control", "enterprise_site": "tenant-a/region-a/site-a/region-a"},
    {"host": "tenant-b.sahara.localhost", "state_directory": "/private/tenant-b/control", "enterprise_site": "tenant-b/region-a/site-a/region-a"}
  ]
}
```

共享入口基于精确的请求主机名选择控制实例，每个实例使用原有独立的节点、人员、管理、监控及 SIEM 认证。持久绑定写入各自签名审计，后续普通控制启动也会检查绑定。状态目录重叠、敏感路径别名及不同租户间共用核心认证密钥均阻断启动。相对配置文件路径按各自私有状态目录解释。明文监听仅允许本地回环；配置 TLS 时所有租户均须提供有效覆盖对应主机名的证书，请求主机名和 SNI 必须一致。

当前该模式承载独立本地控制库，物理副本及外部区域权威绑定尚需联合验收后启用。原有每租户备份与恢复命令分别针对各自站点目录。共享监听器的底层连接字节暂不按租户推算；各节点与运行队列仍按原站点统计。

中心要求至少 32 字符且互不相同的管理员、审计、sensor、privacy secret。节点 runtime 需要 sensor/privacy/evidence secret；注册节点还要求匹配 node/sensor ID 和 Persona seed。不要给探针中心管理员/审计密钥。完整约束见[配置参考](configuration.md)。

`TRAP_SCENARIO_BUNDLE`、`TRAP_SCENARIO_ROLE` 由 `config.Load` 读取，依次使用进程环境、状态目录 `.env` 和当前目录 `.env` 中最先设置的值。terminal 在 bundle 含多个 SSH role 时必须选择一个 SSH role。bundle 含明文投放凭据，使用受限只读挂载。跨节点凭据链要求同一 `TRAP_CORRELATION_KEY`。

`serve gateway` 直接读取 `TRAP_GATEWAY_DEFAULT_CLUSTER`（空则标签 `default`）和 `TRAP_GATEWAY_DEBUG`（精确 `true` 开启）。gRPC 入口本身无管理 Bearer 认证，也不通过这些 flags 配置 TLS；放在可信本地/隔离网络供 Envoy 调用。独立 gateway 制品参数见文末。

`serve trial` 非回环监听须启用 TLS（`TRAP_TRIAL_TLS_CERT/KEY`）；无 TLS 时仅显式 `TRAP_TRIAL_ALLOW_HTTP=true` 允许启动。远程参考适配器仍拒绝非回环明文 HTTP。见[Trial 运维](trial-operations.md)。

### 管理门禁：serve access

```text
sahara serve access [--host 127.0.0.1] [--port 9082]
```

只接受这两个 flags 和零个位置参数，不接受 state-dir，不调用统一 loader。host 必须是回环 IP 字面量，不能写 localhost；port 为 `1–65535`。进程环境要求 `TRAP_ACCESS_USER`、`TRAP_ACCESS_PASSWORD_HASH`（bcrypt cost 10–14）和 `TRAP_ACCESS_ORIGIN`（HTTPS origin）。它固定代理 `127.0.0.1:9000`，不替代中心 Bearer 认证，TLS 在外层终止。见[HTTPS 管理入口](../deploy/admin-https.md)。

### 持久 AI 诱饵：serve aidecoy

```text
sahara serve aidecoy --gateway FILE [--host 127.0.0.1] [--port 9083] [--state-dir data] [--max-events 100000] [--excerpt-bytes 0]
```

不走通用 serve flags，不调用统一 loader；不接受位置参数。

| flag | 默认/约束 | 说明 |
|---|---|---|
| `--gateway` | 必填 | 只含哈希凭据的 gateway JSON |
| `--host` | `127.0.0.1` | listener host，不使用 SAHARA_BIND |
| `--port` | `9083`，1–65535 | HTTP port |
| `--state-dir` | `data` | 写 ai-events.db 的目录 |
| `--max-events` | `100000`，1–10000000 | 旧 journal 要求与其持久容量相同 |
| `--excerpt-bytes` | `0`，0–512 | 有限脱敏正文摘录；0 关闭 |

进程环境必须有 `TRAP_AIDECOY_EVIDENCE_KEY`；可选 `TRAP_AIDECOY_TRUSTED_PROXY` 只能是单个 IP。满额保留旧证据并拒绝新记录，不能只改变启动 flag 扩容。healthz 仅允许本机回环；满额或凭据覆盖不足返回 503。见[AI 诱饵说明](ai-decoy-v2.4.md)。

## 场景生成和校验

```text
sahara scenario generate --spec FILE --output DIRECTORY
sahara scenario-verify --bundle FILE --gateway FILE
```

`scenario generate` 两个 flags 必填、无位置参数；spec 的严格 JSON 解码上限为 `32 KiB`（文件读取上限是 `256 KiB`）。输出目录必须不存在且父目录已存在；会新建 `0700` 目录和 `0600` 文件：`bundle.json`（含明文投放凭据）、`gateway.json`（哈希凭据视图）、`spec.json` 和 `configuration-backup.zip`。不会覆盖目标文件；中途失败可能留下部分输出，使用新目录重试。不会发布场景；bundle 和 zip 应按秘密材料保管。定义见[场景编译器](scenario-compiler.md)。

`scenario-verify` 要求两个 flags，不接受位置参数，不读密钥或数据库。它严格加载两文件并检查 bundle 派生 gateway 与给定 gateway 完全一致，输出 placement/credential 数和 `bundle_sha256`。摘要是完整 bundle 的 JSON 序列化 SHA-256，用于管理员期望部署 assignment；它不证明节点已经加载场景。expiry/revocation 状态保持原样，不会重新激活凭据。管理员 API 的 assignment、节点自报告和不可用的路径验证边界见[管理 API 场景部署接口](management-api.md)。

## 中心数据与报告命令

```text
sahara backup [--state-dir DIR] DESTINATION
sahara restore [--state-dir DIR] SOURCE
sahara verify-audit [--site DIR | --state-dir DIR]
sahara control-recovery-verify --database DB
sahara regional-history import --source ABS_DB --manifest ABS_JSON --manifest-sha256 HEX --witness ABS_JSON --witness-sha256 HEX (--sqlite-target ABS_DB | --postgres-config ABS_JSON) --isolated-target
sahara regional-history verify --manifest ABS_JSON --manifest-sha256 HEX --witness ABS_JSON --witness-sha256 HEX (--sqlite-target ABS_DB | --postgres-config ABS_JSON) --isolated-target
sahara regional-review init --config ABS_JSON
sahara regional-review verify --config ABS_JSON [--expect-head SHA256]
sahara regional-activity preview --state-dir DIR
sahara regional-activity init --config ABS_JSON
sahara regional-activity migrate --state-dir DIR --config ABS_JSON --expect-source-head SHA256 [--expect-pair-commit UUID]
sahara regional-activity verify --config ABS_JSON [--expect-head SHA256]
sahara control-upgrade --state-dir OLD --output NEW --key FILE.key --backup NEW.tar.age [--apply]
sahara verify-report [--state-dir DIR] REPORT.json
```

前三条使用统一配置，`--state-dir` 默认沿用当前配置，要求中心角色 secrets 和至少 32 字符审计密钥。

| 命令 | 操作 |
|---|---|
| `backup` | 只读打开已有私有控制库，生成新的原生一致快照。拒绝覆盖，不初始化或迁移源库。只包含 control.db，节点队列、Trial/AI 数据库、配置、证书和主机密钥需另行备份。 |
| `restore` | 校验源后恢复；目标状态目录应为空且不得已有 control.db，拒绝覆盖；须用匹配的审计密钥。 |
| `verify-audit` | 只读校验已有私有控制库的审计链，不初始化或迁移。完整尾部删除或旧库回滚仍需独立外部检查点检测。 |
| `control-recovery-verify` | 在隔离的已恢复库核对当前版本、完整性、外键、审计、证据等，直接使用进程环境中的 `TRAP_AUDIT_KEY`。 |
| `regional-history` | 在隔离的 SQLite 或本机专用 PostgreSQL schema 中事务性导入及独立核对闭合 schema 23 历史，使用外部摘要、回复见证和原审计密钥。 |
| `regional-review` | 显式初始化专用区域恢复证据审查账本，复核其完整签名记录、HMAC 和独立保留的审查确认点。 |
| `regional-activity` | 独立中心停机只读预览，核对源审计头并迁移已授权内部状态活动至专用区域权威。已有同步副本时同时核对两侧配对状态与 `--expect-pair-commit`，独立校验区域记录和确认水位。 |
| `control-upgrade` | 标准未配对 22 版独立中心的停机迁移。默认预检，`--apply` 创建加密备份并在新目录中迁移。核验和回退见[独立中心迁移](control-upgrade.zh-CN.md)。 |

完整灾备见[备份恢复说明](backup-recovery-v2.4.md)。

`verify-report` 要求一个报告位置参数，读取统一配置中的 `TRAP_AUDIT_KEY`（至少 32 字符），不打开数据库。报告必须非空且不超过 `64 MiB`；拒绝重复 JSON key、未知外层字段和尾随内容。它校验 HMAC/SHA-256；若格式是 Trial，则还校验事件签名、回执、顺序和摘要。完整性通过不证明运行时诚实或观测覆盖完整。Trial 别名 `trial verify` 见下文。

## 通知接收地址核对

```text
sahara notification-fingerprint webhook|slack|teams_card|wecom [--stdin]
```

选择一个模板。默认在终端隐藏输入，填写完整 HTTPS 地址，企业微信只填机器人 key。自动核对仅通过受保护的非交互管道传入一行并加 `--stdin`。普通文件重定向及非管道设备会被拒绝。不要把地址或 key 写成参数。命令只输出接收地址的 SHA-256 摘要，不联网。详见[通知策略与独立审批](notification-policy.zh-CN.md)。

## AI journal 和 outbox 离线校验

```text
sahara ai-backup --database FILE --output NEW_FILE
sahara ai-migrate --database FILE --output NEW_FILE --max-events N
sahara ai-verify --database FILE
sahara outbox-verify --database FILE [--control-database FILE]
```

这些命令不调用统一 loader，密钥从**进程环境**读取；不能只写在 `.env`。

- `ai-backup`：要求 `TRAP_AIDECOY_EVIDENCE_KEY`。只读打开现有 journal，写不覆盖的 SQLite 一致快照。随后对快照执行 `ai-verify`。
- `ai-verify`：要求同一 journal key；只读遍历 journal/快照，解密并核对事件及摘要绑定，不改变保留数据。不能检测数据库回滚或整行删除，需外部检查点。
- `ai-migrate`：三个 flags 必填，不接受位置参数；使用同一 key 从**已满** source 制作私有一致快照，逐条验证后，将原 `seq`、接收时间、索引、摘要和密文原字节复制到容量为 `--max-events` 的新库。新容量必须严格大于旧库且不超过 10000000。目标父目录必须已存在，目标文件必须不存在，并需约两份数据库快照的临时磁盘空间。先停止 aidecoy 写入；该命令不修改/删除源库、不替换正在运行的 journal，也不切流量。成功后再备份并 `ai-verify` 新库，由操作员更新挂载/配置、启动服务并验证；原库保持可回退。若最终安装后父目录同步失败，命令会报告目标已安装且经过验证、但需先检查目标再重试。全量校验不能检测先前已删除记录或回滚到较早但完整有效的库，仍需独立外部检查点。停止写入、备份新库、更新挂载和验收的 journal 满载切换流程见[独立 AI 诱饵与证据库](ai-decoy-v2.4.md)。
- `outbox-verify`：`--database` 必填，指向现有当前结构 outbox；要求进程环境 `TRAP_EVIDENCE_KEY`。以只读方式验证 SQLite、队列字段、Observation、事件 ID 和现存加密证据；不启动节点、不发网络请求。

### 节点 outbox 加密归档

    sahara archive-outbox --database FILE --output NEW_DIRECTORY --checkpoint FILE [--segment-bytes N] [--capacity N]
    sahara verify-archive --archive DIRECTORY --checkpoint FILE
    sahara prune-archived-outbox --database FILE --archive DIRECTORY --checkpoint FILE [--capacity N]
    sahara restore-archived-outbox --database FILE --archive DIRECTORY --checkpoint FILE [--capacity N]

四条命令都要求 `TRAP_EVIDENCE_KEY`；归档命令只接收已存在的普通 SQLite 文件。`archive-outbox` 在 SQLite 一致读快照中读取所有记录，以相同队列密钥对每个有界段进行第二层加密，写入不覆盖的新目录、清单和独立 checkpoint 文件，并在返回成功前重新解密验证整份归档。默认段上限为 1 MiB，范围 1 KiB–16 MiB；每条记录最多 8 MiB。`--capacity` 默认采用 `TRAP_SPOOL_LIMIT` 或 10000，范围 10–100000。

归档清单不含事件 payload，但含事件数、段文件名、字节数和摘要。checkpoint 必须位于归档目录之外，并应复制到单独受控的位置；它以 `TRAP_EVIDENCE_KEY` 的域分离 HMAC 绑定 manifest 摘要，可检测无密钥者同时替换归档和 checkpoint 的篡改，但不能防止密钥持有者重写或回滚至旧 checkpoint。归档不会修改源 outbox。

`prune-archived-outbox` 先完整核对 checkpoint、manifest、每个密文段、解密后的摘要与记录，再在一个 SQLite 事务中按事件 ID 和原 payload 精确删除。任何校验失败或源队列记录已变化都会中止事务、不删除源记录。`restore-archived-outbox` 同样先验证整份归档，再按 ID/payload/lane 幂等插入；摘要冲突或超过配置队列容量时整批回滚。归档可以包含当时队列里已有的无效记录，但恢复时会拒绝格式错误或事件 ID 不一致的数据。详细流程与限制见[节点 outbox 归档](outbox-archive.md)。
- 可选 `--control-database` 还要求进程环境 `TRAP_NODE_ID`、`TRAP_AUDIT_KEY`。只读打开当前 schema 中心库，先校验审计链，再核对节点密钥历史和当前证据密钥。不会自动迁移旧库。

outbox 成功会报告 observations 和加密证据计数。没有加密证据时明确说明无法验证密钥配对；结构通过不代表密钥配对已测。

## 健康探测

```text
sahara terminal-health [--state-dir DIR] [--host 127.0.0.1] [--port PORT] [--check-banner]
sahara health --url URL [--timeout 3s]
```

`terminal-health` 读取状态目录的 `terminal-health.json`；`--state-dir` 使用统一配置，host 默认回环、port 默认 `TRAP_SSH_PORT`（通常 2222）。快照必须不早于 30 秒前、不超前 5 秒，队列 pending 为 0 且 listener 为 true。默认不连网。`--check-banner` 额外建 TCP/SSH 连接（连接/读取各 2 秒），只检查 `SSH-2.0-` 前缀；会产生连接观测，不能证明登录或命令正常。

`health` 不加载配置、不接受 header/密钥参数。URL 必须为绝对 HTTP(S)，无 userinfo/fragment；`--url` 必填，timeout 默认 `3s`，取值 `(0,30s]`。客户端不读代理环境，发送 GET、不跟随 redirect、最多消费 64 KiB 响应；只有 HTTP 2xx 成功。它不解析 JSON/协议版本，应探测专用健康路径，不能作为业务或数据完整性检查。

## Trial 命令

事件、字段限制和错误码见[Trial 完整中文指南](agent-boundary-trials.zh-CN.md)及[协议 v1](trial-protocol-v1.md)，恢复见[Trial 运维手册](trial-operations.md)。除 `adapter` 外，Trial CLI 在本机直接打开 `STATE_DIR/trials.db`，不是远程管理客户端。`create --endpoint` 只将适配器网络地址写入 provisioning。

### 创建试次与适配器

```text
sahara trial create --harness ID --source SOURCE --boundary TEXT --provision FILE [--endpoint URL] [--ttl 24h]
sahara trial normal-observations --task ID --output FILE
sahara trial adapter --provision FILE --identity FILE --observations FILE|- [--journal FILE] [--endpoint URL] [--ca FILE]
```

`trial create` 要求 harness/source/boundary/provision；source 接受 `shell_proxy`、`mcp_proxy`、`browser_cdp`、`framework_callback` 或 `external_import`。endpoint 默认 `http://127.0.0.1:TRAP_TRIAL_PORT`（默认端口 9085），TTL 默认 `24h`，范围 `1m–720h`。无位置参数或 state-dir flag。使用统一配置的审计密钥写账本并独占创建 `0600` provisioning 文件；能力秘密只在文件里。

`trial adapter` 的 provision/identity/observations 必填；observations 为 NDJSON，`-` 表示 stdin。journal 默认 `IDENTITY.journal`，endpoint 默认 provisioning，CA 默认系统信任。它不加载 `.env`，也不需要审计密钥；用能力文件登记适配器并提交签名观测，更新身份和 journal，运行时对两文件加独占锁。观测每行上限 64 KiB、journal 每行 128 KiB、总 journal 64 MiB。启动时核对 controller accepted count、sequence、head hash 与本地链；恢复 pending、跳过完全相同的已接纳观察；相同 ID 不同内容时失败。远程连接拒绝重定向和非回环明文 HTTP。末尾不完整 journal 行会截断至最后完整换行并同步；先保全可疑文件再运行适配器。

### 状态、封存、中止、备份恢复、自检

```text
sahara trial status TRIAL_ID
sahara trial list
sahara trial seal --output REPORT.json TRIAL_ID
sahara trial export --output REPORT.json TRIAL_ID
sahara trial abort --reason TEXT TRIAL_ID
sahara trial backup --output FILE
sahara trial restore --input FILE --state-dir DIR
sahara trial run --mode selftest --output REPORT.json
sahara trial verify [--state-dir DIR] REPORT.json
```

| 操作 | 参数与行为 |
|---|---|
| `status` | 恰好一个 ID；输出状态 JSON。 |
| `list` | 无位置参数；输出带 items 数组的 JSON。 |
| `seal` | 一个 ID + 必需 output；验证并封存 ledger，再新建报告；不覆盖目标。封存成功但写文件失败可用 export 取回。 |
| `export` | 一个 ID + 必需 output；导出已经封存的报告，不会封存开放试次；不覆盖目标。 |
| `abort` | 一个 ID + 必需 reason；记录中止状态/原因，不删除历史。 |
| `backup` | 必需 output；生成新的完整性验证过的账本快照，不覆盖目标。 |
| `restore` | 必需 input 和 state-dir；目标目录可已存在，但其中的 trials.db 必须不存在，验证后安装且不覆盖。恢复后以环境 `TRAP_STATE_DIR` 指向新目录。 |
| `run` | mode 只接受 selftest，output 必填；合成报告，不创建真实试次、不写 ledger，拒绝覆盖目标。 |
| `verify` | 与 verify-report 同一验证器；可带 state-dir，要求审计密钥。 |

除 adapter 外，这些 Trial 命令使用统一配置和至少 32 字符 `TRAP_AUDIT_KEY`。状态查询也通过正常 controller 打开，可能初始化或迁移数据库。报告可脱离 ledger 验证，但不证明运行时行为/身份或观测覆盖率。

## 独立构建的辅助程序

以下不是 sahara 子命令，也不会由 `go build ./cmd/sahara` 生成。

### sahara-gateway

服务模式和 `sahara serve gateway` 都会检查共享控制库版本。独立中心有本地 `.env` 时共享该文件的维护锁，受管站点使用站点清单锁。没有本地 `.env` 的历史环境变量部署仍需人工保证停写。遇到旧库应先按[升级说明](control-upgrade.zh-CN.md)迁移，渲染模式不打开数据库。

```text
sahara-gateway [FLAGS]
```

参数依据 `cmd/sahara-gateway/main.go`：

| flag | 默认 | 用途 |
|---|---|---|
| `--listen` | `127.0.0.1:9099` | ext_proc gRPC 监听地址 |
| `--bootstrap` | 空 | 写 Envoy bootstrap YAML 后退出 |
| `--routes` | 空 | 写 Envoy route config YAML 后退出 |
| `--render` | false | 只渲染并退出；无输出路径则不产生 YAML |
| `--public` | `0.0.0.0:8443` | 渲染配置的公开 listener；只有提供证书/私钥 flags 时配置 TLS |
| `--admin` | `127.0.0.1:9901` | Envoy admin listener；默认 loopback。flag 本身不强制 loopback，不要改为公开地址 |
| `--default-cluster` | 空 | 默认 honeypot cluster；服务策略默认回退 `default` |
| `--real` | 空 | 逗号分隔 `name=host:port` 业务 clusters |
| `--honeypot` | 空 | 逗号分隔 `name=host:port` 蜜罐 clusters |
| `--sticky` | `30m` | 分流粘滞期 |
| `--state-dir` | 空 | 覆盖统一配置状态目录 |
| `--tls-cert`、`--tls-key` | 空 | 渲染配置引用的公网证书链/私钥 |

只要 bootstrap/routes 任一非空或 `--render=true`，就只渲染并退出，不读取控制库/启动服务；`--default-cluster` 必须指向 `--honeypot` 中定义的集群。YAML 普通写入且会覆盖同名文件；父目录须存在，新文件权限为 `0600`。只有同时提供 `--tls-cert` 和 `--tls-key` 才会生成 TLS listener 配置；这些 flags 不生成证书、启动 Envoy 或验收 upstream。未选渲染模式时，实际运行使用 `--listen`、`--sticky`、`--default-cluster` 和 `--state-dir`；`--real`、`--honeypot`、`--public`、`--admin`、`--tls-cert`/`--tls-key` 只影响渲染配置，不配置正在运行的 gRPC 服务。它会读取统一配置、打开共享 control.db 并运行 gRPC。该入口与 `sahara serve gateway` 的参数/来源头处理不同，勿直接互换。

### sahara-hivm 与 sahara-guest

Firecracker 工具的运行边界见[高交互 micro-VM](high-interaction.md)。`sahara-hivm generate/scatter/ingest` 用于 staging guest 场景和 HMAC ingest，产出的 JSONL 不等于进入中心证据链；`sahara-guest` 运行在 guest 中，默认读 `/etc/sahara-guest.json`，也可用第一个位置参数指定配置。两者均不是 sahara 主二进制子命令或已完成的生产部署闭环。
