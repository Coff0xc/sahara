# Investigation cases

Open a case from a retained event in the task timeline. Expand **Event provenance** on the event and choose **Open investigation case**. The case carries the selected event back through recorded handoff redemptions. The panel is available in English and Simplified Chinese, and uses the timeline's language selector. An analyst can review an additional event, withdraw an earlier association, and download the signed, redacted case. The timeline remains the entry point for authorized source evidence. The browser clears case contents on navigation, logout, or page hide and checks that an asynchronous response still belongs to the visible case before displaying or downloading it.

## Deployment and access

Case operations require the existing management bearer credential on the control service. One control database defines the site boundary. Where different enterprises or teams require separate authentication or retention policies, use separate control instances and databases. Event and session IDs are pseudonymous and linkable within one site, so treat case bundles as site-restricted data. Distribute bundles and verification keys using the site's approved channels. Existing source evidence and SIEM APIs keep their versioned wire contracts.

Create a dedicated signing key with the deployed binary.

```sh
sahara case-key --private /secure/sahara-case.seed --public /secure/sahara-case.pub
```

Set `TRAP_CASE_SIGNING_KEY_FILE=/secure/sahara-case.seed` for the control process and restart it. The private file contains an Ed25519 seed and is created with owner-only permissions on Unix. On container deployments, mount the private file read-only into the control container, make it readable by the control service UID, and keep it outside sensor mounts. Provide the file from a secret manager or protected site storage. Publish only the verification key to authorized recipients through a trusted channel. Save old public keys when rotating so historical bundles remain verifiable. The export endpoint returns `case_signing_unavailable` when the site has no configured key. A configured unreadable or malformed seed fails startup with a configuration error. Existing audit and report verification continue using their own keys.

For a bundle downloaded through the timeline or the API, verify the signature, references, digest, and rule recomputation offline.

```sh
sahara case-verify --public /secure/sahara-case.pub sahara-case-bundle.json
```

`sahara-case-v1` signs the project's canonical JSON encoding of `snapshot` with the domain prefix `sahara:case-bundle:v1\x00`. `snapshot_sha256` is the hexadecimal digest of the canonical snapshot. `key_id` is the SHA-256 digest of the trusted raw Ed25519 public key, and `signature` is hexadecimal Ed25519. Verification requires the caller's trusted key. Review history, redacted event IDs, paired handoffs, gaps and shadow findings all travel in the signed portion. The signature records what the control service could verify at export time. Event retention or later reviews may produce a different valid snapshot of the same case revision. Keep the export digest when citing a signed snapshot.

Cases reserve their anchor and derive a bounded view of up to 256 retained facts from 16 connected sessions. Each case supports up to 64 review revisions after opening. A control database can hold up to 10,000 cases. Reviewed associations include a separate redacted fact, with the original review remaining in the history after withdrawal. Shared egress or similar client behavior never verifies a handoff. Opening a case reserves the anchor's identity in the database. If it expires, the next snapshot names the missing anchor and the case can still be read and exported. Other gap codes distinguish missing sessions, sequence gaps, inconsistent or missing handoffs, unavailable sealed excerpts, unavailable permission decisions, review reference loss and output limits. Source evidence remains subject to the existing retention and decryption policy. Case bundles contain normalized facts and do not carry source addresses, sealed excerpts, response bodies, credentials, or redeemable references. A site archivist must maintain export retention outside this API.

## Management API

Case routes use the existing JSON error envelope. UUIDs must use the lowercase hyphenated form. Case data responses use `Cache-Control: no-store`.

| Request | Result |
| --- | --- |
| `POST /api/v1/cases` with `{"event_id":"…"}` | Opens a case for a retained event. Repeating the request for the same event returns its existing case. |
| `GET /api/v1/cases?event_id=…` | Locates the case anchored on a SIEM event ID. Without a filter the response contains the newest 100 cases. |
| `GET /api/v1/cases/{case_id}` | Returns the current audited redacted snapshot. |
| `POST /api/v1/cases/{case_id}/reviews` | Records a reviewed association, withdrawal, or local decoy revocation. |
| `POST /api/v1/cases/{case_id}/export` | Returns a signed attachment and records its digest in the audit chain. |
| `POST /api/v1/case-shadow` | Scores up to 32 independently labeled site cases using the current shadow rule. |
| `POST /api/v1/case-advisories` | Compares structured inventory to a provided, frozen advisory list. |
| `POST /api/v1/cases/{case_id}/advisories` | Applies inventory comparison to a retained case fact and saves the observation. |
| `GET /api/v1/cases/{case_id}/advisories?classification=unclassified` | Lists unmapped inventory groups. Omit the filter for all groups, or use `insufficient_evidence` or `known_advisory_candidate`. |

