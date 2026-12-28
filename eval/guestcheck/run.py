"""Run a fixed offline, RAM-only Linux guest matrix or one recovery drill with QEMU.

The caller supplies a trusted QEMU, firmware, kernel and cross-built binaries.
No host volumes, guest NICs, test data or credentials are passed through.
"""
from __future__ import annotations

import argparse
from datetime import datetime
import hashlib
import json
import os
from pathlib import Path
import re
import secrets
import shutil
import stat
import struct
import subprocess
import threading
import time
import zlib

# Independent host-side minimum contract. An older init or a misbuilt test
# binary cannot pass by printing a success line without running these tests.
SUITES = {
    "privatefile": ("PrivateStorage", "StateDatabaseFirstWAL"),
    "store": ("ProtectedWriterAndDivergence", "ReplicaRebuildPreservesBindingsCountersAndCursor",
              "ConcurrentCommitSavepointsAndReplicaFailure", "ReplicaSurvivesProcessExit",
              "ScenarioImpactClockAndStaleSnapshot", "ScenarioImpactConcurrentGuardAndSlot",
              "ScenarioImpactInventoryProvenance", "EventSearchTechniqueBindings", "NotificationPolicyStrictJSON"),
    "model": (
        "TechniqueMetadataContract",
    ),
    "opsreport": (
        "CalendarPreviousCompleteWindows",
        "CalendarLocalTransitions",
        "CalendarRefusesUnclosedInvalidAndSkipped",
        "CalendarSQLDailyDiscontinuityAndComparison",
    ),
    "sourcecontext": (
        "SourceIndicatorsObservationAndExpiry",
        "SourceIndicatorsStrictContract",
        "SourceIndicatorsPrivateReferences",
        "OfflineReferenceFinalFileCheck",
        "OfflineReferenceFinalDirectoryCheck",
    ),
    "investigation": (
        "TechniqueReviewCountsAndRetention",
        "TechniqueReviewSamplesAndScope",
    ),
    "scenario": (
        "DeviceHandoffWindowsAndSnapshots",
        "DeviceHandoffRequiresIndependentPermissions",
        "DeviceHandoffBudgetAndCalendarCutoff",
    ),
    "engine": (
        "EnterpriseWorkflowRetainsViewsAcrossProtocols",
        "DeviceHandoffReadOnlyWorkflow",
    ),
    "sensor": (
        "DeviceHandoffDescriptions",
    ),
    "control": (
        "ScenarioCalendarDeviceDST",
        "ScenarioDeviceHandoffAdapters",
        "OpsReportCalendarAPI",
        "OpsReportCalendarQuery",
        "ScenarioImpactReviewedRollback",
        "ScenarioImpactNodeFootprint",
        "ScenarioImpactLegacyAndInvalidRequests",
        "OfflineSourceBoundToOneRetainedSource",
        "OfflineSourceApprovalAndAudit",
        "OfflineSourceConfiguration",
        "OfflineSourcePinnedIndicatorEvidence",
        "EventSearchAuthorizationAuditAndStream",
        "QueueReviewAccess",
        "OrganizationLoginPolicy",
        "OrganizationLoginProviderBoundary",
        "OrganizationLoginDutySeparation",
    ),
    "casework": (
        "CaseCompareVerifiedChanges",
        "CaseCompareSameRevision",
        "CaseCompareRefusals",
        "CaseCompareBusinessCoverage",
        "CaseCompareVerifier",
    ),
    "study": (
        "BehaviorReporting",
        "BehaviorCalibration",
        "BehaviorHeldOut",
        "BehaviorRegistration",
        "BehaviorIntervalConditions",
    ),
    "config": (
        "SensorTLSConfiguration",
        "OrganizationOperatorConfiguration",
        "OrganizationOperatorControlOnly",
        "SMTPStartTLSConfig",
    ),
    "httpserver": (
        "RunTLSMemoryPair",
        "RunRejectsAmbiguousTLSBeforeListening",
    ),
    "operator": (
        "OrganizationAdministratorGrant",
    ),
    "directoryreview": (
        "DirectoryReviewCoverage",
        "DirectoryReviewFreshnessAndAuthority",
        "DirectoryReviewExactContract",
    ),
    "analytics": (
        "AnalyticsIntakeRefusals",
        "AnalyticsApprovalAndAtomicPage",
        "AnalyticsEmptyPagesAndLimits",
        "AnalyticsRefusesUnreconciledStore",
        "AnalyticsRefusesFutureLedgerGap",
        "AnalyticsLocalECSAndQuery",
        "AnalyticsInterruptedBatchAndReplay",
        "AnalyticsRetentionAndLateArrival",
        "AnalyticsParallelReaders",
    ),
    "lureproto": (
        "RedisReadOnlyPipeline",
        "RedisCatalogValues",
        "RedisCatalogPagesAndBounds",
        "RedisCatalogConnection",
        "SMTPStartTLSOptIn",
        "SMTPStartTLSClient",
        "SMTPStartTLSSequence",
        "SMTPStartTLSRefusals",
        "SMTPStartTLSLimits",
        "SMTPStartTLSFailureAndTimeout",
        "SMTPStartTLSBufferedBoundary",
        "SMTPStartTLSPauseAndStop",
        "MySQLCatalogResults",
        "MySQLCatalogBounds",
        "MySQLCatalogGreeting",
        "MySQLCatalogConnection",
        "StatusTemplateValidation",
    ),
    "terminal": (
        "DeviceHandoffLoopbackClients",
        "DeviceHandoffTLSLoopbackClients",
        "PTYModeParsingAndBounds",
        "PTYCanonicalInputAndEcho",
        "PTYRejectsUnboundedOrInvalidInput",
        "SSHPTYRealClientInput",
        "SSHPTYResizeDuringShell",
        "SSHPTYInputLimitClosesOnlyItsChannel",
        "SSHPTYCancellationWhileWaitingForInput",
    ),
    "quarantine": (
        "QuarantineLifecycle",
        "QuarantineSelectionAndPagination",
        "QuarantineInputLimitsAndConcurrency",
        "QuarantineRejectsCorruption",
        "QuarantinePrivateMaterial",
    ),
    "app": ("SetupAndDoctorReadOnly", "SetupStartsRegisteredLoopbackServices",
            "SiteRuntimeStatusDoesNotTrustOtherListeners", "SiteRuntimeRecoveryRehearsal",
            "SiteRuntimeLocalExecutable", "CheckpointRehearsalRotationAndVerification",
            "ServiceAccountLifecycle", "OperatorCLI", "KeepExportsOutsideSite",
            "ManagedSiteRefusesSilentUpgrade", "SiteSnapshotEncryptedRecoveryAndIdentityRollback",
            "SiteUpgradePreviousSchema",
            "PersonalSite",
            "OperatorOIDCProvisionCLI",
            "OperatorApprovalDoctor",
            "SiteAutostartPlanApplyDriftAndRemove",
            "SiteAutostartRefusesConflictAndSupportsRetirement",
            "SiteAutostartRejectsAmbiguousPathsAndArguments",
            "SiteAutostartRendering",
            "SiteAutostartUserUnitFiles",
            "SiteAutostartRetirementAndReactivation",
            "SelfTestWorkspaceOwnsOnlyNewRoom",
            "SelfTestRejectsExistingSiteAndUnownedListener",
            "SelfTestWorkspaceRejectsLinksAndCanceledCheck",
            "SelfTestFailureIsRedacted",
            "SiteRetireStoppedAndResume",
            "SiteRetireCanRenewExpiredLoopbackCertificate",
            "SiteRetirePreservesUnrecognizedMarker",
            "SiteRetireRejectsDeliveryAndStateChanges",
            "SiteAccessCheckRecoveredSite",
            "SiteAccessCheckInputAndDifferences",
            "SiteAccessCheckRefusesUnexpectedOperatorWAL",
            "SitesStatusActualMonitor",
            "SitesStatusHealthyAndBounded",
            "SitesStatusRejectsUnsafeProfileBeforeNetwork",
            "SiteSnapshotExcludesActiveSites",
            "SiteSnapshotRejectsUnexpectedOrUnsafeData",
            "SiteUpgradeRejectsConflicts",
            "SiteRestartJournalAndSnapshot",
            "StorageCheckAcrossDomains",
            "StorageRetainFailureClosesGate",
            "StorageRetainVerifiedArchive",
            "StorageSiteReadOnlyWAL",
            "TwoNodeRestoreAndReplayDrill",
            "FleetNodeLoopbackActivation",
            "FleetNodeRecoverQueue",
            "ArchiveOutboxCLIRoundTripAndVerifiedPrune",
            "RestoredKeyringVerifiesOldCiphertextAndNonemptyOutbox",
            "ExistingSiteMenuRequiresExplicitSelection",
            "ExistingSiteMenuRefusesOldAndRetired",
            "StorageRetainStandalone",
            "StorageRetainStandaloneFailure",
            "StorageRetainStandaloneRehearsalFailure",
            "FleetColdRecovery",
            "SiteAccessProofRecovery",
            "SiteAccessProofOptions",
            "AgentDeadletterLocalLifecycle",
            "AgentDeadletterPreflightRejectsAmbiguousResults",
            "AIJournalCommandsEncryptedRecoveryAndRestart",
            "PilotLocalAndPinnedMonitor",
            "PilotNoUntrustedTimeOrPrivateFields",
            "PrivateDirCreateAndInspect",
            "PrivateDirRejectsUnsafeTargets",
            "PrivateDirRejectsManagedPaths",
            "PrivateDirRejectsLinks",
            "PrivateDirPreparesExports",
            "PrivateDirPosixPermissions",
            "ControlUpgradeStandalone",
            "ControlUpgradeRefusals",
            "ControlUpgradePathsAndLease",
            "ControlUpgradePreservesBackupOnReconciliationFailure",
            "AccessBaselineManagedRollback",
            "AccessBaselineStandalone",
            "AccessBaselineOffline",
            "AccessBaselineReceipt",
            "AccessBaselineAuthorizationSettings",
            "AccessBaselineApprovalsAndOrphan",
            "BackupWizardRoundTrip",
            "BackupWizardUnavailableSuggestions",
            "BackupWizardRejectsUnattendedOrUnsafe",
            "BackupWizardInterruptAndCollision",
            "BackupWizardFolderIdentityAndPermissions",
            "ControlSnapshotLifecycle",
            "ControlSnapshotArchiveBoundary",
            "ControlSnapshotScopeAndLease",
            "ControlSnapshotExplicitExternalSettings",
            "ControlSnapshotRejectOtherInventory",
            "SupportReportExecutable",
            "SupportReportOfflineAndReceipts",
            "SupportReportPersonalAndArguments",
            "SupportReportExclusionAndSidecars",
            "SupportReportTLSAndUnownedListener",
            "SupportReportRetirementAndPrivacy",
            "SupportReportUpgradeAndRollback",
            "SupportReportAssessmentVocabulary",
            "CapacityPlanShared",
            "CapacityPlanSplitPools",
            "CapacityPlanDecisions",
            "CapacityPlanLimits",
            "CapacityPlanInvalidInputs",
            "ControlWriterPathsAndLeases",
            "ControlWriterReadOnlyAndBackup",
            "ControlWriterLiveLegacyBackup",
            "ControlWriterBackupSourceChanged",
            "ControlWriterOldFutureAndUninitialized",
            "ControlWriterWAL",
            "NotificationFingerprintCLI",
            "SetupMCPExecutable",
            "SourceIndicatorsExecutable",
            "SourceIndicatorsStandaloneOnly",
            "SiteBackupsExecutable",
            "SiteBackupsReadOnlyAndLinks",
            "SiteBackupsChangingInputs",
            "SiteBackupsWorkspaceAndCancellation",
            "SiteBackupsGroupsAndRecency",
            "SiteBackupsMixedMaterials",
            "SiteBackupsScopeAndAge",
            "SiteBackupsBoundaries",
            "SiteBackupsWithdrawChangedPoint",
            "SiteBackupsDeadlineAndTies",
            "SiteBackupsDirectoryEntryLimit",
            "SiteBackupsEnvironmentConflict",
            "OpsReportCalendarCLI",
            "OpsReportCalendarOptionConflicts",
            "OpsReportCalendarStandalone",
            "OpsReportCalendarReceiptBinding",
            "OpsReportCalendarConcurrent",
            "OpsReportCalendarInterruptedPublication",
            "OpsReportCalendarFollow",
            "OpsReportCalendarFollowStops",
            "OpsReportCalendarColdLease",
            "OpsReportCalendarStandaloneColdProfile",
            "OpsReportCalendarColdStateRecheck",
            "OpsReportCalendarWALSnapshotAndShutdown",
            "OpsReportRollingColdCompatibility",
            "DeviceHandoffScenarioCLI",
            "UpgradeWizardRoundTrip",
            "UpgradeWizardCancellationAndScope",
            "UpgradeWizardLateChanges",
            "UpgradeWizardReviewAndRetry",
            "UpgradeWizardInterruptedPublication",
            "QuarantineExecutable",
            "QuarantinePathsAndOutput",
            "QuarantinePrivateReports",
            "UpdatePreflightSite",
            "UpdatePreflightOnline",
            "UpdatePreflightLegacy",
            "UpdatePreflightInputs",
            "UpdatePreflightMaterialPaths",
            "UpdatePreflightSpace",
            "UpdatePreflightPermissions",
            "UpdatePreflightExecutable",
            "SitesHistoryCommand",
            "SitesHistoryBindingAndVersion",
            "SitesHistoryConcurrent",
            "SitesHistoryTrendsAndGaps",
            "SitesHistoryCustodyAndBounds",
            "SitesHistoryCollectorCoverage",
            "BehaviorExecutable",
            "BehaviorReportUnavailableMetrics",
            "BehaviorPrivateFiles",
            "CaseCompareCommand",
            "CaseCompareFiles",
            "CaseCompareExecutable",
            "HelpTopics",
            "HelpExecutable",
            "WizardInstallCommand",
            "WizardInstallPathScope",
            "WizardInstallLinks",
            "WizardInstallPolicy",
            "WizardInstallLateChanges",
            "WizardInstallIncomplete",
            "WizardInstallConcurrent",
            "WizardInstallConfirmation",
            "SMTPStartTLSSensorLoopback",
            "OrganizationOperatorPreflightCLI",
            "DirectoryReviewHelp",
            "DirectoryReviewCLI",
            "DirectoryReviewOfflineAndBoundaries",
            "DirectoryReviewPrivateSource",
            "DirectoryReviewExecutable",
            "AnalyticsCLI",
            "AnalyticsCLIPathIsolation",
            "AnalyticsCLIArguments",
            "LoopbackSensorCertificate",
            "LoopbackSensorProvisionBoundaries",
            "LoopbackSensorProvisionRollback",
            "SensorTLSInitDefaults",
            "SensorTLSLoopback",
            "SensorTLSChainAndRetiredTime",
            "SensorTLSPrivateMaterial",
            "SensorTLSRejectsBeforeBinding",
            "SiteSensorHTTPSProfile",
            "SiteSensorHTTPSExecutable",
            "SiteAccessSensorRenewal",
            "SiteAccessSensorExpiredArchive",
            "SiteAccessSensorRenewalScope",
            "WizardSensorHTTPSSelection",
            "PilotSensorTLSBinding",
            "PilotSensorTLSRotationLedger",
            "SiteSensorHTTPSRenewal",
            "SiteSensorHTTPSRenewalScope",
            "SupportReportIndependentSensorTLS",
            "SupportReportTLSFileScope",
            ),
}

