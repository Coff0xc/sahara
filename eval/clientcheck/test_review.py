"""Synthetic event logs and private snapshot fixtures. No network or Go subprocess."""
from contextlib import redirect_stdout
from hashlib import sha256
import io
import json
from pathlib import Path
import runpy
import shutil
import tempfile
import unittest

R = runpy.run_path(str(Path(__file__).with_name("review.py")))
TARGET = "windows/amd64"
PIN = "1" * 64
PRIVATE = "PRIVATE-THIS-MUST-NEVER-APPEAR"
VERSIONS = {
    "TestHTTPPublicAssetsETagAndSingleRanges": ["Go net/http go1.27.5"],
    "TestSSHParamikoLoopback": ["Paramiko 5.1.0 on windows passed the pinned exec and PTY checks"],
    "TestDeviceHandoffLoopbackClients": ["Go net/http go1.27.5 SSH and MCP device handoff 2025-11-25"],
    "TestDeviceHandoffTLSLoopbackClients": ["Go net/http go1.27.5 SSH and HTTPS MCP device handoff 2025-11-25"],
    "TestDeviceHandoffTLSPythonClients": ["Python httpx 0.29.0 Paramiko 5.1.0 mcp 2.3.0 HTTPS device handoff 2025-11-25"],
    "TestDeviceHandoffPythonClients": ["Python httpx 0.29.0 Paramiko 5.1.0 mcp 2.3.0 device handoff 2025-11-25"],
    "TestMCPPythonSDK": ["Python mcp 2.3.0 mode legacy protocol 2025-11-25", "Python mcp 2.3.0 mode auto protocol 2025-11-25"],
    "TestMCPReadOnlySDK": ["Python mcp 2.3.0 auto read-only 2026-07-28", "Python mcp 2.3.0 2026-07-28 read-only 2026-07-28"],
    "TestMCPStreamSDK/Python": ["Python mcp 2.3.0 concurrent JSON and SSE"],
    "TestMCPStreamSDK/Node": ["Node SDK 1.32.3 concurrent JSON and SSE"],
    "TestMCPResourceFeedSDK/Python": ["Python mcp 2.3.0 cursor resume, update, read-back and unsubscribe"],
    "TestMCPResourceFeedSDK/Node": ["Node SDK 1.32.3 cursor resume, update, read-back and unsubscribe"],
    "TestOfficialSDKCompatibility/Python": ["python SDK: PY_OK openai=3.60.0"],
    "TestOfficialSDKCompatibility/Node": ["node SDK: NODE_OK openai=6.16.0"],
    "TestAIDecoyOfficialTextSDK/python": ["OpenAI Python 3.60.0"],
    "TestAIDecoyOfficialTextSDK/node": ["OpenAI Node 6.16.0"],
    "TestOllamaOfficialClients/Python": ["OK ollama-python 0.6.5"],
    "TestOllamaOfficialClients/Node": ["OK ollama-js 0.6.4"],
    "TestLowInteractionClients/RedisAndMySQL": ["go-redis/v9 v9.11.0 go-sql-driver/mysql v1.10.0"],
    "TestLowInteractionClients/FTPAndSMTP": ["Python stdlib 3.12.10"],
    "TestTelnetRealClients/Python": ["Python stdlib 3.12.10"],
    "TestTelnetRealClients/Curl": ["curl 8.21.0"],
    "TestStatusV2RealClients/Python": ["Python stdlib 3.12.10"],
    "TestStatusV2RealClients/Curl": ["curl 8.21.0"],
}