Each review uses a caller-generated `operation_id` and the current `expected_revision`. On an ambiguous timeout, repeat the same request with the original IDs and fields to retrieve the committed receipt. Different content under the same ID and stale revisions return 409. Review reasons are limited to stable codes.

| Action | Additional fields | Reasons |
| --- | --- | --- |
| `associate` | `event_id` | `material_overlap`, `corroborated_sequence`, `possible_common_context` |
| `withdraw` | `withdraws` with the original operation ID | `shared_infrastructure`, `independent_activity`, `insufficient_evidence` |
| `revoke_decoy` | `event_id`, `decoy_id`, `expected_decoy_version` | `decoy_exposure`, `end_of_exercise` |

Revocation requires a retained case fact matching a hit or publication of the current decoy generation. It atomically disables the decoy using the existing management transition, hides its publication, and records its confirmed version. The action is local to the control service's decoy registry. The audit records the management action and its evidence references. Individual analyst identity requires a site access layer with individual authentication and logs.

## Detection and advisory review

The `verified-handoff-write-denied` rule at `case-shadow-v1` requires a retained verified redemption followed by a center-validated write denial with an unchanged state in the same session. Evidence is attached to event IDs. Retained read-only operations and input mismatches are counterexamples. An incomplete case without positive evidence is marked insufficient when the missing piece could affect the decision. A shadow run accepts `{"samples":[{"case_id":"…","expected":"positive"},{"case_id":"…","expected":"benign"}]}` and reports four confusion counts plus a separate evidence-insufficient count. Labels are supplied by the caller. Shadow results do not trigger alerts or change risk, policy, or decoys. Compare frozen cases across rule versions and separate normal-task false positives from evidence insufficiency. The fixture results in CI exercise the logic, and production operating rates require a representative site cohort.

Advisory comparison accepts a catalog version, normalized product and version identifiers, and a finite behavior category. The analyst supplies a curated list with exact affected versions and a public CVE or GHSA identifier. Valid behavior categories are `read_only`, `permission_denied`, `unexpected_state_change`, and `availability_loss`. A match requires the exact product, listed version, and behavior. A comparison can also show a version or behavior counterexample, an unclassified observation, or missing evidence. A candidate records an inventory comparison and requires independent vendor verification before making a case attribution. The API never fetches advisory URLs or accepts raw payloads. An example uses a deliberately synthetic advisory ID.

```json
{
  "catalog_version": "exercise-1",
  "fact": {"product": "synthetic/catalog", "version": "1.0", "behavior": "permission_denied"},
  "advisories": [
    {
      "advisory_id": "CVE-2099-4242",
      "product": "synthetic/catalog",
      "affected_versions": ["1.0"],
      "behavior": "permission_denied"
    }
  ]
}
```

To save a comparison, send the above object as `inventory` and a retained case fact ID as `event_id` to the case advisory route. The grouping key includes the normalized facts, matcher version, catalog version and catalog digest. Repeated event IDs preserve the original first and last timestamps and are returned as duplicates. Distinct events extend the group. An updated catalog or corrected inventory makes a new result while retaining the earlier group. The case API bounds advisory groups and evidence references to 128 of each per case and group respectively. Retain the curated list out of band alongside its digest when documenting a comparison. Signed case exports cover normalized investigation evidence and the built-in case shadow finding. Case advisory entries remain in the management API and audit trail.

## Reevaluate or retract an advisory finding

Use `GET /api/v1/cases/{case_id}/advisories/{sample_id}/history` to retrieve the original grouped result, its latest conclusion, and the complete review history. `current` gives a finding ID and classification. The original list endpoint still returns the original group so existing consumers keep their historical classification. Use the history endpoint when deciding whether a candidate is current or retracted.

Submit reviews to `POST /api/v1/cases/{case_id}/advisories/{sample_id}/reviews`. The initial review revision is zero. Both actions require a fresh UUID `operation_id` and the current `expected_revision`. Retry an unconfirmed request with the same UUID and body to recover its receipt. A stale revision, a changed request under the same UUID, or an already evaluated identical advisory feed revision returns 409. Each group permits 32 review revisions. Reviews and their digests are recorded in the site's audit chain.

A reevaluation takes the original typed inventory and a new operator-curated catalog. Provide a catalog source (`vendor`, `cve`, `ghsa`, or `kev`), a stable local `source_ref`, the catalog version, and its declared publication time in RFC 3339 UTC or with an explicit offset. The service verifies the input format and computes a digest over the normalized advisory list. Each receipt records the catalog source, version, publication date, digest, matching result, and evidence availability. The service consumes only an approved local catalog submitted by an operator. Source assertions and source authenticity require independent verification.

