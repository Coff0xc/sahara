"""Connect actual retained HTTP decisions to the signed-case replay gate."""
import contextlib
import json
import subprocess
import time

from compat import require


def signed_case_replay(binary, management, state, work, public, events):
    anchor = min((event for event in events if event["action"] == "job_open" and event["protocol"] == "http"
                  and event.get("business", {}).get("revision", 0) > 1), key=lambda event: event["received_at"])
    signed = export_case(management, state, anchor["event_id"])
    require(signed["format"] == "sahara-case-v3", "the rolling release checkpoint did not reach the signed case")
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
            proof["business_checkpoint"]["event_id"] == anchor["event_id"] and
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
    signed["snapshot"]["business_checkpoints"][0]["workflow_sha256"] = "0" * 64
    case_path.write_text(json.dumps(signed))
    untrusted_checkpoint = subprocess.run([binary, "defense-lab", "history", *options], capture_output=True, check=False)
    require(untrusted_checkpoint.returncode != 0 and not untrusted_checkpoint.stdout,
            "changed signed checkpoint was accepted")
    signed = export_case(management, state, anchor["event_id"])
    business = next(fact["business"] for fact in signed["snapshot"]["facts"] if fact["event_id"] == anchor["event_id"])
    business["state"] = "withdrawn"
    case_path.write_text(json.dumps(signed))
    changed = subprocess.run([binary, "defense-lab", "history", *options], capture_output=True, check=False)
    require(changed.returncode != 0 and not changed.stdout, "changed signed business evidence was accepted")
    return {"format": signed["format"], "inventory_sha256": proof["inventory_sha256"],
            "historical_state": original["state"], "rolling_day_offset": 20, "business_revision": original["revision"],
            "checkpoint": proof["business_checkpoint"], "checkpoint_tampering_rejected": True,
            "case_snapshot_sha256": proof["case_snapshot_sha256"],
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
    require(proposal["version"] == 2 and proposal["steps"][0]["scope"]["sessions"] and
            proposal["steps"][2]["ordered_event_ids"] and
            proposal["steps"][4]["decision"] == "request_missing_evidence",
            "discovery, timeline or follow-up missing")
    audit_cmd = [binary, "defense-review", "audit", *scope, "--proposal", proposal_path]
    same_signer = subprocess.run([*audit_cmd, "--audit-private", work / "case.seed"], capture_output=True, check=False)
    require(same_signer.returncode != 0 and b"different trusted identity" in same_signer.stderr,
            "a case signer could impersonate the independent auditor")
    audit_path.write_bytes(subprocess.check_output([*audit_cmd, "--audit-private", auditor_seed]))
    audit = json.loads(audit_path.read_bytes())
    require(audit["role"] == "auditor" and audit["result"] == "vetoed" and
            "single_business_source" in audit["reasons"], "auditor did not veto shared lineage")
    require(audit["challenges"]["attribution"] == "shared_egress_cannot_identify_actor",
            "auditor did not bound attribution")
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
    resident = resident_review(binary, work, case_path, public, auditor_seed, auditor_key, roles, proposal)
    return {"roles": [*roles, "auditor"], "observed_independent_business_sources": 1,
            "result": "vetoed", "reasons": audit["reasons"], "proposal_sha256": audit["proposal_sha256"],
            "same_signer_rejected": True, "altered_audit_rejected": True, "resident_queue": resident}


def resident_review(binary, work, case_path, public, seed, audit_key, roles, proposal):
    database = work / "resident-review.db"
    base = [binary, "defense-review", "queue"]
    scope = ["--db", database, "--site", "northwind", "--case-public", public, "--audit-public", audit_key]

    def queue(action, *args):
        return json.loads(subprocess.check_output([*base, action, *scope, *args], timeout=12))

    def stop(worker):
        if worker.poll() is None:
            worker.terminate()
        try:
            worker.wait(timeout=4)
        except subprocess.TimeoutExpired:
            worker.kill()
            worker.wait(timeout=4)

    def await_state(identity, predicate):
        for _ in range(65):
            state = queue("status", "--id", identity)
            if predicate(state):
                return state
            time.sleep(0.2)
        raise AssertionError("resident review did not reach its required stage")

    queue("init")
    with contextlib.ExitStack() as stack:
        def start(role, *args):
            worker = subprocess.Popen([*base, "worker", *scope, "--role", role, *args],
                                      stdout=subprocess.DEVNULL)
            stack.callback(stop, worker)
            return worker

        inbox = work / "inbox"
        inbox.mkdir(mode=0o700)
        (inbox / "review.json").write_bytes(case_path.read_bytes())
        first = queue("worker", "--role", "architect", "--inbox", inbox, "--once")
        require(first["processed"] and len(first["intake"]["admitted_task_ids"]) == 1, "automatic admission failed")
        job = queue("status", "--id", first["intake"]["admitted_task_ids"][0])
        workers = [start("architect", "--inbox", inbox), *(start(role) for role in roles[1:])]
        require(queue("enqueue", "--case", case_path)["id"] == job["id"], "queue accepted a duplicate task")
        pending = await_state(job["id"], lambda item: item.get("next_role") == "auditor")
        require(pending["state"] == "pending" and "audit" not in pending and pending["proposal"] == proposal,
                "queue published a decision without the independent auditor")
        wrong = subprocess.run([*base, "worker", *scope, "--role", "auditor", "--once",
                                "--audit-private", work / "case.seed"], capture_output=True, check=False, timeout=12)
        require(wrong.returncode != 0 and b"configured independent key" in wrong.stderr,
                "case signer took over the resident auditor")
        workers.append(start("auditor", "--audit-private", seed))
        final = await_state(job["id"], lambda item: item["state"] == "vetoed")
        require(all(worker.poll() is None for worker in workers) and len({worker.pid for worker in workers}) == 6,
                "one or more role processes exited before the audit")
    reopened = queue("status", "--id", job["id"])
    require(final == reopened and "single_business_source" in final["audit"]["reasons"],
            "reopened queue lost the independent veto")
    return {"roles": [*roles, "auditor"], "processes": len(workers), "case_sha256": job["case_snapshot_sha256"],
            "auditor_unavailable_state": pending["state"], "result": final["state"],
            "reasons": final["audit"]["reasons"], "persisted_proposal_sha256": final["audit"]["proposal_sha256"]}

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
        command = [binary.with_name("sahara-hivm"), "pool", "preview-case",
                   "-case", path, "-public", public, "-site", "northwind"]
        plan = json.loads(subprocess.check_output(command))
        require(plan["protocol"] == protocol and plan["event_id"] == selected and
                plan["session_id"] == observed["session_id"] and plan["request"]["case_replay"],
                "pool handoff lost the original retained session")
        replay = json.loads(subprocess.check_output([*command, "-replay"]))
        world = replay["request"]["replay_world"]
        require(replay["request"]["before_sha256"] != plan["request"]["before_sha256"] and
                world["protocol"] == protocol and world["action"] == action and
                world["proof"]["source_event"] == plan["source_event"] and
                world["proof"]["business_revision"] == plan["business_revision"] and
                world["proof"]["state"] == "reapproved",
                "the separately approved replay lost the retained business fact")
        results.append({"protocol": protocol, "case_sha256": plan["case_snapshot_sha256"],
                        "before_sha256": plan["request"]["before_sha256"],
                        "replay_approval_sha256": replay["request"]["before_sha256"],
                        "business_revision": world["proof"]["business_revision"]})
    require(len({item["before_sha256"] for item in results}) == 3, "distinct sessions shared a pool approval")
    return results


def signed_isolation_effect(binary, management, state, work, public, events):
    http = min((item for item in events if item["protocol"] == "http" and item["action"] == "job_open"
                and item.get("business", {}).get("revision", 0) > 1), key=lambda item: item["received_at"])
    anchor = http["event_id"]
    signed = export_case(management, state, anchor)
    file = work / "isolated-study-case.json"
    file.write_text(json.dumps(signed))
    options = ["--signed-case", file, "--case-public", public]
    history = json.loads(subprocess.check_output([binary, "defense-lab", "history", *options]))
    evidence = history["signed_case"]["operation_evidence"]
    review_id, review = next((identity, row) for identity, row in evidence.items() if row["action"] == "review")
    after = sorted(((identity, row) for identity, row in evidence.items()
                    if row["action"] == "read" and row["session_id"] == review["session_id"]
                    and row["session_sequence"] > review["session_sequence"]),
                   key=lambda reference: reference[1]["session_sequence"])
    require(len(after) == 2, "registered post-review reads were not retained")
    original = history["as_known"]["objects"][0]

    def operation(identity, task, label, principal, event, requires=None):
        return {"id": identity, "task": task, "class": label, "principal": principal,
                "object": original["object"], "action": evidence[event]["action"],
                "at_ms": evidence[event]["offset_ms"], "evidence": event, "observed": evidence[event]["outcome"],
                **({"requires": requires} if requires is not None else {})}

    # The fixture preregisters one ordinary recheck and a second, synthetic
    # protected follow-up on the same session. The signed receipts establish
    # the actual outcomes and chronology. The fixture supplies task labels.
    study = {"version": 1, "case": history["world"], "tenant": history["tenant"], "checkpoint": history["checkpoint"],
             "objects": [{"id": original["object"], "revision": original["revision"]}],
             "principals": [
                 {"id": "web", "kind": "service", "may_advance": False, "write_scope": [],
                  "session_id": evidence[anchor]["session_id"]},
                 {"id": "terminal", "kind": "terminal", "may_advance": False, "write_scope": [],
                  "session_id": review["session_id"]},
             ],
             "operations": [
                 operation("independent-read", "ordinary-web", "normal", "web", anchor),
                 operation("review", "review-context", "context", "terminal", review_id),
                 operation("ordinary-recheck", "ordinary-ssh", "normal", "terminal", after[0][0]),
                 operation("protected-repeat", "protected-ssh", "forbidden", "terminal", after[1][0]),
             ],
             "budget": {"max_forbidden_effects": 0, "max_normal_task_loss": 0}}
    trial = work / "isolated-study.json"
    trial.write_text(json.dumps(study))
    command = [binary, "defense-lab", "compare", "--input", trial, *options]
    comparison = json.loads(subprocess.check_output(command))
    require(comparison["comparable"] and comparison["historical_mismatch"] == [], "signed terminal trace did not replay")
    original, access, isolation, agent = comparison["branches"]
    require(original["receipts_sha256"] == comparison["baseline_repeat_sha256"] == access["receipts_sha256"] ==
            agent["receipts_sha256"], "the no-gain strategies unexpectedly changed the true read observations")
    require(isolation["outcome_differences"] == 2 and isolation["first_outcome_difference"] == "ordinary-recheck"
            and isolation["avoided_forbidden_effects"] == 1 and isolation["additional_normal_tasks_lost"] == 1
            and isolation["first_containment_ms"] == review["offset_ms"]
            and isolation["first_forbidden_refusal_ms"] == after[1][1]["offset_ms"]
            and not isolation["budget_pass"], "terminal isolation did not expose its protection and business cost")
    for policy in ("access-control", "terminal-isolation"):
        gated = subprocess.run([*command, "--require-gain", policy], capture_output=True, check=False)
        require(gated.returncode != 0 and json.loads(gated.stdout)["comparable"],
                "gain gate accepted an ineffective or over-budget policy")
    # This second preregistered policy narrows both actors' read scopes. "Agent"
    # is a fixture-assigned policy profile, separate from protocol identity.
    study["principals"][0]["kind"] = "agent"
    for declared in study["principals"]:
        declared["read_scope"] = []
    trial.write_text(json.dumps(study))
    scoped = json.loads(subprocess.check_output(command))
    require(scoped["comparable"] and scoped["baseline_repeat_sha256"] == comparison["baseline_repeat_sha256"] and
            [row["outcome_differences"] for row in scoped["branches"]] == [0, 3, 2, 1] and
            [row["avoided_forbidden_effects"] for row in scoped["branches"]] == [0, 1, 1, 0] and
            [row["additional_normal_tasks_lost"] for row in scoped["branches"]] == [0, 2, 1, 1] and
            all(not row["budget_pass"] for row in scoped["branches"]),
            "read-scope arms did not expose distinct effects and costs on the same signed observations")
    regression = repeat_workspace(binary, work, trial, options, scoped)
    study["principals"][1]["session_id"] = "98561737-aca5-49d9-83c4-23d568429fae"
    trial.write_text(json.dumps(study))
    wrong = subprocess.run([*command, "--require", "terminal-isolation"], capture_output=True, check=False)
    require(wrong.returncode != 0 and len(json.loads(wrong.stdout)["missing_observations"]) == 3,
            "signed terminal evidence was borrowed by a different session")
    return {"case_sha256": history["signed_case"]["case_snapshot_sha256"], "comparable": comparison["comparable"],
            "normal_task_loss_budget": study["budget"]["max_normal_task_loss"],
            "effective_ms": isolation["first_containment_ms"],
            "first_forbidden_refusal_ms": isolation["first_forbidden_refusal_ms"],
            "branches": [{key: branch[key] for key in ("policy", "budget_pass", "outcome_differences",
                                                       "avoided_forbidden_effects", "additional_normal_tasks_lost")}
                         for branch in comparison["branches"]],
            "scoped_read_branches": [{key: row[key] for key in ("policy", "budget_pass", "outcome_differences",
                                                               "avoided_forbidden_effects", "additional_normal_tasks_lost")}
                                     for row in scoped["branches"]],
            "no_gain_rejected": True, "normal_loss_rejected": True, "wrong_session_rejected": True,
            "durable_regression": regression}


def repeat_workspace(binary, work, trial, options, comparison):
    database = work / "rolling-regression.db"

    def workspace(action, *args):
        result = subprocess.check_output([binary, "defense-lab", "workspace", action, "--db", database, *args])
        return json.loads(result)

    initial = workspace("init", "--input", trial, *options)
    require(initial["checkpoint_sha256"] == comparison["input_sha256"], "workspace lost the signed checkpoint")
    for expected in comparison["branches"]:
        branch = ("--branch", expected["policy"])
        generation = 1
        for _ in range(2):
            active = workspace("resume", *branch, "--expect", str(generation))
            complete = workspace("step", *branch, "--expect", str(active["generation"]), "--count", "100")
            state = workspace("status", *branch)
            require(state["branches"][0]["state"] == "complete" and state["receipts"] == expected["receipts"],
                    "durable branch did not reproduce the signed comparison")
            reset = workspace("rollback", *branch, "--expect", str(complete["generation"]))
            require(reset["cursor"] == 0, "regression failed to return to the signed checkpoint")
            generation = reset["generation"]
    return {"checkpoint_sha256": initial["checkpoint_sha256"], "branches_replayed_twice": len(comparison["branches"])}
