package main

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/Coff0xc/sahara/internal/canonical"
	"github.com/Coff0xc/sahara/internal/config"
	"github.com/Coff0xc/sahara/internal/model"
	"github.com/Coff0xc/sahara/internal/sensor"
	"github.com/Coff0xc/sahara/internal/sqliteutil"
	"github.com/Coff0xc/sahara/internal/testutil"
)

type productionRecovery struct {
	recoveryTime              time.Duration
	PostReplayReplicaVerified bool    `json:"post_replay_replica_verified"`
	PostReplayVerifyMS        int64   `json:"post_replay_replica_verify_ms"`
	PostReplayEvidence        int     `json:"verified_evidence_after_replay"`
	PostReplayAudit           int     `json:"verified_audit_entries_after_replay"`
	ReadyWhenReplicaMissing   int     `json:"ready_http_status_during_fault"`
	IngestWhenReplicaMissing  int     `json:"ingest_http_status_during_fault"`
	MetricsWhenReplicaMissing int     `json:"metrics_http_status_during_fault"`
	RetryAfter                string  `json:"retry_after,omitempty"`
	InFlight                  int     `json:"in_flight_at_fault"`
	InFlightConfirmed         int     `json:"in_flight_confirmed"`
	HeldMS                    int64   `json:"outage_before_restore_ms"`
	ReplicaWALBytesAtCut      int64   `json:"replica_wal_bytes_at_cut"`
	RestoreMS                 int64   `json:"restore_and_verify_ms"`
	StartMS                   int64   `json:"reattach_and_ready_ms"`
	ReplayMS                  int64   `json:"replay_ms"`
	ReplayPerSecond           float64 `json:"replay_per_second"`
	RTOMS                     int64   `json:"outage_to_reconciled_ms"`
	ActiveRecoveryMS          int64   `json:"restore_started_to_reconciled_ms"`
	Queued                    int     `json:"durably_queued"`
	QueuedAfterRestart        int     `json:"durably_queued_after_restart"`
	Replayed                  int     `json:"replayed"`
	DuplicateReplay           int     `json:"deliberate_duplicate_replays"`
	Acknowledged              int     `json:"confirmed_before_recovery"`
	LostAcknowledged          int     `json:"lost_acknowledged"`
	LostDurable               int     `json:"lost_durable"`
	DuplicateRows             int     `json:"duplicate_rows"`
	Unexpected                int     `json:"unexpected_or_mismatched_rows"`
	VerifiedEvidence          int     `json:"verified_evidence_before_replay"`
	AuditEntries              int     `json:"verified_audit_entries"`
}

func digestEvidence(sealed string) string {
	hashed := sha256.Sum256([]byte(sealed))
	return hex.EncodeToString(hashed[:])
}

func observationLedger(o model.Observation, confirmed bool) (ledgerEntry, error) {
	raw, err := canonical.Marshal(o)
	if err != nil {
		return ledgerEntry{}, err
	}
	return ledgerEntry{evidence: digestEvidence(o.Evidence), fingerprint: digestEvidence(string(raw)), confirmed: confirmed}, nil
}

func (r *productionRig) remember(o model.Observation, confirmed bool) error {
	entry, err := observationLedger(o, confirmed)
	if err != nil {
		return err
	}
	r.ledger[o.EventID.String()] = entry
	return nil
}

func (r *productionRig) collectors(ctx context.Context) ([]*sensor.Runtime, error) {
	var result []*sensor.Runtime
	for _, identity := range r.identities {
		cfg := config.Defaults()
		cfg.StateDir = filepath.Join(r.root, "collector-"+identity.id)
		cfg.ControlURL, cfg.ControlCA = r.url, r.certificate
		cfg.NodeID, cfg.SensorID = identity.id, identity.id+"-http"
		cfg.SensorToken, cfg.EvidenceKey, cfg.PrivacyKey, cfg.PersonaSeed = identity.token, identity.evidence, identity.privacy, identity.persona
		cfg.SpoolLimit = max(10, (r.options.Backlog+1)/2+16)
		runtime, err := sensor.New(ctx, cfg, "outbox.db")
		if err != nil {
			closeCollectors(result)
			return nil, err
		}
		result = append(result, runtime)
	}
	return result, nil
}

func closeCollectors(values []*sensor.Runtime) error {
	var err error
	for _, collector := range values {
		err = errors.Join(err, collector.Close())
	}
	return err
}

type boundaryResult struct {
	observation model.Observation
	status      int
	err         error
}

