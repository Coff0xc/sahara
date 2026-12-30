package control

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/model"
	"github.com/Coff0xc/sahara/internal/store"
)

func TestSwarmInvestigationHistory(t *testing.T) {
	f := newControlFixture(t)
	const path = "/api/v1/swarm?view=investigations"
	type page struct {
		Items []store.WorkflowInvestigationRevision
		Next  int64 `json:"next_before"`
	}
	get := func(query string, status int) page {
		t.Helper()
		r := f.request(t, "GET", path+query, f.admin, nil)
		var out page
		if r.Code != status || r.Header().Get("Cache-Control") != "no-store" || strings.Contains(r.Body.String(), "synthetic-private") ||
			status == 200 && (json.Unmarshal(r.Body.Bytes(), &out) != nil || out.Items == nil) {
			t.Fatal("investigation query", query, r.Code)
		}
		return out
	}
	if p := get("", 200); len(p.Items) != 0 || p.Next != 0 {
		t.Fatal(p)
	}
	for _, key := range []string{"", f.node} {
		if r := f.request(t, "GET", path, key, nil); r.Code != 401 {
			t.Fatal("unauthorized history", r.Code)
		}
	}
	for _, q := range []string{"&origin=wrong", "&watermark=1", "&generation=1", "&limit=101", "&before=0", "&before=1&before=2", "&site=other", "&view=history"} {
		get(q, 422)
	}
	session := replayFixture(t, f, "e", &model.TerminalCapture{ChannelID: strings.Repeat("a", 32), ChannelMode: "exec", Action: "command", CWD: "/srv", Stdin: "pwd", Stdout: "synthetic-private"})
	origin := seedExpiredInvestigation(t, f, session)
	current := get("&limit=1", 200)
	if len(current.Items) != 1 || current.Items[0].Reason != "handoff_expired" || current.Next != current.Items[0].Watermark {
		t.Fatal("expiry not reflected", current)
	}
	first := get(fmt.Sprintf("&limit=1&before=%d", current.Next), 200)
	if len(first.Items) != 1 || first.Items[0].Status != "missing" || first.Next != 0 {
		t.Fatal("lost previous decision", first)
	}
	detail := "&origin=" + origin + "&generation=1"
	past := get(detail+fmt.Sprintf("&watermark=%d", first.Items[0].Watermark), 200)
	if len(past.Items) != 1 || past.Items[0] != first.Items[0] || len(get(detail, 200).Items) != 2 {
		t.Fatal("incorrect as-of replay")
	}
	get(detail+"&limit=1", 422)
	get(detail+"&watermark=-1", 422)
	get("&origin="+origin+"&generation=2", 404)
	f.server.Config.EnterpriseSite = "other/asia/unknown/local"
	get("", 403)
}

func TestSwarmInvestigationRejectsUnauthenticatedReceipt(t *testing.T) {
	f := newControlFixture(t)
	session := replayFixture(t, f, "e", &model.TerminalCapture{ChannelID: strings.Repeat("a", 32), ChannelMode: "exec", Action: "command", CWD: "/srv", Stdin: "pwd", Stdout: "synthetic-private"})
	origin := seedExpiredInvestigation(t, f, session)
	path := "/api/v1/swarm?view=investigations"
	before := f.request(t, "GET", path+"&origin="+origin+"&generation=1", f.admin, nil)
	if before.Code != http.StatusOK {
		t.Fatal("fixture investigation unavailable", before.Code)
	}
	if _, err := f.server.Store.DB.ExecContext(t.Context(), `UPDATE workflow_investigation_revisions SET reason='evidence_withdrawn'
 WHERE origin_event=? AND revision=2`, origin); err != nil {
		t.Fatal(err)
	}
	for _, query := range []string{"", "&origin=" + origin + "&generation=1"} {
		result := f.request(t, "GET", path+query, f.admin, nil)
		if result.Code != http.StatusConflict || result.Header().Get("Cache-Control") != "no-store" ||
			!strings.Contains(result.Body.String(), "investigation_authority_conflict") || strings.Contains(result.Body.String(), origin) {
			t.Fatal("invalid original evidence was exposed", result.Code, result.Body.String())
		}
	}
}

