package study

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
)

// All data are in-memory fixtures exercising the organizer and scorer only.
// No human response or field report is produced by these tests.
func syntheticEnterpriseStudy(t *testing.T) (Plan, CutoverPolicy, CutoverInputs, EnterpriseStudyBudget, []Walkthrough) {
	t.Helper()
	p, c, r, _ := cutoverFixture(t)
	c.NormalRisk.Cells = []string{"cross-01", "cross-02", "cross-07"}
	c.AnalystPairs = 30
	r.recomputed = true
	r.normalUnits = map[string][]string{}
	b := EnterpriseStudyBudget{Version: 1, Plan: c.StudyPlanDigest, MaxDaily: new(int64(30)), Cells: map[string]NormalExposure{}}
	for i, cell := range r.Cells {
		id := cell.Cell.ID
		if !slices.Contains(c.NormalRisk.Cells, id) {
			continue
		}
		r.Cells[i] = normalRiskCell(cell.Cell, 0, 400)
		for j := 0; j < 400; j++ {
			r.normalUnits[id] = append(r.normalUnits[id], fmt.Sprintf("%032x", i*400+j+1))
		}
		b.Cells[id] = NormalExposure{normalCommitment(r.normalUnits[id]), 1000}
	}
	in := CutoverInputs{Report: &r}
	var walks []Walkthrough
	var a, consent strings.Builder
	fmt.Fprintln(&a, allocationHeader)
	fmt.Fprintln(&consent, consentHeader)
	for n, lang := range []string{"en", "zh-CN"} {
		for slot := 1; slot <= 32; slot++ {
			who := fmt.Sprintf("%032x", n*32+slot)
			fmt.Fprintf(&a, "%s,%s,%d,%s,%s/%02d-1.html,%s/%02d-2.html\n", p.Build, lang, slot, who, lang, slot, lang, slot)
			fmt.Fprintf(&consent, "%s,%s,%d,%s,true,true\n", p.Build, lang, slot, who)
			if slot > 30 {
				continue
			}
			for order := 1; order <= 2; order++ {
				packet, err := AllocateAnalyst(who, lang, slot, order)
				if err != nil {
					t.Fatal(err)
				}
				choice := casePool[int(packet.CaseID[len(packet.CaseID)-1]-'1')].answer
				duration := 1000
				if packet.Mode == "timeline" {
					duration = 750 + n*100
				}
				in.Analysts = append(in.Analysts, AnalystResult{Participant: who, Slot: slot, Locale: lang, Order: order, Mode: packet.Mode, CaseID: packet.CaseID, Source: "human", Consent: true, Choice: choice, ElapsedMS: duration, Checks: 2})
				walks = append(walks, Walkthrough{who, order, new(1), new(true), fmt.Sprintf("%064x", len(walks)+1)})
			}
		}
	}
	var err error
	in.Register, err = ReadAnalystRegister(p.Build, strings.NewReader(a.String()), strings.NewReader(consent.String()))
	if err != nil {
		t.Fatal(err)
	}
	c.AllocationSHA256 = in.Register.AllocationSHA256()
	b.Allocation = c.AllocationSHA256
	return p, c, in, b, walks
}

