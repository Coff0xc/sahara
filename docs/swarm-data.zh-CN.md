# 企业站点与遥测核对

## 从登记到恢复

管理员在设备工作区查询 `GET /api/v1/site-topology`。节点的 `registration_version` 是当前登记代次，服务状态来自该代次心跳。HTTP 与 SSH 均已报告监听就绪且策略匹配才计为节点就绪。可选服务、DNS、PostgreSQL 及本地目录模型分别显示启用、停用、未知或撤销，模型启用仅说明本地受限服务状态。缺少对应版本的报告显示未知。

节点的 `lifecycle` 提供最近五项登记、凭据更新、证据密钥轮换、撤销、恢复准备或恢复完成记录，按新到旧排列。操作员、批次编号和归档摘要以实际记录为准。该视图不包含原始恢复包、密钥及会话引用。`lifecycle_status=verified` 表明最近一项已提交变更与当前登记版本及撤销状态匹配。`current_version_unconfirmed` 时先刷新，仍有差异需复核审计。`unknown` 表示没有可确认的变更。审计链无效时隐藏历史和批次回执。

1. 按[批量登记](fleet-cli.zh-CN.md)核实来源、批次和设备清单。首次安装截止、批次激活和实际服务心跳是三个不同的状态。
2. 轮换或撤销时提交当前版本。旧设备代次的心跳不能证明新版本就绪。通过 `GET /api/v1/audit?node_id=edge-01&limit=20` 查阅节点详情，后续页传入上页的 `next_before` 作为 `before`，可同时筛选 `actor` 和 `action`。仅匹配含该节点 ID 的审计行，批次级记录另看登记回执。
3. 按[设备冷恢复](fleet-cold-recovery.zh-CN.md)执行归档检查和受权见证。核对 `fleet_recovery_prepared`、`fleet_recovered`、新登记代次、服务就绪和新策略回执。必须另查服务账号有效期、人员权限与组织登录范围。

## 跨站只读汇总

先在每个站点独立核实流 UUID、站点签名公钥及其恢复关系。将中心现有 `TRAP_CASE_SIGNING_KEY_FILE` 对应的公钥登记给汇总方。私钥留在本站。在汇总中心进程环境中把 `TRAP_TELEMETRY_TRUST_FILE` 指向本机独立维护的私有 JSON。按站点填写下列结构，示例字段仅作格式说明，不能直接使用。

```json
{
  "11111111-1111-4111-8111-111111111111": {
    "public_key_hex": "<经独立核验的 64 个小写十六进制公钥字符>",
    "lineage_id": "22222222-2222-4222-8222-222222222222",
    "expires_at": "2027-06-01T00:00:00Z"
  }
}
```

恢复副本即使换了流 UUID 或签名密钥，仍应保留原站点的 `lineage_id`。未知关系应先人工复核，不能擅自分配新的独立来源。过期授权和重复的流、公钥或恢复来源都会导致拒绝汇总。移除授权时更新独立登记文件，下一次核验重新读取。汇总无法识别被人为登记为独立来源的重叠数据。

管理员使用相同的起点、终点、粒度、时区及筛选条件，在运营报告下载签名摘要，或请求 `GET /api/v1/telemetry?from=2026-12-01T00:00:00Z&until=2026-12-02T00:00:00Z&view=signed`。仅接受已结束窗口，签名摘要不支持节点筛选。该摘要包含留存统计及生成时的全站节点、策略、服务、场景和服务账号状态计数。服务计数是快照，不属于历史窗口的业务事件。

通过管理台选择 2 至 32 份签名摘要，或向 `POST /api/v1/telemetry/aggregate` 提交 `{"signed_sites":[...]}`，请求体上限 512 KiB。连续性由 `sha256_by_site` 对照来源，`scope=verified_pinned_streams` 表明本次独立登记、公钥、签名、分项、窗口及来源去重检查通过。`stale_by_site` 标记生成后已达 90 秒的快照。签名验证不能证明设备当前在线。旧格式 `sites` 仍按未认证汇总处理，禁止混合提交。

