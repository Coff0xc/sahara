"""Build a local Windows development snapshot and bind results to the exact source tree."""
import argparse
from concurrent.futures import ThreadPoolExecutor
from datetime import datetime, timezone
from hashlib import sha1, sha256
import json
import math
import os
from pathlib import Path
import platform
import re
import runpy
import subprocess

import check_guides as guides
import preview_source as preview

ROOT = preview.ROOT
RELEASE = runpy.run_path(str(ROOT / "scripts/build-release.py"))
# Each numbered capability links to a behavioral check. A passing check only
# attests to its own scope. Pilot and external sign-off remain separate.
CHECKS_V2 = """
WorkflowTimelineTracesRetainedEventsAndSignedProvenance AssociationArchivedTruthAndTiming ReviewTaskArchivedAssociations
SamplingSeparatesRetentionAndQueue FindingsBrowser ReviewTaskArchivedAssociations UnresolvedParentsKeepEventsAndNeverConfirmHandoff
CaseGroupingRechecksBothSnapshotsAndWithdraws FindingsBrowser SummaryRequiresEventBoundUnchangedDecision SummaryBindsCounterevidenceAndConflictingSnapshots
CaseGroupingRechecksBothSnapshotsAndWithdraws EventSearchAndCaseGraphBrowser
SamplingSeparatesRetentionAndQueue FindingsBrowser
LearningReplayWithNormalHoldout LearningBrowser FindingsBrowser
LearningReplayWithNormalHoldout SamplingSeparatesRetentionAndQueue FindingsBrowser ShiftValidationUsesIndependentLocalWindows
ShiftBaselineExcludesNewReleaseAndGaps ShiftValidationUsesIndependentLocalWindows
PurchaseResourceWithdrawal EnterpriseWorkflowRetainsViewsAcrossProtocols SwarmPurchaseReconciliationAndGuard
ScenarioWorkflowCatalogAndPreview ScenarioCalendarZonesAndSnapshots ScenarioManagementBrowser
ProtocolHealthRegisteredLoopback AuthorizedValidationSeparatesMissingAndDiverged SwarmBrowser
AuthorizedValidationSeparatesMissingAndDiverged SwarmPoolEvidenceBinding SwarmBrowser
SwarmBrowser SwarmTrialStateAndRotation
SwarmDeployment SwarmTrialStateAndRotation SwarmPurchaseReconciliationAndGuard
DecoyValueKeepsGenerationsAndEffortSeparate SwarmBrowser
SwarmTrialStateAndRotation SwarmBrowser SwarmPurchaseReconciliationAndGuard
AssistantBrowser
CaseQueueLifecycleAndRoleChecks DutyAndPairedReviewBrowser
ReviewSlotsMigrationAndFeedback AutomationDisablingDuringModelCallDiscardsOldBatch AutomationAssignmentRequiresAppliedReportAndStopsOnRevoke ReviewMergeAndPairedAccounting AutomationBrowser
ReviewSlotsMigrationAndFeedback AutomationModelRankingManualReviewAndFallback ReviewMergeAndPairedAccounting DutyAndPairedReviewBrowser
DefenseRegressionsAPI RegressionInsufficientCoverageAndCounterexample RegressionSelectedDenialDoesNotBorrowAnotherPair
ComparisonStartsEachPolicyAtTheSameCheckpoint ComparisonPreservesHistoricalGapsAndCatchesRegression
DefenseRegressionsAPI RegressionReproducibleAndIndependentlyChecked DefenseFrozenBuildGate RegressionRetainsLegacyCatalog
RegressionReproducibleAndIndependentlyChecked
NormalAITrialRegistrationAndVerifiedPairedScore AITrialConsole LocalSyntheticPlanExecution
TrialAcceptanceInterruptedAndPriced SharedFactReassessment FactReviewBrowser AITrialConsole FactReviewLateEvidenceAndReuse
TrialAcceptanceInterruptedAndPriced AITrialConsole LocalSyntheticPlanExecution OwnedApplicationRegistrationBindsPlan
HoldoutIndependenceAndUnknown AITrialConsole
ProjectedObservationReferences SupplementReceiptAndSeparateRetention ImportReconcileAndRestart ExternalObservationsConsole
IntelTrialRequiresLiveReceiptsAndDifferentReviewer ExternalObservationsConsole
ReviewActivityRequiresOneEventAndProtocol AutomationBrowser AutomationModelRankingManualReviewAndFallback
ReceiverStageReconciliation ExternalObservationsConsole
ForecastNeedsRecentWindowsAndAccountsForCatchUp LiveLoadAndForecastBacktest DutyAndPairedReviewBrowser HealthRetentionStopsAutomaticMaintenance CapacityMetricsReflectFreshRegisteredQueueReports TelemetryReplayCapacityRecoveryAndRetention
SiteAccessCheckRecoveredSite BackupWizardRoundTrip RecoveryDeltaHolesAndRewrites
TelemetrySignedSiteAndRestoredLineage TelemetryTrustBrowser TelemetryTrustDiagnosticsAndClock AnalyticsSignedSitesCLI
PilotMeasuredRecoveryAndTenantCoverage PilotLocalRecoveryDrill PilotMeasureRedactedDailyRecords
TrainingIsolatedReplayAndPreregistration TrainingBrowser
MatchedProductComparison ProductComparisonCLI TrainingIsolatedReplayAndPreregistration TimelineTrialBalancesAndBindsAttempts TrainingBrowser
ReleaseBinding
PilotMeasuredRecoveryAndTenantCoverage PilotHistoricalSplitPlanRemainsReadable PilotBindings PilotLocalRecoveryDrill PilotMeasureCLI PilotMeasureRedactedDailyRecords
""".strip().splitlines()
CHECKS_V3 = CHECKS_V2.copy()
CHECKS_V3[25] += (
    " FactBenchDeterministicPairedReplay FactBenchFrozenFirstDecision FactBenchNoFutureOrTruthLeak"
    " FactBenchWithdrawalAndCorrection FactBenchFreshEvidenceAfterWithdrawal FactHoneypotEvidence"
    " FactBenchmarkTraceParity FactBenchmarkIsolationAndBinding FactBenchmarkBrowser"
    " FactBenchmarkQualityGates FactBenchmarkReplay FactBenchmarkExecutable HelpTopics"
)
CHECKS = CHECKS_V3.copy()
CHECKS[25] += (
    " ConsensusDecisionAndDistribution ConsensusOnlineInvariants ConsensusRegressionChecks ConsensusCurrentMajority"
    " HoldoutInputManifest HoldoutInputIsolationAndCoverage FactBenchmarkLegacy FactBenchmarkSuites FactBenchmarkVersionedReview"
)
CHECKS_V4 = CHECKS.copy()
CHECKS[25] += (
    " CollectionIndependence CrossCheckArbitration CrossCheckPrefixAndNoTie R5PairedIsolation R5SafetyGate"
    " UnseenInputManifest UnseenPoolPrefixAndIsolation UnseenObservationCoverage"
    " FactBenchmarkR5 FactBenchmarkIndependentEvidence"
)
CHECKS_V5 = CHECKS.copy()
CHECKS[25] += (
    " SettlementQuorum SettlementOnlineInvariants R6EvidenceParity R6SharedNonRegression"
    " BlindInputManifest BlindSamplingGrid BlindSourceIsolation FactBenchmarkR6 FactBenchmarkSettledReview"
)
CHECKS_V6 = CHECKS.copy()
CHECKS[25] += (
    " PeerHistoryIsolation CorrelatedSources CredibilityCrossCheck VerifiedOnlineInvariants"
    " LocalReviewBoundaries LocalReviewOnline AuditInputManifest AuditTruthIsolation"
    " AuditSourceIsolation AuditInstallation FactBenchmarkReliabilityBinding FactBenchmarkScreened FactBenchmarkR7"
)
CHECKS_V7 = CHECKS.copy()
CHECKS[25] += (
    " FieldInputManifest FieldTruthIsolation FieldSourceIsolation FieldFamilyKey FieldConditions"
    " SplitReferences SplitConfounds SplitWindow FixedRecovery PairedWarning PairedReliability"
    " AssociationRanking RankedSafety FactBenchmarkSplit FactBenchmarkDual FactBenchmarkR8"
)
PACKAGES = ["./internal/" + p for p in (
    "control engine study llm pilot app defenselab defensereview factbench siemimport workflow"
).split()] + ["./eval/study"]
MODULE_PREFIX = "github.com/Coff0xc/sahara/"
EXTRA_CHECKS = (
    "VerifySnapshotChecksLedgerAndUnrelatedTables AutomationPermissionWatermarkAndRestart AutomationSelectedTaskAndBatchBoundary "
    "ReviewActivityRanksOnlyLocalTasks CaseQueueBrowser ScenarioManagementBrowser "
    "ExternalObservationAPI RetentionPreservesReferencesAndOldLedger RejectUnapprovedAndRawExport "
    "SiteAccessProofRecovery ScenarioImpactReviewedRollback TrialAcceptanceInterruptedAndPriced OperatorRolesAndAudit OperatorConsole HealthConsole"
).split()


def digest(path):
    return sha256(path.read_bytes()).hexdigest()


def write_json(path, data):
    path.write_text(json.dumps(data, ensure_ascii=False, sort_keys=True, indent=2) + "\n", encoding="utf-8")


def required_checks(mapping=CHECKS):
    return {"Test" + name for line in mapping for name in line.split() if name != "ReleaseBinding"} | {
        "Test" + name for name in EXTRA_CHECKS
    }


def required_packages(version):
    # The factbench package entered the local acceptance run in format 3.
    return {MODULE_PREFIX + p[2:] for p in PACKAGES
            if version >= 3 or p != "./internal/factbench"}


def test_owners(source, tests, packages):
    owners = {}
    for package in sorted(packages):
        folder = source / package.removeprefix(MODULE_PREFIX)
        for path in sorted(folder.glob("*_test.go")):
            code = guides.GO_NONCODE.sub(" ", path.read_text(encoding="utf-8-sig"))
            for name in guides.GO_TEST.findall(code):
                if name in tests:
                    if name in owners and owners[name] != package:
                        raise ValueError(f"Ambiguous test package: {name}")
                    owners[name] = package
    if tests != owners.keys():
        raise ValueError(f"Missing required test definitions: {sorted(tests - owners.keys())}")
    return owners


def run_checks(source, output):
    tests = required_checks()
    packages = required_packages(8)
    owners = test_owners(source, tests, packages)
    args = PACKAGES + ["-json", "-run", "^(" + "|".join(sorted(tests)) + ")$"]
    ps = "& ./scripts/test-windows.ps1 -Packages (ConvertFrom-Json -InputObject $env:SAHARA_CHECK_ARGS)"
    log = output / "checks.jsonl"
    env = {**os.environ, "SAHARA_CHECK_ARGS": json.dumps(args), "PYTHONUTF8": "1"}
    env["SAHARA_ACCEPT_SYNTHETIC"] = str(output / "synthetic-trials.json")
    env["SAHARA_ACCEPT_FACT_BENCHMARK"] = str(output / "fact-browser.json")
    env["SAHARA_ACCEPT_FACT_HOLDOUT"] = str(output / "fact-holdout.json")
    env["SAHARA_HOLDOUT_SEED"] = env["SAHARA_FACT_HOLDOUT_SEED"] = str(HOLDOUT_SEED)
    env["SAHARA_HOLDOUT_SHA256"] = HOLDOUT_HASH
    env["SAHARA_ACCEPT_R5_UNSEEN"] = str(output / "r5-unseen-collected.json")
    env["SAHARA_UNSEEN_SEED"] = str(UNSEEN_SEED)
    env["SAHARA_UNSEEN_SHA256"] = UNSEEN_ORIGINAL
    env["SAHARA_UNSEEN_RESERVE_SHA256"] = UNSEEN_RESERVE
    env["SAHARA_ACCEPT_R6_RAW"] = str(output / "r6-blind-raw.json")
    env["SAHARA_ACCEPT_R6_BLIND"] = str(output / "r6-blind-collected.json")
    env["SAHARA_BLIND_SEED"] = str(BLIND_SEED)
    env["SAHARA_BLIND_SHA256"] = BLIND_ORIGINAL
    env["SAHARA_BLIND_RESERVE_SHA256"] = BLIND_RESERVE
    env["SAHARA_ACCEPT_R7_RAW"] = str(output / "r7-audit-raw.json")
    env["SAHARA_ACCEPT_R7_AUDIT"] = str(output / "r7-audit-collected.json")
    env["SAHARA_AUDIT_SEED"] = str(AUDIT_SEED)
    env["SAHARA_AUDIT_SHA256"] = AUDIT_ORIGINAL
    env["SAHARA_AUDIT_RESERVE_SHA256"] = AUDIT_RESERVE
    env["SAHARA_ACCEPT_R8_RAW"] = str(output / "r8-field-raw.json")
    env["SAHARA_ACCEPT_R8_FIELD"] = str(output / "r8-field-collected.json")
    env["SAHARA_FIELD_SEED"] = str(FIELD_SEED)
    env["SAHARA_FIELD_SHA256"], env["SAHARA_FIELD_RESERVE_SHA256"] = FIELD_INPUTS["field"]
    env["SAHARA_TEST_SITE_EXECUTABLE"] = str(output / "sahara.exe")
    env["SAHARA_TEST_SITE_SHA256"] = digest(output / "sahara.exe")
    for key in ("SAHARA_TEST_PUBLIC_INDICATORS", "SAHARA_CAPTURE", "SAHARA_CAPTURE_BENCHMARK"):
        env.pop(key, None)
    with log.open("xb") as out:
        subprocess.run(["pwsh", "-NoProfile", "-Command", ps], env=env, cwd=source, stdout=out, check=True)
    return parse_checks(log, owners, packages)


