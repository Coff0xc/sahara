# 操作员、权限与双人取证

本页适用于控制库 schema 23 的单客户站点。每个操作员只拥有一个角色。站点所有者从控制主机的本地终端签发、轮换和撤销账号。管理台用于登录、执行业务、核对账号和审计历史。不同站点需要单独部署、分开管理密钥和存储。

## 先选择证据访问方式

- 单人使用时，原有管理令牌仍可按需读取证据，读取会写审计。新增的证据员账号始终要申请独立审批。
- 团队部署可在安装向导勾选“读取原始证据需另一人审批”，或创建新站点时加 `--require-evidence-approval`。已有站点停机后在控制角色的私有 `.env` 设 `TRAP_REQUIRE_EVIDENCE_APPROVAL=true` 并重新启动。受管站点读取 `control/.env`。
- 严格模式下管理员令牌不能直接读取会话证据、来源 IP、SSH 连接证据、内部代理事件证据和 AI 请求证据，也不能导出整个会话调查报告。需分别建立证据员和审批员账号。其他聚合结果和脱敏元数据按角色可见。控制主机所有者仍能改配置和访问本机密钥，应在操作系统及实际值班流程中分权。

## 配置一个团队

以下示例从站点目录的上一级执行。已经有站点时跳过 `setup`。可改用 `--state-dir DIR` 指向独立控制中心。一个命令只选一种来源。

```text
sahara setup --site team --require-evidence-approval
sahara operator create --site team --id analyst-a --role analyst --output staff-keys/analyst-a.token
sahara operator create --site team --id responder-b --role evidence --output staff-keys/responder-b.token
sahara operator create --site team --id supervisor-c --role approver --output staff-keys/supervisor-c.token
sahara operator create --site team --id audit-d --role auditor --output staff-keys/audit-d.token
sahara operator create --site team --id release-e --role publisher --output staff-keys/release-e.token
sahara operator list --site team
sahara doctor --site team
sahara start --site team
```

每次创建或轮换时在终端输入并重复独立口令。最少 15 个字符，最多 72 个 UTF-8 字节，禁止控制字符和纯空白。自动签发可用 `--password-stdin` 从受控的非交互输入流读取一行，不把口令写入命令行、脚本参数或控制台历史。数据库保留密钥的认证摘要和口令的 bcrypt 散列。命令行不会回显密钥或口令。请通过独立的受控渠道向每位值班人员交付其密钥和口令。两者均为可复制秘密，不能据此承诺独立硬件因子或抗钓鱼能力。企业身份平台接入见[组织登录](operator-sso.zh-CN.md)。

- 使用全新 `.token` 文件，保存在受管站点及控制状态目录之外。不存在的父目录会以私有权限新建，已有目录权限过宽时拒绝写入。已有文件不能覆盖。若写文件后数据库提交结果不明，先查 `operator history`，核对修订和状态，再决定是否重发。
- ID 为小写字母开头的 1 至 32 个小写字母、数字或短横线，建议使用无个人信息的值班标识。默认有效期 720 小时，用 `--ttl` 指定 1 分钟至 8,760 小时。每站点保留最多 512 个账号（含永久撤销的账号），每个账号最多 4,096 次修订，末次留给撤销。
- 使用本机回环地址或直接 TLS 访问控制中心。在“个人密钥或管理令牌”框输入个人密钥，出现口令框后再输口令。控制台只在页面内存中保存短期会话。退出、刷新或中心重启后需要重新登录。有效会话上限为站点 128 个、每人 4 个，第 5 次登录会移除该账号最近最少使用的会话。
- 本地会话有效期为 8 小时或密钥到期时间，以先发生者为准。服务端以请求活动计算 30 分钟空闲时间，控制台另按本地输入计时，避免后台刷新无限延长使用。刷新或关闭标签页不保证立即撤销服务端会话，共用设备请先点击退出。
- 在 `doctor` 中检查 `control.operators` 和 `control.evidence_approval`。密钥在 72 小时内到期或严格模式缺少可用的证据员、审批员时会给出警告。采集工作可以继续，未获批准的原始证据读取仍被拒绝。

