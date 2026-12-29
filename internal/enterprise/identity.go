package enterprise

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/Coff0xc/sahara/internal/job"
)

const IdentityFormat = "sahara-synthetic-identity-v1"

var ErrIdentity = errors.New("invalid synthetic identity journal")

// ReadSyntheticBatch adds strict, recursive case and null checks to Decode.
// These lab formats have closed field lists and no free-form extensions.
func ReadSyntheticBatch(in io.Reader, out any) error {
	raw, err := io.ReadAll(io.LimitReader(in, (1<<20)+1))
	var tree map[string]any
	if err != nil || Decode(bytes.NewReader(raw), out) != nil || json.Unmarshal(raw, &tree) != nil || tree == nil || !metadataKeys(tree, false) {
		return errors.New("invalid synthetic batch")
	}
	return nil
}

// Directory subjects, reviewers and organizations inhabit separate, bounded
// numeric namespaces. There are no fields for names, issuers, credentials,
// external directory identifiers, URLs or production authorization.
type IdentityEvent struct {
	ID         int       `json:"id"`
	Org        int       `json:"org"`
	Member     int       `json:"member"`
	Expected   int       `json:"expected_revision"`
	At         time.Time `json:"at"`
	Kind       string    `json:"kind"`
	Department string    `json:"department,omitempty"`
	Role       string    `json:"role,omitempty"`
	Until      time.Time `json:"valid_until,omitzero"`
	Board      int       `json:"approval_org,omitempty"`
	Maker      int       `json:"proposer,omitempty"`
	Checker    int       `json:"approver,omitempty"`
	Owner      int       `json:"object_org,omitempty"`
	Step       string    `json:"step,omitempty"`
}

type IdentityBatch struct {
	Source string          `json:"source"`
	Mode   string          `json:"mode"`
	Format string          `json:"format"`
	Events []IdentityEvent `json:"events"`
}

func (e *IdentityEvent) UnmarshalJSON(raw []byte) error {
	type plain IdentityEvent
	var v plain
	var fields map[string]any
	if Decode(bytes.NewReader(raw), &v) != nil || json.Unmarshal(raw, &fields) != nil || fields["expected_revision"] == nil || !metadataKeys(fields, false) {
		return ErrIdentity
	}
	*e = IdentityEvent(v)
	return nil
}

type IdentityRecord struct {
	Event          IdentityEvent `json:"event"`
	Alias          string        `json:"alias"`
	Revision       int           `json:"directory_revision"`
	Grant          int           `json:"grant_id,omitempty"`
	Status         string        `json:"status"`
	Calendar       string        `json:"calendar_sha256,omitempty"`
	ObjectRevision int           `json:"object_revision,omitempty"`
	ObjectDigest   string        `json:"object_revision_sha256,omitempty"`
	Previous       string        `json:"previous_sha256,omitempty"`
	Digest         string        `json:"sha256"`
}

type IdentityReport struct {
	Format     string           `json:"format"`
	Source     string           `json:"source"`
	Clock      string           `json:"clock"`
	Authorized bool             `json:"field_authorized"`
	Allowed    int              `json:"allowed_reads"`
	Denied     int              `json:"denied_reads"`
	Replayed   int              `json:"replayed"`
	Head       string           `json:"head_sha256"`
	History    []IdentityRecord `json:"history"`
}

type identityDuty struct {
	dept   string
	review bool
}

var identityDuties = map[string]identityDuty{
	"portal": {"purchasing", false}, "summary": {"purchasing", false},
	"approval": {"purchasing", true}, "purchase_receipt": {"purchasing", true},
	"inventory": {"warehouse", false}, "budget": {"finance", true},
	"search": {"artifacts", false}, "manifest": {"artifacts", false}, "artifact_receipt": {"artifacts", true},
}

func validIdentityRole(e IdentityEvent) bool {
	switch e.Department {
	case "purchasing", "finance", "warehouse", "artifacts":
	default:
		return false
	}
	return e.Role == "reader" || e.Role == "reviewer"
}

