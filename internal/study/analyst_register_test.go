package study

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

func analystTestRegister(t *testing.T, build string) *AnalystRegister {
	t.Helper()
	var allocation, consent strings.Builder
	fmt.Fprintln(&allocation, allocationHeader)
	fmt.Fprintln(&consent, consentHeader)
	for index, locale := range []string{"en", "zh-CN"} {
		for slot := 1; slot <= 2; slot++ {
			seat := fmt.Sprintf("%s,%s,%d,%032x", build, locale, slot, index*2+slot)
			fmt.Fprintf(&allocation, "%s,%s/%02d-1.html,%s/%02d-2.html\r\n", seat, locale, slot, locale, slot)
			fmt.Fprintf(&consent, "%s,true,true\n", seat)
		}
	}
	register, err := ReadAnalystRegister(build, strings.NewReader(allocation.String()), strings.NewReader(consent.String()))
	if err != nil {
		t.Fatal(err)
	}
	return register
}

func TestRegisteredAnalystScoringSeparatesCoverageFromOutcomes(t *testing.T) {
	// These are unit-test fixtures only. No participant material is stored.
	build := strings.Repeat("a", 40)
	var allocation, consent strings.Builder
	fmt.Fprintln(&allocation, allocationHeader)
	fmt.Fprintln(&consent, consentHeader)
	var rows []AnalystResult
	for slot := 1; slot <= 6; slot++ {
		id := fmt.Sprintf("%032x", slot)
		seat := fmt.Sprintf("%s,en,%d,%s", build, slot, id)
		fmt.Fprintf(&allocation, "%s,en/%02d-1.html,en/%02d-2.html\n", seat, slot, slot)
		if slot != 1 {
			fmt.Fprintf(&consent, "%s,%t,%t\n", seat, slot != 2, slot != 3)
		}
		for order := 1; order <= 2; order++ {
			if slot == 4 || (slot == 5 && order == 2) {
				continue
			}
			p, err := AllocateAnalyst(id, "en", slot, order)
			if err != nil {
				t.Fatal(err)
			}
			rows = append(rows, AnalystResult{
				Participant: id, Locale: p.Locale, CaseID: p.CaseID, Mode: p.Mode, Slot: slot, Order: order,
				Consent: true, Source: "human", Choice: Choice{"unknown", "missing", "unknown"}, ElapsedMS: slot * 100,
			})
		}
	}
	fixture := rows[0]
	fixture.Participant, fixture.Source = strings.Repeat("c", 32), "synthetic"
	rows = append(rows, fixture)
	register, err := ReadAnalystRegister(build, strings.NewReader(allocation.String()), strings.NewReader(consent.String()))
	if err != nil {
		t.Fatal(err)
	}
	result, err := ScoreRegisteredAnalysts(rows, register, build)
	if err != nil {
		t.Fatal(err)
	}
	want := AnalystCoverage{Allocated: 6, MissingConsentRecord: 1, ConsentDeclined: 1, Unverified: 1, Verified: 3,
		NoResponse: 1, Incomplete: 1, CompletePairs: 1, ExcludedRows: 6}
	if *result.Enrollment.ByLocale["en"] != want || *result.Enrollment.ByLocale["zh-CN"] != (AnalystCoverage{}) ||
		result.CompletePairs["en"] != 1 || result.Incomplete != 1 || result.Synthetic != 1 {
		t.Fatalf("incorrect coverage: %+v %+v", result, result.Enrollment.ByLocale["en"])
	}
	for _, group := range result.Groups[:2] {
		if group.Participants != 1 || group.MedianMS == nil || *group.MedianMS != 600 || group.Unknown != 1 || group.Checks != 0 {
			t.Fatalf("excluded responses affected the result: %+v", group)
		}
	}
	if balance := result.Balance["en"]; balance.Balanced || balance.RawFirst != 0 || balance.TimelineFirst != 1 {
		t.Fatalf("incomplete and excluded rows affected paired order counts: %+v", balance)
	}
	raw, err := json.Marshal(result)
	if err != nil || bytes.Contains(raw, []byte(rows[0].Participant)) || bytes.Contains(raw, []byte(rows[7].Participant)) {
		t.Fatalf("report must encode aggregates only: %v", err)
	}
	for _, candidate := range []string{"", strings.Repeat("b", 40)} {
		if _, err := ScoreRegisteredAnalysts(rows, register, candidate); err == nil {
			t.Fatal("accepted register for different candidate")
		}
	}
	if _, err := ScoreRegisteredAnalysts(rows, nil, build); err == nil {
		t.Fatal("accepted missing register")
	}
	for _, tc := range []struct {
		name   string
		change func(*AnalystResult)
	}{
		{"duplicate", func(*AnalystResult) {}},
		{"unknown", func(r *AnalystResult) { r.Participant = strings.Repeat("b", 32) }},
		{"wrong participant", func(r *AnalystResult) { r.Participant = rows[6].Participant }},
		{"wrong locale", func(r *AnalystResult) { r.Locale = "zh-CN" }},
		{"unconsented", func(r *AnalystResult) { r.Consent = false }},
		{"scripted ID reuse", func(r *AnalystResult) { r.Source = "synthetic" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bad := rows[0]
			tc.change(&bad)
			if _, err := ScoreRegisteredAnalysts([]AnalystResult{rows[0], bad}, register, build); err == nil {
				t.Fatal("invalid response accepted")
			}
		})
	}
}

func TestAnalystRegisterRejectsMismatchAndReuse(t *testing.T) {
	build := strings.Repeat("a", 40)
	who := strings.Repeat("d", 32)
	seat := build + ",en,1," + who
	allocation := allocationHeader + "\n" + seat + ",en/01-1.html,en/01-2.html\n"
	consent := consentHeader + "\n" + seat + ",true,true\n"
	for _, tc := range []struct{ name, roster, attest string }{
		{"empty allocation", allocationHeader, consentHeader},
		{"extra columns", allocationHeader + ",email", consentHeader},
		{"candidate", strings.Replace(allocation, build, strings.Repeat("b", 40), 1), consent},
		{"reused ID", allocation + build + ",zh-CN,1," + who + ",zh-CN/01-1.html,zh-CN/01-2.html", consent},
		{"reused slot", allocation + build + ",en,1," + strings.Repeat("e", 32) + ",en/01-1.html,en/01-2.html", consent},
		{"packet swapped", strings.Replace(allocation, "01-1", "01-2", 1), consent},
		{"path", strings.Replace(allocation, "en/", "../", 1), consent},
		{"consent candidate", allocation, strings.Replace(consent, build, strings.Repeat("b", 40), 1)},
		{"unknown attestation", allocation, strings.Replace(consent, who, strings.Repeat("e", 32), 1)},
		{"consent slot", allocation, strings.Replace(consent, ",en,1,", ",en,2,", 1)},
		{"repeated attestation", allocation, consent + seat + ",true,true"},
		{"bad boolean", allocation, consentHeader + "\n" + seat + ",true,yes"},
		{"truncated row", allocation, consentHeader + "\n" + seat + ",true"},
		{"oversized", allocation, consent + strings.Repeat("\n", maxRegisterBytes)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := ReadAnalystRegister(build, strings.NewReader(tc.roster), strings.NewReader(tc.attest))
			if err == nil || strings.Contains(err.Error(), who) {
				t.Fatalf("expected private register error, got %v", err)
			}
		})
	}
}
