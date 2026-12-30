# Changelog

All notable changes to Sahara are documented here.

Format based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/).
Version numbers are the `control.Version` string in `internal/control/server.go`.

## [Unreleased]

## [3.1.0] - 2026-12-30

**隔离业务演练与调查复核 / Isolated business exercises and investigation review · 控制库 schema 23**

### 新增与改进

- 533 个行业入口可办理合成业务。同类业务可共用规则。生产报工、分批点收、质检退回、物流签收等操作按实际数量和状态推进。只有同一工作区内已授权、已发布的直接上下游可以互查进度。
- 在 HTTP 或 MCP 上续办共享工作区，使用 SQLite 或 PostgreSQL 保存业务和提交确认。节点恢复后可补送未确认的引用。优化列表、关联查询和历史回放，重试同一请求不会重复记账。
- 管理员可以预览企业服务编排，核对容量和跨节点共享证据，再确认发布。受管模型可生成合成场景，经预览激活后按心跳分发。抽检、隔离和纠正记录按档位反馈，重放不重复计数。
- 调查页区分实际交接与计划关联。审计页可在同一检查点筛选和翻页。加强了复核凭据、命名管理员权限、租户边界和区域恢复时的证据核验。
- 源码包内的 `sahara-component` 和 `sahara-layout` 工具可将已获授权的静态 HTML 映射到预置模拟区块，在本机校对后导出。两项工具需从源码构建。

### 升级注意事项

- 从 3.0.1 升级时控制库仍为 schema 23。先备份并验证恢复路径，再核对共享账本和节点版本。若需降级，旧版无法读取新版自动发布回执，请先使用新版完成一次普通发布。

### Added and changed

- Run synthetic transactions across 533 industry entry points. Related activities can share rules. Production, partial receipt, inspection and shipment steps enforce quantities and state transitions. Linked progress is visible only for authorized, directly connected services published in the same workspace.
- Resume shared workspaces over HTTP and MCP. SQLite and PostgreSQL store business changes and confirmation references together. Nodes can resend pending references after recovery. Indexed lists, linked queries and replay preserve idempotent retries.
- Preview service placement, capacity and evidence of shared storage before publishing. Activate a managed model's synthetic scene and distribute it through node heartbeats. Review, hold and correction counts feed back in bands, excluding replays.
- Distinguish observed handoffs from planned connections and page through filtered audit records at a fixed checkpoint. Strengthen checks on review receipts, named administrator permissions, tenant boundaries and regional recovery evidence.
- Build `sahara-component` and `sahara-layout` from the source archive to map authorized static HTML to built-in simulation sections, review the result locally and export a layout or component.

### Upgrade notes

- Control schema 23 is unchanged from 3.0.1. Back up the site, verify recovery and check shared ledger and node versions before upgrading. Older programs cannot read the new automatic publication receipts. Complete a regular publication with the new version before downgrading.

