---
name: node-status
description: Check a registered node when a service looks offline or its reported policy differs from the desired policy.
---

## 中文

从站点拓扑核对节点登记状态和代次，只采信当前代次的心跳。
分别查看 HTTP 和 SSH 的最近上报时间与监听状态，单有心跳无法确认监听就绪。
心跳满 90 秒或策略回执满 30 秒后，对应状态按过期处理，等待新上报再判断。

## English

Check registration and generation in the site topology and use only heartbeats from the current generation.
Review the latest HTTP and SSH reports separately and look for explicit listener readiness in each.
Treat heartbeats aged 90 seconds and policy receipts aged 30 seconds as stale and wait for fresh reports before drawing conclusions.
