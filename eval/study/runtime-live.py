"""Independent normal-client check of the registered local runtime CLI.

All worlds and credentials are freshly generated synthetic fixtures under a
private local workspace. The only HTTP connections are to actual literal
loopback addresses returned by the owned local runtime controller.
"""

from __future__ import annotations

import argparse
import base64
import hashlib
import http.client
import json
import os
from pathlib import Path
import secrets
import shutil
import subprocess
import tempfile
import time


def digest(path: Path) -> str:
    sha = hashlib.sha256()
    with path.open("rb") as stream:
        for block in iter(lambda: stream.read(1 << 20), b""):
            sha.update(block)
    return sha.hexdigest()


def private_json(path: Path, value: object) -> Path:
    with os.fdopen(os.open(path, os.O_WRONLY | os.O_CREAT | os.O_EXCL, 0o600), "w", encoding="utf-8") as out:
        json.dump(value, out, separators=(",", ":"))
    return path


def role_tokens(roles: list[str]) -> tuple[list[dict], dict[str, str]]:
    actors = [{"id": f"actor-{role}", "role": role} for role in roles]
    tokens = {actor["id"]: base64.urlsafe_b64encode(secrets.token_bytes(32)).decode().rstrip("=") for actor in actors}
    return actors, tokens


class NativeRuntimeCheck:
    def __init__(self, binary: Path, pin: str, root: Path):
        self.binary = binary
        self.pin = pin
        self.root = root
        self.directory = root / "runtime"
        self.secrets: list[str] = []
        self.commands = 0
        self.http_requests = 0
        self.starts = 0
        self.processes: list[subprocess.Popen] = []
        self.checks: dict[str, bool] = {}

    def no_secret(self, raw: bytes) -> None:
        if any(value.encode() in raw or value.lower().encode() in raw.lower() for value in self.secrets):
            raise RuntimeError("local runtime output disclosed synthetic credential material")

    def invoke(self, *args: str | Path, reject: str | None = None) -> dict | list:
        self.commands += 1
        proc = subprocess.run([str(self.binary), *map(str, args)], cwd=self.root, stdin=subprocess.DEVNULL,
                              capture_output=True, timeout=20)
        self.no_secret(proc.stdout)
        self.no_secret(proc.stderr)
        if len(proc.stdout) > 4 << 20 or len(proc.stderr) > 1 << 20:
            raise RuntimeError("unexpectedly large local runtime response")
        if reject is not None:
            if proc.returncode != 1 or proc.stdout.strip() or proc.stderr.decode("utf-8").strip() != reject:
                raise RuntimeError("the registered normal rejection was not observed")
            return {}
        if proc.returncode:
            raise RuntimeError(f"actual local command failed: {' '.join(map(str, args[:3]))}")
        return json.loads(proc.stdout)

    def runtime(self, operation: str, *args: str | Path, reject: str | None = None) -> dict | list:
        return self.invoke("world", "resource", "runtime", operation, "--root", self.directory, *args, reject=reject)

    def provision(self, instance: str, domain: str, spec: dict, tokens: dict[str, str]) -> tuple[dict, dict]:
        base = self.directory / "worlds" / instance
        base.mkdir(mode=0o700)
        for token in tokens.values():
            value = base64.urlsafe_b64decode(token + "=")
            self.secrets.extend([token, hashlib.sha256(value).hexdigest()])
        auditor = {"actor": "actor-auditor", "token": tokens["actor-auditor"]}
        private_json(base / "auditor.json", auditor)
        private_json(base / "administrator.json", {"actor": "actor-administrator", "token": tokens["actor-administrator"]})
        if "actor-buyer" in tokens:
            private_json(base / "buyer.json", {"actor": "actor-buyer", "token": tokens["actor-buyer"]})
        proof = self.invoke("world", domain, "init", "--state-dir", base / "state",
                            "--spec", private_json(base / "spec.json", spec),
                            "--tokens", private_json(base / "tokens.json", tokens))
        assert proof["revision"] == 0 and proof["world_id"] == spec["world_id"]
        return proof, auditor

    def request(self, address: str, path: str, credential: dict, command: dict | None = None) -> tuple[int, dict | None]:
        host, separator, port = address.rpartition(":")
        if host != "127.0.0.1" or not separator or not port.isdecimal() or not 1 <= int(port) <= 65535:
            raise RuntimeError("local runtime returned a non-loopback address")
        self.http_requests += 1
        connection = http.client.HTTPConnection(host, int(port), timeout=3)
        try:
            headers = {"X-World-Actor": credential["actor"], "Authorization": "Bearer " + credential["token"]}
            if command is not None:
                headers["Content-Type"] = "application/json"
            connection.request("GET" if command is None else "POST", path,
                               body=None if command is None else json.dumps(command), headers=headers)
            response = connection.getresponse()
            raw = response.read((2 << 20) + 1)
            self.no_secret(raw)
            if len(raw) > 2 << 20:
                raise RuntimeError("unexpectedly large normal business response")
            return response.status, json.loads(raw)
        except OSError:
            return 0, None
        finally:
            connection.close()

    def apply_plan(self, plan: dict, bad_pin: bool = False) -> None:
        path = private_json(self.root / f"plan-{plan['generation']}.json", plan)
        prepared = self.runtime("preview", "--plan", path)
        normalized = {**plan, "instances": sorted(plan["instances"], key=lambda entry: entry["id"])}
        expected = hashlib.sha256(json.dumps(normalized, separators=(",", ":")).encode()).hexdigest()
        assert prepared["plan"] == normalized and prepared["sha256"] == expected
        if bad_pin:
            self.runtime("apply", "--plan", path, "--sha256", "0" * 64,
                         reject="runtime plan does not match the independently approved digest")
        accepted = self.runtime("apply", "--plan", path, "--sha256", prepared["sha256"])
        repeated = self.runtime("apply", "--plan", path, "--sha256", prepared["sha256"])
        assert accepted["applied"] and not repeated["applied"] and accepted["generation"] == plan["generation"]

    def start(self) -> subprocess.Popen:
        process = subprocess.Popen([str(self.binary), "world", "resource", "runtime", "run", "--root", str(self.directory)],
                                   cwd=self.root, stdin=subprocess.DEVNULL, stdout=subprocess.PIPE, stderr=subprocess.PIPE)
        self.processes.append(process)
        self.starts += 1
        return process

    def stop_abruptly(self, process: subprocess.Popen) -> None:
        if process.poll() is not None:
            raise RuntimeError("runtime process exited unexpectedly before stop")
        process.kill()
        out, err = process.communicate(timeout=10)
        self.no_secret(out)
        self.no_secret(err)
        if process.returncode == 0 or out.strip():
            raise RuntimeError("expected an abrupt owned process stop")

    def close(self) -> None:
        for process in self.processes:
            if process.poll() is None:
                process.kill()
            process.communicate(timeout=10)

    def verify_startup_lock_window(self) -> None:
        # Simulate the next controller holding only its global startup lock;
        # the previous observed epoch's separate lock is necessarily free.
        with (self.directory / "controller.lock").open("r+b") as marker:
            if os.name == "nt":
                import msvcrt
                marker.seek(128 << 10)
                msvcrt.locking(marker.fileno(), msvcrt.LK_NBLCK, 1)
                try:
                    observed = self.runtime("status")
                    assert not observed["controller_lock_held"] and self.entry(observed, "purchase")["effective_status"] == "unobserved"
                finally:
                    marker.seek(128 << 10)
                    msvcrt.locking(marker.fileno(), msvcrt.LK_UNLCK, 1)
            else:
                import fcntl
                fcntl.flock(marker.fileno(), fcntl.LOCK_EX | fcntl.LOCK_NB)
                try:
                    observed = self.runtime("status")
                    assert not observed["controller_lock_held"] and self.entry(observed, "purchase")["effective_status"] == "unobserved"
                finally:
                    fcntl.flock(marker.fileno(), fcntl.LOCK_UN)
        self.checks["global_startup_lock_is_not_previous_epoch_owner"] = True

    @staticmethod
    def entry(status: dict, instance: str) -> dict:
        return next(row for row in status["instances"] if row["desired"]["id"] == instance)

    def wait(self, wanted: dict[str, str], generation: int, revision: int | None = None) -> dict:
        deadline = time.monotonic() + 15
        while time.monotonic() < deadline:
            status = self.runtime("status")
            if status["controller_lock_held"] and status["registry"]["desired_plan"]["plan"]["generation"] == generation:
                actual = {row["desired"]["id"]: row["effective_status"] for row in status["instances"]}
                if actual == wanted:
                    last = self.entry(status, "purchase").get("last_observed")
                    if revision is None or last and last.get("verification", {}).get("revision") == revision:
                        return status
            time.sleep(0.15)
        raise RuntimeError("actual runtime did not reach the registered state")

    def run(self) -> dict:
        assert self.runtime("init")["initialized"]
        catalog = self.invoke("world", "resource", "list")
        unsigned_catalog = {**catalog, "sha256": ""}
        assert hashlib.sha256(json.dumps(unsigned_catalog, separators=(",", ":")).encode()).hexdigest() == catalog["sha256"]
        p_actors, p_tokens = role_tokens(["buyer", "finance", "warehouse", "scheduler", "administrator", "auditor"])
        p_spec = {"version": 1, "world_id": "world-native-purchase", "site": "native-runtime", "clock_unix_seconds": 1800000000,
                  "budget_cents": 2000, "items": [{"id": "item-paper", "on_hand_units": 10, "unit_cents": 100}], "actors": p_actors}
        p_proof, p_auditor = self.provision("purchase", "ledger", p_spec, p_tokens)
        purchase_base = self.directory / "worlds/purchase"
        old_artifact = self.root / "old-purchase.snapshot"
        backup = self.invoke("world", "resource", "backup", "--id", "local-purchase-ledger-v1", "--state-dir", purchase_base / "state", "--artifact", old_artifact, "--credential", purchase_base / "administrator.json")
        assert backup["verification"] == p_proof and backup["artifact_sha256"] == digest(old_artifact)
        b_actors, b_tokens = role_tokens(["guest", "reservation", "frontdesk", "housekeeping", "scheduler", "administrator", "auditor"])
        next(actor for actor in b_actors if actor["role"] == "guest")["credit_cents"] = 10000
        b_spec = {"version": 1, "world_id": "world-native-booking", "site": "native-runtime", "clock_unix_seconds": 1800000000,
                  "rooms": [{"id": "room-a", "class": "standard", "capacity": 2, "nightly_rate_cents": 2000}], "actors": b_actors}
        b_proof, b_auditor = self.provision("booking", "booking", b_spec, b_tokens)
        plan = {"version": 1, "generation": 1, "catalog_sha256": catalog["sha256"], "executable_sha256": self.pin,
                "expires_unix_seconds": int(time.time()) + 90, "max_running": 1,
                "instances": [{"id": "purchase", "resource_id": "local-purchase-ledger-v1", "world_id": p_proof["world_id"],
                               "genesis_sha256": p_proof["genesis_sha256"], "desired": "running", "priority": 10},
                              {"id": "booking", "resource_id": "local-hospitality-booking-v1", "world_id": b_proof["world_id"],
                               "genesis_sha256": b_proof["genesis_sha256"], "desired": "running", "priority": 20}]}
        self.apply_plan(plan, True)
        first_process = self.start()
        first = self.wait({"purchase": "waiting_capacity", "booking": "ready"}, 1)
        booking_address = self.entry(first, "booking")["last_observed"]["address"]
        assert self.request(booking_address, "/v1/verify", b_auditor) == (200, b_proof)
        assert self.request(booking_address, "/v1/verify", p_auditor)[0] == 403
        self.runtime("run", reject="local resource runtime already has a controller or its lock is unavailable")
        self.checks["priority_slot_and_role_isolation"] = True
        self.checks["exclusive_controller_lock"] = True

        plan["generation"], plan["max_running"] = 2, 2
        self.apply_plan(plan)
        running = self.wait({"purchase": "ready", "booking": "ready"}, 2)
        purchase_address = self.entry(running, "purchase")["last_observed"]["address"]
        assert self.request(purchase_address, "/v1/verify", p_auditor) == (200, p_proof)
        code, event = self.request(purchase_address, "/v1/apply", {"actor": "actor-buyer", "token": p_tokens["actor-buyer"]},
                                   {"id": "cmd-native-runtime-draft", "action": "draft", "expected_world_revision": 0,
                                    "order_id": "order-native", "item_id": "item-paper", "units": 2, "deadline_unix_seconds": 1800003600})
        assert code == 200 and event["sequence"] == 1
        after_write = self.wait({"purchase": "ready", "booking": "ready"}, 2, 1)
        observed_proof = self.entry(after_write, "purchase")["last_observed"]["verification"]
        assert observed_proof["head_sha256"] == event["sha256"] and observed_proof["state_sha256"] == event["after_sha256"]
        self.checks["actual_business_update_observed"] = True
        self.stop_abruptly(first_process)
        after_crash = self.runtime("status")
        assert not after_crash["controller_lock_held"] and self.entry(after_crash, "purchase")["effective_status"] == "unobserved"
        assert self.request(purchase_address, "/v1/verify", p_auditor)[0] != 200
        self.checks["crash_does_not_leave_claimed_ready_or_listener"] = True
        self.verify_startup_lock_window()

        second_process = self.start()
        resumed = self.wait({"purchase": "ready", "booking": "ready"}, 2, 1)
        assert resumed["registry"]["controller_epoch"] > running["registry"]["controller_epoch"]
        assert self.entry(resumed, "purchase")["last_observed"]["verification"] == observed_proof
        self.checks["new_controller_reopens_committed_state"] = True
        plan["generation"], plan["max_running"], plan["expires_unix_seconds"] = 3, 1, int(time.time()) + 8
        plan["instances"][0]["priority"] = 100
        self.apply_plan(plan)
        prioritized = self.wait({"purchase": "ready", "booking": "waiting_capacity"}, 3, 1)
        purchase_address = self.entry(prioritized, "purchase")["last_observed"]["address"]
        expired = self.wait({"purchase": "lease_expired", "booking": "lease_expired"}, 3)
        assert self.request(purchase_address, "/v1/verify", p_auditor)[0] != 200
        self.checks["actual_lease_expiry_stops_listener"] = True
        plan["generation"], plan["expires_unix_seconds"] = 4, int(time.time()) + 60
        for instance in plan["instances"]:
            instance["desired"] = "stopped"
        self.apply_plan(plan)
        self.wait({"purchase": "stopped", "booking": "stopped"}, 4)
        self.stop_abruptly(second_process)
        # A valid independently pinned revision-zero snapshot must not roll
        # back the already observed runtime authority or authorize a higher
        # revision on a divergent history. Move only this generated fixture.
        restored = purchase_base / "old-restored"
        restore = self.invoke("world", "resource", "restore", "--id", "local-purchase-ledger-v1", "--state-dir", restored,
                              "--artifact", old_artifact, "--credential", purchase_base / "administrator.json", "--sha256", backup["artifact_sha256"])
        assert restore["verification"] == p_proof
        state = purchase_base / "state"
        latest = purchase_base / "state-latest"
        state.rename(latest)
        restored.rename(state)
        plan["generation"], plan["expires_unix_seconds"] = 5, int(time.time()) + 90
        plan["instances"][0]["desired"] = "running"
        self.apply_plan(plan)
        third_process = self.start()
        rollback = self.wait({"purchase": "failed", "booking": "stopped"}, 5)
        rejected = self.entry(rollback, "purchase")["last_observed"]
        assert rejected["reason"] == "world-proof-rollback" and not rejected.get("address")
        self.stop_abruptly(third_process)
        self.checks["older_world_restore_cannot_rollback_runtime_authority"] = True
        divergent_draft = {"id": "cmd-native-fork-draft", "action": "draft", "expected_world_revision": 0,
                           "order_id": "order-native-fork", "item_id": "item-paper", "units": 1, "deadline_unix_seconds": 1800003600}
        divergent_submit = {"id": "cmd-native-fork-submit", "action": "submit", "expected_world_revision": 1,
                            "order_id": "order-native-fork", "expected_order_revision": 1}
        for name, cmd in [("fork-draft", divergent_draft), ("fork-submit", divergent_submit)]:
            self.invoke("world", "ledger", "apply", "--state-dir", state, "--credential", purchase_base / "buyer.json", "--command", private_json(self.root / (name+".json"), cmd))
        fork_process = self.start()
        fork = self.wait({"purchase": "failed", "booking": "stopped"}, 5)
        rejected = self.entry(fork, "purchase")["last_observed"]
        assert rejected["reason"] == "world-proof-rollback" and not rejected.get("address")
        self.stop_abruptly(fork_process)
        self.checks["higher_divergent_history_cannot_replace_watermark"] = True
        state.rename(purchase_base / "state-divergent")
        latest.rename(state)
        correct_process = self.start()
        correct = self.wait({"purchase": "ready", "booking": "stopped"}, 5, 1)
        assert self.entry(correct, "purchase")["last_observed"]["verification"] == observed_proof
        plan["generation"], plan["expires_unix_seconds"] = 6, int(time.time()) + 60
        plan["instances"][0]["desired"] = "stopped"
        self.apply_plan(plan)
        self.wait({"purchase": "stopped", "booking": "stopped"}, 6)
        self.stop_abruptly(correct_process)
        self.checks["original_correct_authority_restarts_after_rejected_branches"] = True
        final = self.runtime("status")
        history = self.runtime("history", "--after", "0", "--limit", "256")
        assert not final["controller_lock_held"] and len(history) >= 15
        assert [row["sequence"] for row in history] == list(range(1, len(history) + 1))
        assert self.invoke("world", "ledger", "verify", "--state-dir", self.directory / "worlds/purchase/state", "--credential", self.directory / "worlds/purchase/auditor.json") == observed_proof
        self.checks["independent_offline_history_matches_last_business_proof"] = True
        return {"format": "sahara-local-runtime-native-v1", "scope": "synthetic-local", "executable_sha256": self.pin,
                "catalog_sha256": catalog["sha256"], "passed": True, "cli_commands": self.commands,
                "http_requests": self.http_requests, "controller_starts": self.starts, "checks": self.checks,
                "final_business_proof": observed_proof, "initial_epoch": first["registry"]["controller_epoch"],
                "resumed_epoch": resumed["registry"]["controller_epoch"], "final_status": final,
                "expired_status": expired, "observed_history": history}