func (r *productionRig) recover(ctx context.Context) (*productionRecovery, error) {
	result := &productionRecovery{}
	collectors, err := r.collectors(ctx)
	if err != nil {
		return result, err
	}
	defer func() { _ = closeCollectors(collectors) }()
	first := r.identities[0]
	makeObservation := func(identity collectorIdentity) (model.Observation, error) {
		o, err := r.loadObservation(r.sequence, identity, "http")
		r.sequence++
		return o, err
	}

	// The collector will replay this known acknowledgement after restoration.
	// Keeping its original evidence tests end-to-end idempotency.
	marker, err := makeObservation(first)
	if err != nil {
		return result, err
	}
	status, _, err := r.send(ctx, marker, first)
	if err != nil || status != 200 {
		return result, fmt.Errorf("last healthy marker failed: %d %v", status, err)
	}
	if err = r.remember(marker, true); err != nil {
		return result, err
	}
	if err = collectors[0].Outbox.PutVerified(ctx, marker); err != nil {
		return result, err
	}
	result.DuplicateReplay = 1

	// Dispatch requests around the failure boundary. Any uncertain response
	// is replayed with the identical event ID and ciphertext.
	const boundaryCount = 8
	events := make([]model.Observation, boundaryCount)
	for i := range events {
		events[i], err = makeObservation(first)
		if err != nil {
			return result, err
		}
	}
	results := make(chan boundaryResult, boundaryCount)
	started := make(chan struct{}, boundaryCount)
	for _, o := range events {
		go func() {
			started <- struct{}{}
			status, _, err := r.send(ctx, o, first)
			results <- boundaryResult{o, status, err}
		}()
	}
	for range events {
		<-started
	}
	result.InFlight = boundaryCount
	interrupted := time.Now()
	// Open SQLite files cannot in general be renamed on Windows. Exercise
	// the same readiness gate through the test-only private ACL fixture.
	restoreReplica, err := testutil.InterruptReplica(r.replica)
	if err != nil {
		return result, fmt.Errorf("simulate unavailable replica: %w", err)
	}
	beforeReplay := make(map[string]bool)
	for range events {
		boundary := <-results
		id := boundary.observation.EventID.String()
		confirmed := boundary.err == nil && boundary.status == 200
		if confirmed {
			result.InFlightConfirmed++
		} else {
			if boundary.err == nil && boundary.status != 503 {
				return result, fmt.Errorf("unexpected boundary status %d", boundary.status)
			}
			if err = collectors[0].Outbox.PutVerified(ctx, boundary.observation); err != nil {
				return result, err
			}
			// A commit can be durable although the HTTP acknowledgement was lost.
			beforeReplay[id] = true
		}
		if err = r.remember(boundary.observation, confirmed); err != nil {
			return result, err
		}
	}
	result.ReadyWhenReplicaMissing, _, _, err = r.request(ctx, http.MethodGet, "/readyz", "", nil)
	if err != nil || result.ReadyWhenReplicaMissing != 503 {
		return result, fmt.Errorf("lost replica did not block readiness: %d %v", result.ReadyWhenReplicaMissing, err)
	}
	probe, err := makeObservation(first)
	if err != nil {
		return result, err
	}
	result.IngestWhenReplicaMissing, result.RetryAfter, err = r.send(ctx, probe, first)
	if err != nil || result.IngestWhenReplicaMissing != http.StatusServiceUnavailable || result.RetryAfter == "" {
		return result, fmt.Errorf("lost replica did not refuse confirmation with retry guidance: %d %v", result.IngestWhenReplicaMissing, err)
	}
	monitorStatus, _, metrics, err := r.request(ctx, http.MethodGet, "/metrics", r.admin, nil)
	result.MetricsWhenReplicaMissing = monitorStatus
	if err != nil || monitorStatus != 200 || !strings.Contains(string(metrics), "sahara_control_replica_ready 0\n") {
		return result, fmt.Errorf("metrics did not expose replica outage: %d %v", monitorStatus, err)
	}
	if err = collectors[0].Outbox.PutVerified(ctx, probe); err != nil {
		return result, err
	}
	if err = r.remember(probe, false); err != nil {
		return result, err
	}
	// Pace the durable inputs across the outage. A long drill exercises
	// ongoing evidence collection and the aging of the oldest queued item.
	for i := 0; i < r.options.Backlog; i++ {
		offset := time.Duration(i) * r.options.Outage / time.Duration(r.options.Backlog)
		if !waitUntil(ctx, interrupted.Add(offset)) {
			return result, ctx.Err()
		}
		node := i % len(collectors)
		o, err := makeObservation(r.identities[node])
		if err != nil {
			return result, err
		}
		if err = collectors[node].Outbox.PutVerified(ctx, o); err != nil {
			return result, err
		}
		if err = r.remember(o, false); err != nil {
			return result, err
		}
	}
	for _, collector := range collectors {
		count, err := collector.Outbox.Pending(ctx)
		if err != nil {
			return result, err
		}
		result.Queued += count
	}
	if err = closeCollectors(collectors); err != nil {
		return result, err
	}
	collectors = nil
	collectors, err = r.collectors(ctx)
	if err != nil {
		return result, err
	}
	for _, collector := range collectors {
		count, err := collector.Outbox.Pending(ctx)
		if err != nil {
			return result, err
		}
		result.QueuedAfterRestart += count
	}
	if result.Queued != result.QueuedAfterRestart || result.Queued != r.options.Backlog+2+boundaryCount-result.InFlightConfirmed {
		return result, errors.New("collector restart changed durable queue depth")
	}
	if !waitUntil(ctx, interrupted.Add(r.options.Outage)) {
		return result, ctx.Err()
	}
	if err = r.stop(); err != nil {
		return result, err
	}
	// The primary is no longer addressable by the controller. All recovered
	// data comes from the replica file and its WAL left by the killed process.
	if err = os.Rename(r.state, r.state+".lost"); err != nil {
		return result, err
	}
	if info, err := os.Stat(r.replica + "-wal"); err == nil {
		result.ReplicaWALBytesAtCut = info.Size()
	} else if !errors.Is(err, os.ErrNotExist) {
		return result, err
	}
	if err = restoreReplica(); err != nil {
		return result, err
	}
	result.HeldMS = time.Since(interrupted).Milliseconds()
	fmt.Fprintf(os.Stderr, "Recovering from replica with %d persisted deliveries\n", result.QueuedAfterRestart)
	restoreStarted := time.Now()
	restored := filepath.Join(r.root, "restored")
	verified, err := r.restoreAndVerify(ctx, restored)
	if err != nil {
		return result, err
	}
	r.state = restored
	result.VerifiedEvidence, result.AuditEntries = verified.Evidence, verified.Audit
	if err = r.reconcile(ctx, r.state, result, beforeReplay, false); err != nil {
		return result, err
	}
	result.RestoreMS = time.Since(restoreStarted).Milliseconds()

	r.replica = filepath.Join(filepath.Dir(r.replica), "reattached.db")
	readyStarted := time.Now()
	if err = r.start(ctx); err != nil {
		return result, err
	}
	result.StartMS = time.Since(readyStarted).Milliseconds()
	replayStarted := time.Now()
	replay := make(chan error, len(collectors))
	for _, collector := range collectors {
		go func() {
			for {
				old, err := collector.Outbox.Pending(ctx)
				if err != nil || old == 0 {
					replay <- err
					return
				}
				if err = collector.Synchronize(ctx); err != nil {
					replay <- err
					return
				}
				next, err := collector.Outbox.Pending(ctx)
				if err != nil || next >= old {
					replay <- fmt.Errorf("replay did not progress: %d -> %d: %v", old, next, err)
					return
				}
			}
		}()
	}
	var replayErr error
	for range collectors {
		replayErr = errors.Join(replayErr, <-replay)
	}
	if replayErr != nil {
		return result, replayErr
	}
	elapsed := time.Since(replayStarted)
	result.Replayed, result.ReplayMS = result.QueuedAfterRestart, elapsed.Milliseconds()
	result.ReplayPerSecond = float64(result.Replayed) / elapsed.Seconds()
	fmt.Fprintf(os.Stderr, "Replayed %d deliveries\n", result.Replayed)

	resumed, err := makeObservation(first)
	if err != nil {
		return result, err
	}
	status, _, err = r.send(ctx, resumed, first)
	if err != nil || status != 200 {
		return result, fmt.Errorf("first live post-recovery request failed: %d %v", status, err)
	}
	if err = r.remember(resumed, false); err != nil {
		return result, err
	}
	if err = r.reconcile(ctx, r.state, result, nil, true); err != nil {
		return result, err
	}
	reconciled := time.Now()
	result.recoveryTime = reconciled.Sub(interrupted)
	result.RTOMS = result.recoveryTime.Milliseconds()
	result.ActiveRecoveryMS = reconciled.Sub(restoreStarted).Milliseconds()

	// The operational RTO above ends with a live ACK and reconciliation.
	// Prove independently that a second primary loss would retain the replay
	// and that the reattached replica has usable evidence and audit keys.
	if err = r.stop(); err != nil {
		return result, err
	}
	finalStarted := time.Now()
	final := filepath.Join(r.root, "post-replay-restore")
	verified, err = r.restoreAndVerify(ctx, final)
	if err != nil {
		return result, fmt.Errorf("verify reattached replica: %w", err)
	}
	result.PostReplayEvidence, result.PostReplayAudit = verified.Evidence, verified.Audit
	if verified.Evidence != r.options.Sessions+len(r.ledger) || verified.Audit < result.AuditEntries {
		return result, errors.New("reattached replica lacks expected evidence or audit history")
	}
	if err = r.reconcile(ctx, final, result, nil, true); err != nil {
		return result, fmt.Errorf("reconcile reattached replica: %w", err)
	}
	result.PostReplayVerifyMS = time.Since(finalStarted).Milliseconds()
	result.PostReplayReplicaVerified = true
	return result, nil
}

