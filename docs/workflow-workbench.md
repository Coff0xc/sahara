# Workflow investigation workspace

Open **Task timeline** to compare retained tasks by stage, permission risk, scenario version and evidence gap. A receipt with a retained chain links back to the SSH issuance and, where verified, to the HTTP issuance. Opening a receipt task begins at the receipt. Reverse links move keyboard focus to the retained issuance, and returning to the task list preserves the active filters and restores focus. Issuance without redemption, missing evidence and weak same-source associations have separate labels. Open event provenance to inspect identifiers and rule versions.

The workspace supports English and Simplified Chinese, selects a default from the browser locale and lets the investigator change it. Provenance timestamps use UTC, including for browsers configured in other time zones. Scenario labels may contain Unicode letters and marks. Machine identifiers, filter values, evidence versions and JSON output are stable across locales. The surrounding management console continues to use its existing language.

## 调查时光机与证据反事实分析

在 **任务时间线 → 查看任务** 中选择任务。管理员、分析员和证据员沿用会话分析权限。两个入口共用一个只读工作区。

1. **调查时光机** 从最早留存的记录开始。拖动滑块，或使用上一步、下一步、播放和最新。每一步对应一个中心接收或交接撤销时间，时间相同的事件一起显示。倍速控制每步停留时间。所有时间采用 UTC。
2. 在 **此刻变化** 查看相对上一步的交接、回执追溯和权限风险变化。对比所选时点与最新留存结果。业务修订和快照时间取自事件记录。回看使用当前规则和仍然留存的材料，无法还原历史人工意见或已清理的事件。留存缺口反映今天可用的材料。
3. **证据反事实分析** 直接打开最后一步。勾选事件，或按会话、探针及行为标记批量排除。系统用剩余证据重建任务，保留所选时点的原会话范围。点击 **撤销排除** 或移动时间滑块即可清空选择。切换界面语言会保留时点与排除项。
4. 在没有手动排除时选择一项受支持的结论，点击 **逐条排除，查找关键证据**。第一行列出单独拿掉就会失去支持的事件，第二行列出按固定顺序精简后仍足以支持该结论的一组事件。编号对应上方记录。可能存在其他或更短的组合。

例如，一条 HTTP → SSH → MCP 任务在排除唯一的 SSH 交接记录后，仍可能观察到 MCP 回执，但回执已无法追溯到原入口。“证据不足”表示无法确认，不能据此断言交接从未发生。

每次最多手动排除 2,048 条事件。逐条自动复算限所选时点内最多 80 条事件，较长任务可以先回看早期时点。工作区不会改写案卷、事件或签名报告。证据发生变化时须重新读取，避免混用两个快照。

## Investigation replay and evidence counterfactuals

From **Task timeline → View task**, choose **Investigation replay** for the earliest retained step or **Evidence counterfactuals** for the latest. Step through receipt and revocation times in UTC. Equal timestamps share a step. Current rules reconstruct each step from retained records. Deleted records and historical human decisions cannot be recovered.

Exclude events, a session, a sensor or behavioral markers to recompute the same cohort without changing the case. Reset exclusions to scan a supported claim. Individually necessary events and one sufficient set are reported separately. The set may not be the shortest. A receipt may remain observable after its path to the entry becomes unconfirmed. These results measure dependence on evidence, not causality or operator identity. See the [API contract](management-api.md#workflow-replay).

## Synthetic evaluation

Run `node scripts/test-workflow-ui.cjs` with Playwright 1.62.1 and Chromium. Supply the installed Chromium path through `WORKFLOW_CHROMIUM` or install Playwright's Chromium. The browser serves static assets and synthetic responses exclusively on loopback. The CI job publishes `workflow-ui-result` with the browser version, observed result, checks and elapsed milliseconds for each case.

| Scripted case | Verification | Checks |
| --- | --- | ---: |
| 1440 px desktop, English | Trace MCP receipt back to SSH and HTTP | 7 |
| 390 px narrow viewport, Simplified Chinese | Same trace, without horizontal overflow in the timeline | 7 |
| 1024 px keyboard-only, English | Select filters and follow both links using the keyboard | 7 |

A check is a navigation, filter selection or reverse-link activation. Timing begins at opening the workbench and ends when the HTTP issuance receives focus. These are browser-script measurements intended as a reproducible comparison point. Human analyst timing and a blind evaluation have yet to be collected. Browser privacy cases cover hidden pages, expired authorization, logout, direct SSH, missing evidence and byte-for-byte report download. Go integration tests assemble the actual authenticated workflow and verify the signed report from the real control API.

## Enterprise deployment coverage

| Requirement | v2.13 development coverage |
| --- | --- |
| Access and evidence handling | Center administrator bearer authorization, no-store responses, no source-IP lookup on opening the timeline, logged signed exports and removal of rendered timeline evidence on concealment or logout |
| Change control | Immutable scenario release identities, per-node rollout, revision and digest verification, compare-and-swap assignment, audit history and rollback |
| Interoperability | Real HTTP, SSH PTY/exec and two independent MCP clients on loopback. [Protocol matrix](mcp.md) |
| Evidence operations | Retention gaps, per-event provenance, localized UTC display and report verification with center audit configuration |
| Enterprise acceptance still needed | Named investigator and export roles with identity-provider integration, tenant-level evidence isolation, tested residency and retention policies, measured load and recovery objectives, and an end-to-end accessibility assessment |

The timeline requires center administrator access across its workspace. Organizations that need identity-aware or tenant-scoped access should include those controls in deployment acceptance before broad access is granted. Use the existing [management API](management-api.md) and [scenario compiler](scenario-compiler.md) documentation for access and recovery procedures.

Expand an event's provenance to [open an investigation case](investigation-cases.md), review evidence associations and download a signed, redacted snapshot. The case view follows the selected timeline language.
