package enterprise

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

func TestCapabilityCore(t *testing.T) {
	cases, err := CapabilityCases()
	if err != nil || len(cases) != 12 {
		t.Fatal(err, len(cases))
	}
	for _, c := range cases {
		if !c.Passed {
			t.Fatal(c)
		}
		t.Log(c.Template, c.Variant, c.Actual, c.Receipts)
	}
}

func TestCapabilityBlindFrame(t *testing.T) {
	catalog := strings.Repeat("b", 64)
	f, pin, err := FreezeCapability(catalog, 30)
	if err != nil || f.Verify(catalog, pin) != nil {
		t.Fatal(err)
	}
	if _, _, err := FreezeCapability(catalog, 1); err == nil {
		t.Fatal("too small")
	}
	votes := make([]CapabilityVote, 0, 60)
	for i, key := range f.Pairs {
		sheet, err := f.Sheet(catalog, pin, i+1)
		if err != nil || sheet.Ticket != key.Ticket {
			t.Fatal(err)
		}
		raw, _ := json.Marshal(sheet)
		for _, word := range []string{"reference", "target", "synthetic", "sahara", key.Template, key.Reference, pin} {
			if strings.Contains(string(raw), word) {
				t.Fatal("answer or comparison target on sheet")
			}
		}
		votes = append(votes, CapabilityVote{key.Ticket, key.Slot, "first", "both"})
	}
	report, err := f.Score(catalog, pin, votes)
	if err != nil || report.Equivalent || report.VerifiedReference || report.VerifiedIndependentReviewers != 0 || len(report.Lines) != 2 {
		t.Fatal(report, err)
	}
	for _, line := range report.Lines {
		if line.Completion.Estimate != 1 || line.Accuracy.Numerator != 15 || line.Accuracy.Denominator != 30 || *line.OrderGap != 1 ||
			line.Accuracy.Wilson95.Lower >= 0.5 || line.Accuracy.Wilson95.Upper <= 0.5 {
			t.Fatal(line)
		}
	}
	partial := []CapabilityVote{}
	seen := map[string]bool{}
	for _, p := range f.Pairs {
		if seen[p.Template] {
			continue
		}
		seen[p.Template] = true
		choice, completed := "abandoned", "neither"
		if p.Template == capabilityLines[0] {
			choice, completed = "unknown", "both"
		}
		partial = append(partial, CapabilityVote{p.Ticket, p.Slot, choice, completed})
	}
	missing, err := f.Score(catalog, pin, partial)
	if err != nil || missing.Lines[0].Unknown != 1 || missing.Lines[1].Abandoned != 1 {
		t.Fatal(err)
	}
	for _, line := range missing.Lines {
		if line.Missing != 29 || line.Accuracy != nil || line.OrderGap != nil || line.Completion.Denominator != 30 ||
			line.UnknownRate.Denominator != 1 || line.UnknownRate.Numerator+line.AbandonedRate.Numerator != 1 {
			t.Fatal(line)
		}
	}
	for _, bad := range [][]CapabilityVote{{votes[0], votes[0]}, {{votes[0].Ticket, 2, "first", "both"}}, {{votes[0].Ticket, 1, "abandoned", "both"}}, {{votes[0].Ticket, 1, "free_text", "both"}}} {
		if _, err := f.Score(catalog, pin, bad); err == nil {
			t.Fatal("invalid or duplicate rating counted")
		}
	}
	if f.Verify(strings.Repeat("a", 64), pin) == nil {
		t.Fatal("different catalog")
	}
	altered := f
	altered.Pairs = slices.Clone(f.Pairs)
	altered.Pairs[0].Ticket = f.Pairs[1].Ticket
	if altered.Verify(catalog, pin) == nil || altered.Verify(catalog, digest(altered)) == nil {
		t.Fatal("repeated ticket")
	}
	if _, err := f.Sheet(catalog, pin, 0); err == nil {
		t.Fatal("invalid slot")
	}
}

func BenchmarkCapabilityScore(b *testing.B) {
	catalog := strings.Repeat("d", 64)
	f, pin, err := FreezeCapability(catalog, 30)
	if err != nil {
		b.Fatal(err)
	}
	var votes []CapabilityVote
	for _, k := range f.Pairs {
		votes = append(votes, CapabilityVote{k.Ticket, k.Slot, "second", "both"})
	}
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		if _, err := f.Score(catalog, pin, votes); err != nil {
			b.Fatal(err)
		}
	}
}
