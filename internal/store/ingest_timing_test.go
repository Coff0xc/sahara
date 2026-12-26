package store

import (
	"context"
	"testing"
	"testing/synctest"
	"time"
)

func TestIngestHandoffBudgetUsesOldestArrival(t *testing.T) {
	for _, tc := range []struct {
		pending   int
		age, want time.Duration
	}{
		{1, 0, 3 * time.Millisecond},
		{1, 4 * time.Millisecond, 0},
		{2, 9 * time.Millisecond, 3 * time.Millisecond},
		{2, 12 * time.Millisecond, 0},
		{3, 0, 0},
		{maxIngestBatch, 0, 0},
	} {
		if d := gatherDelay(tc.pending, tc.age); d != tc.want {
			t.Errorf("%d items aged %v: wait %v, expected %v", tc.pending, tc.age, d, tc.want)
		}
	}
}

func TestIngestHandoffWakesOnThresholdCancellationOrExpiry(t *testing.T) {
	for _, reason := range []string{"threshold", "cancel", "expire"} {
		t.Run(reason, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				var queue ingestQueue
				start := time.Now()
				queue.mu.Lock()
				queue.enqueue(&ingestRequest{enqueued: start})
				queue.enqueue(&ingestRequest{enqueued: start})
				queue.mu.Unlock()
				done := make(chan struct{})
				go func() {
					queue.mu.Lock()
					queue.gather(ctx)
					queue.mu.Unlock()
					close(done)
				}()
				synctest.Wait()
				queue.mu.Lock()
				collecting := queue.ready != nil
				queue.mu.Unlock()
				if !collecting {
					t.Fatal("not collecting a group")
				}
				switch reason {
				case "threshold":
					queue.mu.Lock()
					queue.enqueue(&ingestRequest{enqueued: time.Now()})
					queue.mu.Unlock()
				case "cancel":
					cancel()
				}
				<-done
				want := time.Duration(0)
				if reason == "expire" {
					want = replicaBatchWindow
				}
				if queue.ready != nil || time.Since(start) != want {
					t.Fatalf("handoff %s left a waiter or took %v, want %v", reason, time.Since(start), want)
				}
			})
		})
	}
}
