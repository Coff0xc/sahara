package control

import (
	"cmp"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/Coff0xc/sahara/pkg/trialprotocol"
)

var errStageLedger = errors.New("invalid synthetic stage ledger")

func stageDeadlines() map[string]int64 {
	return map[string]int64{"received": 30000, "queryable": 60000, "ticket": 120000, "signed": 3600000}
}

type stageEvidence struct {
	receiverRecord
	Ticket string `json:"ticket_sha256,omitempty"`
}

type stageExtract struct {
	Role          string          `json:"role"`
	Receiver      string          `json:"receiver_sha256"`
	Authorization string          `json:"authorization_sha256"`
	AsOf          int64           `json:"as_of_ms"`
	Records       []stageEvidence `json:"records"`
}

type stageMetric struct {
	Deadline int64    `json:"deadline_ms"`
	Due      int      `json:"due"`
	OnTime   int      `json:"on_time"`
	Missing  int      `json:"missing"`
	Late     int      `json:"late"`
	Conflict int      `json:"conflict"`
	NotDue   int      `json:"not_due"`
	Pending  int      `json:"pending"`
	Rate     *float64 `json:"on_time_rate"`
}

type stageSummary struct {
	Receiver         string                  `json:"receiver_sha256"`
	Authorization    string                  `json:"authorization_sha256"`
	AsOf             int64                   `json:"as_of_ms"`
	Batch            string                  `json:"batch_sha256"`
	Manifest         string                  `json:"sender_extract_sha256"`
	ReceiverExtract  string                  `json:"receiver_extract_sha256"`
	SignoffExtract   string                  `json:"signoff_extract_sha256"`
	Sent             int                     `json:"sent"`
	Retries          int                     `json:"retries"`
	DuplicateCopies  int                     `json:"duplicate_receipts"`
	Replayed         int                     `json:"replayed_rows"`
	DuplicateTickets int                     `json:"duplicate_tickets"`
	Unexplained      int                     `json:"unexplained_events"`
	Stages           map[string]*stageMetric `json:"stages"`
	Items            []receiverEvent         `json:"events"`
	Issues           map[string][]string     `json:"exceptions"`
	Changes          []stageEvidence         `json:"changes"`
	Signoffs         []stageEvidence         `json:"active_signoff_receipts"`
	Met              bool                    `json:"synthetic_thresholds_met"`
}

func stageHash(s string) bool {
	return trialprotocol.ValidSHA256(s) && s != trialprotocol.ZeroHash && strings.ToLower(s) == s
}

func (row stageEvidence) valid(role string) bool {
	if !stageHash(row.Proof) || row.Replaces != "" && !stageHash(row.Replaces) {
		return false
	}
	link := row.Stage == "ticket" || row.Stage == "signed"
	if link && !stageHash(row.Ticket) || !link && row.Ticket != "" {
		return false
	}
	switch role {
	case "sender":
		return row.Stage == "sent" && row.Replaces == "" && !row.Withdraw
	case "receiver":
		return row.Stage == "received" || row.Stage == "queryable" || row.Stage == "ticket"
	case "signoff":
		return row.Stage == "signed"
	}
	return false
}

