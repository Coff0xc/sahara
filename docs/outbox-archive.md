# 节点 outbox 加密归档与恢复

此切片处理 HTTP/SSH 节点已经持久接纳、尚待中心收取的 outbox 事件。它不扩展 outbox admission，也不构成新的协议响应路径。

`archive-outbox` 通过独立只读 SQLite 连接取得一致的有序快照，把每行的 event ID、SQLite 创建时间和原始 JSON payload 编码为规范 NDJSON。它边读边写，每次只保留一个明文段和一个预读记录；并发采集可继续写入 WAL。记录按明文字节数分段，每段用节点 `TRAP_EVIDENCE_KEY` 再次加密。每个密文段拥有独立 SHA-256；manifest 保存段计数、明文/密文摘要和整份有序明文摘要。checkpoint 文件单独保存 archive ID、manifest SHA-256、记录数和段数。

`verify-archive`、prune 和 restore 都逐段解密校验。Prune/restore 在一个 SQLite 写事务里逐条校验或插入，只有所有 segment、整体摘要与 checkpoint 均通过后才提交；末段损坏或容量不足会回滚整批操作。验证器仍保留 event ID 集合以拒绝跨段重复 ID，因此其内存除当前 segment 外会随记录数量增长；仓库对单个归档最多 1,000,000 条设置硬上限。

## 建议流程

1. 通过部署密钥管理方式在受限运维主机注入对应节点的 `TRAP_EVIDENCE_KEY`；不要把密钥写在 CLI 参数、shell 历史或报告中。
2. 运行 `sahara archive-outbox --database OUTBOX.db --output NEW_ARCHIVE_DIR --checkpoint CHECKPOINT.json`。目标目录和 checkpoint 必须全新；checkpoint 必须放在归档目录外。
3. 将整个 archive directory 和 checkpoint 复制到分离的受控介质/位置。保留源数据库与原密钥。
4. 在归档副本上运行 `sahara verify-archive --archive ARCHIVE_DIR --checkpoint CHECKPOINT.json`。恢复时先运行 `restore-archived-outbox`，队列恢复并核对后再启动节点重投。
5. 仅在备份策略明确允许时运行 `prune-archived-outbox`。该命令会在删除前重新验证全归档，并且只删除仍与归档中的 event ID 和 payload 完全一致的行。

archive command 使用 SQLite snapshot，所以并发写入可在读取快照之后继续入队；后续 prune 不会误删快照后新增的事件。若某个快照行在归档完成后被修改或消失，prune 事务整体失败并保留当前队列；不会按“部分匹配”进行清理。恢复执行同样以整个 archive 为单位：损坏、错误密钥、ID/payload 冲突或 lane 容量不足均不留下部分恢复。

Prune 和 restore 为确保整批原子性，会在写事务内逐段验证；运行期间其他 outbox 写入可能等待 SQLite writer lock，超过 SQLite busy timeout 时会被拒绝。生产操作应先停止对应节点服务，完成维护后再启动；在线执行只读 archive 不受此限制。

checkpoint 除了绑定 manifest 摘要，也以节点 `TRAP_EVIDENCE_KEY` 做域分离 HMAC，能检测无密钥者同时替换归档与 checkpoint 的篡改。它不带可信远程时间戳，也不能阻止持有节点证据密钥的一方重写两者或恢复到较旧的合法 checkpoint；需要在独立只增写系统保存 checkpoint，并建立外部保留/审核策略。

此实现只归档节点 outbox，不清理中心事件库、AI journal 或 Agent ledger，也没有自动定时、留存决策、死信分类、远端对象存储或审计事件自动关联。`archive-outbox` 使用配置的 `TRAP_SPOOL_LIMIT`（默认 10000）作为打开队列的容量参数；操作时应与节点实际运行配置一致。

## 离线协议边界

本切片没有启用离线 HTTP/SSH 交互。策略 last-known-good cache 只用于保守策略状态恢复：断开控制面后 HTTP 仍被动留证并返回 503，SSH 仍暂停。outbox 归档处理的是已经接纳的事件，不会替代中心控制响应、重建 SSH/HTTP 会话状态、提供离线 credential lifecycle，也不会验证中心断线 30 分钟后每个协议仍能继续运行。

把协议响应脱离中心需要另一个端到端切片：节点必须以签名/摘要验证的 bundle 驱动本地确定性 persona 与 credentials；HTTP、SSH、MCP 和 public AI 要有独立状态及事件 ID；策略必须能离线过期并保持保守模式；本地多队列需持续公平投递、容量计数和恢复；真实客户端断网验收要证明不会复活被撤销凭据或把合成响应当作实时中心状态。现有缓存与归档没有满足这些条件，因此不打开离线 deception。

## 已验证范围

- `internal/archive` 覆盖流式多段写入/访问、checkpoint 对照、段篡改拒绝、迭代源错误清理和禁止覆盖既有目录/checkpoint。
- `internal/delivery` 覆盖独立只读快照、验证后精确清理、变化源行不删除、10,000 条多段归档、幂等恢复和末段损坏时 prune/restore 事务回滚。
- `internal/app` CLI smoke 覆盖 archive、verify、prune、restore 全流程及空队列安全拒绝。
- 这些测试不代替 30 分钟双节点断网、多队列 10,000 条端到端吞吐、目标文件系统断电恢复或外部 checkpoint 运营验收。
