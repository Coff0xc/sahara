# 恢复前核对授权基线

旧备份可能带回已撤销的服务账号、已降权的人员或已轮换的采集端身份。用 `sahara access-baseline` 在可信来源停机时登记授权状态，灾后在隔离副本上逐类核对。**核对成功只说明签收时的本地记录相符。它不批准上线，也不改变账号、启动服务、恢复数据库或联系身份提供商。**

若受管站点的原件仍在，优先用 [site-access-check](site-access-check.zh-CN.md) 同时比较原站、指定加密归档及恢复副本。需要提前证明某个受管归档与原站的关系，使用 [site-access-proof](site-access-proof.zh-CN.md)。这里的基线同时支持受管站点和独立控制中心，记录授权状态而不绑定具体备份包。恢复介质的来源、摘要和归档验证需要独立完成。

## 一次性准备

1. 在可信机器上准备三个互不包含的本机私有目录 `signer`、`trust`、`receipts`。都要在站点、控制库和发布目录之外。可以用 `sahara private-dir create --dir NEW_ABS_DIR` 创建。Windows 检查私有访问权限，Linux 目录用 0700、文件用 0600。所有输出必须是新文件，避免使用链接、共享盘或同步目录。
2. 用独立密钥签收。下面的 `PIN` 和 `RECEIPT` 要换成独立保管方提供的 64 位小写十六进制值，目录用实际本机路径替换。示例中的序号代表不同登记，按实际登记簿填写。

```text
sahara access-baseline keygen --signing-key signer/owner.baseline.key --trust trust/owner.baseline.pub
```

公钥文件为 Ed25519 SPKI DER，私钥为 PKCS#8 DER。公钥的 `trust_sha256` 在初始化时通过独立渠道固定。签收私钥仅在可信来源登记时使用，不能放入站点、备份或恢复机。保管方另存最新序号、完整文件的 `baseline_sha256`、签收时间、有效期和来源对应关系。建议将见证记录置于独立写保护介质或有双人复核的登记系统。仅分成三个目录不能保证抵御整机回退。

## 在可信原件登记

先停止全部角色、后台任务、数据库客户端和其他写入者。受管站点需要独占站点锁、监督器锁并能临时保留本机端口。独立控制中心用私有 `.env` 上的排他锁与新版中心和账号命令协调。旧程序、直接写库工具和外部写入者可能不配合锁，必须人工确认已停稳。遇到 WAL、SHM 或回滚日志先保留现场，按受支持流程核查和恢复，勿手工删日志绕过检查。

受管站点使用站点根目录。若人员库和服务账号两类均已启用，可执行以下命令。

```text
sahara access-baseline capture --site original --signing-key signer/owner.baseline.key --trust trust/owner.baseline.pub --trust-sha256 PIN --sequence 41 --ttl 1h --output receipts/41.baseline.json
```

独立中心使用含私有 `.env` 和 `control.db` 的目录。受管站点和独立中心的根目录均不能置于设备、批次或角色目录下。下例只适用于经独立记录确认从未启用人员库、服务账号的部署。

```text
sahara access-baseline capture --state-dir control --signing-key signer/owner.baseline.key --trust trust/owner.baseline.pub --trust-sha256 PIN --sequence 42 --ttl 1h --no-operators --no-services --output receipts/42.baseline.json
```

- 默认要求 `operators.db` 和整个 `service-accounts` 目录都存在且可核实。两项缺省声明可以单独使用，仅在登记时允许，且对应库或目录必须实际不存在。空库、空目录、孤立撤销标记和无法验证的记录都会失败。声明会写入签名，核对时不能临时豁免。工具无法独立证明一个已消失的库从未用过。
- 使用可信时钟。有效期默认一小时，可选一分钟至 24 小时的整秒时长，从开始采集时计。序号为 1 至 9007199254740991 的十进制整数。对同一来源每次严格递增且不复用。只有命令成功、输出 `captured` 且外部保管方完成签收，基线才可用于核对。程序没有自行维护“最新”数据库，不能从待核文件反推可信序号和摘要。
- 每次重要授权变更后及时更新基线并独立签收。示例两个序号是不同来源的示例，不能相互替换。不要在待核副本上重新登记来消除差异。

## 恢复副本保持停机和隔离

先独立验证备份并恢复到新目录。原站点和副本都保持停机。只恢复独立控制主库，通常还缺少 `.env`、`operators.db` 和 `service-accounts` 中的注册及撤销文件。请从另行验证的受保护副本恢复这些原件。不能靠新建空库、重发账号或忽略撤销标记补齐。使用单点登录时还需核实原路径上的本机 OIDC 设置和显式指定的颁发方 CA。

