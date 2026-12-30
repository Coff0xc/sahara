package enterprise

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"sort"
	"time"

	"github.com/Coff0xc/sahara/internal/job"
	"github.com/Coff0xc/sahara/internal/restore"
)

const ClassificationVersion = "sahara-classification-v1"

var ErrClassification = errors.New("invalid event classification window or mapping")

// The category and layer are outputs, never supplied by a sensor. Each source
// adapter assigns a stable code and an independent event ID to its own record.
type ClassificationRule struct {
	Category string `json:"category"`
	Layer    string `json:"layer"`
}

var classificationCategories = [...]string{"access", "business", "association", "management", "model", "health", "collaboration"}

func ClassificationMapping(code, target string) (ClassificationRule, error) {
	switch code {
	case "interaction":
		if job.Target(target) || target == job.Receipt || restore.IsTarget(target) || target == "projects" {
			return ClassificationRule{"business", "observation"}, nil
		}
		return ClassificationRule{"access", "observation"}, nil
	case "ssh_closed":
		if target == "ssh_connection" {
			return ClassificationRule{"access", "observation"}, nil
		}
	case "event_risk":
		return ClassificationRule{"association", "decision"}, nil
	case "case_opened", "case_associate", "case_withdraw":
		return ClassificationRule{"association", "case"}, nil
	case "enterprise_inventory_updated", "enterprise_inventory_confirmed", "case_revoke_decoy":
		return ClassificationRule{"management", "action"}, nil
	case "activity_status":
		if target == "status" {
			return ClassificationRule{"management", "action"}, nil
		}
	case "advisory_review", "review_task_comparison":
		return ClassificationRule{"model", "decision"}, nil
	case "ingress_health", "heartbeat":
		return ClassificationRule{"health", "observation"}, nil
	case "evidence_requested", "evidence_approved", "evidence_rejected", "evidence_revoked", "workflow_handoff_revoked":
		return ClassificationRule{"collaboration", "action"}, nil
	}
	return ClassificationRule{}, ErrClassification
}

type ClassificationCoverage struct {
	Category string `json:"category"`
	Status   string `json:"status"`
}

// Coverage is the independent collector's attestation for this exact window.
// Absence of a category never establishes zero.
type ClassificationWindow struct {
	Version  string                   `json:"mapping_version"`
	Scope    EventScope               `json:"scope"`
	From     time.Time                `json:"from"`
	Until    time.Time                `json:"until"`
	Coverage []ClassificationCoverage `json:"coverage"`
}

type ClassificationSample struct {
	Code     string     `json:"code"`
	Risk     string     `json:"risk"`
	Activity EventInput `json:"activity"`
	// Only a local post-verification adapter can supply this. The offline
	// reader always goes through E09 Replay and cannot claim an interaction.
	Authority *EventAuthority `json:"-"`
}

type ClassificationCount struct {
	Category string `json:"category"`
	Status   string `json:"status"`
	Total    *int   `json:"total"`
}

type ClassificationGap struct {
	Category string `json:"category"`
	Reason   string `json:"reason"`
}

// Local indices are retained for an authorized in-process drill-down. Never
// place identifiers or evidence references on the summary wire.
type ClassificationReference struct {
	EventID            string
	EvidenceRef        string
	Observed, Received time.Time
}

type ClassificationGroup struct {
	ClassificationRule
	Code     string                    `json:"code"`
	Action   string                    `json:"action"`
	Origin   string                    `json:"origin"`
	Risk     string                    `json:"risk"`
	Result   string                    `json:"result"`
	Timing   string                    `json:"timing"`
	Window   time.Time                 `json:"window_start"`
	First    time.Time                 `json:"first"`
	Last     time.Time                 `json:"last"`
	Conflict bool                      `json:"conflict,omitempty"`
	Recorded int                       `json:"recorded"`
	Index    []ClassificationReference `json:"-"`
}

type ClassificationReport struct {
	Version         string                `json:"mapping_version"`
	From            time.Time             `json:"from"`
	Until           time.Time             `json:"until"`
	Submitted       int                   `json:"submitted"`
	Recorded        int                   `json:"recorded"`
	Displayed       int                   `json:"displayed"`
	Replayed        int                   `json:"replayed"`
	Quarantined     int                   `json:"quarantined"`
	VerifiedAlerts  int                   `json:"verified_interaction_alerts"`
	MonitorFailures int                   `json:"monitor_failures"`
	Counts          []ClassificationCount `json:"categories"`
	Gaps            []ClassificationGap   `json:"health_alerts"`
	Groups          []ClassificationGroup `json:"groups"`
	Scope           EventScope            `json:"-"`
	Conflicts       []string              `json:"-"`
}

