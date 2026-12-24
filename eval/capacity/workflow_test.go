package main

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/store"
)

// Keep a fixed local investigation while adding unrelated workflow handoffs.
func BenchmarkScopedWorkflow(b *testing.B) {
	ctx := context.Background()
	hub, err := openLab(ctx, b.TempDir(), 100010, nil)
	if err != nil {
		b.Fatal(err)
	}
	defer hub.close()
	if err = seed(ctx, hub, 100000, time.Now().Unix()); err != nil {
		b.Fatal(err)
	}
	err = hub.center.Store.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `WITH RECURSIVE ids(id) AS (
 SELECT 1 UNION ALL SELECT id+1 FROM ids WHERE id<30000
 )
 INSERT INTO workflow_handoffs(proof,node_id,destination,policy_scope,origin_event,redeemed_event,expires_at,from_http)
 SELECT printf('reference-%d',id),'edge-lab','ssh','fixture',printf('fixture-event-%06d',id*3),
 printf('fixture-event-%06d',id*3+1),0,1 FROM ids;
 UPDATE events SET target='job_open' WHERE id IN ('fixture-event-000003','fixture-event-000004')`)
		return err
	})
	if err != nil {
		b.Fatal(err)
	}
	b.ResetTimer()
	for b.Loop() {
		err = hub.center.Store.Read(ctx, func(tx *sql.Tx) error {
			tasks, err := store.WorkflowTasksTx(ctx, tx, "fixture-000004")
			if err != nil {
				return err
			}
			if len(tasks) != 1 || len(tasks[0].Events) != 2 || len(tasks[0].Edges) != 1 {
				b.Fatalf("wrong workflow result: %+v", tasks)
			}
			return nil
		})
		if err != nil {
			b.Fatal(err)
		}
	}
}
