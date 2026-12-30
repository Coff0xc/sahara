package enterprise

import (
	"time"

	"github.com/Coff0xc/sahara/internal/model"
	"github.com/google/uuid"
)

const (
	ActivityClassificationVersion = "sahara-activity-classification-v1"
	MaxActivityClassificationIDs  = 64
)

// ActivityClassificationQuery identifies previously known, accepted internal
// activity receipts. It cannot enumerate a site or assert collector coverage.
type ActivityClassificationQuery struct {
	From     time.Time `json:"from"`
	Until    time.Time `json:"until"`
	EventIDs []string  `json:"event_ids"`
}

func (q ActivityClassificationQuery) Valid(now time.Time) bool {
	if q.From.Unix() < 0 || !q.From.Before(q.Until) || q.Until.After(now) ||
		q.Until.Sub(q.From) > 24*time.Hour || !q.From.Equal(q.From.Truncate(time.Minute)) ||
		!q.Until.Equal(q.Until.Truncate(time.Minute)) || len(q.EventIDs) == 0 || len(q.EventIDs) > MaxActivityClassificationIDs {
		return false
	}
	seen := make(map[string]bool, len(q.EventIDs))
	for _, id := range q.EventIDs {
		if !ActivityEventID(id) || seen[id] {
			return false
		}
		seen[id] = true
	}
	return true
}

// Only the fixed receipt's original normal status observation can be
// reconstructed. Validate both original digests and the signed grant's scope
// before deriving a classification sample. No visitor or alert authority is
// added to the sample, and no risk is inferred from the reported result.
func AcceptedActivityClassificationSample(grant ActivityAuthorization, record ActivityRecord) (ClassificationSample, error) {
	if !grant.Valid() || !record.Valid(grant) {
		return ClassificationSample{}, ErrClassification
	}
	e := record.Receipt.Event
	input := EventInput{Version: e.Version, Origin: e.Origin, Observed: e.Observed, Received: e.Received,
		Clock: e.Clock, ErrorMS: e.ErrorMS, ObjectRevision: e.ObjectRevision, Result: e.Result,
		Observation: activityObservation(uuid.MustParse(e.ID), e.Node)}
	for _, signals := range [][]model.Signal{nil, {}} {
		input.Observation.Signals = signals
		actual, err := ActivityInputDigest(input)
		if err == nil && actual == record.InputDigest {
			return ClassificationSample{Code: "activity_status", Risk: "unknown", Activity: input}, nil
		}
	}
	return ClassificationSample{}, ErrClassification
}

// This projection describes a bounded set of known receipts. Category totals
// remain unknown without independent coverage, even if every requested ID was
// found. No interaction, health, retry or conflict population is observed here.
type ActivityClassificationReport struct {
	Version         string                `json:"mapping_version"`
	From            time.Time             `json:"from"`
	Until           time.Time             `json:"until"`
	SourceStatus    string                `json:"source_status"`
	Requested       int                   `json:"requested"`
	Recorded        *int                  `json:"recorded"`
	VerifiedAlerts  *int                  `json:"verified_interaction_alerts"`
	MonitorFailures *int                  `json:"monitor_failures"`
	Replayed        *int                  `json:"replayed"`
	Quarantined     *int                  `json:"quarantined"`
	Counts          []ClassificationCount `json:"categories"`
	Gaps            []ClassificationGap   `json:"health_alerts"`
	Groups          []ClassificationGroup `json:"groups"`
}

func ClassifyAcceptedActivities(scope EventScope, query ActivityClassificationQuery, samples []ClassificationSample, now time.Time) (ActivityClassificationReport, error) {
	var out ActivityClassificationReport
	if !query.Valid(now) || len(samples) > len(query.EventIDs) {
		return out, ErrClassification
	}
	requested := make(map[string]bool, len(query.EventIDs))
	for _, id := range query.EventIDs {
		requested[id] = true
	}
	for _, sample := range samples {
		id := sample.Activity.Observation.EventID.String()
		if !requested[id] || sample.Code != "activity_status" || sample.Risk != "unknown" || sample.Authority != nil {
			return out, ErrClassification
		}
		delete(requested, id)
	}
	window := ClassificationWindow{Version: ActivityClassificationVersion, Scope: scope, From: query.From, Until: query.Until}
	if len(samples) != 0 {
		window.Coverage = []ClassificationCoverage{{Category: "management", Status: "partial"}}
	}
	classification, err := ClassifyEvents(window, samples, now)
	if err != nil || classification.Recorded != len(samples) {
		return out, ErrClassification
	}
	out = ActivityClassificationReport{Version: classification.Version, From: classification.From, Until: classification.Until,
		SourceStatus: "unknown", Requested: len(query.EventIDs), Counts: classification.Counts,
		Gaps: classification.Gaps, Groups: classification.Groups}
	if len(samples) != 0 {
		out.Recorded = &classification.Recorded
		out.SourceStatus = "partial"
		if classification.Recorded == out.Requested {
			out.SourceStatus = "sampled"
		}
	}
	return out, nil
}
