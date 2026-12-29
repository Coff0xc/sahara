package control

import (
	"bytes"
	"encoding/json"
	"slices"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/pkg/trialprotocol"
)

func stageNow() time.Time { return time.Unix(1700000000, 0).UTC() }

func TestReceiverStagesSignoffWithdrawal(t *testing.T) {
	now := stageNow()
	parts := stageFixture("synthetic", now.UnixMilli(), 100, false)
	first := parts[2].Records[0]
	withdrawal := first
	withdrawal.Proof = trialprotocol.HashHex([]byte("synthetic-withdrawal"))
	withdrawal.Replaces = first.Proof
	withdrawal.Withdraw = true
	withdrawal.Time++
	parts[2].Records = append(parts[2].Records, withdrawal, first)
	s, err := reduceStages(parts, now)
	if err != nil || s.Met || s.Stages["signed"].Missing != 1 || len(s.Signoffs) != 99 || s.Replayed != 2 {
		t.Fatal(err, s.Issues)
	}
	// A replay of the old receipt stays withdrawn. A new, unlinked proof
	// with the same event and actual ticket is a fresh signoff.
	replacement := first
	replacement.Proof = trialprotocol.HashHex([]byte("synthetic-signoff"))
	replacement.Time += 10
	parts[2].Records = append(parts[2].Records, replacement)
	s, err = reduceStages(parts, now)
	if err != nil || !s.Met || len(s.Signoffs) != 100 || s.Stages["signed"].OnTime != 100 {
		t.Fatal(err, s.Issues)
	}
	parts[2].Records[len(parts[2].Records)-1].Replaces = first.Proof
	if _, err = reduceStages(parts, now); err == nil {
		t.Fatal("replaced already withdrawn evidence")
	}
}

func TestReceiverStagesLifetimeAndCorrections(t *testing.T) {
	now := stageNow()
	for _, broken := range []bool{false, true} {
		parts := stageFixture("synthetic-west", now.UnixMilli(), 100, broken)
		s, err := reduceStages(parts, now)
		if err != nil || s.Met == broken || s.Retries != 1 || s.DuplicateCopies != 1 || s.Replayed != 1 || s.Sent != 101 || s.Stages["signed"].Due != 100 {
			t.Fatal(err, s.Issues, s.Stages)
		}
		for stage, m := range s.Stages {
			if m.Pending != 1 || m.NotDue != 1 || m.Due != 100 {
				t.Fatal(stage, m)
			}
		}
		if s.Stages["received"].Late != 1 || s.Stages["received"].OnTime != 99 || *s.Stages["received"].Rate != 0.99 {
			t.Fatal(s.Stages["received"])
		}
		if !broken {
			if s.Unexplained != 0 || len(s.Changes) != 1 || s.DuplicateTickets != 0 || len(s.Signoffs) != 100 ||
				s.Items[2].Times["queryable"]-s.Items[2].Times["sent"] != 41000 {
				t.Fatal(s.Issues)
			}
		} else if s.Unexplained != 4 || s.DuplicateTickets != 1 || len(s.Changes) != 2 || !s.Changes[1].Withdraw ||
			s.Stages["signed"].Missing != 1 || s.Stages["signed"].Conflict != 1 || s.Stages["queryable"].Missing != 1 {
			t.Fatal(s.Issues, s.Stages)
		}
	}
}

