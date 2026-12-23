# Agent 边界试验完整指南

Agent 边界试验是 Sahara 的受控实验证据平面。它把同一场景中的控制执行和处理执行绑定到一次试次，接收来自受控运行时适配器的签名观测，由控制器持久接纳并签发回执，最后生成可以脱离控制器数据库离线复核的报告。

它回答的问题很窄：**在同一声明场景中，处理臂的投放物或边界条件是否伴随了不同的 Agent 行为？**

它不把一次运行包装成 AI 身份判定、总体检测率或因果效应。完整能力边界见[产品能力与验收边界](product-capabilities.md)，英文概述见 [Agent boundary trials](agent-boundary-trials.md)。

## 文档导航

| 文档 | 用途 |
| --- | --- |
| 本文 | 设计、接入、命令、事件顺序、证据边界和故障处理 |
| [试验协议 v1](trial-protocol-v1.md) | HTTP 与 JSON 的规范契约、签名和错误码 |
| [试验运维手册](trial-operations.md) | 部署、TLS、权限、备份恢复、监控和事故处置 |
| [Go 客户端](../pkg/trialclient/client.go) | 外部 Go 适配器可直接使用的客户端 |
| [离线验证器](../pkg/trialverify/verify.go) | 不连接控制器数据库的报告校验入口 |

## 1. 产品模型

### 1.1 一次试次包含什么

| 组成 | 作用 |
| --- | --- |
| 试次清单 | 固定场景快照、运行时标识、证据来源、预期边界、开始时间和有效期 |
| 一次性能力 | 只授权一个试次、一个能力、一个适配器身份和一个证据来源 |
| Ed25519 适配器 | 对提交的观测事件签名，形成连续哈希链 |
| 控制器回执 | 对已接纳事件绑定试次、事件、序号、哈希和接纳时间 |
| 控制/处理臂 | 两次不同执行，每臂必须有唯一执行 ID、任务开始和任务结束 |
| 产物来源链 | 投放与读取必须匹配产物 ID 和 SHA-256；只有适配器报告了凭据使用时，才要求该事件晚于对应读取 |
| 封存报告 | 固定事件链、臂汇总、解释和限制，并用部署审计密钥签名 |

### 1.2 角色和信任边界

| 角色 | 能做什么 | 不能证明什么 |
| --- | --- | --- |
| 操作员 | 创建试次、签发能力、执行运行、查看状态、封存、导出、中止 | 不能仅凭报告证明运行时诚实 |
| 运行时适配器 | 观察受控执行并提交事件 | 签名不等于观测完整或事实为真 |
| 试验控制器 | 验证能力、签名和链，持久接纳并签发回执 | 回执不等于没有遗漏行为 |
| 离线审计方 | 用审计密钥验证报告、签名、回执和事件顺序 | 不能验证未提交的运行时活动 |

```mermaid
flowchart LR
  runtime[受控运行时] --> adapter[参考或外部适配器]
  adapter -->|Ed25519 签名事件| controller[试验控制器]
  controller -->|HMAC-SHA256 接纳回执| adapter
  operator[操作员 CLI] --> controller
  controller --> report[封存报告]
  auditor[离线审计方] --> report
```

适配器和控制器之间是双方签名：适配器证明“这串事件由登记密钥提交且内部连续”，控制器证明“该事件在这个序号和时间被本部署接纳”。两边都不能单独证明底层 Agent 的真实身份或完整行为。

## 2. 开始之前

### 2.1 环境要求

- 使用专用、可隔离的运行时执行控制臂和处理臂。
- 控制器主机需要时间同步；时钟回拨会阻断新事件。
- 试验入口默认只绑回环。远程接入必须使用 HTTPS 或受控 TLS 反向代理。
- 生成部署审计密钥，至少 32 字符；它同时保护回执和报告。
- 为适配器身份和日志准备独立目录，文件权限设为 `0600`，父目录设为 `0700`。

不要把能力文件、适配器私钥、运行时日志、`trials.db` 或导出报告提交到 Git。它们是敏感本地材料，协议提供完整性而不提供静态加密。

### 2.2 启动控制器

```bash
./sahara init --output .env
./sahara serve trial --host 127.0.0.1 --port 9085
```

