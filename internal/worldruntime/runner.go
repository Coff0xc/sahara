package worldruntime

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"slices"
	"strings"
	"time"

	"github.com/Coff0xc/sahara/internal/canonical"
	"github.com/Coff0xc/sahara/internal/world"
)

const (
	PollInterval   = 300 * time.Millisecond
	HealthInterval = 2 * time.Second
	FreshnessLimit = 8 * time.Second
	operationLimit = 4 * time.Second
)

var errCleanupUnverified = errors.New("local application cleanup could not be confirmed")

type Supervisor struct {
	Root           string
	Store          *Store
	Registry       Registry
	CheckOwnership func() error
	Epoch          int64
}

type applicationRun struct {
	entry      Instance
	generation int64
	app        Application
	server     *world.LedgerHTTPServer
	credential world.LedgerCredential
	proof      world.LedgerVerification
	ctx        context.Context
	cancel     context.CancelFunc
	done       chan struct{}
	serveErr   error
	nextProbe  time.Time
	wasReady   bool
	closed     bool
	finalProof *world.LedgerVerification
	closeErr   error
}

func (run *applicationRun) stop() error {
	if run.closed {
		return run.closeErr
	}
	run.cancel()
	run.server.Close()
	select {
	case <-run.done:
	case <-time.After(6 * time.Second):
		return errors.New("local application listener did not exit")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()
	var err error
	if err = run.server.AwaitClosedHandlers(ctx); err == nil && run.wasReady {
		var final world.LedgerVerification
		final, err = run.app.VerifyAuditor(ctx, run.credential)
		if err == nil && (!matchesProof(run.entry, final) || final.Revision < run.proof.Revision || final.Revision == run.proof.Revision && final != run.proof) {
			err = ErrWorldRollback
		}
		if err == nil && final.Revision > run.proof.Revision {
			err = run.app.VerifyPrefix(ctx, run.credential, run.proof)
		}
		if err == nil {
			run.finalProof = &final
		}
	}
	run.closed, run.closeErr = true, errors.Join(err, run.serveErr, run.app.Close())
	return run.closeErr
}

func probeApplication(ctx context.Context, client *http.Client, row Instance, address string, credential world.LedgerCredential, previous world.LedgerVerification) (world.LedgerVerification, error) {
	var proof world.LedgerVerification
	endpoint, err := netip.ParseAddrPort(address)
	if err != nil || endpoint.Addr() != netip.MustParseAddr("127.0.0.1") || endpoint.Port() == 0 {
		return proof, errors.New("runtime application did not bind the required loopback endpoint")
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+endpoint.String()+"/v1/verify", nil)
	if err != nil {
		return proof, err
	}
	request.Header.Set("X-World-Actor", credential.Actor)
	request.Header.Set("Authorization", "Bearer "+credential.Token)
	response, err := client.Do(request)
	if err != nil {
		return proof, errors.New("actual domain HTTP verification unavailable")
	}
	defer response.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(response.Body, MaxPlanBytes+1))
	if err != nil || response.StatusCode != http.StatusOK || len(raw) > MaxPlanBytes || strictJSON(raw, &proof) != nil || !matchesProof(row, proof) {
		return world.LedgerVerification{}, errors.New("actual domain HTTP proof is invalid or regressed")
	}
	if proof.Revision < previous.Revision || proof.Revision == previous.Revision && proof != previous {
		return world.LedgerVerification{}, ErrWorldRollback
	}
	if proof.Revision > previous.Revision {
		if err := verifyPrefix(ctx, client, address, credential, previous); err != nil {
			return world.LedgerVerification{}, err
		}
	}
	return proof, nil
}

// A later proof must actually include the last independently observed state
// in its verified history. A higher revision alone cannot authorize a branch
// made from an older backup. The HTTP Verify endpoint independently rebuilds
// the whole domain before this narrow historical proof is checked.
func verifyPrefix(ctx context.Context, client *http.Client, address string, credential world.LedgerCredential, previous world.LedgerVerification) error {
	after := max(0, previous.Revision-1)
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, fmt.Sprintf("http://%s/v1/history?after=%d&limit=1", address, after), nil)
	if err != nil {
		return err
	}
	request.Header.Set("X-World-Actor", credential.Actor)
	request.Header.Set("Authorization", "Bearer "+credential.Token)
	response, err := client.Do(request)
	if err != nil {
		return errors.New("actual domain history prefix unavailable")
	}
	defer response.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(response.Body, MaxPlanBytes+1))
	if err != nil || response.StatusCode != http.StatusOK || len(raw) > MaxPlanBytes {
		return errors.New("actual domain history prefix unavailable")
	}
	return VerifyHistoryPrefix(previous, raw)
}