func TestEnterpriseStudyRostersAndLoad(t *testing.T) {
	p, c, in, b, w := syntheticEnterpriseStudy(t)
	start := time.Now()
	r, err := AssessEnterpriseStudy(p, c, in, b, w)
	if err != nil || r.Status != "pilot" || r.FieldStatus != "missing_evidence" || r.LoadStatus != "within_budget" || r.DailyUpper == nil || *r.DailyUpper != 30 {
		t.Fatal(err, r.LoadStatus, r.Status)
	}
	t.Logf("synthetic unit fixture, 3 x 400 registered counts, 2 x 30 pairs, load upper=%d time=%s", *r.DailyUpper, time.Since(start))
	for _, g := range r.NormalRisk {
		if g.Status != "passed" || !r.Exposure[g.Cell].RosterMatched {
			t.Fatal(g)
		}
	}
	*b.MaxDaily = 29
	r, err = AssessEnterpriseStudy(p, c, in, b, w)
	if err != nil || r.LoadStatus != "over_budget" {
		t.Fatal(err, r.LoadStatus)
	}
	*b.MaxDaily = 30
	for i, cell := range in.Report.Cells {
		if cell.Cell.ID == "cross-02" {
			in.Report.Cells[i] = normalRiskCell(cell.Cell, 1, 400)
		}
	}
	r, err = AssessEnterpriseStudy(p, c, in, b, w)
	if err != nil || r.NormalRisk[1].Status != "over_budget" || *r.DailyUpper != 35 {
		t.Fatal(err, r.NormalRisk)
	}
	in.Report.normalUnits["cross-01"][0] = strings.Repeat("a", 32)
	r, err = AssessEnterpriseStudy(p, c, in, b, w)
	if err != nil || r.LoadStatus != "incomplete" || r.DailyUpper != nil || r.Exposure["cross-01"].RosterMatched {
		t.Fatal(err, r.LoadStatus)
	}
	data, _ := json.Marshal(in.Report)
	var aggregate Report
	if err := json.Unmarshal(data, &aggregate); err != nil {
		t.Fatal(err)
	}
	in.Report = &aggregate
	if _, err = AssessEnterpriseStudy(p, c, in, b, w); err == nil {
		t.Fatal("aggregate report accepted")
	}
}

func TestEnterpriseStudyTimeAndAccuracy(t *testing.T) {
	p, c, in, b, w := syntheticEnterpriseStudy(t)
	r, err := AssessEnterpriseStudy(p, c, in, b, w)
	if err != nil {
		t.Fatal(err)
	}
	en, zh := r.Locales["en"], r.Locales["zh-CN"]
	if !en.ClaimThreshold || zh.ClaimThreshold || en.Status != "passed" || zh.Status != "passed" || en.Raw.Requests != 30 || zh.Timeline.Checks != 60 || r.Enrollment.ByLocale["en"].NoResponse != 2 {
		t.Fatal(en, zh)
	}
	for _, gate := range r.Analysts {
		if gate.Status != "passed" || gate.Balance == nil || !gate.Balance.Balanced ||
			gate.Balance.RawFirst != 15 || gate.Balance.TimelineFirst != 15 {
			t.Fatalf("balanced gate: %+v", gate)
		}
	}
	// Same 30 people per locale, but in English a withdrawal and
	// replacement leave an unbalanced order. No savings claim is permitted.
	altered := in
	altered.Analysts = slices.Clone(in.Analysts)
	walks := slices.Clone(w)
	for i := 2; i < 4; i++ {
		who := fmt.Sprintf("%032x", 31)
		a := &altered.Analysts[i]
		packet, _ := AllocateAnalyst(who, a.Locale, 31, a.Order)
		a.Participant, a.Slot, a.Mode, a.CaseID = who, 31, packet.Mode, packet.CaseID
		a.Choice = casePool[int(packet.CaseID[len(packet.CaseID)-1]-'1')].answer
		walks[i].Participant = who
	}
	unbalanced, err := AssessEnterpriseStudy(p, c, altered, b, walks)
	if err != nil || unbalanced.Locales["en"].ClaimThreshold || unbalanced.Locales["en"].Balanced ||
		unbalanced.Locales["en"].RawFirst != 16 || unbalanced.Locales["en"].Status != "unbalanced_pairs" ||
		unbalanced.Analysts[0].Status != "unbalanced_pairs" {
		t.Fatalf("unbalanced registered pairs reached coverage gate: locale=%s gate=%s raw-first=%d (%v)",
			unbalanced.Locales["en"].Status, unbalanced.Analysts[0].Status, unbalanced.Locales["en"].RawFirst, err)
	}
	// Replace the same enrolled slot with another of the same order but
	// different case assignment. Order totals alone cannot pass this batch.
	for i := 2; i < 4; i++ {
		who := fmt.Sprintf("%032x", 32)
		a := &altered.Analysts[i]
		packet, _ := AllocateAnalyst(who, a.Locale, 32, a.Order)
		a.Participant, a.Slot, a.Mode, a.CaseID = who, 32, packet.Mode, packet.CaseID
		a.Choice = casePool[int(packet.CaseID[len(packet.CaseID)-1]-'1')].answer
		walks[i].Participant = who
	}
	differentCases, err := AssessEnterpriseStudy(p, c, altered, b, walks)
	if err != nil || differentCases.Analysts[0].Status != "unbalanced_pairs" ||
		differentCases.Analysts[0].Balance.Balanced || differentCases.Analysts[0].Balance.RawFirst != 15 ||
		differentCases.Analysts[0].Balance.TimelineFirst != 15 || differentCases.Locales["en"].ClaimThreshold {
		t.Fatalf("case-mode imbalance passed: %+v %v", differentCases.Analysts, err)
	}
	for i, a := range in.Analysts {
		if a.Locale == "en" && a.Mode == "timeline" && a.Slot <= 16 {
			in.Analysts[i].Choice.Origin = "unknown"
			in.Analysts[i].ElapsedMS = 1100
		}
	}
	r, err = AssessEnterpriseStudy(p, c, in, b, w)
	if err != nil {
		t.Fatal(err)
	}
	en = r.Locales["en"]
	if en.Status != "accuracy_drop" || en.ClaimThreshold || en.Timeline.Unknown != 23 || en.Timeline.Misjudgments.Numerator != 12 || en.Pairs != 30 || *en.Timeline.MedianMS != 1100 || r.Locales["zh-CN"].Status != "passed" {
		t.Fatal(en)
	}
	r, err = AssessEnterpriseStudy(p, c, in, b, w[:len(w)-1])
	if err != nil || r.Locales["zh-CN"].Status != "missing_walkthrough" {
		t.Fatal(err)
	}
	w[0].Receipt = w[1].Receipt
	if _, err := AssessEnterpriseStudy(p, c, in, b, w); err == nil {
		t.Fatal("duplicate receipt accepted")
	}
	in.Analysts[0].Source = "synthetic"
	if _, err := AssessEnterpriseStudy(p, c, in, b, nil); err == nil {
		t.Fatal("synthetic submitted under enrolled ID")
	}
}

