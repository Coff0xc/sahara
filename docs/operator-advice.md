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

The first command returns the input order, which the operator supplies as the deterministic fallback. The second makes at most one request to an explicitly configured loopback-only OpenAI-compatible endpoint. The endpoint receives only the purpose, fixed kinds and states, and local array indexes. Identifiers remain in the local result. No text from visitors, file paths, credentials or tools are included. Use a local inference server under operator control, with its own quotas across invocations. The CLI requests at most 256 completion tokens and limits response data to 16 KiB. When present, reported provider token counts are included as reported. A missing usage object remains unknown. The result includes the policy revision, model alias, elapsed milliseconds and fallback reason.

默认使用输入顺序。模型只能重排已经登记的候选项。停用、超时、服务错误、结果格式错误或报告的额度超限时，返回同一确定性顺序。排序供人复核，不改变权限、案件事实或发布版本。部署方应固定本地模型及推理配置，保存输入摘要、审批意见和输出，并在推理服务设置跨进程总配额。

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

Unpublishing an externally reviewed recommendation remains an operator action. Disabling the advisory path requires no data migration. Omit `--endpoint` and `--model` for deterministic operation.
