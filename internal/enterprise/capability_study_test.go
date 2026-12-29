package enterprise

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

func studyFixture(t testing.TB) (CapabilityStudyRegistration, CapabilityStudy, string, []CapabilityStudyVote) {
	t.Helper()
	r, err := RegisterCapabilityStudy(strings.Repeat("c", 64))
	if err != nil || len(r.Tasks) != 60 {
		t.Fatal(err, len(r.Tasks))
	}
	checks := make([]CapabilityStudyCheck, 0, len(r.Tasks))
	for i, v := range r.Tasks {
		if !v.Matched || v.Calendar != v.Chain || !v.Chain.Ready {
			t.Fatal("sample", i, v)
		}
		checks = append(checks, CapabilityStudyCheck{Revision: v.Revision, Unit: 60 - i, Decision: "reviewed_synthetic", Evidence: digest([]string{"test-only", v.Revision})})
	}
	s, pin, err := r.Prepare(r.SHA256(), checks)
	if err != nil {
		t.Fatal(err, r.Eligible)
	}
	var votes []CapabilityStudyVote
	for i, p := range s.Frame.Pairs {
		votes = append(votes, CapabilityStudyVote{CapabilityVote: CapabilityVote{p.Ticket, p.Slot, "first", "both"}, Unit: s.Checks[s.Assignment[i]-1].Unit, Blind: true})
	}
	return r, s, pin, votes
}

func TestCapabilityStudyRegistrationAndSheets(t *testing.T) {
	r, s, pin, _ := studyFixture(t)
	again, err := RegisterCapabilityStudy(r.Catalog)
	if err != nil || r.SHA256() != again.SHA256() || !r.validStudy(s, pin) {
		t.Fatal("replay failed", err)
	}
	seen := map[[2]string]bool{}
	for i, p := range s.Frame.Pairs {
		sheet, err := again.Sheet(s, pin, i+1)
		if err != nil || sheet.Ticket != p.Ticket || sheet.Slot != i+1 || sheet.Positions != [2]string{"A", "B"} {
			t.Fatal(i, err)
		}
		task := r.Tasks[s.Assignment[i]-1]
		key := [2]string{task.Template, sheet.A.Date}
		if seen[key] || !task.Matched || sheet.A != sheet.B || sheet.A != task.Calendar || sheet.Language != task.Language || sheet.Task == "" || sheet.Task != task.Task || (sheet.Language == "en") != strings.HasPrefix(sheet.Task, "Check ") {
			t.Fatal(i, key)
		}
		if sheet.A.Date == "2027-03-01" || sheet.A.Date == "2027-03-29" {
			t.Fatal("holiday")
		}
		seen[key] = true
		raw, _ := json.Marshal(sheet)
		for _, word := range []string{p.Reference, p.Template, pin, r.SHA256(), task.Revision, s.Checks[s.Assignment[i]-1].Evidence, "calendar", "chain", "reference", "synthetic", "sahara", "review_sha256", "target", "template", "field_authorized"} {
			if strings.Contains(string(raw), word) {
				t.Fatal("leak in sheet", word)
			}
		}
	}
	if len(seen) != 60 {
		t.Fatal(len(seen))
	}
	if _, err := r.Sheet(s, pin, 61); err == nil {
		t.Fatal("slot 61")
	}
	other, err := RegisterCapabilityStudy(strings.Repeat("d", 64))
	if err != nil || other.validStudy(s, pin) {
		t.Fatal("cross catalog")
	}
	t.Log("60 independent synthetic revision keys, 30 business days, 4 language blocks, no field reference")
}

func TestCapabilityStudyWithheldAndCorrupt(t *testing.T) {
	r, s, pin, _ := studyFixture(t)
	for _, modify := range []func([]CapabilityStudyCheck){
		func(c []CapabilityStudyCheck) { c[1].Decision = "withheld" },
		func(c []CapabilityStudyCheck) { c[1].Evidence = c[0].Evidence },
		func(c []CapabilityStudyCheck) { c[1].Evidence = r.SHA256() },
		func(c []CapabilityStudyCheck) { c[1].Evidence = strings.Repeat("0", 64) },
		func(c []CapabilityStudyCheck) { c[1].Revision = c[0].Revision },
		func(c []CapabilityStudyCheck) { c[1].Unit = c[0].Unit },
		func(c []CapabilityStudyCheck) { c[1].Unit = 0 },
		func(c []CapabilityStudyCheck) { c[0], c[1] = c[1], c[0] },
	} {
		checks := slices.Clone(s.Checks)
		modify(checks)
		if _, _, err := r.Prepare(r.SHA256(), checks); err == nil {
			t.Fatal("unchecked sample accepted")
		}
	}
	if _, _, err := r.Prepare(r.SHA256(), s.Checks[:59]); err == nil {
		t.Fatal("missing review")
	}
	if _, _, err := r.Prepare(pin, s.Checks); err == nil {
		t.Fatal("wrong registration")
	}
	bad := s
	bad.Assignment = slices.Clone(s.Assignment)
	bad.Assignment[0] = bad.Assignment[1]
	if r.validStudy(bad, pin) || r.validStudy(bad, digest(bad)) {
		t.Fatal("duplicate task")
	}
	bad.Assignment = slices.Clone(s.Assignment)
	// Force all Chinese tasks to one side while leaving per-line totals intact.
	counters := map[string]int{}
	for i, p := range s.Frame.Pairs {
		start := 1
		if p.Reference == "second" {
			start++
		}
		if p.Template == "artifact-search" {
			start += 30
		}
		hash := p.Template + p.Reference
		bad.Assignment[i] = start + 2*counters[hash]
		counters[hash]++
	}
	if r.validStudy(bad, digest(bad)) {
		t.Fatal("language and order confounded")
	}
	copy := r
	copy.Tasks = slices.Clone(r.Tasks)
	copy.Tasks[0].Chain.Approval = "changed"
	if copy.validStudy(s, pin) {
		t.Fatal("sample replaced")
	}
	for _, i := range []int{0, 1, 30, 31} {
		copy.Tasks = slices.Clone(r.Tasks)
		copy.Tasks[i].Task += "!"
		if _, err := copy.Sheet(s, pin, 1); err == nil {
			t.Fatal("prompt changed after registration", i)
		}
		if _, err := copy.Score(s, pin, nil); err == nil {
			t.Fatal("changed prompt accepted for scoring", i)
		}
	}
	var restored CapabilityStudy
	raw, _ := json.Marshal(s)
	if json.Unmarshal(raw, &restored) != nil || !r.validStudy(restored, pin) {
		t.Fatal("could not restore original allocation")
	}
}