def transcript(pin=PIN, outcomes=None, additional=()):
    outcomes = outcomes or {}
    events = []

    def emit(action, name="", text=""):
        event = {"Time": "2026-01-01T00:00:00Z", "Action": action, "Package": package}
        if name:
            event["Test"] = name
        if text:
            event["Output"] = text + "\n"
        if action in R["END"]:
            event["Elapsed"] = 0
        events.append(event)

    def test(name):
        state = outcomes.get(name, "pass")
        if state == "not_run":
            return state
        emit("run", name)
        emit("output", name, "=== RUN   " + name)
        if name == stamp:
            mark = sha256(pin.encode("ascii")).hexdigest()
            emit("output", name, f"    fake_test.go:1: sahara-client-v1 pin-check={mark} target={TARGET} go=go1.27.5")
        if state == "pass":
            for child in children:
                if child.startswith(name + "/") and test(child) == "fail":
                    state = "fail"
            for msg in VERSIONS.get(name, []):
                emit("output", name, "    fake_test.go:4: " + msg)
        emit("output", name, PRIVATE)
        emit("output", name, f"--- {state.upper()}: {name} (0.00s)")
        emit(state, name)
        return state

    for component, stamp in R["STAMPS"].items():
        package = R["MODULE"] + "internal/" + component
        extra = [name for pkg, name in additional if pkg == component]
        children = list(VERSIONS) + [name for name in extra if name not in VERSIONS]
        names = [name for name, pkg in R["ROOT_TESTS"].items() if pkg == component]
        names.extend(name for name in extra if "/" not in name and name not in names)
        emit("start")
        results = [test(name) for name in names]
        result = "fail" if "fail" in results else "pass"
        emit("output", text=result.upper())
        emit("output", text=("FAIL" if result == "fail" else "ok  ") + "\t" + package + "\t0.000s")
        emit(result)
    return b"".join(json.dumps(row).encode() + b"\n" for row in events)


def bound(raw, **changes):
    options = {"scope": "clients", "target": TARGET, "exit_code": 0, "pin": PIN}
    return R["assess"](raw, **{**options, **changes})


def stage_fixture(root):
    src = root / "source"
    names = tuple(sorted(R["REQUIRED"]))
    for path in names:
        item = src / path
        item.parent.mkdir(exist_ok=True, parents=True)
        item.write_bytes(b"test\n")
    (src / "internal/lureproto/testdata/clientcheck/go.mod").write_bytes(
        b"require (\n github.com/go-sql-driver/mysql v1.10.0\n github.com/redis/go-redis/v9 v9.11.0\n)\n")
    sums = R["CAPTURE"]["manifest"](src, names)
    digest = sha256(sums).hexdigest()
    (root / "SOURCE-SHA256SUMS").write_bytes(sums)
    (root / "capture.json").write_text(json.dumps({"base_commit": "1" * 40, "source_sha256": digest,
                                                   "files": len(names)}), encoding="ascii")
    return digest