type verifiedRestore struct {
	Retained int  `json:"retained_events"`
	Evidence int  `json:"encrypted_evidence"`
	Audit    int  `json:"audit_entries"`
	AuditKey bool `json:"audit_key_exercised"`
}

func (r *productionRig) restoreAndVerify(ctx context.Context, destination string) (verifiedRestore, error) {
	var verified verifiedRestore
	if _, err := r.runRestoreCommand(ctx, "restore", "--from-replica", "--state-dir", destination, r.replica); err != nil {
		return verified, err
	}
	output, err := r.runRestoreCommand(ctx, "control-recovery-verify", "--database", filepath.Join(destination, "control.db"))
	if err != nil {
		return verified, err
	}
	if err = json.Unmarshal(output, &verified); err != nil || verified.Retained != verified.Evidence ||
		verified.Evidence < r.options.Sessions || verified.Audit < len(r.identities) || !verified.AuditKey {
		return verified, errors.New("restored encrypted evidence and audit coverage did not reconcile")
	}
	return verified, nil
}

func (r *productionRig) runRestoreCommand(ctx context.Context, args ...string) ([]byte, error) {
	command := exec.CommandContext(ctx, r.options.Binary, args...)
	command.Env = r.environment(true)
	command.Dir = r.root
	out, err := command.Output()
	if err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			return nil, fmt.Errorf("%s failed: %w: %s", args[0], err, exit.Stderr)
		}
		return nil, fmt.Errorf("%s: %w", args[0], err)
	}
	return out, nil
}

