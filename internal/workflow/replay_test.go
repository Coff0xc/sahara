package workflow

import (
	"encoding/json"
	"reflect"
	"slices"
	"strconv"
	"testing"

	"github.com/Coff0xc/sahara/internal/job"
)

func replayTask() Task {
	revoked := 5.0
	events := []Event{
		{ID: "open", Session: "a", Protocol: "http", Action: job.Open, Received: 1, Signals: []string{job.Offered}, RiskLevel: "low"},
		{ID: "other", Session: "a", Protocol: "http", Action: job.List, Received: 1, Signals: []string{job.Listed}},
		{ID: "issue", Session: "a", Protocol: "http", Action: job.Preview, Received: 3, Signals: []string{job.SSHOffered}},
		{ID: "redeem", Session: "b", Protocol: "ssh", Action: job.Open, Received: 2, Signals: []string{job.SSHJoined}},
		{ID: "pass", Session: "b", Protocol: "ssh", Action: job.Preview, Received: 3, Signals: []string{job.MCPOffered}},
		{ID: "receipt", Session: "c", Protocol: "mcp", Action: job.Receipt, Received: 4, Signals: []string{job.MCPJoined}, RiskLevel: "high"},
	}
	edges := []Edge{
		{OriginEvent: "issue", OriginSession: "a", DestinationEvent: "redeem", DestinationSession: "b", Association: "verified_reference"},
		{OriginEvent: "pass", OriginSession: "b", DestinationEvent: "receipt", DestinationSession: "c", Association: "verified_reference"},
		{OriginEvent: "other", OriginSession: "a", Association: "issued_only", RevokedAt: &revoked},
	}
	return Build(events, edges, map[string]bool{"b": true})[0]
}

func TestReplayPrefixAndLateEvidence(t *testing.T) {
	task := replayTask()
	before, _ := json.Marshal(task)
	for _, tc := range []struct {
		at                     float64
		events, links, revoked int
		joined, receipt        bool
	}{
		{1, 2, 0, 0, false, false}, {2, 3, 0, 0, false, false}, {3, 5, 1, 0, true, false}, {4, 6, 2, 0, true, true}, {5, 6, 2, 1, true, true},
	} {
		r, err := Replay(task, tc.at, nil, "")
		f := r.At
		if err != nil || f.Events != tc.events || f.Links != tc.links || f.Connected != tc.joined || f.ReceiptPath != tc.receipt || f.Revocations != tc.revoked || !reflect.DeepEqual(f, r.Without) || !r.Latest.ReceiptPath || r.Latest.Revocations != 1 {
			t.Fatal(tc, err, r)
		}
		if (f.Risk == "high") != tc.receipt || slices.Contains(f.Gaps, "retention_gap") != (tc.at >= 2) || (f.Fragments > 0) != (tc.at == 2) {
			t.Fatal(f)
		}
	}
	after, _ := json.Marshal(task)
	if string(before) != string(after) {
		t.Fatal("mutated original")
	}
}

func TestReplayCounterfactuals(t *testing.T) {
	task := replayTask()
	change, err := Replay(task, 3, nil, "finding:protocol_continuity")
	if err != nil || change.Previous == nil || change.Previous.Links != 0 || change.At.Links != 1 ||
		change.Previous.Connected || !change.At.Connected || !slices.Equal(change.Scan.Critical, []string{"redeem", "issue"}) {
		t.Fatal(change, err)
	}
	for _, tc := range []struct {
		drop    []string
		links   int
		support bool
	}{
		{[]string{"other"}, 2, true},
		{[]string{"open"}, 2, false},
		{[]string{"issue"}, 1, false},
		{[]string{"pass", "redeem"}, 0, false},
		{[]string{"receipt"}, 1, false},
		{[]string{"issue", "pass", "open", "other", "redeem", "receipt"}, 0, false},
	} {
		r, err := Replay(task, 4, tc.drop, "")
		if err != nil || r.Without.Connected != tc.support || r.Without.ReceiptPath != tc.support || r.Without.Links != tc.links || !r.At.Connected || !r.At.ReceiptPath {
			t.Fatal(tc, err, r)
		}
	}
	r, err := Replay(task, 4, nil, "receipt_path")
	want := []string{"open", "redeem", "issue", "pass", "receipt"}
	if err != nil || !slices.Equal(r.Scan.Critical, want) || !slices.Equal(r.Scan.Support, want) {
		t.Fatal(err, r.Scan)
	}
	r, err = Replay(task, 4, nil, Attempt)
	if err != nil || len(r.Scan.Critical) != 0 || len(r.Scan.Support) != 1 {
		t.Fatal(err, r.Scan)
	}
	for _, tc := range []struct {
		through float64
		exclude []string
		claim   string
	}{
		{0, nil, ""}, {2.5, nil, ""}, {1, []string{"receipt"}, ""}, {3, nil, "receipt_path"}, {3, []string{"issue", "issue"}, ""}, {4, []string{"other"}, Attempt}, {4, nil, "unknown"}, {4, []string{"other-task"}, ""},
	} {
		if _, err := Replay(task, tc.through, tc.exclude, tc.claim); err == nil {
			t.Fatal("invalid selection", tc)
		}
	}
}