class ReviewTests(unittest.TestCase):
    def test_preflight_copy_is_separate_and_exact(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            pin = stage_fixture(root)
            copy = root / "copy"
            shutil.copytree(root / "source", copy)
            args = ["--stage", str(root), "--sha256", pin, "--verify-copy", str(copy)]
            check = R["review"](args)
            self.assertTrue(check["copy_matches_source"])
            self.assertFalse(check["client_results_verified"])
            self.assertNotIn("verified", check)
            with self.assertRaises(ValueError):
                R["review"](args[:-1] + [str(root / "source")])
            (copy / "go.mod").write_bytes(b"changed")
            with self.assertRaises(ValueError):
                R["review"](args)

    def test_complete_only_source(self):
        raw = transcript()
        info = bound(raw)
        self.assertTrue(info["verified"])
        self.assertEqual(info["counts"], {"pass": 24, "skip": 0, "fail": 0, "not_run": 0})
        self.assertEqual(info["marker_packages"], 5)
        self.assertEqual(info["log_sha256"], sha256(raw).hexdigest())
        self.assertFalse(info["field_validation"] or info["binary_exercised"])
        self.assertNotIn(PRIVATE, json.dumps(info))
        self.assertEqual(set(VERSIONS), {v["test"] for v in info["checks"]})
        self.assertIn("legacy_unbound", R["assess"](raw)["issues"])
        self.assertTrue(bound(raw.replace(b"\n", b"\r\n"))["verified"])

    def test_skips_parents_omissions_and_failures(self):
        r = bound(transcript(outcomes={"TestTelnetRealClients": "skip", "TestMCPStreamSDK/Node": "skip",
                                       "TestAIDecoyOfficialTextSDK/python": "not_run", "TestOllamaOfficialClients/Node": "fail"}))
        self.assertEqual(r["counts"], {"pass": 19, "skip": 1, "fail": 1, "not_run": 3})
        self.assertEqual(r["failed_packages"], 1)
        self.assertIn("package_failed", r["issues"])
        for item in r["checks"]:
            if item["test"].startswith("TestTelnetRealClients/"):
                self.assertEqual((item["result"], item["parent_result"]), ("not_run", "skip"))
                self.assertIsNone(item["versions"])

    def test_mixed_targets_versions_exit_and_digests(self):
        raw = transcript()
        for opts, issue in [({"exit_code": 2}, "nonzero_go_exit"), ({"target": "linux/arm64"}, "wrong_build_target"),
                            ({"pin": "a" * 64}, "wrong_source_pin"), ({"drivers": {"go_redis": "9.10.0"}}, "unexpected_driver_version"),
                            ({"scope": "all", "expected": {"internal/app"}}, "incomplete_or_unexpected_package_set")]:
            self.assertIn(issue, bound(raw, **opts)["issues"])
        for source, replacement, reason in [
            (b"windows/amd64", b"windows/arm64", "mixed_build_markers"),
            (b"Python mcp 2.3.0", b"Python mcp 2.4.0", "mixed_versions"),
            (b"OpenAI Node 6.16.0", b"OpenAI Node 6.16.1", "mixed_versions"),
            (b"mode auto", b"mode explicit", "missing_version"),
            (b"Go net/http go1.27.5", b"Go net/http go1.27.4", "mixed_go_toolchains"),
            (b"httpx 0.29.0", b"httpx 0.28.0", "unexpected_handoff_version"),
            (b"mcp 2.3.0 device handoff", b"mcp 2.3.1 device handoff", "mixed_versions"),
            (b"SSH and HTTPS MCP device handoff", b"SSH and MCP device handoff", "missing_version"),
            (b"mcp 2.3.0 HTTPS device handoff", b"mcp 2.3.0 device handoff", "missing_version"),
            (b"SSH and MCP device handoff", b"other handoff", "missing_version"),
            (b"sahara-client-v1", b"not-a-marker", "missing_build_marker"),
            (b"curl 8.21.0", b"curl 8.21.0 " + PRIVATE.encode(), "missing_version"),
        ]:
            altered = raw.replace(source, replacement, 1)
            self.assertIn(reason, bound(altered)["issues"])
            self.assertNotIn(PRIVATE, json.dumps(bound(altered)))

    def test_duplicate_truncated_or_invalid_events(self):
        data = transcript()
        rows = data.splitlines(keepends=True)
        for needle in [b'"run"', b'"pass"', b"PY_OK openai=", b"sahara-client-v1"]:
            item = next(x for x in rows if needle in x)
            with self.assertRaises(ValueError):
                bound(data.replace(item, item + item, 1))
        for raw in [data + data, data[:-1], b"".join(rows[:-1]), b"".join(rows[1:]), data + b"\n", b"[1]\n",
                    data.replace(b'"Action":', b'"Action":"run","Action":', 1),
                    data.replace(b'"Elapsed": 0', b'"Elapsed": true', 1),
                    data.replace(b'"Elapsed": 0', b'"Elapsed": NaN', 1),
                    data.replace(b"--- PASS:", b"--- SKIP:", 1),
                    data.replace(b"0.000s", b"(cached)", 1),
                    data.replace(b"internal/sensor", b"internal/app"),
                    data.replace(b"00:00:00Z", b"00:03:00Z", 1)]:
            with self.assertRaises(ValueError):
                bound(raw)

    def test_cli_snapshot_integrity_and_non_disclosure(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            pin = stage_fixture(root)
            path = root / (PRIVATE + ".jsonl")
            path.write_bytes(transcript(pin))
            args = ["--log", str(path), "--stage", str(root), "--target", TARGET, "--sha256", pin, "--exit-code", "0"]

            def invoke(argv):
                stream = io.StringIO()
                with redirect_stdout(stream):
                    code = R["main"](argv)
                output = stream.getvalue()
                self.assertNotIn(PRIVATE, output)
                self.assertNotIn(tmp, output)
                self.assertEqual(json.loads(output)["verified"], code == 0)
                return code

            self.assertEqual(invoke(args), 0)
            self.assertEqual(invoke(["--legacy", "--log", str(path)]), 1)
            for bad in [args + ["--target", TARGET], args + ["--legacy"], args + ["--" + PRIVATE],
                        args[:-2], args[:-1] + ["-1"], args[:7] + ["e" * 64] + args[8:]]:
                self.assertEqual(invoke(bad), 2)
            extra = root / "source" / "unexpected.go"
            extra.write_bytes(b"unexpected")
            self.assertEqual(invoke(args), 2)
            extra.unlink()
            (root / "source" / "go.mod").write_bytes(b"changed")
            self.assertEqual(invoke(args), 2)
            path.write_bytes(b'{"' + PRIVATE.encode() + b'":true}\n')
            self.assertEqual(invoke(["--legacy", "--log", str(path)]), 2)


if __name__ == "__main__":
    unittest.main()
