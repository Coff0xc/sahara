#!/usr/bin/env python3
"""Offline audit of the complete Sahara Go source test stream."""
from __future__ import annotations

from collections import Counter
from hashlib import sha256
import json
from pathlib import Path, PurePosixPath
import re
import runpy
import sys

R = runpy.run_path(str(Path(__file__).with_name("review.py")))
H = runpy.run_path(str(Path(__file__).with_name("history.py")))
HISTORICAL_PINS = H["expected_pins"]()
require = R["require"]
FORMAT = "sahara-source-suite-v1"
MARKER = ("internal/model", "TestClientSuiteBuild")
MARKER_FILES = {"internal/model/client_suite" + part + "_test.go" for part in ("", "_plain", "_race")}
ALLOWED_SKIPS = {
    ("internal/app", "TestManagedSiteOutageAcceptance"),
    ("internal/app", "TestSplitSiteOutageAcceptance"),
    ("internal/app", "TestSplitColdRecoveryAcceptance"),
    ("internal/store", "TestSourceRulesLegacyReleaseRefusesKeyringSchema"),
}
# These checks change Unix mode bits. Windows must still run the parents and
# their hard-link siblings, and the explicit POSIX skips must be accounted for.
POSIX_PERMISSION_CASES = {
    "offline_context": {("internal/sourcecontext", "TestOfflineReferenceFinalFileCheck/changed_permissions")},
    "analytics": {("internal/analytics", "TestAnalyticsIntakeRefusals/segment_changed_after_open/changed_permissions")},
}
WINDOWS_ALLOWED_SKIPS = set.union(*POSIX_PERMISSION_CASES.values())


def cases(package, tests):
    return {("internal/" + package, t) for t in tests.split()}