| 角色 | 可完成的工作 | 主要边界 |
| --- | --- | --- |
| `administrator` 组织管理员 | 独立 HTTPS 中心的节点、策略、场景、调查、案件、通知、现有业务账号授权及人员会话管理 | 仅限[已登记的组织身份](operator-sso.zh-CN.md)，拒绝本地口令创建或提权，不能读取原始证据或审批 |
| `analyst` 调查员 | 告警复核、会话、[事件检索与案件图](event-search.zh-CN.md)、时间线、[案件分派](case-queue.zh-CN.md)、关联和撤回 | 无原始证据、节点变更、诱饵撤销及整案导出权限 |
| `evidence` 证据员 | 查看相关会话和 AI、内部代理索引，按对象申请并读取获批证据 | 无审批、发布和告警处置权限 |
| `approver` 审批员 | 审批或撤销证据读取许可，处理通知接收方和重放申请 | 无原始证据读取权限，不能审批本人申请 |
| `publisher` 发布员 | 预览、发布合成场景，分配节点、撤回、清理 | 不持有节点注册密钥，无人员管理权限 |
| `auditor` 审计员 | 检查健康、核验审计链、查询授权历史、查看[运营报告](operations-reports.zh-CN.md) | 只读，无取证与业务变更权限 |

在兼容模式下，旧审批令牌仅用于已有的通知流程，不能批准证据申请。独立 HTTPS 控制中心满足[强制组织登录](operator-sso.zh-CN.md)条件后，可拒绝所有本地人员会话、共享管理与审批令牌。[服务账号](service-accounts.zh-CN.md)只用于监控或 SIEM。每个已登录操作员的请求都在服务端检查当前账号、修订、角色、HTTP 方法和路由。新增管理接口默认不授予操作员。该策略与 [OWASP 授权检查建议](https://cheatsheetseries.owasp.org/cheatsheets/Authorization_Cheat_Sheet.html)一致。

## 审批一个具体对象

1. 证据员打开需要核验的对象并点击读取。未获批时，弹窗显示资源类别与对象编号。选择告警核实、案件复核或证据完整性检查中的一项。申请本身不读取证据。
2. 另一名审批员在“待我审批”里比对申请者、对象、用途和有效期，决定批准或驳回。待审有效期为 15 分钟。已批准的申请可在审批页提前撤销。
3. 证据员在原登录会话查看“取证申请”，返回原对象再次读取。授权从批准时起有效 10 分钟，只对同一登录会话、同一类别、同一对象有效。登录先到期、退出或切换账号都会使这次读取许可无法继续使用。一次批准期间允许多次读取，各次均需审计。源记录已过留存期、未采集或解密失败时，审批无法补回缺失数据。
4. 审计员查询 `evidence_requested`、`evidence_approved`、`evidence_rejected`、`evidence_revoked` 和具体读取记录。读取提交审计时再次检查授权，审计失败不返回原始内容。撤销不会收回已授权交付的副本，请独立管理导出数据及其保留期。

同一登录最多保留 32 条未过期申请，全站最多 1,024 条。相同对象与理由的重复申请返回原记录，不延长时间。拒绝或撤销后原记录到期前不重复开单。过期申请不能授权，后续申请会清理过期的临时记录，审计仍保留。

短期审批队列及其状态须与独立签名审计中相同申请的完整历史一致。服务端在申请、列表、决定、读取准入和读取审计事务中核对审计链、原申请者及其登录参考、请求资源和对象、审批员、状态修订与有效期，并复算未到期的审批投影。数据库或审计记录损坏、旧记录被部分恢复为有效批准及活动队列缺失会使对应权限检查失败。合法到期后的新申请不沿用旧许可。遇到审批权威不可用提示时，需由站点所有者对照独立审计与受保护的备份检查一致性，核对后再开放读取。

## 轮换、停用与撤销

```text
sahara operator list --site team
sahara operator rotate --site team --id analyst-a --revision 1 --output staff-keys/analyst-a-02.token --ttl 168h
sahara operator suspend --site team --id analyst-a --revision 2
sahara operator resume --site team --id analyst-a --revision 3
sahara operator role --site team --id analyst-a --revision 4 --role auditor
sahara operator history --site team --id analyst-a
```

每个命令使用实际查询到的当前修订号。角色变更、停用、恢复使用、轮换、企业授权续期和撤销都会增加修订号，旧会话的后续请求会失败。已停用账号轮换后保持停用。永久离岗时使用 `sahara operator revoke --site team --id analyst-a --revision 5`，不可逆，不能以原 ID 重建。组织账号的主体绑定在撤销后继续保留摘要，不能另分配给其他人员。

具名组织管理员在独立 HTTPS 单站点管理台的“人员权限”中也可对已存在的业务账号停用、恢复、变更业务角色或永久撤销。每次操作都需确认目标、当前修订和具体变更。新建账号、登记组织身份、续期、轮换、授予管理员角色及对其他管理员的变更由控制主机所有者处理。共享管理凭据、审计员和采用企业目录范围授权的站点不具备此管理入口。

服务端在控制审计和独立账号写入事务分别复核链条，且在账号事务内再次核验具名管理员的有效授权、目标当前修订和操作权限。变更后旧目标会话的后续请求被拒绝。已开始的请求可能继续完成。只有控制审计记录和账号签名回执均写入时，管理台才显示两者已核对。若账号记录已提交而控制审计写入失败，页面提示“控制审计待对账”；点击“核对同一请求”使用原请求标识。重复请求不会增加新的账号修订。该重试需要原管理员授权仍有效。刷新或退出后，应先查签名历史，核对实际修订和管理员记录，再决定后续操作。

## API 与审计

| 入口 | 约定 |
| --- | --- |
| `POST /api/v1/operator/session` | 个人密钥作 Bearer，JSON 正文仅含 `password`。成功返回 `201` 和一次性下发的短期 `token`、`session`、`idle_seconds`。后续使用短期 Bearer。 |
| `GET /api/v1/operator/session`、`DELETE /api/v1/operator/session` | 查询当前个人会话或退出。注销先让会话失效，再写审计。 |
| `GET /api/v1/operator/sessions`、`POST /api/v1/operator/sessions/revoke` | 查看本人所有有效登录，或结束所选的其他登录。在侧栏选择“我的登录”。 |
| `GET /api/v1/operators/{id}/sessions`、`POST /api/v1/operators/{id}/sessions/revoke` | 管理员和审计员可在“人员权限”查看有效账号的登录。仅管理员可在此处代为结束登录。 |
| `GET /api/v1/operators`、`GET /api/v1/operators/{id}/history` | 站点管理员或审计员读取账号状态和已核验的授权历史。 |
| `POST /api/v1/operators/{id}/change` | 已登记且有效的 OIDC 管理员对现有非管理员目标提交 `request_id`（标准小写 UUID）、`expected_revision`、`action`（`suspend`、`resume`、`role`、`revoke`），仅 `role` 动作另含 `role` 业务角色。正文为 JSON。成功 `200` 回传签名历史中的 `change`、当前 `current`、是否复核原交易 `replayed` 及 `control_audit_status: recorded`。`202` 和 `registry_committed_control_pending` 表示账号变更已提交，控制审计待核对。保留并重发原对象、请求标识、原修订、动作和角色。 |
| `GET /api/v1/evidence-requests`、`POST /api/v1/evidence-requests` | 证据员查询本次登录的申请或提交 `resource`、`object_id` 和 `reason`。类别为 `source`、`session`、`ssh`、`agent` 或 `ai`，用途为 `triage`、`case_review` 或 `integrity_check`。 |
| `GET /api/v1/approvals/evidence`、`POST /api/v1/approvals/evidence/{id}/{action}` | 独立审批员查询及处理。动作 `approve`、`reject`、`revoke`，正文带 `expected_version`，版本有冲突时请先刷新。 |
| `GET /api/v1/audit` | 可传 `actor=operator:analyst-a`、`action`、`from`（含）、`until`（不含）、`limit`（1 至 100）和 `before`。时间用 Unix 秒。用返回的 `next_before` 继续查询，链和当页明细在同一数据库快照中读取。 |

结束指定登录时提供列表中的账号修订 `revision` 与要结束的完整引用数组 `references`。引用不授予访问权限。修订变化、重复、已过期、本人当前登录或其他账号的引用均返回 409，须重新获取列表。查看和请求结束登录前会分别写入 `operator_sessions_read` 与 `operator_termination_requested`。如有并发退出，请以响应中的 `ended` 和刷新结果核对实际结束的数量。后续新登录和已开始处理的请求不受影响。离岗时还应停用或撤销账号。此操作不终止身份提供方的会话。

控制中心的登录、退出、拒绝、审批、关键读取与业务变更写入控制库审计。历史事件可能没有操作员字段。账号创建及授权修订写入 `operators.db` 中独立的认证历史，本机操作主体为本机账号管理权限持有人，未接入操作系统实名审计；具名管理台变更在签名历史另含管理员 ID、管理员授权修订、非凭证会话参考和请求标识。控制库中的 `operator_management_requested` 表示已记录变更意向，`operator_management_committed` 表示已观察并记录提交，`operator_management_confirmed` 表示重试已核对原签名交易，`operator_management_refused` 表示明确拒绝，`operator_management_unconfirmed` 表示仍需查询独立账号历史核对结果。没有为每一次普通列表刷新单独写审计。使用 `sahara verify-audit --site team` 只读核对控制库，另存受保护的外部检查点以发现整段历史回退。

[中心检查点](checkpoints.zh-CN.md)不含操作员库。停机后使用[全站快照](site-snapshots.zh-CN.md)或单独保存操作员库、配置及匹配密钥。恢复旧备份可能恢复已撤销账号或旧角色。重新开放服务前，对照外部离岗和轮换记录，确认人员、服务账号和节点身份均为预期版本。
