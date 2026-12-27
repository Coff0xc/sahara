package study

import (
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"strings"
	"testing"
)

func attrFixture(t *testing.T) (Plan, attributionFrame) {
	t.Helper()
	plan, err := NewPlan(strings.Repeat("f", 40), "synthetic", "isolated", 1)
	if err != nil {
		t.Fatal(err)
	}
	digest, err := plan.Digest()
	if err != nil {
		t.Fatal(err)
	}
	// This is invented input exercising the conditional interval path.
	frame := attributionFrame{Version: 1, PlanDigest: digest, Source: "consented_synthetic", Consent: true, Independent: true,
		Predictor: strings.Repeat("e", 64), Bindings: strings.Repeat("d", 64), Seed: strings.Repeat("c", 64)}
	for i, cell := range []int{11, 13, 13, 11, 13, 11, 13, 15, 15, 12, 14, 16, 11} {
		split := "test"
		if i < 2 {
			split = "train"
		} else if i == 2 {
			split = "validation"
		}
		row := attributionItem{Ref: fmt.Sprintf("%032x", i+1), Unit: fmt.Sprintf("%032x", i+101), Task: fmt.Sprintf("%032x", i+201), Split: split, Cell: fmt.Sprintf("cross-%d", cell)}
		if i == 12 {
			first := frame.Roster[3]
			row.Unit, row.Task, row.RepeatOf = first.Unit, first.Task, first.Ref
		}
		frame.Roster = append(frame.Roster, row)
	}
	return plan, frame
}

func attrJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func attrFreeze(t *testing.T, plan Plan, f attributionFrame) *FrozenAttribution {
	t.Helper()
	a, err := FreezeAttribution(plan, strings.NewReader(attrJSON(t, f)))
	if err != nil {
		t.Fatal(err)
	}
	return a
}

func attrLine(t *testing.T, a *FrozenAttribution, i int, family, framework string) string {
	t.Helper()
	p := attributionPrediction{Frame: a.digest, Predictor: a.frame.Predictor, Ref: fmt.Sprintf("%032x", i), Blind: true}
	if family != "" {
		p.Family = &family
	}
	if framework != "" {
		p.Framework = &framework
	}
	return attrJSON(t, p) + "\n"
}

func attrResults(t *testing.T, a *FrozenAttribution) string {
	return attrLine(t, a, 4, "a", "1") + attrLine(t, a, 5, "a", "1") + attrLine(t, a, 6, "abstain", "") +
		attrLine(t, a, 8, "unseen", "1") + attrLine(t, a, 9, "a", "1") + attrLine(t, a, 10, "a", "unseen") +
		attrLine(t, a, 11, "unseen", "1") + attrLine(t, a, 12, "abstain", "unseen")
}