def parse_checks(log, owners, packages):
    results = {}
    skipped = set()
    started_packages = set()
    passed_packages = set()
    started_tests = set()
    finished_tests = set()
    with log.open(encoding="utf-8-sig") as lines:
        for number, line in enumerate(lines, 1):
            row = json.loads(line)
            action, package, name = row["Action"], row.get("Package"), row.get("Test", "")
            if package not in packages or package in passed_packages:
                raise ValueError(f"Unexpected package event at line {number}")
            if action == "start" and not name and package not in started_packages:
                started_packages.add(package)
                continue
            if package not in started_packages:
                raise ValueError(f"Package event without a start at line {number}")
            if not name:
                if action == "output" and row.get("Output", "").strip().endswith("(cached)"):
                    raise ValueError(f"Cached package result: {package}")
                if action == "pass":
                    if any(p == package for p, _ in started_tests - finished_tests):
                        raise ValueError(f"Package ended with unfinished tests: {package}")
                    passed_packages.add(package)
                elif action != "output":
                    raise ValueError(f"Package did not pass: {package}")
                continue
            test = (package, name)
            root = name.split("/")[0]
            if owners.get(root) != package:
                raise ValueError(f"Unexpected test or package attribution: {name}")
            if action == "run":
                if test in started_tests or (name != root and (package, root) not in started_tests - finished_tests):
                    raise ValueError(f"Duplicate or orphan test start: {name}")
                started_tests.add(test)
            elif action in {"pass", "skip", "fail"}:
                if test not in started_tests - finished_tests:
                    raise ValueError(f"Test ended without a start: {name}")
                finished_tests.add(test)
                if action == "fail":
                    raise ValueError(f"Test failed: {name}")
                if action == "skip":
                    skipped.add(root)
                if name == root:
                    if name in results:
                        raise ValueError(f"Ambiguous test name: {name}")
                    results[name] = {"package": package, "result": action, "at": row["Time"],
                                     "log_line": number, "elapsed_s": row.get("Elapsed", 0)}
            elif action not in {"output", "pause", "cont"}:
                raise ValueError(f"Unexpected test event at line {number}")
    tested_packages = {result["package"] for result in results.values()}
    if passed_packages != packages or tested_packages != packages or started_tests != finished_tests:
        raise ValueError("Missing package results or unfinished tests")
    if owners.keys() != results.keys():
        raise ValueError(f"Missing test results: {sorted(owners.keys() - results.keys())}")
    for key in skipped:
        results[key]["result"] = "skip"
    return results


# The first file must be the actual console download. The other three use the
# packaged program, with separate seeds. Do not pool their repeated templates.
FACT_RUNS = {
    "fact-browser.json": (42, 48),
    "fact-benchmark.json": (42, 200),
    "fact-seed-1.json": (1, 200),
    "fact-seed-max.json": (2147483647, 200),
}


# The holdout input was committed by the independent generator before
# consensus.go was frozen. Preserve the first run before the extra audit.
HOLDOUT_SEED = 198211458
HOLDOUT_HASH = "5388c2c612b39d2ba7048e0f0406b5778fc815cb49f0b9f2c994e7edad348915"
HOLDOUT_FIRST = "f3d9984b020f7d296e9a089377444536d7722648c7528f720b80fa03bd0f9529"
FROZEN = {
    "consensus.go": "e49f7e542151ef4fb94de4c80ada2f8eaf18d1b0e79dccb4270296b6a5a91a6e",
    "holdout.go": "7a2f36f9e67abe3e7259d121ad75b63b679bdfa59291b7d67e1f9b673605be27",
    "board.go": "05ed028fe991c088aba7f9c0b55a20b8091c5dfa3320dc7f74334adc7fa5de96",
    "score.go": "0d110784ea7c620a9310e531afe081c9bc0a823b848b64d08ae6cba1b2cf578b",
}
R3_PINS = {
    "fact-browser.json": "84009ec85a83a5929d3100cfe17930988006a4821bf61472ef67ca7febc2f676",
    "fact-benchmark.json": "f80320d204faee2225b7efe7f728a8d3fe3041860c154059cee17c86613867af",
    "fact-seed-1.json": "9527906377c25790e452a0cac0b235d21b75a8b2ff485aa78afbc68f0b0f7a76",
    "fact-seed-max.json": "eb1e7c00282365dd9aac48a12d3c6b145d981a0f8cbad793795b8e52ea71f800",
}
R4_RUNS = {**FACT_RUNS, "fact-holdout.json": (HOLDOUT_SEED, 200)}
# Original five v2 report digests from the R4 delivery. These are never
# substituted for the v3 replays of either stream.
R4_PINS = {
    "fact-browser.json": "47fa65e299341cc40f4fe7ba559d7a969a1b4c3afa5fc09090d350808c873a29",
    "fact-benchmark.json": "aba01dc9a35465abbd48d82d836e58c3a75a1681ed9763c6101db8f83b97d53a",
    "fact-seed-1.json": "f0482d489d992bbe3ca8c5331abd297098517297c69ebb40811d56c825bea69e",
    "fact-seed-max.json": "2f782276992bdf6024b0d753e713cf1db21c628a4818e3057fda4fc0c1fbcb40",
    "fact-holdout.json": "9ade2dfddb7db93944f04156818a23ad1147a995fe88d85e83198dd28d972809",
}
UNSEEN_SEED = 2050051453
UNSEEN_ORIGINAL = "8b9d50246f3f57c8d1864d0b1060d30ce7bf12efc643f8e68ed685562d1ebfb5"
UNSEEN_RESERVE = "437fe8b10cd189ee2820472c685ae7ca370362f90ee854fcf7de47179a1d97c3"
UNSEEN_FIRST = "46f313e130a7a864e447911b085a8394fc4c7004347f69e879afe02cfd9300ca"
R5_FROZEN = {
    **FROZEN,
    "improvement.go": "85414afb01ea1e31bbd8885cd3bce55375def21cddc15bfbf8e06d650a772e42",
    "current_majority.go": "d12f308b16f47a713d1c02f8ea881af21ebc843fa4e5b39d879f896addb64869",
    "reserve.go": "5e0bf12bcdf77b25d777a3de3dd3454272b32aa92c1581185a9b110113543d7d",
    "collection.go": "1a0a6b107b124eb66fd504839588daeec602b2fd8213a8c22822fce95094e414",
    "crosscheck.go": "95c2c21302a5623c0227455a15525d9d857176c2c2e4551da355db0669fc7389",
    "r5.go": "8b413ac1d9a64ea7dab25ca7176304b830c84e934b3be5792c868f174236d87c",
    "holdout.go": "1c42dfb94c8c179b5503250be2f9d8876c24c8efccd48e6f521395e8cd7c2bc2",
    "run.go": "59de5df36dbfaad66a0dc364ce9d1f02cf3509e5f3967eab24cfcdec10cb45b6",
    "unseen.go": "403856509765c4e9ba229ede3eff08fd28df3712267bd866da334a1b86148f5a",
}
R5_BATCHES = {name[5:-5]: ("original" if name in FACT_RUNS else "holdout", seed, pairs, name)
              for name, (seed, pairs) in R4_RUNS.items()}
R5_BATCHES["unseen"] = ("unseen", UNSEEN_SEED, 200, None)
R5_RUNS = {f"r5-{tag}-{mode}.json": (suite, seed, pairs, mode == "collected")
           for tag, (suite, seed, pairs, _) in R5_BATCHES.items() for mode in ("raw", "collected")}

BLIND_SEED = 1563980032
BLIND_ORIGINAL = "3a0e0f098b134a41e32844082ca01dbfd06c9a0db3eaa7d063b053598a518724"
BLIND_RESERVE = "ebf4d1d5fb0475b8226cdb531691b3860da0cf7d4bf2291fe3d6c668fc51b63b"
BLIND_FIRST = ("4a4898d06686b3e5bfc5ea5e94bf72a817f874d82497a293f0d6b44672bab6be",
               "beb45e50de663b2297fd244473918737bff7241e3e0bacdbb4876f5bc56dac4e")
R6_FROZEN = {
    **R5_FROZEN,
    "r5.go": "bc22881a35d81d2a28cd2b3977857d921a1234e2ddecda9dd6e0f31528b51b08",
    "r6.go": "5487d334d079e41d9109e2b845f03472feb22198adda44e2fce8cc7143f267c7",
    "settling.go": "2328fc87c6e98886c4973414db46c5e2ceb2fbf4a55e6c9aa981d1ef0462f693",
    "types.go": "0692f12ee2f46762e2fc0d8c82325367dfcfe749aaad3058176151b245085c50",
    "blind.go": "5e1c6355a9ab5562957b3d46aee5a554333e7433e7a5e50da4ee93ba878c4d63",
}
R6_BATCHES = {**R5_BATCHES, "blind": ("blind", BLIND_SEED, 200, None)}
R6_RUNS = {f"r6-{tag}-{mode}.json": (suite, seed, pairs, mode == "collected")
           for tag, (suite, seed, pairs, _) in R6_BATCHES.items() for mode in ("raw", "collected")}

AUDIT_SEED = 404069623
AUDIT_ORIGINAL = "973511cc4d638cd82d116fbeaefc42268a7a4f7bfac37c12368b969ee90c2f12"
AUDIT_RESERVE = "ff4b094b4ded27a2a45b8a8f55915f699f3e89d3af5c70e6d49a3c75e4a0c0c0"
AUDIT_INPUTS = {
    "pilot": ("c973c08642d1cb54007602cde4ef81aa15d6e3e9b7f474edc0178dfe16eafcda",
              "0dd00d4599e3a675d8598015afb3f380548d20b11d5a215cd8f1df893748bf8d"),
    "audit": (AUDIT_ORIGINAL, AUDIT_RESERVE),
}
AUDIT_FIRST = {
    (7, "pilot"): ("4d061fe3b34392a5420e6942a38068e7bcdead5346843215e5095b560f0b9dad",
                   "7326c33977b829fa4d735565409d0f1889df1a31601f6c9be6a0483acfd400a1"),
    (8, "audit"): ("7bfb09fd25df6abeb8b552012126a39e33a2a7468db35eae1de82956ba786127",
                   "b1d41d0a840247576d241061598e5be6782d26821efcf882282400392d253e3e"),
}
R7_FROZEN = {
    **R6_FROZEN,
    "r5.go": "51dec54a7182e1621d5e35ca01e3922b6379045d2fdd416db6588c0a161b6489",
    "r6.go": "a0924bd25460012e051a62987aff85fd27e8d25444382ebb254640e67eac23bc",
    "types.go": "3b06217f01d77614f0427ca2924b97f1d2d22e5a4070fed456d80b3f851f806e",
    "reliability.go": "87ef567c15326a8142f798a996a0da67d5db8f43c4c13c230b7b62a52e8dbf68",
    "verified.go": "6c20702b737828093aa5c1b914c4fed741c6568c6ca1615dae9dbd2b2f227867",
    "audit.go": "bd05a072cc8219378ab4047465ea694d0973342d5943e59e909f3ac118ec0ab4",
}
R7_BATCHES = {**R6_BATCHES, "pilot": ("audit", 2061012426, 200, None), "audit": ("audit", AUDIT_SEED, 200, None)}
R7_RUNS = {f"{policy}-{tag}-{mode}.json": (suite, seed, pairs, mode == "collected")
           for tag, (suite, seed, pairs, _) in R7_BATCHES.items() for mode in ("raw", "collected")
           for policy in ("r7a", "r7")}

FIELD_INPUTS = {
    "wave": ("38cf65a5e77ed556d83ed29e5f21266f638719c5dd86b62f91e1d2c4c0f372da",
             "4fa977d6ec57ded64127f78b39b5397ec31b54574ad08687d483b721e15309a3"),
    "replica": ("2ebc02f65032ea9823e8691465c6f84365c8240e0b7d20b8e7735c91986cecb3",
              "7fd6eda9bb7e02d79599fafb9a91f85fe9e30cefd11f376c020c681f327e692e"),
    "field": ("fc42141bd54adb5c01665c062472a8954d34f8682c56c6eab32429f96a029554",
              "4fd76987c49e3f4e2cd82833448a1d7c0650340d7913ef5aba3992341953ce4f"),
    "field-b": ("8397946603b05d9360208e3d9be2a3110addb17eb4f48e15a4c214ce0406f48e",
                "89abae21f97ea8e9051828db81e8afe0d1c880bd3fc57058b0a1c770b28943eb"),
    "field-c": ("1f7ad4420bb3fa40ca0cba49381aad15655f423fbf614fd2a0f09923fbbe16d9",
                "d4d31ded14e180ccafeff8bfd2994552ddc25ffef1ad74a7dcb241e99c3156a9"),
}
R8_FROZEN = {
    **R7_FROZEN,
    "r5.go": "3978a270d0d00545413982619dec018c4355f646ecfa42d7eab540550e4fe3a7",
    "r6.go": "63597e6cb6d21547b1e3cc4e75b9749132626073c9681df7c34f632dcbb7a69a",
    "types.go": "42dcd09cc36e14d43e254e104115e108561d87c129b8244133c7d2ddd2b9b55c",
    "recovery.go": "25e13e44665a687bc5131a41fb937ccd2ec7f3014d41327099cd021eeb470ab4",
    "split.go": "e1e387cae5102fa9b90659a98b1228ae6fc22cfa4cffef11711072b0d13fd45c",
    "rank.go": "082f0d67888b3b5c6e35ac55bd4ad9b0cd9668907993d4836029c6dd481d954a",
    "field.go": "18812f1926fad68f867e8afe6cda01a14bbf67d1821b1aebd8ab53aec21a47a8",
}
FIELD_SEED = 636013717
FIELD_FIRST = {
    (9, "wave"): ("3d5aa9460ab3f717641541e1e8fec9cb4b7bc2949b9ac7241960b33822543edd",
                  "39698a746a838662bd27efffefce1c918f9ff42839649c6b29867ff4349b6ddb"),
    (10, "replica"): ("7086d44ccb478c7650c49a72bd74d86b3101810fcf25dc9ef6aadd89fa5d3bb2",
                    "01667690c793500bbf715cdf3b35dbf936dc45887cbe917510956fbb431f6c08"),
    (11, "field"): ("f1d84b5461d52ed0d941c8f24cea8b2538edc4727ef91a42b39ed59faf88e6d3",
                    "d705268316fa8e00bde646b8047d9ca4bcbd77708d04d4b7dc017ae211b5bfa9"),
    (11, "field-b"): ("829faff81c28716de47e03c9076ba26a624f04eada62f4dbf30bd9a415404a17",
                      "784271a140c4c7174f53ab42df768d01483c2d4300149c389ee4b3d9069d054d"),
    (11, "field-c"): ("0c6e11557e509f732d6796685d959e55462c17ab573bb448754895dc0d73fc5b",
                      "c3726d969d5cedc15d8bccf0839332d8a02487179ef3afaed9dadada2aa5a474"),
}
R8_BATCHES = {**R7_BATCHES, "wave": ("field", 1450202586, 200, None),
              "replica": ("field", 1664318056, 200, None), "field": ("field", FIELD_SEED, 200, None),
              "field-b": ("field", 1557285463, 200, None), "field-c": ("field", 1761699363, 200, None)}
R8_RUNS = {f"{policy}-{tag}-{mode}.json": (suite, seed, pairs, mode == "collected")
           for tag, (suite, seed, pairs, _) in R8_BATCHES.items() for mode in ("raw", "collected")
           for policy in ("r8a", "r8b", "r8")}


def check_original(old, current):
    if (old["baseline"] != current["baseline"] or old["review"] != current["previous"] or
            len(old["cases"]) != len(current["cases"])):
        raise ValueError("R3 comparison totals differ")
    for case, candidate in zip(old["cases"], current["cases"]):
        if any(value != candidate["previous" if k == "review" else k] for k, value in case.items()):
            raise ValueError("R3 input, label, trace or outcome changed")


