# Agent 边界试验运维手册

本文面向部署和维护 `sahara serve trial` 的操作员。它覆盖服务暴露、密钥和文件权限、容量、备份恢复、故障处置、监控和退役。功能语义见[完整指南](agent-boundary-trials.zh-CN.md)，协议契约见[试验协议 v1](trial-protocol-v1.md)。

## 1. 部署形态

### 1.1 单机回环

首次在独立状态目录中使用时，先生成配置并只对当前账户开放：

```bash
./sahara init --output .env
chmod 600 .env
```

不要对正在运行的部署重新执行初始化来覆盖现有密钥。

```bash
./sahara serve trial --host 127.0.0.1 --port 9085
```

这是默认和推荐形态。适配器在同机运行，或通过 SSH 隧道、私有网络和 TLS 反向代理访问。不要把 9085 暴露到不可信网络。

### 1.2 Compose

仓库的 `compose.yaml` 提供可选 profile：

```bash
docker compose --profile trials up --build -d trial
docker compose ps
docker compose logs trial
```

需要停止并移除容器、但保留持久化账本时，先停止再移除容器：

```bash
docker compose --profile trials stop trial
docker compose --profile trials rm trial
```

不要给 `rm` 加 `-v`；这会删除 Compose 卷。卷保留后可再次运行 `docker compose --profile trials up -d trial`。

服务默认将宿主 `127.0.0.1:9085` 映射到容器 `9085`，并使用独立 `trial-data` 卷。容器内部监听 `0.0.0.0:9085`，因为 Docker 需要从容器网络接收请求；`TRAP_TRIAL_ALLOW_HTTP=true` 仅用于这个只发布到宿主回环的拓扑。若在 Compose 环境中通过 `.env` 设置了不同的 `TRAP_TRIAL_PORT`，它只改变宿主发布端口，容器端口仍固定为 9085。为适配器创建试次时，必须用 `trial create --endpoint` 写入适配器实际可达的宿主地址和发布端口。例如宿主端口设为 19085，且适配器在 Docker 宿主机上运行时，指定 `--endpoint http://127.0.0.1:19085`；远程适配器应填写其可达的宿主地址，并通过 TLS 接入。

### 1.3 远程适配器

远程接入必须满足：

- 试验服务使用 TLS；
- 适配器通过 `--ca` 验证私有 CA，或使用系统信任证书；
- 反向代理只允许授权网络和身份；
- 不把 provisioning 或能力令牌放进 URL、日志、查询串或错误页面；
- 代理不跟随或转发认证到其他来源。

参考客户端拒绝重定向，拒绝非回环明文 HTTP，并要求 TLS 1.2 以上。不要通过把 `TRAP_TRIAL_ALLOW_HTTP=true` 配到公网监听来绕过此要求。

## 2. 配置

| 变量 | 默认 | 运维要求 |
| --- | --- | --- |
| `TRAP_STATE_DIR` | 部署状态目录 | 与备份目标分离，权限 `0700` |
| `TRAP_AUDIT_KEY` | 无 | 至少 32 字符；只在控制器和审计验证主机提供 |
| `TRAP_TRIAL_PORT` | `9085` | 1–65535，且不与其他监听端口冲突 |
| `TRAP_TRIAL_TLS_CERT` | 空 | TLS 证书路径 |
| `TRAP_TRIAL_TLS_KEY` | 空 | TLS 私钥路径，必须和证书同时配置 |
| `TRAP_TRIAL_ALLOW_HTTP` | `false` | 只在明确的隔离拓扑中设为 `true` |

`TRAP_AUDIT_KEY` 同时用于控制器回执和封存报告。丢失后可以继续读取已有报告，但不能重新生成可验证回执或报告；泄露后应视为整个试次证据域受影响。

### 2.1 文件权限

以下文件必须视为敏感本地材料：

- `trial-provision.json`
- `adapter-identity.json`
- `adapter-journal.jsonl`
- `STATE_DIR/trials.db` 及 SQLite sidecar
- `trial-report.json`、导出报告、备份快照

建议父目录 `0700`，文件 `0600`。控制器会把账本和 sidecar 收紧为 `0600`，但不会替你修改任意已有父目录。适配器身份和 journal 在运行期间持有独占锁。

## 3. 生命周期和容量

