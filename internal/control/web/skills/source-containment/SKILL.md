---
name: source-containment
description: Review a temporary block or release for one sensor and source pair from a specific session.
---

## 中文

核对会话、探针和匿名来源引用，先评估共享出口可能影响的其他访问者。
由有权限的操作员人工核对范围与时限并确认后，才可下发控制台的 15 分钟封禁或解除本会话指令。
中心保存指令后记录到期时间，当前没有节点执行回执。
解除后检查同一探针与来源是否仍有其他有效指令，处置范围仅限蜜罐探针。

## English

Check the session, sensor and anonymous source reference and assess the impact on others sharing the same network exit.
Require an authorized operator to review scope and duration and confirm before requesting a 15-minute block or lifting this session’s directive.
Record the expiry when the center saves a block and leave sensor enforcement unconfirmed because there is no execution receipt.
After release, check for other active directives on the same sensor and source pair and keep the action confined to honeypot sensors.
