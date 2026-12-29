---
name: audit-review
description: Check the integrity of the site audit chain and trace an administrative action across filtered audit pages.
---

## 中文

先核对整条审计链的校验结果，校验失败或结果缺失时停止作出完整性结论。
按操作人、动作和时间缩小范围，开始时间计入查询，结束时间不计入。
保持筛选条件一致并逐页核对操作顺序，区分共享管理员身份与具名操作员。
查询无结果时先复核时间边界和分页范围，不凭空页断定未发生操作。

## English

Check verification of the full audit chain and withhold integrity conclusions if verification fails or is unavailable.
Filter by actor, action and time using an inclusive start and an exclusive end.
Keep filters unchanged while paging through actions and distinguish a shared administrator identity from a named operator.
Check the time boundaries and page range before drawing conclusions from an empty result.
