package store

import (
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/risk"
	"github.com/google/uuid"
)

func searchFixture(t *testing.T) (*Store, string) {
	t.Helper()
	db, err := Open(t.Context(), filepath.Join(t.TempDir(), "control.db"), strings.Repeat("a", 48))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	session := uuid.NewString()
	searchExec(t, db, `INSERT INTO nodes(id,label,token_hash,persona_seed,version,created,revoked,evidence_key)
        VALUES('node-01','hidden_fixture','hidden_fixture','hidden_fixture',1,0,0,'')`)
	searchExec(t, db, `INSERT INTO sessions(id,sensor_id,session_key,peer_ref,transport,first_seen,last_seen,steps,state,score,classification,signals,cwd,canary,targets)
        VALUES(?,'node-01-http','fixture','hidden_fixture','http',1,5,3,'observed',0,'unknown','[]','hidden_fixture','hidden_fixture','[]')`, session)
	return db, session
}

func searchExec(t *testing.T, db *Store, sql string, args ...any) {
	t.Helper()
	if _, err := db.DB.ExecContext(t.Context(), sql, args...); err != nil {
		t.Fatal(err)
	}
}

func searchInsert(t *testing.T, db *Store, session string, seq, created int) string {
	t.Helper()
	id := uuid.NewString()
	searchExec(t, db, `INSERT INTO events(id,session_id,seq,created,target,method,signals,state,score,response)
        VALUES(?,?,?,?,'config','GET','["scanner","sensitive_path","hidden_fixture"]','probing',0,'{"body":"hidden_fixture 192.0.2.55"}')`, id, session, seq, created)
	return id
}

func searchPage(t *testing.T, db *Store, q EventSearch) EventSearchPage {
	t.Helper()
	page, err := db.SearchEvents(t.Context(), q)
	if err != nil {
		t.Fatal(err)
	}
	return page
}

func TestEventSearchAllowlistAndConditions(t *testing.T) {
	db, session := searchFixture(t)
	id := searchInsert(t, db, session, 1, 100)
	searchInsert(t, db, session, 2, 101)
	searchExec(t, db, `INSERT INTO event_evidence(event_id,node_id,sealed,source_ref) VALUES(?,'node-01','hidden_fixture','hidden_fixture')`, id)
	decision := risk.Assess(id, 200, "", []string{"planted_credential"})
	decision.Source = "hidden_fixture"
	raw, _ := json.Marshal(decision)
	searchExec(t, db, "INSERT INTO event_risk(event_id,decision) VALUES(?,?)", id, string(raw))
	from, until := time.Unix(100, 0).UTC(), time.Unix(101, 0).UTC()
	q := EventSearch{Protocol: "http", Node: "node-01", Kind: "interaction", Risk: "medium", State: "probing", Signal: "sensitive_path", Action: "config", Keyword: "HtTp 配置 持续探测 MEDIUM", From: &from, Until: &until}
	page := searchPage(t, db, q)
	if page.Scanned != 2 || len(page.Items) != 1 || page.Items[0].ID != id || page.Items[0].Session != session ||
		page.Items[0].NodeSource != "evidence" || page.Items[0].Reason != "planted_credential_used" || len(page.Items[0].Signals) != 2 {
		t.Fatal(page.Items)
	}
	all := searchPage(t, db, EventSearch{Node: "node-01"})
	if len(all.Items) != 2 || all.Items[0].NodeSource != "sensor_name" {
		t.Fatal(all.Items)
	}
	for _, words := range []string{"hidden_fixture", "192.0.2.55", "%", "[", "notpresent", "scanner missing"} {
		page = searchPage(t, db, EventSearch{Keyword: words})
		if len(page.Items) != 0 {
			t.Fatalf("unexpected match on %q", words)
		}
	}
	for _, query := range []EventSearch{{Signal: "scanner-extra"}, {Protocol: "HTTP"}, {Kind: "not_a_type"}, {Limit: 101}, {Limit: -1}, {Risk: "critical"},
		{Node: "bad node"}, {From: &until, Until: &from}, {Keyword: "one two three four five six seven eight nine"}, {Keyword: strings.Repeat("词", 129)}, {Keyword: "a\nb"}} {
		if _, err := db.SearchEvents(t.Context(), query); !errors.Is(err, ErrEventFilter) {
			t.Fatal("invalid filter accepted", err)
		}
	}
	searchExec(t, db, `UPDATE events SET target='hidden_fixture',signals='[',state='hidden_fixture' WHERE id=?`, id)
	searchExec(t, db, `UPDATE event_risk SET decision='{"version":"permission-risk-v1","level":"high","reason":"hidden_fixture"}' WHERE event_id=?`, id)
	page = searchPage(t, db, EventSearch{})
	b, _ := json.Marshal(page)
	if strings.Contains(string(b), "hidden_fixture") || strings.Contains(string(b), "192.0.2.55") ||
		page.Items[1].Risk != "unknown" || page.Items[1].State != "unknown" || page.Items[1].Action != "interaction_observed" {
		t.Fatal("non-allowlisted metadata disclosed")
	}
}

