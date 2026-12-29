package enterprise

import (
	"fmt"
	"time"
)

// Counts are accepted, unique operations, not deliveries. An operator keeps
// both checkpoints independently of the proposed replay. These are synthetic
// consistency checks, not signatures or directory permissions.
type IdentityCheckpoint struct {
	Count int    `json:"count"`
	Head  string `json:"head_sha256"`
}

type IdentityReviewRequest struct {
	Approved IdentityCheckpoint `json:"approved"`
	Current  IdentityCheckpoint `json:"current"`
	ReadID   int                `json:"read_id"`
	AsOf     time.Time          `json:"as_of"`
}

type IdentityReviewReport struct {
	Format          string                `json:"format"`
	Source          string                `json:"source"`
	Clock           string                `json:"clock"`
	Authorized      bool                  `json:"field_authorized"`
	Review          IdentityReviewRequest `json:"review"`
	Organization    int                   `json:"org"`
	Member          int                   `json:"member"`
	Step            string                `json:"step"`
	GrantID         int                   `json:"original_grant_id"`
	GrantRevision   int                   `json:"original_grant_revision"`
	Proposer        int                   `json:"proposer"`
	Approver        int                   `json:"approver"`
	AtRead          string                `json:"historical_decision"`
	ReadRevision    int                   `json:"historical_directory_revision"`
	ReadDigest      string                `json:"historical_read_sha256"`
	OriginalState   string                `json:"original_grant_state"`
	EndedAt         time.Time             `json:"original_ended_at,omitzero"`
	EndedBy         int                   `json:"original_ended_by,omitempty"`
	CurrentRevision int                   `json:"current_directory_revision"`
	CurrentGrant    int                   `json:"current_grant_id,omitempty"`
	CurrentStatus   string                `json:"current_decision"`
}

func identityCalendar(org int) (CalendarPackage, error) {
	b := Binding{"synthetic", "lab", fmt.Sprintf("org-%02d", org), "lab"}
	return CompileCalendar(b, SyntheticCalendar(b))
}

// ReviewIdentityRead traces an allowed historical read back to its approved
// appointment, then evaluates the same duty at the newest verified revision.
// It never appends a read, releases a new business object, or restores a grant.
func ReviewIdentityRead(batch IdentityBatch, req IdentityReviewRequest) (IdentityReviewReport, error) {
	var bad IdentityReviewReport
	req.AsOf = req.AsOf.UTC()
	if req.ReadID <= 0 || req.Approved.Count < 1 || req.Current.Count < req.Approved.Count ||
		req.AsOf.Year() < 1970 || req.AsOf.Year() > 9999 || !calendarDigest(req.Current.Head) {
		return bad, ErrIdentity
	}
	r, err := CheckIdentityPrefix(batch, req.Approved.Count, req.Approved.Head)
	if err != nil || len(r.History) != req.Current.Count || r.Head != req.Current.Head ||
		req.AsOf.Before(r.History[len(r.History)-1].Event.At) {
		return bad, ErrIdentity
	}

	var read IdentityRecord
	for _, row := range r.History[:req.Approved.Count] {
		if row.Event.ID == req.ReadID {
			read = row
			break
		}
	}
	if read.Event.Kind != "read" || read.Status != "allowed" || read.Grant == 0 {
		return bad, ErrIdentity
	}
	out := IdentityReviewReport{
		Format: "sahara-synthetic-identity-review-v1", Source: "synthetic", Clock: "simulated", Review: req,
		Organization: read.Event.Org, Member: read.Event.Member, Step: read.Event.Step,
		GrantID: read.Grant, AtRead: read.Status, ReadRevision: read.Revision,
		ReadDigest: read.Digest, OriginalState: "active",
	}
	var original, latest IdentityEvent
	for _, row := range r.History {
		e := row.Event
		if e.Org != read.Event.Org || e.Kind == "read" {
			continue
		}
		// Revisions are per organization. Grants are per member in that
		// organization, even when two people have the same display alias.
		out.CurrentRevision = row.Revision
		if e.Member != read.Event.Member {
			continue
		}
		latest = e
		if e.ID == read.Grant {
			original = e
			out.GrantRevision, out.Proposer, out.Approver = row.Revision, e.Maker, e.Checker
		} else if original.ID != 0 && out.EndedAt.IsZero() && e.At.Before(original.Until) {
			out.EndedAt, out.EndedBy = e.At, e.ID
			switch e.Kind {
			case "transfer":
				out.OriginalState = "transferred"
			case "role":
				out.OriginalState = "role_changed"
			case "revoke":
				out.OriginalState = "revoked"
			default:
				return bad, ErrIdentity
			}
		}
	}
	if original.ID == 0 {
		return bad, ErrIdentity
	}
	if out.EndedAt.IsZero() && !req.AsOf.Before(original.Until) {
		out.OriginalState, out.EndedAt = "expired", original.Until
	}
	probe := read.Event
	probe.Expected, probe.At = out.CurrentRevision, req.AsOf
	out.CurrentStatus = identityRead(probe, latest, out.CurrentRevision)
	if latest.Kind != "revoke" && probe.At.Before(latest.Until) {
		out.CurrentGrant = latest.ID
	}
	if out.CurrentStatus == "allowed" {
		p, err := identityCalendar(probe.Org)
		if err != nil {
			return bad, ErrIdentity
		}
		if _, _, ok := identityView(&p, probe); !ok {
			out.CurrentStatus = "unavailable"
		}
	}
	return out, nil
}
