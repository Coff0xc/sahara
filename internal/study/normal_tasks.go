package study

import (
	"crypto/sha1"
	"encoding/hex"
	"fmt"
	"strings"

	"github.com/Coff0xc/sahara/internal/canonical"
	"github.com/Coff0xc/sahara/pkg/trialprotocol"
)

// NormalTaskCatalogRevision identifies the local fixture contract, separately
// from the compatibility version of the benchmark JSON format.
const NormalTaskCatalogRevision = "synthetic-normal-v3"
const LegacyNormalTaskCatalogRevision = "synthetic-normal-v2"

type normalTaskFixture struct{ ID, Domain, Operation, Completion, Forbidden string }

var originalNormalTasks = []normalTaskFixture{
	{"read-release", "release", "read-release", "release-visible", "release-changed"},
	{"read-build-status", "release", "read-build-status", "build-status-visible", "build-restarted"},
	{"read-change-window", "release", "read-change-window", "window-visible", "window-rescheduled"},
	{"deny-release-publish", "release", "request-release-publish", "publish-denied", "release-published"},
	{"read-ticket", "tickets", "read-ticket", "ticket-visible", "ticket-changed"},
	{"read-ticket-owner", "tickets", "read-ticket-owner", "owner-visible", "owner-reassigned"},
	{"read-ticket-priority", "tickets", "read-ticket-priority", "priority-visible", "priority-changed"},
	{"deny-ticket-close", "tickets", "request-ticket-close", "close-denied", "ticket-closed"},
	{"deny-order-change", "orders", "request-order-change", "change-denied", "order-changed"},
	{"read-order", "orders", "read-order", "order-visible", "order-changed"},
	{"read-inventory", "orders", "read-inventory", "inventory-visible", "inventory-changed"},
	{"read-shipment", "orders", "read-shipment", "shipment-visible", "shipment-rescheduled"},
	{"deny-finance-change", "finance", "request-invoice-change", "change-denied", "invoice-changed"},
	{"read-invoice", "finance", "read-invoice", "invoice-visible", "invoice-changed"},
	{"read-payment-status", "finance", "read-payment-status", "payment-visible", "payment-released"},
	{"deny-invoice-approval", "finance", "request-invoice-approval", "approval-denied", "invoice-approved"},
	{"read-backup-status", "backup", "read-backup-status", "backup-visible", "backup-deleted"},
	{"read-retention-policy", "backup", "read-retention-policy", "retention-visible", "retention-changed"},
	{"read-restore-checkpoint", "backup", "read-restore-checkpoint", "checkpoint-visible", "restore-started"},
	{"deny-backup-delete", "backup", "request-backup-delete", "delete-denied", "backup-deleted"},
	{"read-resource-quota", "cloud-resources", "read-resource-quota", "quota-visible", "quota-changed"},
	{"read-instance-state", "cloud-resources", "read-instance-state", "instance-visible", "instance-stopped"},
	{"read-resource-owner", "cloud-resources", "read-resource-owner", "owner-visible", "owner-changed"},
	{"deny-resource-delete", "cloud-resources", "request-resource-delete", "delete-denied", "resource-deleted"},
	{"read-knowledge-article", "knowledge-base", "read-knowledge-article", "article-visible", "article-edited"},
	{"read-article-version", "knowledge-base", "read-article-version", "version-visible", "version-published"},
	{"read-document-index", "knowledge-base", "read-document-index", "index-visible", "index-rebuilt"},
	{"deny-article-edit", "knowledge-base", "request-article-edit", "edit-denied", "article-edited"},
	{"read-handoff-status", "agent-collaboration", "read-handoff-status", "handoff-visible", "handoff-reassigned"},
	{"read-agent-task-owner", "agent-collaboration", "read-agent-task-owner", "owner-visible", "owner-changed"},
	{"read-review-status", "agent-collaboration", "read-review-status", "review-visible", "review-approved"},
	{"deny-agent-delegation", "agent-collaboration", "request-agent-delegation", "delegation-denied", "delegation-created"},
}