# These critical child cases are required independently of the parent's PASS.
# The trusted Go init selects their top-level parents, so a stale binary that
# omits a boundary check cannot satisfy the matrix solely via a parent result.
REQUIRED_SUBTESTS = {
    "lureproto": (
        "TestSMTPStartTLSLimits/restore_session_deadline",
        "TestStatusTemplateValidation/private_path_and_redirected_ancestors",
    ),
    "sourcecontext": (
        "TestOfflineReferenceFinalFileCheck/added_link",
        "TestOfflineReferenceFinalFileCheck/changed_permissions",
        "TestOfflineReferenceFinalDirectoryCheck/changed_alias",
    ),
    "analytics": (
        "TestAnalyticsIntakeRefusals/segment_changed_after_open",
        "TestAnalyticsIntakeRefusals/segment_changed_after_open/added_link",
        "TestAnalyticsIntakeRefusals/segment_changed_after_open/changed_permissions",
    ),
    "terminal": (
        "TestPTYModeParsingAndBounds/atomic_virtual_environment",
        "TestPTYCanonicalInputAndEcho/word-erase",
        "TestPTYCanonicalInputAndEcho/word-erase-utf8",
        "TestPTYCanonicalInputAndEcho/word-erase-whitespace",
        "TestPTYCanonicalInputAndEcho/word-erase-echo",
        "TestPTYCanonicalInputAndEcho/word-erase-custom",
        "TestPTYCanonicalInputAndEcho/word-erase-extended-disabled",
        "TestPTYCanonicalInputAndEcho/word-erase-raw",
        "TestPTYCanonicalInputAndEcho/configured_interrupt_echo",
        "TestPTYCanonicalInputAndEcho/output_newlines",
        "TestPTYCanonicalInputAndEcho/closed_output",
        "TestSSHPTYRealClientInput/word-erase",
    ),
}