func TestReceiverStagesDifferentDueDenominators(t *testing.T) {
	now := stageNow()
	parts := stageFixture("synthetic-east", now.UnixMilli(), 6, false)
	// Each exact deadline is due. The youngest sent item is not due.
	ages := []int64{30000, 60000, 120000, 3600000, 29999, 0}
	var sends []stageEvidence
	for i, age := range ages {
		item := parts[0].Records[i+2]
		item.Time = now.UnixMilli() - age
		sends = append(sends, item)
	}
	parts[0].Records = sends
	parts[1].Records = []stageEvidence{}
	parts[2].Records = []stageEvidence{}
	s, err := reduceStages(parts, now)
	if err != nil || s.Met || s.Unexplained != 4 {
		t.Fatal(err, s.Issues)
	}
	for stage, n := range map[string]int{"received": 4, "queryable": 3, "ticket": 2, "signed": 1} {
		m := s.Stages[stage]
		if m.Due != n || m.Missing != n || m.Pending != 6-n || m.Rate == nil || *m.Rate != 0 {
			t.Fatal(stage, m)
		}
	}
	parts[0].Records = sends[4:]
	s, err = reduceStages(parts, now)
	if err != nil || s.Met || s.Stages["received"].Rate != nil {
		t.Fatal(err, s.Issues)
	}
	parts = stageFixture("synthetic-east", now.UnixMilli(), 99, false)
	parts[1].Records[0].Time--
	s, err = reduceStages(parts, now)
	if err != nil || s.Met || s.Unexplained != 0 || s.Stages["received"].OnTime != 99 {
		t.Fatal(err, s.Issues)
	}
}

func TestReceiverStagesCorruptScopeAndRows(t *testing.T) {
	now := stageNow()
	for name, mutate := range map[string]func([]stageExtract){
		"unknown_role":        func(p []stageExtract) { p[0].Role = "client" },
		"foreign_scope":       func(p []stageExtract) { p[1].Authorization = p[1].Receiver },
		"different_cutoff":    func(p []stageExtract) { p[2].AsOf-- },
		"unauthorized_signed": func(p []stageExtract) { p[1].Records = append(p[1].Records, p[2].Records[0]) },
		"erase_sender": func(p []stageExtract) {
			p[0].Records[1].Replaces = p[0].Records[0].Proof
			p[0].Records[1].Withdraw = true
		},
		"proof_reuse": func(p []stageExtract) { p[1].Records[2].Proof = p[1].Records[0].Proof },
		"ticket_rewrite": func(p []stageExtract) {
			r := p[1].Records[2]
			r.Ticket = p[1].Receiver
			p[1].Records = append(p[1].Records, r)
		},
		"cross_event": func(p []stageExtract) { p[2].Records[1].Replaces = p[2].Records[0].Proof },
		"cross_stage": func(p []stageExtract) { p[1].Records[1].Replaces = p[1].Records[0].Proof },
		"future":      func(p []stageExtract) { p[1].Records[0].Time = now.UnixMilli() + 1 },
	} {
		t.Run(name, func(t *testing.T) {
			parts := stageFixture("synthetic", now.UnixMilli(), 5, false)
			mutate(parts)
			if _, err := reduceStages(parts, now); err == nil {
				t.Fatal("accepted bad stage evidence")
			}
		})
	}
}

func TestReceiverStagesOrderAndSignoff(t *testing.T) {
	now := stageNow()
	parts := stageFixture("synthetic", now.UnixMilli(), 100, false)
	parts[1].Records[1].Time = parts[1].Records[0].Time - 1
	parts[2].Records[0].Time = parts[1].Records[2].Time - 1
	parts[1].Records[7].Ticket = parts[1].Records[2].Ticket
	parts[2].Records[2].Event = "70000000-0000-4000-8000-000000000003"
	s, err := reduceStages(parts, now)
	if err != nil || s.Met || s.Stages["queryable"].Conflict != 1 || s.Stages["signed"].Conflict < 1 ||
		s.Stages["ticket"].Conflict != 2 || s.Stages["signed"].Missing != 1 {
		t.Fatal(err, s.Issues, s.Stages)
	}
	parts = stageFixture("synthetic", now.UnixMilli(), 100, false)
	parts[1].Records[0].Time++ // already late
	parts[1].Records[3].Time = parts[0].Records[2].Time + 31000
	parts[1].Records[4] = parts[1].Records[3]
	parts[1].Records[5].Time = parts[1].Records[3].Time
	s, err = reduceStages(parts, now)
	if err != nil || s.Met || s.Unexplained != 0 || s.Stages["received"].OnTime != 98 {
		t.Fatal(err, s.Issues, s.Stages)
	}
}