// VerifyHistoryPrefix checks a single actual domain history receipt, whether
// read through HTTP or directly from a drained domain authority.
func VerifyHistoryPrefix(previous world.LedgerVerification, raw []byte) error {
	var events []struct {
		WorldID        string `json:"world_id"`
		Sequence       int64  `json:"sequence"`
		BeforeSHA256   string `json:"before_sha256"`
		AfterSHA256    string `json:"after_sha256"`
		PreviousSHA256 string `json:"previous_sha256"`
		SHA256         string `json:"sha256"`
	}
	if canonical.ValidateUniqueJSONKeys(raw) != nil || json.Unmarshal(raw, &events) != nil || len(events) != 1 || events[0].WorldID != previous.WorldID {
		return errors.New("actual domain history prefix unavailable")
	}
	event := events[0]
	if previous.Revision == 0 {
		if event.Sequence != 1 || event.BeforeSHA256 != previous.StateSHA256 || event.PreviousSHA256 != previous.HeadSHA256 {
			return ErrWorldRollback
		}
	} else if event.Sequence != previous.Revision || event.AfterSHA256 != previous.StateSHA256 || event.SHA256 != previous.HeadSHA256 {
		return ErrWorldRollback
	}
	return nil
}

func (supervisor Supervisor) start(ctx context.Context, client *http.Client, epoch int64, plan Plan, row Instance) (*applicationRun, error) {
	leaseCtx, cancel := context.WithDeadline(ctx, time.Unix(plan.ExpiresUnix, 0))
	openCtx, openCancel := context.WithTimeout(leaseCtx, operationLimit)
	app, credential, proof, err := supervisor.Registry.OpenInstance(openCtx, supervisor.Root, row)
	openCancel()
	if err != nil {
		cancel()
		return nil, err
	}
	watermark, err := supervisor.Store.Watermark(leaseCtx, row.ID)
	if err != nil {
		cancel()
		return nil, errors.Join(err, app.Close())
	}
	if watermark != nil && (proof.Revision < watermark.Revision || proof.Revision == watermark.Revision && proof != *watermark) {
		cancel()
		return nil, errors.Join(ErrWorldRollback, app.Close())
	}
	server, err := app.Listen("127.0.0.1:0")
	if err != nil {
		cancel()
		_ = app.Close()
		return nil, errors.New("runtime could not bind local domain listener")
	}
	if err := server.SetAdmissionGuard(func(request context.Context, method, path string) error {
		if leaseCtx.Err() != nil {
			return ErrPlanConflict
		}
		if err := supervisor.CheckOwnership(); err != nil {
			return err
		}
		return supervisor.Store.Admit(request, epoch, plan.Generation, row.ID, method == http.MethodGet && (path == "/v1/verify" || path == "/v1/history"), time.Now())
	}); err != nil {
		cancel()
		server.Close()
		return nil, errors.Join(err, app.Close())
	}
	run := &applicationRun{entry: row, generation: plan.Generation, app: app, server: server, credential: credential, proof: proof, ctx: leaseCtx, cancel: cancel, done: make(chan struct{})}
	if watermark != nil {
		run.proof = *watermark
	}
	go func() {
		defer close(run.done)
		run.serveErr = server.Serve(leaseCtx)
	}()
	if err := run.probe(client); err != nil {
		if closeErr := run.stop(); closeErr != nil {
			return nil, errors.Join(err, errCleanupUnverified, closeErr)
		}
		return nil, err
	}
	return run, nil
}

func (run *applicationRun) probe(client *http.Client) error {
	if run.ctx.Err() != nil {
		return errors.New("runtime application lease or controller ended")
	}
	select {
	case <-run.done:
		return errors.New("runtime application listener exited")
	default:
	}
	ctx, cancel := context.WithTimeout(run.ctx, operationLimit)
	defer cancel()
	proof, err := probeApplication(ctx, client, run.entry, run.server.Address(), run.credential, run.proof)
	if err != nil {
		return err
	}
	run.proof, run.nextProbe = proof, time.Now().Add(HealthInterval)
	return nil
}

func recordInstance(ctx context.Context, store *Store, epoch, generation int64, row Instance, phase, reason string, run *applicationRun) error {
	observation := Observation{InstanceID: row.ID, ResourceID: row.ResourceID, WorldID: row.WorldID, GenesisSHA256: row.GenesisSHA256,
		Generation: generation, Epoch: epoch, Phase: phase, Reason: reason, ObservedAtMS: time.Now().UnixMilli()}
	if run != nil && phase == "ready" {
		proof := run.proof
		observation.Address, observation.Verification = run.server.Address(), &proof
	} else if run != nil && phase == "stopped" {
		observation.Verification = run.finalProof
	}
	return store.Record(ctx, observation)
}

