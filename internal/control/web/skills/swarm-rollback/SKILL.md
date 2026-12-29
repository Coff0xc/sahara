---
name: swarm-rollback
description: Restore the previous published HTTP plan as a new revision after reviewing the differences from the current deployment.
---

## 中文

将上一版载入草稿，逐台对比当前方案的服务、语言和登记代次。
若没有上一版、节点代次不符或当前版本已变，停止发布并重新核对。
由管理员人工核对受影响节点和撤下项并确认部署，载入草稿本身不会回滚线上配置。
发布后按新版本核对回执，离线探针要等重连后再确认。

## English

Load the previous revision into the draft and compare services, languages and registration generations with the current plan.
Stop and reassess if there is no previous plan, a node generation differs or the current revision changed.
Have an administrator review affected nodes and withdrawals and confirm deployment because loading the draft leaves the live plan unchanged.
Verify receipts against the new revision and wait for disconnected sensors to reconnect before confirming them.
