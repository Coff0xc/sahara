package study

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"slices"
	"strings"
	"testing"
)

func agreementFixture(sizes, draw [6]int) agreementFrame {
	f := agreementFrame{Version: 1, Source: "fixture", Unit: "event", Predictor: "model", Design: "stratified_random",
		Seed: strings.Repeat("1", 64), PredictorSHA256: strings.Repeat("2", 64), RubricSHA256: strings.Repeat("3", 64),
		Reviewers: []string{strings.Repeat("a", 32), strings.Repeat("b", 32), strings.Repeat("c", 32)}}
	for h, n := range sizes {
		f.Strata = append(f.Strata, agreementStratum{Band: agreementBands[h], Population: &n, Draw: draw[h]})
		for range n {
			f.Roster = append(f.Roster, agreementMember{Unit: f.Unit, Ref: fmt.Sprintf("%032x", len(f.Roster)+1), Prediction: agreementBands[h]})
		}
	}
	return f
}

func agreementJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func agreementSetup(t *testing.T, f agreementFrame) *FrozenAgreement {
	t.Helper()
	p, err := FreezeAgreement(strings.NewReader(agreementJSON(t, f)))
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func agreementLines(t *testing.T, p *FrozenAgreement, fn func(h, index int) [3]string, unblind int) [3]string {
	t.Helper()
	var lines [3]string
	var seen [6]int
	for _, ref := range p.drawn {
		h := p.selected[ref]
		labels := fn(h, seen[h])
		seen[h]++
		for slot, level := range labels {
			if level == "" {
				continue
			}
			vote := agreementReview{Frame: p.digest, Unit: p.frame.Unit, Reviewer: p.frame.Reviewers[slot], Ref: ref, Severity: level, IndependentBlind: slot != unblind}
			lines[slot] += agreementJSON(t, vote) + "\n"
		}
	}
	return lines
}

func agreementReaders(lines [3]string) [3]io.Reader {
	return [3]io.Reader{strings.NewReader(lines[0]), strings.NewReader(lines[1]), strings.NewReader(lines[2])}
}

func agreementScore(t *testing.T, p *FrozenAgreement, lines [3]string) AgreementReport {
	t.Helper()
	r, err := p.ScoreAgreement(p.digest, agreementReaders(lines))
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func agreementEqual(t *testing.T, v *float64, want float64) {
	t.Helper()
	if v == nil {
		t.Fatalf("expected %g, got null", want)
	}
	if math.IsNaN(*v) || math.Abs(*v-want) > 1e-12 {
		t.Fatalf("expected %g, got %g", want, *v)
	}
}

func sameVotes(h, _ int) [3]string {
	label := agreementBands[h%4]
	return [3]string{label, label, label}
}

func TestAgreementStratifiedManualTotals(t *testing.T) {
	f := agreementFixture([6]int{8, 2}, [6]int{2, 2})
	p := agreementSetup(t, f)
	packet := p.Packet()
	if len(packet.Items) != 4 || packet.Unit != "event" || packet.FrameSHA256 == "" {
		t.Fatal(packet)
	}
	var public map[string]json.RawMessage
	if json.Unmarshal([]byte(agreementJSON(t, packet)), &public) != nil || len(public) != 4 {
		t.Fatal("extra packet keys")
	}
	for _, k := range []string{"version", "unit", "frame_sha256", "items"} {
		if _, ok := public[k]; !ok {
			t.Fatalf("missing %s", k)
		}
	}
	for _, secret := range []string{"low", "medium", "reviewer", "predictor", "model", f.Seed, f.Reviewers[0], f.Reviewers[1], f.Reviewers[2]} {
		if strings.Contains(agreementJSON(t, packet), secret) {
			t.Fatalf("packet disclosed %s", secret)
		}
	}
	again := agreementSetup(t, f).Packet()
	if !slices.Equal(packet.Items, again.Items) || packet.FrameSHA256 != again.FrameSHA256 {
		t.Fatal("unstable sample")
	}
	slices.Reverse(f.Roster)
	reordered := agreementSetup(t, f).Packet()
	if !slices.Equal(packet.Items, reordered.Items) || packet.FrameSHA256 == reordered.FrameSHA256 {
		t.Fatal("draw must ignore input order, registration must not")
	}
	packet.Items[0] = "edited"
	if p.Packet().Items[0] == "edited" {
		t.Fatal("participant can change frame")
	}
	lines := agreementLines(t, p, func(h, index int) [3]string {
		if h == 0 && index == 0 {
			return sameVotes(0, 0)
		}
		return sameVotes(1, 0)
	}, -1)
	r := agreementScore(t, p, lines)
	if r.Counts.Drawn != 4 || r.Counts.Majority != 4 || r.Counts.Unanimous != 4 || *r.Strata[0].Population != 8 || r.Strata[0].Counts.Drawn != 2 || r.Strata[0].PredictionCells != (AgreementMatrix{{1}, {1}}) || r.Strata[1].ReviewerCells[0] != (AgreementMatrix{{}, {0, 2}}) {
		t.Fatal("stratum denominators or cells")
	}
	agreementEqual(t, r.Strata[0].Weight, 4)
	agreementEqual(t, r.Strata[1].Weight, 1)
	m := r.Prediction.Sample
	if m.Matrix != (AgreementMatrix{{1}, {1, 2}}) || m.Pairs != 4 || m.Mass != 4 || m.MacroF1 != nil || m.Classes[3].F1 != nil {
		t.Fatal(m)
	}
	agreementEqual(t, m.Agreement, 0.75)
	agreementEqual(t, m.Chance, 0.5)
	agreementEqual(t, m.Kappa, 0.5)
	agreementEqual(t, m.Classes[0].Precision, 0.5)
	agreementEqual(t, m.Classes[0].Recall, 1)
	agreementEqual(t, m.Classes[0].F1, 2.0/3)
	agreementEqual(t, m.Classes[1].F1, 0.8)
	for _, projection := range []AgreementProjection{r.Prediction.Whole, *r.Prediction.Classified} {
		w := projection.Estimates
		if w == nil || len(projection.Blocked) > 0 || *projection.Population != 10 || projection.Drawn != 4 || w.Matrix != (AgreementMatrix{{4}, {4, 2}}) || w.Pairs != 4 || w.Mass != 10 {
			t.Fatal(projection)
		}
		agreementEqual(t, w.Agreement, 0.6)
		agreementEqual(t, w.Chance, 0.44)
		agreementEqual(t, w.Kappa, 2.0/7)
		agreementEqual(t, w.Classes[1].Recall, 1.0/3)
		agreementEqual(t, w.Classes[1].F1, 0.5)
	}
	for _, pair := range r.Humans {
		agreementEqual(t, pair.Sample.Kappa, 1)
		agreementEqual(t, pair.Whole.Estimates.Kappa, 1)
	}
	output := agreementJSON(t, r)
	for _, id := range append(f.Reviewers, p.drawn...) {
		if strings.Contains(output, id) {
			t.Fatal("identifier in report")
		}
	}
}

func TestAgreementFractionalWeightsAndNegativeKappa(t *testing.T) {
	p := agreementSetup(t, agreementFixture([6]int{3, 2}, [6]int{2, 2}))
	r := agreementScore(t, p, agreementLines(t, p, func(h, _ int) [3]string {
		return [3]string{agreementBands[1-h], agreementBands[1-h], agreementBands[h]}
	}, -1))
	agreementEqual(t, r.Strata[0].Weight, 1.5)
	agreementEqual(t, r.Humans[0].Whole.Estimates.Kappa, 1)
	for _, comparison := range []AgreementComparison{r.Humans[1], r.Humans[2], r.Prediction} {
		agreementEqual(t, comparison.Sample.Kappa, -1)
		w := comparison.Whole.Estimates
		if w == nil || w.Matrix != (AgreementMatrix{{0, 2}, {3, 0}}) {
			t.Fatal("fractional expansion rounded before aggregation")
		}
		agreementEqual(t, w.Chance, 12.0/25)
		agreementEqual(t, w.Kappa, -12.0/13)
	}
}

func TestAgreementNoClassifiedItems(t *testing.T) {
	sizes := [6]int{0, 0, 0, 0, 1, 1}
	p := agreementSetup(t, agreementFixture(sizes, sizes))
	r := agreementScore(t, p, agreementLines(t, p, sameVotes, -1))
	if r.Counts.Majority != 2 || r.Prediction.Sample.Pairs != 0 || r.Prediction.Sample.Agreement != nil ||
		r.Prediction.Classified.Estimates != nil || !slices.Contains(r.Prediction.Classified.Blocked, "empty_population") ||
		r.Prediction.Whole.Estimates != nil || !slices.Contains(r.Prediction.Whole.Blocked, "no_four_class_prediction") {
		t.Fatal("no classified items should yield no predictor scores")
	}
	agreementEqual(t, r.Humans[0].Whole.Estimates.Kappa, 1)
}

func TestAgreementMissingVotesAndUnknownOutputs(t *testing.T) {
	sizes := [6]int{1, 1, 1, 1, 1, 1}
	p := agreementSetup(t, agreementFixture(sizes, sizes))
	votes := [6][3]string{{"low", "low", "low"}, {"high", "high", "medium"}, {"low", "medium", "high"}, {"critical", "critical", "unknown"}, {"critical", "medium", ""}, {}}
	r := agreementScore(t, p, agreementLines(t, p, func(h, _ int) [3]string { return votes[h] }, -1))
	want := AgreementCoverage{Drawn: 6, Known: [3]int{5, 5, 3}, Unknown: [3]int{0, 0, 1}, Missing: [3]int{1, 1, 2}, Paired: [3]int{5, 3, 3},
		Complete: 3, Unanimous: 1, Split: 1, IncompleteMajority: 1, Majority: 3, Divided: 1, Unresolved: 2, NoMajority: 3, Disagreement: 3, Predicted: 4, Scored: 3}
	if r.Counts != want {
		t.Fatalf("%+v", r.Counts)
	}
	if r.Prediction.Sample.Matrix != (AgreementMatrix{{1}, {}, {0, 1}, {0, 0, 0, 1}}) {
		t.Fatal(r.Prediction.Sample)
	}
	if r.Humans[0].Sample.Matrix != (AgreementMatrix{{1, 1}, {}, {0, 0, 1}, {0, 1, 0, 1}}) {
		t.Fatal(r.Humans[0].Sample)
	}
	// Pair 1/2 agrees on 3 of 5. Row totals 2,0,1,2 by column totals
	// 1,2,1,1 give chance agreement of 5/25.
	agreementEqual(t, r.Humans[0].Sample.Kappa, 0.5)
	if r.Prediction.Sample.Classes[2].Precision != nil || r.Prediction.Sample.Classes[1].Recall != nil {
		t.Fatal("empty marginal")
	}
	agreementEqual(t, r.Prediction.Sample.Classes[2].F1, 0)
	agreementEqual(t, r.Prediction.Sample.MacroF1, 0.5)
	if r.Prediction.Whole.Estimates != nil || r.Prediction.Classified.Estimates != nil || !slices.Contains(r.Prediction.Classified.Blocked, "no_majority") || !slices.Contains(r.Prediction.Classified.Blocked, "incomplete_review") {
		t.Fatal("partial ratings gave population scores")
	}
	for i, c := range r.Humans {
		if c.Whole.Estimates != nil || !slices.Contains(c.Whole.Blocked, "incomplete_pair") || c.Sample.Pairs != want.Paired[i] {
			t.Fatal(c)
		}
	}
	complete := agreementScore(t, p, agreementLines(t, p, sameVotes, -1))
	if complete.Humans[0].Whole.Estimates.Mass != 6 || complete.Prediction.Whole.Estimates != nil || !slices.Contains(complete.Prediction.Whole.Blocked, "no_four_class_prediction") || complete.Prediction.Classified.Estimates.Mass != 4 || *complete.Prediction.Classified.Population != 4 {
		t.Fatal("skipped predictions entered classified target")
	}
	agreementEqual(t, complete.Prediction.Classified.Estimates.MacroF1, 1)
}

func TestAgreementPopulationBoundaries(t *testing.T) {
	f := agreementFixture([6]int{5, 2}, [6]int{0, 2})
	p := agreementSetup(t, f)
	r := agreementScore(t, p, agreementLines(t, p, sameVotes, -1))
	if r.Strata[0].Counts.Drawn != 0 || *r.Strata[0].Population != 5 || r.Strata[0].Weight != nil || r.Prediction.Sample.Kappa != nil {
		t.Fatal("constant or unsampled")
	}
	for _, target := range []AgreementProjection{r.Prediction.Whole, *r.Prediction.Classified, r.Humans[0].Whole} {
		if target.Estimates != nil || !slices.Contains(target.Blocked, "unsampled_stratum") {
			t.Fatal(target)
		}
	}
	f.Design = "observed_only"
	f.Roster = f.Roster[5:]
	f.Unit = "session"
	f.Predictor = "rule"
	for i := range f.Roster {
		f.Roster[i].Unit = "session"
	}
	for _, unknown := range []bool{false, true} {
		if unknown {
			f.Strata[0].Population = nil
		}
		p = agreementSetup(t, f)
		r = agreementScore(t, p, agreementLines(t, p, sameVotes, -1))
		if r.Unit != "session" || r.Prediction.Columns != "rule" || r.Prediction.Sample.Pairs != 2 || r.Strata[1].Weight != nil {
			t.Fatal("observed data lost")
		}
		for _, target := range []AgreementProjection{r.Prediction.Whole, *r.Prediction.Classified, r.Humans[1].Whole} {
			if target.Estimates != nil || !slices.Contains(target.Blocked, "no_probability_design") || unknown != (target.Population == nil) || unknown != slices.Contains(target.Blocked, "unknown_population") {
				t.Fatal(target)
			}
		}
	}
}

func TestAgreementIndependenceAndCoveragePerPair(t *testing.T) {
	f := agreementFixture([6]int{1, 1}, [6]int{1, 1})
	p := agreementSetup(t, f)
	lines := agreementLines(t, p, sameVotes, 2)
	r := agreementScore(t, p, lines)
	if r.Counts.NotBlind != [3]int{0, 0, 2} || r.Humans[0].Whole.Estimates == nil {
		t.Fatal(r.Counts)
	}
	for _, target := range []AgreementProjection{r.Prediction.Whole, *r.Prediction.Classified, r.Humans[1].Whole, r.Humans[2].Whole} {
		if target.Estimates != nil || !slices.Contains(target.Blocked, "blindness_unconfirmed") {
			t.Fatal(target)
		}
	}
	lines[2] = ""
	r = agreementScore(t, p, lines)
	if r.Humans[0].Whole.Estimates == nil || r.Humans[1].Whole.Estimates != nil || r.Counts.IncompleteMajority != 2 || r.Prediction.Whole.Estimates != nil || r.Prediction.Sample.Pairs != 2 {
		t.Fatal("partial third reviewer")
	}
	r = agreementScore(t, p, [3]string{})
	if r.Counts.NoMajority != 2 || r.Prediction.Sample.Mass != 0 || r.Prediction.Sample.Agreement != nil || r.Prediction.Sample.Kappa != nil || r.Prediction.Sample.Chance != nil {
		t.Fatal("empty ballots")
	}
}

func TestAgreementInvalidFrames(t *testing.T) {
	for name, mutate := range map[string]func(f *agreementFrame){
		"unit":               func(f *agreementFrame) { f.Roster[0].Unit = "session" },
		"band":               func(f *agreementFrame) { f.Roster[0].Prediction = "other" },
		"strata order":       func(f *agreementFrame) { f.Strata[0].Band = "medium" },
		"missing skipped":    func(f *agreementFrame) { f.Strata = f.Strata[:5] },
		"population":         func(f *agreementFrame) { *f.Strata[0].Population++ },
		"unknown population": func(f *agreementFrame) { f.Strata[0].Population = nil },
		"excess draw":        func(f *agreementFrame) { f.Strata[0].Draw = 4 },
		"empty draw":         func(f *agreementFrame) { f.Strata[0].Draw = 0 },
		"observed omitted":   func(f *agreementFrame) { f.Design = "observed_only" },
		"member repeated":    func(f *agreementFrame) { f.Roster[0].Ref = f.Roster[1].Ref },
		"reviewer repeated":  func(f *agreementFrame) { f.Reviewers[0] = f.Reviewers[1] },
		"collision":          func(f *agreementFrame) { f.Roster[0].Ref = f.Reviewers[2] },
		"seed":               func(f *agreementFrame) { f.Seed = "invalid" },
		"label":              func(f *agreementFrame) { f.Roster[0].Ref = "private data" },
	} {
		t.Run(name, func(t *testing.T) {
			f := agreementFixture([6]int{3}, [6]int{1})
			mutate(&f)
			if _, err := FreezeAgreement(strings.NewReader(agreementJSON(t, f))); err != errAgreementFrame {
				t.Fatal(err)
			}
		})
	}
	raw := agreementJSON(t, agreementFixture([6]int{2}, [6]int{1}))
	for _, bad := range []string{
		strings.Replace(raw, `"draw":1`, `"draw":null`, 1),
		strings.Replace(raw, `"draw":1`, `"draw":1,"draw":1`, 1),
		strings.Replace(raw, `"draw":1`, `"Draw":1`, 1),
		strings.Replace(raw, `"prediction":`, `"note":"private","prediction":`, 1),
		raw + raw,
	} {
		if _, err := FreezeAgreement(strings.NewReader(bad)); err != errAgreementFrame {
			t.Fatal(err)
		}
	}
}

func TestAgreementReviewRegistration(t *testing.T) {
	f := agreementFixture([6]int{3}, [6]int{1})
	p := agreementSetup(t, f)
	lines := agreementLines(t, p, sameVotes, -1)
	other, err := FreezeAgreement(bytes.NewBufferString(agreementJSON(t, f) + "\n"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := other.ScoreAgreement(p.digest, agreementReaders(lines)); err == nil {
		t.Fatal("registration changed")
	}
	var outside string
	for _, m := range f.Roster {
		if _, ok := p.selected[m.Ref]; !ok {
			outside = m.Ref
		}
	}
	for _, bad := range []string{
		lines[0] + lines[0], lines[1],
		strings.Replace(lines[0], p.digest, strings.Repeat("e", 64), 1),
		strings.Replace(lines[0], p.drawn[0], outside, 1),
		strings.Replace(lines[0], "event", "session", 1),
		strings.Replace(lines[0], "low", "not_analyzed", 1),
		strings.Replace(lines[0], "true", "null", 1),
		strings.Replace(lines[0], `"severity"`, `"Severity"`, 1),
		strings.Replace(lines[0], `"severity"`, `"severity":"low","severity"`, 1),
		strings.Replace(lines[0], `"severity"`, `"note":"private","severity"`, 1),
		"\n", strings.Repeat(" ", 2050) + lines[0],
	} {
		changed := lines
		changed[0] = bad
		if _, err := p.ScoreAgreement(p.digest, agreementReaders(changed)); err != errAgreementReviews {
			t.Fatal(err)
		}
	}
}