// Run holds only caller-owned, in-process local listeners. The caller must
// hold an exclusive OS controller lock for the entire invocation. A new epoch
// additionally fences every durable observation after a controller restart.
func (supervisor Supervisor) Run(ctx context.Context) (returnErr error) {
	if supervisor.Store == nil || supervisor.Registry.Open == nil || supervisor.CheckOwnership == nil || supervisor.Epoch < 1 {
		return ErrRuntime
	}
	if err := supervisor.CheckOwnership(); err != nil {
		return err
	}
	epoch := supervisor.Epoch
	if current, err := supervisor.Store.ControllerEpoch(ctx); err != nil || current != epoch {
		return errors.Join(ErrControllerFenced, err)
	}
	client := &http.Client{Transport: &http.Transport{DisableKeepAlives: true}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }, Timeout: operationLimit}
	defer client.CloseIdleConnections()
	active := map[string]*applicationRun{}
	retry := map[string]time.Time{}
	var generation int64
	defer func() {
		// Stop only listeners actually owned by this process. Persist the
		// verified exit after cancellation with an independent bounded context.
		cleanup, cancel := context.WithTimeout(context.Background(), 12*time.Second)
		defer cancel()
		for _, run := range active {
			if err := run.stop(); err != nil {
				returnErr = errors.Join(returnErr, err)
				continue
			}
			current, err := supervisor.Store.CurrentPlan(cleanup)
			if err != nil || current == nil {
				returnErr = errors.Join(returnErr, err)
				continue
			}
			if err := recordInstance(cleanup, supervisor.Store, epoch, current.Plan.Generation, run.entry, "stopped", "controller-exit", run); err != nil {
				returnErr = errors.Join(returnErr, err)
			}
		}
	}()
	ticker := time.NewTicker(PollInterval)
	defer ticker.Stop()
	for {
		if ctx.Err() != nil {
			return nil
		}
		if err := supervisor.CheckOwnership(); err != nil {
			return err
		}
		currentEpoch, err := supervisor.Store.ControllerEpoch(ctx)
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return err
		}
		if currentEpoch != epoch {
			return ErrControllerFenced
		}
		prepared, err := supervisor.Store.CurrentPlan(ctx)
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return err
		}
		if prepared != nil {
			plan := prepared.Plan
			if generation != plan.Generation {
				generation = plan.Generation
				clear(retry)
			}
			if err := supervisor.reconcile(ctx, client, epoch, plan, active, retry); err != nil && (!errors.Is(err, ErrPlanConflict) || errors.Is(err, errCleanupUnverified)) {
				if ctx.Err() != nil {
					return nil
				}
				return err
			}
		}
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
		}
	}
}