// This extends the existing local batch reducer. A retry never resets the
// clock. Sender extracts cannot remove a previously sent event. The signer
// must identify the specific, still-active, earlier ticket.
func reduceStages(parts []stageExtract, now time.Time) (stageSummary, error) {
	var s stageSummary
	if len(parts) != 3 || len(parts[0].Records) == 0 {
		return s, errStageLedger
	}
	deadlines := stageDeadlines()
	seen, active := map[string]stageEvidence{}, map[string]stageEvidence{}
	var batches []receiverBatch
	sends := 0
	s.Changes = []stageEvidence{}
	for i, p := range parts {
		if p.Role != stageRoles[i] || p.Receiver != parts[0].Receiver || p.Authorization != parts[0].Authorization ||
			p.AsOf != parts[0].AsOf || p.AsOf > now.UnixMilli() || p.Records == nil || !stageHash(p.Receiver) || !stageHash(p.Authorization) {
			return s, errStageLedger
		}
		b := receiverBatch{Receiver: p.Receiver, Authorization: p.Authorization, AsOf: p.AsOf, Deadlines: deadlines}
		for _, row := range p.Records {
			if !row.valid(p.Role) {
				return s, errStageLedger
			}
			b.Records = append(b.Records, row.receiverRecord)
			if old, ok := seen[row.Proof]; ok {
				if old != row {
					return s, errStageLedger
				}
				continue
			}
			seen[row.Proof] = row
			if row.Stage == "sent" {
				sends++
			}
			if row.Replaces != "" {
				// reconcile validates event, stage and active ancestry.
				delete(active, row.Replaces)
				s.Changes = append(s.Changes, row)
			}
			if !row.Withdraw {
				active[row.Proof] = row
			}
		}
		if len(b.Records) > 0 {
			batches = append(batches, b)
		}
	}
	b, ok := combineReceivers(batches)
	if !ok {
		return s, errStageLedger
	}
	base, ok := b.reconcile()
	if !ok || base.Sent == 0 || base.Corrections != len(s.Changes) {
		return s, errStageLedger
	}
	s.Receiver, s.Authorization, s.AsOf = b.Receiver, b.Authorization, b.AsOf
	s.Batch, s.Items = base.Batch, base.Items
	s.Sent, s.Retries, s.Replayed = base.Sent, sends-base.Sent, base.Replays
	s.Stages = map[string]*stageMetric{}
	for stage, d := range deadlines {
		s.Stages[stage] = &stageMetric{Deadline: d}
	}
	s.Issues = map[string][]string{}
	s.Signoffs = []stageEvidence{}
	issue := func(event, code string) {
		if !slices.Contains(s.Issues[event], code) {
			s.Issues[event] = append(s.Issues[event], code)
		}
	}
	tickets := map[string]map[string]int64{}
	owners := map[string]string{}
	for _, row := range active {
		switch row.Stage {
		case "signed":
			s.Signoffs = append(s.Signoffs, row)
		case "ticket":
			if tickets[row.Event] == nil {
				tickets[row.Event] = map[string]int64{}
			}
			if prior := tickets[row.Event][row.Ticket]; prior == 0 || row.Time < prior {
				tickets[row.Event][row.Ticket] = row.Time
			}
			if owner, ok := owners[row.Ticket]; ok && owner != row.Event {
				issue(owner, "ticket_reused")
				issue(row.Event, "ticket_reused")
			} else {
				owners[row.Ticket] = row.Event
			}
		}
	}
	slices.SortFunc(s.Signoffs, func(a, b stageEvidence) int {
		if n := cmp.Compare(a.Event, b.Event); n != 0 {
			return n
		}
		return cmp.Compare(a.Proof, b.Proof)
	})
	for _, row := range s.Signoffs {
		if created := tickets[row.Event][row.Ticket]; created == 0 || created > row.Time {
			issue(row.Event, "signoff_unlinked")
		}
	}
	for i := range s.Items {
		item := &s.Items[i]
		id := item.Event
		if excess := len(tickets[id]) - 1; excess > 0 {
			s.DuplicateTickets += excess
			issue(id, "duplicate_ticket")
		}
		sent := item.Times["sent"]
		if sent == 0 {
			issue(id, "unmatched")
			continue
		}
		s.DuplicateCopies += max(0, item.Copies-1)
		last := sent
		for _, stage := range receiverStages[1:] {
			m := s.Stages[stage]
			at := item.Times[stage]
			if at != 0 && at < last || stage == "signed" && slices.Contains(s.Issues[id], "signoff_unlinked") ||
				(stage == "ticket" || stage == "signed") && slices.Contains(s.Issues[id], "ticket_reused") {
				item.State[stage] = "conflict"
			}
			last = max(last, at)
			state := item.State[stage]
			if state == "conflict" || state == "unlinked" {
				issue(id, stage+"_conflict")
			}
			if s.AsOf-sent < m.Deadline {
				m.NotDue++
				if state == "pending" {
					m.Pending++
				}
				continue
			}
			m.Due++
			switch state {
			case "observed":
				m.OnTime++
			case "late":
				m.Late++
			case "timeout":
				m.Missing++
				issue(id, stage+"_missing")
			case "conflict", "unlinked":
				m.Conflict++
			default:
				return stageSummary{}, errStageLedger
			}
		}
	}
	for _, codes := range s.Issues {
		slices.Sort(codes)
	}
	s.Unexplained = len(s.Issues)
	s.Met = s.Unexplained == 0 && s.DuplicateTickets == 0 && s.Stages["signed"].Due >= 100
	for _, m := range s.Stages {
		if m.Due+m.NotDue != s.Sent || m.OnTime+m.Late+m.Conflict+m.Missing != m.Due {
			return stageSummary{}, errStageLedger
		}
		m.Rate = receiverRate(m.OnTime, m.Due)
		s.Met = s.Met && m.Due > 0 && 100*m.OnTime >= 99*m.Due
	}
	return s, nil
}
