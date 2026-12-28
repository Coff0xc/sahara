package opsreport

import (
	"database/sql"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/store"
)

func TestRegressionWindowAndMissingLedger(t *testing.T) {
	ctx := t.Context()
	db, err := store.Open(ctx, filepath.Join(t.TempDir(), "state", "control.db"), strings.Repeat("a", 48))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	now := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)
	w, err := NewWindow("UTC", "2026-12-14", 7, now)
	if err != nil {
		t.Fatal(err)
	}
	generate := func() Report {
		var r Report
		err := db.Read(ctx, func(tx *sql.Tx) error {
			var e error
			r, e = Generate(ctx, tx, w, now, 7, []byte("12345678901234567890123456789012"))
			return e
		})
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	r1 := generate()
	if r := generate(); r.RegressionLedger || len(r.SiteReference) != 32 || r.SiteReference != r1.SiteReference {
		t.Fatal(r)
	}
	var raw string
	if err := db.DB.QueryRow("SELECT uuid FROM siem_stream WHERE id=1").Scan(&raw); err != nil {
		t.Fatal(err)
	}
	wire, err := json.Marshal(r1)
	if err != nil || strings.Contains(string(wire), raw) {
		t.Fatal("report contained raw stream identifier", err)
	}
	firstWindow := w
	w, err = NewWindow("UTC", "2026-12-13", 7, now)
	if err != nil || generate().SiteReference == r1.SiteReference {
		t.Fatal("different windows must not reuse an identifier", err)
	}
	w = firstWindow
	if err := db.EnsureRegressions(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := db.DB.ExecContext(ctx, `INSERT INTO sessions(id,sensor_id,session_key,peer_ref,transport,first_seen,last_seen,steps,state,score,classification,signals,cwd,canary,targets)
        VALUES('s','fixture','fixture','fixture','http',1,2,1,'observed',0,'unknown','[]','','','[]');
        INSERT INTO events(id,session_id,seq,created,target,method,signals,state,score,response) VALUES('e','s',1,1,'root','GET','[]','observed',0,'');
        INSERT INTO investigation_cases VALUES('case','e','s',1,1);
        INSERT INTO investigation_case_assignments VALUES('case',1,'operator-fixture','closed',1);`); err != nil {
		t.Fatal(err)
	}
	created := w.PreviousStart.Add(time.Second)
	if _, err := db.DB.ExecContext(ctx, "UPDATE investigation_cases SET created_ms=? WHERE id='case'", created.UnixMilli()); err != nil {
		t.Fatal(err)
	}
	if _, err := db.DB.ExecContext(ctx, "INSERT INTO investigation_case_assignment_history VALUES('case',1,'closure','operator-fixture','close','operator-fixture','closed',?)", w.Start.UnixMilli()); err != nil {
		t.Fatal(err)
	}
	event := func(action string, at time.Time, run int) map[string]any {
		return map[string]any{"action": action, "at_unix_ms": at.UnixMilli(), "run": run}
	}
	record, _ := json.Marshal(map[string]any{"version": 1, "runs": 3, "runs_detail": []map[string]string{{"verdict": "fail"}, {"verdict": "pass"}, {"verdict": "unknown"}},
		"events": []map[string]any{event("create", created, 0), event("approve", created, 0), event("run", w.Start.Add(-time.Millisecond), 1),
			event("run", w.Start, 2), event("run", w.End.Add(-time.Millisecond), 3), event("signoff", w.End, 3)}})
	if _, err := db.DB.ExecContext(ctx, "INSERT INTO defense_regressions VALUES('regression','case',1,?)", string(record)); err != nil {
		t.Fatal(err)
	}
	r := generate()
	if !r.RegressionLedger {
		t.Fatal("missing regression ledger")
	}
	metrics := map[string]Metric{}
	for _, section := range r.Sections {
		for _, m := range section.Rows {
			metrics[m.ID] = m
		}
	}
	for id, want := range map[string]int64{"regression_runs": 2, "regression_pass": 1, "regression_fail": 0, "regression_unknown": 1, "regression_signoffs": 0, "regression_records": 1, "cases_first_closed": 1, "case_close_seconds": 604799} {
		if metrics[id].Count != want {
			t.Fatalf("%s: %v != %d", id, metrics[id], want)
		}
	}
	if *metrics["regression_fail"].Previous != 1 || *metrics["regression_pass"].Denominator != 2 || *metrics["regression_pass"].PreviousBase != 1 {
		t.Fatal(metrics)
	}
	for _, language := range []string{"zh", "en"} {
		for _, format := range []string{"json", "html"} {
			if _, err := RenderLanguage(r, format, language); err != nil {
				t.Fatal(err)
			}
		}
	}
}
