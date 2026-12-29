# 2.10.1 升级与回滚说明

本文记录发布标签 v2.10.1（schema 11）到主干构建 `0c0a41d`（schema 12）的历史升级流程。两者均显示 2.10.1。下文命令和断言适用于该主干构建。3.0.0 试点和当前 3.0.1 均使用 schema 23。对已配对的旧控制库，先用原版备份，再按[合并后的升级与回退说明](recovery-operations.md)在独立目录恢复。

## 迁移前

1. 停止中心和节点写入，执行[备份与恢复验收](backup-recovery-v2.4.md)，并在副本上确认 `PRAGMA user_version`、镜像摘要和数据库文件摘要。
2. 保存现有 `node.env`、场景 bundle、gateway 文件和审计密钥。不要通过修改 `PRAGMA user_version` 伪造降级。
3. 在隔离副本运行 `go run ./eval/migration-rehearsal`；它只使用合成 schema-8 数据。需要检查输出的 `schema_version=12` 和 `rollback` 说明，不能把演练当成生产成功证据。

## 升级

1. 部署构建 `0c0a41d` 的二进制或对应镜像。首次打开 schema 11 数据库时，Sahara 创建 `scenario_assignments` 表并把 `user_version` 原子更新为 12。原有事件、节点、证据密钥和 `scenario_deployments` 保留。
2. 逐节点启动并检查 health。节点会在控制同步成功后写入受 HMAC 保护的 last-known-good 策略缓存；缓存只用于控制面过期时的 observe 降级，不会启用 challenge/narrative 或恢复处置指令。
3. 需要运营场景时，使用 `scenario-verify` 输出的 `bundle_sha256`，调用 `PUT /api/v1/scenarios/{scenario_id}/nodes/{node_id}/deployment`，首次 `expected_version` 为 `0`。随后按现有受控流程分发 bundle；节点同步时向 `/internal/v1/scenario/report` 自报告 revision/hash。
4. 通过 `GET /api/v1/scenario-deployments` 检查 desired/reported/applied。`applied` 只表示已认证节点的自报告与期望值一致，当前 `verified` 始终不可用；接口不推送文件、不回滚、不检查 listener health，也不证明 SSH→Web→AI 路径。

## 验收

- `go test ./...` 和 `go vet ./...` 必须通过。
- `go run ./eval/corpus-hash eval/corpus/v1` 必须输出 manifest 中的摘要。
- 在真实部署上运行 `eval/deploy-acceptance/00-preflight.sh` 与 `02-migrate.sh`；Docker、第二节点或 sshpass 缺失时，脚本的 77 仍表示待 VPS，不是通过。
- 对离线策略缓存执行篡改、过期、错误节点/传感器/场景和重启测试；控制面断开时 HTTP 仍只被动留证并返回 503，SSH 仍暂停。该缓存不满足 30 分钟断网或 10,000 条端到端容量验收。

## 回滚

schema 12 高于旧二进制支持的 schema 11。发现迁移、证据解密、health 或队列异常时，停止服务并恢复升级前的数据库、配置和镜像备份；不要直接把 `user_version` 改回 11。升级后产生的事件以恢复点为界，需在维护记录中标明可能丢失的窗口。

场景 assignment 只在 schema 12 数据库中存在。恢复 schema 11 备份会丢失升级后 assignment、自报告和相关审计记录；场景 bundle 本身仍需按部署清单重新分发和核对。
