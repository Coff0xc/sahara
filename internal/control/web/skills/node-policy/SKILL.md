---
name: node-policy
description: Review or change a single node policy override and verify whether the node is following the intended site policy.
---

## 中文

核对节点、策略来源和当前版本，区分站点继承与节点覆盖。
对照模式、挑战开关、采样比例和有效期，重置覆盖会恢复继承站点策略。
提交前由管理员人工核对目标节点和变更内容并确认，版本冲突时停止并重新读取。
提交后核对各服务的新策略回执，回执缺失或过期时保留待确认状态。

## English

Check the node, policy source and current version to distinguish site inheritance from a node override.
Compare mode, challenge setting, sampling rate and lifetime, bearing in mind that clearing the override restores site inheritance.
Have an administrator review the target and confirm the change before submission, then stop and reload on a version conflict.
Check fresh policy receipts for each service and leave application unconfirmed when receipts are stale or missing.