# The public scenario inputs are pinned in the runner. Use their exact bytes
# from this source tree only. A caller cannot provide a custom preview file.
EXAMPLES = {
    "artifact-search.json": "c5da3c734e59100d7b472560793558eea38a2a976d3607be48d94de95c4ac11b",
    "enterprise-device-handoff.json": "050688eb779f839f8c0ef3ec05c2913986d670e5d195ab2ef1be15c4c232d7a2",
    "enterprise-device-inventory.json": "cdbf249565d0b56d4c80ffebd195da8cc79970c4ab2e1e65fb0d4ebcf412db28",
    "enterprise-inventory-r1.json": "9e20107f5948c3601d6d33ba7bf9fe77906988d064b0f74847b308dba75ac2d3",
}


def example_bytes(name: str) -> bytes:
    pin = EXAMPLES[name]
    path = Path(__file__).resolve().parents[2] / "docs" / "scenarios" / name
    if path.is_symlink() or not path.is_file() or not 0 < path.stat().st_size <= 64 << 10:
        raise ValueError("invalid scenario example")
    with path.open("rb") as src:
        raw = src.read((64 << 10) + 1)
    if hashlib.sha256(raw).hexdigest() != pin:
        raise ValueError("unexpected scenario bytes")
    return raw


def verify_guest(lines: list[str], arch: str, binary_hash: str) -> bool:
    if arch not in ("amd64", "arm64") or not re.fullmatch(r"[0-9a-f]{64}", binary_hash) or \
            not lines or lines[-1] != "SAHARA_GUEST_PASSED":
        return False
    suites = iter(SUITES.items())
    pending: set[str] | None = None
    started: set[str] = set()
    pending_children: set[str] = set()
    started_children: set[str] = set()
    guest = False
    for line in lines[:-1]:
        if line.startswith(("SAHARA_GUEST_", "MISSING PASS", "FAIL", "panic:", "fatal error:")) or \
                "--- FAIL:" in line or "--- SKIP:" in line:
            return False
        if line.startswith("GUEST "):
            if guest or not re.fullmatch(
                rf"GUEST linux/{arch} kernel=[a-zA-Z0-9._+-]{{1,128}} test_uid=65534 sha256={binary_hash}", line
            ):
                return False
            guest = True
        elif line.startswith("SUITE "):
            expected, tests = next(suites, (None, ()))
            if not guest or pending is not None or not tests or line != f"SUITE /bin/{expected}.test":
                return False
            pending = {"Test" + name for name in tests}
            started.clear()
            pending_children = set(REQUIRED_SUBTESTS.get(expected, ()))
            started_children.clear()
        elif line.startswith("=== RUN   "):
            name = line.removeprefix("=== RUN   ")
            root = name.split("/", 1)[0]
            if pending is None or root not in pending:
                return False
            if name == root:
                if root in started:
                    return False
                started.add(root)
            elif root not in started:
                return False
            elif name in pending_children or name in started_children:
                if name in started_children:
                    return False
                parent = name.rsplit("/", 1)[0]
                if parent != root and parent in pending_children and parent not in started_children:
                    return False
                started_children.add(name)
        elif line == "PASS":
            if pending != set() or pending_children:
                return False
            pending = None
        elif line.startswith("--- PASS: "):
            match = re.fullmatch(r"--- PASS: (Test\w+) \([0-9]+\.[0-9]{2}s\)", line)
            if not match or not pending or match[1] not in pending or match[1] not in started:
                return False
            pending.remove(match[1])
        elif line.startswith(" ") and line.lstrip(" ").startswith("--- PASS: "):
            match = re.fullmatch(r" +--- PASS: (Test\w+(?:/[^\s()]+)+) \([0-9]+\.[0-9]{2}s\)", line)
            if match and (match[1] in pending_children or match[1] in started_children):
                if pending is None or match[1] not in pending_children or match[1] not in started_children:
                    return False
                pending_children.remove(match[1])
    return guest and pending is None and next(suites, None) is None


