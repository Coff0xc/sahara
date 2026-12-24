package job

import (
	"time"

	"github.com/Coff0xc/sahara/internal/world"
)

func appendInventoryDay(state *world.WorkflowState, ready, end time.Time, edition int, success string, appendEvent func(time.Time, string, int, bool, string)) {
	check := ready.Add(30 * time.Minute)
	switch {
	case !state.UpstreamReady:
		appendEvent(ready, "dependency_unavailable", edition, false, "upstream_read_missing")
		appendEvent(check, "held", edition, true, "upstream_read_missing")
	case !state.ReadMetadata || !state.PreviewObject:
		appendEvent(ready, success, edition, false, "")
		appendEvent(check, "held", edition, true, "preview_permission_missing")
	default:
		appendEvent(ready, success, edition, false, "")
		appendEvent(check, "approved", edition, true, "")
		review := check.Add(12 * time.Minute)
		switch {
		case !state.SnapshotAvailable:
			appendEvent(review, "snapshot_unavailable", edition, false, "backup_access_unavailable")
		case !state.ReviewReceipt:
			appendEvent(review, "review_unavailable", edition, false, "review_permission_missing")
		default:
			appendEvent(review, "withdrawn", edition, true, "scheduled_review")
			appendEvent(review.Add(45*time.Minute), "reapproved", edition, true, "scheduled_review_completed")
		}
	}
	appendEvent(end, "expired", edition, true, "business_day_closed")
}