func TestEventSearchCursorAndRetention(t *testing.T) {
	db, session := searchFixture(t)
	first := searchInsert(t, db, session, 1, 100)
	deleted := searchInsert(t, db, session, 2, 100)
	latest := searchInsert(t, db, session, 3, 90)
	q := EventSearch{Limit: 1, Keyword: "scanner"}
	page := searchPage(t, db, q)
	if page.Next == "" || page.HighWater != 3 || page.Scanned != 1 || len(page.Items) != 1 || page.Items[0].ID != latest {
		t.Fatal(page.Items)
	}
	searchExec(t, db, "DELETE FROM events WHERE id=?", deleted)
	searchInsert(t, db, session, 4, 80)
	q.Cursor = page.Next
	next := searchPage(t, db, q)
	if next.Next != "" || !next.HasNewer || next.HighWater != 3 || next.Missing != 1 || next.Scanned != 1 || len(next.Items) != 1 || next.Items[0].ID != first {
		t.Fatal(next.Items)
	}
	for _, other := range []EventSearch{{Limit: 1, Keyword: "different", Cursor: page.Next}, {Limit: 2, Keyword: "scanner", Cursor: page.Next}, {Limit: 1, Keyword: "scanner", Cursor: "bad"}} {
		if _, err := db.SearchEvents(t.Context(), other); !errors.Is(err, ErrSIEMCursor) {
			t.Fatal("cursor accepted", err)
		}
	}
	if err := db.RenewSIEMStream(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, err := db.SearchEvents(t.Context(), q); !errors.Is(err, ErrSIEMCursor) {
		t.Fatal("old stream accepted", err)
	}
	searchExec(t, db, "DELETE FROM events")
	empty := searchPage(t, db, EventSearch{})
	if empty.Missing != 4 || empty.Next != "" || empty.Scanned != 0 {
		t.Fatal("missing pruned prefix")
	}
}

func TestEventSearchBoundedSparsePagesAndSSH(t *testing.T) {
	db, session := searchFixture(t)
	connection, closed := uuid.NewString(), uuid.NewString()
	searchExec(t, db, `INSERT INTO ssh_connections(id,node_id,sensor_id,session_key,peer_ref,source_ref,created)
        VALUES(?,'node-01','node-01-ssh','fixture','hidden_fixture','hidden_fixture',0)`, connection)
	searchExec(t, db, `INSERT INTO ssh_lifecycle(id,connection_id,stage,created,observed_at,metadata,sealed,fingerprint)
        VALUES(?,?,'closed',100,90,'hidden_fixture','hidden_fixture','hidden_fixture')`, closed, connection)
	searchExec(t, db, `WITH RECURSIVE n(i) AS (VALUES(1) UNION ALL SELECT i+1 FROM n WHERE i<?)
        INSERT INTO events(id,session_id,seq,created,target,method,signals,state,score,response)
        SELECT 'hidden_fixture-'||i,?,i,100,'root','GET','[]','observed',0,'hidden_fixture' FROM n`, EventScanLimit, session)
	q := EventSearch{Kind: "ssh_closed", Node: "node-01", Protocol: "ssh", State: "closed", Risk: "unknown"}
	byID := searchPage(t, db, EventSearch{EventID: "ssh-close-" + closed})
	if byID.Scanned != 1 || byID.ScanLimit != 1 || byID.Missing != 0 || byID.Next != "" || len(byID.Items) != 1 || byID.Items[0].ID != "ssh-close-"+closed {
		t.Fatal("unable to locate a closed connection beyond first page")
	}
	page := searchPage(t, db, q)
	if page.Scanned != EventScanLimit || len(page.Items) != 0 || page.Next == "" || page.Missing != 0 {
		t.Fatal("unbounded sparse scan")
	}
	q.Cursor = page.Next
	final := searchPage(t, db, q)
	if final.Scanned != 1 || len(final.Items) != 1 || final.Next != "" || final.Items[0].ID != "ssh-close-"+closed ||
		final.Items[0].NodeSource != "connection" || final.Items[0].Session != "" || final.Items[0].Action != "connection_closed" {
		t.Fatal(final.Items)
	}
	if row := searchPage(t, db, EventSearch{Limit: 1}).Items[0]; !strings.HasPrefix(row.ID, "legacy-") {
		t.Fatal("legacy ID not redacted")
	}
}

func TestEventSearchExact(t *testing.T) {
	db, session := searchFixture(t)
	id := searchInsert(t, db, session, 1, 100)
	newer := searchInsert(t, db, session, 2, 101)
	page := searchPage(t, db, EventSearch{EventID: strings.ToUpper(id), Protocol: "http", Keyword: "配置"})
	if page.Scanned != 1 || page.Missing != 0 || page.Next != "" || len(page.Items) != 1 || page.Items[0].ID != id || page.HighWater < 2 {
		t.Fatal("exact ID lookup", page.Items)
	}
	for _, q := range []EventSearch{{EventID: id, Protocol: "ssh"}, {EventID: id, Keyword: newer}, {EventID: uuid.NewString()}} {
		p := searchPage(t, db, q)
		if len(p.Items) > 0 || p.Scanned > 1 || p.Missing != 0 || p.Next != "" {
			t.Fatal("combined conditions ignored")
		}
	}
	for _, q := range []EventSearch{{EventID: "legacy-hidden_fixture"}, {EventID: id, Cursor: "unexpected"}, {EventID: id + " "}} {
		if _, err := db.SearchEvents(t.Context(), q); !errors.Is(err, ErrEventFilter) {
			t.Fatal("bad ID or cursor accepted")
		}
	}
	searchExec(t, db, "DELETE FROM events WHERE id=?", id)
	p := searchPage(t, db, EventSearch{EventID: id})
	if len(p.Items) > 0 || p.Scanned != 0 || p.Missing != 0 {
		t.Fatal("lookup of pruned ID")
	}
}

func TestEventSearchTechniqueBindings(t *testing.T) {
	db, session := searchFixture(t)
	first := searchInsert(t, db, session, 1, 100)
	second := searchInsert(t, db, session, 2, 101)
	third := searchInsert(t, db, session, 3, 102)
	searchExec(t, db, `UPDATE events SET target='login' WHERE id=?`, third)
	for _, filter := range []EventSearch{
		{Technique: "T1552.001"}, {Tactic: "ta0006"}, {Technique: "t1552.001", Tactic: "TA0006"},
		{Keyword: "文件中的凭据 t1552.001"}, {Keyword: "ta0006 HTTP"},
	} {
		page := searchPage(t, db, filter)
		if page.MappingVersion == "" || page.Catalog == "" || len(page.Techniques) != 9 || len(page.Items) != 2 || page.Items[0].ID != second || page.Items[1].ID != first {
			t.Fatal("technique filter", filter)
		}
		if strings.Join(page.Items[0].Techniques, ",") != "T1595,T1552.001" {
			t.Fatal("wrong projected labels")
		}
	}
	exact := searchPage(t, db, EventSearch{EventID: third, Tactic: "TA0043"})
	if len(exact.Items) != 1 || len(exact.Items[0].Techniques) != 1 || exact.Items[0].Techniques[0] != "T1595" {
		t.Fatal("overbroad association")
	}
	if p := searchPage(t, db, EventSearch{EventID: third, Technique: "T1552.001"}); len(p.Items) != 0 || p.Scanned != 1 {
		t.Fatal("ignored exact filter")
	}
	for _, filter := range []EventSearch{{Technique: "T1595", Tactic: "TA0006"}, {Tactic: "unknown"}, {Technique: "T0000"}, {Technique: "T1595 "}} {
		if _, err := db.SearchEvents(t.Context(), filter); !errors.Is(err, ErrEventFilter) {
			t.Fatal("invalid technique parameter accepted")
		}
	}
	pos := searchPage(t, db, EventSearch{Technique: "T1595", Limit: 1}).Next
	if pos == "" {
		t.Fatal("no next cursor")
	}
	if _, err := db.SearchEvents(t.Context(), EventSearch{Technique: "T1552.001", Limit: 1, Cursor: pos}); !errors.Is(err, ErrSIEMCursor) {
		t.Fatal("cursor detached from mapping")
	}
	p := searchPage(t, db, EventSearch{Technique: "t1595", Limit: 1, Cursor: pos})
	if len(p.Items) != 1 || p.Items[0].ID != second {
		t.Fatal("case normalization")
	}
	searchExec(t, db, `UPDATE sessions SET transport='ssh' WHERE id=?`, session)
	searchExec(t, db, `UPDATE events SET target='uname',method='SSH', signals='[]' WHERE id=?`, first)
	searchExec(t, db, `UPDATE events SET target='uname',method='SSH', signals='invalid' WHERE id=?`, second)
	p = searchPage(t, db, EventSearch{Technique: "T1082"})
	if len(p.Items) != 1 || p.Items[0].ID != first {
		t.Fatal("invalid metadata classified")
	}
}
