"""Small, invented Go transcripts. No Go builds or client connections."""
from hashlib import sha256
import json
from pathlib import Path
import runpy
import tempfile
import unittest

HERE = Path(__file__).resolve().parent
S = runpy.run_path(str(HERE / "suite.py"))
R = S["R"]
F = runpy.run_path(str(HERE / "test_review.py"))
PRIVATE = "LOCAL-SENSITIVE-STRING"
TARGET = "windows/amd64"
APP = "internal/app"
STORAGE = "internal/storage"
SECRET_PARENT = "TestLocalSamplePrivate"
CHILD = SECRET_PARENT + "/" + PRIVATE


def fixture(root):
    pin = F["stage_fixture"](root)
    source = root / "source"
    top = S["SAFE"] | {(APP, SECRET_PARENT)}
    declared = {(p, n.split("/")[0]) for p, n in top}
    for pkg in {k[0] for k in declared}:
        file = source / pkg / "fixture_test.go"
        file.parent.mkdir(exist_ok=True, parents=True)
        file.write_bytes("".join("func " + t + "(t *testing.T) {}\n"
                                 for p, t in sorted(declared - {S["MARKER"]}) if p == pkg).encode())
    empty = source / "internal/no_tests/package.go"
    empty.parent.mkdir(parents=True)
    empty.write_bytes(b"package no_tests\n")
    for rel in S["MARKER_FILES"]:
        file = source / rel
        file.parent.mkdir(exist_ok=True, parents=True)
        file.write_bytes((HERE.parents[1] / rel).read_bytes())
    files = tuple(sorted(f.relative_to(source).as_posix() for f in source.rglob("*") if f.is_file()))
    manifest = R["CAPTURE"]["manifest"](source, files)
    pin = sha256(manifest).hexdigest()
    (root / "SOURCE-SHA256SUMS").write_bytes(manifest)
    (root / "capture.json").write_bytes(json.dumps({"base_commit": "a" * 40, "source_sha256": pin, "files": len(files)}).encode())
    return pin


def client_transcript(pin, outcomes=None):
    additional = sorted((pkg.removeprefix("internal/"), test) for pkg, test in S["SAFE"]
                        if pkg in R["TARGET_PACKAGES"])
    return F["transcript"](pin, outcomes, additional)


def transcript(pin, *, race=False, miss="", skipped="", fail="", build=False, no_marker=False, platform_case_passed=False):
    data = client_transcript(pin, {miss: "not_run", skipped: "skip", fail: "fail"})
    cases = S["SAFE"] | {(APP, SECRET_PARENT), (APP, CHILD)}
    others = {p for p, t in cases if p not in R["TARGET_PACKAGES"]}
    events = []

    def event(action, test="", text="", **extra):
        row = {"Time": "2026-01-01T00:00:00Z", "Action": action, "Package": full}
        if test:
            row["Test"] = test
        if text:
            row["Output"] = text + "\n"
        if action in R["END"]:
            row["Elapsed"] = 0
        events.append({**row, **extra})

    def emit(name):
        if name == miss:
            return "not_run"
        event("run", name)
        event("output", name, "=== RUN   " + name)
        if (pkg, name) == S["MARKER"] and not no_marker:
            check = sha256(pin.encode()).hexdigest()
            event("output", name, f"    client_suite_test.go:14: sahara-suite-v1 pin-check={check} target={TARGET} go=go1.27.5 race={str(race).lower()}")
        if (pkg, name) in S["HISTORY"]:
            key = S["HISTORY"][pkg, name]
            digest = S["HISTORICAL_PINS"][key]
            event("output", name, f"    history_test.go:14: confirmed original schema {key.split('_')[0]} binary_sha256={digest}")
        children = [emit(child) for p, child in sorted(cases)
                    if p == pkg and "/" in child and child.rsplit("/", 1)[0] == name]
        state = "fail" if name == fail or "fail" in children else "pass"
        if name == skipped or (pkg, name) in S["ALLOWED_SKIPS"] or (
                not platform_case_passed and (pkg, name) in S["WINDOWS_ALLOWED_SKIPS"]):
            state = "skip"
        event("output", name, PRIVATE)
        event("output", name, f"--- {state.upper()}: {name} (0.00s)")
        event(state, name)
        return state

    for pkg in sorted(others | {"internal/no_tests"}):
        full = R["MODULE"] + pkg
        if build and pkg == STORAGE:
            bad = full + " [" + full + ".test]"
            events.append({"Action": "build-output", "ImportPath": bad, "Output": PRIVATE})
            events.append({"Action": "build-fail", "ImportPath": bad})
            event("start")
            event("output", text="FAIL\t" + full + " [setup failed]", OutputType="frame")
            event("fail", FailedBuild=bad)
            continue
        event("start")
        if pkg == "internal/no_tests":
            event("output", text="?   \t" + full + "\t[no test files]")
            event("skip")
            continue
        states = [emit(test) for p, test in sorted(cases) if p == pkg and "/" not in test]
        result = "fail" if "fail" in states else "pass"
        event("output", text=result.upper())
        event("output", text=("FAIL" if result == "fail" else "ok  ") + "\t" + full + "\t0.000s")
        event(result)
    return data + b"".join(json.dumps(row).encode() + b"\n" for row in events)