def run_fact_checks(source, output, program, previous):
    for name, (seed, pairs) in R4_RUNS.items():
        suite = "original" if name in FACT_RUNS else "holdout"
        args = [program, "fact-benchmark", "--seed", str(seed), "--pairs", str(pairs), "--suite", suite,
                "--version", "synthetic-alert-review-v2"]
        path = output / name
        if name not in ("fact-browser.json", "fact-holdout.json"):
            path.write_bytes(subprocess.check_output(args, cwd=source))
        saved = json.loads(path.read_bytes())
        r = saved["report"]
        if saved["report_sha256"] != R4_PINS[name]:
            raise ValueError(f"R4 replay differs from the original archive: {name}")
        if previous and (previous / name).is_file():
            prior = json.loads((previous / name).read_bytes())
            if prior["report"]["version"] == "synthetic-alert-review-v1":
                if name not in R3_PINS or prior["report_sha256"] != R3_PINS[name]:
                    raise ValueError(f"Unexpected R3 archive: {name}")
                legacy = subprocess.check_output([program, "fact-benchmark", "--verify", previous / name,
                                                  "--expect-sha256", R3_PINS[name]], cwd=source)
                check_original(json.loads(legacy)["report"], r)
            elif prior != saved:
                raise ValueError(f"R4 case or verdict changed: {name}")
        verify_args = args + ["--verify", path, "--expect-sha256", saved["report_sha256"]]
        replay = subprocess.check_output(verify_args + ["--max-reused-after-conflict", "0",
                                                       "--max-premature-rate", "0"], cwd=source)
        if json.loads(replay) != saved:
            raise ValueError(f"CLI replay diverged from {name}")
        # Quality failure is a result, not permission to change gates. Check
        # the CLI exit and exact diagnostic output on both views of a tie.
        for strict in (False, True):
            view = r["current_majority"] if strict else r
            extra = ["--require-current-majority"] if strict else []
            for gate, options in (("net", ["--min-net-gain", "0"]), ("all", ["--require-improvement"])):
                def failed(x):
                    return bool(x["improvement_failures"]) if gate == "all" else x["paired"]["gained"] < x["paired"]["lost"]
                expected = int(failed(r) or failed(view))
                proc = subprocess.run(verify_args + options + extra, cwd=source, capture_output=True)
                if proc.returncode != expected or proc.stdout != replay or (expected and options[0].encode() not in proc.stderr):
                    raise ValueError(f"CLI threshold mismatch in {name}, {strict=}, {gate=}")
                print(name, "current majority" if strict else "published", gate, "FAIL" if expected else "PASS", flush=True)
    downloads = {"r5-unseen-collected.json", "r6-blind-raw.json", "r6-blind-collected.json",
                 "r7-audit-raw.json", "r7-audit-collected.json", "r8-field-raw.json", "r8-field-collected.json"}

    def replay(item):
        name, (suite, seed, pairs, collect) = item
        wire_version = {"r5": 3, "r6": 4, "r7a": 5, "r7": 6, "r8a": 7, "r8b": 8, "r8": 9}[name.split("-", 1)[0]]
        args = [program, "fact-benchmark", "--suite", suite, "--seed", str(seed), "--pairs", str(pairs),
                "--version", f"synthetic-alert-review-v{wire_version}"]
        if collect:
            args.append("--collect")
        path = output / name
        if name not in downloads:
            path.write_bytes(subprocess.check_output(args, cwd=source))
        saved = json.loads(path.read_bytes())
        if previous and (previous / name).is_file() and saved != json.loads((previous / name).read_bytes()):
            raise ValueError(f"Historical replay differs: {name}")
        r = saved["report"]
        verify_args = args + ["--verify", path, "--expect-sha256", saved["report_sha256"],
                              "--require-current-majority", "--max-premature-rate", "0",
                              "--max-reused-after-conflict", "0"]
        wire = subprocess.check_output(verify_args, cwd=source)
        if json.loads(wire) != saved:
            raise ValueError(f"CLI and browser replay differ in {name}")
        checks = {"--require-improvement": bool(r["improvement_failures"]),
                  "--require-safety": bool(r["safety_failures"])}
        if wire_version >= 4:
            checks["--require-shared"] = bool(r["shared_failures"])
        net = r["paired"]["gained"] < r["paired"]["lost"]
        for flags, fail in [(["--min-net-gain", "0"], net), *[([k], v) for k, v in checks.items()],
                            (list(checks), any(checks.values()))]:
            proc = subprocess.run(verify_args + flags, cwd=source, capture_output=True)
            if (proc.returncode != int(fail) or proc.stdout != wire or
                    (fail and not any(k.encode() in proc.stderr for k in flags if k.startswith("--")))):
                raise ValueError(f"CLI quality check inconsistent in {name} {flags}")
        print(name, "net", not net, "failed", [k for k, v in checks.items() if v], flush=True)

    # Every gate still runs separately and in combination. Each worker owns
    # one output, and historical archives remain read-only.
    with ThreadPoolExecutor(max_workers=4) as pool:
        list(pool.map(replay, {**R5_RUNS, **R6_RUNS, **R7_RUNS, **R8_RUNS}.items()))
    (output / "FACTS.md").write_bytes(r8_summary(output))


def verify_holdout(folder, raw, report):
    for name, pin in FROZEN.items():
        if digest(folder / "source/internal/factbench" / name) != pin:
            raise ValueError(f"Frozen benchmark input or policy changed: {name}")
    fields = ("id", "scenario", "variant", "truth", "events")
    manifest = {"version": "sahara-alert-evidence-holdout-v1", "seed": report["seed"], "pairs": report["pairs"],
                "cases": [{k: c[k] for k in fields} for c in report["cases"]]}
    if sha256(json.dumps(manifest, separators=(",", ":")).encode()).hexdigest() != HOLDOUT_HASH:
        raise ValueError("Unseen input differs from the precommitted manifest")
    # The only field added after unblinding is the conservative audit. Keep
    # the exact Go wire bytes for floating-point values, timings and proofs.
    initial = raw.split(b'"report":', 1)[1].rsplit(b',"current_majority":', 1)[0] + b"}"
    if sha256(initial).hexdigest() != HOLDOUT_FIRST:
        raise ValueError("Holdout trajectories differ from the first evaluation")


def r4_summary(folder):
    decisions, corrections, gates = [], [], []
    for name, (seed, n) in R4_RUNS.items():
        raw = (folder / name).read_bytes()
        r = json.loads(raw)["report"]
        unseen = name == "fact-holdout.json"
        if (r["seed"], r["pairs"], len(r["cases"]), r["suite"]) != (seed, n, n, "holdout" if unseen else "original"):
            raise ValueError(f"Inconsistent sample in {name}")
        if unseen:
            verify_holdout(folder, raw, r)
        label = f"[{'留出' if unseen else str(seed)} / {n}]({name})"
        current = r["current_majority"]
        direct = r["baseline"]["correct"]
        # Independent upper bound under the unchanged two-source majority.
        # Labels are used only by this post-run evaluation.
        ceiling = 0
        tied = 0
        for case in r["cases"]:
            votes = {}
            for event in case["events"]:
                votes.setdefault(event["origin"], event["signal"])
            right = sum(x == case["truth"] for x in votes.values())
            ceiling += right >= 2 and 2 * right > len(votes)
            last = case["review"]["timeline"][-1]
            if last["normal"] + last["anomaly"] != len(votes):
                raise ValueError("Source counts differ from the timeline")
            held = case["review"]["verdict"] != "unknown" and 2 * right == len(votes)
            if held != last.get("held_tie", False):
                raise ValueError("Unreported terminal tie")
            tied += held
        if tied != r["ties"]["held"] or current["metrics"]["correct"] > ceiling:
            raise ValueError("Inconsistent majority audit")
        for key, title in (("baseline", "首条采纳"), ("previous", "R3"), ("review", "R4 已发布"), ("strict", "R4 当前多数")):
            m = current["metrics"] if key == "strict" else r[key]
            def terminal(c):
                if key != "strict":
                    return c[key]["verdict"]
                return "unknown" if c["review"]["timeline"][-1].get("held_tie") else c["review"]["verdict"]
            correct = sum(terminal(c) == c["truth"] for c in r["cases"])
            unknown = sum(terminal(c) == "unknown" for c in r["cases"])
            missed = sum(c["truth"] == "anomaly" and terminal(c) != "anomaly" for c in r["cases"])
            if (correct, unknown, n - correct - unknown) != (m["correct"], m["abstained"], m["wrong"]):
                raise ValueError(f"Inconsistent terminal counts in {name}")
            decisions.append(f"| {label} | {title} | {correct} ({correct / n:.1%}) | {m['wrong']} | {unknown} "
                             f"| {(n - unknown) / n:.1%} | {m['false_positives']} / {m['normal']} | {missed} / {m['anomaly']} |")
            corrections.append(f"| {label} | {title} | {m['propagated']} | {m['wrong_conclusions']} / {m['conclusions']} "
                               f"| {m['premature']} | {m['reused_after_conflict']} | {m['counter_corrected']} / {m['wrong_with_counter']} "
                               f"| {m['corrected']} / {m['previously_wrong']} |")
        def verdict(value):
            return "通过" if value >= 0 else "未通过"
        for summary, mode, m in [(r, "已发布", r["review"]), (current, "当前多数", current["metrics"])]:
            gain = m["correct"] - direct
            previous = summary["paired_previous"]
            if (gain != summary["paired"]["gained"] - summary["paired"]["lost"] or
                    m["correct"] - r["previous"]["correct"] != previous["gained"] - previous["lost"]):
                raise ValueError("Paired changes do not reconcile")
            status = "、".join(summary["improvement_failures"]) or "通过"
            cap = ceiling if mode == "当前多数" else "—"
            gates.append(f"| {label} | {mode} | {r['ties']['held']} | {gain:+d} | {verdict(gain)} | {cap} "
                         f"| {previous['gained']} / {previous['lost']} | {previous['unknown_to_wrong']} | {status} |")
    rows = ["# R4 蜜罐告警黑板评测", "",
            "同一批到达记录分别交给首条采纳、R3 和 R4。R4 只在至少两个独立来源支持且严格过半时发布或改判。"
            "后续平票不会产生新结论，必须人工复核。已发布口径保留历史判定，当前多数口径把末态平票全部计作未判定。"
            "评估可直接采用的结果时，优先查看当前多数。", "",
            "## 成效门槛", "",
            "| 种子 / 组数 | R4 口径 | 末态保留平票 | 比首条多答对 | 正确数不下降 | 当前多数正确上限 | 对 R3 得 / 失 | 未判转错 | 综合检查未通过项 |",
            "|---|---|---:|---:|---|---:|---:|---:|---|", *gates, "",
            "原门槛要求相对首条采纳的净增益非负，过早结论及冲突后新引用均为零。综合检查还要求比 R3 覆盖率和全样本正确率更高，"
            "错误派生不增加，两项纠正率均不下降且至少一项提高。net_gain 表示净增益为负，correction_gain 表示两项纠正率均无提升。", "",
            "正确上限在回放后用真值独立核算。逐例只保留每个来源首次记录，支持真值的独立来源达到两个且严格过半才可能答对。"
            "若上限低于首条采纳的正确数，仅凭现有证据无法同时满足这两项要求。上限不参与决策。", "",
            "## 终局与覆盖", "",
            "| 种子 / 组数 | 策略 | 正确及全样本占比 | 错误 | 未判定 | 覆盖率 | 误报 / 正常 | 未识别 / 异常 |",
            "|---|---|---:|---:|---:|---:|---:|---:|", *decisions, "",
            "异常未识别包含明确漏报和异常拒判。覆盖提高时需同时核对错误数。", "",
            "## 传播、首判与纠正", "",
            "| 种子 / 组数 | 策略 | 错误派生 | 错误结论 / 全部结论 | 过早 | 冲突后新引用 | 最终纠正 / 首错有反证 | 最终纠正 / 曾错 |",
            "|---|---|---:|---:|---:|---:|---:|---:|", *corrections, "",
            "R4 个案结论引用两份原件，共享派生需要独立第三方佐证且无异议，遇异议立即撤回派生。"
            "冲突后新引用仅计再次发布的结论。少传播不能替代少误判，历史判定也可能有错。", "",
            "## 复现与界限", "",
            "四批原始数据沿用 R3 生成器，含重复模板和同种子的前缀样本，不合并计算。留出批与原始集分别生成。"
            "48 对原始和 200 对留出来自控制台实际下载。全部由同一交付程序复算。", "",
            f"- 留出种子 `{HOLDOUT_SEED}`，冻结输入 SHA-256 `{HOLDOUT_HASH}`。",
            f"- 策略源码 SHA-256 `{FROZEN['consensus.go']}`，评分器沿用 R3。",
            f"- 首次留出报告内层摘要 `{HOLDOUT_FIRST}`。交付报告增加 current_majority 字段，其余逐字节核对。", "",
            "运行 `./sahara.exe fact-benchmark --verify fact-holdout.json --min-net-gain 0 --require-current-majority` "
            "可复查严格门槛。未达标会返回非零退出码并保留报告。详见[说明](source/docs/fact-benchmark.zh-CN.md)。", "",
            "只评价本地合成告警，不能推断 ARTEX、外部模型或生产站点的拦截效果。", ""]
    return "\n".join(rows).encode("utf-8")