func TestEnterpriseStudyInvalidInputs(t *testing.T) {
	p, c, in, b, w := syntheticEnterpriseStudy(t)
	for _, raw := range []string{`{"cells":{"cross-01":{"Daily_Normal_tasks":100}}}`, `{"Cells":{}}`, `{"cells":{},"cells":{}}`} {
		if _, err := ReadJSON[EnterpriseStudyBudget](strings.NewReader(raw), 1024); err == nil {
			t.Fatalf("accepted %s", raw)
		}
	}
	for _, edit := range []func(*EnterpriseStudyBudget){
		func(b *EnterpriseStudyBudget) { b.Allocation = strings.Repeat("e", 64) },
		func(b *EnterpriseStudyBudget) { b.Version = 2 },
		func(b *EnterpriseStudyBudget) { b.MaxDaily = nil },
		func(b *EnterpriseStudyBudget) { b.Plan = "other" },
	} {
		invalid := b
		edit(&invalid)
		if _, err := AssessEnterpriseStudy(p, c, in, invalid, w); err == nil {
			t.Fatal("invalid registration")
		}
	}
	for _, edit := range []func(*Walkthrough){
		func(w *Walkthrough) { w.Completed = nil }, func(w *Walkthrough) { w.Help = nil },
		func(w *Walkthrough) { w.Order = 0 }, func(w *Walkthrough) { w.Participant = strings.Repeat("e", 32) },
	} {
		x := slices.Clone(w)
		edit(&x[0])
		if _, err := AssessEnterpriseStudy(p, c, in, b, x); err == nil {
			t.Fatal("invalid workbench result")
		}
	}
}