// Use E25's reviewed synthetic inputs and E26's actual access/snapshot rules.
// A successful read is a simulated permission check, never an order, a
// receipt issuance or a change to any role in the control center.
func identityView(p *CalendarPackage, e IdentityEvent) (int, string, bool) {
	rule := reviewRoles[e.Step]
	for _, obj := range p.Objects {
		if obj.Template != rule.template {
			continue
		}
		clock := job.Enterprise{Input: job.EnterpriseInput{TimeZone: obj.Input.TimeZone, SnapshotMins: obj.Input.SnapshotMins}, Inventory: &obj.Inventory}
		snap, _ := clock.ProjectAt(rule.protocol, e.At)
		r, ok := p.At(obj.Template, snap.SnapshotAt, snap.SnapshotAt)
		if !ok {
			return 0, "", false
		}
		input := ReviewRead{Template: obj.Template, Object: obj.ID, Step: e.Step, Protocol: rule.protocol, Revision: r.Revision, Edition: r.Edition, Digest: r.SHA256, Observed: e.At, Received: e.At, Outcome: "ok"}
		row, err := reviewState(input, obj, p)
		if err != nil || row.State != "matched" {
			return 0, "", false
		}
		return r.Revision, r.SHA256, true
	}
	return 0, "", false
}

func identityRead(e, grant IdentityEvent, rev int) string {
	d := identityDuties[e.Step]
	switch {
	case e.Org != e.Owner:
		return "other_organization"
	case e.Expected != rev:
		return "stale_revision"
	case grant.ID == 0:
		return "unassigned"
	case grant.Kind == "revoke":
		return "revoked"
	case !e.At.Before(grant.Until):
		return "expired"
	case grant.Department != d.dept || d.review && grant.Role != "reviewer":
		return "role_denied"
	default:
		return "allowed"
	}
}

func validIdentityChange(e, old IdentityEvent) bool {
	if e.Owner != 0 || e.Step != "" || e.Board != e.Org || e.Maker < 1 || e.Maker > 8 || e.Checker < 1 || e.Checker > 8 || e.Maker == e.Checker {
		return false
	}
	active := old.ID != 0 && old.Kind != "revoke" && e.At.Before(old.Until)
	if e.Kind == "revoke" {
		return active && e.Until.IsZero() && e.Department == "" && e.Role == ""
	}
	if !validIdentityRole(e) || !e.Until.After(e.At) || e.Until.Sub(e.At) > 90*24*time.Hour {
		return false
	}
	switch e.Kind {
	case "appoint":
		return !active
	case "role":
		return active && old.Department == e.Department && old.Role != e.Role
	case "transfer":
		return active && old.Department != e.Department
	}
	return false
}

