#Requires -Version 7.2
[CmdletBinding()]
param(
    [ValidateRange(1, 10)][int]$Rounds = 3,
    [string]$ReportDirectory
)

# Synthetic data, including local loopback clients. Browser and host checks are separate.
$ErrorActionPreference = 'Stop'
if (-not $IsWindows) { throw 'Use the Windows test runner.' }
$originalPath, $originalToolchain, $originalProxy = $env:PATH, $env:GOTOOLCHAIN, $env:GOPROXY
Push-Location -LiteralPath (Split-Path -Parent $PSScriptRoot)
try {
    $env:GOPROXY = 'off'
    $toolroot = go env GOROOT
    if ($LASTEXITCODE -ne 0 -or -not $toolroot) { throw 'Local Go toolchain unavailable' }
    $env:PATH = (Join-Path $toolroot 'bin') + ';' + $env:PATH
    $env:GOTOOLCHAIN = 'local'
    $toolchain = go version
    if ($LASTEXITCODE -ne 0) { throw 'Unable to determine Go version.' }
    $inputs = @(
        $PSCommandPath, './scripts/test-windows.ps1', './go.mod', './go.sum',
        './docs/scenarios/enterprise-purchase-review.json',
        './docs/scenarios/enterprise-artifact-search.json',
        './docs/scenarios/enterprise-inventory-r1.json',
        './docs/scenarios/enterprise-device-inventory.json',
        './docs/scenarios/enterprise-purchase-review-inventory.json',
        './internal/store/workflow_investigation.go',
        './internal/store/business_handoff_evidence.go',
        './internal/store/swarm_reads.go',
        './internal/sensor/swarm_read_delivery.go',
        './internal/control/swarm_investigations.go',
        './internal/swarm/read_results.go',
        './internal/terminal/business_clients_test.go',
        './internal/terminal/business_review_loopback_test.go',
        './internal/terminal/business_revocation_test.go',
        './internal/engine/business_boundary_test.go',
        './internal/engine/business_evidence_cases_test.go',
        './internal/engine/business_receipt_concurrency_test.go',
        './internal/engine/business_late_artifact_test.go',
        './internal/engine/enterprise_workflow_test.go',
        './internal/engine/handoff.go',
        './internal/engine/engine.go',
        './internal/delivery/swarm_reads.go',
        './internal/control/swarm_reads.go',
        './internal/store/retention.go',
        './internal/store/management.go',
        './internal/control/web/swarm.js',
        './internal/control/swarm_investigations_test.go',
        './internal/control/swarm_reads_test.go',
        './internal/terminal/device_client_test.go',
        './internal/sensor/swarm_read_delivery_test.go',
        './internal/store/workflow_investigation_test.go',
        './internal/store/workflow_investigation_recovery_test.go',
        './internal/store/swarm_reads_test.go',
        './internal/store/swarm_read_retention_test.go',
        './internal/federation/summary_loopback_test.go',
        './internal/control/swarm_read_reconnect_test.go'
    )
    $fingerprints = [ordered]@{}
    foreach ($file in $inputs) {
        $key = (Resolve-Path -LiteralPath $file -Relative).Replace('\', '/')
        $fingerprints.Add($key, (Get-FileHash -Algorithm SHA256 -LiteralPath $file).Hash)
    }
    $packages = @(
        './internal/terminal', './internal/swarm', './internal/engine', './internal/scenario',
        './internal/enterprise', './internal/sensor', './internal/control', './internal/store',
        './internal/workflow', './internal/federation', './internal/hivm', './internal/lureproto',
        './internal/app', './eval/study'
    )
    $names = @(
        'ShellSemantics', 'VirtualReadingAndDirectoryState'
        'UptimeSharedMonotonicOrigin', 'ResourceCatalogCoverage'
        'ResourceLanguages', 'ResourceBusinessReferences'
        'SiteGraphs', 'DirectoryIsolation'
        'EnterpriseWorkflowRetainsViewsAcrossProtocols', 'SharedBusinessCommitRestartRestore'
        'SyntheticEnterpriseRelease', 'RollingCalendarKeepsItsPrefixAndPlacement'
        'ReviewProjectionHistoryAndAccess', 'MCPReadOnlyCatalogAndEvidence'
        'PurchaseResourceWithdrawal', 'SwarmPurchaseReconciliationAndGuard'
        'ScenarioCalendarZonesAndSnapshots', 'EnterpriseInventoryBinding'
        'InventoryGraphEvidence', 'InventoryGraphAppliedDependencies'
        'InventoryReplicaContinuation', 'UnresolvedParentsKeepEventsAndNeverConfirmHandoff'
        'OfflineReplayRecovery', 'OfflineTimeAndRevocation'
        'PoolBudgetIsAggregate', 'PoolQuarantineRecoversOnlyAfterVerifiedDestructionAndEnable'
        'PoolCleansUpPartialLaunchAndInterruptedReservation', 'ScopedReplayDurablyRecordsResultBeforeRemovingStage'
        'SwarmPoolEvidenceBinding', 'IndependentDomainContracts'
        'NodeClockWallTimeAndUptime', 'NodeClockPersistsAcrossReconnectAndServiceRestart'
        'NodeClockRefusesInvalidRecord', 'SiteTerminalBootSnapshotAndRestart'
        'DateUnixAndRejectedFormat', 'FindTypeNameAndRejection'
        'FileStateConnectionAndOwner', 'FileStateQuotaAndAtomicity'
        'FileStateTimeAndRevision', 'FileStateTreeByteBudget'
        'ServiceProjectionTransitions', 'ServiceProjectionPreflight'
        'ResourceCapabilities', 'ArtifactPublicManifest'
        'ArtifactBindingReadinessAndWithdrawal', 'ArtifactBindingRequiresEligibleBundle'
        'SharedOrderIndependentTasks', 'TenantGraphsAfterDeviceRotation'
        'HandoffEvidenceLateArrivalAndWithdrawal', 'InventoryHandoffHistorySnapshot'
        'EnterpriseInventoryHandoffExport', 'CrossSiteSummaryReconnectAndRevocation'
        'BindingDependencyIsNotAnObservation', 'SwarmPreflightChecksBeyondTrialNode'
        'SwarmPreflightAndCommitRecheck', 'CatalogSnapshotPinnedPages'
        'CatalogSnapshotSearchAndDetail', 'SwarmCatalogSearchAndPagination'
        'SnapshotRoleWithdrawalKeepsPriorProof', 'IdentityHistoryAndBoundaries'
        'SwarmReadRetention', 'SwarmReadNegotiation'
        'SwarmReadOutcomes', 'WorkCatalogSharedViews'
        'WorkCatalogRecompilesAndRejectsBrokenLinks', 'CalendarClosureValidation'
        'CalendarThirtyBusinessDays', 'ScenarioCalendarClosedDates'
        'PurchaseSixCheckpoints', 'ReviewMatrix'
        'ReviewInputAndScope', 'WorkflowHandoffAuthority'
        'WorkflowTimelineProjectionParity', 'AssociationArchivedTruthAndTiming'
        'SummaryRestoreCorrections', 'SummaryVerifiedCoverage'
        'SummaryClosedFields', 'AssociationRevisionWatermarks'
        'DeviceHandoffLoopbackClients', 'DeviceHandoffTLSLoopbackClients'
        'OpenSSHReviewPolicyWithdrawal', 'SSHExecPTYIsolationAndEncryptedEvidence'
        'WorkflowInvestigationLateOriginAndReopen', 'WorkflowInvestigationLiveRetention'
        'WorkflowInvestigationExpiryRotationAndRevocation', 'WorkflowInvestigationAtomicRetryAndTableLoss'
        'WorkflowInvestigationRequiresBothEnvelopes', 'WorkflowInvestigationPairedRecovery'
        'SwarmInvestigationHistory', 'SwarmReadReplicaAndRetention'
        'SwarmReadHistoryOwnershipAndAtomicity', 'SwarmReadReconnectAndLostAcknowledgement'
        'SwarmReadRestartAndReplay', 'SwarmReadOfflineOriginalFirst'
        'SwarmReadIsolateRejectedRecord', 'SwarmReadStorageFailureAndInterruption'
        'SwarmReadBoundedAdmission', 'SwarmReadBatchValidation'
        'SwarmReadRequiresExactAcknowledgement', 'SwarmReadRetentionPlan'
        'SwarmReadHistoryLayoutLoss', 'SwarmReadRejectMalformedHistory'
        'SwarmReadPruneAudit', 'BusinessReviewLoopback'
        'BusinessReviewWithdrawal', 'BusinessSnapshotBoundaries'
        'BusinessIndependentOrders', 'BusinessReceiptEvidenceGaps'
        'BusinessReceiptConcurrency', 'CrossSiteSummaryLoopbackRecovery'
        'ManagementReplicaRecovery'
        'BusinessArtifactDelayedEvidence'
    )
    $pattern = '^Test(' + ($names -join '|') + ')$'
    $expected = @($names | ForEach-Object { "Test$_" })
    foreach ($line in 'purchase', 'build') {
        foreach ($n in 1..6) {
            $expected += 'TestReviewMatrix/case-{0}-{1:d2}' -f $line, $n
        }
    }
    $matrixCount = $expected.Count - $names.Count
    foreach ($template in 'purchase-review', 'artifact-search') {
        foreach ($suite in 'BusinessReviewLoopback', 'BusinessReviewWithdrawal', 'BusinessSnapshotBoundaries',
                            'BusinessReceiptConcurrency', 'EnterpriseWorkflowRetainsViewsAcrossProtocols') {
            $expected += "Test$suite/$template"
        }
        foreach ($lost in 'web', 'join', 'preview', 'withdraw', 'receipt') {
            if ($lost -ne 'receipt') {
                $expected += "TestBusinessReceiptEvidenceGaps/$template/$lost/replay=false"
            }
            $expected += "TestBusinessReceiptEvidenceGaps/$template/$lost/replay=true"
        }
    }
    $integrationCount = $expected.Count - $names.Count - $matrixCount
    # Link each synthetic case to separate checks in the client, engine or
    # persistence layer. A single test may supply evidence for several cases.
    $checks = [ordered]@{}
    foreach ($line in 'purchase', 'build') {
        $template = if ($line -eq 'purchase') { 'purchase-review' } else { 'artifact-search' }
        $chain = "TestEnterpriseWorkflowRetainsViewsAcrossProtocols/$template"
        $checks["case-$line-01"] = @("TestBusinessReviewLoopback/$template")
        $checks["case-$line-02"] = @("TestBusinessReviewWithdrawal/$template", $chain)
        $checks["case-$line-03"] = @("TestBusinessSnapshotBoundaries/$template")
        if ($line -eq 'purchase') {
            $checks["case-$line-04"] = @('TestBusinessIndependentOrders')
        } else {
            $checks["case-$line-03"] += 'TestBusinessArtifactDelayedEvidence'
            $checks["case-$line-04"] = @($chain)
        }
        $checks["case-$line-05"] = @($expected | Where-Object { $_ -like "TestBusinessReceiptEvidenceGaps/$template/*" })
        if ($checks["case-$line-05"].Count -ne 9) { throw "Incomplete evidence checks for $line" }
        $checks["case-$line-06"] = @("TestBusinessReceiptConcurrency/$template", "TestBusinessSnapshotBoundaries/$template")
    }
    foreach ($case in @($checks.Keys)) {
        $checks[$case] = @("TestReviewMatrix/$case") + $checks[$case]
        foreach ($test in $checks[$case]) {
            if ($test -cnotin $expected) { throw "Untracked test $test" }
        }
    }
    if ($ReportDirectory) {
        if (Test-Path -LiteralPath $ReportDirectory) { throw 'Choose a new report directory for this run.' }
        $folder = New-Item -ItemType Directory -Path $ReportDirectory
        $caseRows = [System.Collections.Generic.List[string]]::new()
    }
    foreach ($round in 1..$Rounds) {
        $start = [datetime]::UtcNow
        $outcomes = [System.Collections.Generic.List[object]]::new()
        $problems = [System.Collections.Generic.List[string]]::new()
        $seen = [System.Collections.Generic.HashSet[string]]::new([StringComparer]::Ordinal)
        Write-Host "P0 round $round/$Rounds, $toolchain"
        & ./scripts/test-windows.ps1 -Packages (@('-p=3', '-json', "-run=$pattern") + $packages) | ForEach-Object {
            $entry = ConvertFrom-Json -InputObject $_
            if ($entry.Action -eq 'output' -and $entry.Output -match 'FAIL|_test.go:|catalog=|panic:') {
                Write-Host $entry.Output.TrimEnd()
            }
            if ($entry.Action -in 'pass', 'skip', 'fail' -and $entry.Test) {
                if ($entry.Action -ne 'pass') { $problems.Add("$($entry.Action) $($entry.Package) $($entry.Test)") }
                if (-not $seen.Add($entry.Test)) { $problems.Add("Duplicate result for $($entry.Test)") }
                if ($entry.Test -cin $expected) {
                    $outcomes.Add([ordered]@{
                        package = $entry.Package
                        test = $entry.Test
                        result = $entry.Action
                        seconds = $entry.Elapsed
                    })
                }
            }
        }
        $missing = @($expected | Where-Object { -not $seen.Contains($_) })
        if ($problems.Count) { throw ($problems -join ', ') }
        if ($missing.Count -or $outcomes.Count -ne $expected.Count) { throw "Missing or duplicate tests $missing" }
        foreach ($file in $inputs) {
            $key = (Resolve-Path -LiteralPath $file -Relative).Replace('\', '/')
            if ((Get-FileHash -Algorithm SHA256 -LiteralPath $file).Hash -ne $fingerprints[$key]) {
                throw "Test input changed during execution: $file"
            }
        }
        $report = [ordered]@{
            scope = 'local-synthetic-p0'
            round = $round
            started_utc = $start
            completed_utc = [datetime]::UtcNow
            go = $toolchain
            inputs_sha256 = $fingerprints
            top_level = $names.Count
            review_subtests = $matrixCount
            integration_subtests = $integrationCount
            case_evidence = $checks
            results = @($outcomes | Sort-Object { $_.test })
        }
        if ($ReportDirectory) {
            $path = Join-Path $folder.FullName "round-$round.json"
            $report | ConvertTo-Json -Depth 5 | Set-Content -LiteralPath $path -Encoding utf8
            foreach ($case in $checks.Keys) {
                $results = @($report.results | Where-Object { $_.test -cin $checks[$case] })
                if ($results.Count -ne $checks[$case].Count) { throw "Incomplete case report for $case" }
                $caseRows.Add(([ordered]@{
                    case = $case
                    round = $round
                    scope = $report.scope
                    standard = 'docs/honeynet-consistency-upgrade.zh-CN.md#6.3'
                    evidence = "round-$round.json"
                    result = 'pass'
                    checks = $results
                } | ConvertTo-Json -Compress -Depth 5))
            }
        }
        Write-Host "PASS $($names.Count) top-level tests, $matrixCount review cases and $integrationCount business subtests"
    }
    if ($ReportDirectory) {
        $caseRows | Set-Content -LiteralPath (Join-Path $folder.FullName 'cases.jsonl') -Encoding utf8
    }
} finally {
    $env:PATH, $env:GOTOOLCHAIN, $env:GOPROXY = $originalPath, $originalToolchain, $originalProxy
    Pop-Location
}
