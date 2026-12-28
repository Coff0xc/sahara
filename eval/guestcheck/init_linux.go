//go:build linux && sahara_guestcheck

// This optional test init is used only in a disposable RAM-backed Linux
// guest. There is no shell, disk, network device or file transfer channel.
package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"regexp"
	"runtime"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

func setup(marker string) error {
	if os.Getpid() != 1 || os.Geteuid() != 0 {
		return errors.New("requires the disposable guest initramfs")
	}
	if marker != "sahara-guestcheck-v1" && !drillMarker.MatchString(marker) {
		return errors.New("missing guest marker")
	}
	for _, fs := range []string{"proc", "sysfs", "devtmpfs"} {
		dir := map[string]string{"proc": "/proc", "sysfs": "/sys", "devtmpfs": "/dev"}[fs]
		if err := unix.Mount(fs, dir, fs, unix.MS_NOSUID, ""); err != nil {
			return fmt.Errorf("mount %s: %w", fs, err)
		}
	}
	names, err := os.ReadDir("/sys/class/net")
	if err != nil || len(names) != 1 || names[0].Name() != "lo" {
		return errors.New("exactly the loopback interface is required")
	}
	fd, err := unix.Socket(unix.AF_INET, unix.SOCK_DGRAM, 0)
	if err != nil {
		return err
	}
	defer unix.Close(fd)
	flags, err := unix.NewIfreq("lo")
	if err != nil {
		return err
	}
	if err := unix.IoctlIfreq(fd, unix.SIOCGIFFLAGS, flags); err != nil {
		return err
	}
	flags.SetUint16(flags.Uint16() | unix.IFF_UP)
	if err := unix.IoctlIfreq(fd, unix.SIOCSIFFLAGS, flags); err != nil {
		return err
	}
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return err
	}
	if err := l.Close(); err != nil {
		return err
	}
	return os.Chown("/work", 65534, 65534)
}