type classificationRow struct {
	event                      EventEnvelope
	rule                       ClassificationRule
	code, risk, observationKey string
	conflict                   bool
}

type classificationKey struct {
	bucket                                     time.Time
	code, risk, action, origin, result, timing string
	node, zone, observationKey                 string
	generation, revision                       int
	evidence                                   bool
}

// Same five-minute threshold as analytics.LateSeconds. This lower layer
// cannot import analytics (it imports store, which imports enterprise).
func classificationTiming(e EventEnvelope) (string, bool) {
	if e.Clock != "synchronized" || e.ErrorMS == nil || *e.ErrorMS >= 60000 || e.Received.Before(e.Observed) {
		return "unknown", false
	}
	errBound := time.Duration(*e.ErrorMS) * time.Millisecond
	delta := e.Received.Sub(e.Observed)
	phase := e.Observed.Sub(e.Observed.Truncate(time.Minute))
	contained := phase >= errBound && phase+errBound < time.Minute
	if delta >= 5*time.Minute+errBound {
		return "late", contained
	}
	if delta < 5*time.Minute-errBound {
		return "on_time", contained
	}
	return "unknown", false
}

// ClassifyEvents processes a single closed, half-open observation window.
// Pass rows in original admission order. E09 retains the first receipt on a
// retry. Sorting after admission makes grouping independent of scan order.
func ClassifyEvents(w ClassificationWindow, samples []ClassificationSample, now time.Time) (ClassificationReport, error) {
	var invalid ClassificationReport
	if w.Version != ClassificationVersion && w.Version != ActivityClassificationVersion || !w.Scope.Valid() || w.From.Unix() < 0 ||
		!w.From.Before(w.Until) || w.Until.After(now) || w.Until.Sub(w.From) > 24*time.Hour ||
		!w.From.Equal(w.From.Truncate(time.Minute)) || !w.Until.Equal(w.Until.Truncate(time.Minute)) ||
		len(samples) > 100000 || len(w.Coverage) > len(classificationCategories) {
		return invalid, ErrClassification
	}
	state := map[string]string{}
	for _, c := range classificationCategories {
		state[c] = "missing"
	}
	for _, c := range w.Coverage {
		if w.Version == ActivityClassificationVersion && (c.Category != "management" || c.Status != "partial") {
			return invalid, ErrClassification
		}
		if state[c.Category] != "missing" || c.Status != "complete" && c.Status != "partial" && c.Status != "failed" {
			return invalid, ErrClassification
		}
		state[c.Category] = c.Status
	}
	report := ClassificationReport{Version: w.Version, Scope: w.Scope, From: w.From.UTC(), Until: w.Until.UTC(), Submitted: len(samples),
		Gaps: []ClassificationGap{}, Groups: []ClassificationGroup{}}
	rows := make([]classificationRow, 0, len(samples))
	ledger := NewEventLedger(len(samples))
	seen := make(map[string]int)
	for _, sample := range samples {
		e := sample.Activity
		if e.Version != 2 || e.Received.After(now) {
			return invalid, ErrClassification
		}
		switch sample.Risk {
		case "low", "medium", "high", "unknown":
		default:
			return invalid, ErrClassification
		}
		rule, err := ClassificationMapping(sample.Code, string(e.Observation.Target))
		if err != nil {
			return invalid, err
		}
		if rule.Category == "health" && e.Origin == "interaction" ||
			(w.Version == ActivityClassificationVersion) != (sample.Code == "activity_status") ||
			sample.Code == "activity_status" && !ActivityOrigin(e.Origin) ||
			sample.Code == "ssh_closed" && (e.Observation.Lifecycle == nil || e.Observation.Lifecycle.Stage != "closed") ||
			sample.Code == "interaction" && e.Observation.Lifecycle != nil {
			return invalid, ErrClassification
		}
		var receipt EventReceipt
		if sample.Authority != nil {
			receipt, err = ledger.RecordVerified(w.Scope, e, *sample.Authority)
		} else {
			raw, mErr := json.Marshal(e)
			if mErr != nil {
				return invalid, ErrClassification
			}
			receipt, err = ledger.Replay(w.Scope, raw)
		}
		if err != nil {
			return invalid, err
		}
		ev := receipt.Event
		if index, ok := seen[ev.ID]; ok {
			old := rows[index]
			if receipt.Status == "quarantined" || old.code != sample.Code || old.risk != sample.Risk {
				rows[index].conflict = true
				report.Quarantined++
				report.Conflicts = append(report.Conflicts, ev.ID)
			} else {
				report.Replayed++
			}
			continue
		}
		if ev.Observed.Before(w.From) || !ev.Observed.Before(w.Until) {
			return invalid, ErrClassification
		}
		seen[ev.ID] = len(rows)
		// Group only repeated observation metadata. A new event number and
		// freshly sealed evidence must not change the display key. Never
		// modify the observation used to calculate the E09 fingerprint.
		obs := e.Observation
		obs.EventID = [16]byte{}
		obs.Evidence = ""
		rows = append(rows, classificationRow{event: ev, rule: rule, code: sample.Code, risk: sample.Risk, observationKey: digest(obs)})
		if rule.Category == "health" && ev.Result == "failure" {
			report.MonitorFailures++
		}
	}
	report.VerifiedAlerts = ledger.Counts().Alerts
	report.Recorded = len(rows)
	sort.Strings(report.Conflicts)
	sort.Slice(rows, func(i, j int) bool {
		a, b := rows[i].event, rows[j].event
		if a.Observed.Equal(b.Observed) {
			return a.ID < b.ID
		}
		return a.Observed.Before(b.Observed)
	})
	totals := map[string]int{}
	indices := map[classificationKey]int{}
	for _, r := range rows {
		e := r.event
		totals[r.rule.Category]++
		timing, contained := classificationTiming(e)
		bucket := e.Observed.Truncate(time.Minute)
		key := classificationKey{bucket, r.code, r.risk, e.Action, e.Origin, e.Result, timing, e.Node, e.Zone, r.observationKey, e.Generation, e.ObjectRevision, e.EvidenceRef != ""}
		merge := !r.conflict && r.rule.Layer == "observation" && r.risk == "low" && e.Result == "success" && e.Origin != "unknown" &&
			contained && e.DecisionRef == "" && state[r.rule.Category] == "complete"
		index, found := indices[key]
		if !merge || !found {
			index = len(report.Groups)
			if merge {
				indices[key] = index
			}
			report.Groups = append(report.Groups, ClassificationGroup{
				ClassificationRule: r.rule, Code: r.code, Action: e.Action, Origin: e.Origin, Risk: r.risk, Result: e.Result,
				Timing: timing, Window: bucket, First: e.Observed, Conflict: r.conflict,
			})
		}
		g := &report.Groups[index]
		g.Last = e.Observed
		g.Recorded++
		g.Index = append(g.Index, ClassificationReference{e.ID, e.EvidenceRef, e.Observed, e.Received})
	}
	report.Displayed = len(report.Groups)
	for _, c := range classificationCategories {
		count := ClassificationCount{Category: c, Status: "unknown"}
		if state[c] == "complete" {
			n := totals[c]
			count.Status = "complete"
			count.Total = &n
		} else {
			report.Gaps = append(report.Gaps, ClassificationGap{c, state[c]})
		}
		report.Counts = append(report.Counts, count)
	}
	return report, nil
}

// ReadClassification is deliberately limited to a synthetic local rehearsal.
// No raw event, authority or arbitrary label can appear in the exported view.
func ReadClassification(in io.Reader, now time.Time) (ClassificationReport, error) {
	var req struct {
		Source  string                 `json:"source"`
		Window  ClassificationWindow   `json:"window"`
		Samples []ClassificationSample `json:"samples"`
	}
	var invalid ClassificationReport
	raw, err := io.ReadAll(io.LimitReader(in, (1<<20)+1))
	var shape map[string]any
	if err != nil || Decode(bytes.NewReader(raw), &req) != nil || req.Source != "synthetic" || req.Samples == nil ||
		json.Unmarshal(raw, &shape) != nil || !metadataKeys(shape, false) {
		return invalid, ErrClassification
	}
	return ClassifyEvents(req.Window, req.Samples, now)
}
