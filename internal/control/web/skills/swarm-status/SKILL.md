---
name: swarm-status
description: Verify a swarm rollout when deployment progress, sensor receipts and live HTTP service status appear inconsistent.
---

## 中文

在实时状态中对照已发布版本与节点登记代次，统计相符且不超过 30 秒的部署回执。
上一版中本次撤下且登记仍有效的节点也计入进度，缺少回执时标为待核实。
再查 HTTP 心跳、策略匹配和监听就绪状态，区分配置已应用、策略暂停和服务运行中。
输入 `/swarm-status AI 业务场景` 可只读查看控制端当前版本、各行业完成量与积压及共享预算。打开场景面板核对节点回执。

## English

In the live view, count deployment receipts no older than 30 seconds that match the published revision and node generation.
Include newly withdrawn nodes with still-valid registrations in rollout progress and flag missing receipts for review.
Check HTTP heartbeats, policy agreement and listener readiness to distinguish applied configuration, paused policy and running service.
Use `/swarm-status scene status` to read the active version, completed work, backlogs and shared budget. Check node receipts in the scene panel.