[Full comparison / 完整变更](https://github.com/Coff0xc/sahara/compare/v3.0.1...v3.1.0)

## [3.0.1] - 2026-12-29

**维护版本 / Maintenance release · 控制库 schema 23**

### 修复

- 修复 Windows 节点登记时间边界测试在慢速 CI 运行器上出现的间歇性失败。测试以安装回执的时间和证书到期时间为基准，精确核对原有拒绝结果。
- Windows 完整 Go 测试的单包超时上限由 20 分钟调整为 30 分钟，仍受 40 分钟 CI 作业总时限约束，全部测试继续执行。
- 程序版本、容器镜像、双语文档和发行元数据同步至 3.0.1。3.0.0 和 3.0.1 都使用控制库 schema 23，补丁升级按常规备份和版本校验流程进行。

### Fixed

- Derive fleet enrollment and certificate expiry test boundaries from the recorded installation receipt, preventing false failures on slow Windows CI runners.
- Give the full Windows Go test package a bounded 30-minute timeout within the existing 40-minute CI job budget.
- Align product, container, documentation and release metadata with 3.0.1. Both 3.0 releases use control schema 23.

[Full comparison / 完整变更](https://github.com/Coff0xc/sahara/compare/v3.0.0...v3.0.1)

## [3.0.0] - 2026-12-29

**从 v2.10.1 升级到 Sahara 3.0** · 控制库 schema 23 · Windows、Linux、macOS · amd64 与 arm64

3.0 让调查员从一条告警追到具体任务。比如两个会话都提交了只读计划，调查员可以查清每个会话当时拿到了哪个版本、哪一步触发拒绝，以及后来补到的证据是否改变判断。以下内容覆盖上个公开标签以来的开发版本。

### 解决了哪些问题

| 过去的困难 | 3.0 的处理方式 | 在哪里核对 |
| --- | --- | --- |
| 相同来源的不同任务容易被串成一条链 | 以一次性交接和回执关联会话，把同源线索和证据缺口分开 | 任务时间线 → 证据出处 |
| 迟到证据改变结论，交班时难以解释 | 按中心接收时间回放，临时排除事件，对比前后差异，保留调查修订记录 | 调查时光机、案件比对 |
| 平台已下发配置，节点可能仍在运行旧版 | 对照计划、应用版本、心跳和路由自检，支持单节点试用和回退 | 蜜罐群 → 动态拓扑 |
| 断网后无法区分未收到、重复和已处理 | 节点保留待确认批次，中心去重并拒绝同号冲突，失败记录可复核 | 队列、死信复核、投递回执 |
| 工具显示已发送，值班团队却找不到记录 | 分开记录投递、接收、检索、建单和签收，支持按批次核账 | SIEM、通知交接、运营报告 |
| 旧库版本相同却无法选择迁移路径 | 按实际库版本和站点形态预检，在新目录恢复并核验 | 迁移向导、恢复核验 |

### 新增功能

- **蜜罐编排**。双语画布提供 90 组、1,045 个只读 HTTP 资源。可维护站点资产、区域和暴露范围，预览分配差异，分离审核和发布职责，保存草稿，试用新版本并查看节点反馈。支持按节点撤回和清理回报。
- **跨协议任务**。HTTP 导出、虚拟 SSH 维护与 MCP 恢复任务共享只读对象、修订和有时限的交接凭据。工作流编译器、离线预览、版本分配和审计回退覆盖场景生命周期。多步门户可按节点启用。
- **调查与案件**。时间线显示权限风险、交接、撤销、过期及缺失记录。案件可分派、补充、撤回关联、设置留存保护、分段导出脱敏签名包并离线核验。按证据到达顺序回算使用当前规则，原始记录保持不变。
- **行为研判**。跨会话查找重复操作序列，将框架标记链接到来源和规则版本。支持计划复核、规则候选审批与回退、可选的本地模型复核。行为信号只用于调查，不能证明操作者身份或 AI 自主决策。
- **交互与试验**。扩展网页资源、SSH 虚拟文件、MCP 资源与提示、合成模型详情和流式响应。补充 FTP 等协议兼容性与仅限回环的 Modbus/TCP、MQTT 夹具。独立智能体边界试验支持一次性授权、适配器登记、签名回执、配对封存、离线复核及试验账本备份恢复。
- **日常运营**。增加本机设置、离线自检、双语向导、快捷键、助手、组织登录、独立证据审批和监控及 SIEM 服务账号。按角色显示站点和区域健康、存储、证书、留存与积压。
- **数据交付**。新增脱敏 ECS 事件流、持久游标、留存缺口、Wazuh 批次核对、重复通知聚合、连接器限额与失败指标。外部观测支持缺口补传及版本记录。
- **连续性**。增加节点加密队列分段归档、核验、按原记录清理和幂等恢复。提供同步恢复副本、检查点、审计与历史证据核验、双节点恢复及回退演练。可选 Public AI 服务单独校验日志、待发队列和密钥配对。

### 修复与性能改进

- 修复 TLS 入口遗漏场景报告和蜜罐群读取回执的问题。修正网关缓存路由导致的错误分流，区分控制中心地址和采集入口，统一受信代理的来源处理。
- 修正同一会话稍后出现诱饵凭据时漏关联的问题，将关联绑定到具体事件。修复时间线同时间戳分页、迟到事件使旧结果失效及恢复后调查版本不一致的问题。
- 修复断线后读取回执丢失、坏队列项阻塞后续投递、恢复后沿用旧 SIEM 游标的问题。损坏记录保留在死信中，正常记录可以继续补投。
- 修复退出或切换会话后旧响应覆盖当前页面、登录资源加载受限和重复登录等待的问题。证据与导出结果按当前页面和权限核对。
- 修复试验同步并发读取混用不同账本状态、流式响应尾帧不一致和 AI 日志容量错误不明确的问题。新增 `ai-migrate` 以便离线核验并迁移到更大容量的新库。
- 减少时间线重复计算、单次事务中重复读取资源清单及复核队列重复写入，缩短副本与检查点阻塞。SQLite 写入竞争只重试获取事务，避免重复执行业务操作。
- 将历史导出和采集时的脱敏规则对齐。增加 Windows 私有目录检查、节点登记密钥兼容升级、MCP 会话容量与磁盘就绪检查。构建工具链更新为 Go 1.27.5，`x/net` 更新为 v0.65.0，`go-jose` 更新为 v4.1.9。
- 修复 Unix 演练目录权限、合包脚本加载和角色导航回归。源码包包含本地演示、双语产品图和数据表。发布流程核对版本、变更正文、交付清单和校验和。

### 升级前必读

1. 项目从 **AgentHarbor** 更名为 **Sahara**。Go 模块、CLI、镜像、路径、部分配置、指标与请求头已变化。检查集成脚本、旧调查包和 AI 日志。v2.10.1 标签为 MIT，3.0 源码采用 [AGPL-3.0](https://github.com/Coff0xc/sahara/blob/v3.0.0/LICENSE)。
2. v2.10.1 标签使用 schema 11，部分同名后续构建使用 12。先停写，核对 `PRAGMA user_version`、程序摘要和密钥代次，用匹配旧版制作一致备份并加密保管。较早的独立库或已配对主库用原生备份在新目录执行 `restore` 和 `control-recovery-verify`。
3. 对于符合条件的 schema 22 站点，使用 `site-upgrade`（受管三角色站点）或 `control-upgrade`（未配对的独立中心）。先升级中心，再逐节点验证。旧程序无法读取 schema 23。外部观测台账在首次成功补传缺口后升级至 v3，回退需要保留原目录、旧台账、程序、备份和匹配密钥。
4. 现场容量、误报率、分析员盲测和跨区恢复仍需独立验收。合成测试中出现过写入尾延迟和复核排队超限，联合质量评估未达到自动共享标准。自动共享保持关闭。高交互隔离和多站点演练需单独核准环境。

[整站迁移](https://github.com/Coff0xc/sahara/blob/v3.0.0/docs/site-upgrade.zh-CN.md) · [独立中心](https://github.com/Coff0xc/sahara/blob/v3.0.0/docs/control-upgrade.zh-CN.md) · [恢复流程](https://github.com/Coff0xc/sahara/blob/v3.0.0/docs/recovery-operations.md) · [评估记录](https://github.com/Coff0xc/sahara/blob/v3.0.0/docs/enterprise-lab/latest-results.zh-CN.md)

### What's new since v2.10.1

- **Follow a task across services.** A shared read-only object, revisions and single-use handoffs connect HTTP, virtual SSH and MCP. Inspect permissions, provenance, gaps and revocations on one timeline. Shared addresses remain weak signals.
- **Review a decision with the evidence available at the time.** Replay by hub receipt time with current rules, exclude events temporarily, compare revisions and verify signed, redacted case exports offline. Assign cases, protect retained records and review source access separately.
- **Roll out a fleet in stages.** Plan from 1,045 HTTP resources in 90 groups. Review placement, pilot one node, compare applied revisions and route checks with the approved plan, then expand or roll back.
- **Operate across teams.** Local setup, organizational sign-in, scoped service accounts, evidence approvals and bilingual dashboards support separate duties. Correlate notification receipts, ECS cursors, Wazuh batches and downstream acknowledgements.
- **Evaluate behavior.** Review repeat sequences and versioned framework indicators. Compare policies on synthetic tasks or use signed, paired agent trials. Attribution and field effectiveness require separate evidence.
- **Recover queued work.** Archive and restore encrypted outbox segments, inspect failed deliveries, reconcile late receipts and rehearse checkpoint recovery. Independent AI journals have their own capacity checks and migration path.

### Fixes and upgrade impact

- Corrected stale gateway routes and missing TLS receipt paths, late credential associations, tied timeline cursors, stale console responses after logout and trial snapshot races. Corrected the final streaming usage frame and distinguished a full AI journal from other recording failures.
- Prevented malformed queue entries from blocking healthy records. Retained read receipts until acknowledgement, rejected conflicting replays and invalidated stale SIEM cursors after recovery. Reduced repeated inventory reads, replay work and checkpoint contention.
- **Breaking changes** include the AgentHarbor rename, AGPL-3.0 licensing for this tree and control schema 23. Stop writes and preserve matching binaries, encrypted backups and key generations. The v2.10.1 tag used schema 11. Restore legacy primary backups into an empty directory and verify recovery. The dedicated site and unpaired hub upgrade commands cover eligible schema 22 layouts only. A successful gap supplement also upgrades the external ledger to v3. Keep the old ledger for rollback.
- Isolated tests exposed tail latency and scheduling misses. Automatic sharing remains off. Validate capacity, recovery and alert quality at each site before cutover.

[Full commit comparison](https://github.com/Coff0xc/sahara/compare/v2.10.1...v3.0.0) · [Product guide](https://github.com/Coff0xc/sahara/blob/v3.0.0/README.md) · [中文指南](https://github.com/Coff0xc/sahara/blob/v3.0.0/README_ZH.md)

## [2.10.1] - 2026-11-30

First public source release.

### Added

- Public GitHub layout: MIT license, legal/security policy, CI, issue/PR templates, Dependabot, release workflow, secret scan.
- Credential correlation across HTTP/SSH/AI (`/api/v1/events/{id}/chain`, `TRAP_CORRELATION_KEY`, schema 11).
- Public OpenAI-compatible adapter (`internal/publicai`, optional `public-ai` profile).
- Scenario compiler and eval harness (`eval/scenario-01`, `eval/credential-chain-demo`, deploy-acceptance scripts).
- Additional gateway / lure-protocol packages used by the 2.9–2.10 work.

### Changed

- Runtime version string set to `2.10.1`. Default compose image tag `sahara:2.10.1`.
- Operator docs rewritten without deployment hostnames or addresses.

### Security

- Production evidence packs, vendor source mirrors, SQLite outbox samples, and operator access notes are excluded from the public tree.

## [2.7.0] - 2026-11-30

HTTP/SSH protocol contract, planted-credential evidence, and exec session mode.

## [2.6.0] - 2026-11-30

Protocol contract, POSIX-ish shell, planted SSH credentials.

## [2.5.0] - 2026-11-29

HTTP pause/offline passive evidence, evidence key history (schema 8), SSH terminal mode, scenario credential status. See `docs/release-v2.5.md`.

## [2.4.1] - 2026-11-28

Collection reliability, evidence integrity, dead-code removal.

## [2.4.0] - 2026-11-28

Versioned scenarios, isolated production operations, standalone compose and host egress. See `docs/release-v2.4.md`.

## [2.3.0]

Imported Go 2.x baseline (HTTP/SSH/MCP hub and nodes, Python 1.2 retained as oracle).