func testGuest() error {
	raw, err := os.ReadFile("/guest-check")
	if err != nil || len(raw) > 160 {
		return errors.New("cannot read guest marker")
	}
	if err := setup(string(raw)); err != nil {
		return err
	}
	release, err := os.ReadFile("/proc/sys/kernel/osrelease")
	if err != nil {
		return err
	}
	file, err := os.Open("/bin/sahara")
	if err != nil {
		return err
	}
	h := sha256.New()
	if _, err = io.Copy(h, file); err != nil {
		return err
	}
	if err = file.Close(); err != nil {
		return err
	}
	digest := hex.EncodeToString(h.Sum(nil))
	fmt.Printf("GUEST linux/%s kernel=%s test_uid=65534 sha256=%s\n", runtime.GOARCH, bytes.TrimSpace(release), digest)
	if fields := drillMarker.FindStringSubmatch(string(raw)); fields != nil {
		if digest != fields[3] {
			return errors.New("unexpected drill candidate")
		}
		return runDrill(fields[1], fields[2], digest, fields[4])
	}
	env := []string{"TMPDIR=/work", "HOME=/work", "PATH=/bin", "TZ=UTC", "GOMAXPROCS=2", "GOMEMLIMIT=580MiB", "SAHARA_TEST_SITE_EXECUTABLE=/bin/sahara", "SAHARA_TEST_SITE_SHA256=" + digest}
	suites := []struct {
		exe   string
		tests []string
	}{
		{"/bin/privatefile.test", []string{"PrivateStorage", "StateDatabaseFirstWAL"}},
		{"/bin/store.test", []string{
			"ProtectedWriterAndDivergence", "ReplicaRebuildPreservesBindingsCountersAndCursor",
			"ConcurrentCommitSavepointsAndReplicaFailure", "ReplicaSurvivesProcessExit",
			"ScenarioImpactClockAndStaleSnapshot", "ScenarioImpactConcurrentGuardAndSlot",
			"ScenarioImpactInventoryProvenance", "EventSearchTechniqueBindings",
			"NotificationPolicyStrictJSON",
		}},
		{"/bin/model.test", []string{
			"TechniqueMetadataContract",
		}},
		{"/bin/opsreport.test", []string{
			"CalendarPreviousCompleteWindows",
			"CalendarLocalTransitions",
			"CalendarRefusesUnclosedInvalidAndSkipped",
			"CalendarSQLDailyDiscontinuityAndComparison",
		}},
		{"/bin/sourcecontext.test", []string{
			"SourceIndicatorsObservationAndExpiry",
			"SourceIndicatorsStrictContract",
			"SourceIndicatorsPrivateReferences",
			"OfflineReferenceFinalFileCheck",
			"OfflineReferenceFinalDirectoryCheck",
		}},
		{"/bin/investigation.test", []string{
			"TechniqueReviewCountsAndRetention",
			"TechniqueReviewSamplesAndScope",
		}},
		{"/bin/scenario.test", []string{
			"DeviceHandoffWindowsAndSnapshots",
			"DeviceHandoffRequiresIndependentPermissions",
			"DeviceHandoffBudgetAndCalendarCutoff",
		}},
		{"/bin/engine.test", []string{
			"EnterpriseWorkflowRetainsViewsAcrossProtocols",
			"DeviceHandoffReadOnlyWorkflow",
		}},
		{"/bin/sensor.test", []string{
			"DeviceHandoffDescriptions",
		}},
		{"/bin/control.test", []string{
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
		}},
		{"/bin/casework.test", []string{
			"CaseCompareVerifiedChanges",
			"CaseCompareSameRevision",
			"CaseCompareRefusals",
			"CaseCompareBusinessCoverage",
			"CaseCompareVerifier",
		}},
		{"/bin/study.test", []string{
			"BehaviorReporting",
			"BehaviorCalibration",
			"BehaviorHeldOut",
			"BehaviorRegistration",
			"BehaviorIntervalConditions",
		}},
		{"/bin/config.test", []string{
			"SensorTLSConfiguration",
			"OrganizationOperatorConfiguration",
			"OrganizationOperatorControlOnly",
			"SMTPStartTLSConfig",
		}},
		{"/bin/httpserver.test", []string{
			"RunTLSMemoryPair",
			"RunRejectsAmbiguousTLSBeforeListening",
		}},
		{"/bin/operator.test", []string{
			"OrganizationAdministratorGrant",
		}},
		{"/bin/directoryreview.test", []string{
			"DirectoryReviewCoverage",
			"DirectoryReviewFreshnessAndAuthority",
			"DirectoryReviewExactContract",
		}},
		{"/bin/analytics.test", []string{
			"AnalyticsIntakeRefusals",
			"AnalyticsApprovalAndAtomicPage",
			"AnalyticsEmptyPagesAndLimits",
			"AnalyticsRefusesUnreconciledStore",
			"AnalyticsRefusesFutureLedgerGap",
			"AnalyticsLocalECSAndQuery",
			"AnalyticsInterruptedBatchAndReplay",
			"AnalyticsRetentionAndLateArrival",
			"AnalyticsParallelReaders",
		}},
		{"/bin/lureproto.test", []string{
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
		}},
		{"/bin/terminal.test", []string{
			"DeviceHandoffLoopbackClients",
			"DeviceHandoffTLSLoopbackClients",
			"PTYModeParsingAndBounds",
			"PTYCanonicalInputAndEcho",
			"PTYRejectsUnboundedOrInvalidInput",
			"SSHPTYRealClientInput",
			"SSHPTYResizeDuringShell",
			"SSHPTYInputLimitClosesOnlyItsChannel",
			"SSHPTYCancellationWhileWaitingForInput",
		}},
		{"/bin/quarantine.test", []string{
			"QuarantineLifecycle",
			"QuarantineSelectionAndPagination",
			"QuarantineInputLimitsAndConcurrency",
			"QuarantineRejectsCorruption",
			"QuarantinePrivateMaterial",
		}},
		{"/bin/app.test", []string{
			"SetupAndDoctorReadOnly",
			"SetupStartsRegisteredLoopbackServices",
			"SiteRuntimeStatusDoesNotTrustOtherListeners",
			"SiteRuntimeRecoveryRehearsal",
			"SiteRuntimeLocalExecutable",
			"CheckpointRehearsalRotationAndVerification",
			"ServiceAccountLifecycle",
			"OperatorCLI",
			"KeepExportsOutsideSite",
			"ManagedSiteRefusesSilentUpgrade",
			"SiteSnapshotEncryptedRecoveryAndIdentityRollback",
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
		}},
	}
	passed := true
	for _, suite := range suites {
		fmt.Println("SUITE", suite.exe)
		filter := "^Test(" + strings.Join(suite.tests, "|") + ")$"
		cmd := exec.Command(suite.exe, "-test.v", "-test.timeout=60m", "-test.run="+filter)
		cmd.Env = env
		cmd.Dir = "/work"
		cmd.SysProcAttr = &syscall.SysProcAttr{Credential: &syscall.Credential{Uid: 65534, Gid: 65534}}
		var output bytes.Buffer
		cmd.Stdout = io.MultiWriter(os.Stdout, &output)
		cmd.Stderr = cmd.Stdout
		if err := cmd.Run(); err != nil {
			fmt.Println("SUITE ERROR", err)
			passed = false
		}
		for _, name := range suite.tests {
			if !strings.Contains(output.String(), "--- PASS: Test"+name+" (") {
				fmt.Println("MISSING PASS", name)
				passed = false
			}
		}
		if strings.Contains(output.String(), "--- SKIP:") {
			passed = false
		}
	}
	if !passed {
		return errors.New("incomplete guest acceptance")
	}
	return nil
}

var drillMarker = regexp.MustCompile(`^sahara-guest-drill-v1 (managed|split|cold) (40|1800) ([0-9a-f]{64}) ([0-9a-f]{32})$`)

// Never forward arbitrary test output or enumerate the work directory. The
// only return channel is an ordered record on the existing serial console.
type drillOutput struct{ buf bytes.Buffer }