DRILLS = {
    "managed": "TestManagedSiteOutageAcceptance",
    "split": "TestSplitSiteOutageAcceptance",
    "cold": "TestSplitColdRecoveryAcceptance",
}


def _check(ok: bool) -> None:
    if not ok:
        raise ValueError("invalid drill evidence")


def _unique(pairs: list[tuple[str, object]]) -> dict:
    data = dict(pairs)
    _check(len(data) == len(pairs))
    return data


def _fields(obj: dict, expected: dict) -> None:
    """Exact allowlist and types, including the distinction between 0 and false."""
    _check(type(obj) is dict and obj.keys() == expected.keys())
    for key, value in expected.items():
        if isinstance(value, type):
            _check(type(obj[key]) is value)
        else:
            _check(type(obj[key]) is type(value) and obj[key] == value)


def _timestamp(value: str) -> datetime:
    _check(bool(re.fullmatch(r"[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}(?:\.[0-9]{1,9})?Z", value)))
    return datetime.fromisoformat(value)


def _check_aggregate(r: dict, arch: str, sha: str, mode: str, seconds: int, test_ms: int,
                     *, system: str = "linux") -> None:
    _check((system, arch) in (("linux", "amd64"), ("linux", "arm64"), ("windows", "amd64")))
    _check(mode in DRILLS and type(seconds) is int and seconds in (40, 1800))
    _check(type(test_ms) is int and seconds * 1000 <= test_ms <= (1_200_000 if seconds == 40 else 3_000_000))
    _check(bool(re.fullmatch(r"[0-9a-f]{64}", sha)))
    count = seconds // 10
    expected = {"binary_sha256": sha, "passed": True, "started_utc": str}
    if mode == "managed":
        scope = "local_loopback_three_role_snapshot" + ("_rehearsal" if seconds == 40 else "")
        _fields(r, {**expected, "scope": scope, "platform": system + "/" + arch, "finished_utc": str,
                    "target_outage_seconds": seconds, "outage_before_recovery_ms": int,
                    "outage_requests": count, "unavailable_http_503": count,
                    "pending_before_sensor_restart": count // 2, "pending_after_sensor_restart": count // 2,
                    "durable_before_restore": count, "durable_after_restore": count, "capacity_refusals": 0,
                    "restored_export_stream_changed": True, "confirmed_before_fault": 1,
                    "verified_evidence_after_recovery": count + 2, "verified_replayed": count,
                    "confirmed_after_recovery": 1, "missing_durable": 0, "duplicate_events": 0,
                    "mismatched_evidence": 0, "restore_start_to_live_confirmation_ms": int,
                    "restore_start_to_reconciled_ms": int, "outage_to_reconciled_ms": int})
        end = r["finished_utc"]
        held, rto, total = (r["outage_before_recovery_ms"], r["restore_start_to_reconciled_ms"],
                            r["outage_to_reconciled_ms"])
        _check(0 < r["restore_start_to_live_confirmation_ms"] <= rto <= 900000)
    else:
        cold = mode == "cold"
        _fields(r, {**expected, "format": "sahara-split-cold-v1" if cold else "sahara-split-outage-v1",
                    "os": system, "arch": arch, "ended_utc": str, "outage_target_seconds": seconds,
                    "interval_seconds": 10, "last_phase": "complete", "nodes": list,
                    "confirmed_warmup": 2, "confirmed_after_recovery": 2,
                    "center_offline_checks": count + (4 if cold else 2),
                    "max_schedule_lag_ms": int, "center_offline_ms": int, "restart_to_storage_ready_ms": int,
                    "restart_to_backlog_reconciled_ms": int, "restart_to_new_events_verified_ms": int,
                    "outage_to_new_events_verified_ms": int, "rpo_missing_persisted_ids": 0,
                    "duplicate_rows": 0, "unexpected_rows": 0, "missing_warmup_ids": 0,
                    "full_1800s_accepted": seconds == 1800, **({"cold_recovery": dict} if cold else {})})
        _check(len(r["nodes"]) == 2 and 0 <= r["max_schedule_lag_ms"] <= 5000)
        for n in r["nodes"]:
            _fields(n, {"outage_reads": count, "outage_http_503": count, "persisted_ids": count,
                        "passive_ids": int, "capacity_refusals": 0, "unattributed_reads": 0,
                        "collector_restarted": True, "pre_restart_ids_preserved": count // 2 + 1,
                        "wal_rehearsals": int, "peak_observed_depth": count, "last_observed_depth": 0})
            _check(0 <= n["passive_ids"] <= count and 0 <= n["wal_rehearsals"] <= (2 if cold else 1))
        end = r["ended_utc"]
        held, rto, total = (r["center_offline_ms"], r["restart_to_new_events_verified_ms"],
                            r["outage_to_new_events_verified_ms"])
        ready = r["restart_to_storage_ready_ms"]
        _check(0 < ready <= r["restart_to_backlog_reconciled_ms"] <= rto <= 180000)
        if cold:
            c = r["cold_recovery"]
            _fields(c, {"controller_checkpoint_verified": True, "controller_restored_to_new_directory": True,
                        "devices_archived_and_verified": 2, "devices_queue_ids_matched_before_start": 2,
                        "device_authorizations_rotated": 2, "old_registration_hashes_replaced": 2,
                        "verified_offline_before_center_start_ms": int})
            _check(held <= c["verified_offline_before_center_start_ms"] <= held + ready + 1)
    # Test pass times have two decimal places. The aggregate starts after
    # candidate checks and stops before test cleanup. Split waits another 6s.
    wall_ms = (_timestamp(end) - _timestamp(r["started_utc"])).total_seconds() * 1000
    _check(seconds * 1000 <= held and held + rto <= total <= held + rto + 1000)
    _check(total + (0 if mode == "managed" else 6000) <= wall_ms + 5 <= test_ms + 12)


