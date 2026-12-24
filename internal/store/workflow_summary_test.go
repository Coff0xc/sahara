package store

import (
	"context"
	"testing"

	"github.com/Coff0xc/sahara/internal/job"
	"github.com/Coff0xc/sahara/internal/workflow"
)

func TestWorkflowSummaryRevision(t *testing.T) {
	ctx := context.Background()
	value := seedCredentials(t)
	id := appendUse(t, value, "edge-01", "edge-01-http", "http", "", "", "", 1)
	check := func(entries, alerts int) {
		t.Helper()
		summary, err := value.WorkflowSummary(ctx)
		if err != nil || summary.Entries["http"] != entries || summary.ObservedStages["http"][workflow.Alert] != alerts {
			t.Fatal(summary, err)
		}
		summary.Entries["http"] = 1234
		if summary.ObservedStages["http"] != nil {
			summary.ObservedStages["http"][workflow.Alert] = 1234
		}
	}
	check(0, 0)
	exec := func(stmt string, args ...any) {
		t.Helper()
		if _, err := value.DB.Exec(stmt, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec("UPDATE events SET target=? WHERE id=?", job.Open, id)
	check(1, 0)
	check(1, 0)
	exec("INSERT INTO alerts SELECT 'a',session_id,'high','open',created,created,1 FROM events WHERE id=?", id)
	check(1, 1)
	exec("DELETE FROM alerts")
	check(1, 0)
	exec("DELETE FROM events")
	check(0, 0)
	exec(`INSERT INTO events(id,session_id,seq,created,target,method,signals,state,score,response)
 SELECT 'added',id,1,2,'root','GET','["workflow_entry_display"]','observed',0,'{}' FROM sessions`)
	check(1, 0)
}