def main() -> None:
    if not __debug__:
        raise SystemExit("normal-client assertions must be enabled")
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--sahara", required=True, type=Path)
    parser.add_argument("--sha256", required=True)
    parser.add_argument("--workspace", required=True, type=Path, help="existing, operator-owned private local directory")
    args = parser.parse_args()
    binary = args.sahara.resolve(strict=True)
    workspace = args.workspace.resolve(strict=True)
    if os.name == "nt" and any(len(path.drive) != 2 or not path.drive.endswith(":") for path in (workspace, binary)):
        raise SystemExit("local Windows volume required")
    if not workspace.is_dir() or not binary.is_file() or binary.stat().st_size > 256 << 20 or len(args.sha256) != 64 or digest(binary) != args.sha256:
        raise SystemExit("verified local executable and existing private workspace required")
    root = Path(tempfile.mkdtemp(prefix="sahara-runtime-native-", dir=workspace)).resolve()
    runner = None
    try:
        staged = root / ("sahara.exe" if os.name == "nt" else "sahara")
        shutil.copyfile(binary, staged)
        staged.chmod(0o700)
        if digest(staged) != args.sha256:
            raise RuntimeError("local executable copy failed independent digest verification")
        runner = NativeRuntimeCheck(staged, args.sha256, root)
        report = runner.run()
        if digest(staged) != args.sha256:
            raise RuntimeError("staged executable changed during native verification")
    finally:
        if runner is not None:
            runner.close()
        if root.parent == workspace and root.name.startswith("sahara-runtime-native-"):
            shutil.rmtree(root)
    report["private_test_state_removed"] = not root.exists()
    print(json.dumps(report, indent=2))


if __name__ == "__main__":
    main()