# Keep critical names independent of the candidate's declarations. An omitted
# test file cannot remove its own requirement. Include the literal subtests
# where a parent's pass alone is insufficient evidence.
CORE = {
    "local_cli": {("cmd/sahara", "TestWindowsMenu")} | cases("app", """
        TestHelpTopics TestHelpExecutable TestWizardOriginAndOneUse TestWizardCreateAndRetry TestSetupAndDoctorReadOnly
        TestWizardInstallCommand TestWizardInstallPathScope TestWizardInstallLinks TestWizardInstallPolicy
        TestWizardInstallLateChanges TestWizardInstallIncomplete TestWizardInstallConcurrent TestWizardInstallConfirmation
        TestSetupMCPSelection TestWizardMCPSelection TestSetupMCPExecutable
        TestExistingSiteMenuRequiresExplicitSelection TestPersonalReadOnlyActions
        TestSiteRuntimeLocalExecutable TestSiteRuntimeLocalExecutable/self_test
        TestSiteRuntimeLocalExecutable/verified_local_TLS TestSiteRuntimeLocalExecutable/personal_sample
        TestOperatorCLI TestOperatorOIDCProvisionCLI TestOperatorApprovalDoctor
        TestFleetAdminLocalTLS TestFleetAdminTwentyNodeBatch TestOpsReportCLIOnPairedStore
        TestSupportReportExecutable TestSIEMDeliveryThroughControl
        TestSourceIndicatorsExecutable TestSourceIndicatorsStandaloneOnly
        TestOpsReportCalendarCLI TestOpsReportCalendarOptionConflicts TestOpsReportCalendarStandalone
        TestOpsReportCalendarWALSnapshotAndShutdown TestOpsReportCalendarFollow TestOpsReportCalendarConcurrent
        TestOpsReportCalendarColdLease TestOpsReportCalendarInterruptedPublication
        TestDeviceHandoffScenarioCLI
    """),
    "browser": cases("app", """
        TestScenarioEditorBrowser TestWizardSensorHTTPSBrowser TestWizardInstallBrowser
        TestWizardBrowser TestPersonalBrowser TestPersonalInvestigationBrowser
        TestSupportReportBrowser TestSitesStatusPage TestSitesHistoryPage
        TestBehaviorReportBrowser TestQuarantineReportBrowser TestStatusTemplateEditorBrowser TestCaseComparePage
    """) | cases("control", """
        TestOrganizationLoginBrowser TestQueueReviewBrowser
        TestConsoleViews TestAITrialConsole TestOperatorConsole TestOIDCConsole TestHealthConsole TestEvidenceApprovalConsole
        TestCaseQueueBrowser TestEventSearchAndCaseGraphBrowser TestFleetConsole TestOpsReportConsole
        TestNotificationPolicyBrowser TestScenarioManagementBrowser TestScenarioReviewBrowser
        TestTerminalReplayConsole TestOfflineSourceConsole TestOpsReportCalendarConsole
    """),
    "schema": cases("app", """
        TestControlWriterLegacyPrograms TestControlWriterLegacyPrograms/schema11
        TestControlWriterLegacyPrograms/schema15 TestSiteUpgradePreviewBinary
        TestUpgradeWizardRoundTrip TestUpgradeWizardCancellationAndScope TestUpgradeWizardLateChanges
        TestUpgradeWizardReviewAndRetry TestUpgradeWizardInterruptedPublication
        TestControlUpgradePreviewBinary TestControlUpgradeStandalone TestSiteUpgradePreviousSchema
        TestControlUpgradePreservesBackupOnReconciliationFailure
    """) | cases("store", """
        TestControlSchemaDowngradeMatrix TestControlSchemaDowngradeMatrix/schema11
        TestControlSchemaDowngradeMatrix/schema15 TestControlSchemaDowngradeMatrix/schema22
    """),
    "storage": cases("app", """
        TestStorageSiteReadOnlyWAL TestStorageStatePrivatePathsAndUnknownLimits TestStorageCheckAcrossDomains
        TestStorageRetainVerifiedArchive TestStorageRetainFailureClosesGate TestStorageRetainStandalone
        TestStorageRetainStandaloneFailure TestPrivateDirCreateAndInspect TestPrivateDirRejectsUnsafeTargets
    """) | cases("storage", """
        TestStorageRuntimeDomains TestStorageBudgetAndExpiry TestStoragePressureAndMeasuredQueueChanges
        TestStorageSampleBindingAndTrend TestStorageThresholdValidation TestStorageUnsupportedSchemaAndMissingData
    """),
    "backup": cases("app", """
        TestSiteBackupsExecutable TestSiteBackupsReadOnlyAndLinks TestSiteBackupsChangingInputs
        TestSiteBackupsWorkspaceAndCancellation TestSiteBackupsGroupsAndRecency TestSiteBackupsMixedMaterials
        TestSiteBackupsScopeAndAge TestSiteBackupsBoundaries TestBackupWizardUnavailableSuggestions
        TestSiteBackupsWithdrawChangedPoint TestSiteBackupsDeadlineAndTies
        TestSiteBackupsDirectoryEntryLimit TestSiteBackupsEnvironmentConflict
        TestBackupWizardRoundTrip TestBackupWizardRejectsUnattendedOrUnsafe TestBackupWizardInterruptAndCollision
        TestBackupWizardFolderIdentityAndPermissions TestSiteSnapshotEncryptedRecoveryAndIdentityRollback
        TestSiteSnapshotExcludesActiveSites TestSiteSnapshotRejectsUnexpectedOrUnsafeData
        TestAIJournalCommandsEncryptedRecoveryAndRestart
    """) | cases("backup", """
        TestConcurrentRestorePublishesOnlyOneBackup TestRestoreRejectsWrongAuditKeyWithoutReplacingDestination
        TestRestoreValidatesAuditAndRequiresEmptyDestination
    """),
    "access": cases("app", """
        TestAccessBaselineAuthorizationSettings TestAccessBaselineApprovalsAndOrphan
        TestAccessBaselineManagedRollback TestSiteAccessCheckRecoveredSite TestSiteAccessProofRecovery
    """) | cases("control", """
        TestOperatorRolesAndAudit TestOperatorAuthenticationAndRevocation TestOperatorSessionManagement
        TestEvidenceAccessRequiresSeparateSessionBoundApproval TestEvidenceExpiryAndConcurrentRevocation
        TestStrictEvidencePolicyRequiresNamedUsers TestOpsReportAccessAuditAndFailure
    """),
    "techniques": cases("model", "TestTechniqueMetadataContract") | cases("investigation", """
        TestTechniqueReviewCountsAndRetention TestTechniqueReviewSamplesAndScope
    """) | cases("store", "TestEventSearchTechniqueBindings") | cases("control", "TestEventSearchAuthorizationAuditAndStream"),
    "scenarios": cases("app", "TestScenarioEditorContract") | cases("control", """
        TestScenarioImpactReviewedRollback TestScenarioImpactNodeFootprint TestScenarioImpactLegacyAndInvalidRequests
        TestScenarioCalendarDeviceDST TestScenarioDeviceHandoffAdapters
    """) | cases("store", """
        TestScenarioImpactClockAndStaleSnapshot TestScenarioImpactConcurrentGuardAndSlot
        TestScenarioImpactInventoryProvenance
    """) | cases("engine", "TestDeviceHandoffReadOnlyWorkflow") | cases("scenario", """
        TestDeviceHandoffWindowsAndSnapshots TestDeviceHandoffRequiresIndependentPermissions
        TestDeviceHandoffBudgetAndCalendarCutoff
    """),
    "preflight": cases("app", """
        TestUpdatePreflightSite TestUpdatePreflightOnline TestUpdatePreflightLegacy TestUpdatePreflightInputs
        TestUpdatePreflightMaterialPaths TestUpdatePreflightSpace TestUpdatePreflightPermissions
        TestUpdatePreflightExecutable TestUpdatePreflightSigned
    """),
    "sites": cases("app", """
        TestSitesHistoryCommand TestSitesHistoryBindingAndVersion TestSitesHistoryConcurrent
        TestSitesHistoryTrendsAndGaps TestSitesHistoryCustodyAndBounds TestSitesHistoryCollectorCoverage
    """),
    "case_compare": cases("casework", """
        TestCaseCompareVerifiedChanges TestCaseCompareSameRevision TestCaseCompareRefusals
        TestCaseCompareBusinessCoverage TestCaseCompareVerifier
    """) | cases("app", "TestCaseCompareCommand TestCaseCompareFiles TestCaseCompareExecutable TestCaseComparePage"),
    "status_editor": cases("app", "TestStatusTemplateEditorContract TestStatusTemplateEditorBrowser") | cases("lureproto", """
        TestStatusTemplateValidation TestStatusTemplateValidation/private_path_and_redirected_ancestors
    """),
    "behavior": cases("study", """
        TestBehaviorReporting TestBehaviorCalibration TestBehaviorHeldOut
        TestBehaviorRegistration TestBehaviorIntervalConditions
    """) | cases("app", """
        TestBehaviorExecutable TestBehaviorPrivateFiles TestBehaviorReportBrowser TestBehaviorReportUnavailableMetrics
    """),
    "quarantine": cases("quarantine", """
        TestQuarantineLifecycle TestQuarantineSelectionAndPagination TestQuarantineInputLimitsAndConcurrency
        TestQuarantineRejectsCorruption TestQuarantinePrivateMaterial
    """) | cases("app", """
        TestQuarantineExecutable TestQuarantinePathsAndOutput TestQuarantinePrivateReports TestQuarantineReportBrowser
    """),
    "offline_context": cases("control", """
        TestOfflineSourceBoundToOneRetainedSource TestOfflineSourceApprovalAndAudit
        TestOfflineSourcePinnedIndicatorEvidence TestOfflineSourcePinnedIndicatorEvidence/good
        TestOfflineSourcePinnedIndicatorEvidence/wrong-pin TestOfflineSourcePinnedIndicatorEvidence/unregistered
    """) | cases("sourcecontext", """
        TestSourceIndicatorsObservationAndExpiry TestSourceIndicatorsStrictContract
        TestSourceIndicatorsPrivateReferences
        TestOfflineReferenceFinalFileCheck TestOfflineReferenceFinalFileCheck/added_link
        TestOfflineReferenceFinalDirectoryCheck TestOfflineReferenceFinalDirectoryCheck/changed_alias
    """),
    "notifications": cases("app", """
        TestNotificationFingerprintCLI TestNotificationPreviewCLI
    """) | cases("store", """
        TestNotificationPolicyStrictJSON
    """) | cases("control", """
        TestNotificationHandoffControl TestNotificationMailControl TestNotificationPolicyApprovalAndPrivacy
    """) | cases("notify", """
        TestSignedPersistentRetryIdempotencyAndRetraction TestApprovalDeadLetterReplayRevokeAndNoRedirect
        TestNotificationMailSMTPReceipts TestNotificationHandoffVerifiesEveryReceipt
        TestNotificationSlackMinimalReceiptAndCorrection TestWeComReceipts
    """),
    "organization": cases("app", """
        TestOrganizationOperatorPreflightCLI TestDirectoryReviewHelp TestDirectoryReviewCLI
        TestDirectoryReviewOfflineAndBoundaries TestDirectoryReviewPrivateSource TestDirectoryReviewExecutable
    """) | cases("config", """
        TestOrganizationOperatorConfiguration TestOrganizationOperatorControlOnly
    """) | cases("operator", "TestOrganizationAdministratorGrant") | cases("control", """
        TestQueueReviewAccess TestOrganizationLoginPolicy TestOrganizationLoginDutySeparation TestOrganizationLoginProviderBoundary
    """) | cases("directoryreview", """
        TestDirectoryReviewCoverage TestDirectoryReviewFreshnessAndAuthority TestDirectoryReviewExactContract
    """),
    "sensor_tls": cases("app", """
        TestLoopbackSensorCertificate TestLoopbackSensorProvisionBoundaries TestLoopbackSensorProvisionRollback
        TestSensorTLSInitDefaults TestSensorTLSLoopback TestSensorTLSChainAndRetiredTime
        TestSensorTLSPrivateMaterial TestSensorTLSRejectsBeforeBinding
        TestSiteSensorHTTPSProfile TestSiteSensorHTTPSExecutable TestSiteSensorHTTPSRenewal
        TestSiteSensorHTTPSRenewalScope TestSiteAccessSensorRenewal TestSiteAccessSensorExpiredArchive
        TestSiteAccessSensorRenewalScope TestWizardSensorHTTPSSelection
        TestPilotSensorTLSBinding TestPilotSensorTLSRotationLedger
        TestSupportReportIndependentSensorTLS TestSupportReportTLSFileScope
    """) | cases("config", "TestSensorTLSConfiguration") | cases("httpserver", """
        TestRunTLSMemoryPair TestRunRejectsAmbiguousTLSBeforeListening
    """),
    "service_protocols": cases("lureproto", """
        TestMySQLCatalogResults TestMySQLCatalogBounds TestMySQLCatalogGreeting TestMySQLCatalogConnection
        TestRedisReadOnlyPipeline TestRedisCatalogValues TestRedisCatalogPagesAndBounds TestRedisCatalogConnection
        TestSMTPStartTLSOptIn TestSMTPStartTLSClient TestSMTPStartTLSSequence TestSMTPStartTLSRefusals
        TestSMTPStartTLSLimits TestSMTPStartTLSLimits/restore_session_deadline
        TestSMTPStartTLSFailureAndTimeout TestSMTPStartTLSBufferedBoundary
        TestSMTPStartTLSPauseAndStop
    """) | cases("config", "TestSMTPStartTLSConfig") | cases("app", "TestSMTPStartTLSSensorLoopback"),
    "pty": cases("terminal", """
        TestPTYModeParsingAndBounds TestPTYModeParsingAndBounds/atomic_virtual_environment
        TestPTYCanonicalInputAndEcho TestPTYCanonicalInputAndEcho/word-erase TestPTYCanonicalInputAndEcho/word-erase-utf8
        TestPTYCanonicalInputAndEcho/word-erase-whitespace TestPTYCanonicalInputAndEcho/word-erase-echo
        TestPTYCanonicalInputAndEcho/word-erase-custom TestPTYCanonicalInputAndEcho/word-erase-extended-disabled
        TestPTYCanonicalInputAndEcho/word-erase-raw TestPTYCanonicalInputAndEcho/configured_interrupt_echo
        TestPTYCanonicalInputAndEcho/output_newlines TestPTYCanonicalInputAndEcho/closed_output
        TestPTYRejectsUnboundedOrInvalidInput TestSSHPTYRealClientInput TestSSHPTYRealClientInput/word-erase
        TestSSHPTYResizeDuringShell TestSSHPTYInputLimitClosesOnlyItsChannel TestSSHPTYCancellationWhileWaitingForInput
    """),
    "analytics": cases("analytics", """
        TestAnalyticsIntakeRefusals TestAnalyticsIntakeRefusals/missing_fingerprint
        TestAnalyticsIntakeRefusals/segment_changed_after_open
        TestAnalyticsIntakeRefusals/segment_changed_after_open/added_link
        TestAnalyticsApprovalAndAtomicPage TestAnalyticsEmptyPagesAndLimits
        TestAnalyticsRefusesUnreconciledStore TestAnalyticsRefusesFutureLedgerGap
        TestAnalyticsLocalECSAndQuery TestAnalyticsInterruptedBatchAndReplay
        TestAnalyticsRetentionAndLateArrival TestAnalyticsParallelReaders
    """) | cases("app", "TestAnalyticsCLI TestAnalyticsCLIPathIsolation TestAnalyticsCLIArguments"),
    "clients": {("internal/" + pkg, name) for pkg, name in R["CASES"]},
}
HISTORY = {
    **{("internal/app", "TestControlWriterLegacyPrograms/schema" + k): k for k in H["COMMITS"]},
    **{("internal/store", "TestControlSchemaDowngradeMatrix/schema" + k): k for k in [*H["COMMITS"], "22"]},
}
CORE["schema"].update(HISTORY)
WINDOWS = cases("app", """
    TestBackupWizardWindowsConsole TestBackupWizardWindowsRejectsSharedDirectory
    TestPrivateDirWindowsPermissions TestSiteBackupsWindowsPrivateACL TestUpgradeWizardWindowsConsole
""")
SAFE = set.union(*CORE.values(), WINDOWS, ALLOWED_SKIPS, WINDOWS_ALLOWED_SKIPS, {MARKER})
SAFE_PACKAGES = {p for p, _ in SAFE}


