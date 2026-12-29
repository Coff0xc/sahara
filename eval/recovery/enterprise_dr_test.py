"""Synthetic failback histories and the repository's isolated E23 rehearsal."""

import contextlib
import copy
import io
import json
import runpy
import tempfile
import time
import unittest
import uuid
from pathlib import Path

from cryptography.hazmat.primitives.asymmetric.ed25519 import Ed25519PrivateKey
from cryptography.hazmat.primitives.serialization import Encoding, PublicFormat

if __package__:
    from . import enterprise_dr as dr
else:
    import enterprise_dr as dr

g = dr.gates
T = runpy.run_path(str(dr.HOME / "eval/capacity/enterprise_tiers_test.py"))
REGISTERED = 1750000000
NOW = REGISTERED + 600


def marker(text):
    return g.digest(text.encode())


def request():
    dest = dict(
        region="backup",
        site="relay",
        source_members=["a", "b"],
        primary_writer="a",
        alternate_writer="c",
        until_utc=REGISTERED + 7200,
        max_takeover_ms=1000,
        max_return_ms=1000,
        transient_loss_limit=2,
        duration_s=10,
        other_regions={"safe": {"eps": 2, "p99_ms": 500}},
        permitted_fields={
            "health": ["healthy_nodes", "registered_nodes"],
            "counts": ["requests"],
            "versions": [],
        },
    )
    return dict(
        format="sahara-resilience-request-v1",
        registered_utc=REGISTERED,
        origin="lab",
        tier="small",
        forecast_eps={"east": 10, "west": 4},
        required_outage="region",
        destination=dest,
    )


def trial(i, pin):
    epoch = 3 * i + 1
    states = []
    for name, ms, members, writers in [
        ("home", 0, ["a", "b"], {"a": epoch}),
        ("outage", 1000, [], {}),
        ("takeover", 2000, [], {"c": epoch + 1}),
        ("rejoin", 4000, ["a", "b"], {"c": epoch + 1}),
        ("fence", 5000, ["a", "b"], {}),
        ("return", 6000, ["a", "b"], {"a": epoch + 2}),
    ]:
        states.append(dict(phase=name, at_ms=ms, online_source=members, writers=writers))
    probes = [
        dict(at_ms=4100, epoch=epoch, result="rejected"),
        dict(at_ms=6100, epoch=epoch + 1, result="rejected"),
    ]
    sites = {}
    for label, eps in request()["forecast_eps"].items():
        key = f"{i}/{label}"
        ledgers = {
            k: dict(ranges=[[1, 10 * eps]], content_sha256=marker(key))
            for k in ("sent", "durable", "confirmed", "committed")
        }
        commits = []
        cursor = 1
        for second in (0, 2, 3, 4, 6, 7, 8, 9):
            last = (second + 1) * eps
            commits.append(
                dict(
                    first=cursor,
                    last=last,
                    at_ms=1000 * second,
                    writer="c" if 2 <= second <= 4 else "a",
                    epoch=epoch + (1 if 2 <= second <= 4 else 0 if second == 0 else 2),
                    readback_sha256=marker(key + str(second)),
                )
            )
            cursor = last + 1
        sites[label] = dict(
            sent=[eps] * 10,
            ledgers=ledgers,
            commits=commits,
            transient_before=[marker("lost/" + key)],
            transient_after=[],
        )
    copies = [
        dict(
            source=s,
            destination=d,
            classes=dict(
                health=dict(registered_nodes=4, healthy_nodes=4),
                counts=dict(requests=10),
                versions={},
            ),
        )
        for s, d in [("lab", "backup"), ("backup", "lab")]
    ]
    return dict(
        format="sahara-region-loss-rehearsal-v1",
        plan_sha256=pin,
        run_id=str(uuid.uuid4()),
        started_ms=(REGISTERED + 1 + 20 * i) * 1000,
        states=states,
        stale_probes=probes,
        sites=sites,
        other_regions={
            "safe": dict(offered=[2] * 10, confirmed=[2] * 10, errors=0, latency_ms=[[13, 20]])
        },
        copies=copies,
    )


