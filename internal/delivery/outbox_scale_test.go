package delivery

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/fernet"
	"github.com/google/uuid"
)

// TestOutboxTenThousandEventsSurviveRestartAndDrain verifies the durable queue
// at the planned synthetic-event scale. It does not represent a full network
// outage, HTTP/SSH response, or end-to-end hub acceptance test.
func TestOutboxTenThousandEventsSurviveRestartAndDrain(t *testing.T) {
	const capacity = 10_000
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "outbox.db")
	outbox, err := OpenOutbox(ctx, path, capacity)
	if err != nil {
		t.Fatal(err)
	}
	want := make([]uuid.UUID, capacity)
	for index := 0; index < capacity; index++ {
		observation := testObservation(index)
		observation.EventID = uuid.NewSHA1(uuid.NameSpaceOID, []byte(fmt.Sprintf("sahara-scale-%d", index)))
		want[index] = observation.EventID
		if err := outbox.Put(ctx, observation); err != nil {
			t.Fatalf("put event %d: %v", index, err)
		}
		if index%1000 == 0 {
			if err := outbox.Put(ctx, observation); err != nil {
				t.Fatalf("idempotent retry %d: %v", index, err)
			}
		}
	}
	count, err := outbox.Pending(ctx)
	if err != nil || count != capacity {
		t.Fatalf("queue count after idempotent retries: got=%d err=%v", count, err)
	}
	if err := outbox.Put(ctx, testObservation(capacity)); !errors.Is(err, ErrQueueFull) {
		t.Fatalf("capacity outcome: %v", err)
	}
	key, err := fernet.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	archiveRoot := t.TempDir()
	manifest, err := outbox.Archive(
		ctx, filepath.Join(archiveRoot, "archive"), filepath.Join(archiveRoot, "checkpoint.json"), key, 64<<10,
	)
	if err != nil || manifest.RecordCount != capacity || manifest.SegmentCount < 2 {
		t.Fatalf("streamed archive at 10,000-record scale: records=%d segments=%d err=%v", manifest.RecordCount, manifest.SegmentCount, err)
	}
	if err := outbox.Close(); err != nil {
		t.Fatal(err)
	}

	outbox, err = OpenOutbox(ctx, path, capacity)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = outbox.Close() }()
	seen := make(map[uuid.UUID]struct{}, capacity)
	now := time.Now().Add(time.Hour)
	for index := 0; index < capacity; index++ {
		observation, found, err := outbox.Next(ctx, OrdinaryLane, now)
		if err != nil || !found {
			t.Fatalf("read event %d: found=%v err=%v", index, found, err)
		}
		if _, duplicate := seen[observation.EventID]; duplicate {
			t.Fatalf("duplicate event after restart: %s", observation.EventID)
		}
		seen[observation.EventID] = struct{}{}
		if err := outbox.Remove(ctx, observation.EventID.String()); err != nil {
			t.Fatalf("remove event %d: %v", index, err)
		}
	}
	if len(seen) != capacity {
		t.Fatalf("replayed IDs: got=%d want=%d", len(seen), capacity)
	}
	for _, id := range want {
		if _, ok := seen[id]; !ok {
			t.Fatalf("event missing after restart: %s", id)
		}
	}
	if pending, err := outbox.Pending(ctx); err != nil || pending != 0 {
		t.Fatalf("queue did not drain: pending=%d err=%v", pending, err)
	}
}
