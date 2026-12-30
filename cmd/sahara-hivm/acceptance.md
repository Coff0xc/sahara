# Offline scoped lease verification

The following commands read archived JSON evidence. They neither contact the
host nor operate the pool. Run them with the trusted site case public key and
an archived copy of the approved configuration.

```
sahara-hivm pool preflight-case -case case.json -public site.pub \
  -site northwind -seconds 30 -config archived-pool.json
```

Review the case handoff, configuration fingerprint, effective lifespan and
resource limits. Retain the preflight manifest digest and handoff digest in
the approval record. The preflight checks the scoped replay's fixed frames;
actual artifact sizes and KVM availability require the independent host review.

After the authorized host experiment and verified cleanup, retain a protected
copy of its drained pool ledger and independently record its SHA-256 digest.
Use the same case, site, event and seconds as the approved preflight.

```
sahara-hivm pool verify-case -case case.json -public site.pub \
  -site northwind -seconds 30 -config archived-pool.json \
  -ledger archived-ledger.json -lease "$LEASE_ID" \
  -approve-sha256 "$APPROVED_HANDOFF_DIGEST" \
  -manifest-sha256 "$APPROVED_PREFLIGHT_DIGEST" \
  -ledger-sha256 "$INDEPENDENTLY_RETAINED_LEDGER_DIGEST"
```

Verification requires the pool to be recorded as disabled and non-quarantined,
with every lease closed by a verified destruction receipt. The verifier checks
chronology, the exact scoped request, expiry, recorded aggregate reservations,
the target image and configuration, and the deterministic scoped result digest.
Reservations sharing the same recorded timestamp are conservatively treated as
overlapping. A mismatched or incomplete record returns a failing exit status.

The resulting JSON reports `software_receipt_verified` and
`all_commitments_closed`. It always leaves `target_host_verified` false and
`target_host_evidence_required` true. A digest matching the expected receipt
and the archived ledger does not establish the physical origin of that data.
Boot, guest flush, isolation, measured resource usage and recovery evidence
remain independent target-host acceptance requirements. Keep the configuration,
ledger and their independently retained approval digests under administrative
control.