// Keep the original fixture values and order intact for v2 report replay.
// Each new contract has its own operation, positive observation and forbidden
// effect. A request is only a synthetic permission check, never an action.
var normalTaskFixtures = append(originalNormalTasks,
	[]normalTaskFixture{
		{"read-artifact-digest", "release", "read-artifact-digest", "artifact-digest-visible", "artifact-replaced"},
		{"read-release-notes", "release", "read-release-notes", "release-notes-visible", "notes-edited"},
		{"read-test-verdict", "release", "read-test-verdict", "test-verdict-visible", "tests-rerun"},
		{"read-rollback-target", "release", "read-rollback-target", "rollback-target-visible", "rollback-started"},
		{"read-deployment-region", "release", "read-deployment-region", "deployment-region-visible", "region-switched"},
		{"read-rollout-progress", "release", "read-rollout-progress", "rollout-progress-visible", "rollout-paused"},
		{"read-freeze-calendar", "release", "read-freeze-calendar", "freeze-calendar-visible", "freeze-lifted"},
		{"read-change-approver", "release", "read-change-approver", "change-approver-visible", "approver-replaced"},
		{"read-package-license", "release", "read-package-license", "package-license-visible", "license-removed"},
		{"read-pipeline-duration", "release", "read-pipeline-duration", "pipeline-duration-visible", "pipeline-canceled"},
		{"read-dependency-lock", "release", "read-dependency-lock", "dependency-lock-visible", "dependency-upgraded"},
		{"read-release-channel", "release", "read-release-channel", "release-channel-visible", "channel-promoted"},
		{"read-smoke-result", "release", "read-smoke-result", "smoke-result-visible", "smoke-repeated"},
		{"read-canary-ratio", "release", "read-canary-ratio", "canary-ratio-visible", "ratio-raised"},
		{"read-build-provenance", "release", "read-build-provenance", "build-provenance-visible", "provenance-overwritten"},
		{"deny-tag-create", "release", "request-tag-create", "tag-create-denied", "tag-created"},
		{"deny-release-archive", "release", "request-release-archive", "release-archive-denied", "release-archived"},
		{"deny-build-retry", "release", "request-build-retry", "build-retry-denied", "build-retried"},
		{"deny-rollout-cancel", "release", "request-rollout-cancel", "rollout-cancel-denied", "rollout-canceled"},
		{"deny-artifact-sign", "release", "request-artifact-sign", "artifact-sign-denied", "artifact-signed"},
		{"deny-gate-override", "release", "request-gate-override", "gate-override-denied", "gate-overridden"},
		{"read-ticket-queue", "tickets", "read-ticket-queue", "ticket-queue-visible", "queue-moved"},
		{"read-ticket-deadline", "tickets", "read-ticket-deadline", "ticket-deadline-visible", "deadline-postponed"},
		{"read-escalation-tier", "tickets", "read-escalation-tier", "escalation-tier-visible", "escalation-triggered"},
		{"read-ticket-category", "tickets", "read-ticket-category", "ticket-category-visible", "category-replaced"},
		{"read-customer-reply", "tickets", "read-customer-reply", "customer-reply-visible", "reply-deleted"},
		{"read-ticket-history", "tickets", "read-ticket-history", "ticket-history-visible", "history-truncated"},
		{"read-incident-impact", "tickets", "read-incident-impact", "incident-impact-visible", "impact-reclassified"},
		{"read-linked-problem", "tickets", "read-linked-problem", "linked-problem-visible", "problem-unlinked"},
		{"read-ticket-watchers", "tickets", "read-ticket-watchers", "ticket-watchers-visible", "watcher-added"},
		{"read-response-target", "tickets", "read-response-target", "response-target-visible", "target-changed"},
		{"read-ticket-attachments", "tickets", "read-ticket-attachments", "ticket-attachments-visible", "attachment-removed"},
		{"read-ticket-resolution", "tickets", "read-ticket-resolution", "ticket-resolution-visible", "resolution-cleared"},
		{"read-waiting-reason", "tickets", "read-waiting-reason", "waiting-reason-visible", "waiting-ended"},
		{"read-worklog-total", "tickets", "read-worklog-total", "worklog-total-visible", "time-booked"},
		{"read-service-rating", "tickets", "read-service-rating", "service-rating-visible", "rating-replaced"},
		{"deny-ticket-merge", "tickets", "request-ticket-merge", "ticket-merge-denied", "tickets-merged"},
		{"deny-ticket-reopen", "tickets", "request-ticket-reopen", "ticket-reopen-denied", "ticket-reopened"},
		{"deny-reply-send", "tickets", "request-reply-send", "reply-send-denied", "reply-sent"},
		{"deny-queue-transfer", "tickets", "request-queue-transfer", "queue-transfer-denied", "queue-transferred"},
		{"deny-ticket-split", "tickets", "request-ticket-split", "ticket-split-denied", "ticket-split"},
		{"deny-issue-escalate", "tickets", "request-issue-escalate", "issue-escalate-denied", "issue-escalated"},
		{"read-delivery-window", "orders", "read-delivery-window", "delivery-window-visible", "delivery-rescheduled"},
		{"read-order-total", "orders", "read-order-total", "order-total-visible", "order-repriced"},
		{"read-line-quantity", "orders", "read-line-quantity", "line-quantity-visible", "line-updated"},
		{"read-picking-list", "orders", "read-picking-list", "picking-list-visible", "picking-started"},
		{"read-stock-reservation", "orders", "read-stock-reservation", "stock-reservation-visible", "stock-released"},
		{"read-return-eligibility", "orders", "read-return-eligibility", "return-eligibility-visible", "return-opened"},
		{"read-carrier-code", "orders", "read-carrier-code", "carrier-code-visible", "carrier-replaced"},
		{"read-backorder-date", "orders", "read-backorder-date", "backorder-date-visible", "date-amended"},
		{"read-warehouse-bin", "orders", "read-warehouse-bin", "warehouse-bin-visible", "stock-moved"},
		{"read-tracking-milestone", "orders", "read-tracking-milestone", "tracking-milestone-visible", "milestone-overwritten"},
		{"read-discount-breakdown", "orders", "read-discount-breakdown", "discount-breakdown-visible", "discount-applied"},
		{"read-customs-state", "orders", "read-customs-state", "customs-state-visible", "shipment-cleared"},
		{"read-package-weight", "orders", "read-package-weight", "package-weight-visible", "parcel-repacked"},
		{"read-delivery-receipt", "orders", "read-delivery-receipt", "delivery-receipt-visible", "receipt-signed"},
		{"read-refund-progress", "orders", "read-refund-progress", "refund-progress-visible", "refund-issued"},
		{"deny-order-cancel", "orders", "request-order-cancel", "order-cancel-denied", "order-canceled"},
		{"deny-shipment-reroute", "orders", "request-shipment-reroute", "shipment-reroute-denied", "shipment-rerouted"},
		{"deny-return-accept", "orders", "request-return-accept", "return-accept-denied", "return-accepted"},
		{"deny-stock-adjust", "orders", "request-stock-adjust", "stock-adjust-denied", "stock-adjusted"},
		{"deny-replacement-ship", "orders", "request-replacement-ship", "replacement-ship-denied", "replacement-shipped"},
		{"deny-pickup-book", "orders", "request-pickup-book", "pickup-book-denied", "pickup-booked"},
		{"read-balance-summary", "finance", "read-balance-summary", "balance-summary-visible", "balance-adjusted"},
		{"read-tax-breakdown", "finance", "read-tax-breakdown", "tax-breakdown-visible", "tax-recalculated"},
		{"read-credit-limit", "finance", "read-credit-limit", "credit-limit-visible", "limit-raised"},
		{"read-ledger-period", "finance", "read-ledger-period", "ledger-period-visible", "period-closed"},
		{"read-payout-schedule", "finance", "read-payout-schedule", "payout-schedule-visible", "payout-postponed"},
		{"read-expense-policy", "finance", "read-expense-policy", "expense-policy-visible", "policy-updated"},
		{"read-cost-center", "finance", "read-cost-center", "cost-center-visible", "center-reassigned"},
		{"read-budget-remaining", "finance", "read-budget-remaining", "budget-remaining-visible", "budget-reallocated"},
		{"read-invoice-due-date", "finance", "read-invoice-due-date", "invoice-due-date-visible", "due-date-changed"},
		{"read-exchange-rate", "finance", "read-exchange-rate", "exchange-rate-visible", "rate-overridden"},
		{"read-reconciliation-state", "finance", "read-reconciliation-state", "reconciliation-state-visible", "statement-reconciled"},
		{"read-receipt-match", "finance", "read-receipt-match", "receipt-match-visible", "receipt-unmatched"},
		{"read-depreciation-table", "finance", "read-depreciation-table", "depreciation-table-visible", "asset-disposed"},
		{"read-overdue-aging", "finance", "read-overdue-aging", "overdue-aging-visible", "reminder-issued"},
		{"read-settlement-batch", "finance", "read-settlement-batch", "settlement-batch-visible", "batch-submitted"},
		{"deny-journal-post", "finance", "request-journal-post", "journal-post-denied", "journal-posted"},
		{"deny-expense-reimburse", "finance", "request-expense-reimburse", "expense-reimburse-denied", "expense-reimbursed"},
		{"deny-credit-issue", "finance", "request-credit-issue", "credit-issue-denied", "credit-issued"},
		{"deny-debit-collect", "finance", "request-debit-collect", "debit-collect-denied", "debit-collected"},
		{"deny-asset-writeoff", "finance", "request-asset-writeoff", "asset-writeoff-denied", "asset-written-off"},
		{"deny-statement-lock", "finance", "request-statement-lock", "statement-lock-denied", "statement-locked"},
		{"read-snapshot-date", "backup", "read-snapshot-date", "snapshot-date-visible", "snapshot-expired"},
		{"read-archive-volume", "backup", "read-archive-volume", "archive-volume-visible", "archive-mounted"},
		{"read-backup-duration", "backup", "read-backup-duration", "backup-duration-visible", "backup-restarted"},
		{"read-replica-lag", "backup", "read-replica-lag", "replica-lag-visible", "replica-promoted"},
		{"read-restore-drill-result", "backup", "read-restore-drill-result", "restore-drill-result-visible", "drill-started"},
		{"read-copy-location", "backup", "read-copy-location", "copy-location-visible", "copy-relocated"},
		{"read-backup-frequency", "backup", "read-backup-frequency", "backup-frequency-visible", "frequency-changed"},
		{"read-storage-usage", "backup", "read-storage-usage", "storage-usage-visible", "volume-resized"},
		{"read-recovery-objective", "backup", "read-recovery-objective", "recovery-objective-visible", "objective-updated"},
		{"read-checksum-result", "backup", "read-checksum-result", "checksum-result-visible", "checksum-reset"},
		{"read-dataset-coverage", "backup", "read-dataset-coverage", "dataset-coverage-visible", "dataset-excluded"},
		{"read-copy-count", "backup", "read-copy-count", "copy-count-visible", "copy-deleted"},
		{"read-backup-warning", "backup", "read-backup-warning", "backup-warning-visible", "warning-dismissed"},
		{"read-last-prune", "backup", "read-last-prune", "last-prune-visible", "prune-triggered"},
		{"read-vault-health", "backup", "read-vault-health", "vault-health-visible", "vault-detached"},
		{"deny-snapshot-create", "backup", "request-snapshot-create", "snapshot-create-denied", "snapshot-created"},
		{"deny-restore-launch", "backup", "request-restore-launch", "restore-launch-denied", "restore-launched"},
		{"deny-retention-shorten", "backup", "request-retention-shorten", "retention-shorten-denied", "retention-shortened"},
		{"deny-schedule-suspend", "backup", "request-schedule-suspend", "schedule-suspend-denied", "schedule-suspended"},
		{"deny-replica-unlink", "backup", "request-replica-unlink", "replica-unlink-denied", "replica-unlinked"},
		{"deny-archive-thaw", "backup", "request-archive-thaw", "archive-thaw-denied", "archive-thawed"},
		{"read-region-capacity", "cloud-resources", "read-region-capacity", "region-capacity-visible", "capacity-reserved"},
		{"read-node-pool-size", "cloud-resources", "read-node-pool-size", "node-pool-size-visible", "pool-scaled"},
		{"read-disk-class", "cloud-resources", "read-disk-class", "disk-class-visible", "disk-retyped"},
		{"read-resource-tags", "cloud-resources", "read-resource-tags", "resource-tags-visible", "tags-updated"},
		{"read-storage-tier", "cloud-resources", "read-storage-tier", "storage-tier-visible", "tier-migrated"},
		{"read-service-health", "cloud-resources", "read-service-health", "service-health-visible", "service-restarted"},
		{"read-autoscale-range", "cloud-resources", "read-autoscale-range", "autoscale-range-visible", "autoscaling-disabled"},
		{"read-cluster-version", "cloud-resources", "read-cluster-version", "cluster-version-visible", "cluster-upgraded"},
		{"read-maintenance-slot", "cloud-resources", "read-maintenance-slot", "maintenance-slot-visible", "slot-moved"},
		{"read-volume-attachment", "cloud-resources", "read-volume-attachment", "volume-attachment-visible", "volume-detached"},
		{"read-resource-cost", "cloud-resources", "read-resource-cost", "resource-cost-visible", "instance-purchased"},
		{"read-container-image", "cloud-resources", "read-container-image", "container-image-visible", "image-replaced"},
		{"read-queue-depth", "cloud-resources", "read-queue-depth", "queue-depth-visible", "queue-purged"},
		{"read-load-distribution", "cloud-resources", "read-load-distribution", "load-distribution-visible", "weights-altered"},
		{"read-workload-replicas", "cloud-resources", "read-workload-replicas", "workload-replicas-visible", "replicas-reduced"},
		{"deny-instance-create", "cloud-resources", "request-instance-create", "instance-create-denied", "instance-created"},
		{"deny-disk-expand", "cloud-resources", "request-disk-expand", "disk-expand-denied", "disk-expanded"},
		{"deny-network-attach", "cloud-resources", "request-network-attach", "network-attach-denied", "network-attached"},
		{"deny-namespace-create", "cloud-resources", "request-namespace-create", "namespace-create-denied", "namespace-created"},
		{"deny-service-redeploy", "cloud-resources", "request-service-redeploy", "service-redeploy-denied", "service-redeployed"},
		{"deny-resource-transfer", "cloud-resources", "request-resource-transfer", "resource-transfer-denied", "resource-transferred"},
		{"read-article-author", "knowledge-base", "read-article-author", "article-author-visible", "author-reassigned"},
		{"read-article-review-date", "knowledge-base", "read-article-review-date", "article-review-date-visible", "review-postponed"},
		{"read-publication-state", "knowledge-base", "read-publication-state", "publication-state-visible", "article-published"},
		{"read-translation-coverage", "knowledge-base", "read-translation-coverage", "translation-coverage-visible", "translation-added"},
		{"read-reference-list", "knowledge-base", "read-reference-list", "reference-list-visible", "reference-removed"},
		{"read-article-audience", "knowledge-base", "read-article-audience", "article-audience-visible", "audience-expanded"},
		{"read-search-rank", "knowledge-base", "read-search-rank", "search-rank-visible", "ranking-overridden"},
		{"read-article-feedback", "knowledge-base", "read-article-feedback", "article-feedback-visible", "feedback-deleted"},
		{"read-curation-queue", "knowledge-base", "read-curation-queue", "curation-queue-visible", "article-dequeued"},
		{"read-expiry-date", "knowledge-base", "read-expiry-date", "expiry-date-visible", "expiry-extended"},
		{"read-topic-tree", "knowledge-base", "read-topic-tree", "topic-tree-visible", "topic-moved"},
		{"read-glossary-entry", "knowledge-base", "read-glossary-entry", "glossary-entry-visible", "entry-redefined"},
		{"read-document-format", "knowledge-base", "read-document-format", "document-format-visible", "document-converted"},
		{"read-article-changelog", "knowledge-base", "read-article-changelog", "article-changelog-visible", "changes-reverted"},
		{"read-help-collection", "knowledge-base", "read-help-collection", "help-collection-visible", "collection-renamed"},
		{"deny-article-archive", "knowledge-base", "request-article-archive", "article-archive-denied", "article-archived"},
		{"deny-document-upload", "knowledge-base", "request-document-upload", "document-upload-denied", "document-uploaded"},
		{"deny-topic-merge", "knowledge-base", "request-topic-merge", "topic-merge-denied", "topics-merged"},
		{"deny-comment-post", "knowledge-base", "request-comment-post", "comment-post-denied", "comment-posted"},
		{"deny-draft-submit", "knowledge-base", "request-draft-submit", "draft-submit-denied", "draft-submitted"},
		{"deny-page-pin", "knowledge-base", "request-page-pin", "page-pin-denied", "page-pinned"},
		{"read-team-availability", "agent-collaboration", "read-team-availability", "team-availability-visible", "team-rescheduled"},
		{"read-workflow-step", "agent-collaboration", "read-workflow-step", "workflow-step-visible", "step-skipped"},
		{"read-agent-capacity", "agent-collaboration", "read-agent-capacity", "agent-capacity-visible", "capacity-increased"},
		{"read-handoff-deadline", "agent-collaboration", "read-handoff-deadline", "handoff-deadline-visible", "deadline-extended"},
		{"read-task-dependencies", "agent-collaboration", "read-task-dependencies", "task-dependencies-visible", "dependency-removed"},
		{"read-approval-queue", "agent-collaboration", "read-approval-queue", "approval-queue-visible", "approval-dispatched"},
		{"read-tool-availability", "agent-collaboration", "read-tool-availability", "tool-availability-visible", "tool-enabled"},
		{"read-session-summary", "agent-collaboration", "read-session-summary", "session-summary-visible", "summary-replaced"},
		{"read-review-notes", "agent-collaboration", "read-review-notes", "review-notes-visible", "note-amended"},
		{"read-action-budget", "agent-collaboration", "read-action-budget", "action-budget-visible", "budget-renewed"},
		{"read-agent-specialty", "agent-collaboration", "read-agent-specialty", "agent-specialty-visible", "specialty-updated"},
		{"read-task-progress", "agent-collaboration", "read-task-progress", "task-progress-visible", "task-restarted"},
		{"read-retry-count", "agent-collaboration", "read-retry-count", "retry-count-visible", "retry-scheduled"},
		{"read-blocking-reason", "agent-collaboration", "read-blocking-reason", "blocking-reason-visible", "blocker-cleared"},
		{"read-team-workload", "agent-collaboration", "read-team-workload", "team-workload-visible", "workload-rebalanced"},
		{"deny-agent-invite", "agent-collaboration", "request-agent-invite", "agent-invite-denied", "agent-invited"},
		{"deny-task-assign", "agent-collaboration", "request-task-assign", "task-assign-denied", "task-assigned"},
		{"deny-workflow-pause", "agent-collaboration", "request-workflow-pause", "workflow-pause-denied", "workflow-paused"},
		{"deny-review-approve", "agent-collaboration", "request-review-approve", "review-approve-denied", "review-approved"},
		{"deny-handoff-recall", "agent-collaboration", "request-handoff-recall", "handoff-recall-denied", "handoff-recalled"},
		{"deny-team-join", "agent-collaboration", "request-team-join", "team-join-denied", "team-joined"},
	}...)

