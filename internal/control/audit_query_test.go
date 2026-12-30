package control

import (
	"database/sql"
	"encoding/json"
	"strings"
	"testing"

	"github.com/Coff0xc/sahara/internal/operator"
	"github.com/Coff0xc/sahara/internal/store"
)

func TestAuditReviewPermissionsAndProjection(t *testing.T) {
	f := newControlFixture(t)
	auditor := loginTestOperator(t, f, provisionTestOperator(t, f, operator.Auditor))
	analyst := loginTestOperator(t, f, provisionTestOperator(t, f, operator.Analyst))
	const path = "/api/v1/audit?view=review"
	for _, token := range []string{"", f.node, analyst} {
		res := f.request(t, "GET", path, token, nil)
		if res.Code != 401 && res.Code != 403 {
			t.Fatal("unexpected permission", res.Code)
		}
	}
	db := f.server.Store
	ctx := store.WithActor(t.Context(), "operator:fixture", "analyst", "private-ref")
	if err := db.Write(ctx, func(tx *sql.Tx) error {
		return db.Audit(ctx, tx, "operator_denied", map[string]any{"private": "secret-text", "actor": "operator:spoof", "node_id": "edge-01"})
	}); err != nil {
		t.Fatal(err)
	}
	for _, token := range []string{auditor, f.admin} {
		res := f.request(t, "GET", path+"&actor=operator%3Afixture&node_id=edge-01&action=operator_denied&result=denied&from=1", token, nil)
		var out store.AuditPage
		if res.Code != 200 || res.Header().Get("Cache-Control") != "no-store" || json.Unmarshal(res.Body.Bytes(), &out) != nil || !out.Valid || len(out.Items) != 1 || out.Snapshot == "" || out.Items[0]["result"] != "denied" {
			t.Fatal("review page", res.Code)
		}
		for _, secret := range []string{"secret-text", "private-ref", "spoof", "detail", "actor_session"} {
			if strings.Contains(res.Body.String(), secret) {
				t.Fatal("unprojected detail")
			}
		}
	}
	for _, bad := range []string{"result=invalid", "call_id=notvalid", "id=0", "scene_version=-1", "release=2.1", "snapshot=1", "view=review", "result=success&result=failure"} {
		if res := f.request(t, "GET", path+"&"+bad, auditor, nil); res.Code != 422 {
			t.Fatal("accepted", bad, res.Code)
		}
	}
	if res := f.request(t, "GET", path+"&snapshot=1."+strings.Repeat("0", 64), auditor, nil); res.Code != 409 {
		t.Fatal("lost checkpoint", res.Code)
	}
	if res := f.request(t, "GET", "/api/v1/audit?result=success", auditor, nil); res.Code != 422 {
		t.Fatal("new filters must use redacted view", res.Code)
	}
}
