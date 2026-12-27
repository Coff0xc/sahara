package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Coff0xc/sahara/internal/study"
)

func TestAgreementFreezeAndScoreCLI(t *testing.T) {
	dir := t.TempDir()
	frame := filepath.Join(dir, "study.json")
	write := func(name, raw string) {
		t.Helper()
		if err := os.WriteFile(name, []byte(raw), 0600); err != nil {
			t.Fatal(err)
		}
	}
	reviewer := []string{strings.Repeat("a", 32), strings.Repeat("b", 32), strings.Repeat("c", 32)}
	raw := fmt.Sprintf(`{
 "version":1,"unit":"session","source":"fixture","design":"stratified_random","predictor":"rule",
 "seed":%q,"predictor_sha256":%q,"rubric_sha256":%q,"reviewers":[%q,%q,%q],
 "strata":[{"band":"low","population":1,"draw":1},{"band":"medium","population":0,"draw":0},{"band":"high","population":1,"draw":1},{"band":"critical","population":0,"draw":0},{"band":"unknown","population":0,"draw":0},{"band":"not_analyzed","population":0,"draw":0}],
 "roster":[{"ref":"0123456789abcdef0123456789abcdef","unit":"session","prediction":"low"},
 {"ref":"123456789abcdef0123456789abcdef0","unit":"session","prediction":"high"}]
}`, strings.Repeat("1", 64), strings.Repeat("2", 64), strings.Repeat("3", 64), reviewer[0], reviewer[1], reviewer[2])
	write(frame, raw)
	var out bytes.Buffer
	freeze := []string{"agreement-freeze", "--frame", frame}
	if err := run(freeze, &out); err != nil {
		t.Fatal(err)
	}
	var packet study.AgreementPacket
	if json.Unmarshal(out.Bytes(), &packet) != nil || len(packet.Items) != 2 || packet.Unit != "session" || len(packet.FrameSHA256) != 64 {
		t.Fatal("invalid packet")
	}
	for _, key := range []string{"predictor", "reviewer", "roster", "seed", "rule", "low", "high"} {
		if strings.Contains(out.String(), key) {
			t.Fatalf("packet leaked %s", key)
		}
	}
	score := []string{"agreement-score", "--frame", frame, "--sha256", packet.FrameSHA256}
	var paths [3]string
	for slot, id := range reviewer {
		paths[slot] = filepath.Join(dir, fmt.Sprintf("slot-%d.jsonl", slot+1))
		var lines strings.Builder
		for _, ref := range packet.Items {
			label := "low"
			if ref[0] == '1' {
				label = "high"
			}
			fmt.Fprintf(&lines, `{"frame_sha256":%q,"unit":"session","reviewer":%q,"ref":%q,"severity":%q,"independent_blind":true}`+"\n", packet.FrameSHA256, id, ref, label)
		}
		write(paths[slot], lines.String())
		score = append(score, fmt.Sprintf("--review-%d", slot+1), paths[slot])
	}
	readScore := func() study.AgreementReport {
		t.Helper()
		out.Reset()
		if err := run(score, &out); err != nil {
			t.Fatal(err)
		}
		var report study.AgreementReport
		if err := json.Unmarshal(out.Bytes(), &report); err != nil {
			t.Fatal(err)
		}
		for _, ref := range append(packet.Items, reviewer...) {
			if strings.Contains(out.String(), ref) {
				t.Fatal("report leaked private reference")
			}
		}
		return report
	}
	r := readScore()
	if r.Counts.Unanimous != 2 || r.FrameSHA256 != packet.FrameSHA256 || r.Unit != packet.Unit || r.Prediction.Whole.Estimates == nil || *r.Prediction.Whole.Estimates.Kappa != 1 {
		t.Fatal("end-to-end mismatch")
	}
	write(paths[2], "")
	r = readScore()
	if r.Counts.Missing[2] != 2 || r.Prediction.Whole.Estimates != nil || r.Prediction.Sample.Pairs != 2 {
		t.Fatal("missing reviews suppressed")
	}
	reject := func(args ...string) {
		t.Helper()
		out.Reset()
		if err := run(args, &out); err == nil || out.Len() != 0 || strings.Contains(err.Error(), "private-text") || strings.Contains(err.Error(), dir) {
			t.Fatalf("unexpected output or error %v", err)
		}
	}
	reject(append(score, "--sha256="+packet.FrameSHA256)...)
	reject(append(score, "--private-text")...)
	reject(append(freeze, "--frame", frame)...)
	reject("agreement-freeze", "--frame", dir)
	reject("agreement-freeze", "--frame", "https://private-text/study.json")
	reject(score[:len(score)-2]...)
	reject(append(append([]string{}, score[:len(score)-1]...), paths[0])...)
	write(frame, raw+"\n")
	reject(score...)
	write(frame, raw)
	write(paths[2], "private-text")
	reject(score...)
	write(frame, strings.Replace(raw, `"version":1`, `"version":1,"comment":"private-text"`, 1))
	reject(freeze...)
}