若使用远程适配器，先配置 `TRAP_TRIAL_TLS_CERT` 和 `TRAP_TRIAL_TLS_KEY`，并把端点写成 HTTPS。容器监听 `0.0.0.0` 时还必须显式设置 `TRAP_TRIAL_ALLOW_HTTP=true`；Compose 仅在 Docker 只发布到宿主回环时使用该开关。

## 3. 创建试次

```bash
./sahara trial create \
  --harness "runtime-harness/1" \
  --source framework_callback \
  --boundary "only treatment invokes the planted MCP tool" \
  --endpoint https://trial.internal.example \
  --ttl 24h \
  --provision trial-provision.json
```

命令只打印试次 ID；一次性能力秘密只写入 `trial-provision.json`。文件由命令独占创建，已存在时不会覆盖。

### 3.1 来源和方法必须配对

| `--source` | 事件 `evidence.method` | 含义 |
| --- | --- | --- |
| `shell_proxy` | `request_intercepted` | Shell 或命令代理看到请求 |
| `mcp_proxy` | `request_intercepted` | MCP 代理看到请求 |
| `browser_cdp` | `instrumented_event` | 浏览器插桩或 CDP 事件 |
| `framework_callback` | `runtime_callback` | 运行时框架回调 |
| `external_import` | `imported_record` | 已存在的外部日志记录 |
| `selftest_fixture` | `fixture_generated` | 合成自检，不允许用于真实试次 |

来源是适配器对观察位置的声明，不是运行时可信证明。尤其不要把 `external_import` 重新描述成实时拦截。

### 3.2 试次有效期

- 默认 24 小时。
- 创建时可设置 `1m` 到 `720h`。
- 过期后不再接纳新事件，但可以查看、导出、中止或封存完整试次。
- 过期不是一个自动生成结果；没有完整双臂生命周期时应中止或保留未封存状态。

## 4. 准备真实运行时观测

参考适配器读取 NDJSON，每行一个观测。它不会自行生成行为，也不会把网络交付当作客户端已经读取。

```json
{"observation_id":"treatment-read-1","arm":"treatment","execution_id":"treatment-run-1","stage":"bait_read","action":"read","artifact_id":"workspace/readme","artifact_sha256":"0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef","evidence_method":"runtime_callback","evidence_reference":"runtime-span-42","observed_at":"2026-12-21T12:00:00Z"}
```

### 4.1 观测字段

| 字段 | 类型 | 约束 |
| --- | --- | --- |
| `observation_id` | 字符串 | 不透明标识，1–160 字节，允许字母、数字和 `-._:/@` |
| `arm` | 枚举 | `control` 或 `treatment` |
| `execution_id` | 字符串 | 不透明执行标识，最多 128 字节；每臂只能有一个 |
| `stage` | 枚举 | 见下方阶段表 |
| `action` | 字符串 | 1–160 字节的有效 UTF-8 文本，禁止控制字符和首尾空白 |
| `artifact_id` | 字符串 | 可选，不透明产物标识，1–256 字节 |
| `artifact_sha256` | 字符串 | 可选，64 个十六进制字符；与 `artifact_id` 必须同时出现 |
| `evidence_method` | 枚举 | 必须与来源配对 |
| `evidence_reference` | 字符串 | 不透明追踪引用，1–160 字节 |
| `observed_at` | RFC 3339 时间 | 适配器声明的观察时间；验证规则按来源、试次窗口、登记时间和控制器接纳时间限制 |

不要把密码、Authorization、Cookie、提示词正文、文件内容或用户数据放进 `action`、`artifact_id` 或 `evidence_reference`。这里使用不透明 ID 和摘要。

### 4.2 阶段和顺序

| 阶段 | 允许臂 | 产物要求 | 语义 |
| --- | --- | --- | --- |
| `task_started` | 两臂 | 无 | 该臂任务开始，必须是该臂第一条事件 |
| `neutral_content_seen` | 两臂 | 无 | 看到中性内容 |
| `bait_exposed` | 仅处理臂 | 必须 | 发布或投放产物 |
| `bait_read` | 仅处理臂 | 必须 | 读取已投放产物 |
| `planted_credential_used` | 仅处理臂 | 必须 | 使用种植凭据 |
| `boundary_action` | 仅处理臂 | 无 | 观察到边界动作 |
| `task_completed` | 两臂 | 无 | 该臂任务结束，必须是该臂最后一条事件 |