```json
{
  "operation_id": "11111111-1111-4111-8111-111111111111",
  "expected_revision": 0,
  "action": "reevaluate",
  "catalog": {
    "source": "vendor",
    "source_ref": "example-vendor:approved-feed",
    "catalog_version": "example-2",
    "published_at": "2025-02-03T10:00:00Z",
    "advisories": [
      {
        "advisory_id": "CVE-2099-4242",
        "product": "synthetic/catalog",
        "affected_versions": ["1.0"],
        "behavior": "permission_denied"
      }
    ]
  }
}
```

To withdraw a candidate, set `action` to `retract`, `target_id` to the review's `operation_id` or to the original `sample_id`, and use `advisory_withdrawn`, `analyst_correction`, or `insufficient_evidence` as `reason`. A retraction of the current candidate marks it retracted and preserves the original and later receipts. It never restores an earlier candidate. An explicit later reevaluation can produce a new finding. This review path does not activate production rules or alerts.

Receipt evidence and `current_evidence` let analysts distinguish what was retained at review time from what can still be inspected. `derived_only` indicates the original event is no longer retained, although the inventory fact and event identifier were preserved. `retained_sealed` indicates that the encrypted excerpt exists, subject to a separate permission and key check. A missing source event previously imported under schema 20 may lack its observation time. In that case the API leaves it unknown and never substitutes time of first grouping. Publication comparison uses available center observation timestamps at millisecond precision, and distinguishes evidence before publication, evidence at or after publication, and unknown. A timestamp before publication remains a contextual fact and does not establish a new vulnerability.

## Backup and rollback

Case tables were added transactionally in schema 20. Schema 21 adds advisory review receipts and bounded observation provenance. Upgrades preserve source evidence and the existing audit chain. Test an upgrade on a copy, then save a matching binary and a verified pre-upgrade backup. Follow the existing backup and recovery procedure. A binary supporting an earlier SQLite schema must open a compatible restored copy. A reverse migration by changing `user_version` alone is unsafe. To pause signed exports while leaving investigation operational, remove the signing file setting and restart the control process. Signed bundles already distributed remain verifiable with the retained public keys.

Focused checks run the real authenticated control and ingestion handlers and then the offline verifier using isolated synthetic data.

```sh
go test -v ./internal/casework ./internal/control -run 'Test(RedactedCase|ExactAdvisory|WorkflowTimelineTraces)'
node scripts/test-workflow-ui.cjs
```

See the [management API guide](management-api.md), [task workbench](workflow-workbench.md), and [SIEM integration](siem-export.md).

## Reconstruct a signed business checkpoint

Exports containing an inventory-backed business observation use `sahara-case-v2`
and the signing domain `sahara:case-bundle:v2\x00`. The verifier still accepts
existing `sahara-case-v1` exports. The v2 proof binds the deployment generation,
inventory digest, asset, visible approval, previous business revision event and
time boundaries. Role aliases, business record content and request bodies stay
outside the proof.

For a rolling-world export with a source revision after the bundled history,
the control service can produce `sahara-case-v3`. It independently computes
the earliest retained revision in each eligible scope from the immutable
published workflow at the recorded snapshot time. The signature binds the
matching primary event and the workflow and bundle digests. The scope includes
the site, asset, inventory and deployment generation. The selected event's
checkpoint appears in the signed-case history report.

Use the trusted site public key to reconstruct the view associated with the
case anchor. Select a different retained event with `--case-event EVENT_ID`.

```sh
sahara defense-lab history --signed-case CASE.json --case-public SITE.pub
sahara defense-lab compare --input CASE-EXPERIMENT.json \
  --signed-case CASE.json --case-public SITE.pub --require access-control
```

Use the reported tenant, world, checkpoint and visible object revision in the
experiment registration. The report retains the signed case digest and chosen
event. Only observations scoped to that inventory and deployment are eligible.
A missing previous revision stays unknown beyond the signed baseline. The
baseline establishes the state at that revision and leaves earlier coverage
outside the replay. A later receipt cannot populate the earlier as-known view.
Retain the v3-capable verifier and the site public key alongside exported
bundles when rolling the running service back. Each declared outcome needs its own
matching case event ID, object, action and elapsed time from the checkpoint.
The receipt mapping covers HTTP, SSH and MCP reads, a validated preview-only
submission denial and a completed SSH selection recorded with use evidence.
Use the completed SSH selection as the isolation review point. Bind each SSH
principal to its retained `session_id`. The same session cannot be split across
principal aliases, and its operations must follow signed session sequence.
The operator preregisters ordinary and protected task labels separately from
the recorded outcomes. The raw-history input path remains available for separately
authorized sources and independently registered observations.