## 通过 PostgreSQL 独立存储快照

1. 准备只含 2 至 32 个 `*.site.json` 签名文件的本机私有目录，每份不超过 64 KiB。独立登记文件放在目录外。使用受信任的私有目录保存导出的新文件，禁止混入站点目录或使用链接。
2. 第一条命令只读核对，第二条额外生成单事务 SQL。核对两次 `collection_sha256` 相同，并复核文件摘要与 `postgres_sql_sha256` 一致。命令本身不连接数据库。
3. 由数据库管理员在独立、已授权的分析数据库中执行脚本。首次创建 `sahara_analytics` 和视图需要建表与建模式权限。使用受控数据库配置，避免在命令行传入密码。

```text
sahara analytics sites --source snapshots --trust pins.json
sahara analytics sites --source snapshots --trust pins.json --postgres-sql output/sites.sql
psql -X --set ON_ERROR_STOP=on -d reporting -f output/sites.sql
```

```sql
SELECT collection, count(*) AS sites, sum(records) AS records, sum(gaps) AS evidence_gaps
FROM sahara_analytics.site_totals_v1
GROUP BY collection;

SELECT stream, generated_at, protocols, tasks, operations
FROM sahara_analytics.site_totals_v1
WHERE collection = '<collection_sha256>';
```

同一组来源调换文件顺序后仍有相同的集合摘要，重复执行脚本不会重复插入。不同集合的时间范围可能重叠，按集合分别统计。原始签名包保存在 `sahara_analytics.site_snapshot_v1.envelope`，读回后可按原登记重新核验。时间列供数据库检索，精确业务窗口以签名 JSON 原文为准。该库独立于[本机 ECS 分析库](analytics.zh-CN.md)，不参与中心业务写入、实时故障切换或证据恢复。

## 验收与边界

- Windows 本地 `TestVerifiedDeviceLifecycle` 验证变更、版本差异、审计篡改和分页。`TestTelemetrySignedSiteAndRestoredLineage` 以两个独立合成中心验证授权缺失、篡改、重复、共同恢复来源和过期拒绝。
- `TestTelemetryDurableIngressRestartAndBoundary` 验证完整批次与尾批重启对账。`TestIngressBatchReplicaRestoreAndRetention` 验证 24 个并发写请求、过期批次回收、副本重建、审计和索引完整性。`TestSharedBusinessCommitRestartRestore` 使用两个独立 SQLite 写连接，对同一正常任务执行 24 路并发重投，检查单次业务提交、回滚、重开、单受保护写入连接和副本恢复后的业务结果。
- 在本机设置 `SAHARA_TEST_PG_BIN` 为已获准的 PostgreSQL 工具绝对目录，再运行 `go test ./internal/app -run '^TestAnalyticsSignedSitesCLI$' -v -count=1` 可执行真实导入子测试。私有临时目录内创建专用集群，仅监听 IPv4 回环并在测试结束时关闭。未配置时仅运行离线导出测试。Windows 应使用项目的 `scripts/test-windows.ps1` 私有测试目录。
- Windows amd64、PostgreSQL 17.12 便携版本轮隔离验证中，重复导入两次后仍为 2 个来源，签名包读回复核通过。两份合成摘要各声明 50,000 条记录，这次测试只写入两行快照，不构成十万会话容量结果。数据库工具取自 [PostgreSQL Windows 官方下载指引](https://www.postgresql.org/download/windows/)所列的 [EDB 便携包](https://www.enterprisedb.com/download-postgresql-binaries)，按对应 SHA-256 校验，未加入发行包。
- 已使用项目固定摘要的旧版二进制执行 `TestControlUpgradePreviewBinary` 和 `TestSiteUpgradePreviewBinary`，覆盖旧库升级、旧版拒绝新库及回退重开。旧二进制不应写入新库。多连接本地观察不能外推到多中心同时写入、网络文件系统、掉电原子性或自动切换。真实组织租户、独立现场治理、长期运行和跨站自动采集仍需另外核实。