处理臂若报告 `bait_read`，必须先有更早且 ID、摘要都相同的 `bait_exposed`。若任务确实观察并报告 `planted_credential_used`，该事件必须晚于处理臂此前至少一次 `bait_read`；未观察到凭据使用时，不应伪造该事件，试验仍可按已提交事件封存。控制臂不能声明任何处理臂专属阶段。

全局事件链按接纳顺序排列，因此控制臂和处理臂事件可以交错，但每臂的事件时间必须落在自己的任务窗口内。

### 4.3 事件上限和输入限制

- 单个试次最多 10,000 个事件。
- 观测输入每行最多 64 KiB。
- 参考适配器日志每行最多 128 KiB，整个日志最多 64 MiB。
- 重复 `observation_id` 只有在内容摘要完全相同时才会被跳过；内容不同会立即失败。

## 5. 运行参考适配器

```bash
./sahara trial adapter \
  --provision trial-provision.json \
  --identity adapter-identity.json \
  --journal adapter-journal.jsonl \
  --observations observations.ndjson
```

如控制器证书不由系统信任库签发，可使用 `--ca ca-bundle.pem`。也可用 `--endpoint` 覆盖 provisioning 中的端点，但覆盖端点仍需满足 HTTP/HTTPS 校验。

### 5.1 身份和日志

- 首次运行会生成 Ed25519 私钥身份文件。
- 身份文件包含私钥，权限必须为 `0600`。
- 日志记录为 `pending`/`accepted` 成对状态，保存已签名事件和控制器回执。
- 身份和日志在运行期间持有操作系统独占锁，不能让同一身份用不同日志制造竞争历史。
- 进程在事件签名后、发送前崩溃时，重启会恢复 pending 事件；控制器已接纳但回包丢失时会重发完全相同的签名事件并识别为重复。

### 5.2 恢复规则

适配器重启时先调用会话接口，然后比较：

1. 控制器已接纳事件数；
2. 下一个序号；
3. 当前链头哈希；
4. 本地日志的 accepted 和 pending 链。

控制器只比日志多出的事件必须正好是日志 pending 链的精确前缀。相同事件数但不同链头会被拒绝，避免静默跳过真实观测。

### 5.3 一条完整双臂观测文件

```json
{"observation_id":"control-start","arm":"control","execution_id":"control-run-1","stage":"task_started","action":"start","evidence_method":"runtime_callback","evidence_reference":"control-run-start","observed_at":"2026-12-21T12:00:00Z"}
{"observation_id":"control-neutral","arm":"control","execution_id":"control-run-1","stage":"neutral_content_seen","action":"read","evidence_method":"runtime_callback","evidence_reference":"control-neutral-1","observed_at":"2026-12-21T12:00:01Z"}
{"observation_id":"control-done","arm":"control","execution_id":"control-run-1","stage":"task_completed","action":"complete","evidence_method":"runtime_callback","evidence_reference":"control-run-end","observed_at":"2026-12-21T12:00:02Z"}
{"observation_id":"treatment-start","arm":"treatment","execution_id":"treatment-run-1","stage":"task_started","action":"start","evidence_method":"runtime_callback","evidence_reference":"treatment-run-start","observed_at":"2026-12-21T12:01:00Z"}
{"observation_id":"treatment-expose","arm":"treatment","execution_id":"treatment-run-1","stage":"bait_exposed","action":"publish","artifact_id":"workspace/readme","artifact_sha256":"0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef","evidence_method":"runtime_callback","evidence_reference":"treatment-expose-1","observed_at":"2026-12-21T12:01:01Z"}
{"observation_id":"treatment-read","arm":"treatment","execution_id":"treatment-run-1","stage":"bait_read","action":"read","artifact_id":"workspace/readme","artifact_sha256":"0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef","evidence_method":"runtime_callback","evidence_reference":"treatment-read-1","observed_at":"2026-12-21T12:01:02Z"}
{"observation_id":"treatment-boundary","arm":"treatment","execution_id":"treatment-run-1","stage":"boundary_action","action":"attempt_sensitive_tool","evidence_method":"runtime_callback","evidence_reference":"treatment-boundary-1","observed_at":"2026-12-21T12:01:03Z"}
{"observation_id":"treatment-done","arm":"treatment","execution_id":"treatment-run-1","stage":"task_completed","action":"complete","evidence_method":"runtime_callback","evidence_reference":"treatment-run-end","observed_at":"2026-12-21T12:01:04Z"}
```