func (supervisor Supervisor) reconcile(ctx context.Context, client *http.Client, epoch int64, plan Plan, active map[string]*applicationRun, retry map[string]time.Time) error {
	now := time.Now()
	valid := supervisor.Registry.Validate(plan, now) == nil
	selected := map[string]bool{}
	if valid {
		selected = Selection(plan)
	}
	for id, run := range active {
		if !selected[id] || run.generation != plan.Generation {
			if err := run.stop(); err != nil {
				return err
			}
			delete(active, id)
			reason := "desired-change"
			if run.generation != plan.Generation {
				reason = "generation-replaced"
			}
			if err := recordInstance(ctx, supervisor.Store, epoch, plan.Generation, run.entry, "stopped", reason, run); err != nil {
				return err
			}
		}
	}
	// Prioritized start order is deterministic. All unselected or expired
	// desired entries have explicit observed outcomes rather than fake health.
	rows := slices.Clone(plan.Instances)
	slices.SortFunc(rows, func(a, b Instance) int {
		if a.Priority != b.Priority {
			return b.Priority - a.Priority
		}
		return strings.Compare(a.ID, b.ID)
	})
	for _, row := range rows {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if !selected[row.ID] {
			phase, reason := "stopped", "desired-stopped"
			if row.Desired == "running" {
				switch {
				case plan.ExpiresUnix <= now.Unix():
					phase, reason = "lease_expired", "authorization-expired"
				case !valid:
					phase, reason = "failed", "plan-pin-invalid"
				default:
					phase, reason = "waiting_capacity", "slot-budget"
				}
			}
			if err := recordInstance(ctx, supervisor.Store, epoch, plan.Generation, row, phase, reason, nil); err != nil {
				return err
			}
			continue
		}
		if run := active[row.ID]; run != nil {
			if now.Before(run.nextProbe) && run.ctx.Err() == nil {
				select {
				case <-run.done:
				default:
					continue
				}
			}
			probeErr := run.probe(client)
			if probeErr == nil {
				if err := recordInstance(ctx, supervisor.Store, epoch, plan.Generation, row, "ready", "actual-verified", run); err != nil {
					return err
				}
				continue
			}
			if err := run.stop(); err != nil {
				return err
			}
			if err := recordInstance(ctx, supervisor.Store, epoch, plan.Generation, row, "stopped", "health-stop", run); err != nil {
				return err
			}
			delete(active, row.ID)
			retry[row.ID] = time.Now().Add(HealthInterval)
			reason := "health-unverified"
			if errors.Is(probeErr, ErrWorldRollback) {
				reason = "world-proof-rollback"
			}
			if err := recordInstance(ctx, supervisor.Store, epoch, plan.Generation, row, "failed", reason, nil); err != nil {
				return err
			}
			continue
		}
		if time.Now().Before(retry[row.ID]) {
			continue
		}
		if err := recordInstance(ctx, supervisor.Store, epoch, plan.Generation, row, "starting", "start-authorized", nil); err != nil {
			return err
		}
		run, err := supervisor.start(ctx, client, epoch, plan, row)
		if err != nil {
			if errors.Is(err, errCleanupUnverified) {
				return err
			}
			retry[row.ID] = time.Now().Add(HealthInterval)
			reason := "start-unverified"
			if errors.Is(err, ErrWorldRollback) {
				reason = "world-proof-rollback"
			}
			if err := recordInstance(ctx, supervisor.Store, epoch, plan.Generation, row, "failed", reason, nil); err != nil {
				return err
			}
			continue
		}
		active[row.ID] = run
		if err := recordInstance(ctx, supervisor.Store, epoch, plan.Generation, row, "ready", "actual-verified", run); err != nil {
			// A concurrent plan replacement fences this observation. Do not
			// leave its newly created listener running under a stale plan.
			if closeErr := run.stop(); closeErr != nil {
				return errors.Join(err, errCleanupUnverified, closeErr)
			}
			delete(active, row.ID)
			return err
		}
		run.wasReady = true
	}
	return nil
}

type InstanceStatus struct {
	Desired      Instance     `json:"desired"`
	Effective    string       `json:"effective_status"`
	Reason       string       `json:"effective_reason"`
	LastObserved *Observation `json:"last_observed,omitempty"`
}

type RuntimeStatus struct {
	Registry       Status           `json:"registry"`
	ControllerHeld bool             `json:"controller_lock_held"`
	Instances      []InstanceStatus `json:"instances"`
}

func Describe(status Status, owned bool, now time.Time) RuntimeStatus {
	result := RuntimeStatus{Registry: status, ControllerHeld: owned, Instances: []InstanceStatus{}}
	if status.Plan == nil {
		return result
	}
	plan := status.Plan.Plan
	selected := Selection(plan)
	for _, row := range plan.Instances {
		entry := InstanceStatus{Desired: row, Effective: "unobserved", Reason: "no-observation"}
		if index := slices.IndexFunc(status.LastObserved, func(observation Observation) bool { return observation.InstanceID == row.ID }); index >= 0 {
			last := status.LastObserved[index]
			entry.LastObserved = &last
			live := last.Phase == "ready" || last.Phase == "starting" || last.Phase == "waiting_capacity"
			switch {
			case last.Generation != plan.Generation:
				entry.Reason = "plan-changed"
			case last.Epoch != status.Epoch:
				entry.Reason = "controller-changed"
			case row.ResourceID != last.ResourceID || row.WorldID != last.WorldID || row.GenesisSHA256 != last.GenesisSHA256:
				entry.Reason = "identity-mismatch"
			case now.UnixMilli() < last.ObservedAtMS:
				entry.Reason = "future-observation"
			case live && plan.ExpiresUnix <= now.Unix():
				entry.Effective, entry.Reason = "lease_expired", "authorization-expired"
			case live && !owned:
				entry.Reason = "controller-absent"
			case live && now.Sub(time.UnixMilli(last.ObservedAtMS)) > FreshnessLimit:
				entry.Reason = "stale-observation"
			case live && (row.Desired != "running" || selected[row.ID] == (last.Phase == "waiting_capacity")):
				entry.Reason = "selection-mismatch"
			default:
				entry.Effective, entry.Reason = last.Phase, last.Reason
			}
		}
		result.Instances = append(result.Instances, entry)
	}
	return result
}
