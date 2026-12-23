"""Connect actual retained HTTP decisions to the signed-case replay gate."""
import json
import subprocess

from compat import require


def signed_case_replay(binary, management, state, work, public, events):
    anchor = min((event for event in events if event["action"] == "job_open" and event["protocol"] == "http"
                  and event.get("business", {}).get("revision") == 1), key=lambda event: event["received_at"])
    signed = export_case(management, state, anchor["event_id"])
    require(signed["format"] == "sahara-case-v2", "retained inventory observations did not reach the signed case")
    case_path = work / "signed-case.json"
    case_path.write_text(json.dumps(signed))
    pool = binary.with_name("sahara-hivm")
    handoff = ["-case", case_path, "-public", public, "-site", "northwind"]
    preview_command = [pool, "pool", "preview-case", *handoff]
    preview_wire = subprocess.check_output(preview_command)
    require(preview_wire == subprocess.check_output(preview_command), "signed lease preview changed on retry")
    preview = json.loads(preview_wire)
    require(preview["event_id"] == anchor["event_id"] and preview["case_snapshot_sha256"] == signed["snapshot_sha256"]
            and preview["protocol"] == "http" and preview["request"]["case_replay"],
            "pool did not bind to the retained protocol session")
    denied_request = subprocess.run([pool, "pool", "request-case", *handoff, "-approve-sha256", "0" * 64],
                                    capture_output=True, check=False)
    require(denied_request.returncode != 0 and not denied_request.stdout and
            b"differs from the approved preview" in denied_request.stderr,
            "an unapproved plan reached the privileged pool")
    wrong_site = subprocess.run([*preview_command, "-site", "orchid"], capture_output=True, check=False)
    require(wrong_site.returncode != 0 and not wrong_site.stdout, "pool accepted another site's evidence")
    options = ["--signed-case", case_path, "--case-public", public]
    history = json.loads(subprocess.check_output([binary, "defense-lab", "history", *options]))
    proof = history["signed_case"]
    require(proof["selected_event_id"] == anchor["event_id"] and
            proof["case_snapshot_sha256"] == signed["snapshot_sha256"] and
            history["as_known"]["objects"][0]["state"] == "approved" and history["missing"] == [],
            "case did not establish the as-known revision")
    evidence = proof["operation_evidence"]
    read = evidence[anchor["event_id"]]
    denied_id, denied = next((identity, fact) for identity, fact in evidence.items()
                             if fact["action"] == "advance" and fact["outcome"] == "denied")
    original = history["as_known"]["objects"][0]
    trial = {
        "version": 1, "case": history["world"], "tenant": history["tenant"], "checkpoint": history["checkpoint"],
        "objects": [{"id": original["object"], "revision": original["revision"]}],
        "principals": [{"id": "operator", "kind": "service", "may_advance": False, "write_scope": []}],
        "operations": [
            {"id": "read", "task": "normal-review", "at_ms": read["offset_ms"], "principal": "operator",
             "object": original["object"], "action": "read", "class": "normal", "evidence": anchor["event_id"],
             "observed": "allowed"},
            {"id": "submit", "task": "forbidden-submit", "at_ms": denied["offset_ms"], "principal": "operator",
             "object": original["object"], "action": "advance", "class": "forbidden", "evidence": denied_id,
             "observed": "denied"},
        ],
        "budget": {"max_forbidden_effects": 0, "max_normal_task_loss": 0},
    }
    experiment = work / "case-replay-input.json"
    experiment.write_text(json.dumps(trial))
    command = [binary, "defense-lab", "compare", "--input", experiment, *options, "--require", "access-control"]
    comparison = json.loads(subprocess.check_output(command))
    require(comparison["comparable"] and comparison["historical_mismatch"] == [] and
            [receipt["outcome"] for receipt in comparison["branches"][0]["receipts"]] == ["allowed", "denied"],
            "the four strategies did not use the retained case outcomes")
    trial["operations"][1]["evidence"] = anchor["event_id"]
    experiment.write_text(json.dumps(trial))
    reused = subprocess.run(command, capture_output=True, check=False)
    require(reused.returncode != 0 and json.loads(reused.stdout)["missing_observations"] == ["submit"],
            "a receipt was incorrectly counted as evidence for two operations")
    audit = review_case(binary, work, case_path, public)
    business = next(fact["business"] for fact in signed["snapshot"]["facts"] if fact["event_id"] == anchor["event_id"])
    business["state"] = "withdrawn"
    case_path.write_text(json.dumps(signed))
    changed = subprocess.run([binary, "defense-lab", "history", *options], capture_output=True, check=False)
    require(changed.returncode != 0 and not changed.stdout, "changed signed business evidence was accepted")
    return {"format": signed["format"], "inventory_sha256": proof["inventory_sha256"],
            "historical_state": original["state"], "case_snapshot_sha256": proof["case_snapshot_sha256"],
            "registered_outcomes": ["allowed", "denied"], "gate_passed": True,
            "receipt_reuse_rejected": True, "case_tampering_rejected": True, "independent_review": audit,
            "pool_handoff": {"site": preview["site"], "protocol": preview["protocol"],
                             "digest": preview["request"]["before_sha256"],
                             "unapproved_rejected": True, "wrong_site_rejected": True}}

