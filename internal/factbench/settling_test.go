package factbench

import (
	"reflect"
	"testing"
)

func TestSettlementQuorum(t *testing.T) {
	for _, tc := range []struct {
		seq      string
		original int
		verdict  string
		close    bool
	}{
		{"A", 1, unknown, false}, {"AN", 2, unknown, false},
		{"ANA", 3, anomaly, true}, {"ANAN", 2, unknown, false},
		{"ANAA", 2, anomaly, false}, {"AANN", 2, unknown, false},
		{"AANNN", 2, normal, true}, {"AANNNN", 2, normal, false},
		{"AAAN", 3, anomaly, false}, {"AANA", 2, anomaly, false},
	} {
		es := orderedVotes(tc.seq)
		a := settledReview(es, tc.original)
		last := a.Timeline[len(a.Timeline)-1]
		if a.Verdict != tc.verdict || (last.Event == 0) != tc.close || last.AtMS != es[len(es)-1].ReceivedMS {
			t.Fatal(tc, last)
		}
		if tc.close && (a.Timeline[len(es)-1].Verdict != unknown || last.Action != "settle") {
			t.Fatal("unguarded publication")
		}
	}
	es := orderedVotes("AANNN")
	copy := es[4]
	copy.ID++
	copy.ReceivedMS++
	a := settledReview(append(es, copy), 2)
	m := score(normal, a)
	if a.Timeline[5].Action != "duplicate" || a.Timeline[5].Verdict != unknown || m.CounterCorrected != 1 || m.Conclusions != 2 || m.FirstWrong != 1 || m.ReusedAfterConflict != 0 {
		t.Fatalf("duplicated receipt changed quorum or correction: %+v", m)
	}
	b := settledReview(orderedVotes("AAANNNN"), 2)
	if b.Timeline[2].Action != "share" || len(b.Timeline[3].Invalidated) != 1 || b.Timeline[5].Verdict != unknown || b.Verdict != normal {
		t.Fatal("derived recall or reversal")
	}
}

// Exhaustive histories, independent of all benchmark generators. A receipt
// prefix has exactly the same board transitions whether or not it is later
// sealed. Closure cannot introduce votes, erase mistakes or revive a tie.
func TestSettlementOnlineInvariants(t *testing.T) {
	for mask := range 1 << 9 {
		es := orderedVotes("NNNNNNNNN")
		for j := range es {
			if mask&(1<<j) != 0 {
				es[j].Signal = anomaly
			}
		}
		for _, k := range []int{1, 4, len(es)} {
			a := settledReview(es, k)
			origins := map[string]bool{}
			for j := range es {
				prefix := settledReview(es[:j+1], min(j+1, k))
				if !reflect.DeepEqual(prefix.Timeline[:j+1], a.Timeline[:j+1]) {
					t.Fatalf("lookahead %d %d %d", mask, k, j)
				}
				before := prefix.Timeline[j]
				end := prefix.Timeline[len(prefix.Timeline)-1]
				if len(prefix.Timeline) > j+1 && (end.Event != 0 || end.Action != "settle" || before.Action != "pending" ||
					before.Verdict != unknown || before.Normal != end.Normal || before.Anomaly != end.Anomaly) {
					t.Fatal("close changed evidence", mask, k, j)
				}
				winner := unknown
				if before.Normal > before.Anomaly && before.Normal >= 2 {
					winner = normal
				}
				if before.Anomaly > before.Normal && before.Anomaly >= 2 {
					winner = anomaly
				}
				if prefix.Verdict != winner {
					t.Fatal("strict final majority", mask, k, j, prefix.Verdict, winner)
				}
				steps := len(prefix.Trace.Steps)
				if end.Event == 0 {
					steps = end.FirstStep - 1
				}
				if !reflect.DeepEqual(prefix.Trace.Steps[:steps], a.Trace.Steps[:steps]) {
					t.Fatal("rewritten publication")
				}
			}
			for _, f := range a.Timeline {
				if f.Verdict != unknown && (f.Normal == f.Anomaly || f.HeldTie || (f.Verdict == anomaly) != (f.Anomaly > f.Normal)) {
					t.Fatal("tie or minority counted", f)
				}
				for _, ch := range f.Changes {
					s := a.Trace.Steps[ch.Step-1]
					if s.Kind == "support" {
						e := es[ch.Evidence[0]-1]
						if origins[e.Origin] || e.Proof != s.Proof || e.Signal != ch.Claim || e.ReceivedMS > f.AtMS {
							t.Fatal("invalid evidence", mask, k, f)
						}
						origins[e.Origin] = true
					}
					if s.Kind == "conclusion" && (f.Event != 0 && max(f.Normal, f.Anomaly)-min(f.Normal, f.Anomaly) < 2 || len(s.Uses) != 2) {
						t.Fatal("early publication")
					}
				}
			}
			m := score(anomaly, a)
			if m.Premature != 0 || m.ReusedAfterConflict != 0 {
				t.Fatal(mask, k, m)
			}
		}
	}
}