def platform_requirements(target):
    groups = dict(CORE)
    platform_skips = set()
    if target.startswith("windows/"):
        groups["windows"] = WINDOWS
        platform_skips = WINDOWS_ALLOWED_SKIPS
    else:
        for group, caseset in POSIX_PERMISSION_CASES.items():
            groups[group] = groups[group] | caseset
    return groups, platform_skips


def declarations(stage: Path, pin: str, target: str, race: bool):
    """Enumerate the repository's conventional top-level tests without executing Go."""
    manifest = R["read"](stage / "SOURCE-SHA256SUMS", 2 << 20)
    require(sha256(manifest).hexdigest() == pin, "changed_source")
    system, arch = target.split("/")
    tags = {"mcpsdk": True, "!windows": system != "windows",
            "linux && amd64": system == "linux" and arch == "amd64",
            "linux || darwin": system in ("linux", "darwin"), "race": race, "!race": not race}
    top = set()
    marker_files = set()
    for line in manifest.decode("ascii").splitlines():
        digest, path = line.split("  ", 1)
        if not path.endswith("_test.go") or "/testdata/" in path:
            continue
        src = R["read"](stage / "source" / path, R["CAPTURE"]["MAX_FILE"])
        require(sha256(src).hexdigest() == digest, "changed_test_source")
        text = src.decode("utf-8-sig")
        flags = re.findall(r"^//go:build\s+([^\n]+)", text, re.MULTILINE)
        require(len(flags) <= 1 and all(f.strip() in tags for f in flags), "unreviewed_build_constraint")
        if path in MARKER_FILES:
            if path.endswith("_plain_test.go"):
                require(flags and flags[0].strip() == "!race", "unexpected_marker_constraint")
            if path.endswith("_race_test.go"):
                require(flags and flags[0].strip() == "race", "unexpected_marker_constraint")
            marker_files.add(path)
        if flags and not tags[flags[0].strip()]:
            continue
        suffix = re.search(r"(?:_(windows|linux|darwin))?(?:_(arm64|amd64))?_test\.go$", path)
        if suffix and (suffix[1] not in (None, system) or suffix[2] not in (None, arch)):
            continue
        package = PurePosixPath(path).parent.as_posix()
        for test in re.findall(r"^func[ \t]+(Test[A-Z0-9_][a-zA-Z0-9_]*)[ \t]*\(", text, re.MULTILINE):
            if test != "TestMain":
                require((package, test) not in top, "duplicate_source_test")
                top.add((package, test))
    return top, marker_files == MARKER_FILES


