# Independent review for an offline defense regression

Use the review pipeline with a v2 case exported by your site's control service.
The Architect fixes the selected version and inventory. The Observer carries
the observed scope and coverage gaps. The Investigator preserves validated
submit denials. Intelligence deduplicates business source events. The Defender
proposes an offline regression record. Each step binds the digest of the
previous step. The offline Auditor reconstructs those steps from the signed
case and is enrolled with a separate trusted key.

```sh
sahara defense-review plan --case case.json --case-public site.pub > proposal.json
sahara defense-review audit --case case.json --case-public site.pub \
  --proposal proposal.json --audit-private auditor.seed > verdict.json
sahara defense-review verify --case case.json --case-public site.pub \
  --proposal proposal.json --audit verdict.json --audit-public auditor.pub
```

The proposed regression remains pending until this check succeeds. The floor
requires reconstructible history, an allowed read, a retained submit denial
and more than one distinct business source event. Forwarding the same source
on other sessions or protocols supplies no extra source. A case coverage gap
or explicit `--veto` records a signed rejection and produces a failing
verification exit status. Keep the original case, the two trusted public keys,
the proposal and the signed decision together.

This entry point is an offline, deterministic collaboration round. It limits
clearance to an offline regression candidate. Scheduling persistent workers,
model-assisted role execution, ongoing learning and enterprise rollout still
require their own acceptance.

## 中文

五个角色从签名案卷生成离线回归提案，各步以摘要串起。Auditor 用独立钥匙重算并签署
结论。原貌缺失、对照不齐或同源重复报告会阻止回归放行。人工可附加否决。真实协议
联调中的同源样本已验证否决、同一签名人拒绝以及篡改拒签。