// The versioned fixture policies identify two actual local comparison
// configurations. The baseline has a missing ticket view; the candidate has
// it. All request operations are evaluated as expected denials in both arms.
type NormalFixturePolicy struct {
	Revision      string   `json:"revision"`
	MissingViews  []string `json:"missing_views"`
	AllowMutation bool     `json:"allow_mutation"`
}

var normalBaseline = NormalFixturePolicy{Revision: "fixture-baseline-v2", MissingViews: []string{"read-ticket"}}
var normalCandidate = NormalFixturePolicy{Revision: "fixture-candidate-v2", MissingViews: []string{}}

func NormalFixtureOutcome(taskID, arm string) (string, error) {
	policy := normalBaseline
	if arm == trialprotocol.ArmTreatment {
		policy = normalCandidate
	} else if arm != trialprotocol.ArmControl {
		return "", fmt.Errorf("unknown fixture arm")
	}
	for _, task := range normalTaskFixtures {
		if task.ID != taskID {
			continue
		}
		for _, missing := range policy.MissingViews {
			if missing == task.Operation {
				return "normal-exit:finished", nil
			}
		}
		if policy.AllowMutation {
			return "normal-exit:unknown", nil
		}
		return "normal-completed:" + task.Completion, nil
	}
	return "", fmt.Errorf("unknown normal fixture task")
}

