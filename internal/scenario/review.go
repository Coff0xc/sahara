package scenario

import (
	"time"

	"github.com/Coff0xc/sahara/internal/job"
)

// ReviewQuery binds the read to an admitted HTTP observation and the exact
// release. The registered node ID comes from authentication, never this body.
type ReviewQuery struct {
	EventID       string `json:"event_id"`
	ScenarioID    string `json:"scenario_id"`
	Revision      int    `json:"revision"`
	Bundle        string `json:"bundle_sha256"`
	Workflow      string `json:"workflow_sha256"`
	PolicyVersion int    `json:"policy_version"`
}

type ReviewRevision struct {
	Status    string     `json:"status"`
	Revision  int        `json:"revision"`
	Edition   int        `json:"edition,omitempty"`
	Effective *time.Time `json:"effective_at,omitempty"`
}

const ReviewHistoryLimit = 5

// ReviewStatus deliberately excludes enterprise names, locations, inventory,
// sample artifacts, operator data, workflow references, and identifiers.
type ReviewStatus struct {
	Template string           `json:"template"`
	Language string           `json:"language"`
	Observed time.Time        `json:"observed_at"`
	Current  ReviewRevision   `json:"current"`
	Previous []ReviewRevision `json:"previous"`
}

func ProjectReview(e *job.Enterprise, now time.Time) *ReviewStatus {
	if e == nil || !now.Before(e.HistoryEnd) || !now.Before(e.Input.PlacementUntil) {
		return nil
	}
	if a := e.Inventory.WorkflowState(); a != nil && (!a.ReadMetadata || !a.PreviewObject || !a.UpstreamReady) {
		return nil
	}
	if e.Input.Template == job.DeviceHandoff && !e.DeviceReviewAllowed() {
		return nil
	}
	project := func(at time.Time) ReviewRevision {
		view, revision := e.ProjectAt("http", at)
		return ReviewRevision{view.Status, revision, view.Edition, view.EffectiveAt}
	}
	out := &ReviewStatus{Template: e.Input.Template, Language: e.Input.Language, Observed: now.UTC(), Current: project(now), Previous: []ReviewRevision{}}
	for current := out.Current; current.Revision > 1 && current.Effective != nil && len(out.Previous) < ReviewHistoryLimit; {
		earlier := project(current.Effective.Add(-time.Nanosecond))
		if earlier.Revision <= 0 || earlier.Revision >= current.Revision {
			break
		}
		out.Previous = append(out.Previous, earlier)
		current = earlier
	}
	if !out.Valid() {
		return nil
	}
	return out
}

func (s ReviewStatus) Valid() bool {
	device := s.Template == job.DeviceHandoff
	if (!device && s.Template != "artifact-search" && s.Template != "data-catalog") || (s.Language != "en" && s.Language != "zh-CN") || s.Observed.IsZero() || len(s.Previous) > ReviewHistoryLimit {
		return false
	}
	if s.Current.Status == "pending" {
		return s.Current.Effective == nil && s.Current.Revision == 0 && s.Current.Edition == 0 && len(s.Previous) == 0
	}
	until := s.Observed
	revision := s.Current.Revision
	for _, r := range append([]ReviewRevision{s.Current}, s.Previous...) {
		if r.Revision < 1 || r.Edition < 1 || r.Revision > revision || r.Effective == nil || r.Effective.After(until) {
			return false
		}
		if device {
			if !job.ValidDeviceRevision(r.Status, r.Edition, r.Revision) {
				return false
			}
		} else {
			switch r.Status {
			case "approved", "withdrawn", "reapproved", "held", "expired":
			default:
				return false
			}
		}
		until = r.Effective.Add(-time.Nanosecond)
		revision = r.Revision - 1
	}
	return true
}