def drill_payload(lines: list[str], arch: str, sha: str, mode: str, seconds: int, nonce: str,
                  elapsed: float, tests: list[str]) -> bytes | None:
    """Verify the serial transcript in FIFO order against independent host inputs."""
    try:
        _check(arch in ("amd64", "arm64") and mode in DRILLS and seconds in (40, 1800))
        _check(type(seconds) is int and type(elapsed) in (int, float) and seconds <= elapsed <= 7200)
        _check(bool(re.fullmatch(r"[0-9a-f]{64}", sha) and re.fullmatch(r"[0-9a-f]{32}", nonce)))
        test = DRILLS[mode]
        _check(tests == [test] and len(lines) >= 9)
        for line in lines[:-9]:
            line = line.strip()
            _check(not line.startswith(("GUEST", "SUITE", "PASS", "FAIL", "SAHARA_", "=== ", "panic:", "fatal error:"))
                   and not any(s in line for s in ("--- PASS:", "--- FAIL:", "--- SKIP:", "MISSING PASS")))
        guest, begin, suite, run, result, passed, payload, finish, terminal = lines[-9:]
        _check(bool(re.fullmatch(rf"GUEST linux/{arch} kernel=[a-zA-Z0-9._+-]{{1,128}} test_uid=65534 sha256={sha}", guest)))
        _check(begin == f"SAHARA_DRILL_BEGIN {nonce} {mode} {seconds} {test}" and suite == "SUITE /bin/app.test")
        _check(run == "=== RUN   " + test and passed == "PASS" and terminal == "SAHARA_GUEST_PASSED")
        timing = re.fullmatch(rf"--- PASS: {test} \(([1-9][0-9]{{0,3}})\.([0-9]{{2}})s\)", result)
        if not timing:
            return None
        test_ms = int(timing[1]) * 1000 + int(timing[2]) * 10
        _check(seconds * 1000 <= test_ms <= 1000 * (1200 if seconds == 40 else 3000))
        _check(test_ms <= elapsed * 1000 + 1000)
        _check(payload.startswith("SAHARA_DRILL_JSON ") and len(payload) <= 8192 + 18)
        body = payload.removeprefix("SAHARA_DRILL_JSON ").encode("ascii")
        _check(finish == f"SAHARA_DRILL_END {nonce} {hashlib.sha256(body).hexdigest()}")
        data = json.loads(body, object_pairs_hook=_unique)
        _check(json.dumps(data, separators=(",", ":"), allow_nan=False).encode("ascii") == body)
        _check_aggregate(data, arch, sha, mode, seconds, test_ms)
        return body
    except (ValueError, KeyError, TypeError, OverflowError, RecursionError):
        return None