func (r *productionRig) reconcile(ctx context.Context, state string, out *productionRecovery, beforeReplay map[string]bool, complete bool) error {
	uri, err := sqliteutil.DSN(filepath.Join(state, "control.db"), url.Values{"mode": {"ro"}})
	if err != nil {
		return err
	}
	db, err := sql.Open("sqlite", uri)
	if err != nil {
		return err
	}
	defer db.Close()
	var total, distinct int
	if err = db.QueryRowContext(ctx, "SELECT COUNT(*),COUNT(DISTINCT id) FROM events").Scan(&total, &distinct); err != nil {
		return err
	}
	out.DuplicateRows = total - distinct

	rows, err := db.QueryContext(ctx, `SELECT e.id,COALESCE(v.sealed,''),COALESCE(q.fingerprint,'')
 FROM events e LEFT JOIN event_evidence v ON v.event_id=e.id LEFT JOIN requests q ON q.event_id=e.id
 WHERE e.id NOT LIKE '00000000-0000-4000-8000-%'`)
	if err != nil {
		return err
	}
	defer rows.Close()
	seen := make(map[string]bool, len(r.ledger))
	for rows.Next() {
		var id, sealed, fingerprint string
		if err = rows.Scan(&id, &sealed, &fingerprint); err != nil {
			return err
		}
		planned, present := r.ledger[id]
		if !present || (!complete && !planned.confirmed && !beforeReplay[id]) || fingerprint != planned.fingerprint || digestEvidence(sealed) != planned.evidence {
			out.Unexpected++
			continue
		}
		seen[id] = true
	}
	if err = rows.Err(); err != nil {
		return err
	}
	if err = rows.Close(); err != nil {
		return err
	}
	out.Acknowledged, out.LostAcknowledged, out.LostDurable = 0, 0, 0
	for id, expected := range r.ledger {
		if expected.confirmed {
			out.Acknowledged++
			if !seen[id] {
				out.LostAcknowledged++
			}
		} else if complete && !seen[id] {
			out.LostDurable++
		}
	}
	var seeded int
	if err = db.QueryRowContext(ctx, `SELECT COUNT(*) FROM event_evidence WHERE event_id LIKE '00000000-0000-4000-8000-%'`).Scan(&seeded); err != nil {
		return err
	}
	if seeded != r.options.Sessions || total != seeded+len(seen) || out.LostAcknowledged+out.LostDurable+out.DuplicateRows+out.Unexpected != 0 {
		return fmt.Errorf("reconciliation mismatch: retained=%d seeded=%d expected_seeded=%s lost_confirmed=%d lost_queued=%d duplicates=%d unexpected=%d",
			total, seeded, strconv.Itoa(r.options.Sessions), out.LostAcknowledged, out.LostDurable, out.DuplicateRows, out.Unexpected)
	}
	return nil
}