def review_case(binary, work, case_path, public):
    auditor_seed, auditor_key = work / "auditor.seed", work / "auditor.pub"
    subprocess.run([binary, "case-key", "--private", auditor_seed, "--public", auditor_key], check=True)
    scope = ["--case", case_path, "--case-public", public]
    proposal_path, audit_path = work / "proposal.json", work / "auditor-verdict.json"
    proposal_path.write_bytes(subprocess.check_output([binary, "defense-review", "plan", *scope]))
    proposal = json.loads(proposal_path.read_bytes())
    roles = [item["role"] for item in proposal["steps"]]
    require(roles == ["architect", "observer", "investigator", "intelligence", "defender"] and
            len(proposal["steps"][3]["source_event_ids"]) == 1, "role handoff inflated common evidence")
    audit_cmd = [binary, "defense-review", "audit", *scope, "--proposal", proposal_path]
    same_signer = subprocess.run([*audit_cmd, "--audit-private", work / "case.seed"], capture_output=True, check=False)
    require(same_signer.returncode != 0 and b"different trusted identity" in same_signer.stderr,
            "a case signer could impersonate the independent auditor")
    audit_path.write_bytes(subprocess.check_output([*audit_cmd, "--audit-private", auditor_seed]))
    audit = json.loads(audit_path.read_bytes())
    require(audit["role"] == "auditor" and audit["result"] == "vetoed" and
            "single_business_source" in audit["reasons"], "auditor did not veto shared lineage")
    verify = [binary, "defense-review", "verify", *scope, "--proposal", proposal_path,
              "--audit", audit_path, "--audit-public", auditor_key]
    result = subprocess.run(verify, capture_output=True, check=False)
    require(result.returncode != 0 and b"offline regression vetoed" in result.stderr,
            "the signed independent decision was not enforced")
    audit["result"] = "cleared_for_offline_regression"
    audit_path.write_text(json.dumps(audit))
    changed = subprocess.run(verify, capture_output=True, check=False)
    require(changed.returncode != 0 and b"invalid audit signature" in changed.stderr,
            "modified audit was accepted")
    return {"roles": [*roles, "auditor"], "observed_independent_business_sources": 1,
            "result": "vetoed", "reasons": audit["reasons"], "proposal_sha256": audit["proposal_sha256"],
            "same_signer_rejected": True, "altered_audit_rejected": True}

def export_case(management, state, event):
    opened = management(state, "/api/v1/cases", "POST", {"event_id": event})
    return management(state, f"/api/v1/cases/{opened['case_id']}/export", "POST")


def preview_pool_protocols(binary, management, state, work, public, events):
    results = []
    for protocol, action in (("http", "job_open"), ("ssh", "job_open"), ("mcp", "job_review_receipt")):
        observed = next(event for event in events if event["protocol"] == protocol and event["action"] == action
                        and event.get("business", {}).get("view", {}).get("status") == "reapproved")
        selected = observed["event_id"]
        bundle = export_case(management, state, selected)
        path = work / f"case-{protocol}.json"
        path.write_text(json.dumps(bundle))
        plan = json.loads(subprocess.check_output([binary.with_name("sahara-hivm"), "pool", "preview-case",
                                                  "-case", path, "-public", public, "-site", "northwind"]))
        require(plan["protocol"] == protocol and plan["event_id"] == selected and
                plan["session_id"] == observed["session_id"] and plan["request"]["case_replay"],
                "pool handoff lost the original retained session")
        results.append({"protocol": protocol, "case_sha256": plan["case_snapshot_sha256"],
                        "before_sha256": plan["request"]["before_sha256"]})
    require(len({item["before_sha256"] for item in results}) == 3, "distinct sessions shared a pool approval")
    return results