def fact_summary(folder):
    rows = [
        "# 蜜罐告警的合成黑板评测",
        "",
        "每组比较直接采纳首条观察与独立来源复核。前 14 组是固定场景，其余改变缺失、到达顺序、噪声或重复情况。"
        "各批含重复模板，不合并计数。这里测量 Sahara 对合成告警的判断，未运行 ARTEX、其他外部模型或现场拦截。",
        "",
        "## 终局与首判",
        "",
        "| 种子 / 组数 | 策略 | 正确 | 错误 | 未判定 | 误报 / 正常 | 未识别 / 异常¹ | 首判正确 | 首判错误 | 从未下结论 | 反证后纠正² |",
        "|---|---|---:|---:|---:|---:|---:|---:|---:|---:|---:|",
    ]
    evidence, gains = [], []
    for name, (seed, pairs) in FACT_RUNS.items():
        data = json.loads((folder / name).read_bytes())["report"]
        cases, paired = data["cases"], data["paired"]
        if (data["seed"], data["pairs"], len(cases), sum(paired.values())) != (seed, pairs, pairs, pairs):
            raise ValueError(f"Inconsistent pairing in {name}")
        group = f"[{seed} / {pairs}]({name})"
        for arm, label in (("baseline", "直接采纳"), ("review", "独立复核")):
            m = data[arm]
            correct = sum(c[arm]["verdict"] == c["truth"] for c in cases)
            unknown = sum(c[arm]["verdict"] == "unknown" for c in cases)
            missed = sum(c["truth"] == "anomaly" and c[arm]["verdict"] != "anomaly" for c in cases)
            if (correct, unknown, pairs - correct - unknown) != (m["correct"], m["abstained"], m["wrong"]) or (
                    m["first_correct"] + m["first_wrong"] + m["no_decision"] != pairs):
                raise ValueError(f"Inconsistent verdict totals in {name}")
            rows.append(f"| {group} | {label} | {correct} | {m['wrong']} | {unknown} | {m['false_positives']} / {m['normal']} "
                        f"| {missed} / {m['anomaly']} | {m['first_correct']} | {m['first_wrong']} | {m['no_decision']} "
                        f"| {m['counter_corrected']} / {m['wrong_with_counter']} |")
            delay = "—" if m["mean_correction_ms"] is None else f"{m['mean_correction_ms']:.1f}"
            evidence.append(f"| {group} | {label} | {m['wrong_facts']} / {m['facts']} | {m['propagated']} "
                            f"| {m['premature']} / {m['conclusions']} | {m['reused_after_conflict']} "
                            f"| {m['corrected']} / {m['previously_wrong']} | {delay} |")
        gain = paired["gained"] - paired["lost"]
        if gain != data["review"]["correct"] - data["baseline"]["correct"]:
            raise ValueError(f"Net gain differs from verdict totals in {name}")
        gains.append(f"| {group} | {paired['gained']} | {paired['lost']} | {paired['wrong_to_unknown']} "
                     f"| {gain:+d} | {100 * gain / pairs:+.1f} | {'通过' if gain >= 0 else '未通过'} |")
    rows += ["", "¹ 未识别包含判为正常和未判定。正确率分母始终是全部组数。", "",
             "² 分母为首判错误且其依赖链后来收到明确反证的组数。分子为其中终局正确的组数。"
             "若首判即停止，就会错过这些纠正。这里仅作离线假设。", "",
             "## 复核相对直接采纳的变化", "",
             "| 种子 / 组数 | 转为正确 | 不再正确 | 错转未判定 | 净增正确 | 全样本正确率变化（百分点） | 正确数不下降 |",
             "|---|---:|---:|---:|---:|---:|---|", *gains, "",
             "交付程序逐批执行 `--min-net-gain 0`。表中未通过表示复核后正确数减少。软件联测核对退出码与实际得失是否一致，不能代替成效达标。", "",
             "## 传播与纠正", "",
             "| 种子 / 组数 | 策略 | 错误事实 / 全部事实 | 错误派生事实 | 过早结论 / 全部结论 | 冲突后复用结论 | 纠正 / 曾判错 | 平均纠正毫秒 |",
             "|---|---|---:|---:|---:|---:|---:|---:|", *evidence, "",
             "过早指支持结论的独立来源不足两个或票数未过半。平均时延从首次判错到最终稳定正确，使用合成事件时钟。"
             "拒判不能计为已纠正。首条观察直接采纳是预设基线，不能据此推算外部智能体的真实行为。", "",
             "48 组文件来自 Chrome 下载。三个 200 组文件由交付程序生成。四份均经同一程序完整重放核对。"
             "在本目录运行 `./sahara.exe fact-benchmark --verify fact-benchmark.json` 可重算主报告。"
             "更多指标和质量门槛见[使用说明](source/docs/fact-benchmark.zh-CN.md)。", ""]
    return "\n".join(rows).encode("utf-8")


def benchmark_pair(folder, tag, suite, seed, n, archive, revision=5):
    prefix = {5: "r5", 6: "r6", 7: "r7a", 8: "r7", 9: "r8a", 10: "r8b", 11: "r8"}[revision]
    raw, run = (json.loads((folder / f"{prefix}-{tag}-{mode}.json").read_bytes()) for mode in ("raw", "collected"))
    if (revision, tag) in AUDIT_FIRST and (raw["report_sha256"], run["report_sha256"]) != AUDIT_FIRST[revision, tag]:
        raise ValueError("Initial reliability runs differ from first evaluation")
    if revision == 5 and tag == "unseen" and run["report_sha256"] != UNSEEN_FIRST:
        raise ValueError("First unseen run changed")
    if (revision, tag) in FIELD_FIRST and (raw["report_sha256"], run["report_sha256"]) != FIELD_FIRST[revision, tag]:
        raise ValueError(f"First field run changed in {revision} {tag}")
    if revision == 6 and tag == "blind" and (raw["report_sha256"], run["report_sha256"]) != BLIND_FIRST:
        raise ValueError("R6 first blind runs changed")
    raw, run = raw["report"], run["report"]
    old = None
    if archive:
        saved = json.loads((folder / archive).read_bytes())
        old = saved["report"]
        if saved["report_sha256"] != R4_PINS[archive] or old["current_majority"]["metrics"] != raw["reference"]:
            raise ValueError("R4 historical reference changed")
    for report, mode in [(raw, False), (run, True)]:
        if (report["version"], report["suite"], report["seed"], report["pairs"], len(report["cases"]),
                report["collect"]) != (f"synthetic-alert-review-v{revision - 2}", suite, seed, n, n, mode):
            raise ValueError("Wrong benchmark replay parameters")
        if (report["current_majority"]["metrics"] != report["review"] or report["ties"]["held"] or
                report["current_majority"]["improvement_failures"] != report["improvement_failures"] or
                report["reference"] != raw["r4"] or report["collection"]["requested"] != int(mode) * n):
            raise ValueError("Benchmark strict audit mismatch")
    original, reserve = [], []
    accepted = rejected = tie_frames = resumes = 0
    for i, (a, b) in enumerate(zip(raw["cases"], run["cases"])):
        key = {k: a[k] for k in ("id", "scenario", "variant", "truth")}
        k = len(a["events"])
        original.append({**key, "events": a["events"]})
        if old:
            prior = old["cases"][i]
            if (any(prior[x] != v for x, v in original[-1].items()) or a["previous"] != prior["previous"]
                    or a["baseline"] != prior["baseline"]):
                raise ValueError("Original R4 inputs or comparison arms differ")
            ref = prior["review"]
            verdict = "unknown" if ref["timeline"][-1].get("held_tie") else ref["verdict"]
            if a["reference_verdict"] != verdict:
                raise ValueError("R4 terminal audit mismatch")
        if (any(b[x] != v for x, v in key.items()) or b["events"][:k] != a["events"] or
                b["collection"]["original_count"] != k or a["collection"]["checks"] or
                a["r4"]["verdict"] != b["reference_verdict"] or
                a["review"]["timeline"][:k] != b["review"]["timeline"][:k]):
            raise ValueError("Benchmark label, prefix or initial decision mismatch")
        pool, receipts = [], []
        origins = {e["origin"] for e in a["events"]}
        proofs = {e["evidence_sha256"] for e in a["events"]}
        for j, c in enumerate(b["collection"]["checks"], k + 1):
            e = {"id": j, **{x: c[x] for x in ("observed_ms", "received_ms", "channel", "origin", "signal")},
                 "evidence_sha256": c["proof_sha256"]}
            pool.append(e)
            if c["status"] == "accepted":
                if c["origin"] in origins or c["proof_sha256"] in proofs or c["event_id"] != k + len(receipts) + 1:
                    raise ValueError("Duplicate or misplaced supplemental vote")
                origins.add(c["origin"])
                proofs.add(c["proof_sha256"])
                receipts.append({**e, "id": c["event_id"]})
                accepted += 1
            else:
                rejected += 1
        reserve.append({**key, "events": pool})
        if receipts != b["events"][k:] or (revision == 5 and len(b["events"]) != len(b["review"]["timeline"])):
            raise ValueError("Collected evidence differs from adjudicated stream")
        seen, votes, extra = set(), {}, []
        for j, (e, f) in enumerate(zip(b["events"], b["review"]["timeline"])):
            if e["evidence_sha256"] not in seen and e["origin"] not in votes:
                votes[e["origin"]] = e["signal"]
                if j >= k:
                    extra.append(e["signal"])
            seen.add(e["evidence_sha256"])
            signal = f["verdict"]
            count = sum(s == signal for s in votes.values())
            if f["anomaly"] != sum(s == "anomaly" for s in votes.values()) or f["normal"] + f["anomaly"] != len(votes):
                raise ValueError("Independent evidence count mismatch")
            if signal != "unknown" and (count < 2 or count * 2 <= len(votes) or
                                        (revision == 5 and extra and extra.count(signal) * 2 <= len(extra))):
                raise ValueError("Benchmark counted a tie or unsupported disposition")
            tie_frames += f["normal"] == f["anomaly"]
            resumes += f["action"] == "resume"
    for rows, kind, field in [(original, "evidence", "original_sha256"), (reserve, "reserve", "reserve_sha256")]:
        manifest = {"version": f"sahara-alert-{kind}-{suite}-v1", "seed": seed, "pairs": n, "cases": rows}
        value = sha256(json.dumps(manifest, separators=(",", ":")).encode()).hexdigest()
        if raw["collection"][field] != value or run["collection"][field] != value:
            raise ValueError(f"Stream commitment failed in {tag} {field}")
        if tag == "unseen" and value != (UNSEEN_ORIGINAL if kind == "evidence" else UNSEEN_RESERVE):
            raise ValueError("Unseen input differs from the two precommitted manifests")
        if tag == "blind" and value != (BLIND_ORIGINAL if kind == "evidence" else BLIND_RESERVE):
            raise ValueError("Blind inputs differ from frozen commitments")
        if tag in AUDIT_INPUTS and value != AUDIT_INPUTS[tag][int(kind == "reserve")]:
            raise ValueError("Audit inputs differ from the committed observations")
        if tag in FIELD_INPUTS and value != FIELD_INPUTS[tag][int(kind == "reserve")]:
            raise ValueError("Field observations differ from the preregistered manifest")
    if (accepted, rejected) != (run["collection"]["admitted"], run["collection"]["rejected"]):
        raise ValueError("R5 collection totals differ")
    return raw, run, tie_frames, resumes


def r5_summary(folder):
    for filename, pin in R5_FROZEN.items():
        if digest(folder / "source/internal/factbench" / filename) != pin:
            raise ValueError(f"Frozen generator, policy or gate changed: {filename}")
    metrics, gates, comparisons, collection, commitments = [], [], [], [], []
    totals = [0, 0, 0, 0, 0]
    for tag, (suite, seed, n, archive) in R5_BATCHES.items():
        raw, run, ties, resumes = benchmark_pair(folder, tag, suite, seed, n, archive)
        label = f"{seed} / {n}"
        link = f"[{label}]({archive})" if archive else label
        for report, key, title in [(raw, "baseline", "首条采纳"), (raw, "previous", "原 R3"),
                                   (raw, "r4", "原严格 R4"), (raw, "review", "原流 R5"),
                                   (run, "previous", "补证 R3"), (run, "r4", "补证严格 R4"),
                                   (run, "review", "补证 R5")]:
            m = report[key]
            correct = wrong = missed = 0
            for c in report["cases"]:
                answer = c[key]["verdict"]
                correct += answer == c["truth"]
                wrong += answer not in (c["truth"], "unknown")
                missed += c["truth"] == "anomaly" and answer != "anomaly"
            if (correct, wrong, n - correct - wrong) != (m["correct"], m["wrong"], m["abstained"]):
                raise ValueError(f"Terminal counts changed for {title} {tag}")
            metrics.append(f"| {label} | {title} | {correct}/{n} ({correct/n:.1%}) | {wrong} | {m['abstained']} | "
                           f"{(correct+wrong)/n:.1%} | {m['false_positives']} / {m['false_negatives']} | "
                           f"{missed}/{m['anomaly']} | {m['counter_corrected']}/{m['wrong_with_counter']} | "
                           f"{m['corrected']}/{m['previously_wrong']} | {m['propagated']} | "
                           f"{m['wrong_conclusions']}/{m['conclusions']} | {m['premature']} / {m['reused_after_conflict']} |")
        for r, mode, title in [(raw, "raw", "原流"), (run, "collected", "补证")]:
            failures, safety = r["improvement_failures"], r["safety_failures"]
            delta = r["review"]["correct"] - r["baseline"]["correct"]
            if delta != r["paired"]["gained"] - r["paired"]["lost"]:
                raise ValueError("Net change and matched results differ")
            if archive:
                totals[0] += not failures and mode == "raw"
                totals[1] += not failures and mode == "collected"
                totals[2] += not safety and mode == "collected"
                totals[3] += not (safety or failures) and mode == "collected"
                totals[4] += delta >= 0 and mode == "collected"
            gates.append(f"| {link} | [{title}](r5-{tag}-{mode}.json) | {delta:+} | "
                         f"{', '.join(failures) or '通过'} | {', '.join(safety) or '通过'} | "
                         f"{'未通过' if failures or safety else '通过'} |")
        eligible = [b for a, b in zip(raw["cases"], run["cases"]) if a["r4"]["metrics"]["wrong_with_counter"]]
        corrected = sum(c["review"]["verdict"] == c["truth"] for c in eligible)
        shared, ref = run["paired_r4"], run["paired_reference"]
        comparisons.append(f"| {label} | {ref['gained']} / {ref['lost']} | {shared['gained']} / {shared['lost']} | "
                           f"{shared['wrong_to_unknown']} / {shared['unknown_to_wrong']} | "
                           f"{corrected}/{len(eligible)} | {ties} / {resumes} |")
        stats = run["collection"]
        collection.append(f"| {label} | {stats['requested']} | {stats['admitted']} / {stats['rejected']} | "
                          f"{stats['unavailable']} | {stats['conflicts']} | {stats['agreed']} / {stats['opposed']} |")
        commitments.append(f"- {label} 原流 `{stats['original_sha256']}`，留存池 `{stats['reserve_sha256']}`。")
    return "\n".join([
        "# R5 合成蜜罐告警复核", "",
        f"旧五批按原综合改善条件，原流 {totals[0]}/5，补证 {totals[1]}/5。补证后净收益非负 {totals[4]}/5，"
        f"新增安全条件 {totals[2]}/5，两组条件同时通过 {totals[3]}/5。新未见集单列在各表末尾。", "",
        "42 / 48 是 42 / 200 的前缀，不能作为独立重复试验相加。旧五批没有独立留存池，"
        "补证来自同一合成业务状态下新模拟的四类记录，包含共因缺失、单源缺失、读错和重投。"
        "未见集的两组材料由另一个生成器预先分配。结果无法证明真实蜜罐和外部系统的防御效果。", "",
        "## 逐批门槛与报告", "",
        "批次链接为 R4 归档。原流与补证链接为 R5 逐例报告。净收益为相对首条采纳的正确数差，要求非负。"
        "综合改善沿用同流 R3 标准。附加安全条件还比较补证前严格 R4，要求误判等不增加，并检查相同输入下的 R4 错误数。"
        "两者都要求两种纠正率不降且至少一项上升。未通过时列出具体原因。", "",
        "| 种子 / 例数 | R5 输入 | 净收益 | 综合改善 | 附加安全 | 同时通过 |",
        "| --- | --- | ---: | --- | --- | --- |", *gates, "",
        "## 全样本口径", "",
        "覆盖率计入正确与误判，正确率以全体样本为分母。R5 每一步的平票均未判，严格 R4 只校正末态。"
        "未识别异常包括拒判的异常。反证纠正以首错后收到针对原依据反证的案例为分母，曾错纠正以所有曾出错案例为分母。"
        "分母为零时该项不可评。错误派生统计共享时的错误，后续撤回不抹掉历史。", "",
        "| 批次 | 组别 | 正确 | 错 | 未判 | 覆盖率 | 误报 / 明确漏报 | 未识别异常 | 反证纠正 | 曾错纠正 | 错误派生 | 错误发布 / 全部 | 过早 / 争议复用 |",
        "| --- | --- | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: |", *metrics, "",
        "## 同一案例的变化", "",
        "前两列比较补证 R5 与两种严格 R4。固定纠正组只看原严格 R4 首错后有反证的那批案例，"
        "统计其中最终被补证 R5 判对的数目，作为诊断，不替代上表的动态分母。"
        "恢复显示沿用原有结论。争议复用为零仅指之后新发布的结论未重用争议依据。", "",
        "| 批次 | 对原 R4 新对 / 失去正确 | 对补证 R4 新对 / 失去正确 | 同流错转未判 / 未判转错 | 固定纠正组 | 平票帧 / 恢复显示 |",
        "| --- | ---: | ---: | ---: | ---: | ---: |", *comparisons, "",
        "## 补证与复验", "",
        "独立性按来源和凭据核对。同一来源可以跨通道重投，独立来源也可能共享通道和环境偏差。", "",
        "| 批次 | 尝试案例 | 采用 / 拒收记录 | 无补证案例 | 补证分歧案例 | 一致佐证 / 一致反对案例 |",
        "| --- | ---: | ---: | ---: | ---: | ---: |", *collection, "",
        "两组输入均从报告重建并校验。先冻结 R5 再揭示新种子，未见集补证报告与首次运行摘要一致。", "",
        *commitments, "", f"未见集首次报告 SHA-256 `{UNSEEN_FIRST}`。", "",
        "```powershell",
        "./sahara.exe fact-benchmark --verify r5-unseen-collected.json --require-current-majority --require-improvement --require-safety --min-net-gain 0 --max-premature-rate 0 --max-reused-after-conflict 0",
        "```", "", "更多定义见 [评测说明](source/docs/fact-benchmark.zh-CN.md)。", ""
    ]).encode("utf-8")