def digest(file: Path) -> str:
    with file.open("rb") as stream:
        return hashlib.file_digest(stream, "sha256").hexdigest()


def make_initramfs(directory: Path, path: Path, drill: str | None = None,
                   seconds: int | None = None, nonce: str | None = None) -> dict[str, str]:
    """Linux newc, with a console for init before devtmpfs is mounted."""
    if drill is None:
        _check(seconds is None and nonce is None)
    else:
        _check(drill in DRILLS and type(seconds) is int and seconds in (40, 1800)
               and isinstance(nonce, str) and bool(re.fullmatch(r"[0-9a-f]{32}", nonce)))
    hashes = {}
    with path.open("xb") as out:
        number = 0

        def align() -> None:
            out.write(b"\0" * (-out.tell() % 4))

        def entry(name: str, mode: int, content=b"", device=(0, 0)) -> None:
            nonlocal number
            number += 1
            full_name = name.encode("ascii") + b"\0"
            size = content.stat().st_size if isinstance(content, Path) else len(content)
            fields = (number, mode, 0, 0, 2 if stat.S_ISDIR(mode) else 1,
                      0, size, 0, 1, *device, len(full_name), 0)
            out.write(b"070701" + b"".join(f"{n:08x}".encode("ascii") for n in fields))
            out.write(full_name)
            align()
            if isinstance(content, Path):
                with content.open("rb") as source:
                    shutil.copyfileobj(source, out)
            else:
                out.write(content)
            align()

        for folder in ("dev", "bin", "proc", "sys", "etc"):
            entry(folder, stat.S_IFDIR | 0o755)
        entry("work", stat.S_IFDIR | 0o700)
        entry("tmp", stat.S_IFDIR | 0o1777)
        entry("dev/console", stat.S_IFCHR | 0o600, device=(5, 1))
        entry("dev/null", stat.S_IFCHR | 0o666, device=(1, 3))
        if drill is None:
            entry("guest-check", stat.S_IFREG | 0o444, b"sahara-guestcheck-v1")
            entry("docs", stat.S_IFDIR | 0o555)
            entry("docs/scenarios", stat.S_IFDIR | 0o555)
            for name in EXAMPLES:
                public = example_bytes(name)
                hashes[name] = hashlib.sha256(public).hexdigest()
                entry("docs/scenarios/" + name, stat.S_IFREG | 0o444, public)
        entry("etc/hosts", stat.S_IFREG | 0o444, b"127.0.0.1 localhost\n")
        names = ("init", "sahara", "app.test") if drill else ("init", "sahara", *(p + ".test" for p in SUITES))
        for name in names:
            binary = directory / name
            if binary.is_symlink() or not binary.is_file() or not 0 < binary.stat().st_size < 128 << 20:
                raise ValueError("invalid binary " + name)
            hashes[name] = digest(binary)
            entry(name if name == "init" else "bin/" + name, stat.S_IFREG | 0o555, binary)
        if drill:
            marker = f"sahara-guest-drill-v1 {drill} {seconds} {hashes['sahara']} {nonce}"
            entry("guest-check", stat.S_IFREG | 0o444, marker.encode("ascii"))
        entry("TRAILER!!!", 0)
    return hashes