```mermaid
stateDiagram-v2
  [*] --> open: trial create
  open --> expired: capability TTL
  open --> sealed: complete paired trial
  open --> aborted: operator abort
  expired --> sealed: complete events already accepted
  expired --> aborted: operator abort
```

单试次硬上限是 10,000 个事件。容量达到上限后，控制器拒绝新事件并返回 `trial_capacity_reached`。需要更多观测时，创建新的试次，不要尝试绕过事件上限或修改账本。

建议按试验批次规划容量：

- 每个试次只放一个控制/处理配对；
- 预留任务生命周期事件和失败恢复事件；
- 将高频率底层心跳转换为不透明、聚合后的观测；
- 不把原始命令、提示词或凭据写入事件字段。

## 4. 备份和恢复

### 4.1 在线快照

在没有并发创建、封存或恢复的稳定窗口执行：

```bash
./sahara trial backup --output trials-backup.db
```

`trial backup` 会：

1. 在私有暂存目录生成 SQLite 一致快照；
2. 执行 `integrity_check`；
3. 校验 schema 和认证元数据；
4. 逐事件验证 Ed25519 签名、控制器回执和顺序；
5. 验证每个封存报告与账本逐项一致；
6. 通过后使用不覆盖安装将快照写到目标路径。

不要直接复制 WAL 活跃数据库，也不要依赖容器停止后手工复制 `trials.db`。

### 4.2 恢复

恢复目标状态目录必须尚无 `trials.db`：

```bash
./sahara trial restore \
  --input trials-backup.db \
  --state-dir /var/lib/sahara-restored
```

恢复流程在私有暂存目录验证完整快照，再以无覆盖方式安装。若目标文件在验证期间被替换或已存在，恢复会失败。这里的 `--state-dir` 只指定恢复目标；`trial list/status/export` 不接受 `--state-dir` 参数，后续命令需通过 `TRAP_STATE_DIR` 明确指向刚恢复的目录。确保当前 shell 已提供同一 `TRAP_AUDIT_KEY`，然后执行：

```bash
export TRAP_STATE_DIR=/var/lib/sahara-restored
./sahara trial list
./sahara trial status TRIAL_ID
./sahara trial export --output /var/lib/sahara-restored/recovered-report.json TRIAL_ID
./sahara trial verify /var/lib/sahara-restored/recovered-report.json
```

恢复不会自动启动适配器，也不会重放事件到另一个控制器。恢复账本与适配器 journal 不匹配时，先停止适配器并从匹配备份恢复，不能手工挑选拼接事件。

### 4.3 报告灾备

`trial export` 生成可移动报告：

```bash
./sahara trial export --output report.json TRIAL_ID
./sahara trial verify report.json
```

报告包含公钥、签名事件和回执，不包含能力令牌或适配器私钥。报告仍可能包含不透明运行标识和观察引用，应按取证材料保管。保存报告和账本快照的独立摘要，防止整包被替换。

Compose 中应将导出文件写到挂载卷内的可写路径，再复制到宿主机；不要写入容器只读根文件系统：

```bash
docker compose exec trial /sahara trial export \
  --output /data/recovered-report.json TRIAL_ID
docker compose cp trial:/data/recovered-report.json ./recovered-report.json
./sahara trial verify ./recovered-report.json
```

备份文件同样先写入 `/data`，然后用 `docker compose cp` 复制到宿主机。恢复操作则从容器可见的备份文件写入一个新的状态目录；不要用容器副本覆盖正在运行的账本。

## 5. 日常运行

### 5.1 启动检查

```bash
./sahara health --url http://127.0.0.1:9085/healthz
./sahara trial list
```

`/healthz` 返回 status 和协议版本字段，但 `sahara health` 只检查请求是否返回 HTTP 2xx，不读取或解析响应正文，也不会验证协议版本。要监控协议版本，需用能检查 JSON 正文的 HTTP 探针单独核对该字段。即使健康探针通过，也不代表账本完整或适配器已完成登记；正式运行前用 `trial status` 检查试次清单、登记状态、事件数和链头。

### 5.2 适配器运行

```bash
./sahara trial adapter \
  --provision /secure/trial-provision.json \
  --identity /secure/adapter-identity.json \
  --journal /secure/adapter-journal.jsonl \
  --observations /secure/observations.ndjson
```