func TestReceiverStagesPinnedExtracts(t *testing.T) {
	now := stageNow()
	pins, data, err := SyntheticStageFiles(now, false)
	if err != nil {
		t.Fatal(err)
	}
	review := func(p, b []byte) (ReceiverStageReview, error) {
		return ReviewReceiverStages(bytes.NewReader(p), bytes.NewReader(b), now)
	}
	result, err := review(pins, data)
	if err != nil || !result.Met || result.Human || result.Field || result.Send || len(result.Receivers) != 2 {
		t.Fatal(err)
	}
	for name, change := range map[string]func(*stageRoster, *stageBundle){
		"drop_receiver":  func(_ *stageRoster, b *stageBundle) { b.Extracts = b.Extracts[:3] },
		"drop_sent":      func(_ *stageRoster, b *stageBundle) { b.Extracts[0].Body.Records = b.Extracts[0].Body.Records[1:] },
		"drop_receipt":   func(_ *stageRoster, b *stageBundle) { b.Extracts[1].Body.Records = b.Extracts[1].Body.Records[1:] },
		"repeat_extract": func(_ *stageRoster, b *stageBundle) { b.Extracts[2] = b.Extracts[1] },
		"different_key": func(r *stageRoster, _ *stageBundle) {
			r.Receivers[0].Keys["receiver"] = r.Receivers[1].Keys["receiver"]
		},
		"wrong_manifest": func(r *stageRoster, _ *stageBundle) { r.Receivers[0].SenderHash = r.Receivers[1].SenderHash },
		"swap_signature": func(_ *stageRoster, b *stageBundle) { b.Extracts[2].Signature = b.Extracts[5].Signature },
		"alter_time":     func(_ *stageRoster, b *stageBundle) { b.Extracts[1].Body.Records[0].Time-- },
	} {
		t.Run(name, func(t *testing.T) {
			var r stageRoster
			var b stageBundle
			if json.Unmarshal(pins, &r) != nil || json.Unmarshal(data, &b) != nil {
				t.Fatal("fixture")
			}
			change(&r, &b)
			p, _ := json.Marshal(r)
			x, _ := json.Marshal(b)
			if got, err := review(p, x); err == nil || len(got.Receivers) > 0 || got.Met {
				t.Fatal("released partial or unverified results")
			}
		})
	}
	for _, bad := range [][]byte{
		bytes.Replace(data, []byte(`"format"`), []byte(`"Format"`), 1),
		bytes.Replace(data, []byte(`"format"`), []byte(`"format":null,"format"`), 1),
		append(slices.Clone(data), '[', ']'),
	} {
		if _, err := review(pins, bad); err == nil {
			t.Fatal("accepted malformed envelope")
		}
	}
	var shuffled stageBundle
	json.Unmarshal(data, &shuffled)
	slices.Reverse(shuffled.Extracts)
	reversed, _ := json.Marshal(shuffled)
	a, _ := json.Marshal(result)
	r, err := review(pins, reversed)
	b, _ := json.Marshal(r)
	if err != nil || !bytes.Equal(a, b) {
		t.Fatal("order-dependent review", err)
	}
}

func TestReceiverStagesLargeSignedWindow(t *testing.T) {
	now := stageNow()
	parts := stageFixture("synthetic", now.UnixMilli(), 1500, false)
	pin, signed, err := signStageFixture(parts)
	if err != nil {
		t.Fatal(err)
	}
	pins, _ := json.Marshal(stageRoster{stageFormat, []stagePin{pin}})
	data, _ := json.Marshal(stageBundle{stageFormat, signed})
	start := time.Now()
	got, err := ReviewReceiverStages(bytes.NewReader(pins), bytes.NewReader(data), now)
	if err != nil || !got.Met || got.Receivers[0].Stages["signed"].Due != 1500 {
		t.Fatal(err)
	}
	t.Logf("synthetic_events=1501 due=1500 records=%d bytes=%d verify_and_reduce_ms=%d",
		len(parts[0].Records)+len(parts[1].Records)+len(parts[2].Records), len(data), time.Since(start).Milliseconds())
}
