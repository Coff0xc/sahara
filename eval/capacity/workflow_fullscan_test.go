package main

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"reflect"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/store"
)

// Overlay-only correctness test. Do not add these requests to the E20 latency samples.
func TestWorkflowFullScanFixedGeneration(t *testing.T) {
	const size, width, tie = 10000, 20, 37
	const base = "/api/v1/workflow-timeline"
	ctx := t.Context()
	h, err := openLab(ctx, t.TempDir(), 20000, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer h.close()
	s := h.center.Store
	anchor := time.Now().Unix()
	if err = seed(ctx, h, size, anchor); err != nil {
		t.Fatal(err)
	}
	// Equal timestamps deliberately straddle page boundaries. Each task has
	// one event, so the secondary order is independently known from the seed.
	if err = s.Write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, "UPDATE sessions SET transport='http'"); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE events SET target='job_open',signals='["job_offered"]',
            response='{"status":200,"scenario_version":"fixture@1"}',
            created=?-((CAST(substr(id,-6) AS INTEGER)-1)/37)`, anchor); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO event_risk SELECT id,'{"level":"high"}' FROM events
            WHERE CAST(substr(id,-6) AS INTEGER)%37=0`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	// Use the independent full investigation interpreter, not projected rows.
	full := make(map[string]store.WorkflowListItem, size)
	if err = s.Read(ctx, func(tx *sql.Tx) error {
		var sessions int
		if err := tx.QueryRowContext(ctx, "SELECT count(*) FROM sessions").Scan(&sessions); err != nil {
			return err
		}
		if sessions != size {
			return fmt.Errorf("sessions %d", sessions)
		}
		tasks, err := store.WorkflowTasksTx(ctx, tx, "")
		if err != nil {
			return err
		}
		if len(tasks) != size {
			return fmt.Errorf("reference tasks %d", len(tasks))
		}
		for _, task := range tasks {
			if len(task.Events) != 1 || len(task.Sessions) != 1 {
				return errors.New("unexpected task grouping")
			}
			e := task.Events[0]
			if _, ok := full[e.Session]; ok {
				return errors.New("duplicate reference")
			}
			full[e.Session] = store.WorkflowListItem{Session: e.Session, Entry: task.Entry, Version: task.ScenarioVersion,
				Risk: task.RiskLevel, Last: e.Received, Gaps: len(task.Gaps)}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	type page struct {
		Items    []store.WorkflowListItem `json:"items"`
		More     bool                     `json:"has_more"`
		Next     string                   `json:"next_cursor"`
		Previous string                   `json:"previous_cursor"`
		Versions []string                 `json:"versions"`
	}
	read := func(query string, want int) page {
		t.Helper()
		code, header, body, e := h.request(ctx, base+query, nil)
		if e != nil || code != want || header.Get("Cache-Control") != "no-store" {
			t.Fatalf("status=%d want=%d request_failed=%t", code, want, e != nil)
		}
		var p page
		if want == 409 {
			var detail map[string]json.RawMessage
			if json.Unmarshal(body, &detail) != nil || detail["items"] != nil || !containsExpiredFullScan(detail) {
				t.Fatal("missing safe expired-cursor response")
			}
			return p
		}
		if json.Unmarshal(body, &p) != nil {
			t.Fatal("invalid page")
		}
		return p
	}
	idx, err := s.WorkflowTimeline(ctx, -1)
	if err != nil {
		t.Fatal(err)
	}
	generation := idx.Generation()
	seen := make(map[string]bool, size)
	cursors := make(map[string]bool, size/width)
	var first, last, query string
	var second page
	start := time.Now()
	for n := 0; n < size/width; n++ {
		p := read(query, 200)
		more := (n+1)*width < size
		if len(p.Items) != width || p.More != more || (p.Next != "") != more || (p.Previous != "") != (n != 0) {
			t.Fatalf("bad page framing page=%d count=%d", n+1, len(p.Items))
		}
		old := read(fmt.Sprintf("?offset=%d", n*width), 200)
		if !reflect.DeepEqual(p, old) {
			t.Fatalf("cursor and offset disagree at page %d", n+1)
		}
		for j, row := range p.Items {
			ordinal := n*width + j
			id := fmt.Sprintf("fixture-%06d", ordinal+1)
			ref, ok := full[id]
			if !ok || row.Session != id || seen[id] || row.Last != float64(anchor-int64(ordinal/tie)) || row != ref {
				t.Fatalf("reference, tie order or uniqueness mismatch page=%d row=%d", n+1, j+1)
			}
			seen[id] = true
		}
		if n == 0 {
			first = p.Next
		}
		if n == 1 {
			second = p
		}
		if more {
			if cursors[p.Next] {
				t.Fatal("duplicate forward cursor")
			}
			cursors[p.Next] = true
			last = p.Next
			query = "?cursor=" + url.QueryEscape(p.Next)
		}
	}
	beyond := read("?offset=10000", 200)
	if len(seen) != size || len(full) != size || len(cursors) != 499 || len(beyond.Items) != 0 || beyond.More || beyond.Next != "" {
		t.Fatal("coverage or terminal offset")
	}
	stable, err := s.WorkflowTimeline(ctx, generation)
	if err != nil || stable.Generation() != generation || stable.Epoch() != idx.Epoch() {
		t.Fatal("generation drift", err)
	}
	t.Logf("sessions=10000 tasks=10000 cursor_pages=500 offset_pages=500 width=20 unique=%d full_reference_matches=%d final_page=20 remainder=0 tie_group=37 generation=%d scan_ms=%d", len(seen), len(full), generation, time.Since(start).Milliseconds())
	read("?cursor="+url.QueryEscape(first)+"&offset=40", 409)
	remove := func(tx *sql.Tx) error {
		r, e := tx.ExecContext(ctx, "DELETE FROM events WHERE id='fixture-event-010000'")
		if e != nil {
			return e
		}
		if n, e := r.RowsAffected(); e != nil || n != 1 {
			return errors.New("unexpected deletion count")
		}
		return nil
	}
	abort := errors.New("synthetic rollback")
	if err = s.Write(ctx, func(tx *sql.Tx) error {
		if e := remove(tx); e != nil {
			return e
		}
		return abort
	}); !errors.Is(err, abort) {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(second, read("?cursor="+url.QueryEscape(first), 200)) {
		t.Fatal("rollback changed the generation")
	}
	if err = s.Write(ctx, remove); err != nil {
		t.Fatal(err)
	}
	read("?cursor="+url.QueryEscape(first), 409)
	read("?cursor="+url.QueryEscape(last), 409)
	if _, err = s.WorkflowTimeline(ctx, generation); !errors.Is(err, store.ErrTimelineChanged) {
		t.Fatal("stale projection accepted", err)
	}
	fresh := read("?offset=9980", 200)
	if len(fresh.Items) != 19 || fresh.More || fresh.Next != "" || fresh.Previous == "" {
		t.Fatal("new generation final page")
	}
	for i, row := range fresh.Items {
		if row != full[fmt.Sprintf("fixture-%06d", 9981+i)] {
			t.Fatal("new tail order")
		}
	}
	prior := read("?cursor="+url.QueryEscape(fresh.Previous), 200)
	if len(prior.Items) != 20 || prior.Next == "" || !reflect.DeepEqual(read("?cursor="+url.QueryEscape(prior.Next), 200), fresh) {
		t.Fatal("new cursor round trip")
	}
	t.Log("same_generation_wrong_offset=409 rollback_cursor=200 retired_cursors=409,409 refreshed_tasks=9999 refreshed_final_page=19 backwards_roundtrip=ok")
}

func containsExpiredFullScan(fields map[string]json.RawMessage) bool {
	var detail struct {
		Code string `json:"code"`
	}
	return json.Unmarshal(fields["detail"], &detail) == nil && detail.Code == "workflow_cursor_expired"
}