// ReplayIdentity replays an ordered, immutable journal. Late edits cannot be
// inserted by a stale caller. Keep the previously approved digest independently
// and verify it with CheckIdentityPrefix before accepting an extension.
func ReplayIdentity(batch IdentityBatch) (IdentityReport, error) {
	var zero IdentityReport
	if batch.Source != "synthetic" || batch.Mode != "replay" || batch.Format != IdentityFormat || len(batch.Events) == 0 || len(batch.Events) > 2048 {
		return zero, ErrIdentity
	}
	r := IdentityReport{Format: IdentityFormat, Source: "synthetic", Clock: "simulated"}
	grants := map[[2]int]IdentityEvent{}
	seen := map[int]IdentityEvent{}
	revisions := map[int]int{}
	packages := map[int]CalendarPackage{}
	var last time.Time
	for _, e := range batch.Events {
		e.At, e.Until = e.At.UTC(), e.Until.UTC()
		if e.ID < 1 || e.ID > 999999 || e.Org < 1 || e.Org > 8 || e.Member < 1 || e.Member > 9999 || e.Expected < 0 ||
			e.At.Year() < 1970 || e.At.Year() > 9999 || e.Until.Year() > 9999 {
			return zero, ErrIdentity
		}
		if prior, ok := seen[e.ID]; ok {
			if prior != e {
				return zero, ErrIdentity
			}
			r.Replayed++
			continue
		}
		if e.At.Before(last) {
			return zero, ErrIdentity
		}
		seen[e.ID] = e
		last = e.At
		key := [2]int{e.Org, e.Member}
		old := grants[key]
		row := IdentityRecord{Event: e, Alias: fmt.Sprintf("sim-person-%04d", e.Member), Revision: revisions[e.Org], Previous: r.Head}
		if e.Kind == "read" {
			if _, ok := identityDuties[e.Step]; !ok || e.Owner < 1 || e.Owner > 8 || e.Department != "" || e.Role != "" || !e.Until.IsZero() || e.Maker != 0 || e.Checker != 0 || e.Board != 0 {
				return zero, ErrIdentity
			}
			row.Status = identityRead(e, old, row.Revision)
			if old.Kind != "revoke" {
				row.Grant = old.ID
			}
			if row.Status == "allowed" {
				p, ok := packages[e.Org]
				if !ok {
					var err error
					p, err = identityCalendar(e.Org)
					if err != nil {
						return zero, ErrIdentity
					}
					packages[e.Org] = p
				}
				var available bool
				row.ObjectRevision, row.ObjectDigest, available = identityView(&p, e)
				if !available {
					row.Status = "unavailable"
				} else {
					row.Calendar = p.SHA256
				}
			}
			if row.Status == "allowed" {
				r.Allowed++
			} else {
				r.Denied++
			}
		} else {
			if e.Expected != row.Revision || !validIdentityChange(e, old) {
				return zero, ErrIdentity
			}
			row.Revision++
			revisions[e.Org] = row.Revision
			grants[key] = e
			row.Status = "recorded"
			if e.Kind == "revoke" {
				row.Grant = old.ID
			}
		}
		row.Digest = digest(row)
		r.Head = row.Digest
		r.History = append(r.History, row)
	}
	return r, nil
}

func CheckIdentityPrefix(batch IdentityBatch, count int, pinned string) (IdentityReport, error) {
	r, err := ReplayIdentity(batch)
	if err != nil || count < 1 || count > len(r.History) || !calendarDigest(pinned) || r.History[count-1].Digest != pinned {
		return IdentityReport{}, ErrIdentity
	}
	return r, nil
}

func SyntheticIdentityBatch() IdentityBatch {
	b := IdentityBatch{Format: IdentityFormat, Source: "synthetic", Mode: "replay"}
	at := time.Date(2027, 2, 22, 14, 0, 0, 0, time.UTC)
	add := func(e IdentityEvent) {
		e.ID = len(b.Events) + 1
		e.At = at.Add(time.Duration(e.ID-1) * time.Second)
		e.Member = 1
		if e.Kind != "read" {
			e.Board, e.Maker, e.Checker = e.Org, 1, 2
			if e.Kind != "revoke" {
				e.Until = at.Add(15 * time.Second)
			}
		}
		b.Events = append(b.Events, e)
	}
	read := func(org, owner, expected int, step string) {
		add(IdentityEvent{Org: org, Owner: owner, Expected: expected, Kind: "read", Step: step})
	}
	add(IdentityEvent{Org: 1, Kind: "appoint", Department: "purchasing", Role: "reader"})
	read(1, 1, 1, "portal")
	read(1, 1, 1, "approval")
	add(IdentityEvent{Org: 1, Expected: 1, Kind: "role", Department: "purchasing", Role: "reviewer"})
	read(1, 1, 2, "approval")
	add(IdentityEvent{Org: 2, Kind: "appoint", Department: "artifacts", Role: "reader"})
	read(2, 1, 1, "portal")
	read(2, 2, 1, "search")
	add(IdentityEvent{Org: 1, Expected: 2, Kind: "transfer", Department: "artifacts", Role: "reviewer"})
	read(1, 1, 3, "approval")
	read(1, 1, 3, "manifest")
	add(IdentityEvent{Org: 1, Expected: 3, Kind: "revoke"})
	read(1, 1, 4, "manifest")
	read(1, 1, 3, "manifest")
	read(2, 2, 1, "search")
	read(2, 2, 1, "search")
	return b
}
