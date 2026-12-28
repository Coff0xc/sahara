package opsreport

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/store"
)

func TestWindowDaylightAndBounds(t *testing.T) {
	now := time.Date(2026, 12, 15, 7, 0, 0, 0, time.UTC)
	for end, hours := range map[string]int{"2026-03-08": 23, "2026-11-01": 25} {
		w, err := NewWindow("America/New_York", end, 1, now)
		if err != nil || w.Partial || w.End.Sub(w.Start) != time.Duration(hours)*time.Hour {
			t.Fatal(w, err)
		}
	}
	w, err := NewWindow("Asia/Shanghai", "", 7, now)
	if err != nil || !w.Partial || w.Start.Format(time.DateOnly) != "2026-12-09" || w.End.Hour() != 15 {
		t.Fatal(w, err)
	}
	for _, input := range []struct {
		zone, end string
		days      int
	}{
		{"Local", "", 1}, {"../etc", "", 1}, {"No/Such", "", 7}, {"UTC", "2027-01-01", 2}, {"UTC", "2026-02-30", 1}, {"UTC", "", 0}, {"UTC", "", 91},
	} {
		if _, err := NewWindow(input.zone, input.end, input.days, now); err == nil {
			t.Fatal(input)
		}
	}
}

func TestRetainedSamplesAndCurrentSnapshot(t *testing.T) {
	ctx := t.Context()
	db, err := store.Open(ctx, filepath.Join(t.TempDir(), "state", "control.db"), strings.Repeat("a", 48))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	now := time.Date(2026, 12, 15, 7, 0, 0, 0, time.UTC)
	w, err := NewWindow("America/New_York", "2026-03-08", 2, now)
	if err != nil {
		t.Fatal(err)
	}
	run := func(q string, args ...any) {
		t.Helper()
		if _, err := db.DB.ExecContext(ctx, q, args...); err != nil {
			t.Fatal(err)
		}
	}
	run(`INSERT INTO sessions(id,sensor_id,session_key,peer_ref,transport,first_seen,last_seen,steps,state,score,classification,signals,cwd,canary,targets)
 VALUES('s','private-fixture','private-fixture','192.0.2.77','http',1,2,6,'observed',0,'unknown','[]','private-fixture','','[]')`)
	for i, ts := range []time.Time{w.PreviousStart, w.Start, w.Start.Add(time.Minute), w.End.Add(-time.Second), w.End} {
		run(`INSERT INTO events(id,session_id,seq,created,target,method,signals,state,score,response)
 VALUES(?,'s',?,?,?,'GET','[]','observed',0,'private-fixture')`, []string{"past", "first", "second", "third", "late"}[i], i+1, epoch(ts),
			[]string{"root", "restore_apply", "ai_api", "root", "root"}[i])
	}
	run(`INSERT INTO event_risk VALUES ('first','{"version":"permission-risk-v1","level":"high","reason":"validated_write_denied","outcome":"rejected_unchanged"}'),
 ('second','{"version":"obsolete","level":"high","reason":"private-fixture"}'),('third','not valid json')`)
	run(`INSERT INTO alerts VALUES('a','s','high','closed',?1,?2,1)`, epoch(w.Start), epoch(now))
	run(`INSERT INTO investigation_cases VALUES('case','first','s',1,?)`, w.Start.UnixMilli())
	run(`INSERT INTO investigation_case_assignments VALUES('case',1,'private-fixture','open',?)`, now.UnixMilli())
	run(`INSERT INTO evidence_access_requests VALUES('req','private-fixture','private-fixture','private-fixture','private-fixture','private-fixture','pending',?,?,0,'',1)`, now.Unix()-1, now.Unix()+60)
	run(`INSERT INTO connectors(id,label,url,secret,status,version,created,updated) VALUES('local','private-fixture','https://example.test','private-fixture','active',1,1,1);
 INSERT INTO notification_events(id,kind,payload,created) VALUES('e','test','private-fixture',1);
 INSERT INTO notification_deliveries(id,connector_id,event_id,status,next_attempt,created,updated) VALUES('n','local','e','dead_letter',1,1,1)`)
	var r Report
	if err := db.Read(ctx, func(tx *sql.Tx) error {
		var err error
		r, err = Generate(ctx, tx, w, now, 7, []byte("12345678901234567890123456789012"))
		return err
	}); err != nil {
		t.Fatal(err)
	}
	metrics := map[string]Metric{}
	for _, section := range r.Sections {
		for _, m := range section.Rows {
			if section.Scope == "snapshot" && m.Previous != nil {
				t.Fatal("historical state inferred")
			}
			metrics[m.ID] = m
		}
	}
	for id, want := range map[string]int64{"events": 3, "nodes": 1, "protocol_mcp": 1, "protocol_ai_api": 1, "protocol_http": 1,
		"unassessed": 2, "risk_high": 1, "assessed": 1, "denied": 1, "alerts_new": 1, "alerts_closed": 1, "cases_new": 1,
		"queue_assigned": 1, "delivery_dead_letter": 1, "notifications_new": 0, "requests_pending": 1} {
		if m, ok := metrics[id]; !ok || m.Count != want {
			t.Fatalf("%s got %d, expected %d", id, m.Count, want)
		}
	}
	if *metrics["events"].Previous != 1 || *metrics["risk_high"].Denominator != 1 || *metrics["assessed"].Denominator != 3 ||
		len(r.Daily) != 2 || r.Daily[0].Events != 2 || r.Daily[1].Events != 1 || r.ObservedDays != 2 {
		t.Fatal("bad sample base or boundary")
	}
	for _, f := range []string{"json", "html"} {
		data, err := Render(r, f)
		if err != nil || f == "json" && !json.Valid(data) || f == "html" && !bytes.Contains(data, []byte("安全运营报告")) {
			t.Fatal(f, err)
		}
		for _, marker := range []string{"192.0.2.77", "private-fixture", "<script", "https://", "not valid json"} {
			if bytes.Contains(data, []byte(marker)) {
				t.Fatal("unexpected metadata", marker)
			}
		}
	}
}
