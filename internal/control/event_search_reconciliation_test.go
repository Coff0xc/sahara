package control

import (
	"database/sql"
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/config"
	"github.com/Coff0xc/sahara/internal/operator"
	"github.com/Coff0xc/sahara/internal/store"
)

// Reconcile the ordinary intake and authorized redacted query paths against
// the caller's independent list of synthetic event IDs. This optional sized
// evaluation records actual timings without imposing a host-specific SLA.
func TestEventSearchReconcilesLargeNormalLocalHistory(t *testing.T) {
	if os.Getenv("SAHARA_EVENT_SEARCH_RECONCILE") != "1" {
		t.Skip("set SAHARA_EVENT_SEARCH_RECONCILE=1 for sized local history")
	}
	const count, expired = 8192, 128
	const path = "/api/v1/event-search"
	f := newControlFixtureWithConfig(t, func(cfg *config.Config) {
		cfg.RequestsPerMinute = 3000
		cfg.MaxEvents = count + 100
	})
	other := secondNodeToken(t, f)
	analyst := loginTestOperator(t, f, provisionTestOperator(t, f, operator.Analyst))
	evidence := loginTestOperator(t, f, provisionTestOperator(t, f, operator.Evidence))
	ids := make([]string, 0, count)
	var wanted []string
	intakeStart := time.Now()
	for i := range count {
		observation := normalReviewObservation(i)
		token := f.node
		if i%2 != 0 {
			observation.SensorID, token = "edge-02-http", other
		}
		if i%17 != 0 {
			observation.Target = "root"
		}
		res := f.request(t, "POST", "/internal/v1/interact", token, observation)
		if res.Code != 200 {
			t.Fatalf("normal synthetic observation %d returned %d", i, res.Code)
		}
		ids = append(ids, observation.EventID.String())
		if i >= expired && i%2 == 0 && i%17 == 0 {
			wanted = append(wanted, observation.EventID.String())
		}
	}
	intakeTime := time.Since(intakeStart)
	slices.Reverse(wanted)
	// Represent a known synthetic retention prefix in this isolated history.
	// The actual production retention transaction removes it after page one.
	if err := f.server.Store.Write(t.Context(), func(tx *sql.Tx) error {
		old := time.Now().AddDate(0, 0, -30).Unix()
		for _, id := range ids[:expired] {
			if _, err := tx.Exec(`UPDATE events SET created=? WHERE id=?`, old, id); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	query := store.EventSearch{Node: "edge-01", Kind: "interaction", Protocol: "http", Action: "status", Keyword: "HTTP 状态", Limit: 19}
	if res := f.request(t, "POST", path, f.node, query); res.Code != 401 {
		t.Fatal("node could read a private administrative search", res.Code)
	}
	if res := f.request(t, "POST", path, evidence, query); res.Code != 403 {
		t.Fatal("unauthorized evidence role could read search", res.Code)
	}
	var pageTimes []time.Duration
	queryPage := func(q store.EventSearch) store.EventSearchPage {
		t.Helper()
		started := time.Now()
		res := f.request(t, "POST", path, analyst, q)
		pageTimes = append(pageTimes, time.Since(started))
		var value store.EventSearchPage
		if res.Code != 200 || res.Header().Get("Cache-Control") != "no-store" || json.Unmarshal(res.Body.Bytes(), &value) != nil {
			t.Fatalf("authorized search returned %d", res.Code)
		}
		for _, forbidden := range []string{`"response"`, `"source_ref"`, `"peer_ref"`, `"sealed"`, `"credential_id"`, strings.Repeat("e", 24)} {
			if strings.Contains(res.Body.String(), forbidden) {
				t.Fatal("search returned non-allowlisted evidence")
			}
		}
		return value
	}
	page := queryPage(query)
	if page.HighWater != count || page.Next == "" || page.HasNewer || page.Missing != 0 || len(page.Items) == 0 {
		t.Fatal("first page did not pin actual synthetic history", page.HighWater, page.Missing)
	}
	next := normalReviewObservation(count)
	if res := f.request(t, "POST", "/internal/v1/interact", f.node, next); res.Code != 200 {
		t.Fatal("later ordinary observation did not enter current stream", res.Code)
	}
	if removed, err := f.server.Store.Prune(t.Context(), 7); err != nil || removed != expired {
		t.Fatal("actual retention did not remove exact synthetic prefix", removed, err)
	}
	var seen []string
	var scanned, missing int64
	var pages int
	last := int64(count + 1)
	for {
		pages++
		if page.HighWater != count || (pages > 1 && !page.HasNewer) || page.Scanned > store.EventScanLimit || len(page.Items) > query.Limit || pages > count {
			t.Fatal("page exceeded original signed range or bound", page.HighWater, page.Scanned)
		}
		for _, item := range page.Items {
			if item.Sequence < 1 || item.Sequence >= last || item.ID != ids[item.Sequence-1] || item.Node != "edge-01" || item.Action != "status" || item.Protocol != "http" {
				t.Fatal("ordered redacted match differs from independent normal intake")
			}
			last = item.Sequence
			seen = append(seen, item.ID)
		}
		scanned += int64(page.Scanned)
		missing += page.Missing
		if page.Next == "" {
			break
		}
		query.Cursor = page.Next
		page = queryPage(query)
	}
	if !slices.Equal(seen, wanted) || scanned != count-expired || missing != expired || scanned+missing != count {
		t.Fatal("independent redacted matches or unknown-gap denominator differed", len(seen), len(wanted), scanned, missing)
	}
	query.Cursor = ""
	latest := queryPage(query)
	if latest.HighWater != count+1 || len(latest.Items) == 0 || latest.Items[0].ID != next.EventID.String() {
		t.Fatal("new search did not expose subsequent authorized observation")
	}
	// A private source reference is deliberately present in every observation.
	// Its value cannot be searched even across this entire retained history.
	privateTerm := store.EventSearch{Keyword: strings.Repeat("e", 24), Limit: 100}
	var privateScanned int
	for {
		privatePage := queryPage(privateTerm)
		if len(privatePage.Items) != 0 || privatePage.HighWater != count+1 {
			t.Fatal("private value is searchable")
		}
		privateScanned += privatePage.Scanned
		if privatePage.Next == "" {
			break
		}
		privateTerm.Cursor = privatePage.Next
	}
	if privateScanned != count-expired+1 {
		t.Fatal("private value check did not scan all retained metadata", privateScanned)
	}
	var unsafeAudit int
	if err := f.server.Store.DB.QueryRow(`SELECT COUNT(*) FROM audit WHERE action='events_searched' AND (detail LIKE ? OR detail LIKE ? OR detail LIKE ?)`, "%HTTP 状态%", "%"+strings.Repeat("e", 24)+"%", "%"+ids[0]+"%").Scan(&unsafeAudit); err != nil || unsafeAudit != 0 {
		t.Fatal("search audit leaked query values or event content", unsafeAudit, err)
	}
	if valid, err := f.server.Store.VerifyAudit(t.Context()); err != nil || !valid {
		t.Fatal("search audit chain invalid", err)
	}
	slices.Sort(pageTimes)
	p95 := pageTimes[(len(pageTimes)*95+99)/100-1]
	t.Logf("normal_intake=%d elapsed=%s initial_matches=%d pages=%d retained_scanned=%d unavailable=%d subsequent_observations=1 private_value_full_scan=%d timed_queries=%d p95=%s max=%s", count, intakeTime, len(seen), pages, scanned, missing, privateScanned, len(pageTimes), p95, pageTimes[len(pageTimes)-1])
}