func TestSwarmInvestigationAsOf(t *testing.T) {
	f := newControlFixture(t)
	session := replayFixture(t, f, "e", &model.TerminalCapture{ChannelID: strings.Repeat("a", 32), ChannelMode: "exec", Action: "command", CWD: "/srv", Stdin: "pwd", Stdout: "synthetic-private"})
	origin := seedExpiredInvestigation(t, f, session)
	base := "/api/v1/swarm?view=investigations"
	path := base + "&origin=" + origin + "&generation=1"
	var history struct {
		Items []store.WorkflowInvestigationRevision `json:"items"`
	}
	reply := f.request(t, "GET", path, f.admin, nil)
	if reply.Code != http.StatusOK || json.Unmarshal(reply.Body.Bytes(), &history) != nil || len(history.Items) != 2 {
		t.Fatal("fixture history", reply.Code)
	}
	first, last := history.Items[0], history.Items[1]
	check := func(watermark int64, at float64, want string) {
		t.Helper()
		response := f.request(t, "GET", fmt.Sprintf("%s&watermark=%d&effective_at=%.9f", path, watermark, at), f.admin, nil)
		var result struct {
			AsOf store.WorkflowInvestigationPoint `json:"as_of"`
		}
		if response.Code != 200 || response.Header().Get("Cache-Control") != "no-store" || json.Unmarshal(response.Body.Bytes(), &result) != nil ||
			result.AsOf.KnowledgeWatermark != watermark || strings.Contains(response.Body.String(), "synthetic-private") {
			t.Fatal("temporal query", response.Code, response.Body.String())
		}
		if want == "unknown" {
			if result.AsOf.State != "unknown" || result.AsOf.Decision != nil {
				t.Fatal("invented decision", result)
			}
		} else if result.AsOf.State != "known" || result.AsOf.Decision == nil || result.AsOf.Decision.Reason != want {
			t.Fatal("incorrect effective time or knowledge boundary", result)
		}
	}
	check(last.Watermark, first.RecordedAt-1, "unknown")
	check(first.Watermark, last.RecordedAt+1, "destination_missing")
	check(last.Watermark, first.RecordedAt+1, "destination_missing")
	check(last.Watermark, last.RecordedAt+1, "handoff_expired")
	for _, p := range []string{base + "&effective_at=1", path + "&effective_at=NaN", path + "&effective_at=-1", path + "&effective_at=1&watermark=9223372036854775807"} {
		if response := f.request(t, "GET", p, f.admin, nil); response.Code != 422 {
			t.Fatal("accepted invalid temporal query", response.Code, p)
		}
	}
}

func seedExpiredInvestigation(t *testing.T, f *controlFixture, session string) string {
	t.Helper()
	ctx := t.Context()
	var origin string
	if err := f.server.Store.DB.QueryRowContext(ctx, "SELECT id FROM events WHERE session_id=?", session).Scan(&origin); err != nil {
		t.Fatal(err)
	}
	at := time.Now()
	if err := f.server.Store.Write(ctx, func(tx *sql.Tx) error {
		h := store.Handoff{Origin: origin, NodeID: "edge-01", Destination: "mcp", Scope: "synthetic-private", Proof: "synthetic-private", Expires: model.Epoch(at.Add(time.Minute))}
		return f.server.Store.InsertHandoffTx(ctx, tx, h, model.Epoch(at))
	}); err != nil {
		t.Fatal(err)
	}
	if err := f.server.Store.RefreshWorkflowInvestigations(ctx, at.Add(2*time.Minute)); err != nil {
		t.Fatal(err)
	}
	return origin
}