def frequencies(states):
    counts = Counter(states)
    return {key: counts[key] for key in ("pass", "fail", "skip")}


def summarize(raw, pin, target, exit_code, race, expected, drivers, top, marker_sources):
    # Keep the client report byte-for-byte equivalent to review.py --scope all.
    clients = R["assess"](raw, scope="all", pin=pin, target=target, exit_code=exit_code,
                          expected=expected, drivers=drivers)
    packages = R["parse"](raw)
    issues = set(clients["issues"])
    details = []
    groups, platform_skips = platform_requirements(target)
    allowed_skips = ALLOWED_SKIPS | platform_skips
    required = set.union(*groups.values(), {MARKER})
    runs = {(pkg, name): test for pkg, p in packages.items() for name, test in p.tests.items()}
    roots = {key for key in runs if "/" not in key[1]}
    by_package = Counter(pkg for pkg, _ in top)

    def issue(code, pkg=None, test=None):
        issues.add(code)
        if len(details) >= 64:
            return
        # Unrecognized names, dynamic subtests and file paths never appear in
        # shared reports. A line number locates the private event for review.
        ref = {"issue": code}
        if pkg in SAFE_PACKAGES:
            ref["component"] = pkg.split("/")[-1]
        if (pkg, test) in SAFE:
            ref["test"] = test
        elif test and (pkg, test.split("/")[0]) in SAFE:
            ref["parent"] = test.split("/")[0]
        if (pkg, test) in runs:
            ref["event_line"] = runs[pkg, test].line
        elif pkg in packages:
            ref["package_line"] = packages[pkg].line
        details.append(ref)

    marker = runs.get(MARKER)
    observed_race = None
    if not marker_sources:
        issue("missing_suite_marker_sources", *MARKER)
    if not marker or marker.state != "pass" or not marker.suite_marker:
        issue("missing_suite_marker", *MARKER)
    else:
        receipt, built_for, go, instrumented = marker.suite_marker
        observed_race = instrumented == "true"
        if receipt != sha256(pin.encode("ascii")).hexdigest() or built_for != target or go != clients["go_version"]:
            issue("suite_binding_mismatch", *MARKER)
        if observed_race != race:
            issue("wrong_race_mode", *MARKER)

    for pkg in sorted(set(packages) ^ expected):
        issue("package_missing" if pkg in expected else "unexpected_package", pkg)
    for pkg, p in packages.items():
        if p.state == "fail":
            issue("build_failed" if p.build_failed else "test_package_failed", pkg)
        elif (p.state == "skip") != (by_package[pkg] == 0):
            issue("unexpected_package_result", pkg)
    skips = []
    for (pkg, test), run in runs.items():
        if run.state == "skip":
            if (pkg, test) in allowed_skips:
                skips.append(test)
            else:
                issue("unexpected_test_skip", pkg, test)
        elif run.state == "fail":
            issue("test_failed", pkg, test)
        elif (pkg, test) in platform_skips:
            issue("unexpected_platform_result", pkg, test)
    for pkg, test in sorted(roots - top):
        issue("undeclared_test", pkg, test)
    for pkg, test in sorted((top | required | allowed_skips) - runs.keys()):
        code = ("core_test_missing" if (pkg, test) in required else
                "expected_platform_skip_missing" if (pkg, test) in platform_skips else "top_level_missing")
        issue(code, pkg, test)
    # Guard explicitly versioned matrix children, even if a parent passes.
    history = {}
    for key, version in HISTORY.items():
        test = runs.get(key)
        if not test or not test.schema_marker:
            issue("missing_schema_marker", *key)
            continue
        schema, binary = test.schema_marker
        if schema != version.split("_")[0] or binary != HISTORICAL_PINS[version]:
            issue("unexpected_historical_binary", *key)
            continue
        history[version] = binary
    if len(set(history.values())) != len(H["COMMITS"]) + 1:
        issues.add("incomplete_or_reused_historical_binaries")
    for key in sorted(runs):
        if key[1].split("/")[0] in ("TestControlSchemaDowngradeMatrix", "TestControlWriterLegacyPrograms") and key not in CORE["schema"]:
            issue("unexpected_schema_case", *key)
    summary = {}
    for group, caseset in groups.items():
        observed = [runs[k].state for k in caseset if k in runs]
        summary[group] = {"required": len(caseset), **frequencies(observed), "not_run": len(caseset) - len(observed)}
        if summary[group]["pass"] != len(caseset):
            issues.add("incomplete_" + group)
    totals = frequencies(r.state for r in runs.values())
    pkg_totals = frequencies(p.state for p in packages.values())
    return {
        "format": FORMAT, "verified": not issues and clients["verified"],
        "evidence": "go_test_source_only", "source_sha256": pin, "log_sha256": clients["log_sha256"],
        "target": target, "go_exit": exit_code, "race": observed_race, "expected_race": race,
        "packages": len(packages), "expected_packages": len(expected), "passed_packages": pkg_totals["pass"],
        "skipped_packages": pkg_totals["skip"], "failed_packages": pkg_totals["fail"],
        "counts": totals, "ran": len(runs), "top_level": frequencies(runs[k].state for k in roots),
        "subtests": frequencies(r.state for k, r in runs.items() if k not in roots),
        "declared_top_level": len(top), "missing_top_level": len(top - roots),
        "missing_required_subtests": sum(k not in runs for k in required if "/" in k[1]),
        "skips": sorted(skips), "unapproved_skips": totals["skip"] - len(skips),
        "historical_binaries": history,
        "core": summary, "clients": clients, "issues": sorted(issues), "diagnostics": details,
    }