class PlatformContractTests(unittest.TestCase):
    def test_explicit_reference_permission_case(self):
        for target in ("windows/amd64", "windows/arm64", "linux/amd64", "linux/arm64", "darwin/amd64", "darwin/arm64"):
            groups, skipped = S["platform_requirements"](target)
            if target.startswith("windows/"):
                self.assertEqual(skipped, S["WINDOWS_ALLOWED_SKIPS"])
                self.assertEqual(len(skipped), 2)
                for group, caseset in S["POSIX_PERMISSION_CASES"].items():
                    self.assertTrue(caseset.isdisjoint(groups[group]))
            else:
                self.assertEqual(skipped, set())
                for group, caseset in S["POSIX_PERMISSION_CASES"].items():
                    self.assertTrue(caseset <= groups[group])
            self.assertIn(("internal/lureproto", "TestStatusTemplateValidation/private_path_and_redirected_ancestors"), groups["status_editor"])


class SuiteTests(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.root = Path(tmp.name)
        self.pin = fixture(self.root)

    def check(self, data=None, *, want_race=False, exit_code=0, **changes):
        path = self.root / ("race-" + PRIVATE + ".jsonl")
        path.write_bytes(data if data is not None else transcript(self.pin, **changes))
        result = S["suite"](self.root, self.pin, TARGET, path, exit_code, want_race)
        raw = json.dumps(result)
        for sensitive in (PRIVATE, str(self.root), SECRET_PARENT):
            self.assertNotIn(sensitive, raw)
        return result

    def test_real_denominators_and_named_exemptions(self):
        for race in (False, True):
            raw = transcript(self.pin, race=race)
            result = self.check(raw, want_race=race)
            self.assertTrue(result["verified"], result["issues"])
            self.assertIs(result["race"], race)
            self.assertEqual(result["counts"]["skip"], 6)
            self.assertEqual(result["counts"]["fail"], 0)
            self.assertEqual(result["unapproved_skips"], 0)
            self.assertEqual(result["skips"], sorted(t for p, t in S["ALLOWED_SKIPS"] | S["WINDOWS_ALLOWED_SKIPS"]))
            self.assertEqual(result["subtests"]["skip"], 2)
            self.assertEqual(result["ran"], sum(result["counts"].values()))
            self.assertEqual(result["ran"], sum(result["top_level"].values()) + sum(result["subtests"].values()))
            self.assertEqual(result["packages"], result["passed_packages"] + 1)
            self.assertEqual(result["skipped_packages"], 1)
            self.assertEqual(result["core"]["clients"]["pass"], 24)
            self.assertEqual(len(result["historical_binaries"]), 13)
            self.assertEqual(result["missing_top_level"], 0)
            self.assertTrue(result["clients"]["verified"])
            expected = R["review"](["--scope", "all", "--log", str(self.root / ("race-" + PRIVATE + ".jsonl")),
                                    "--stage", str(self.root), "--target", TARGET, "--sha256", self.pin, "--exit-code", "0"])
            self.assertEqual(result["clients"], expected)

    def test_race_receipt_and_mismatch(self):
        self.assertIn("wrong_race_mode", self.check(want_race=True)["issues"])
        self.assertIn("wrong_race_mode", self.check(race=True)["issues"])
        self.assertIn("missing_suite_marker", self.check(no_marker=True)["issues"])
        raw = transcript(self.pin)
        for altered in [raw.replace(b"target=windows/amd64 go=go1.27.5 race=", b"target=linux/arm64 go=go1.27.5 race="),
                        raw.replace(b"sahara-suite-v1 pin-check=" + sha256(self.pin.encode()).hexdigest().encode(),
                                    b"sahara-suite-v1 pin-check=" + b"1" * 64)]:
            self.assertIn("suite_binding_mismatch", self.check(altered)["issues"])
        mark = next(line for line in raw.splitlines(keepends=True) if b"sahara-suite-v1" in line)
        self.assertIn("invalid_suite_marker", self.check(raw.replace(mark, mark + mark))["issues"])

    def test_platform_skip_must_be_observed(self):
        for _, name in S["WINDOWS_ALLOWED_SKIPS"]:
            missing = self.check(miss=name)
            self.assertIn("expected_platform_skip_missing", missing["issues"])
            self.assertFalse(missing["verified"])
        passed = self.check(platform_case_passed=True)
        self.assertIn("unexpected_platform_result", passed["issues"])
        self.assertFalse(passed["verified"])

    def test_platform_and_architecture_filter_declared_tests(self):
        source = self.root / "source"

        def declarations(target):
            paths = tuple(sorted(p.relative_to(source).as_posix() for p in source.rglob("*") if p.is_file()))
            manifest = R["CAPTURE"]["manifest"](source, paths)
            (self.root / "SOURCE-SHA256SUMS").write_bytes(manifest)
            tests, _ = S["declarations"](self.root, sha256(manifest).hexdigest(), target, False)
            return {t for p, t in tests if t.startswith("TestFilter")}

        for suffix, tags, name in [
            ("posix", "!windows", "Posix"), ("windows", "", "Windows"),
            ("unix", "linux || darwin", "Unix"), ("linux_kvm", "linux && amd64", "LinuxKVM"),
            ("sdk", "mcpsdk", "SDK"),
            ("linux_amd64", "", "LinuxAMD"), ("arm64", "", "Arm"),
        ]:
            path = source / APP / ("filter_" + suffix + "_test.go")
            text = ("//go:build " + tags + "\n\n" if tags else "") + "package app\nfunc TestFilter" + name + "() {}\n"
            path.write_text(text, encoding="utf-8")
        for target, want in [(TARGET, {"Windows", "SDK"}),
                             ("linux/amd64", {"Posix", "Unix", "LinuxKVM", "LinuxAMD", "SDK"}),
                             ("linux/arm64", {"Posix", "Unix", "Arm", "SDK"}),
                             ("darwin/amd64", {"Posix", "Unix", "SDK"}),
                             ("windows/arm64", {"Windows", "Arm", "SDK"})]:
            self.assertEqual(declarations(target), {"TestFilter" + part for part in want})
        path.write_text("//go:build unreviewed\n\npackage app\n", encoding="utf-8")
        with self.assertRaisesRegex(R["Invalid"], "unreviewed_build_constraint"):
            declarations(TARGET)

    def test_missing_tests_unknown_skips_and_client_parents(self):
        for name in ("TestControlSchemaDowngradeMatrix/schema15", "TestControlWriterLegacyPrograms/schema11",
                     "TestBackupWizardWindowsConsole", "TestSetupMCPExecutable", "TestPersonalBrowser",
                     "TestScenarioEditorBrowser", "TestOrganizationLoginBrowser", "TestDirectoryReviewExecutable",
                     "TestSensorTLSLoopback", "TestSMTPStartTLSSensorLoopback", "TestSMTPStartTLSClient",
                     "TestSMTPStartTLSLimits/restore_session_deadline", "TestMySQLCatalogBounds", "TestAnalyticsCLI",
                     "TestPTYModeParsingAndBounds/atomic_virtual_environment", "TestPTYCanonicalInputAndEcho/closed_output",
                     "TestSSHPTYRealClientInput/word-erase", "TestSSHPTYResizeDuringShell",
                     "TestAnalyticsCLIPathIsolation", "TestAnalyticsRefusesFutureLedgerGap",
                     "TestAnalyticsIntakeRefusals/missing_fingerprint",
                     "TestOfflineReferenceFinalFileCheck/added_link", "TestOfflineReferenceFinalDirectoryCheck/changed_alias",
                     "TestStatusTemplateValidation/private_path_and_redirected_ancestors",
                     "TestAnalyticsIntakeRefusals/segment_changed_after_open/added_link",
                     "TestBehaviorReportUnavailableMetrics"):
            report = self.check(miss=name)
            self.assertIn("core_test_missing", report["issues"], name)
            self.assertFalse(report["verified"])
        missing = self.check(miss=SECRET_PARENT)
        self.assertEqual(missing["missing_top_level"], 1)
        self.assertIn("top_level_missing", missing["issues"])
        raw = transcript(self.pin)
        unexpected = self.check(raw.replace(SECRET_PARENT.encode(), b"TestUnregistered"))
        self.assertIn("undeclared_test", unexpected["issues"])
        for name in ("TestSiteUpgradePreviewBinary", "TestBackupWizardWindowsConsole", CHILD):
            skipped = self.check(skipped=name)
            self.assertEqual(skipped["unapproved_skips"], 1)
            self.assertEqual(skipped["counts"]["skip"], 7)
            self.assertIn("unexpected_test_skip", skipped["issues"])
            self.assertIn("event_line", skipped["diagnostics"][0])
        missing_client = self.check(miss="TestMCPStreamSDK/Node")
        self.assertIn("incomplete_clients", missing_client["issues"])

    def test_historical_program_binding(self):
        raw = transcript(self.pin)
        digest = S["HISTORICAL_PINS"]["19_alt"].encode()
        other = S["HISTORICAL_PINS"]["19"].encode()
        line = next(s for s in raw.splitlines(True) if digest in s)
        for attempt in (raw.replace(line, b""), raw.replace(line, line + line),
                        raw.replace(digest, b"c" * 64, 1), raw.replace(digest, other),
                        raw.replace(digest, b"c" * 64),
                        raw.replace(digest, b"SWAP").replace(other, digest).replace(b"SWAP", other),
                        raw.replace(b"confirmed original schema 18", b"confirmed original schema 17"),
                        raw.replace(S["H"]["PREVIEW22"].encode(), b"9" * 64)):
            self.assertFalse(self.check(attempt)["verified"])

    def test_failed_packages_and_incomplete_logs(self):
        report = self.check(fail=CHILD, exit_code=1)
        self.assertEqual(report["failed_packages"], 1)
        self.assertEqual(report["counts"]["fail"], 2)
        self.assertIn("test_failed", report["issues"])
        self.assertIn("nonzero_go_exit", report["issues"])
        build = self.check(build=True, exit_code=1)
        self.assertIn("build_failed", build["issues"])
        self.assertEqual(build["failed_packages"], 1)
        self.assertEqual(build["counts"]["fail"], 0)
        self.assertGreater(build["missing_top_level"], 0)
        raw = transcript(self.pin)
        for altered in (raw[:-1], raw + raw, raw + b"bad\n", b"\n"):
            report = self.check(altered)
            self.assertFalse(report["verified"])
            self.assertIsNone(report["counts"])
        self.assertFalse(self.check(exit_code=True)["verified"])
        self.assertFalse(self.check(want_race=1)["verified"])


if __name__ == "__main__":
    unittest.main()
