---
name: delivery-review
description: Investigate notification dead letters and review duplicate delivery risk before requesting a replay.
---

## 中文

在死信复核中单独查看通知投递，避免与网关隔离记录和采集待发数量相加。
按状态核对原投递记录的连接器版本、尝试次数、错误类别和最近更新时间。
先核对接收方回执，若结果不明或可能重复投递则暂停重放。
管理员人工核对并确认重放申请后，须由另一位审批员复核批准，审批通过后仍需核实送达结果。

## English

Review notification dead letters separately from gateway quarantine records and pending sensor uploads.
Filter by status and check the original delivery’s connector version, attempt count, error category and last update.
Verify the receiver’s acknowledgement and pause replay if the outcome is unclear or duplicate delivery is possible.
Require an administrator to review and confirm the replay request and a separate approver to authorize it, then verify receipt.