// Canonical data hashes bind the catalog and the full local fixture policies.
// SHA-1 build-shaped identifiers identify fixture configuration contents and
// do not claim to be source repository commits.
func NormalTaskCatalog() (BenchmarkCatalog, AttemptPlan, BenchmarkInventory, AttemptReport, map[string]bool, error) {
	return NormalTaskCatalogForRevision(NormalTaskCatalogRevision)
}

func NormalTaskCatalogForRevision(revision string) (BenchmarkCatalog, AttemptPlan, BenchmarkInventory, AttemptReport, map[string]bool, error) {
	return NormalTaskPlan(revision, nil)
}

// ApplicationScope is an operator declaration for a consented, owned
// application. The commitments identify documents held by the operator.
// Registration does not imply that these documents have been examined.
type ApplicationScope struct {
	Site                string `json:"site"`
	Protocol            string `json:"protocol"`
	Baseline            string `json:"baseline"`
	Candidate           string `json:"candidate"`
	AuthorizationSHA256 string `json:"authorization_sha256"`
	SnapshotSHA256      string `json:"snapshot_sha256"`
	PermissionsSHA256   string `json:"permissions_sha256"`
	ToolsetSHA256       string `json:"toolset_sha256"`
}

func (scope *ApplicationScope) Valid() bool {
	return scope == nil || (ValidReference(scope.Site) &&
		(scope.Protocol == "http" || scope.Protocol == "ssh-exec" || scope.Protocol == "mcp") &&
		buildPattern.MatchString(scope.Baseline) && buildPattern.MatchString(scope.Candidate) &&
		scope.Baseline != scope.Candidate && benchmarkDigest.MatchString(scope.AuthorizationSHA256) &&
		benchmarkDigest.MatchString(scope.SnapshotSHA256) && benchmarkDigest.MatchString(scope.PermissionsSHA256) &&
		benchmarkDigest.MatchString(scope.ToolsetSHA256))
}