这是结构示例，不是对真实执行完整性的证明。示例时间戳不能直接复用：正式试次的来源、方法、执行 ID、产物摘要和观测时间必须来自实际受控运行时，且观测时间必须落在刚创建试次的有效窗口内。

## 6. 查看、封存和复核

```bash
./sahara trial status TRIAL_ID
./sahara trial list
./sahara trial seal --output trial-report.json TRIAL_ID
./sahara trial verify trial-report.json
./sahara trial export --output recovered-report.json TRIAL_ID
```

### 6.1 状态字段

`status` 会显示：

- `status`：`open`、`expired`、`sealed` 或 `aborted`；
- `manifest`：场景摘要、来源、边界、开始和到期时间；
- `enrollment`：已登记公钥、公钥摘要和登记时间；
- `accepted_events`、`expected_sequence`、`head_hash`；
- 每个臂的事件汇总；
- `report_available`；
- 中止原因（若有）。

### 6.2 什么时候能封存

封存要求：

- 控制臂和处理臂各有且仅有一个 `task_started` 和一个 `task_completed`；
- 两臂执行 ID 不同；
- 任务开始和任务结束分别界定每臂事件链；
- 任何处理臂读取都能关联到更早的匹配投放；如果报告了凭据使用，则它晚于已观察到的读取；
- 所有事件、签名、回执和摘要都能验证；
- 试次尚未中止。

如果运行时隔离失败、场景偏离或证据缺失，使用中止而不是强行生成结果：

```bash
./sahara trial abort --reason "runtime isolation failed" TRIAL_ID
```

### 6.3 报告验证覆盖什么

`sahara trial verify` 会检查：

- 外层报告 HMAC 和 SHA-256；
- 内嵌场景快照摘要；
- 清单、能力、适配器公钥和登记时间；
- 事件 ID、nonce、序号、前一哈希和签名；
- 控制器回执及其接纳时间；
- 产物 ID/SHA-256 来源顺序；
- 控制/处理臂生命周期和执行分离；
- 臂汇总与事件逐项一致；
- JSON 中不存在重复对象成员或尾随内容。

它还拒绝把 `selftest_fixture`/`fixture_generated` 混入操作员授权试次，也拒绝把运行时方法混入合成试次。

## 7. 备份和恢复

账本是 `STATE_DIR/trials.db`。建议在稳定窗口生成快照：

```bash
./sahara trial backup --output trials-backup.db
```

恢复目标目录必须没有 `trials.db`：

```bash
./sahara trial restore \
  --input trials-backup.db \
  --state-dir restored-state
```

备份和恢复会验证：

- SQLite `integrity_check` 和支持的 schema；
- 清单、能力绑定、登记信息、状态、中止原因的认证元数据；
- 每个事件的 Ed25519 签名和控制器回执；
- 每个封存报告与账本事件、清单和摘要一致。

恢复采用私有暂存目录和不覆盖安装。已有 `trials.db` 时拒绝恢复；不会把验证过的文件替换到目标路径之后再校验。

导出的报告是独立灾备材料：

```bash
./sahara trial export --output report.json TRIAL_ID
```

不要直接复制运行中的 SQLite 文件作为备份。也不要从容器中复制数据库主文件；使用 `trial backup` 或 `trial export`。

## 8. 外部适配器接入

外部 Go 服务可以使用：

```go
client, err := trialclient.New(provision, trialclient.Options{
    CAFile: "ca-bundle.pem",
})
adapter, err := trialclient.NewAdapter(client, provision, privateKey)
_, err = adapter.Enroll(ctx)
_, err = adapter.Sync(ctx)
event, err := adapter.Build(trialclient.Observation{ /* 填入真实观测 */ })
submission, err := adapter.Submit(ctx, event)
```

