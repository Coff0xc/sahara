package sensor

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/Coff0xc/sahara/internal/controlclient"
	"github.com/Coff0xc/sahara/internal/evidence"
	"github.com/Coff0xc/sahara/internal/model"
	"github.com/Coff0xc/sahara/internal/swarm"
)

func (v *Runtime) recordSwarmRead(ctx context.Context, peer string, observation model.Observation, summary string, generation int, result swarm.ReadOutcome) (Recording, error) {
	raw := swarm.ReadEvidenceInput(summary, generation, result.Revision)
	sealed, err := evidence.Capture(v.Config.EvidenceKey, peer, observation.Transport, summary, raw, observation.EventID, observation.SensorID, nil)
	if err != nil {
		return NotRecorded, err
	}
	observation.Evidence = sealed
	// Client disconnects cannot cancel local admission or result finalization.
	admission, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Second)
	defer cancel()
	_, status, err := v.deliverWithPut(ctx, admission, observation, func(ctx context.Context, obs model.Observation) error {
		return v.Outbox.PutSwarmRead(ctx, obs, generation, result)
	})
	return status, err
}

func (v *Runtime) readStorageFailure(err error) {
	v.Increment("errors")
	v.Failures.Add(1)
	v.LastError.Store("swarm_read_" + safeError(err))
	slog.Warn("swarm_read_storage_failed", "component", "sensor", "error_class", safeError(err))
}

func (v *Runtime) finishSwarmRead(ctx context.Context, sensor string, generation int, result swarm.ReadOutcome) {
	save, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Second)
	defer cancel()
	if err := v.Outbox.CompleteSwarmRead(save, sensor, generation, result); err != nil {
		v.readStorageFailure(err)
		return
	}
	v.swarm.completeRead(generation, result)
}

// Synchronize holds operation, after the observation replay. Never post an
// unnegotiated batch, a stale generation or a result for a pending observation.
// A rejected payload is bisected to isolate a single missing/conflicting event;
// network, authorization and capacity errors keep the entire unconfirmed tail.
func (v *Runtime) flushReadBatches(ctx context.Context) error {
	v.swarm.mu.Lock()
	generation, enabled := v.swarm.applied.Generation, v.swarm.durableReads
	v.swarm.mu.Unlock()
	if !enabled || !v.reportReadBatches || generation < 1 {
		return nil
	}
	start := time.Now()
	var pending []swarm.ReadBatch
	var replayErr error
	for attempt := 0; attempt < 12 && time.Since(start) < replayStartBudget; attempt++ {
		if len(pending) == 0 {
			batch, err := v.Outbox.NextReadBatch(ctx, v.Config.SensorID, generation, v.now())
			if err != nil || len(batch.Outcomes) == 0 {
				return errors.Join(replayErr, err)
			}
			pending = append(pending, batch)
		}
		batch := pending[len(pending)-1]
		pending = pending[:len(pending)-1]
		body, err := json.Marshal(batch)
		if err != nil {
			return errors.Join(replayErr, err)
		}
		response, err := v.controlRequest(ctx, http.MethodPost, "/internal/v1/swarm/read-results", body)
		if err == nil {
			// Only an explicit zero can acknowledge a completely duplicated
			// batch. Missing or null counts must keep the pending record.
			ack := swarm.ReadAcknowledgement{Added: -1}
			if json.Unmarshal(response, &ack) != nil || !ack.Matches(batch) {
				// A generic success, partial response or stale batch reply must not
				// remove anything. The same payload can be resubmitted safely.
				err = errors.New("incomplete swarm read acknowledgement")
			}
		}
		var retryAt time.Time
		if err != nil {
			v.replayFailures.Add(1)
			replayErr = errors.Join(replayErr, err)
			var status *controlclient.StatusError
			if !errors.As(err, &status) {
				return replayErr
			}
			switch status.Status {
			case http.StatusConflict, http.StatusBadRequest, http.StatusUnprocessableEntity, http.StatusRequestEntityTooLarge:
				if n := len(batch.Outcomes); n > 1 {
					left, right := batch, batch
					left.Outcomes, right.Outcomes = batch.Outcomes[:n/2], batch.Outcomes[n/2:]
					pending = append(pending, right, left)
					continue
				}
				retryAt = v.now().Add(payloadRetryDelay)
			default:
				return replayErr
			}
		}
		if err := v.Outbox.ResolveReadBatch(ctx, batch, retryAt); err != nil {
			return errors.Join(replayErr, err)
		}
	}
	return replayErr
}