操作员应监控退出码和输出中的 `accepted`、`skipped`、`resumed` 数量。适配器不会把网络交付写成读取，也不会自行创建行为事件。

### 5.3 封存

只有在双臂生命周期和来源链完整时执行：

```bash
./sahara trial status TRIAL_ID
./sahara trial seal --output /secure/report.json TRIAL_ID
./sahara trial verify /secure/report.json
```

`trial seal` 不覆盖已有报告。若输出写入失败，报告仍留在账本中，可使用 `trial export` 恢复。

## 6. 故障处置

### 6.1 网络中断或控制器重启

1. 停止创建新的观测输入。
2. 保留 identity、journal 和控制器账本。
3. 启动后先运行 `trial status`。
4. 用同一 journal 运行适配器；它会恢复 pending 事件并识别重复。
5. 若链头不一致，停止写入，比较备份，不要删除或重命名一侧文件来“修复”。

### 6.2 账本完整性错误

出现 `integrity`、签名、回执或绑定错误时：

- 立即停止适配器写入；
- 复制数据库、sidecar、journal、审计密钥版本和命令输出到受限目录；
- 从最近一次经过 `trial backup` 验证的快照恢复到新状态目录；
- 在恢复目录中执行 `trial list`、`status`、`export`、`verify`；
- 不要手工修改 SQLite 行、签名、哈希或状态字段。

### 6.3 时钟异常

控制器时间回拨时会拒绝新事件。同步 NTP 后不要修改已生成事件的 `observed_at`；若事件时间已经越界，应中止该试次并创建新试次。

### 6.4 能力泄漏

若 provisioning 或能力令牌泄漏：

1. 停止适配器和网络入口；
2. 中止未封存试次；
3. 保留审计日志和已接纳事件；
4. 使用新试次、新 provisioning 和新的适配器身份重新运行；
5. 把旧报告标记为“能力域受影响”，不要把其当作独立身份证明。

协议没有在线撤销能力令牌的路由，但操作员可以通过本地 CLI 中止试次，阻止后续事件；应缩短 TTL、限制网络并保护 provisioning。若审计密钥也泄漏，报告会受该密钥信任边界影响；轮换和旧报告验证应按部署密钥管理流程单独处置，不要假设新密钥能修复旧签名。

## 7. 监控和审计

至少监控：

- `/healthz` 的 HTTP 可用性；需要验证协议版本时，再用 JSON 感知的 HTTP 探针核对响应字段（`sahara health` 不解析正文）；
- 试验账本磁盘空间、权限和 SQLite 错误；
- `trial list` 中长期 `open` 或 `expired` 试次；
- 每个适配器的 accepted/resumed/skipped 数量；
- 事件容量接近 10,000 的试次；
- TLS 证书到期和时间同步；
- 最近一次 `trial backup`、`trial verify` 和恢复演练。

日志不要输出能力令牌、私钥、完整 provisioning、事件正文或审计密钥。只记录试次 ID、事件 ID、序号、错误类别和受控路径。

## 8. 备份保留和退役

建议保留：

- 每次封存报告及其 SHA-256；
- 对应 `trials.db` 快照；
- provisioning 的非秘密元数据和登记公钥；
- 独立的审计密钥版本记录；
- 验证命令、时间、操作员和结果。

退役时先导出并验证报告，再备份账本，最后清理 provisioning、identity、journal 和数据库。清理前确认灾备副本可以离线验证；协议本身不提供远程销毁或密钥托管。

## 9. 发布验收清单

- [ ] `go test ./... -count=1` 和 `go vet ./...` 通过。
- [ ] `trial run --mode selftest` 生成并验证合成报告。
- [ ] 用真实受控运行时完成一次双臂试次。
- [ ] 模拟发送失败、重复事件和进程重启，确认 journal 恢复。
- [ ] 对报告执行篡改测试，确认 HMAC、事件签名和回执均拒绝。
- [ ] 对 `trials.db` 执行 `trial backup`、`restore`、`verify`。
- [ ] 验证非回环明文被拒绝，远程 TLS 配置生效。
- [ ] 验证日志、账本、身份和 provisioning 均为受限权限。
- [ ] 记录没有证明的事项：运行时完整性、观测覆盖率、总体检测率和因果效应。
