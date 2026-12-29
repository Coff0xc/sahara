---
name: alert-review
description: Prioritize open alerts using permission risk and the recorded outcome before acknowledging or closing an alert.
---

## 中文

先查看未处理告警和来源筛选范围，核对权限风险的判定理由、关联事件和操作结果。
优先复核中心确认拒绝且业务状态未变的越权写入尝试，勿将其描述为写入成功。
只有旧版严重度时注明缺少新版判定，避免据此推断操作结果。
变更状态前由有权限的操作员人工核对告警和目标状态并确认，若记录已更新则重新读取。

## English

Check open alerts and source filters, then compare the permission risk rationale with the linked event and recorded outcome.
Prioritize unauthorized writes that the center confirmed it denied without changing business state and describe them as attempts.
Flag legacy severity scores that lack a current risk assessment and leave the outcome open.
Have an authorized operator review and confirm the alert and intended status before any change and reload if the record changed.