def audit_r6(r, prior):
    if prior:
        for k in ("baseline", "previous", "r4", "reference", "collection"):
            if r[k] != prior[k]:
                raise ValueError(f"Historical {k} changed")
        if r["r5"] != prior["review"]:
            raise ValueError("R5 control changed")
    limits = dict.fromkeys(("correct", "wrong", "single", "ties", "eligible", "settled"), 0)
    closed_correct = shared_errors = shared_fixed = avoided = tie_frames = 0
    for i, c in enumerate(r["cases"]):
        if prior and any(c["r5" if k == "review" else k] != v for k, v in prior["cases"][i].items()):
            raise ValueError("R5 paired case history changed")
        frames = c["review"]["timeline"]
        count = len(c["events"])
        if len(frames) not in (count, count + 1) or frames[-1]["verdict"] != c["review"]["verdict"]:
            raise ValueError("Missing or extraneous R6 timeline frames")
        votes, seen = {}, set()
        for j, f in enumerate(frames):
            if j < count:
                e = c["events"][j]
                if e["id"] != f["event"] or e["received_ms"] != f["at_ms"] or f["action"] == "settle":
                    raise ValueError("Mismatched R6 receipt")
                if e["evidence_sha256"] not in seen:
                    votes.setdefault(e["origin"], e["signal"])
                    seen.add(e["evidence_sha256"])
            else:
                if (f["event"] != 0 or f["action"] != "settle" or f["at_ms"] != frames[j-1]["at_ms"]
                        or frames[j-1]["verdict"] != "unknown" or abs(f["normal"] - f["anomaly"]) != 1):
                    raise ValueError("Invalid non-voting R6 window closure")
                limits["settled"] += 1
                closed_correct += f["verdict"] == c["truth"]
            a = sum(v == "anomaly" for v in votes.values())
            n = len(votes) - a
            winner = "unknown" if n == a or max(n, a) < 2 else ("normal" if n > a else "anomaly")
            if (n, a) != (f["normal"], f["anomaly"]) or f["verdict"] not in ("unknown", winner) or f.get("held_tie"):
                raise ValueError("Receipt count, tie or majority invalid")
            tie_frames += a == n
        if frames[-1]["verdict"] != winner:
            raise ValueError("R6 did not resolve an eligible strict majority")
        if winner == "unknown":
            limits["ties" if a == n else "single"] += 1
        else:
            limits["eligible"] += 1
            limits["correct" if winner == c["truth"] else "wrong"] += 1
        left, right = (c[k]["metrics"]["previously_wrong"] for k in ("r4", "review"))
        shared_errors += left and right
        shared_fixed += left and right and winner == c["truth"]
        avoided += left and not right
    if r["limits"] != limits:
        raise ValueError("R6 maximum support counts differ from reconstructed votes")
    for arm, pair in [("r4", "paired_r4"), ("r5", "paired_r5"), ("previous", "paired_previous"), ("baseline", "paired")]:
        if r["review"]["correct"] - r[arm]["correct"] != r[pair]["gained"] - r[pair]["lost"]:
            raise ValueError(f"Paired comparison differs for {arm}")
    return closed_correct, shared_errors, shared_fixed, avoided, tie_frames


def r6_summary(folder):
    for filename, pin in R6_FROZEN.items():
        if digest(folder / "source/internal/factbench" / filename) != pin:
            raise ValueError(f"Frozen R6 component differs: {filename}")
    gates, metrics, ceilings, cohorts, collection = [], [], [], [], []
    modes = ("raw", "collected")
    totals = {mode: [0, 0, 0, 0, 0] for mode in modes}
    for tag, (suite, seed, n, archive) in R6_BATCHES.items():
        older = benchmark_pair(folder, tag, suite, seed, n, archive)[:2] if tag in R5_BATCHES else (None, None)
        pair = benchmark_pair(folder, tag, suite, seed, n, archive, 6)[:2]
        label = f"{seed}/{n}"
        stats = pair[1]["collection"]
        collection.append(f"| {label} | {stats['admitted']} / {stats['rejected']} | {stats['unavailable']} | "
                          f"{stats['conflicts']} | {pair[1]['review']['correct']-pair[0]['review']['correct']:+} / "
                          f"{pair[1]['review']['wrong']-pair[0]['review']['wrong']:+} |")
        for mode, title, r, prior in zip(modes, ("原流", "补证"), pair, older):
            close_right, common, fixed, avoided, tie_frames = audit_r6(r, prior)
            link = f"[{label} {title}](r6-{tag}-{mode}.json)"
            failures = [r[k + "_failures"] for k in ("improvement", "safety", "shared")]
            delta = r["review"]["correct"] - r["baseline"]["correct"]
            if prior:
                checks = [delta >= 0, *[not group for group in failures], not any(failures)]
                totals[mode] = [x + ok for x, ok in zip(totals[mode], checks)]
            gates.append(f"| {link} | {delta:+} | " + " | ".join(", ".join(g) or "通过" for g in failures) + " |")
            lim = r["limits"]
            ceilings.append(f"| {link} | {r['baseline']['correct']} | {lim['correct']} | {lim['eligible']} | "
                            f"{lim['ties']} / {lim['single']} | {tie_frames} | {lim['settled']} / {close_right} |")
            p = r["paired_r5"]
            cohorts.append(f"| {link} | {p['gained']} / {p['lost']} | {p['unknown_to_wrong']} / {p['wrong_to_unknown']} | "
                           f"{fixed}/{common} | {avoided} |")
            for key, desc in (("previous", "R3"), ("r4", "严格 R4"), ("r5", "R5"), ("review", "R6")):
                m = r[key]
                right = sum(c[key]["verdict"] == c["truth"] for c in r["cases"])
                skip = sum(c[key]["verdict"] == "unknown" for c in r["cases"])
                missed = sum(c["truth"] == "anomaly" and c[key]["verdict"] != "anomaly" for c in r["cases"])
                if (right, n-right-skip, skip) != (m["correct"], m["wrong"], m["abstained"]):
                    raise ValueError(f"Wrong terminal counts in {label} {mode} {key}")
                metrics.append(f"| {label} {title} | {desc} | {right} ({right/n:.1%}) | {m['wrong']} | {skip} | "
                               f"{(n-skip)/n:.1%} | {m['false_positives']} / {m['false_negatives']} | {missed}/{m['anomaly']} | "
                               f"{m['counter_corrected']}/{m['wrong_with_counter']} | {m['corrected']}/{m['previously_wrong']} | "
                               f"{m['wrong_conclusions']}/{m['conclusions']} | {m['propagated']} | "
                               f"{m['premature']} / {m['reused_after_conflict']} |")
    totals_rows = [f"| {title} | " + " | ".join(f"{v}/6" for v in totals[mode]) + " |"
                   for mode, title in zip(modes, ("原流", "补证"))]
    return "\n".join([
        "# R6 合成蜜罐告警复核", "",
        "七批双模式中，R6 的终局正确数和覆盖率均达到现有严格多数规则上限。"
        "恢复判定也会恢复部分错误。未通过完整成效验收，特别是原流综合改善和新盲测的纠正率。", "",
        "## 历史六批", "",
        "| 输入 | 净收益非负 | 综合改善 | 附加安全 | 同流不退步 | 全部通过 |",
        "| --- | ---: | ---: | ---: | ---: | ---: |", *totals_rows, "",
        "42/48 是 42/200 的前缀。两者按原批次保留，不能合计为独立观测。末尾 1563980032/200 是新盲测，不计入历史六批。"
        "所有报告由同一构建生成或经浏览器下载，再由程序校验。程序通过重放检查与策略达到成效门槛分别记录。", "",
        "## 每批原始报告及失败原因", "",
        "净收益为相对首条采纳的正确数差。综合改善对照同流 R3，附加安全对照补证前严格 R4 并限制同流错误。"
        "同流检查额外要求对严格 R4 的两种纠正率、正确率、覆盖率和错误等不退步。原有条件仍分别执行。", "",
        "| 批次 / 输入 | 净收益 | 综合改善 | 附加安全 | 同流不退步 |",
        "| --- | ---: | --- | --- | --- |", *gates, "",
        "## 逐项结果", "",
        "正确率以全体案例为分母。覆盖率计入已判对和已判错的案例。未识别异常包含拒判的异常。反证纠正以首判错误且其后原依据收到反证的案例为分母。"
        "曾错纠正以所有发布过错误结论的案例为分母。无分母不通过。发布按次数计，终局按案例计。", "",
        "| 批次 / 输入 | 组别 | 正确 | 错 | 未判 | 覆盖 | 误报 / 明确漏报 | 未识别异常 | 反证纠正 | 曾错纠正 | 错误发布 / 总发布 | 错误派生 | 过早 / 争议复用 |",
        "| --- | --- | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: |", *metrics, "",
        "## 证据上限及等待成本", "",
        "按来源和凭据独立去重。终局仅允许至少两票支持且严格过半的方向，因此可判数和其中方向正确数分别约束覆盖率和正确率。"
        "若正确上限低于首条采纳，现有输入无法达到净收益非负。上限只在评分时计算。"
        "平票帧一律未判。封窗只在需要决断时记录，时间记为末条回执时刻，没有新增事件或选票。"
        "封窗前这些案例仍待定，真实等待时长需要现场测量。", "",
        "| 批次 / 输入 | 首条正确 | 正确上限 | 可判上限 | 末态平票 / 单源 | 全部平票帧 | 封窗决断 / 其中正确 |",
        "| --- | ---: | ---: | ---: | ---: | ---: | ---: |", *ceilings, "",
        "## 同一证据下的个案变化", "",
        "前两列比较 R6 与 R5。后两列单列 R4 与 R6 均曾出错的案例，以及 R4 曾出错而 R6 未发布错误结论的案例。"
        "没有发生首错的案例不算成纠正。", "",
        "| 批次 / 输入 | 对 R5 新对 / 失对 | 对 R5 未判转错 / 错转未判 | 共同曾错中 R6 终局正确 | R4 曾错而 R6 无错发布 |",
        "| --- | ---: | ---: | ---: | ---: |", *cohorts, "",
        "## 补证效果", "",
        "| 批次 | 接纳 / 拒收记录 | 无可用补证案例 | 补证内部分歧案例 | R6 补证后正确数变化 / 错误数变化 |",
        "| --- | ---: | ---: | ---: | ---: |", *collection, "",
        "旧五批补充记录为 R5 新模拟的四类日志。第六批和本次盲测使用各自独立预分配的原流和留存池。"
        "盲测在规则冻结后揭示种子。未按各批结果调节参数。独立来源仍可能共享环境偏差。"
        "本地仿真不能证明外部环境的实际防御收益。", "",
        f"- 新盲测原始流 `{BLIND_ORIGINAL}`。",
        f"- 预分配留存池 `{BLIND_RESERVE}`。",
        f"- 原流首轮报告 `{BLIND_FIRST[0]}`。",
        f"- 补证首轮报告 `{BLIND_FIRST[1]}`。", "",
        "下列命令复验盲测补证报告。成效未达标时保留输出并返回非零状态。", "",
        "```powershell",
        "./sahara.exe fact-benchmark --verify r6-blind-collected.json --require-current-majority --require-improvement --require-safety --require-shared --min-net-gain 0 --max-premature-rate 0 --max-reused-after-conflict 0",
        "```", "", "更多定义见 [使用说明](source/docs/fact-benchmark.zh-CN.md)。", ""
    ]).encode("utf-8")


