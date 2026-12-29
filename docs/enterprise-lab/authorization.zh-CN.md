# E07 单站区域授权与保全

适用范围为单站控制库，授权由站点本机的受信任运维维护。总部汇总跨站同步、正式签发及独立审阅仍待联调。示例中的账号、站点和期限仅供隔离实验。

## 启用与恢复

1. 停写，留存现有控制库、独立操作员登记库、配置和审计备份。先在 E06 确认本库对应的企业、行政区域、站点和驻留区。准备已登记的具名操作员，记录当前账号修订。
2. 将以下 JSON 写入单独的私有目录。Unix 目录和文件分别使用 0700、0600，Windows 使用项目私有文件规则。避免共享目录、链接和宽松 ACL。时间必须覆盖本次实验。
3. 配置 `TRAP_ENTERPRISE_SITE=example/east/site-a/local` 和 `TRAP_ENTERPRISE_POLICY_FILE`，后者为本地策略文件的绝对路径。重启控制端。首次启用会把绑定写入签名审计。未启用过的单机仍使用原授权逻辑。
4. 每次调整都应审核文件、递增策略修订并在同一私有目录原子替换。撤权请移除对应条目，或在独立登记库停用账号。既有登录每次请求都会重新鉴权，重新登录可刷新菜单。文件缺失、损坏、越期、账号修订不符或范围不匹配时拒绝数据操作。保留查看、结束本人登录的入口。
5. 启用后误删变量或更换站点会阻止重启。按启用时绑定恢复两个环境变量及私有文件，核验审计后重启。回退新权限时先下发仅保留必要摘要的授权。只有经审核、核对新增记录并妥善保全后，才可离线切回启用前配套备份。旧程序不理解新保全表，禁止对有保全的库执行旧版清理。

```json
{
  "format": "sahara-site-policy-v1",
  "revision": 1,
  "binding": {"tenant_id":"example","region_id":"east","site_id":"site-a","owner_region":"local"},
  "valid_from": "2026-12-01T00:00:00Z",
  "expires_at": "2027-01-01T00:00:00Z",
  "grants": [
    {"operator_id":"example-auditor","account_revision":1,"role":"auditor","level":"headquarters",
     "permissions":[{"action":"read","data_class":"summary"},{"action":"export","data_class":"summary"}]},
    {"operator_id":"example-reviewer","account_revision":1,"role":"approver","level":"region",
     "permissions":[{"action":"review","data_class":"evidence"},{"action":"hold","data_class":"evidence"}]}
  ]
}
```

本地策略与现有操作员路由权限同时生效，旧管理令牌和旧审批令牌无法代行。未分类的管理接口默认拒绝。每个账号在文件中只出现一次，不能把多个账号的授权拼到一起。

|层级与角色|允许授予的动作和数据类别|
|---|---|
|任意已登记角色|`read/summary`、`export/summary`、`overview/summary`|
|`region` 的 `administrator`|`handoff/cases`，交接给本站有调查授权的在岗分析员|
|`region` 的 `approver`|`review/evidence`、`hold/evidence`、`review/placement`|
|`site` 的 `administrator`|`read/inventory`、`assign/inventory`、`plan/inventory`|
|`site` 的 `analyst`|`investigate/observations`|
|`site` 的 `evidence`|`request/evidence`、`read/original`，原件还须独立审批并绑定对象和本人登录|
|`site` 的 `publisher`|`publish/scenario`、`publish/placement`|

## 验证与操作

- 具名登录后打开「区域治理」。总部摘要只有本站范围、目录版本、节点和计划实例计数，不含节点名、地址、原件或访问路径。实际运行状态须另行验证。
- 摘要入口为 `GET /api/v1/enterprise/summary`。导出使用无正文的 `POST /api/v1/enterprise/summary/exports`，同一会话以 `GET /api/v1/enterprise/summary/exports/{id}` 获取结果。202 表示尚未完成。队列最多 32 项、并行 2 项、15 秒执行上限、5 分钟下载期。生成前、完成前和下载时复核授权。重启丢弃内存任务。
- 区域审批员在「证据保全」选会话、SSH 或代理事件，输入规范 UUID 与本地截止时间，核对 UTC 时间后确认。`PUT /api/v1/enterprise/evidence-holds` 的字段为 `resource`（`session`、`ssh`、`agent`）、`object_id`、`expires_at`（Unix 秒）。单次最长 365 天，只可延长，同截止时间重复提交不新增记录。撤销读取权限不撤销保全。独立 AI 证据库尚未纳入本表。
- 现有自动清理和停站归档清理使用同一截止点规则。截止前保留对象和关联密文，届时仍需满足原清理天数。镜像恢复后保全继续生效。曾设保全而整张表缺失时，清理会中止。审计中核对 `enterprise_policy_enabled`、`enterprise_authorized`、`enterprise_denied`、`enterprise_hold_set` 和导出状态。保全审计只记录范围内对象摘要、类别与截止时间。
- 私有测试目录中执行 `scripts/test-windows.ps1 -Packages @('-count=1','-v','-run','^Test(EnterprisePolicy|EnterpriseHolds|RetentionHolds)','-bench','BenchmarkEnterprisePolicy','-benchtime=100x','./internal/control','./internal/enterprise','./internal/store')`。设置 `SAHARA_UI_PYTHON` 和 `SAHARA_UI_CHROMIUM` 才会运行本地真实浏览器用例。不得把单次纯判定耗时当作端到端服务容量。
