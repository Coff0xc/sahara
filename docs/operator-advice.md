# Operator advice / 运营建议

`sahara advise` sorts reviewed choices for one synthetic or redacted record set. It runs as a local operator command. The sensor, authorization, publishing and collection services continue to run independently.

`sahara advise` 对操作员预先批准的候选项排序，一次读取一组已经脱敏的证据引用或合成测试数据。采集、判权、发布与保全路径独立运行。

## Run / 运行

```sh
sahara advise --input approved.json
sahara advise --input approved.json \
  --endpoint http://127.0.0.1:8080/v1/chat/completions \
  --model operator-model --timeout 5s
```

The first command returns the input order, which the operator supplies as the deterministic fallback. The second makes at most one request to an explicitly configured loopback-only OpenAI-compatible endpoint. The endpoint receives only the purpose, fixed kinds and states, and local array indexes. Identifiers remain in the local result. Use a local inference server under operator control, with its own quotas across invocations. The CLI requests at most 256 completion tokens and limits response data to 16 KiB. The `usage_state` records whether usage was requested, observed and complete. The `usage` object is present when both component counts are reported; `partial_usage` preserves only the individually reported counts, including explicit zero. Contradictory or negative counts, ambiguous response fields, unfinished structured responses and tool calls cause a deterministic fallback. A total is never inferred from incomplete provider data. The result includes the policy revision, model alias, elapsed milliseconds and fallback reason.

默认使用输入顺序。模型只能重排已经登记的候选项。停用、超时、服务错误、结果格式错误或报告的额度超限时，返回同一确定性顺序。排序供人复核，不改变权限、案件事实或发布版本。部署方应固定本地模型及推理配置，保存输入摘要、审批意见和输出，并在推理服务设置跨进程总配额。

`usage_state` 记录用量未请求、未观测、缺失、部分报告、完整分项报告或无效报告。`usage` 仅包含同时报告输入及输出计数的结果，`partial_usage` 保留实际可观测分项和明确的零值。计数矛盾、负值、存在歧义的字段、未结束响应或工具调用将触发确定性降级。不会根据缺失字段推算用量或价格。

控制中心中的正常审核、自动审核以及资料和聚合模式筛选使用同一持久预约及回执机制。控制中心在出站前提交审核额度，返回结果时按对应排序或筛选的类型契约校验，并核对结束回执。取消保留已经预约的额度，回执写入失败则使用确定性审核或保留原筛选版本。管理员和审计员在模型审计页面查看独立的叙述及审核预算、每规则额度、实际报告用量和调用身份。CLI 仍需部署者配置本机模型并管理其配额。详见 [Managed AI trials](managed-ai-trials.md)。

自动审核的模型排序与对应提供方成功回执，通过同事务的签名 `review_run_committed` 绑定到具体规则槽、规则版本、事件序号和排序记录摘要。人工配对复核在当前审计快照中核对原始排序和成功回执。费用采用提供方明示且已签名记录的单币种报价，人工录入的反馈费用仍可查看。历史未绑定回执的排序及回执不一致的排序不能纳入费用比较；缺报价、混币、无节时、未知结论或更正数上升时，单位节省时间费用保持未知。阅读时间和判断为本轮人工记录，独立评估仍需已登记的实际参与者。

## Input contract / 数据契约

Store the local approved references in a JSON file. This example shows a verified permission decision with a missing handoff.

```json
{
  "version": 1,
  "purpose": "investigation",
  "facts": [
    {"id": "event-17", "kind": "permission", "state": "observed"},
    {"id": "gap-4", "kind": "handoff", "state": "missing"}
  ],
  "candidates": [
    {"id": "review-denial", "kind": "verify_denial", "facts": ["event-17"]},
    {"id": "check-handoff", "kind": "check_event_gap", "facts": ["gap-4"]}
  ]
}
```

| Purpose | Allowed candidate kinds |
| --- | --- |
| `scenario` | `retain_verified`, `review_calendar`, `review_handoff`, `review_localization` |
| `consistency` | `compare_revision`, `compare_clock`, `verify_permission`, `check_event_gap` |
| `interaction` | `current_view`, `prior_view`, `read_only_preview`, `stop` |
| `investigation` | `trace_origin`, `verify_denial`, `compare_revision`, `check_event_gap`, `review_alternative` |
| `regression` | `missing_evidence`, `stale_revision`, `denied_write`, `duplicate_delivery`, `benign_activity` |

Fact kinds are `calendar`, `display`, `handoff`, `permission`, `revision`, `observation` and `review`. States are `observed`, `missing`, `contradicted` and `reviewed`. Every candidate must refer to at least one input fact. See `go test ./internal/llm -run '^TestAdvice'` for HTTP and fallback integration tests. When evaluating an actual provider, record its immutable model revision and test corpus separately from these contract tests.

Omit `--endpoint` and `--model` to run with deterministic ordering.
