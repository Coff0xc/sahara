# E27、E28 本机模型排序与共享预算

适用于独立实验目录中的[合成草案](ai-drafts.zh-CN.md)和[本地运维](ai-remediation.zh-CN.md)。默认不启用。本地服务须由操作员确认只在本机处理并固定版本，使用合成账号与日历。现有测试只访问进程内回环夹具，不包含模型权重。

## 启用与停用

先按 E27 准备日历、发布权限、独立复核人以及私有目录。可在 `sahara-ai-authority.json` 顶层增设以下字段。示例值保持关闭。启用前填入已核对的模型摘要与本机端口，检查模型别名不含组织信息。修改模型或端口后须重新生成方案和审批。

```json
{
  "local_model": {
    "name": "synthetic-selector",
    "revision_sha256": "替换为独立核对的64位小写非零摘要",
    "port": 39999,
    "enabled": false
  }
}
```

仅当 `enabled` 为真且显式选用对应命令时，程序向 `http://127.0.0.1:<port>/v1/chat/completions` 发出受时限约束的排序请求。现有模型适配器发送枚举事实及候选序号，实际业务标识、日期、金额、审核人和操作代码留在本机。响应只能返回一次候选排列，例如两个候选返回 `[1,0]`。拒绝重定向、工具调用、重复序号、额外动作和无效内容。配置摘要记录管理员核对的模型版本，未对服务进程或实际权重做远端证明。

```powershell
go build -mod=readonly -o $exe ./eval/enterprise
& $exe draft model $binding $privateDir 20
& $exe draft queue $binding $privateDir
& $exe draft inspect $binding $privateDir $batch
# 独立复核后，按 E27 为该批次放置有效审批。
& $exe draft approve $binding $privateDir $batch
& $exe remediation preview-model $binding $privateDir $batch
# 核对计划、模型版本与操作摘要。按 E28 换用专门针对该操作的审核文件。
& $exe remediation apply $binding $privateDir $operation
```

`$exe` 指向新建的实验程序，`$binding` 与日历一致，`$privateDir` 是专用的当前用户私有目录。批次和操作摘要分别来自上一步结果。显式限额为 1 至 100 的十进制整数，省略时请求至多 100 次。无论实际调用几次，100 份双语草案都要经确定性模板、引用和内容重算。额度不足的条目直接使用模板。未审草案不能用于运维。

- 预算按同一实验库和日历持久记录。草案和运维共享次数及费用上限。每次先在 SQLite 事务内预留，再在事务外等待响应。崩溃、中途停用和超时不返还可能用掉的额度。队列区分已预留、剩余和批次估算，未取得真实账单时实付为 null。
- 运维先保存可手工处理的方案，至少有两个合格选项、启用模型且 `automatic` 为真时才做排序。方案过期、审批不符、权限或对象变化均阻止自动执行。事务内完成副作用与回执。重复执行已核准操作返回 `duplicate`。
- 停用时先将 `automatic` 和 `local_model.enabled` 设为 false。停止新派发，保留审计、已有批准包和数据库。使用 `draft generate` 或 `remediation preview`，由独立人员按手工操作摘要重新审批。旧记录支持回读，重新启用不会重置预留。新增字段采用可选 JSON，SQLite 表结构不变。旧程序遇到新审计字段时应保持只读并使用升级前经核对的独立副本回退，禁止覆盖新记录。

## 实测边界

```powershell
./scripts/test-windows.ps1 -Packages @('-count=1','-v','-run','^TestLocal(Draft|Remediation|Ranker)','./internal/enterprise','./eval/enterprise')
```

本机夹具的 100 次合法响应均通过，形成两种语言与两条主线各 25 份，预估 300 个费用微单位。另一路限制为 2 次草案、1 次运维、97 次草案，审批前执行被拒，批准后一次生效，再次执行只返回回执。人工修订时间、模型推理质量及实际费用均未测量。