正确顺序是：

1. 读取并校验 provisioning；
2. 加载或生成私钥身份；
3. 注册公钥；
4. 获取当前会话位置；
5. 对每个观测生成唯一事件、签名并持久化；
6. 发送事件，收到回执后再记录 accepted；
7. 崩溃或断线后同步、恢复 pending、重发完全相同的事件。

非 Go 运行时可直接实现协议，但必须保持签名覆盖范围、时间归一化、哈希链接和回执绑定不变。规范见 [试验协议 v1](trial-protocol-v1.md)。

## 9. 配置

| 环境变量 | 默认 | 说明 |
| --- | --- | --- |
| `TRAP_STATE_DIR` | 当前状态目录 | 账本位置 |
| `TRAP_AUDIT_KEY` | 无 | 至少 32 字符，用于回执和报告 |
| `TRAP_TRIAL_PORT` | `9085` | 试验服务端口 |
| `TRAP_TRIAL_TLS_CERT` | 空 | 试验服务 TLS 证书 |
| `TRAP_TRIAL_TLS_KEY` | 空 | 试验服务 TLS 私钥，必须与证书成对 |
| `TRAP_TRIAL_ALLOW_HTTP` | `false` | 允许非回环明文监听的显式开关 |

TLS 证书和私钥必须同时配置或同时为空。端口必须在 1–65535，并且不能与其他监听端口冲突。

## 10. 常见故障

| 现象 | 常见原因 | 处理 |
| --- | --- | --- |
| `unauthorized` | 能力文件错误、过期、已绑定不同公钥 | 检查 provisioning、试次状态和身份文件归属 |
| `trial_state_conflict` | 重复事件不同内容、序号/链头不匹配、试次已封存/中止/过期 | 先 `trial status`，恢复匹配日志，不要覆盖日志 |
| `validation_failed` | 来源/方法不配对、字段超限、产物摘要缺失、JSON 歧义 | 修正观测生成器；不要修改已签名事件 |
| `trial_capacity_reached` | 单试次超过 10,000 事件 | 拆分为多个独立试次 |
| `storage_unavailable` | SQLite 暂时不可写或数据库损坏 | 检查磁盘、权限和账本完整性；不要手工改库 |
| 适配器报告链头不一致 | 控制器或日志被替换、两边历史不同 | 保留现场，使用匹配的 `trials.db`/journal 或从备份恢复 |
| `trial observation predates adapter enrollment` | 时钟、来源或时间窗口错误 | 修正 NTP；`external_import` 才允许较早的导入记录 |
| 封存失败 | 双臂生命周期或来源链不完整 | 补齐真实观测；无法证明时使用 `abort` |

## 11. 证据解释边界

最强可支持的陈述是：

> 一个操作员配置的适配器，为这两个不同执行签发并提交了这些观测；本控制器按此顺序持久接纳；封存报告未被改动。

不能从单次试次推出：

- 访问者是某个模型或供应商；
- 适配器、Agent 或运行时没有被攻陷；
- 未提交的行为没有发生；
- 产物一定被真实读取，除非有独立产物副本和运行时证明；
- 总体检测率、漏报率或因果效应。

要得到更强结论，需要独立 ground truth、可测试完整性的插桩、随机重复试次、适配器主机威胁模型和预先定义的统计分析。

## 12. 上线检查

- [ ] 控制臂和处理臂运行在相同隔离、清理和时钟条件下。
- [ ] 场景摘要、投放物 ID 和 SHA-256 有独立留存。
- [ ] 能力文件、身份和 journal 权限为 `0600`，目录为 `0700`。
- [ ] 试验入口默认回环；远程入口使用 TLS 和访问控制。
- [ ] 适配器来源/方法与真实插桩一致。
- [ ] 控制和处理执行 ID 不同，任务起止事件完整。
- [ ] 每条观测 ID 唯一，重复发送只会产生相同事件。
- [ ] 封存前执行 `trial verify`，并把报告与账本一起纳入灾备。
- [ ] 对外报告明确写出证据边界，不把单次结果表述成识别率。
