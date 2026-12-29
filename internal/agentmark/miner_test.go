package agentmark

import (
	"fmt"
	"testing"
)

func trainingFixture(kind string) []Observation {
	var out []Observation
	for n := 0; n < 4; n++ {
		for j, a := range []string{"sensitive_path", "sql_probe", "planted_credential"} {
			o := Observation{ID: fmt.Sprint(n, j), Source: fmt.Sprint("origin", n), Session: fmt.Sprint("session", n), Node: "west", Protocol: "http", At: float64(100 + n*100 + j), Seq: j + 1, Signals: []string{a}}
			if kind != "session" && j > 0 {
				o.Session += fmt.Sprint(j)
				o.Node = "east"
				o.Protocol = []string{"", "ssh", "redis"}[j]
				o.Seq = 1
			}
			if kind == "lure" {
				o.Bindings = []Binding{{Key: fmt.Sprint("binding", n), Generated: j == 0}}
				o.Source += fmt.Sprint(j)
			}
			out = append(out, o)
		}
	}
	return out
}
func TestMineIndependentChronologicalValidation(t *testing.T) {
	for _, kind := range []string{"session", "source", "lure"} {
		rows := trainingFixture(kind)
		if st, _ := Mine(rows[:11]); len(st.Patterns) != 0 {
			t.Fatal("training set validated itself")
		}
		st, hits := Mine(rows)
		if len(st.Patterns) != 1 || len(hits) != 4 || st.Patterns[0].Link != kind || st.Patterns[0].CrossNode != (kind != "session") || st.Patterns[0].CrossProtocol != (kind != "session") || st.Patterns[0].Sources != 4 {
			t.Fatalf("%s %+v %v", kind, st, hits)
		}
		for j := range rows {
			rows[j].Signals = append(rows[j].Signals, "agent_ua_artex", "behavior_plan_submit")
		}
		again, _ := Mine(rows)
		if again.Patterns[0].ID != st.Patterns[0].ID {
			t.Error("marker affected training")
		}
	}
}
func TestMineRefusesWeakEvidence(t *testing.T) {
	for _, tc := range []struct {
		kind  string
		alter func([]Observation)
	}{
		{"source", func(r []Observation) {
			for i := range r {
				r[i].Source = "shared"
			}
		}},
		{"source", func(r []Observation) { r[11].At += 181 }},
		{"source", func(r []Observation) { r[10].At = r[9].At }},
		{"source", func(r []Observation) { r[10].Source = "" }},
		{"source", func(r []Observation) {
			for i := range r {
				r[i].Signals = []string{"scanner", "agent_trace"}
				r[i].Target = "login"
			}
		}},
		{"source", func(r []Observation) { r[11].Signals = []string{"sql_probe"} }},
		{"lure", func(r []Observation) { r[11].Bindings[0].Key = "different" }},
		{"lure", func(r []Observation) { r[9].Bindings[0].Generated = false }},
		{"session", func(r []Observation) { r[11].Seq++ }},
		{"session", func(r []Observation) { r[10].Signals = []string{"untrusted_text"} }},
		{"session", func(r []Observation) { r[9].At = r[8].At }},
	} {
		rows := trainingFixture(tc.kind)
		tc.alter(rows)
		if st, hits := Mine(rows); len(st.Patterns) != 0 || len(hits) != 0 {
			t.Fatal(tc.kind, st, hits)
		}
	}
}

func TestMineNoSignalsNeedsRepeatedCadence(t *testing.T) {
	var rows []Observation
	for n := 0; n < 4; n++ {
		for i, target := range []string{"robots", "config", "ssh_login", "whoami"} {
			o := Observation{Target: target, Source: fmt.Sprint("o", n), Session: fmt.Sprint(n, "-web"), Seq: i + 1, Protocol: "http", Node: "west", ID: fmt.Sprint(n, "-", i), At: float64(n*200+10) + []float64{0, 0.23, 3, 10}[i]}
			if i > 1 {
				o.Node = "east"
				o.Protocol = "ssh"
				o.Seq -= 2
				o.Session = fmt.Sprint(n, "-remote")
			}
			rows = append(rows, o)
		}
	}
	result, hits := Mine(rows)
	if len(result.Patterns) != 1 || len(hits) != 4 || result.Patterns[0].Steps[1].Cadence != "fast" {
		t.Fatal(result, hits)
	}
	rows[len(rows)-1].At -= 6
	if st, _ := Mine(rows); len(st.Patterns) != 0 {
		t.Fatal("different timing linked")
	}
	for i := range rows {
		rows[i].Node = "west"
		rows[i].Session = rows[i].Source
		rows[i].Protocol = "http"
		rows[i].Seq = i%4 + 1
		rows[i].Target = []string{"root", "status", "projects", "login"}[i%4]
		rows[i].At = float64(i + 1)
	}
	if st, _ := Mine(rows); len(st.Patterns) != 0 {
		t.Fatal("routine navigation classified")
	}
}
