package study

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestAnalystInputRejectsAmbiguousOrMissingMeasurements(t *testing.T) {
	const row = `{"participant":"0123456789abcdef0123456789abcdef","locale":"en","case_id":"case-1","mode":"raw","slot":1,"order":1,"source":"synthetic","consent_recorded":true,"choice":{"origin":"http","linkage":"verified","risk":"low"},"elapsed_ms":1,"evidence_checks":0}`
	for _, tc := range []struct{ name, from, to string }{
		{"source alias", `"source":"synthetic"`, `"source":"synthetic","Source":"human"`},
		{"escaped alias", `"source":"synthetic"`, `"source":"synthetic","\u0053ource":"human"`},
		{"unicode alias", `"source":"synthetic"`, `"source":"synthetic","ſource":"human"`},
		{"consent alias", `"consent_recorded":true`, `"consent_recorded":false,"Consent_Recorded":true`},
		{"answer alias", `"risk":"low"`, `"risk":"low","RISK":"high"`},
		{"missing checks", `,"evidence_checks":0`, ""},
		{"null checks", `"evidence_checks":0`, `"evidence_checks":null`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			input := row + "\n" + strings.Replace(row, tc.from, tc.to, 1)
			if rows, err := ReadRows[AnalystResult](strings.NewReader(input)); err == nil || rows != nil ||
				!strings.Contains(err.Error(), "study row 2") || strings.Contains(err.Error(), "0123456789abcdef") {
				t.Fatalf("expected private row-level error, got rows=%d, err=%v", len(rows), err)
			}
		})
	}
	rows, err := ReadRows[AnalystResult](strings.NewReader(row))
	if err != nil || len(rows) != 1 || rows[0].Checks != 0 {
		t.Fatalf("explicit zero checks rejected: %v", err)
	}
	result, err := ScoreAnalysts(rows)
	if err != nil || result.Synthetic != 1 || result.CompletePairs["en"] != 0 || result.Incomplete != 0 {
		t.Fatalf("invalid fixture accounting: %+v, %v", result, err)
	}
}

func TestStudyProvenanceRejectsAliases(t *testing.T) {
	if _, err := ReadRows[Observation](strings.NewReader(`{"source":"synthetic","Source":"observed"}`)); err == nil {
		t.Fatal("ambiguous observation source accepted")
	}
	for _, raw := range []string{
		`{"source":"lab","SOURCE":"site"}`,
		`{"source":"site","runs":{"hub_restore":{"verified":false,"Verified":true}}}`,
	} {
		if _, err := ReadJSON[RecoveryEvidence](strings.NewReader(raw), 4096); err == nil {
			t.Fatal("ambiguous recovery evidence accepted")
		}
	}
	_, _, _, recovery := cutoverFixture(t)
	raw, err := json.Marshal(recovery)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ReadJSON[RecoveryEvidence](strings.NewReader(string(raw)), 4096); err != nil {
		t.Fatalf("valid recovery data rejected: %v", err)
	}
}

func TestAnalystPairedAssignmentsAreIndependentAcrossLocales(t *testing.T) {
	for _, locale := range []string{"en", "zh-CN"} {
		type exposure struct {
			id, mode string
			order    int
		}
		seen := make(map[exposure]bool)
		for slot := 1; slot <= 8; slot++ {
			var first AnalystPacket
			for order := 1; order <= 2; order++ {
				p, err := AllocateAnalyst(strings.Repeat("b", 32), locale, slot, order)
				if err != nil {
					t.Fatal(err)
				}
				cell := exposure{p.CaseID, p.Mode, p.Order}
				if seen[cell] {
					t.Fatalf("%s repeated exposure in one block: %+v", locale, cell)
				}
				seen[cell] = true
				if order == 1 {
					first = p
				} else if p.Mode == first.Mode || p.CaseID == first.CaseID {
					t.Fatalf("%s slot %d reused case or interface", locale, slot)
				}
			}
		}
	}
}
