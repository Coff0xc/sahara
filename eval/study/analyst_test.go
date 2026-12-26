package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Coff0xc/sahara/internal/study"
)

func TestAnalystScoreUsesFrozenBilingualPacketFormat(t *testing.T) {
	// Match allocation.csv in the bilingual organizer bundle, including CRLF.
	const build = "27950d4348d280758bbc741edae3681a416136a1"
	var allocation strings.Builder
	allocation.WriteString("commit,locale,slot,participant,first_file,second_file\r\n")
	for i, locale := range []string{"en", "zh-CN"} {
		for slot := 1; slot <= 32; slot++ {
			fmt.Fprintf(&allocation, "%s,%s,%d,%032x,%s/%02d-1.html,%s/%02d-2.html\r\n",
				build, locale, slot, i*32+slot, locale, slot, locale, slot)
		}
	}
	dir := t.TempDir()
	save := func(name, body string) string {
		t.Helper()
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	roster := save("allocation.csv", allocation.String())
	consent := save("consent.csv", "commit,locale,slot,participant,consent_recorded,independent_human_verified\n")
	script := `{"participant":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","locale":"en","case_id":"case-1","mode":"raw","slot":1,"order":1,"source":"synthetic","consent_recorded":true,"choice":{"origin":"http","linkage":"verified","risk":"low"},"elapsed_ms":1,"evidence_checks":0}`
	responses := save("responses.jsonl", script+"\n")
	offline := []string{"analyst-score", "--responses", responses}
	registered := append([]string{}, offline...)
	registered = append(registered, "--build", build, "--analyst-allocation", roster, "--analyst-consent", consent)
	var output bytes.Buffer
	if err := run(registered, &output); err != nil {
		t.Fatal(err)
	}
	var result study.AnalystReport
	if err := json.Unmarshal(output.Bytes(), &result); err != nil || result.Enrollment == nil {
		t.Fatalf("missing coverage report: %v", err)
	}
	if result.Enrollment.Build != build || result.Enrollment.AllocationSHA256 != fmt.Sprintf("%x", sha256.Sum256([]byte(allocation.String()))) || result.Synthetic != 1 {
		t.Fatal("incorrect candidate, allocation digest or fixture count")
	}
	for _, locale := range []string{"en", "zh-CN"} {
		coverage := result.Enrollment.ByLocale[locale]
		if coverage == nil || *coverage != (study.AnalystCoverage{Allocated: 32, MissingConsentRecord: 32}) || result.CompletePairs[locale] != 0 {
			t.Fatalf("%s unverified seats entered the report: %+v", locale, coverage)
		}
	}
	output.Reset()
	if err := run(offline, &output); err != nil || bytes.Contains(output.Bytes(), []byte(`"enrollment"`)) {
		t.Fatalf("offline score compatibility: %v", err)
	}
	for _, extra := range [][]string{
		{"--build", "", "--analyst-allocation", "", "--analyst-consent", ""},
		{"--analyst-allocation", ""},
		{"--build", build, "--build", build, "--analyst-allocation", roster, "--analyst-consent", consent},
		{"--build", build},
		{"--analyst-allocation", roster, "--analyst-consent", consent},
		{"--build", build, "--analyst-allocation", roster},
		{"--build", build, "--analyst-consent", consent},
		{"--build", strings.Repeat("b", 40), "--analyst-allocation", roster, "--analyst-consent", consent},
	} {
		output.Reset()
		if err := run(append(offline, extra...), &output); err == nil || output.Len() != 0 {
			t.Fatal("incomplete or mismatched registration silently fell back to offline scoring")
		}
	}
}
