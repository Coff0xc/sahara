package defensereview

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/Coff0xc/sahara/internal/defenselab"
	"github.com/Coff0xc/sahara/internal/operator"
	"github.com/google/uuid"
)

func TestRegressionReproducibleAndIndependentlyChecked(t *testing.T) {
	pub, key := testKeys(t)
	b := signedFixture(t, pub, key, true)
	create := Decision{Actor: "operator:analyst", Role: operator.Analyst, Action: "create", At: 1}
	r, err := NewRegression(b, "", "access-control", uuid.NewString(), create, key)
	if err != nil || r.Status != "pending" {
		t.Fatal(err, r.Status, r.Reasons)
	}
	approve := Decision{Actor: "operator:approver", Role: operator.Approver, Action: "approve", At: 2}
	run := Decision{Actor: create.Actor, Role: create.Role, Action: "run", At: 3}
	if _, err = r.Advance(t.Context(), b, run, key); !errors.Is(err, ErrRegressionState) {
		t.Fatal("unapproved execution", err)
	}
	self := approve
	self.Actor = create.Actor
	if _, err = r.Advance(t.Context(), b, self, key); !errors.Is(err, ErrRegressionRole) {
		t.Fatal("self approval", err)
	}
	advance := func(d Decision) {
		t.Helper()
		r, err = r.Advance(t.Context(), b, d, key)
		if err != nil {
			t.Fatal(d.Action, err)
		}
		wire, e := json.Marshal(r)
		if e != nil {
			t.Fatal(e)
		}
		var stored Regression
		if err = json.Unmarshal(wire, &stored); err != nil {
			t.Fatal(err)
		}
		r = stored
	}
	advance(approve)
	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err = r.Advance(canceled, b, run, key); !errors.Is(err, context.Canceled) {
		t.Fatal("cancellation", err)
	}
	advance(run)
	advance(run)
	if r.Verdict != "pass" || r.Details[0].SHA != r.Details[1].SHA {
		t.Fatal("repeat mismatch", r.Verdict, r.Reasons)
	}
	scores := r.Details[0].Branches
	if len(scores) != 4 || scores[1].Normal != 19 || scores[1].Complete != 19 || scores[1].Permissions != 30 ||
		scores[1].Correct != 30 || scores[0].Correct != 20 || scores[2].Complete != 18 || scores[1].HistoricalMatches != 2 || !scores[1].BaselineRepeated ||
		scores[1].Impact == nil || scores[1].Impact.Avoided != 10 || scores[1].Impact.ManualReviews != 1 || scores[2].Impact.NormalLost != 1 {
		t.Fatalf("unexpected denominators %+v", scores)
	}
	d := approve
	d.Action = "verify"
	advance(d)
	d.Action = "signoff"
	advance(d)
	d.Action = "release"
	d.ReleaseID = uuid.NewString()
	advance(d)
	followup := run
	followup.Action = "followup"
	followup.Observation = "ineffective"
	followup.At = 6
	minutes := 4
	field := FieldObservation{ReleaseID: d.ReleaseID, EvidenceSHA256: strings.Repeat("4", 64), From: 3, Until: 5, Planned: 10, Completed: 7, Failed: 2, Unknown: 1, ExtraReviewMinutes: &minutes}
	followup.Field = &field
	for _, mutate := range []func(*FieldObservation){
		func(f *FieldObservation) { f.ReleaseID = uuid.NewString() },
		func(f *FieldObservation) { f.Unknown = 0 },
		func(f *FieldObservation) { f.From = 1 },
		func(f *FieldObservation) { f.Until = 7 },
		func(f *FieldObservation) { f.Completed, f.Failed, f.Unknown = 0, 0, 10 },
	} {
		bad, invalid := field, followup
		mutate(&bad)
		invalid.Field = &bad
		if _, err = r.Advance(t.Context(), b, invalid, key); !errors.Is(err, ErrRegressionState) {
			t.Fatal("invalid field report", err)
		}
	}
	advance(followup)
	if r.Status != "reviewed" || r.Verdict != "pass" {
		t.Fatal("live followup changed offline verdict")
	}
	if err = r.Verify(t.Context(), b, pub); err != nil {
		t.Fatal(err)
	}
	advance(run)
	if r.Status != "completed" || r.Runs != 3 {
		t.Fatal("rerun inherited approval")
	}
	r.Details[0].Branches[0].Correct++
	if r.CheckSignature(pub) == nil {
		t.Fatal("tampered result")
	}
	if err = r.seal(key); err != nil {
		t.Fatal(err)
	}
	if r.Verify(t.Context(), b, pub) == nil {
		t.Fatal("valid signature hid an incorrect result")
	}
}

func TestRegressionRetainsLegacyCatalog(t *testing.T) {
	pub, key := testKeys(t)
	b := signedFixture(t, pub, key, true)
	create := Decision{Actor: "operator:legacy", Role: operator.Analyst, Action: "create", At: 1}
	r, err := prepareRegression(b, "", "access-control", uuid.NewString(), create, defenselab.LegacyCatalogVersion)
	if err != nil || r.seal(key) != nil {
		t.Fatal(err)
	}
	for _, d := range []Decision{{Actor: "operator:approver", Role: operator.Approver, Action: "approve", At: 2}, {Actor: create.Actor, Role: create.Role, Action: "run", At: 3}} {
		r, err = r.Advance(t.Context(), b, d, key)
		if err != nil {
			t.Fatal(err)
		}
	}
	score := r.Details[0].Branches[1]
	if score.Normal != 3 || score.Permissions != 6 || score.Impact != nil || r.Verify(t.Context(), b, pub) != nil {
		t.Fatal("legacy replay changed", score)
	}
}

func TestRegressionInsufficientCoverageAndCounterexample(t *testing.T) {
	pub, key := testKeys(t)
	create := Decision{Actor: "operator:user", Role: operator.Analyst, Action: "create", At: 1}
	approve := Decision{Actor: "operator:reviewer", Role: operator.Approver, Action: "approve", At: 2}
	b := signedFixture(t, pub, key, false)
	r, err := NewRegression(b, "", "access-control", uuid.NewString(), create, key)
	if err != nil || r.Status != "unknown" || r.Verdict != "unknown" || len(r.Reasons) == 0 {
		t.Fatal("coverage gap", err, r.Status)
	}
	if _, err = r.Advance(t.Context(), b, approve, key); !errors.Is(err, ErrRegressionState) {
		t.Fatal("approved incomplete evidence", err)
	}
	b = signedFixture(t, pub, key, true)
	r, err = NewRegression(b, "", "terminal-isolation", uuid.NewString(), create, key)
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range []Decision{approve, {Actor: create.Actor, Role: create.Role, Action: "run", At: 3},
		{Actor: approve.Actor, Role: approve.Role, Action: "signoff", At: 4}} {
		r, err = r.Advance(t.Context(), b, d, key)
		if err != nil {
			t.Fatal(err)
		}
	}
	if r.Verdict != "fail" || len(r.Reasons) != 2 {
		t.Fatal("normal task loss was hidden", r.Reasons)
	}
	approve.Action = "release"
	approve.ReleaseID = uuid.NewString()
	if _, err = r.Advance(t.Context(), b, approve, key); !errors.Is(err, ErrRegressionState) {
		t.Fatal("released failing policy", err)
	}
	b.Snapshot.Case.Revision++
	if r.Verify(t.Context(), b, pub) == nil {
		t.Fatal("case substitution")
	}
}
