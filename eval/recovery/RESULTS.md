# #29 双节点恢复与回退 / Synthetic recovery acceptance

2026-12-23 UTC · Linux x86-64 · Go 1.27.5 · 全合成数据、回环连接及一次性数据库

## 复验入口 / Reproduce

```bash
go test -count=1 -v ./internal/app -run '^TestTwoNodeRestoreAndReplayDrill$'
go test -count=1 ./internal/decoyjournal ./internal/trial -run 'TestVerifyCompleteSnapshotAndBackup|TestControllerBackupRestoresOnlyVerifiedLedgerState'

old=$(mktemp -d)
read -r baseline < scripts/schema-15.commit
git worktree add --detach "$old/checkout" "$baseline"
go -C "$old/checkout" build -o "$old/sahara" ./cmd/sahara
go build -o "$old/current" ./cmd/sahara
python3 eval/recovery/rollback.py --previous "$old/sahara" --current "$old/current"
git worktree remove "$old/checkout"
```

已有 [跨协议 CI 命令](../protocol-chain/README.md)会验证真实回环任务链的备份还原。GitHub Actions 另执行生产 Compose 的双节点 TLS 和管理入口验收。

## 验收记录 / Observations

下表记录当时的 schema 15 → 16 演练。历史重写后，原提交 `71b61f5` 与[现用基线](../../scripts/schema-15.commit) `d4b0888` 的 Git 树均为 `592add5c5e9d06b13c4dd3022a1899fb46854d30`。上方命令用当前检出的候选版本复验，目标 schema 以本次输出为准。

| 场景 / Scenario | 脱敏证据 / Observations |
|---|---|
| 双节点、短时中断与回放 / Two-node replay | 两节点各自配置 TLS CA 与唯一节点 token。跨节点提交被拒绝。中心失联后每节点恢复 10 条队列记录。按原 ID 共确认 18 条新记录及 2 次原 ID 重放，重复新增 0 条。两个溢出事件在入队前被拒。两次实时降级留在节点计数中，恢复补传后该计数仍可查询。 |
| 备份检查点损失 / Checkpoint loss | 两节点演练中，中心备份后已确认且已离队的 1 条记录不在恢复库中。中心只保存检查点时已提交的记录。继续部署前须按入口台账核对这一窗口。 |
| 历史证据和工作流 / Restored evidence | 回环 HTTP → SSH → MCP 夹具中核验 110 条加密互动证据、36 条 SSH 生命周期证据、8 条已完成交接及 6 条审计记录。错误密钥和错误绑定中止离线验收。 |
| 独立存储 / Independent stores | 独立 AI 日志完成 1,001 条加密记录的全量快照验证，CLI 拒绝错误密钥。试验账本恢复封存状态与签名报告，拒绝错误密钥及损坏文件。Agent 中心证据使用已轮换的历史密钥验证，本地可选 Agent gateway 的工作区恢复需按部署另验。 |
| schema 15 → 16 及回退 / Cross-schema rollback | 使用真实 schema 15 旧版 `71b61f5` 与当前二进制。升级保留 2 条旧记录，切换后再确认 1 条。旧二进制拒绝打开升级库。旧版恢复原检查点保留 1 条旧记录，验证审计及原节点可重新确认。 |

单次双节点演练从断线到队列核对约 **0.14 秒**，恢复至中心可重新接入约 **0.02 秒**。较旧版回退演练从检查点到开始回退约 **0.23 秒**，恢复到旧版接受原节点的首条确认约 **0.13 秒**，检查点之外 **2 条**已确认记录缺失。时间取本机单轮演练的单调时钟，尚无生产 RTO/RPO 样本。业务负责人必须明确该窗口可接受的最大已确认记录数与持续时间。

The outage runs exercise real TLS clients and the production handler on loopback. Staged snapshots model a hub rebuild. Containers exercise Compose independently. WAN delay, large restore media, optional Agent gateway state and multi-region failover need deployment-specific acceptance. See the [operations runbook](../../docs/recovery-operations.md).

## 2026-12-23 · schema 18 复验

候选为 `d3ebee3` 的 2.14.0-dev。各轮在回环环境用 `eval/recovery/rollback.py` 生成合成记录。复验时将上方命令的 `--previous` 指向表中旧程序，`--current` 指向同平台的候选程序。

| 旧程序 | 环境 | 升级与按原备份恢复 | 恢复后缺失的检查点内记录 / 检查点后已确认记录 | 重复新增 |
| --- | --- | --- | --- | --- |
| [v2.10.1 发布包](https://github.com/Coff0xc/sahara/releases/tag/v2.10.1) 的 `agentharbor-linux-amd64` | WSL Ubuntu amd64 | 11 → 18 → 11 | 0 / 2 | 0 |
| 标签源码 `aab68d7` 构建 | WSL Ubuntu amd64 | 11 → 18 → 11 | 0 / 2 | 0 |
| 基线 `d4b0888` 构建 | Windows amd64 | 15 → 18 → 15 | 0 / 2 | 0 |

发布程序 SHA-256 为 `d2b66290a8b7e6765ce58924d5140aea5a10f504096b6aea3d1fcf104278dab2`，已核对发布清单和资产摘要。三轮旧程序均拒绝打开新库，错误审计密钥触发恢复失败。恢复原检查点后审计通过，原节点可以继续写入。每轮刻意在检查点后确认两条记录，恢复后均缺失，超过[示例站点的零丢失预算](../../docs/cutover-criteria.md)。
