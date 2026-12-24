# Workflow investigation workspace

Open **Task timeline** to compare retained tasks by stage, permission risk, scenario version and evidence gap. A receipt with a retained chain links back to the SSH issuance and, where verified, to the HTTP issuance. Opening a receipt task begins at the receipt. Reverse links move keyboard focus to the retained issuance, and returning to the task list preserves the active filters and restores focus. Issuance without redemption, missing evidence and weak same-source associations have separate labels. Open event provenance to inspect identifiers and rule versions.

The workspace supports English and Simplified Chinese, selects a default from the browser locale and lets the investigator change it. Provenance timestamps use UTC, including for browsers configured in other time zones. Scenario labels may contain Unicode letters and marks. Machine identifiers, filter values, evidence versions and JSON output are stable across locales. The surrounding management console continues to use its existing language.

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
