# Importing a synthetic enterprise inventory

Use this offline workflow to review asset, role and dependency changes before publishing a new enterprise scenario revision. The input must contain site-approved pseudonymous identifiers and synthetic aliases. Keep production hostnames, addresses, account names, credentials, request bodies and free-form metadata outside the import file. The parser accepts a finite schema and fails on extra fields, duplicate JSON keys, repeated relationships and references to absent assets or roles.

The separate `world resource list` and `world resource verify` commands expose executable local synthetic business applications and their independent normal-client verification plans. The `world resource runtime` commands coordinate approved local instances with persistent desired state and actual health observations. See [local business resources](world-local-resources.zh-CN.md) and [local runtime coordination](world-resource-runtime.zh-CN.md).

## Review and approve a revision

The example inventory and enterprise calendar belong to the synthetic site `northwind`. Update the calendar dates and placement expiry for an active lab if needed. Supply the expected site independently at each step.

```sh
sahara scenario synthesize --input docs/scenarios/enterprise-artifact-search.json > scenario-1.json
sahara world preview --site northwind --spec scenario-1.json \
  --input docs/scenarios/enterprise-inventory-r1.json > preview-1.json
```

Review the normalized inventory, proposed changes and `approval.sha256` in the preview. Import the exact reviewed content using its approved digest.

```sh
sahara world import --site northwind --spec scenario-1.json \
  --input docs/scenarios/enterprise-inventory-r1.json \
  --approve-sha256 "$REVIEWED_DIGEST" > scenario-2.json
sahara scenario generate --spec scenario-2.json --output enterprise-release
sahara scenario-verify --bundle enterprise-release/bundle.json --gateway enterprise-release/gateway.json
```

Every import advances the scenario revision and creates a new file. It leaves the prior scenario available for audit and rollback. To review the second inventory, repeat preview and import with `scenario-2.json` and [the second synthetic inventory](scenarios/enterprise-inventory-r2.json). Approve its new digest separately. Use the successive specs to verify recorded changes.

```sh
sahara world diff --site northwind --before scenario-2.json --after scenario-3.json
```

The example diff finds a renamed asset, a renamed role, a revoked role and assignment, a removed read-only permission, and a removed backup dependency. An asset rename retains its stable ID. Removing a role or asset also requires removing its references. The comparison verifies the same site and scenario, consecutive revisions and the exact parent inventory digest.

## Input and scope

- Set `version` to 1 and start inventory `revision` at 1. The inventory revision advances independently of the scenario and is frozen into the published definition. Case and surrounding whitespace in input identifiers are normalized before review. Stable IDs use `asset-` or `role-` prefixes. The normalized snapshot sorts identifiers, assignments and directed dependencies. Reordering otherwise equal inputs produces the same approval digest.
- Asset kinds are `service`, `data`, `device` and `project`. Roles label `read_metadata`, `preview_object` or `review_receipt`. Dependency kinds are `calls`, `reads` and `backs_up`. Relationships use existing IDs and never supply network addresses.
- A snapshot allows up to 64 assets, 32 roles, 128 assignments and 128 dependencies. The compiled scenario and inventory together remain subject to the existing scenario size bound.
- Approval is an explicit local operator action tied to the preview digest and scenario revision. Publish to the control service through the existing authenticated release API. Retain the review, original verified bundle and reference release together. The business view carries the inventory revision and digest once the node has loaded it. [Scenario rollout and rollback](scenario-compiler.md)

Use the original verified bundle for each deployed or rollback revision. Unbound inventories remain provenance records. The `workflow` binding opts a release into inventory-driven business state. It requires a `primary_asset`, distinct `upstream_data` and a `snapshot_asset` of kind `device`. A later inventory must supply the binding explicitly. Preview and diff show the effective state on both sides of the change.

| Reviewed relation | Runtime effect |
| --- | --- |
| Primary asset reads the declared upstream data | The scheduled task can produce an approval. If the dependency is absent, the task enters a held state. |
| A role assigned to the primary grants `read_metadata` or `preview_object` | The current release exposes the corresponding metadata or preview. The scheduled approval depends on both grants. |
| The snapshot device backs up the same upstream and has an assigned metadata grant | SSH serves its bounded snapshot. A missing path or grant makes SSH unavailable and blocks HTTP handoff to it. |
| A role assigned to the primary grants `review_receipt` | An available SSH snapshot can issue the MCP handoff. Restoring the snapshot alone preserves a prior revocation. |

Approval and review times derive from the scheduled upstream result for bound inventories. Event IDs and served views retain the approved digest and asset. The preview-only workflow remains the maximum capability. Role assignments configure a synthetic service within the assigned release. Enterprise identity, live synchronization and access to external resources require their own authorized integrations.

## Continue an approved calendar

Set `"rolling": true` in the enterprise input before running `scenario synthesize`. Keep the initial `schedule_days` and `max_events` as the limits on the history stored in the bundle. Set `placement_until` to the last authorized instant. The existing expiration limit allows up to one year beyond the initial calendar. Releases that omit `rolling` keep the original fixed calendar.

Later business days derive their revisions on demand from the approved inventory, seed and local work calendar. Planned synthetic upstream delays can hold an edition before approval. Missing permissions or dependencies remain in force. Each day has at most four additional object revisions. The original prefix and the applied deployment generation remain stable. Live HTTP and MCP views agree, and SSH converges at its next snapshot. The normal policy and session windows still apply independently of the business calendar.

The loopback acceptance exercises a deployed release at day 20 with just one day in its bundled calendar. The regression tests cover the DST change, a skipped weekend, replay after reload, a reviewed permission change, and the exclusive placement expiry. [Protocol check](../eval/protocol-chain/ci.py)

## 中文操作说明

仅导入站点已批准的假名资产 ID、角色及关系。先执行 `world preview` 检查规范化结果和差异，人工确认摘要后通过 `world import` 生成新的场景文件，再沿用现有生成、校验、发布和回退流程。资产改名保持 ID，删除角色时应一并移除关联。后续导入需要连续的清单修订号并绑定上一版摘要。发布后的业务视图提供清单修订和摘要，以便调查员核对节点服务过的版本。

场景输入可启用 `"rolling": true`，根据批准的工作日、合成上游条件和资产权限，按需生成初始日历之后的业务修订。HTTP 和 MCP 共享实时修订，SSH 在下一次快照时收敛。场景在 `placement_until` 到期后停止提供可用业务状态。访问仍受节点策略和会话时限约束。

## Repeatable CLI acceptance

Run the bundled synthetic cases against an already built binary. The check uses its own temporary scenario and package directory, then writes `world-inventory-result.json` with the binary digest, verified bundle digest, approved inventory digests and exact changes.

```sh
python3 eval/issue-33/world-inventory.py --binary dist/sahara --output /tmp/world-acceptance
```

The workflow regression publishes three approved releases and exercises the
running HTTP, SSH and MCP listeners. It checks a normal receipt, withdrawal of
the SSH snapshot path, and restoration of that path with the MCP grant still
revoked. The retained timeline includes the applied inventory digest and
controlled refusal reason. [Wire acceptance](../eval/protocol-chain/ci.py)

已批准的清单可以绑定业务资产、上游数据和快照设备。依赖与授权决定审批演化、SSH
快照和 MCP 回执。管理工作台保留生效的清单摘要和拒绝原因。恢复快照后，已撤销的
评审回执仍需单独授权。
