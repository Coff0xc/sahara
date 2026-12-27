package control

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/Coff0xc/sahara/internal/notify"
)

func TestDeliveryPagesIncludeOlderDeadLettersAndRespectCursor(t *testing.T) {
	f := newControlFixture(t)
	const endpoint = "/api/v1/deliveries"
	for _, token := range []string{"", f.node} {
		if response := f.request(t, http.MethodGet, endpoint+"?status=dead_letter", token, nil); response.Code != 401 {
			t.Fatal("accepted non-administrator", response.Code)
		}
	}
	_, err := f.server.Store.DB.Exec(`
 INSERT INTO connectors(id,label,url,secret,status,version,created,updated)
 VALUES('local','test','https://example.test/','not-a-real-secret','active',1,1,1);
 WITH RECURSIVE seed(n) AS (VALUES(1) UNION ALL SELECT n+1 FROM seed WHERE n<205)
 INSERT INTO notification_events(id,kind,payload,created) SELECT printf('event-%03d',n),'test','{}',1 FROM seed;
 INSERT INTO notification_deliveries(id,connector_id,event_id,status,next_attempt,created,updated)
 SELECT id,'local',id,CASE WHEN id<'event-004' THEN 'dead_letter' ELSE 'delivered' END,1,1,
 CASE WHEN id<'event-004' THEN 1.125 ELSE 5 END FROM notification_events;`)
	if err != nil {
		t.Fatal(err)
	}
	type page struct {
		Items  []notify.Delivery `json:"items"`
		Counts map[string]int    `json:"counts"`
		Next   string            `json:"next_cursor"`
	}
	read := func(query string) page {
		t.Helper()
		var result page
		response := f.request(t, http.MethodGet, endpoint+query, f.admin, nil)
		if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &result) != nil ||
			strings.Contains(response.Body.String(), "not-a-real-secret") {
			t.Fatal("invalid delivery page", response.Code)
		}
		if query == "" && strings.Contains(response.Body.String(), "next_cursor") {
			t.Fatal("legacy response shape changed")
		}
		return result
	}
	if legacy := read(""); len(legacy.Items) != 200 || legacy.Counts["dead_letter"] != 3 {
		t.Fatal("legacy item limit or counts changed")
	}
	if got := diagnostic(t, f).Readings; got == nil || got.DeadLetters != 3 {
		t.Fatal("diagnostics missed older dead letters")
	}
	first := read("?status=dead_letter&limit=2")
	if len(first.Items) != 2 || first.Items[0].ID != "event-001" || first.Items[1].ID != "event-002" ||
		first.Next == "" || first.Counts["delivered"] != 202 {
		t.Fatalf("first page: %+v", first)
	}
	if _, err := f.server.Store.DB.Exec("UPDATE notification_deliveries SET status='dead_letter', updated=9 WHERE id='event-205'"); err != nil {
		t.Fatal(err)
	}
	second := read("?status=dead_letter&limit=2&cursor=" + first.Next)
	if len(second.Items) != 1 || second.Items[0].ID != "event-003" || second.Next != "" || second.Counts["dead_letter"] != 4 {
		t.Fatalf("page shifted after new arrival: %+v", second)
	}
	for _, query := range []string{"?limit=0", "?limit=201", "?status=invalid", "?status=dead_letter&status=delivered", "?cursor=invalid", "?status=pending&cursor=" + first.Next} {
		if got := f.request(t, http.MethodGet, endpoint+query, f.admin, nil); got.Code != 422 {
			t.Fatalf("accepted invalid query %s: %d", query, got.Code)
		}
	}
}
