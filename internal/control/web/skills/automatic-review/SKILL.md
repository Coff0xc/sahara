---
name: automatic-review
description: Review the current site automation rule, scenario scope, model availability and recent passive task results.
---

## 中文

核对公开规则来源、最近一次同步状态和有效框架数量。模型暂缓的候选不能视为已上线。
比对发布者、引用出处和摘要。复用了同一上游的项目只算一份证据。区分待佐证、归属冲突和已发布条目。
查看蜜罐群学习覆盖的节点、协议、会话与样本数，按接收顺序检查每一步。匿名来源可能被多人共用，诱饵可能被转发，缺失证据须保留不确定性。
确认规则版本、触发器、场景与节点是否仍匹配，过期的场景绑定应停止触发。
核对每条任务实际使用的模型或本地规则、留存样本量和缺口。
无框架标识时，按事件顺序核对工单、规则调整、有效计划等证据，注意留存缺口和授权脚本。
攻击框架模板仅按公开标记筛选，标记可能被复用或伪造，需核查交互记录。
披露时间仅支持提出假设，不能判定漏洞或攻击成功。修改规则须管理员人工确认。

## English

Check the active indicator count and last sync. Held candidates are inactive. For marker-free sessions, inspect workflow order, missing events and authorized automation.
Check for reused citations and mirrored feeds before counting corroboration. Distinguish pending, conflicting and published indicators.
Review learning coverage and each step in receipt order. Shared egress and forwarded lures can link different people.
Check the rule revision, triggers and active assignment. A stale binding must stop triggering.
Inspect the recorded ranking source, sample size and evidence gaps for each task.
Framework indicators can be forged. Check the observed interactions.
Disclosure timing is a review lead only. Require administrator confirmation for rule changes.