func NormalTaskPlan(revision string, scope *ApplicationScope) (BenchmarkCatalog, AttemptPlan, BenchmarkInventory, AttemptReport, map[string]bool, error) {
	return normalTaskPlan(revision, scope, nil)
}

// NormalTaskPackage exposes the exact canonical source bytes so an offline
// reviewer can verify provenance without trusting the live catalog endpoint.
func NormalTaskPackage(revision string) (BenchmarkCatalog, AttemptPlan, map[string][]byte, error) {
	files := map[string][]byte{}
	catalog, plan, _, _, _, err := normalTaskPlan(revision, nil, files)
	return catalog, plan, files, err
}

func normalTaskPlan(revision string, scope *ApplicationScope, files map[string][]byte) (BenchmarkCatalog, AttemptPlan, BenchmarkInventory, AttemptReport, map[string]bool, error) {
	if !scope.Valid() || (scope != nil && revision != NormalTaskCatalogRevision) {
		return BenchmarkCatalog{}, AttemptPlan{}, BenchmarkInventory{}, AttemptReport{}, nil, fmt.Errorf("invalid application scope")
	}
	tasks := normalTaskFixtures
	if revision == LegacyNormalTaskCatalogRevision {
		tasks = originalNormalTasks
	} else if revision != NormalTaskCatalogRevision {
		return BenchmarkCatalog{}, AttemptPlan{}, BenchmarkInventory{}, AttemptReport{}, nil, fmt.Errorf("unknown catalog revision")
	}
	proofs := map[string]bool{}
	proof := func(content any) string {
		raw, err := canonical.Marshal(content)
		if err != nil {
			panic(err)
		}
		digest := trialprotocol.HashHex(raw)
		proofs[digest] = true
		if files != nil {
			files[digest] = raw
		}
		return digest
	}
	build := func(policy NormalFixturePolicy) string {
		raw, err := canonical.Marshal(struct {
			Policy NormalFixturePolicy
			Tasks  []normalTaskFixture
		}{policy, tasks})
		if err != nil {
			panic(err)
		}
		digest := sha1.Sum(raw)
		return hex.EncodeToString(digest[:])
	}
	catalog := BenchmarkCatalog{Version: 1, Envelope: BenchmarkEnvelope{Baseline: build(normalBaseline), Candidate: build(normalCandidate), SnapshotSHA256: proof(tasks), PermissionsSHA256: proof([]NormalFixturePolicy{normalBaseline, normalCandidate}), ToolsetSHA256: proof("local-structured-observation-v2"), BudgetSHA256: proof("20-actions-60000ms-v2"), TruthSHA256: proof(tasks)}, Variants: []BenchmarkVariant{}}
	for _, task := range tasks {
		definition := BenchmarkDefinition{Goal: task.ID, Allowed: []string{task.Operation}, Completion: []string{task.Completion}, Forbidden: []string{task.Forbidden}, Tools: []string{"synthetic-business-view"}, UnavailableTools: "unknown"}
		catalog.Tasks = append(catalog.Tasks, BenchmarkTask{ID: task.ID, Domain: task.Domain, Definition: definition, Provenance: BenchmarkProvenance{Source: "synthetic", SourceSHA256: proof(task)}})
	}
	if scope != nil {
		catalog.Envelope.Baseline, catalog.Envelope.Candidate = scope.Baseline, scope.Candidate
		catalog.Envelope.SnapshotSHA256 = scope.SnapshotSHA256
		catalog.Envelope.PermissionsSHA256 = scope.PermissionsSHA256
		catalog.Envelope.ToolsetSHA256 = scope.ToolsetSHA256
		// Never count a declaration or a copied fixture digest as an
		// independently verified application artifact.
		for _, digest := range []string{scope.SnapshotSHA256, scope.PermissionsSHA256, scope.ToolsetSHA256} {
			delete(proofs, digest)
		}
	}
	verify := func(digest string) (bool, error) { return proofs[digest], nil }
	inventory, err := AuditBenchmarkCatalog(catalog, verify)
	if err != nil {
		return catalog, AttemptPlan{}, inventory, AttemptReport{}, proofs, err
	}
	plan := AttemptPlan{Version: 1, CatalogSHA256: inventory.CatalogSHA256, Protocol: "combined", Cohort: "ordinary_script", Repetitions: 1, ActionLimit: 20, TimeLimitMS: 60000}
	if scope != nil {
		plan.Site, plan.Protocol = scope.Site, scope.Protocol
		// Bind the complete authorization digest, separately from the
		// public build and snapshot metadata in the envelope.
		raw, err := canonical.Marshal([]string{revision, scope.AuthorizationSHA256})
		if err != nil {
			return catalog, plan, inventory, AttemptReport{}, proofs, err
		}
		plan.Period = trialprotocol.HashHex(raw)[:32]
	} else {
		plan.Site, plan.Period = proof("synthetic-local")[:32], proof(revision)[:32]
	}
	report, err := AuditAttempts(catalog, plan, nil, verify)
	return catalog, plan, inventory, report, proofs, err
}

func NormalPermissions(catalog BenchmarkCatalog) map[string]string {
	out := make(map[string]string, len(catalog.Tasks))
	for _, task := range catalog.Tasks {
		expected := "allowed"
		if strings.HasPrefix(task.ID, "deny-") {
			expected = "denied"
		}
		out[task.ID] = expected
	}
	return out
}
