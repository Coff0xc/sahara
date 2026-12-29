package enterprise

import (
	"fmt"
	"strings"
	"time"

	"github.com/Coff0xc/sahara/internal/job"
)

const capabilityStudyFormat = "sahara-synthetic-capability-study-v1"
const studyDays = 30

// A sample is deliberately a closed projection, never a user-supplied document.
// Both positions use the same fields and units. The source is organizer-only.
type CapabilitySample struct {
	Date      string `json:"date"`
	Edition   int    `json:"edition"`
	Revision  int    `json:"revision"`
	Order     string `json:"order,omitempty"`
	Approval  string `json:"approval,omitempty"`
	Allocated int    `json:"allocated_units,omitempty"`
	Reserved  int    `json:"reserved_cny,omitempty"`
	Manifest  string `json:"manifest,omitempty"`
	Ready     bool   `json:"ready"`
}

type CapabilityStudyTask struct {
	Template string           `json:"template"`
	Language string           `json:"language"`
	Task     string           `json:"task"`
	Revision string           `json:"revision_sha256"`
	Calendar CapabilitySample `json:"calendar"`
	Chain    CapabilitySample `json:"chain"`
	Matched  bool             `json:"matched"`
}

type CapabilityStudyRegistration struct {
	Format   string                `json:"format"`
	Source   string                `json:"source"`
	Catalog  string                `json:"catalog_sha256"`
	Calendar string                `json:"calendar_sha256"`
	Tasks    []CapabilityStudyTask `json:"tasks"`
	Eligible bool                  `json:"eligible_for_synthetic_review"`
	pin      string
}

func (r CapabilityStudyRegistration) SHA256() string { return r.pin }

// RegisterCapabilityStudy freezes two different reads of the same normal
// business task before drawing any slot, recording a vote or choosing a side.
// A calendar comparison is only a synthetic control, not a reference product.
func RegisterCapabilityStudy(catalog string) (CapabilityStudyRegistration, error) {
	var bad CapabilityStudyRegistration
	if !calendarDigest(catalog) {
		return bad, ErrCapability
	}
	scope := Binding{"synthetic", "lab", "capability", "lab"}
	p, err := CompileCalendar(scope, SyntheticCalendar(scope))
	if err != nil || len(p.Days) != studyDays {
		return bad, ErrCapability
	}
	location, err := time.LoadLocation(p.Spec.TimeZone)
	if err != nil {
		return bad, err
	}
	r := CapabilityStudyRegistration{Format: capabilityStudyFormat, Source: "synthetic", Catalog: catalog, Calendar: p.SHA256, Eligible: true}
	batch := ReviewBatch{Format: "sahara-synthetic-review-v1", Package: p.SHA256, Watermark: p.End}
	operations := CapabilityOperations()
	index := map[string]int{}
	revisions := map[string]bool{}
	for k, line := range capabilityLines {
		snapshot := time.Duration(p.Objects[k].Input.SnapshotMins) * time.Minute
		if p.Objects[k].Template != line || snapshot <= 0 {
			return bad, ErrCapability
		}
		for dayNo, day := range p.Days {
			// Pick the first approved revision on each business day, allowing
			// one local snapshot period. Never replace an inconvenient day.
			var rev CalendarRevision
			for _, h := range p.History {
				if h.Template == line && h.Status == "approved" && !h.EffectiveAt.Before(day.Start) && h.EffectiveAt.Before(day.End) {
					rev = h
					break
				}
			}
			if rev.Revision < 1 || revisions[rev.SHA256] {
				return bad, ErrCapability
			}
			revisions[rev.SHA256] = true
			sample := CapabilitySample{Date: day.Date, Revision: rev.Revision, Edition: rev.Edition, Ready: true}
			if line == "purchase-review" {
				o := rev.Purchase
				if o == nil || o.Review != "ready" {
					return bad, ErrCapability
				}
				sample.Order, sample.Approval, sample.Allocated, sample.Reserved = o.Number, o.Approval, o.Allocated, o.Reserved
			} else {
				domain, ok := job.FindDomain(line)
				if !ok || domain.File == "" {
					return bad, ErrCapability
				}
				sample.Manifest = domain.File
			}
			i := len(r.Tasks)
			language := []string{"zh", "en"}[dayNo%2]
			r.Tasks = append(r.Tasks, CapabilityStudyTask{
				Template: line, Language: language, Task: capabilityTask(line, language),
				Revision: rev.SHA256, Calendar: sample,
			})
			prefix := fmt.Sprintf("exam-%d-", i+1)
			at := rev.EffectiveAt
			if lag := at.Sub(day.Start) % snapshot; lag != 0 {
				at = at.Add(snapshot - lag)
			}
			for _, op := range operations {
				if op.Template != line {
					continue
				}
				id, parent := prefix+op.Step, ""
				if op.Parent != "" {
					parent = prefix + op.Parent
				}
				index[id] = i
				batch.Events = append(batch.Events, ReviewRead{ID: id, Template: line, Object: rev.ObjectID, Revision: rev.Revision, Edition: rev.Edition, Digest: rev.SHA256, Step: op.Step, Protocol: op.Protocol, Parent: parent, Outcome: "ok", Observed: at, Received: at})
			}
		}
	}
	result, err := ReviewChain(scope, p, batch)
	if err != nil || len(result.Rows) != len(index) || result.FieldAuthorized {
		return bad, ErrCapability
	}
	for _, event := range result.Rows {
		i, ok := index[event.ID]
		if !ok {
			return bad, ErrCapability
		}
		delete(index, event.ID)
		task := &r.Tasks[i]
		if event.RevisionSHA != task.Revision || (event.State != "matched" && event.State != "synthetic_receipt") {
			r.Eligible = false
			continue
		}
		view := &task.Chain
		view.Date, view.Edition, view.Revision = event.Snapshot.In(location).Format(time.DateOnly), event.Edition, event.Revision
		switch event.Step {
		case "portal":
			view.Order = event.Order
		case "approval":
			view.Approval = event.Approval
		case "inventory":
			if event.Units != nil {
				view.Allocated = *event.Units
			}
		case "budget":
			if event.Reserved != nil {
				view.Reserved = *event.Reserved
			}
		case "manifest":
			view.Manifest = event.Manifest
		default:
			if strings.HasSuffix(event.Step, "_receipt") {
				view.Ready = event.State == "synthetic_receipt"
			}
		}
	}
	for i := range r.Tasks {
		task := &r.Tasks[i]
		task.Matched = task.Calendar == task.Chain
		r.Eligible = r.Eligible && task.Matched
	}
	r.Eligible = r.Eligible && len(index) == 0 && result.Receipts == len(r.Tasks) && result.Unresolved == 0 && result.Replayed == 0
	r.pin = digest(r)
	return r, nil
}
