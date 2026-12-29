---
name: site-health
description: Diagnose site readiness and event intake when the control center responds but data is missing or delayed.
---

## 中文

先核对主库、已配置的恢复副本和磁盘余量，中心能响应请求并不保证存储就绪。
分别查看普通事件、SSH 连接记录和内部 Agent 动作的剩余额度，定位受限通道。
诊断读数缺失时标为未知，恢复后用新事件接纳记录和待发积压变化交叉核实。

## English

Check the primary store, any configured recovery replica and free disk space even if the center responds.
Compare remaining capacity for ordinary events, SSH connection records and internal agent actions to isolate the affected channel.
Mark missing readings as unknown and verify recovery against newly accepted events and changes in the pending queue.