func TestReplayNoWeakOrUndatedLinks(t *testing.T) {
	task := replayTask()
	task.Edges[0].OriginEvent = ""
	task.Edges[0].DestinationEvent = ""
	task.Edges[1].Association = "weak"
	r, err := Replay(task, 4, nil, "")
	if err != nil || r.At.Links != 0 || r.At.Connected || r.At.ReceiptPath || slices.Contains(r.At.Findings, "protocol_continuity") {
		t.Fatal(r, err)
	}
}

func TestReplayMissingRedemptionIsNotFutureRedemption(t *testing.T) {
	task := replayTask()
	// The MCP receipt is still in the future. No missing-redemption
	// conclusion should leak into this prefix.
	r, err := Replay(task, 3, nil, "")
	if err != nil || slices.Contains(r.At.Gaps, "retained_destination_missing") {
		t.Fatal(r, err)
	}
	// The same issuance can also survive deletion of its redemption.
	task.Events = task.Events[:len(task.Events)-1]
	task.Edges[1].Association = "destination_missing"
	task.Edges[1].DestinationSession = ""
	r, err = Replay(task, 3, []string{"pass"}, "")
	if err != nil || !slices.Contains(r.At.Gaps, "retained_destination_missing") ||
		!slices.Contains(r.Latest.Gaps, "retained_destination_missing") ||
		slices.Contains(r.Without.Gaps, "retained_destination_missing") {
		t.Fatal(r, err)
	}
}

func TestReplayDoesNotPromoteDownstreamEntry(t *testing.T) {
	task := replayTask()
	task.Events = append(task.Events, Event{ID: "another", Session: "b", Protocol: "ssh", Action: job.Open, Received: 3.5})
	r, err := Replay(task, 4, []string{"redeem"}, "")
	if err != nil || !r.At.ReceiptPath || r.Without.ReceiptPath || r.Without.Fragments != 1 ||
		!slices.Contains(r.Without.Gaps, "origin_unavailable") {
		t.Fatal(r, err)
	}
	r, err = Replay(task, 4, nil, "receipt_path")
	if err != nil || !slices.Contains(r.Scan.Critical, "redeem") || slices.Contains(r.Scan.Support, "another") {
		t.Fatal(r, err)
	}
}

func TestReplayScanStableForTiesAndAlternatives(t *testing.T) {
	task := replayTask()
	first, err := Replay(task, 1, nil, Attempt)
	if err != nil || len(first.Scan.Critical) != 0 || len(first.Scan.Support) != 1 {
		t.Fatal(first, err)
	}
	slices.Reverse(task.Events)
	second, err := Replay(task, 1, nil, Attempt)
	if err != nil || !reflect.DeepEqual(first.Scan, second.Scan) {
		t.Fatal(first.Scan, second.Scan, err)
	}
	// Duplicate IDs outside the prefix must still invalidate the source.
	task.Events = append(task.Events, task.Events[0])
	if _, err := Replay(task, 1, nil, ""); err != ErrReplayInput {
		t.Fatal("duplicate future ID", err)
	}
}

func replayAtScanLimit() Task {
	task := replayTask()
	for i := len(task.Events); i < ScanLimit; i++ {
		task.Events = append(task.Events, Event{
			ID: "list-" + strconv.Itoa(i), Session: "a", Protocol: "http", Sequence: i, Received: 1,
			Action: job.List, Signals: []string{job.Listed},
		})
	}
	return Build(task.Events, task.Edges, map[string]bool{"b": true})[0]
}

func TestReplayScanLimit(t *testing.T) {
	task := replayAtScanLimit()
	slices.Reverse(task.Events)
	before, _ := json.Marshal(task)
	r, err := Replay(task, 4, nil, "receipt_path")
	want := []string{"open", "redeem", "issue", "pass", "receipt"}
	if err != nil || r.Scan == nil || !slices.Equal(r.Scan.Critical, want) || !slices.Equal(r.Scan.Support, want) {
		t.Fatal(err, r.Scan)
	}
	after, _ := json.Marshal(task)
	if string(before) != string(after) {
		t.Fatal("scan reordered or mutated the original evidence")
	}
	task.Events = append(task.Events, Event{ID: "extra", Session: "a", Received: 4})
	if _, err := Replay(task, 4, nil, "receipt_path"); err != ErrReplayInput {
		t.Fatal("scan above limit", err)
	}
	if r, err := Replay(task, 4, []string{"extra"}, ""); err != nil || !r.Without.ReceiptPath || r.Without.Events != ScanLimit {
		t.Fatal("manual exclusion above scan limit", err, r.Without)
	}
}

func BenchmarkReplay(b *testing.B) {
	task := replayAtScanLimit()
	for _, tc := range []struct {
		name    string
		at      float64
		exclude []string
		claim   string
	}{
		{"prefix", 3, nil, ""},
		{"exclude", 4, []string{"pass"}, ""},
		{"receipt", 4, nil, "receipt_path"},
		{"finding", 4, nil, "finding:context_use"},
	} {
		b.Run(tc.name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				if _, err := Replay(task, tc.at, tc.exclude, tc.claim); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