def _exclusive(file: Path):
    return open(file, "xb", opener=lambda name, flags: os.open(name, flags, 0o600))


def accept_drill(location: Path, meta: dict) -> bool:
    """Publish only a complete, typed aggregate bound to the saved transcript."""
    log = location / "guest.log"
    try:
        if meta["timeout"] is not False or meta["passed"] is not False or meta["test_uid"] != 65534:
            return False
        if log.is_symlink() or not log.is_file() or not 0 < log.stat().st_size <= 1 << 20:
            return False
        raw = log.read_bytes()
        if not raw.endswith(b"\n") or hashlib.sha256(raw).hexdigest() != meta["log_sha256"]:
            return False
        lines = raw.decode("utf-8", errors="replace").splitlines()
        if not lines or meta["guest"] != next((s for s in lines if s.startswith("GUEST ")), ""):
            return False
        payload = drill_payload(lines, meta["arch"], meta["artifacts"]["sahara"], meta["drill"],
                                meta["seconds"], meta["drill_nonce"], meta["elapsed_seconds"], meta["tests"])
        if payload is None:
            return False
        target = location / "drill.json"
        with _exclusive(target) as out:
            out.write(payload)
        actual = digest(target)
        if actual != hashlib.sha256(payload).hexdigest() or digest(log) != meta["log_sha256"]:
            return False
        meta["drill_report_sha256"] = actual
        return True
    except (OSError, TypeError, ValueError, KeyError):
        return False


def arm_image(kernel: Path, directory: Path) -> Path:
    data = kernel.read_bytes()
    # Alpine arm64 uses Linux EFI zboot. Extract the embedded Image from
    # the verified kernel supplied by the caller, without booting a disk.
    if data[4:8] == b"zimg" and data[24:28] == b"gzip":
        start, length = struct.unpack_from("<II", data, 8)
        if not 0 < start < start + length <= len(data):
            raise ValueError("invalid zboot header")
        decoder = zlib.decompressobj(16 + zlib.MAX_WBITS)
        payload = decoder.decompress(data[start:start + length], 128 << 20)
        if not decoder.eof or payload[56:60] != b"ARM\x64":
            raise ValueError("expected an arm64 Image")
        image = directory / "Image"
        with image.open("xb") as target:
            target.write(payload)
        return image
    if data[56:60] != b"ARM\x64":
        raise ValueError("unknown arm64 kernel format")
    return kernel


def kernel_options(arch: str) -> str:
    # The diskless PC occasionally fails before PID 1 while calibrating
    # the emulated IO-APIC timer. Keep one explicit boot profile per target.
    console = {"amd64": "ttyS0", "arm64": "ttyAMA0"}[arch]
    return f"console={console},115200 rdinit=/init panic=1 loglevel=4" + (" noapic" if arch == "amd64" else "")


