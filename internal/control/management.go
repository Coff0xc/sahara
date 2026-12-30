package control

import (
	"context"
	"log/slog"

	"github.com/Coff0xc/sahara/internal/store"
)

type releaseRepository interface {
	ReleaseHistory(context.Context, string, int) ([]store.ReleaseRecord, *store.ReleaseRecord, error)
	SaveReleaseDraft(context.Context, string, int, int, []store.ReleaseCard) error
	CommitRelease(context.Context, store.ReleaseCommand) error
}
type reviewRepository interface {
	MigrateReviews(context.Context) error
	ReviewRules(context.Context) ([]store.ReviewRuleRecord, error)
	ReviewActive(context.Context, store.ReviewScope) (bool, error)
	ClaimReview(context.Context, store.ReviewClaimRequest) (store.ReviewClaim, bool, error)
	ReviewReservation(context.Context, int, int, int64) (string, error)
	ReviewCitation(context.Context, string, int) (string, error)
	ReviewRecords(context.Context, int) ([][]byte, error)
	SaveReviewRule(context.Context, store.RuleChange) error
	ReserveReviewModelCallBudget(context.Context, int, int, int, string, string, string) (bool, error)
	RecordReviewModelCall(context.Context, map[string]any) error
	ReadManualReviewRequest(context.Context, store.ManualReviewRequest, func(context.Context) error) (store.ManualReviewRequestStatus, bool, error)
	BeginManualReviewRequest(context.Context, store.ManualReviewRequest, int, []byte, []byte, store.ManualReviewEvidenceReader, func(context.Context) error) (store.ManualReviewRequestStatus, bool, error)
	EndManualReviewRequest(context.Context, store.ManualReviewRequest, string, func(context.Context) error) (store.ManualReviewRequestStatus, bool, error)
	CommitManualReview(context.Context, string, int, []byte, []byte, []byte, *store.ManualReviewRequest, store.ManualReviewEvidenceReader, func(context.Context) error) (store.ManualReviewReceipt, error)
	ReviewHead(context.Context) (int64, error)
	ReviewSamples(context.Context, int64) ([]store.ReviewSample, error)
	CompletedReviewEvents(context.Context, int, int, int64, int64, bool) ([]string, error)
	RecentReview(context.Context, int, string, int, string, int64) (bool, error)
	ReviewVersion(context.Context, int) (int, error)
	CommitReviewBatch(context.Context, store.ReviewBatch) error
}
type managementRepository interface {
	releaseRepository
	reviewRepository
	ConfirmManagement(context.Context, store.ManagementUpdate) error
}

// Standalone callers also construct Server with only Store populated.
func (s *Server) managementStore() managementRepository {
	if s.management != nil {
		return s.management
	}
	return s.Store
}

func (s *Server) confirmManagement(ctx context.Context, topic string, slot, revision int) {
	if err := s.managementStore().ConfirmManagement(ctx, store.ManagementUpdate{Topic: topic, Slot: slot, Revision: revision}); err != nil {
		// The command already committed. Startup reloads and confirms the same
		// version, so never ask a caller to submit the command a second time.
		slog.Warn("management projection confirmation pending", "topic", topic, "slot", slot, "revision", revision, "error", err)
	}
}
