package control

import (
	"database/sql"
	"encoding/json"
	"strings"
	"testing"

	"github.com/Coff0xc/sahara/internal/store"
)

func TestAuditPageFilterAndStableCursor(t *testing.T) {
	f := newControlFixture(t)
	db := f.server.Store
	add := func(n int) {
		t.Helper()
		ctx := store.WithActor(t.Context(), "operator:auditor", "auditor", "fixture-ref")
		if err := db.Write(ctx, func(tx *sql.Tx) error {
			for i := 0; i < n; i++ {
				if err := db.Audit(ctx, tx, "example_read", map[string]any{"index": i, "actor": "untrusted"}); err != nil {
					return err
				}
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	add(6)
	query := func(raw string) store.AuditPage {
		t.Helper()
		res := f.request(t, "GET", "/api/v1/audit?"+raw, f.admin, nil)
		if res.Code != 200 || res.Header().Get("Cache-Control") != "no-store" {
			t.Fatal(res.Code)
		}
		var page store.AuditPage
		if err := json.Unmarshal(res.Body.Bytes(), &page); err != nil {
			t.Fatal(err)
		}
		return page
	}
	filter := "limit=3&action=example_read&actor=operator%3Aauditor"
	a := query(filter)
	if !a.Valid || a.HeadID < 6 || len(a.Items) != 3 || a.NextBefore != a.HeadID-2 || len(a.HeadHash) != 64 {
		t.Fatal("invalid first page")
	}
	for _, item := range a.Items {
		detail := item["detail"].(string)
		if strings.Contains(detail, "untrusted") || !strings.Contains(detail, "operator:auditor") {
			t.Fatal("actor attribution")
		}
	}
	add(1)
	before, _ := json.Marshal(a.NextBefore)
	b := query(filter + "&before=" + string(before))
	if !b.Valid || b.HeadID != a.HeadID+1 || b.NextBefore != 0 || len(b.Items) != 3 || int64(b.Items[0]["id"].(float64)) != a.NextBefore-1 {
		t.Fatal("unstable cursor")
	}
	if n := len(query("action=example_read&from=1&until=100").Items); n != 0 {
		t.Fatal("time filter", n)
	}
	for _, invalid := range []string{"actor=missing", "action=%2F", "before=-4", "limit=0", "limit=101", "until=2&from=2", "limit=1&limit=3", "empty=", "unknown=x"} {
		if res := f.request(t, "GET", "/api/v1/audit?"+invalid, f.admin, nil); res.Code != 422 {
			t.Errorf("invalid %q: %d", invalid, res.Code)
		}
	}
	// An invalid chain remains visible even when the changed record was
	// filtered out and is not among the rows of this page.
	if _, err := db.DB.Exec("UPDATE audit SET detail='{}' WHERE id=1"); err != nil {
		t.Fatal(err)
	}
	if query(filter).Valid {
		t.Fatal("filtered query hid audit integrity failure")
	}
}