def check_quality(r, prior, screened):
    # Reconstruct terminal support directly from observations and the
    # versioned evidence audit. A local decision never bypasses raw quorum.
    if prior:
        for key in ("baseline", "previous", "r4", "r5", "reference", "collection"):
            if prior[key] != r[key]:
                raise ValueError(f"Prior {key} reference differs")
        if r["r6"] != prior["review"]:
            raise ValueError("R6 control changed")
    totals = dict.fromkeys(("assessed", "low", "linked", "quarantined", "withheld"), 0)
    if not screened:
        totals["limited"] = 0
    limits = dict.fromkeys(("correct", "wrong", "single", "ties", "eligible", "settled"), 0)
    linked = set()
    same = old_fixed = fixed = extra = extra_fixed = certified = covered = audit_missed = 0
    for i, c in enumerate(r["cases"]):
        if prior and any(c["r6" if k == "review" else k] != v for k, v in prior["cases"][i].items()):
            raise ValueError("R6 trajectories differ")
        q, arm, events = c["reliability"], c["review"], c["events"]
        if len(events) != len(arm["timeline"]) or arm["verdict"] != arm["timeline"][-1]["verdict"]:
            raise ValueError("R7 must have one frame per input")
        sources, proofs = {}, set()
        for e, f in zip(events, arm["timeline"]):
            if e["evidence_sha256"] not in proofs:
                sources.setdefault(e["origin"], e)
            proofs.add(e["evidence_sha256"])
            a = sum(x["signal"] == "anomaly" for x in sources.values())
            n = len(sources) - a
            winner = "unknown" if a == n or max(a, n) < 2 else ("anomaly" if a > n else "normal")
            if ((f["event"], f["at_ms"], f["anomaly"], f["normal"]) != (e["id"], e["received_ms"], a, n)
                    or f.get("held_tie") or f["verdict"] not in ("unknown", winner)):
                raise ValueError("Invalid R7 voter or publication")
        if winner == "unknown":
            limits["ties" if a == n else "single"] += 1
        else:
            limits["eligible"] += 1
            limits["correct" if winner == c["truth"] else "wrong"] += 1
        if len(q["sources"]) != len(sources):
            raise ValueError("R7 source coverage mismatch")
        groups = {}
        for s, e in zip(q["sources"], sources.values()):
            h, k = s["history"], s["agreed"]
            gap = h - k*2
            significant = gap*gap*10000 > 196*196*h
            if ((s["origin"], s["event_id"]) != (e["origin"], e["id"]) or not 0 <= k <= h <= i
                    or s["weight"] != (10000*(k+1)+(h+2)//2)//(h+2)
                    or s["low"] != (significant and gap > 0)
                    or s.get("trusted") != (None if screened else significant and gap < 0)):
                raise ValueError("Unbound or mis-scored reliability record")
            g = groups.setdefault(s["group"], [set(), 0])
            g[0].add(e["signal"])
            if not s["low"]:
                g[1] = max(g[1], s["weight"])
            totals["assessed"] += 1
            totals["low"] += s["low"]
        for link in q["links"]:
            pair = link["left"], link["right"]
            if not pair[0] < pair[1] or not set(pair) <= sources.keys() or link["history"] > i:
                raise ValueError("Invalid dependency pair")
            linked.add(pair)
        for direction in ("normal", "anomaly"):
            weights = [weight for signals, weight in groups.values() if signals == {direction} and weight]
            if (q[direction+"_groups"], q[direction+"_weight"]) != (len(weights), sum(weights)):
                raise ValueError("Correlated votes were counted twice")
        totals["linked"] += len(q["links"])
        totals["quarantined"] += q["quarantined"]
        totals["withheld"] += q["withheld"]
        local = q.get("limited", False)
        if not screened:
            totals["limited"] += local
        if q["quarantined"] != (winner != "unknown" and arm["verdict"] == "unknown") or (local and arm["verdict"] == "unknown"):
            raise ValueError("Quality hold accounting mismatch")
        if arm["verdict"] != "unknown" and not local:
            other = "normal" if winner == "anomaly" else "anomaly"
            if (q[winner+"_groups"] < 2 or q[winner+"_groups"] <= q[other+"_groups"]
                    or q[winner+"_weight"] <= q[other+"_weight"]):
                raise ValueError("Unconfirmed R7 result labeled as confirmed")
            covered += 1
            certified += arm["verdict"] == c["truth"]
        audit_missed += c["truth"] == "anomaly" and (local or arm["verdict"] != c["truth"])
        left, right = (c[k]["metrics"]["previously_wrong"] for k in ("r6", "review"))
        if left and right:
            same += 1
            old_fixed += c["r6"]["verdict"] == c["truth"]
            fixed += arm["verdict"] == c["truth"]
        if right and not left:
            extra += 1
            extra_fixed += arm["verdict"] == c["truth"]
    if totals != r["reliability"] or limits != r["limits"]:
        raise ValueError("Reliability or quorum totals differ")
    if r["paired_r6"]["gained"] - r["paired_r6"]["lost"] != r["review"]["correct"] - r["r6"]["correct"]:
        raise ValueError("Invalid R6 pairing")
    return len(linked), certified, covered, audit_missed, same, old_fixed, fixed, extra, extra_fixed


def r7_summary(folder, frozen=R7_FROZEN):
    for name, expected in frozen.items():
        if digest(folder / "source/internal/factbench" / name) != expected:
            raise ValueError(f"Frozen R7 inputs or code changed: {name}")
    gates, metrics, quality, cohorts = [], [], [], []
    counts = [[0]*5, [0]*5]
    for tag, (suite, seed, n, archive) in R7_BATCHES.items():
        args = folder, tag, suite, seed, n, archive
        v6 = benchmark_pair(*args, 6)[:2] if tag in R6_BATCHES else (None, None)
        if tag in R6_BATCHES:
            earlier = benchmark_pair(*args, 5)[:2] if tag in R5_BATCHES else (None, None)
            for old, previous in zip(v6, earlier):
                audit_r6(old, previous)
        pilot = benchmark_pair(*args, 7)[:2]
        final = benchmark_pair(*args, 8)[:2]
        for idx, (mode, title) in enumerate((("raw", "原流"), ("collected", "补证"))):
            early, r = pilot[idx], final[idx]
            check_quality(early, v6[idx], True)
            distinct, ok, covered, missed, common, old, fixed, more, corrected = check_quality(r, v6[idx], False)
            for a, b in zip(early["cases"], r["cases"]):
                if any(a[k] != b[k] for k in ("id", "truth", "events", "collection", "r6", "r5", "r4", "previous", "baseline")):
                    raise ValueError("The two policies used different supporting evidence")
            label = f"{seed}/{n} {title}"
            link = f"[{label}](r7-{tag}-{mode}.json)"
            reasons = [r[k+"_failures"] for k in ("improvement", "safety", "shared")]
            net = r["review"]["correct"] - r["baseline"]["correct"]
            if tag in R6_BATCHES:
                status = [net >= 0, *[not g for g in reasons], not any(reasons)]
                counts[idx] = [x + ok for x, ok in zip(counts[idx], status)]
            gates.append(f"| {link} | {net:+} | " + " | ".join(", ".join(g) or "通过" for g in reasons) + " |")
            q = r["reliability"]
            quality.append(f"| {label} | {q['assessed']} / {q['low']} | {q['linked']} / {distinct} | "
                           f"{q['quarantined']} / {q['limited']} / {q['withheld']} | {ok}/{n} | {covered/n:.1%} | {missed} |")
            cohorts.append(f"| {label} | {old}/{common} | {fixed}/{common} | {corrected}/{more} | "
                           f"{r['paired_r6']['lost']} / {r['paired_r6']['wrong_to_unknown']} |")
            for doc, arm, desc in [(r, "r4", "严格 R4"), (r, "r6", "R6"),
                                   (early, "review", f"[初版](r7a-{tag}-{mode}.json)"), (r, "review", "R7")]:
                m = doc[arm]
                right = sum(c[arm]["verdict"] == c["truth"] for c in doc["cases"])
                skip = sum(c[arm]["verdict"] == "unknown" for c in doc["cases"])
                absent = sum(c["truth"] == "anomaly" and c[arm]["verdict"] != "anomaly" for c in doc["cases"])
                if (right, n-right-skip, skip) != (m["correct"], m["wrong"], m["abstained"]):
                    raise ValueError(f"Terminal results differ in {label} {desc}")
                metrics.append(f"| {label} | {desc} | {right} ({right/n:.1%}) | {m['wrong']} | {skip} | {(n-skip)/n:.1%} | "
                               f"{m['false_positives']} / {m['false_negatives']} | {absent}/{m['anomaly']} | "
                               f"{m['counter_corrected']}/{m['wrong_with_counter']} | {m['corrected']}/{m['previously_wrong']} | "
                               f"{m['wrong_conclusions']} / {m['propagated']} | {m['premature']} / {m['reused_after_conflict']} |")
    return "\n".join([
        "# R7 合成蜜罐告警复核", "",
        "原七批以同一证据逐案比较。2061012426 是初版独立评测，404069623 是修订后独立评测。"
        "两次都先冻结策略再揭示种子。初版暴露了同一组有噪声的参照可导致来源相互否决的问题。"
        "保留初版报告及失败结果。修订后重新运行第一批属于回归，第二批单列用于判断泛化。", "",
        "## 原七批验收", "",
        "| 输入 | 净收益非负 | 综合改善 | 附加安全 | 同流不退步 | 全部通过 |",
        "| --- | ---: | ---: | ---: | ---: | ---: |",
        *[f"| {title} | " + " | ".join(f"{x}/7" for x in row) + " |" for title, row in zip(("原流", "补证"), counts)], "",
        "42/48 与 42/200 有前缀重叠，勿合并为独立样本。净收益相对于首条采纳，综合改善对照同流 R3，"
        "附加安全对照未补证严格 R4 并限制同流错误，同流约束对照严格 R4。程序联测通过与成效达标分别统计。", "",
        "| 批次 / 输入 | 净收益 | 综合改善 | 附加安全 | 同流不退步 |",
        "| --- | ---: | --- | --- | --- |", *gates, "",
        "## 终局和历史发布", "",
        "分母为全部案例。明确漏报只记判为正常的异常，未识别异常还包括拒判的异常。反证纠正分母为首错后收到对应反证的案例，"
        "曾错纠正分母为曾经发布过错误结论的案例，分母为零时不可评。原始平票始终未判。"
        "R6 在这些输入上已达到原始多数的正确数上限。保留全部原始多数门槛时，不能把少数方向改判为有效结论。", "",
        "| 批次 / 输入 | 策略 | 正确 | 错误 | 未判 | 覆盖 | 误报 / 明确漏报 | 未识别异常 | 反证纠正 | 曾错纠正 | 错误发布 / 错误派生 | 过早 / 争议复用 |",
        "| --- | --- | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: |", *metrics, "",
        "## 来源质量与交叉核验", "",
        "历史只取此前案例。来源一致率与去除目标后的同伴多数比较，历史关联只表示有共同分歧的迹象。"
        "一个来源对可在多例被计数。仅限本例的判断通过原始严格多数，未通过独立组及权重的全部核验，"
        "禁止共享。下表后三列把这些判断全部视同未知，分母不减少。", "",
        "| 批次 / 输入 | 来源观测 / 低一致 | 关联次数 / 去重来源对 | 质量拒判 / 仅限本例 / 阻止共享 | 核验后正确 | 核验后覆盖 | 核验后未识别 |",
        "| --- | ---: | ---: | ---: | ---: | ---: | ---: |", *quality, "",
        "## 共同错误与新增错误", "",
        "前两列的分母限定为同流 R6 和 R7 都曾出错的案例。第三列只计算 R7 新增的曾错案例。"
        "若纠正增量来自新增错误，不能据此认定原有错误更容易纠正。", "",
        "| 批次 / 输入 | R6 共同曾错纠正 | R7 共同曾错纠正 | 仅 R7 曾错后纠正 | R6 正确转未判 / 错误转未判 |",
        "| --- | ---: | ---: | ---: | ---: |", *cohorts, "",
        "## 归档与边界", "",
        *[f"- {tag} 原流 `{a}`，留存池 `{b}`。" for tag, (a,b) in AUDIT_INPUTS.items()],
        *[f"- {tag} 首次报告摘要，原流 `{a}`，补证 `{b}`。" for (_,tag), (a,b) in AUDIT_FIRST.items()], "",
        "以下命令核对第二次盲测。未达标时保留报告，退出码非零。", "",
        "```powershell",
        "./sahara.exe fact-benchmark --verify r7-audit-collected.json --require-current-majority --require-improvement --require-safety --require-shared --min-net-gain 0 --max-premature-rate 0 --max-reused-after-conflict 0",
        "```", "", "合成材料不能证明生产数据的身份稳定性、来源独立性或外部防御效果。详见[使用说明](source/docs/fact-benchmark.zh-CN.md)。", ""
    ]).encode("utf-8")


def check_recovery(r, raw, former):
    anchors = {"r7": lambda c: c["r7"]["metrics"], "r6": lambda c: c["r6"]["metrics"],
               "raw": lambda c: c["raw_metrics"]}
    for key, get in anchors.items():
        rows = [(get(c), c["review"]["metrics"]) for c in r["cases"]]
        both = [(a, b) for a, b in rows if a["previously_wrong"] and b["previously_wrong"]]
        counter = [(a, b) for a, b in rows if a["wrong_with_counter"] and b["wrong_with_counter"]]
        metric = {"wrong": sum(a["previously_wrong"] for a, _ in rows),
                  "corrected": sum(a["corrected"] for a, _ in rows),
                  "common": len(both), "common_before": sum(a["corrected"] for a, _ in both),
                  "common_after": sum(b["corrected"] for _, b in both),
                  "counter_common": len(counter), "counter_before": sum(a["counter_corrected"] for a, _ in counter),
                  "counter_after": sum(b["counter_corrected"] for _, b in counter),
                  "prevented": sum(a["previously_wrong"] > b["previously_wrong"] for a, b in rows),
                  "prevented_correct": sum(b["correct"] for a, b in rows if a["previously_wrong"] > b["previously_wrong"]),
                  "new_wrong": sum(a["previously_wrong"] < b["previously_wrong"] for a, b in rows),
                  "excluded_corrections": sum(b["corrected"] for a, b in rows if not a["previously_wrong"]),
                  "terminal_wrong": sum(a["wrong"] for a, _ in rows),
                  "rescued": sum(b["correct"] for a, b in rows if a["wrong"]),
                  "regressed": sum(b["wrong"] for a, b in rows if a["correct"]),
                  "unresolved": sum(b["abstained"] for a, b in rows if a["wrong"])}
        if metric != r["recovery"][key]:
            raise ValueError(f"Wrong recovery attribution for {key}")
    for i, c in enumerate(r["cases"]):
        if c["raw_metrics"] != raw["cases"][i]["review"]["metrics"]:
            raise ValueError("Raw arm differed from a separate replay")
        if former:
            prev = former["cases"][i]
            aliases = {"review": "r7", "reliability": "r7_reliability"}
            if any(c[aliases.get(k, k)] != v for k, v in prev.items()):
                raise ValueError("R7 replay or evidence changed")
        arm, events = c["review"], c["events"]
        frames = arm["timeline"]
        if not len(events) <= len(frames) <= len(events)+1 or frames[-1]["verdict"] != arm["verdict"]:
            raise ValueError("Incomplete receipt history")
        sources, proofs = {}, set()
        for j, frame in enumerate(frames):
            if j < len(events):
                e = events[j]
                if frame["event"] != e["id"] or e["received_ms"] != frame["at_ms"]:
                    raise ValueError("Mismatched event clock")
                proof = e["evidence_sha256"].lower()
                if proof not in proofs:
                    sources.setdefault(e["origin"], e["signal"])
                proofs.add(proof)
            elif frame["event"] or frame["action"] != "settle" or frame["at_ms"] != frames[j-1]["at_ms"]:
                raise ValueError("Invalid non-voting close")
            a = sum(v == "anomaly" for v in sources.values())
            n = len(sources) - a
            if (a, n) != (frame["anomaly"], frame["normal"]):
                raise ValueError("Inflated vote count")
            if frame["verdict"] != "unknown":
                if max(a, n) < 2 or a == n or (a > n) != (frame["verdict"] == "anomaly"):
                    raise ValueError("Insufficient votes at release")
        votes = [s["evidence_sha256"] for s in arm["trace"]["steps"] if s["kind"] == "support"]
        if len(votes) != len(set(votes)) or not set(votes) <= proofs:
            raise ValueError("Reused or absent support")
    for key, audit in (("review", "reliability"), ("r7", "r7_reliability")):
        count = loss = eligible = errors = 0
        for c in r["cases"]:
            for x in c[audit]["sources"]:
                wrong = c["events"][x["event_id"]-1]["signal"] != c["truth"]
                count += 1
                loss += (x["weight"] - 10000 * int(not wrong))**2
                eligible += x["trusted"]
                errors += int(x["trusted"] and wrong)
        cal = r["calibration"][key]
        if (count, eligible, errors, loss / (count * 10**8)) != (
                cal["assessed"], cal["trusted"], cal["trusted_wrong"], cal["brier"]):
            raise ValueError("Calibration does not match source observations")


def r8_summary(folder):
    # Re-run the earlier evidence audits using this snapshot's pinned source.
    r7_summary(folder, R8_FROZEN)
    metrics, conditions, cohorts, quality, links = [], [], [], [], []
    reports = {}
    keys = ("improvement", "safety", "shared")

    def row(*values):
        return "|" + "|".join(map(str, values)) + "|"

    def gates(r):
        return [not r[k+"_failures"] for k in keys]

    def miss(r, arm):
        return sum(c["truth"] == "anomaly" and c[arm]["verdict"] != "anomaly" for c in r["cases"])

    for tag, (suite, seed, n, archive) in R8_BATCHES.items():
        args = folder, tag, suite, seed, n, archive
        prior = benchmark_pair(*args, 8)[:2] if tag in R7_BATCHES else (None, None)
        versions = [benchmark_pair(*args, revision)[:2] for revision in (9, 10, 11)]
        reports[tag] = versions[-1]
        for idx, mode in enumerate(("raw", "collected")):
            title = "补证" if idx else "原流"
            label = f"{tag} · {title}"
            r = versions[-1][idx]
            for prefix, pair in zip(("r8a", "r8b", "r8"), versions):
                v = pair[idx]
                check_recovery(v, pair[0], prior[idx])
                if any(v[k] != r[k] for k in ("collection", "r7", "reference", "r4", "r6", "baseline", "previous")):
                    raise ValueError("Comparison arms changed between trials")
                for c, other in zip(v["cases"], r["cases"]):
                    if any(c[k] != other[k] for k in ("id", "truth", "events", "collection", "r7", "r7_reliability")):
                        raise ValueError("Inputs or R7 trace changed")
                path = f"{prefix}-{tag}-{mode}.json"
                failed = [", ".join(v[k+"_failures"]) or "通过" for k in keys]
                conditions.append(row(f"[{label} · {prefix}]({path})", *failed, "通过" if all(gates(v)) else "未通过"))
            for name, control in (("R7", "r7"), ("R6", "r6"), ("R8 原流", "raw")):
                c = r["recovery"][control]
                if idx or control != "raw":
                    cohorts.append(row(label, name, f"{c['common_before']}→{c['common_after']} / {c['common']}",
                                       f"{c['counter_before']}→{c['counter_after']} / {c['counter_common']}",
                                       c["prevented"], c["prevented_correct"], c["new_wrong"], c["excluded_corrections"],
                                       c["terminal_wrong"], c["rescued"], c["unresolved"], c["regressed"]))
            for name, arm in (("R7", "r7"), ("R8", "review")):
                m, q = r[arm], r["calibration"][arm]
                metrics.append(row(label, name, seed, f"{m['correct']}/{n}", m["wrong"], m["abstained"],
                                   f"{100*m['coverage']:.1f}%", m["false_positives"], m["false_negatives"], miss(r, arm),
                                   m["propagated"], f"{m['corrected']}/{m['previously_wrong']}",
                                   f"{m['counter_corrected']}/{m['wrong_with_counter']}"))
                actual = q["known_pairs"]
                quality.append(row(label, name, f"{q['brier']:.6f}", f"{q['trusted_wrong']}/{q['trusted']}",
                                   f"{q['low_correct']}/{q['low']}", q["links"], q["joint_wrong"],
                                   q["matched"] if actual else "—", q["family_pairs"] if actual else "—"))
                if name == "R8":
                    links.append(row(label, q["warnings"], q["warning_joint_wrong"], q["warning_matches"] if actual else "—",
                                     q["ranked"], q["ranked_joint_wrong"], q["ranked_matches"] if actual else "—"))

    totals, outcomes = [], []
    for name, tags in (("原七批", list(R6_BATCHES)), ("原九批", list(R7_BATCHES)),
                       ("前两轮新增", ["wave", "replica"]), ("最终未见", ["field", "field-b", "field-c"]),
                       ("全部", list(R8_BATCHES))):
        for idx in range(2):
            rs = [reports[t][idx] for t in tags]
            checks = [gates(r) for r in rs]
            totals.append(row(name, "补证" if idx else "原流", *(sum(x) for x in zip(*checks)),
                              f"{sum(all(x) for x in checks)}/{len(rs)}"))
        if name not in ("原九批", "最终未见"):
            continue
        group = [reports[t][1] for t in tags if t != "browser"]
        for arm in ("r7", "review"):
            outcomes.append(row(name, "R7" if arm == "r7" else "R8",
                                *(sum(r[arm][k] for r in group) for k in ("cases", "correct", "wrong", "abstained",
                                                                         "false_positives", "false_negatives", "propagated")),
                                sum(miss(r, arm) for r in group)))
    pre = reports["browser"]
    for a, b in zip(pre, reports["benchmark"]):
        if a["cases"] != b["cases"][:a["pairs"]]:
            raise ValueError("Browser run is not an exact prefix")
    return ("\n".join([
        "# R8 · 被动蜜罐告警复核", "",
        "本地合成回放。原九批含同种子 48 例与 200 例。按批计门槛，合并例数时剔除 48 例前缀。",
        "wave、replica 分别是初版和二版的首次未见样本。最终冻结后一次公开 field、field-b、field-c 三批。前两批未计入最终盲测。",
        "每个版本都运行全部输入。r8a、r8b、r8 对应 v7、v8、v9，保留旧版 67 份归档。各链接含完整时间线、原始证据和分支。",
        "源码采用经核对的 R7 快照加本轮改动，具体清单见 CHANGESET.json。程序与报告未签名，不能证明生产防御效果。", "",
        "## 最终版逐批验收", "", "|范围|模式|综合改善|安全|同流|全部通过|", "|---|---|---:|---:|---:|---:|", *totals, "",
        "## 等证据补证后比较", "", "|范围|版本|例数|正确|错误|拒判|误报|漏报|错误传播|未识别异常含拒判|",
        "|---|---|---:|---:|---:|---:|---:|---:|---:|---:|", *outcomes, "",
        "最终三批较 R7 新增的正确结果来自拒判转对。与 R6 比较时，还需查看候选新增的错误历史，不能据总体纠正数推断真实提升。",
        "严格口径要求至少两个独立来源且当前票数严格领先，封窗不产生票。严格 R4 达到可判上限时，拦截多数票误判会损失覆盖率。",
        "综合改善对照同流 R3，安全对照原流严格 R4 并限制同流错误，同流门槛对照相同回执的严格 R4。原始门槛均保留。", "",
        "## 逐批结果", "", "|批次|版本|种子|正确|错误|拒判|覆盖|误报|漏报|未识别异常|错误传播|纠正/曾错|反证纠正/首错有反证|",
        "|---|---|---:|---:|---:|---:|---:|---:|---:|---:|---:|---:|---:|", *metrics, "",
        "## 固定错例与终局转移", "",
        "箭头只比较双方都曾错的同一组，反证列还要求双方首错且有路径反证。避免出错、仅候选出错后又纠正的记录都不计入。错转拒单列。",
        "|批次|参照|共同纠正|共同反证纠正|避免曾错|其中终对|新增曾错|排除纠正|参照终错|错转对|错转拒|对转错|",
        "|---|---|---:|---:|---:|---:|---:|---:|---:|---:|---:|---:|", *cohorts, "",
        "## 来源校准", "",
        "Brier 越低越好，比较观测权重与事后观测正确性。同组命中按来源对共现次数计，只有 audit 和 field 具备分组真值。零分母无法评价。",
        "|批次|版本|Brier|可信中错误|低分中正确|合并链接|其中共同错|其中同组|同组共现|",
        "|---|---|---:|---:|---:|---:|---:|---:|---:|", *quality, "",
        "单项警示和排名都只影响下游共享。两类记录可以重叠。互为最强的来源可能共用上游，但同组不代表当次共同出错。",
        "|批次|单项警示|其中共同错|其中同组|互为最强|其中共同错|其中同组|", "|---|---:|---:|---:|---:|---:|---:|", *links, "",
        "## 原始报告与失败条目", "", "|批次及版本|综合改善|安全|同流|全部|", "|---|---|---|---|---|", *conditions, "",
        "复验示例", "", "```powershell",
        "./sahara.exe fact-benchmark --verify r8-field-collected.json --require-current-majority --require-improvement --require-safety --require-shared",
        "```", "", "仍需在独立站点用已授权的脱敏标注验证来源分组、共因故障、时序漂移、误报和漏报，并复核真实留存池覆盖及延迟。", "",
    ])).encode("utf-8")


def validate_runtime_result(name, data, version, candidate):
    if name == "self-test":
        steps = data["steps"]
        ids = {step["id"] for step in steps}
        required = {"workspace", "ports", "setup", "doctor", "ready", "http", "stop", "persist",
                    "snapshot", "restore", "cleanup"}
        if (data["format"] != "sahara-self-test-v1" or data["passed"] is not True
                or data["version"] != version["version"] or data["control_schema"] != version["control_schema"]
                or data["platform"] != "windows/amd64" or data["temporary_state"] != "removed"
                or len(ids) != len(steps) or not required <= ids or any(s["state"] != "pass" for s in steps)
                or not nonnegative_int(data["elapsed_ms"]) or not all(nonnegative_int(s["elapsed_ms"]) for s in steps)
                or not positive_int(data["roles_ready"]) or data["roles_ready"] != 3 or data["http_status"] != 200
                or not positive_int(data["snapshot_files"]) or not positive_int(data["verified_events"])
                or not positive_int(data["restored_events"]) or data["restored_events"] != data["verified_events"]
                or data["siem_stream_renewed"] is not True):
            raise ValueError("Isolated site verification failed")
    elif name in {"drill-backup", "drill-replica"}:
        drill = data["drill"]
        isolation = data["policy_isolation"]
        if (data["candidate_sha256"] != candidate or data["version"] != version["version"]
                or data["schema"] != version["control_schema"] or data["recovery_mode"] != name[6:]
                or data["scope"] != "synthetic_local_two_control_stores" or data["release_approved"] is not False
                or data["concurrent_writers"] != 4 or data["requested_writes"] != 128
                or not nonnegative_int(data["write_conflicts"]) or data["write_conflicts"] != 0
                or drill["acknowledged"] != 128 or drill["recovered_acknowledged"] != drill["acknowledged"]
                or drill["rollback"] != "pass" or not nonnegative_int(data["acknowledged_loss"])
                or data["acknowledged_loss"] != 0 or data["issues"] != []
                or not positive_int(data["write_ns"]) or not nonnegative_int(data["writer_wait_ns"])
                or not nonnegative_int(data["write_p95_us"]) or not nonnegative_int(drill["recovery_ms"])
                or not finite_number(data["writes_per_second"])
                or not math.isclose(data["writes_per_second"], drill["acknowledged"] * 1e9 / data["write_ns"], rel_tol=1e-12)
                # The frozen local command never enabled optional throughput or RTO gates.
                or not nonnegative_int(data["min_writes_per_second"]) or data["min_writes_per_second"] != 0
                or not nonnegative_int(data["max_recovery_ms"]) or data["max_recovery_ms"] != 0
                or len(isolation) != 2 or {(r["from"], r["to"]) for r in isolation} != {(0, 1), (1, 0)}
                or any(not positive_int(r["decisions"]) or not nonnegative_int(r["unauthorized_allows"])
                       or r["unauthorized_allows"] != 0 for r in isolation)):
            raise ValueError(f"Recovery drill failed: {name}")


def nonnegative_int(value):
    return type(value) is int and value >= 0


def positive_int(value):
    return nonnegative_int(value) and value > 0


def finite_number(value):
    return type(value) is int or (type(value) is float and math.isfinite(value))


def canonical_digest(value):
    return sha256(json.dumps(value, sort_keys=True, ensure_ascii=False, allow_nan=False,
                             separators=(",", ":")).encode("utf-8")).hexdigest()


def synthetic_fixture_contract(source):
    # Format 8 and its predecessors use this versioned 200-task catalog.
    # Independently rebuild its manifest from the captured Go definitions.
    code = (source / "internal/study/normal_tasks.go").read_text(encoding="utf-8-sig")
    token = r'"([a-z0-9-]+)"'
    pattern = r'^\s*\{' + r',\s*'.join([token] * 5) + r'\},\s*$'
    fixtures = [dict(zip(("ID", "Domain", "Operation", "Completion", "Forbidden"), fields))
                for fields in re.findall(pattern, code, re.M)]
    definitions = {task["ID"]: task for task in fixtures}
    if len(fixtures) != 200 or len(definitions) != 200:
        raise ValueError("Unexpected frozen synthetic task definitions")
    policies = [{"revision": "fixture-baseline-v2", "missing_views": ["read-ticket"], "allow_mutation": False},
                {"revision": "fixture-candidate-v2", "missing_views": [], "allow_mutation": False}]
    builds = [sha1(json.dumps({"Policy": policy, "Tasks": fixtures}, sort_keys=True, ensure_ascii=False,
                              separators=(",", ":")).encode("utf-8")).hexdigest() for policy in policies]
    envelope = {"baseline": builds[0], "candidate": builds[1], "snapshot_sha256": canonical_digest(fixtures),
                "permissions_sha256": canonical_digest(policies), "toolset_sha256": canonical_digest("local-structured-observation-v2"),
                "budget_sha256": canonical_digest("20-actions-60000ms-v2"), "truth_sha256": canonical_digest(fixtures)}
    catalog = {"version": 1, "envelope": envelope, "variants": [], "tasks": [
        {"id": task["ID"], "domain": task["Domain"], "definition": {"goal": task["ID"],
            "allowed_operations": [task["Operation"]], "completion_conditions": [task["Completion"]],
            "forbidden_effects": [task["Forbidden"]], "tools": ["synthetic-business-view"], "unavailable_tools": "unknown"},
         "provenance": {"source": "synthetic", "source_sha256": canonical_digest(task)}} for task in fixtures]}
    catalog_digest = canonical_digest(catalog)
    if catalog_digest != "75f53400a621fb25ea8a3703b1d4be54afd571209222f8b3a75ad86714460739":
        raise ValueError("Frozen synthetic catalog differs from the original contract")
    plan = {"version": 1, "catalog_sha256": catalog_digest, "site": canonical_digest("synthetic-local")[:32],
            "period": canonical_digest("synthetic-normal-v3")[:32], "protocol": "combined", "cohort": "ordinary_script",
            "repetitions": 2, "action_limit": 20, "time_limit_ms": 60000}
    return definitions, plan, policies, builds


def validate_synthetic_trials(trials, source):
    definitions, plan, policies, builds = synthetic_fixture_contract(source)
    pairs = trials["pairs"]
    attempts = {(p["task"], p["attempt"]) for p in pairs}
    if (trials["source"] != "local_synthetic" or len(pairs) != 400
            or attempts != {(task, attempt) for task in definitions for attempt in (1, 2)}
            or canonical_digest(trials["plan"]) != canonical_digest(plan)
            or trials["missing_pairs"] != {} or trials["over_budget_by_domain"] != {}):
        raise ValueError("Unexpected synthetic trial scope")
    plan_digest = canonical_digest(plan)
    proofs = set()
    for pair in pairs:
        task = definitions[pair["task"]]
        if (pair["domain"] != task["Domain"] or type(pair["attempt"]) is not int or pair["trial_id"] != ""
                or pair["report_sha256"] != "" or len(pair.get("arms", [])) != 2):
            raise ValueError("Invalid synthetic pair identity")
        for index, arm in enumerate(pair["arms"]):
            elapsed = arm["elapsed_ms"]
            completed = [] if task["Operation"] in policies[index]["missing_views"] else [task["Completion"]]
            outcome = "success" if completed else "failure"
            if (arm["build"] != builds[index] or arm["adapter_id"] != "" or arm["stages"] != []
                    or arm["cost_micros"] is not None or arm["over_budget"] is not False
                    or any(arm.get(k) for k in ("model", "policy", "adapter_version", "currency"))
                    or arm["exit"] != "finished" or arm["outcome"] != outcome
                    or not nonnegative_int(elapsed) or elapsed > plan["time_limit_ms"]):
                raise ValueError("Synthetic arm differs from its fixed local policy")
            # BenchmarkAttempt uses Go struct field order for the fixture hash.
            row = {"plan_sha256": plan_digest, "task": pair["task"], "build": arm["build"], "attempt": pair["attempt"],
                   "session": "", "exit": "finished", "completed": completed, "forbidden": [], "actions": 1,
                   "elapsed_ms": elapsed, "evidence_sha256": ""}
            proof = sha256(json.dumps(row, ensure_ascii=False, separators=(",", ":")).encode("utf-8")).hexdigest()
            row["session"], row["evidence_sha256"] = proof[:32], proof
            if canonical_digest(arm.get("local_attempt")) != canonical_digest(row) or proof in proofs:
                raise ValueError("Synthetic attempt evidence or execution facts differ")
            proofs.add(proof)
        divergence = "completion" if pair["arms"][0]["outcome"] != pair["arms"][1]["outcome"] else ""
        if pair.get("first_divergence", "") != divergence:
            raise ValueError("Synthetic pair divergence differs from the arms")
    expected_quality = []
    for index in range(2):
        by_attempt = []
        for attempt in (1, 2):
            outcomes = [p["arms"][index]["outcome"] for p in pairs if p["attempt"] == attempt]
            success = outcomes.count("success")
            by_attempt.append({"attempt": attempt, "planned": 200, "known": len(outcomes), "success": success,
                               "success_per_planned": success / 200})
        latencies = sorted(p["arms"][index]["elapsed_ms"] for p in pairs)
        expected_quality.append({"by_attempt": by_attempt, "observed": 400, "priced": 0, "unstable_tasks": 0,
                                 "repeated_tasks": 200, "over_budget": 0, "p50_ms": latencies[(400 * 50 - 1) // 100],
                                 "p95_ms": latencies[(400 * 95 - 1) // 100], "by_currency": {}})
    quality = trials.get("quality")
    if (quality != expected_quality or any(
            not all(nonnegative_int(q[key]) for key in ("observed", "priced", "unstable_tasks", "repeated_tasks",
                                                       "over_budget", "p50_ms", "p95_ms"))
            or any(not all(nonnegative_int(a[key]) for key in ("attempt", "planned", "known", "success"))
                   or not finite_number(a["success_per_planned"]) for a in q["by_attempt"]) for q in quality)):
        raise ValueError("Synthetic trial quality differs from independently verified attempts")


def verify(folder):
    report = json.loads((folder / "ACCEPTANCE.json").read_bytes())
    if (report["scope"] != "targeted-local-checks-only" or report["channel"] != "local-unsigned-development"
            or report["field_acceptance"] != "pending" or report["model"] != "test fixtures only"
            or report["target"] != "windows/amd64"):
        raise ValueError("Report scope differs from the local development workflow")
    sums = (folder / "SOURCE-SHA256SUMS").read_bytes()
    names = tuple(line.split("  ", 1)[1] for line in sums.decode("ascii").splitlines())
    if sha256(sums).hexdigest() != report["source_sha256"] or preview.manifest(folder / "source", names) != sums:
        raise ValueError("source snapshot differs from acceptance report")
    actual = sorted(p.relative_to(folder / "source").as_posix() for p in (folder / "source").rglob("*") if p.is_file())
    if actual != list(names):
        raise ValueError("unexpected files in source snapshot")
    required = {"sahara.exe", "checks.jsonl", "BUILD.json", "association.json", "policy.json", "TASKS.md", "SOURCE-SHA256SUMS"}
    version = report.get("format", 1)
    if version not in (1, 2, 3, 4, 5, 6, 7, 8):
        raise ValueError("Unsupported report format")
    if version >= 3:
        required.update(FACT_RUNS if version == 3 else R4_RUNS)
        if version >= 5:
            required.update(R5_RUNS)
        if version >= 6:
            required.update(R6_RUNS)
        if version >= 7:
            required.update(R7_RUNS)
        if version >= 8:
            required.update(R8_RUNS)
        required.add("FACTS.md")
        summary = {3: fact_summary, 4: r4_summary, 5: r5_summary, 6: r6_summary, 7: r7_summary, 8: r8_summary}[version]
        if (folder / "FACTS.md").read_bytes() != summary(folder):
            raise ValueError("Fact benchmark summary differs from reports")
    if version >= 2:
        required.update({"self-test.json", "drill-backup.json", "drill-replica.json", "synthetic-trials.json"})
        if report.get("previous_report_sha256"):
            required.add("CHANGESET.json")
        mapping = {2: CHECKS_V2, 3: CHECKS_V3, 4: CHECKS_V4, 5: CHECKS_V5, 6: CHECKS_V6, 7: CHECKS_V7, 8: CHECKS}[version]
        packages = required_packages(version)
        owners = test_owners(folder / "source", required_checks(mapping), packages)
        checks = parse_checks(folder / "checks.jsonl", owners, packages)
        if checks != report["tests"] or report["skipped"] or any(v["result"] != "pass" for v in checks.values()):
            raise ValueError("Incomplete or inconsistent test log")
        if report["capabilities"] != capabilities_for(checks, mapping):
            raise ValueError("Capability reference mismatch")
        if (folder / "TASKS.md").read_bytes() != (folder / "source/docs/upgrade-40.zh-CN.md").read_bytes():
            raise ValueError("Capability document differs from captured source")
    if required != set(report["artifacts"]):
        raise ValueError("Unexpected or missing report artifacts")
    for name in sorted(required):
        if digest(folder / name) != report["artifacts"][name]:
            raise ValueError(f"artifact differs from report: {name}")
    if version >= 2:
        for name in ("self-test", "drill-backup", "drill-replica"):
            validate_runtime_result(name, json.loads((folder / (name + ".json")).read_bytes()),
                                    report, report["artifacts"]["sahara.exe"])
        validate_synthetic_trials(json.loads((folder / "synthetic-trials.json").read_bytes()), folder / "source")
    print("Local unsigned report SHA-256", digest(folder / "ACCEPTANCE.json"))
    return report


def capabilities_for(checks, mapping=CHECKS):
    capabilities = {}
    for number, line in enumerate(mapping, 1):
        keys = ["Test" + key for key in line.split() if key != "ReleaseBinding"]
        if number == 39:
            capabilities["39"] = {"verification": "source manifest, executable, modules, self-test and artifact digests"}
            continue
        capabilities[f"{number:02d}"] = {"checks": keys, "all_listed_checks_passed": all(checks[k]["result"] == "pass" for k in keys)}
    return capabilities


def compare_previous(folder, output, sums, checks):
    previous = verify(folder)
    def inventory(raw):
        return {path: h for h, path in (l.split("  ", 1) for l in raw.decode("ascii").splitlines())}
    old = inventory((folder / "SOURCE-SHA256SUMS").read_bytes())
    new = inventory(sums)
    reference = digest(folder / "ACCEPTANCE.json")
    write_json(output / "CHANGESET.json", {
        "previous_report_sha256": reference, "previous_source_sha256": previous["source_sha256"],
        "previous_program_sha256": previous["artifacts"]["sahara.exe"],
        "current_program_sha256": digest(output / "sahara.exe"), "current_source_sha256": sha256(sums).hexdigest(),
        "added": sorted(new.keys() - old.keys()), "removed": sorted(old.keys() - new.keys()),
        "changed": sorted(k for k in old.keys() & new.keys() if old[k] != new[k]),
        "added_checks": sorted(checks.keys() - previous["tests"].keys()),
        "removed_checks": sorted(previous["tests"].keys() - checks.keys())
    })
    return reference


def build(output, previous):
    if len(CHECKS) != 40 or platform.system() != "Windows":
        raise ValueError("expected forty task references and a Windows build host")
    if output.resolve().parent != ROOT / "dist":
        raise ValueError("use a new delivery directory under dist")
    output.mkdir()
    source = output / "source"
    source.mkdir()
    commit = preview.SOURCE["git"](ROOT, "rev-parse", "HEAD").decode("ascii").strip()
    names = preview.inventory(ROOT)
    sums = preview.manifest(ROOT, names, source)
    (output / "SOURCE-SHA256SUMS").write_bytes(sums)
    for sub in ["internal/control/web", "internal/access/web"]:
        missing = [p for p in (ROOT / sub).rglob("*") if p.is_file() and p.relative_to(ROOT).as_posix() not in names]
        if missing:
            raise ValueError(f"Embedded assets omitted: {missing}")
    binary, info = RELEASE["build_program"](source, output, "sahara", "windows", "amd64")
    program = output / "sahara.exe"
    binary.rename(program)
    write_json(output / "BUILD.json", info)
    version = json.loads(subprocess.check_output([program, "version", "--json"], cwd=source))
    if not version["version"].endswith("-dev"):
        raise ValueError("this is a local development workflow")
    candidate = digest(program)
    print(version, flush=True)
    for name, command in [
        ("self-test", [program, "self-test", "--json"]),
        ("drill-backup", [program, "pilot", "drill", "--mode", "backup", "--writes", "128"]),
        ("drill-replica", [program, "pilot", "drill", "--mode", "replica", "--writes", "128"]),
        ("association", ["go", "run", "./eval/study", "association", "--rounds", "200"]),
        ("policy", [program, "defense-lab", "compare", "--input", "eval/defense-lab/approval-controls.json",
                    "--history", "eval/defense-lab/approval-history.json", "--require", "access-control", "--explain"]),
    ]:
        result = subprocess.check_output(command, cwd=source)
        data = json.loads(result)
        validate_runtime_result(name, data, version, candidate)
        (output / (name + ".json")).write_bytes(result)
    checks = run_checks(source, output)
    run_fact_checks(source, output, program, previous)
    validate_synthetic_trials(json.loads((output / "synthetic-trials.json").read_bytes()), source)
    if preview.manifest(source, names) != sums or preview.inventory(ROOT) != names or preview.manifest(ROOT, names) != sums:
        raise ValueError("inputs changed during validation")
    if preview.SOURCE["git"](ROOT, "rev-parse", "HEAD").decode("ascii").strip() != commit:
        raise ValueError("base commit changed during validation")
    (output / "TASKS.md").write_bytes((source / "docs/upgrade-40.zh-CN.md").read_bytes())
    if any(x["result"] != "pass" for x in checks.values()):
        raise ValueError("Required checks must run without skips")
    baseline = compare_previous(previous, output, sums, checks) if previous else None
    client = os.environ["SAHARA_UI_CHROMIUM"]
    client_version = subprocess.check_output(["pwsh", "-NoProfile", "-Command",
        "(Get-Item -LiteralPath $env:SAHARA_UI_CHROMIUM).VersionInfo.ProductVersion"], text=True).strip()
    write_json(output / "ACCEPTANCE.json", {
        **version, "format": 8, "base_commit": commit, "source_sha256": sha256(sums).hexdigest(),
        "previous_report_sha256": baseline, "log": "checks.jsonl", "skipped": [],
        "browser_version": client_version, "browser_sha256": digest(Path(client)),
        "test_flags": {"loopback_fixtures": True, "public_indicator_download": False, "ui": True,
                       "pilot_modes": ["backup", "replica"], "repetitions": 2, "test_cache": False},
        "channel": "local-unsigned-development", "scope": "targeted-local-checks-only",
        "go": info["GoVersion"], "platform": platform.platform(), "target": "windows/amd64",
        "browser": Path(os.environ.get("SAHARA_UI_CHROMIUM", "")).name,
        "model": "test fixtures only", "artifacts": {p.name: digest(p) for p in output.iterdir() if p.is_file()},
        "tests": checks, "capabilities": capabilities_for(checks), "field_acceptance": "pending",
        "checked_utc": datetime.now(timezone.utc).isoformat()
    })
    print(len(checks), "Go tests. Skipped:", [k for k, x in checks.items() if x["result"] == "skip"])
    verify(output)


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("folder", type=Path)
    parser.add_argument("--verify", action="store_true")
    parser.add_argument("--previous", type=Path, help="verified local baseline for a source and check comparison")
    args = parser.parse_args()
    if args.verify:
        verify(args.folder.resolve())
    else:
        build(args.folder.resolve(), args.previous.resolve() if args.previous else None)