def suite(stage: Path, source_sha256: str, target: str, log: Path, exit_code: int, race: bool) -> dict:
    """Review one completed whole-suite transcript. Never run code from the stage."""
    try:
        require(type(race) is bool and target in R["KIT"]["TARGETS"] and type(exit_code) is int and
                0 <= exit_code <= 255 and R["KIT"]["HEX"].fullmatch(source_sha256), "invalid_suite_options")
        raw = R["read"](log, R["MAX_LOG"])
        expected, drivers = R["snapshot"](stage, source_sha256)
        top, markers = declarations(stage, source_sha256, target, race)
        return summarize(raw, source_sha256, target, exit_code, race, expected, drivers, top, markers)
    except Exception as exc:
        # A malformed transcript does not have a trustworthy denominator.
        code = str(exc) if isinstance(exc, R["Invalid"]) else "invalid_or_unreadable_input"
        return {"format": FORMAT, "verified": False, "issues": [code], "diagnostics": [],
                "counts": None, "packages": None, "passed_packages": None, "skipped_packages": None,
                "failed_packages": None, "skips": None, "race": None, "clients": None}


def main(argv):
    parser = R["Options"](description=__doc__, allow_abbrev=False)
    parser.add_argument("--stage", required=True, type=Path)
    parser.add_argument("--sha256", required=True)
    parser.add_argument("--target", required=True)
    parser.add_argument("--log", required=True, type=Path)
    parser.add_argument("--exit-code", required=True, type=int)
    parser.add_argument("--race", choices=("true", "false"), required=True)
    try:
        flags = [x.split("=", 1)[0] for x in argv if x.startswith("--")]
        require(len(flags) == len(set(flags)), "duplicate_flag")
        args = parser.parse_args(argv)
    except R["Invalid"]:
        print(json.dumps({"format": FORMAT, "verified": False, "issues": ["invalid_arguments"]}))
        return 2
    result = suite(args.stage, args.sha256, args.target, args.log, args.exit_code, args.race == "true")
    print(json.dumps(result, sort_keys=True, indent=2))
    return 0 if result["verified"] else 2 if result["counts"] is None else 1


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))