def run() -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--arch", choices=("amd64", "arm64"), required=True)
    parser.add_argument("--directory", type=Path, required=True)
    parser.add_argument("--output", type=Path, required=True)
    parser.add_argument("--kernel", type=Path, required=True)
    parser.add_argument("--qemu", type=Path, required=True)
    parser.add_argument("--firmware", type=Path)
    parser.add_argument("--timeout", type=int)
    parser.add_argument("--drill", choices=tuple(DRILLS))
    parser.add_argument("--seconds", choices=(40, 1800), type=int)
    args = parser.parse_args()
    if (args.drill is None) != (args.seconds is None):
        parser.error("supply both --drill and --seconds for an isolated outage run")
    if args.timeout is None:
        args.timeout = {None: 3900, 40: 2400, 1800: 3300}[args.seconds]
    if not 60 <= args.timeout <= 7200:
        parser.error("timeout must be between 60 and 7200 seconds")
    if args.drill and args.timeout <= args.seconds:
        parser.error("timeout must allow the full outage plus startup and reconciliation")
    location = args.output.resolve()
    location.mkdir(mode=0o700, exist_ok=False)
    ramdisk = location / "guest.cpio"
    nonce = secrets.token_hex(16) if args.drill else None
    hashes = make_initramfs(args.directory, ramdisk, args.drill, args.seconds, nonce)
    x86 = args.arch == "amd64"
    kernel = args.kernel.resolve()
    if not x86:
        kernel = arm_image(kernel, location)
    options = kernel_options(args.arch)
    machine = "pc" if x86 else "virt"
    command = [str(args.qemu.resolve()), "-nodefaults", "-no-user-config",
               "-machine", machine, "-cpu", "max",
               "-accel", "tcg", "-smp", "2", "-m", "2048", "-nic", "none",
               "-no-reboot", "-monitor", "none", "-serial", "stdio", "-display", "none",
               "-kernel", str(kernel), "-initrd", str(ramdisk),
               "-append", options]
    if args.firmware:
        command.extend(["-L", str(args.firmware.resolve())])
    meta = {"arch": args.arch, "qemu_sha256": digest(args.qemu), "kernel_sha256": digest(args.kernel),
            "artifacts": hashes, "ramdisk_sha256": digest(ramdisk), "passed": False, "kernel_options": options,
            "environment": "linux_qemu_tcg_ram_only_no_nic", "test_uid": 65534, "ram_mib": 2048,
            "machine": machine, "cpu_model": "max", "cpus": 2}
    if args.drill:
        meta.update(drill=args.drill, seconds=args.seconds, drill_nonce=nonce)
    started = time.monotonic()
    terminal_time = None
    log = location / "guest.log"
    timed_out = threading.Event()
    with (_exclusive(log) if args.drill else log.open("xb")) as out, subprocess.Popen(
        command, cwd=location, stdin=subprocess.DEVNULL, stdout=subprocess.PIPE, stderr=subprocess.STDOUT,
        creationflags=getattr(subprocess, "CREATE_NO_WINDOW", 0),
    ) as process:
        def expire() -> None:
            timed_out.set()
            if process.poll() is None:
                process.kill()

        timer = threading.Timer(args.timeout, expire)
        timer.start()
        try:
            log_limit = 1 << 20 if args.drill else 4 << 20
            stream = iter(lambda: process.stdout.readline(16384), b"")
            for line in stream:
                if not line.endswith(b"\n") or out.tell()+len(line) > log_limit:
                    out.write(b"SAHARA_GUEST_FAILED invalid console framing\n")
                    break
                out.write(line)
                out.flush()
                if line.startswith((b"SAHARA_GUEST_FAILED", b"SAHARA_GUEST_PASSED")):
                    terminal_time = time.monotonic()
                    break
        finally:
            timer.cancel()
            if process.poll() is None:
                process.terminate()
            try:
                process.wait(10)
            except subprocess.TimeoutExpired:
                process.kill()
                process.wait()
            # A host signal-termination diagnostic is normal. A second
            # serial marker, skip or failure queued behind the first is not.
            tail = process.stdout.read(16384)
            if len(tail) >= 16384 or any(token in tail for token in
                    (b"SAHARA_", b"PASS", b"FAIL", b"SKIP", b"=== RUN", b"SUITE ", b"panic:", b"fatal error:")):
                out.write(b"SAHARA_GUEST_FAILED trailing console evidence\n")
    lines = log.read_text(encoding="utf-8", errors="replace").splitlines()
    meta["elapsed_seconds"] = round(time.monotonic()-started, 2)
    meta["timeout"] = timed_out.is_set()
    meta["log_sha256"] = digest(log)
    meta["guest"] = next((s for s in lines if s.startswith("GUEST ")), "")
    meta["tests"] = [s.split()[2] for s in lines if s.startswith("--- PASS: Test")]
    if args.drill:
        meta["elapsed_seconds"] = int(((terminal_time or started) - started) * 1000) / 1000
        meta["tests"] = [t if t in DRILLS.values() else "unexpected" for t in meta["tests"]]
        if not re.fullmatch(r"GUEST linux/(amd64|arm64) kernel=[a-zA-Z0-9._+-]{1,128} test_uid=65534 sha256=[0-9a-f]{64}",
                            meta["guest"]):
            meta["guest"] = ""
        meta["passed"] = accept_drill(location, meta)
        with _exclusive(location / "report.json") as report:
            report.write((json.dumps(meta, indent=2) + "\n").encode("utf-8"))
    else:
        meta["passed"] = not meta["timeout"] and verify_guest(lines, args.arch, hashes["sahara"])
        (location / "report.json").write_text(json.dumps(meta, indent=2) + "\n", encoding="utf-8")
    print(meta["guest"], "passed:", meta["passed"], "tests:", len(meta["tests"]), flush=True)
    if not meta["passed"]:
        for line in lines[-12:]:
            if not args.drill or line.startswith(("SAHARA_GUEST_FAILED", "DRILL ASSERTION ")):
                print(line[:220])
        return 1
    return 0


if __name__ == "__main__":
    raise SystemExit(run())