func TestCapabilityStudyScoresByLanguageAndLine(t *testing.T) {
	r, s, pin, votes := studyFixture(t)
	for range 32 {
		study, key, err := r.Prepare(r.SHA256(), s.Checks)
		if err != nil {
			t.Fatal(err)
		}
		empty, err := r.Score(study, key, nil)
		if err != nil || len(empty.Blocks) != 4 || empty.Equivalent || empty.FieldAuthorized || empty.VerifiedReference || empty.VerifiedIndependentReviewers != 0 {
			t.Fatal(err, empty)
		}
		for _, block := range empty.Blocks {
			if block.Assigned != 15 || block.Missing != 15 || block.FirstPosition < 7 || block.FirstPosition > 8 || block.SecondPosition < 7 || block.SecondPosition > 8 || block.OrderGap != nil || block.UnknownRate != nil || block.Accuracy != nil || block.Completion.Numerator != 0 {
				t.Fatal(block)
			}
		}
	}
	report, err := r.Score(s, pin, votes)
	if err != nil || report.Source != "synthetic" || report.Equivalent || report.VerifiedIndependentReviewers != 0 || report.FieldAuthorized || report.VerifiedReference {
		t.Fatal(err, report)
	}
	for _, line := range report.Lines {
		if line.FirstPosition != 15 || line.SecondPosition != 15 || line.Missing != 0 || line.Accuracy.Numerator != 15 || line.Accuracy.Denominator != 30 || *line.OrderGap != 1 || line.Accuracy.Wilson95.Lower >= .5 || line.Accuracy.Wilson95.Upper <= .5 {
			t.Fatal(line)
		}
	}
	for _, b := range report.Blocks {
		if b.FirstReturned+b.SecondReturned != 15 || b.Accuracy.Numerator != b.FirstReturned || b.Completion.Numerator != 15 || *b.OrderGap != 1 {
			t.Fatal(b)
		}
	}
	partial := slices.Clone(votes[:2])
	partial[0].Choice = "unknown"
	partial[1].Choice, partial[1].Completion = "abandoned", "neither"
	partialReport, err := r.Score(s, pin, partial)
	if err != nil {
		t.Fatal(err)
	}
	var missing, unknown, abandoned, completed int
	for _, b := range partialReport.Blocks {
		missing += b.Missing
		unknown += b.Unknown
		abandoned += b.Abandoned
		completed += b.Completion.Numerator
		if b.OrderGap != nil || b.Accuracy != nil || b.Completion.Denominator != 15 {
			t.Fatal(b)
		}
	}
	if missing != 58 || unknown != 1 || abandoned != 1 || completed != 1 {
		t.Fatal(missing, unknown, abandoned, completed)
	}
	for _, modify := range []func(*CapabilityStudyVote){
		func(v *CapabilityStudyVote) { v.Unit = votes[1].Unit },
		func(v *CapabilityStudyVote) { v.Ticket = votes[1].Ticket },
		func(v *CapabilityStudyVote) { v.Blind = false },
		func(v *CapabilityStudyVote) { v.Slot = 0 },
		func(v *CapabilityStudyVote) { v.Choice = "abandoned" },
	} {
		v := votes[0]
		modify(&v)
		if _, err := r.Score(s, pin, []CapabilityStudyVote{v}); err == nil {
			t.Fatal("invalid vote accepted")
		}
	}
	if _, err := r.Score(s, pin, []CapabilityStudyVote{votes[0], votes[0]}); err == nil {
		t.Fatal("duplicate")
	}
	slices.Reverse(votes)
	reversed, err := r.Score(s, pin, votes)
	if err != nil || digest(reversed) != digest(report) {
		t.Fatal("order-dependent replay")
	}
}

func BenchmarkCapabilityStudyRegistration(b *testing.B) {
	b.ReportAllocs()
	catalog := strings.Repeat("c", 64)
	for range b.N {
		if r, err := RegisterCapabilityStudy(catalog); err != nil || !r.Eligible {
			b.Fatal(err)
		}
	}
}

func BenchmarkCapabilityStudyScore(b *testing.B) {
	r, s, pin, votes := studyFixture(b)
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		if _, err := r.Score(s, pin, votes); err != nil {
			b.Fatal(err)
		}
	}
}