def build(directory):
    root, trust = directory / "records", directory / "pins"
    root.mkdir()
    trust.mkdir()
    (root / "capacity").mkdir()
    (root / "trials").mkdir()
    ha = dr.HOME / "docs/enterprise-lab/regional-rehearsal.ndjson"
    (root / "regional.ndjson").write_bytes(ha.read_bytes())
    budget = T["budget"]()
    pin = T["write"](root / "budget.json", budget)
    for i in range(9):
        row = T["sample"](budget, pin, i, mode=dr.TIERS["MODES"][i // 3])
        T["write"](root / "capacity" / f"round-{i}.json", row)
    T["write"](root / "request.json", request())
    return root, trust


def sign(directory, name, phase, site, pin, evidence):
    secret = Ed25519PrivateKey.generate()
    (directory / (name + ".pem")).write_bytes(
        secret.public_key().public_bytes(Encoding.PEM, PublicFormat.SubjectPublicKeyInfo)
    )
    folder = directory / site if phase == "E46" else directory
    folder.mkdir(exist_ok=True)
    doc = dict(
        format="sahara-enterprise-approval-v2",
        phase=phase,
        site=site,
        index_sha256=pin,
        evidence_sha256=evidence,
        decision="approve",
        reviewer="synthetic-reviewer",
        reviewed_utc=REGISTERED - (10 if phase == "E46" else 1),
    )
    raw = g.canonical(doc)
    (folder / (phase + ".json")).write_bytes(raw)
    (folder / (phase + ".sig")).write_bytes(secret.sign(raw))


class RegionalDecisionTest(unittest.TestCase):
    def test_three_rounds_never_authorize(self):
        with tempfile.TemporaryDirectory() as tmp:
            root, trust = build(Path(tmp).resolve())
            plan = dr.evaluate(root, now=NOW)
            pin = plan["plan_sha256"]
            self.assertEqual(plan["numeric_tier"], "small")
            self.assertIn("three_independent_rounds_required", plan["pending"])
            for i in range(3):
                T["write"](root / "trials" / f"round-{i}.json", trial(i, pin))
            result = dr.evaluate(root, now=NOW)
            self.assertEqual(result["status"], "blocked")
            self.assertEqual(result["pending"], ["independent_E46_receipts_required"])
            index = marker("test-index")
            sites = {k: marker(k) for k in ("east", "west", "relay")}
            for alias, evidence in sites.items():
                sign(trust, alias + "-rollout", "E46", alias, index, evidence)
            self.assertEqual(
                dr.evaluate(root, trust, index, sites, NOW)["pending"],
                ["destination_approval_required"],
            )
            sign(trust, "dr-authority", "E48", "lab", index, pin)
            start = time.perf_counter()
            result = dr.evaluate(root, trust, index, sites, NOW)
            ms = (time.perf_counter() - start) * 1000
            print(f"E23_windows=3 E24_traces=9 synthetic_DR_rounds=3 elapsed_ms={ms:.2f}")
            self.assertEqual(result["status"], "lab_only")
            self.assertFalse(result["field_authorized"] or result["transfer_enabled"])
            self.assertTrue(result["local_recovery_only"])
            for row in result["rounds"]:
                self.assertEqual(
                    (row["takeover_ms"], row["return_ms"], row["transient_missing"]),
                    (1000, 1000, 2),
                )
            with self.assertRaisesRegex(g.Invalid, "approval_binding"):
                dr.release_checks(root, trust, marker("old-index"), sites, request(), pin)
            (trust / "dr-authority.pem").write_bytes((trust / "relay-rollout.pem").read_bytes())
            with self.assertRaisesRegex(g.Invalid, "independent_destination_review"):
                dr.release_checks(root, trust, index, sites, request(), pin)
            (trust / "relay/E46.sig").write_bytes(bytes(64))
            with self.assertRaises(g.InvalidSignature):
                dr.release_checks(root, trust, index, sites, request(), pin)

    def test_no_reason_destination_and_scaling(self):
        with tempfile.TemporaryDirectory() as tmp:
            root, trust = build(Path(tmp).resolve())
            item = request()
            item.update(required_outage="instance", destination=None)
            (root / "request.json").write_bytes(g.canonical(item))
            first = dr.evaluate(root, now=NOW)
            self.assertEqual(first["recommendation"], "defer_no_regional_requirement")
            self.assertEqual(first["status"], "blocked")
            index = marker("test-index")
            sites = {k: marker(k) for k in ("east", "west")}
            for alias, evidence in sites.items():
                sign(trust, alias + "-rollout", "E46", alias, index, evidence)
            self.assertEqual(dr.evaluate(root, trust, index, sites, NOW)["status"], "deferred")
            item["required_outage"] = "region"
            item["forecast_eps"]["east"] = 11
            (root / "request.json").write_bytes(g.canonical(item))
            result = dr.evaluate(root, now=NOW)
            self.assertEqual(result["recommendation"], "defer_no_authorized_destination")
            self.assertEqual(result["scale_action"], "compare_independent_sites_or_partitions")
            self.assertIn("destination_absent", result["pending"])
            (root / "capacity/round-0.json").rename(root / "withheld.json")
            self.assertEqual(
                dr.evaluate(root, now=NOW)["scale_action"], "complete_capacity_evidence"
            )
            (root / "regional.ndjson").write_bytes(b"{}\n")
            out = io.StringIO()
            with contextlib.redirect_stdout(out):
                self.assertEqual(dr.main(["--root", str(root)]), 1)
            self.assertEqual(json.loads(out.getvalue())["status"], "failed")

    def test_invalid_transitions_or_data(self):
        pin = marker("synthetic")
        original = trial(0, pin)

        def bad(path, value):
            row = copy.deepcopy(original)
            field = row
            for key in path[:-1]:
                field = field[key]
            field[path[-1]] = value
            with self.subTest(path=path), self.assertRaises(ValueError):
                dr.trial(row, request(), pin, NOW, set())

        bad(["states", 2, "writers"], {"a": 1, "c": 2})
        bad(["states", 1, "online_source"], ["a"])
        bad(["states", 2, "at_ms"], 2500)
        bad(["states", 5, "writers"], {"a": 1})
        bad(["stale_probes", 0, "result"], "accepted")
        bad(["sites", "east", "sent", 0], 9)
        bad(["sites", "east", "commits", 1, "writer"], "a")
        bad(["sites", "east", "commits", 1, "first"], 10)
        bad(["sites", "east", "commits", 1, "at_ms"], 2001)
        bad(["sites", "east", "ledgers", "durable", "ranges"], [[1, 99]])
        bad(["sites", "east", "transient_before"], [marker("lost1"), marker("lost2")])
        bad(["other_regions", "safe", "errors"], 1)
        bad(["other_regions", "safe", "latency_ms"], [[501, 20]])
        bad(["copies", 1, "destination"], "third")
        bad(["copies", 0, "classes", "health", "payload"], "sensitive")
        bad(["plan_sha256"], marker("wrong"))
        seen = set()
        dr.trial(original, request(), pin, NOW, seen)
        original["run_id"] = str(uuid.uuid4())
        with self.assertRaisesRegex(g.Invalid, "ledger_reuse"):
            dr.trial(original, request(), pin, NOW, seen)

    def test_allowlist_and_trust(self):
        policy = request()
        policy["destination"]["permitted_fields"]["versions"].append("unreviewed")
        with self.assertRaisesRegex(g.Invalid, "restricted_field"):
            dr.validate_destination(policy)
        policy = request()
        policy["destination"]["alternate_writer"] = "a"
        with self.assertRaisesRegex(g.Invalid, "owner_roster"):
            dr.validate_destination(policy)
        with self.assertRaisesRegex(g.Invalid, "unknown_site_pin"):
            dr.release_checks(
                None, None, None, {"unlisted": marker("unknown")}, request(), marker("plan")
            )


if __name__ == "__main__":
    unittest.main()
