package control

import (
	"encoding/json"
	"testing"

	"github.com/Coff0xc/sahara/internal/operator"
	"github.com/Coff0xc/sahara/internal/sourcecontext"
)

// Two browsers use the same origin and peer. Resolve their session IDs from
// actual admissions, without injecting any events or sharing browser cookies.
func TestSessionPathVoluntaryHTTP(t *testing.T) {
	f := newControlFixture(t)
	analyst := loginTestOperator(t, f, provisionTestOperator(t, f, operator.Analyst))
	rt := registeredRuntime(t, f, "http")
	const output = "factory-production-output"
	card := swarmCard{Node: "edge-01", Generation: 1, Language: "auto", X: 25, Y: 160, Services: []string{output}}
	w := f.request(t, "PUT", "/api/v1/swarm", f.admin, map[string]any{"expected": 0, "confirm": true, "cards": []swarmCard{card}})
	if w.Code != 200 {
		t.Fatal("publish", w.Code)
	}
	if err := rt.Synchronize(t.Context()); err != nil {
		t.Fatal(err)
	}
	done := rt.Start(t.Context())
	t.Cleanup(func() { <-done })

	session := func(except string) string {
		t.Helper()
		var id string
		err := f.server.Store.DB.QueryRowContext(t.Context(), `SELECT session_id FROM events
              WHERE target='simflow' AND method='POST' AND session_id<>? LIMIT 1`, except).Scan(&id)
		if err != nil || id == "" {
			t.Fatal("missing admission", err)
		}
		return id
	}
	check := func(id string, shared bool) {
		t.Helper()
		path := "/api/v1/sessions/" + id + "/path"
		w := f.request(t, "GET", path, analyst, nil)
		var data struct{ Sources sourcecontext.Report }
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &data) != nil || data.Sources.Status != "available" {
			t.Fatal("session evidence unavailable", w.Code)
		}
		for _, items := range [][]sourcecontext.Signal{data.Sources.Observations, data.Sources.Conflicts} {
			for _, s := range items {
				if s.Group == "self" {
					t.Fatal("declaration misclassified or replayed")
				}
			}
		}
		claims := map[string]string{}
		for _, s := range data.Sources.Claims {
			if s.Group == "self" {
				if claims[s.Kind] != "" || s.Reliability != "low" {
					t.Fatal("invalid self-report")
				}
				claims[s.Kind] = s.Value
			}
		}
		if shared {
			if len(claims) != 2 || claims["self_language"] != "自报一致" || claims["self_time"] != "自报不一致" {
				t.Fatal("the two volunteered claims were not retained")
			}
		} else if len(claims) != 0 {
			t.Fatal("declaration crossed sessions")
		}
	}
	first := sceneVisitor(t, rt)
	first(output, "list", nil)
	create := func() map[string]any {
		return map[string]any{"action": "create", "quantity": 2, "request_id": "batch-one"}
	}
	cmd := create()
	cmd["self_language"], cmd["self_time"] = "match", "mismatch"
	if got := first(output, "", cmd); got.Record == nil || got.Replayed {
		t.Fatal("missing first receipt")
	}
	id := session("")
	check(id, true)
	// The replay must not attach a new declaration to the same operation.
	cmd["self_language"], cmd["self_time"] = "mismatch", "match"
	if !first(output, "", cmd).Replayed {
		t.Fatal("not replayed")
	}
	var posts, pairs int
	if err := f.server.Store.DB.QueryRowContext(t.Context(), `SELECT count(*),
        count(json_extract(response,'$.simflow.self_language')) FROM events
        WHERE session_id=? AND target='simflow' AND method='POST'`, id).Scan(&posts, &pairs); err != nil || posts != 2 || pairs != 1 {
		t.Fatal("expected one declaration across two admissions", err, posts, pairs)
	}
	other := sceneVisitor(t, rt)
	other(output, "list", nil)
	if got := other(output, "", create()); got.Record == nil || got.Replayed {
		t.Fatal("second session shared receipts")
	}
	check(session(id), false)
	check(id, true)
}