func attrScore(t *testing.T, a *FrozenAttribution, rows string) AttributionReport {
	t.Helper()
	r, err := a.ScoreAttribution(a.digest, strings.NewReader(rows))
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestAttributionFrozenBlindPacket(t *testing.T) {
	plan, f := attrFixture(t)
	a := attrFreeze(t, plan, f)
	packet := a.Packet()
	if len(packet.Items) != 9 || !slices.Equal(packet.FamilyChoices, []string{"a", "b", "unseen", "abstain"}) ||
		!slices.Equal(packet.FrameworkChoices, []string{"1", "unseen", "abstain"}) {
		t.Fatal(packet)
	}
	for _, row := range f.Roster {
		if slices.Contains(packet.Items, row.Ref) != (row.Split == "test" && row.RepeatOf == "") {
			t.Fatal("private partition error")
		}
		for _, private := range []string{row.Unit, row.Task, row.Cell, row.Split, f.Seed, f.Bindings, "model-family", "consented_synthetic"} {
			if strings.Contains(attrJSON(t, packet), private) {
				t.Fatal("packet leaked structure")
			}
		}
	}
	slices.Reverse(f.Roster)
	other := attrFreeze(t, plan, f)
	if a.digest == other.digest || !slices.Equal(packet.Items, other.Packet().Items) {
		t.Fatal("order dependence")
	}
	packet.Items[0] = "modified"
	packet.FamilyChoices[0] = "changed"
	if a.Packet().Items[0] == "modified" || a.Packet().FamilyChoices[0] != "a" {
		t.Fatal("mutable packet")
	}
	if _, err := other.ScoreAttribution(a.digest, strings.NewReader("")); err == nil {
		t.Fatal("frame change accepted")
	}
}

func TestAttributionManualCountsAndIntervals(t *testing.T) {
	plan, f := attrFixture(t)
	a := attrFreeze(t, plan, f)
	r := attrScore(t, a, attrResults(t, a))
	if r.Enrollment != (AttributionEnrollment{Train: 2, Validation: 1, Test: 9, Repeats: 1}) ||
		r.ExternallyVerified || !r.IndependentDeclared || r.MissingRows != 1 || r.Submitted != 8 || len(r.IntervalsBlocked) != 0 {
		t.Fatal("enrollment")
	}
	for name, n := range map[string]int{"known_pair": 4, "unseen_pair": 0, "unseen_framework": 2, "unseen_family": 2, "unseen_both": 1} {
		g := r.Groups[name]
		if g == nil || g.Units != n || g.Family.Units != n || g.Framework.Units != n {
			t.Fatalf("wrong denominator %s", name)
		}
		for _, axis := range []AttributionAxis{g.Family, g.Framework} {
			sum := 0
			for _, cols := range axis.Confusion {
				for _, cell := range cols {
					sum += cell
				}
			}
			if sum != n || axis.Decisions.Numerator+axis.Abstain.Numerator+axis.Missing.Numerator != n {
				t.Fatal("matrix coverage")
			}
		}
	}
	known := r.Groups["known_pair"]
	k := known.Family
	if k.Confusion["a"]["a"] != 1 || k.Confusion["a"]["abstain"] != 1 || k.Confusion["b"]["a"] != 1 || k.Confusion["b"]["missing"] != 1 ||
		k.Decisions.Numerator != 2 || k.Decisions.Denominator != 4 || k.WrongName.Numerator != 1 || k.WrongName.Denominator != 2 || k.Abstain.Numerator != 1 || k.Missing.Numerator != 1 {
		t.Fatal("incorrect known confusion", k)
	}
	acc := k.KnownAccuracy
	if acc.Estimate == nil || *acc.Estimate != 0.5 || acc.Wilson95 == nil || math.Abs(acc.Wilson95.Lower-0.0945312) > 1e-6 || math.Abs(acc.Wilson95.Upper-0.9054688) > 1e-6 {
		t.Fatal("Wilson interval must use one of two decisions")
	}
	if known.Framework.Missing.Numerator != 2 || known.Framework.KnownAccuracyBlocked != "single_training_slot" || known.Framework.KnownAccuracy.Estimate != nil || known.Framework.KnownAccuracy.Wilson95 != nil {
		t.Fatal("single-slot classification")
	}
	unknown := r.Groups["unseen_family"].Family
	if unknown.UnseenTruth != 2 || unknown.UnseenAsKnown.Numerator != 1 || unknown.UnseenRecognized.Numerator != 1 || unknown.WrongName.Numerator != 1 || unknown.WrongName.Denominator != 1 {
		t.Fatal("unseen family denominator")
	}
	held := r.Groups["unseen_framework"]
	if held.Framework.UnseenAsKnown.Numerator != 1 || held.Family.KnownAsUnseen.Numerator != 1 || held.Framework.UnseenRecognized.Numerator != 1 ||
		held.Family.KnownAccuracy.Numerator != 1 || held.Family.KnownAccuracy.Denominator != 2 {
		t.Fatal("transfer denominator")
	}
	both := r.Groups["unseen_both"]
	if both.Family.UnseenAsKnown.Estimate != nil || both.Family.UnseenRecognized.Numerator != 0 || both.Family.UnseenRecognized.Denominator != 1 || both.Framework.UnseenRecognized.Numerator != 1 {
		t.Fatal("abstention counted as open-set success")
	}
	if !r.Frameworks[0].InTraining || r.Frameworks[1].InTraining || r.Frameworks[0].Family.Units != 4 || r.Frameworks[1].Family.Units != 2 || !slices.Equal(r.CommonFamilies, []string{"a", "b"}) {
		t.Fatal("distinct framework coverage")
	}
	raw := attrJSON(t, r)
	for _, row := range f.Roster {
		if strings.Contains(raw, row.Ref) || strings.Contains(raw, row.Unit) || strings.Contains(raw, row.Task) {
			t.Fatal("row identifier leak")
		}
	}
}

func TestAttributionUnknownCombinationAndNoDecision(t *testing.T) {
	plan, f := attrFixture(t)
	f.Roster[1].Cell = "cross-14"
	f.Roster[2].Cell = "cross-14"
	a := attrFreeze(t, plan, f)
	r := attrScore(t, a, attrLine(t, a, 4, "a", "1")+attrLine(t, a, 5, "b", "1")+attrLine(t, a, 11, "b", "2"))
	if r.Groups["known_pair"].Units != 3 || r.Groups["unseen_pair"].Units != 3 || r.Groups["unseen_framework"].Units != 0 || r.Groups["unseen_both"].Units != 0 {
		t.Fatal("unseen pair pooled")
	}
	if v := r.Groups["known_pair"].Framework.KnownAccuracy; v.Estimate == nil || *v.Estimate != 1 || v.Denominator != 2 {
		t.Fatal("both frameworks known")
	}
	if r.Groups["unseen_pair"].Family.KnownAccuracyBlocked != "insufficient_decided_classes" {
		t.Fatal("one decided class inflated")
	}
	r = attrScore(t, a, "")
	if r.MissingRows != 9 || r.Submitted != 0 || r.Groups["known_pair"].Family.Decisions.Numerator != 0 || r.Groups["known_pair"].Family.WrongName.Estimate != nil ||
		r.Groups["unseen_both"].Framework.Missing.Estimate != nil || !slices.Contains(r.IntervalsBlocked, "blinding_unconfirmed") {
		t.Fatal("empty prediction handling")
	}
}

func TestAttributionConditionalIntervalsWithheld(t *testing.T) {
	for _, reason := range []string{"fixture", "independence_not_declared", "shared_test_task_groups", "blinding_unconfirmed"} {
		t.Run(reason, func(t *testing.T) {
			plan, f := attrFixture(t)
			switch reason {
			case "fixture":
				f.Source = "fixture"
			case "independence_not_declared":
				f.Independent = false
			case "shared_test_task_groups":
				f.Roster[4].Task = f.Roster[3].Task
			}
			a := attrFreeze(t, plan, f)
			raw := attrResults(t, a)
			if reason == "blinding_unconfirmed" {
				raw = strings.Replace(raw, `"independent_blind":true`, `"independent_blind":false`, 1)
			}
			r := attrScore(t, a, raw)
			if !slices.Contains(r.IntervalsBlocked, reason) || strings.Contains(attrJSON(t, r), `"wilson_95":{`) || r.Groups["known_pair"].Family.KnownAccuracy.Estimate == nil || r.ExternallyVerified {
				t.Fatal("unsupported interval or fabricated verification")
			}
		})
	}
}

func TestAttributionRejectsSplitLeakageAndAliasing(t *testing.T) {
	for name, mutate := range map[string]func(*attributionFrame){
		"consent":            func(f *attributionFrame) { f.Consent = false },
		"source":             func(f *attributionFrame) { f.Source = "site" },
		"binding":            func(f *attributionFrame) { f.Bindings = "label" },
		"predictor":          func(f *attributionFrame) { f.Predictor = "model" },
		"digest":             func(f *attributionFrame) { f.PlanDigest = strings.Repeat("0", 64) },
		"duplicates":         func(f *attributionFrame) { f.Roster[4].Ref = f.Roster[0].Ref },
		"private ref":        func(f *attributionFrame) { f.Roster[4].Ref = f.Roster[0].Unit },
		"unit overlap":       func(f *attributionFrame) { f.Roster[4].Unit = f.Roster[1].Unit },
		"task leakage":       func(f *attributionFrame) { f.Roster[4].Task = f.Roster[1].Task },
		"validation leakage": func(f *attributionFrame) { f.Roster[4].Task = f.Roster[2].Task },
		"unseen validation":  func(f *attributionFrame) { f.Roster[2].Cell = "cross-16" },
		"non model":          func(f *attributionFrame) { f.Roster[4].Cell = "cross-01" },
		"cross arm":          func(f *attributionFrame) { f.Roster[4].Cell = "static-11" },
		"unknown role":       func(f *attributionFrame) { f.Roster[4].Split = "external" },
		"repeat crossing":    func(f *attributionFrame) { f.Roster[12].Split = "train" },
		"repeat new cell":    func(f *attributionFrame) { f.Roster[12].Cell = "cross-12" },
		"self repeat":        func(f *attributionFrame) { f.Roster[12].RepeatOf = f.Roster[12].Ref },
		"no test":            func(f *attributionFrame) { f.Roster = f.Roster[:3] },
	} {
		t.Run(name, func(t *testing.T) {
			plan, f := attrFixture(t)
			mutate(&f)
			if _, err := FreezeAttribution(plan, strings.NewReader(attrJSON(t, f))); err == nil {
				t.Fatal("invalid enrollment")
			}
		})
	}
	plan, f := attrFixture(t)
	raw := attrJSON(t, f)
	for _, bad := range []string{
		strings.Replace(raw, `"ref"`, `"REF"`, 1),
		strings.Replace(raw, `"consent_recorded":true`, `"consent_recorded":null`, 1),
		strings.Replace(raw, `"cell"`, `"raw":"private","cell"`, 1),
		strings.Replace(raw, `"version":1`, `"version":1,"version":1`, 1),
	} {
		if _, err := FreezeAttribution(plan, strings.NewReader(bad)); err != errAttributionFrame {
			t.Fatal(err)
		}
	}
	planRaw := strings.Replace(attrJSON(t, plan), `"cohort"`, `"COHORT"`, 1)
	if _, err := ReadAttributionPlan(strings.NewReader(planRaw)); err == nil {
		t.Fatal("aliased cell data")
	}
}

func TestAttributionRejectsUnregisteredLabels(t *testing.T) {
	plan, f := attrFixture(t)
	a := attrFreeze(t, plan, f)
	row := attrLine(t, a, 4, "a", "1")
	for _, bad := range []string{
		attrLine(t, a, 1, "a", "1"), attrLine(t, a, 3, "a", "1"), attrLine(t, a, 13, "a", "1"),
		attrLine(t, a, 4, "c", "1"), attrLine(t, a, 4, "a", "2"), attrLine(t, a, 4, "missing", "1"),
		row + row, strings.Replace(row, a.digest, f.Seed, 1), strings.Replace(row, f.Predictor, f.Bindings, 1),
		strings.Replace(row, `"family"`, `"FAMILY"`, 1),
		strings.Replace(row, `"family":"a",`, "", 1),
		strings.Replace(row, `"family":"a"`, `"family":"a","family":"b"`, 1),
		strings.Replace(row, `"independent_blind":true`, `"independent_blind":null`, 1),
		strings.Replace(row, `"ref"`, `"trace":"private","ref"`, 1),
		strings.Repeat(" ", 2050) + row, "\n",
	} {
		if _, err := a.ScoreAttribution(a.digest, strings.NewReader(bad)); err != errAttributionDecisions {
			t.Fatal("bad prediction accepted", err)
		}
	}
}