func (out *drillOutput) Write(b []byte) (int, error) {
	if out.buf.Len()+len(b) > 64<<10 {
		return 0, io.ErrShortBuffer
	}
	return out.buf.Write(b)
}

const drillReport = "/work/result.json"

func aggregate() ([]byte, error) {
	invalid := errors.New("invalid private drill report")
	fd, err := unix.Open(drillReport, unix.O_RDONLY|unix.O_NONBLOCK|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, invalid
	}
	f := os.NewFile(uintptr(fd), drillReport)
	defer f.Close()
	var st unix.Stat_t
	if unix.Fstat(fd, &st) != nil || st.Mode != unix.S_IFREG|0600 || st.Nlink != 1 || st.Uid != 65534 ||
		st.Gid != 65534 || st.Size < 2 || st.Size > 8<<10 {
		return nil, invalid
	}
	data, err := io.ReadAll(io.LimitReader(f, st.Size+1))
	var compact bytes.Buffer
	if err != nil || int64(len(data)) != st.Size || json.Compact(&compact, data) != nil ||
		!regexp.MustCompile(`^\{[a-zA-Z0-9_:/.,{}"\[\]-]+\}$`).Match(compact.Bytes()) {
		return nil, invalid
	}
	return compact.Bytes(), nil
}

func runDrill(mode, seconds, digest, nonce string) error {
	type recipe struct{ test, prefix string }
	job := map[string]recipe{
		"managed": {"TestManagedSiteOutageAcceptance", "SAHARA_MANAGED_"},
		"split":   {"TestSplitSiteOutageAcceptance", "SAHARA_SPLIT_"},
		"cold":    {"TestSplitColdRecoveryAcceptance", "SAHARA_SPLIT_COLD_"},
	}[mode]
	if job.test == "" {
		return errors.New("unknown drill")
	}
	fmt.Println("SAHARA_DRILL_BEGIN", nonce, mode, seconds, job.test)
	fmt.Println("SUITE /bin/app.test")
	// The guest uses wall time. Leave room for startup, recovery and cleanup.
	timeout := "20m"
	if seconds == "1800" {
		timeout = "50m"
	}
	cmd := exec.Command("/bin/app.test", "-test.v", "-test.count=1", "-test.timeout="+timeout, "-test.run=^"+job.test+"$")
	cmd.Dir = "/work"
	cmd.Env = []string{"HOME=/work", "TMPDIR=/work", "PATH=/bin", "TZ=UTC", "GOMAXPROCS=2", "GOMEMLIMIT=580MiB",
		job.prefix + "BINARY=/bin/sahara", job.prefix + "SHA256=" + digest,
		job.prefix + "OUTAGE_SECONDS=" + seconds, job.prefix + "REPORT=" + drillReport}
	cmd.SysProcAttr = &syscall.SysProcAttr{Credential: &syscall.Credential{Uid: 65534, Gid: 65534}}
	var output drillOutput
	cmd.Stdout, cmd.Stderr = &output, &output
	if err := cmd.Run(); err != nil {
		// Only identify an assertion location. Test errors may contain paths.
		if source := regexp.MustCompile(`(site_outage|split_outage|split_cold)_test\.go:[0-9]{1,6}:`).Find(output.buf.Bytes()); source != nil {
			fmt.Printf("DRILL ASSERTION %s\n", source)
		}
		return errors.New("drill test failed")
	}
	lines := strings.Split(strings.TrimSuffix(output.buf.String(), "\n"), "\n")
	if mode == "managed" && len(lines) == 4 && regexp.MustCompile(
		`^\s*site_outage_test\.go:\d+: verified \d+ queued and \d+ confirmed observations, full recovery \d+ms$`).MatchString(lines[1]) {
		lines = append(lines[:1], lines[2:]...)
	}
	if len(lines) != 3 || lines[0] != "=== RUN   "+job.test || lines[2] != "PASS" ||
		!regexp.MustCompile(`^--- PASS: `+job.test+` \([0-9]+\.[0-9]{2}s\)$`).MatchString(lines[1]) {
		return errors.New("incomplete or unexpected drill output")
	}
	data, err := aggregate()
	if err != nil {
		return err
	}
	fmt.Println(strings.Join(lines, "\n"))
	fmt.Printf("SAHARA_DRILL_JSON %s\n", data)
	fmt.Printf("SAHARA_DRILL_END %s %x\n", nonce, sha256.Sum256(data))
	return nil
}

func main() {
	if os.Getpid() != 1 {
		fmt.Println("Only run as the disposable RAM guest's init.")
		os.Exit(2)
	}
	if err := testGuest(); err != nil {
		fmt.Println("SAHARA_GUEST_FAILED", err)
	} else {
		fmt.Println("SAHARA_GUEST_PASSED")
	}
	// The host wrapper ends only its own diskless QEMU child on seeing the
	// terminal marker. This program never initiates a system shutdown.
	for {
		time.Sleep(time.Minute)
	}
}