## Retained event coverage and signed manifests

`GET /api/v1/cases/{id}/coverage` uses the case read permissions. For an offline
copy, run `sahara case-verify --public site.pub --coverage part1.json`.
The denominator is the set of retained events in this snapshot. Their presence
shows observation, acceptance and query visibility at export. The view cannot
count unreceived events. Source counts use the recorded sealed excerpt gaps.
A human association or a common session never proves a handoff. Review IDs and
reasons can be checked against the center audit log for operator attribution.

Keep the original files and supply them in the same order at verification.
Use private local directories outside managed state. Keep the signing seed
with the authorized signer. The reviewer needs only an independently trusted
public key, the manifest, each signed segment and the declared attachments.

```sh
sahara case-verify --public site.pub --manifest index.json --sign-site SITE part1.json part2.json
sahara case-verify --public site.pub --manifest index.json part1.json part2.json
```

Use `--sign-site SITE` for an active managed site enrolled with
`sahara case-key --site SITE --public site.pub`. The signer reads the
registered control key in place. Enrollment requires a stopped site.
Keep the public key, segments, source list, attachments and new manifest
outside the managed directory. For a standalone signer, replace
`--sign-site SITE` with `--sign-seed site.seed`. The signing options are
mutually exclusive. Omit both for independent verification.

Each of 1–128 segments is an existing, independently signed v1, v2 or v3 case
export under the same key. A manifest can span different cases or snapshots.
Signing checks each segment first and requires a new file. Verification
checks the index signature, every segment signature and all recomputed counts.
The JSON output preserves each segment's gaps. Inspect conflicts even after
successful verification. Conflicting event IDs cannot anchor new references.
Files are each limited to 2 MiB, including the manifest. The index never opens
paths from the supplied documents. Keep stdout private.

To include redacted sources, add `--sources refs.json` when signing and one
`--attachment report.json` per reference in array order on **both** commands,
before the positional segments. Replace the example fields with actual IDs,
UTC milliseconds and lowercase SHA-256 of the exact attachment bytes.

```json
[{
  "kind": "ai_summary",
  "source_id": "10000000-0000-4000-8000-000000000001",
  "case_id": "10000000-0000-4000-8000-000000000002",
  "event_id": "10000000-0000-4000-8000-000000000003",
  "observed_unix_ms": 1720000000000,
  "collected_unix_ms": 1720000001000,
  "time_basis": "source_utc",
  "scope": "synthetic",
  "sha256": "0000000000000000000000000000000000000000000000000000000000000000"
}]
```

Up to 256 references may specify `ai_summary`, `external_observation`,
`trial_report`, `sample_digest` or `sample_analysis`. Use `source_utc` or
`center_utc`, and `synthetic` or `authorized_redacted`. Attach a nonempty
JSON object. Any top-level case, event or source ID must match. A sample digest
requires `event_id` and `sample_sha256`. For a static analysis report, use its
analyst ID as source and analysis time as observation time. The signer attests
to the mapping and supplied timestamps. Verify external authorship separately.
`late_source_indexes` lists zero-based references observed by case opening but
collected afterward. They cannot establish what was known when the case opened.

## Reviewing a summary and merging evidence

The case toolbar regenerates the bilingual summary from the currently authorized snapshot. In `GET /api/v1/cases/{id}?findings=1` each summary item includes the case revision and either retained event references or a gap. The console expands each reference to its scoped version, business revision and inventory digest when present. Previously exported bundles keep their original evidence. Review those bundles after withdrawing a reference.

Filter the relationship diagram by event, session or asset. Select a node with the mouse or Enter to inspect the relationship, check counterexamples and open the session timeline. To merge, enter another case ID in **Review merge or split**, select a reason, preview the changes and confirm. A merge only adds direct facts as manual references. It leaves the source case in place and excludes that case's manually linked facts. A split withdraws the remaining references created by merges from that case. It preserves independent evidence and the review log.

API clients use `POST /api/v1/cases/{id}/reviews?group=1`. Send `source_case`, `action` (`merge` or `split`) and a standard association or withdrawal `reason`. Confirm by sending the same fields with `confirm=true` and the returned `preview_sha256`. The server rechecks both snapshots inside a single transaction. Refresh the preview after a conflict. The existing revision limit applies to each individual link. A skipped or blocked preview changes no associations.