以下示例适用于已独立确认官方恢复流程会更新 SIEM 流标识的隔离副本。分别从保管方取得对应来源的最新凭据。

```text
sahara access-baseline verify --site restored --trust trust/owner.baseline.pub --trust-sha256 PIN --baseline receipts/41.baseline.json --latest-sequence 41 --baseline-sha256 RECEIPT --expect-renewed-stream
sahara access-baseline verify --state-dir restored-control --trust trust/owner.baseline.pub --trust-sha256 PIN --baseline receipts/42.baseline.json --latest-sequence 42 --baseline-sha256 RECEIPT --expect-renewed-stream
```

默认要求流标识保持一致，核对原件时省略 `--expect-renewed-stream`。显式指定该参数会反向要求流标识已经改变，所有其他分类仍严格相等。标识变化本身无法证明恢复来源。若准备上线，需另外核实 SIEM 订阅、游标、身份隔离、备份来源及签收以后全部变更。

| 结果 | 处理方式 |
| --- | --- |
| `matched_at_capture` | 只表示签收时记录相符。检查 `unobserved_seconds` 及其间的外部授权台账，再由负责人单独作上线决策。 |
| `changed` | 非零退出。按 `differences` 检查差异。以 `_revocations_decreased` 或 `_suspensions_decreased` 结尾表示该类撤销或暂停计数变少。同数量身份替换也会因记录不同被拒绝。 |
| `unverified` | 非零退出。按 `reason` 查明停机条件、缺失人员或服务库、配置与主库完整性、时间窗口或外部见证问题。参数和路径错误可能没有 JSON，仍应拒绝放行。 |
| `signature_only` | 只完成封存签名与历史回执核对，不读取站点，绝不能作为恢复通过条件。 |

任何命令失败、核对未执行、见证不可确认或未观察时段无法解释，都应继续隔离，联系授权负责人独立复核，必要时走既有的受控撤销和重新签发流程。不要通过调整系统时间、替换公钥、重签旧清单或覆盖原件来处理。工具固定报告 `release_authorized=false` 和 `current_access_verified=false`，不会替用户恢复权限或阻止其他人跳过手动核对直接启动。

## 可复核范围与限制

| 分类 | 所核记录 |
| --- | --- |
| 人员 | `operators.db` 的账号、角色、本地登录或 OIDC 绑定、有效窗口、暂停、撤销、修订与完整变更历史。校验账户及变更记录的认证信息和孤立记录。 |
| 服务账号 | 监控与 SIEM 等签发记录、角色、绑定和实际撤销标记。账号自然到期按有效窗口判断，时间流逝本身不作为登记变更。 |
| 节点 | 注册状态、节点凭据、撤销、证据密钥及轮换历史。 |
| 控制中心 | 数据库结构、审计链及链头、策略、证据审批、工作流撤销、案件分派历史、连接器和 SIEM 流。普通审计新增也会使链头改变，不能把每一处差异都解释为撤销回退。 |
| 静态配置 | 磁盘上的控制配置、受管站点及采集角色配置、显式 OIDC 配置和颁发方 CA。仅凭环境变量注入的运行配置、远程组织目录、实际外部 MFA 状态和未持久化会话不在此范围。 |

仅支持当前数据库结构、非空且可验证的审计链、未配对恢复副本的中心。本机受管模式另受整站盘点限制。独立主库和人员库单文件检查上限为 8 GiB，服务账号目录最多盘点 8192 个文件，含撤销标记。文件内容及元数据前后复核，核对大量数据需要预留完整扫描时间。工具不验证整份业务数据全部相同，也不认证外部身份提供商当前的组织成员资格。

`sahara-access-baseline-v1` 清单内只存类别统计、带随机量且以站点审计密钥认证的分组绑定、签收参数和签名。每次登记重新随机化。输出不包含账号、外部主体、密钥、可复用凭据摘要或审计头。清单仍含敏感运营统计，签名不提供保密性，应按私有文件保存。没有可信原件、密钥失守、时钟或独立台账同时回退、签收后未登记的撤销，都无法靠本次匹配排除。

## 过期后审计

可将签名清单、公钥和独立历史签收记录长期分开留存。审计使用当次历史序号和文件摘要。保留兼容该结构版本的已验证工具以便复核。

```text
sahara access-baseline inspect --trust trust/owner.baseline.pub --trust-sha256 PIN --baseline receipts/41.baseline.json --sequence 41 --baseline-sha256 RECEIPT
```

过期清单会显示 `expired=true`。恢复核对始终拒绝过期、未来时间、序号错误、公钥不匹配或被修改的清单。
