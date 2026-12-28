package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"

	"github.com/Coff0xc/sahara/internal/privatefile"
)

type productionOptions struct {
	Binary, PrimaryRoot, ReplicaRoot                 string
	Sessions, SteadyEPS, BurstEPS, Workers, Backlog  int
	Phase, Outage, MaxRTO, MaxSteadyP99, MaxBurstP99 time.Duration
	MinSteadyEPS                                     float64
	LoadOnly, RequireDevices, MeasureBurst           bool
}

func productionFlags() *productionOptions {
	o := &productionOptions{}
	flag.StringVar(&o.Binary, "production-binary", "", "use this built Sahara CLI in the protected TLS load and recovery drill")
	flag.BoolVar(&o.LoadOnly, "production-load-only", false, "measure traffic without injecting outages")
	flag.BoolVar(&o.MeasureBurst, "production-measure-burst", false, "allow burst queue drops and retryable refusals for capacity exploration only (never marks passed)")
	flag.BoolVar(&o.RequireDevices, "require-distinct-devices", false, "require disjoint Linux backing block devices for the two volume roots")
	flag.StringVar(&o.PrimaryRoot, "primary-root", "", "existing directory for the temporary primary and collector fixture")
	flag.StringVar(&o.ReplicaRoot, "replica-root", "", "existing directory for temporary replicas (use an independent volume for site acceptance)")
	flag.IntVar(&o.Sessions, "production-sessions", 100000, "seed sessions with authenticated encrypted evidence before load")
	flag.IntVar(&o.SteadyEPS, "steady-eps", 50, "arrivals per second during each steady phase")
	flag.IntVar(&o.BurstEPS, "burst-eps", 175, "arrivals per second during the burst phase")
	flag.IntVar(&o.Workers, "production-workers", 24, "maximum concurrent observation requests")
	flag.IntVar(&o.Backlog, "production-backlog", 10000, "total records durably queued across two collectors during the outage")
	flag.DurationVar(&o.Phase, "production-phase", 30*time.Second, "duration of each steady and burst phase")
	flag.DurationVar(&o.Outage, "production-outage", 30*time.Second, "minimum time before recovery after replica path loss")
	flag.DurationVar(&o.MaxRTO, "max-recovery-time", 0, "optional maximum outage-to-reconciled time")
	flag.DurationVar(&o.MaxBurstP99, "max-burst-p99", 0, "require every burst arrival and bound scheduled-to-confirmed p99")
	flag.DurationVar(&o.MaxSteadyP99, "max-steady-p99", 0, "optional maximum scheduled-to-confirmed p99 in either steady phase")
	flag.Float64Var(&o.MinSteadyEPS, "min-steady-eps", 0, "optional minimum confirmed throughput in either steady phase")
	return o
}

func (o *productionOptions) validate() error {
	if o.MeasureBurst && o.MaxBurstP99 != 0 {
		return errors.New("burst exploration cannot enforce -max-burst-p99")
	}
	if o.RequireDevices && (o.PrimaryRoot == "" || o.ReplicaRoot == "") {
		return errors.New("device verification requires explicit primary and replica roots")
	}
	if o.Sessions < 10 || o.Sessions > 200000 || o.Workers < 1 || o.Workers > 128 || o.Backlog < 20 || o.Backlog > 100000 ||
		o.SteadyEPS < 1 || o.BurstEPS < o.SteadyEPS || o.BurstEPS > 2000 || o.Phase < time.Second || o.Phase > 5*time.Minute ||
		o.Outage < 0 || o.Outage > time.Hour || o.MaxRTO < 0 || (o.LoadOnly && o.MaxRTO != 0) || o.MaxBurstP99 < 0 || o.MaxSteadyP99 < 0 || !(o.MinSteadyEPS >= 0 && o.MinSteadyEPS <= float64(o.SteadyEPS)) {
		return errors.New("invalid production fixture settings")
	}
	return nil
}

type productionReport struct {
	Scope           string              `json:"scope"`
	FaultMode       string              `json:"replica_fault_mode,omitempty"`
	MeasureBurst    bool                `json:"measurement_only"`
	PhaseSeconds    float64             `json:"phase_seconds"`
	Workers         int                 `json:"workers"`
	Backlog         int                 `json:"backlog"`
	OutageSeconds   float64             `json:"outage_seconds"`
	MaxBurstP99MS   float64             `json:"max_burst_p99_ms"`
	MaxSteadyP99MS  float64             `json:"max_steady_p99_ms"`
	MinSteadyEPS    float64             `json:"min_steady_eps"`
	MaxRTOMS        float64             `json:"max_recovery_time_ms"`
	Binary          string              `json:"binary"`
	BinarySHA256    string              `json:"binary_sha256"`
	GoVersion       string              `json:"go_version"`
	GoMaxProcs      int                 `json:"gomaxprocs"`
	SeparateRoots   bool                `json:"separate_root_directories"`
	VerifiedDevices bool                `json:"disjoint_block_devices_verified"`
	SeedSessions    int                 `json:"seed_sessions"`
	SeedEvidence    int                 `json:"seed_encrypted_evidence"`
	StartupMS       int64               `json:"startup_ms"`
	Phases          []productionPhase   `json:"phases"`
	Recovery        *productionRecovery `json:"recovery,omitempty"`
	Passed          bool                `json:"passed"`
	Failure         string              `json:"failure,omitempty"`
}

func runProduction(o productionOptions) (r productionReport, err error) {
	r.GoVersion, r.GoMaxProcs = runtime.Version(), runtime.GOMAXPROCS(0)
	defer func() {
		if err != nil {
			r.Failure = err.Error()
		}
	}()
	if err = o.validate(); err != nil {
		return r, err
	}
	r.Scope = "loopback_tls_load_only"
	if !o.LoadOnly {
		r.Scope = "loopback_tls_simulated_replica_loss"
		r.FaultMode = "path_renamed"
		if runtime.GOOS == "windows" {
			r.FaultMode = "private_acl_check_failed"
		}
		r.Backlog, r.OutageSeconds = o.Backlog, o.Outage.Seconds()
	}
	r.MeasureBurst, r.PhaseSeconds, r.Workers = o.MeasureBurst, o.Phase.Seconds(), o.Workers
	r.MaxBurstP99MS = float64(o.MaxBurstP99) / float64(time.Millisecond)
	r.MaxSteadyP99MS = float64(o.MaxSteadyP99) / float64(time.Millisecond)
	r.MinSteadyEPS, r.MaxRTOMS = o.MinSteadyEPS, float64(o.MaxRTO)/float64(time.Millisecond)
	absolute, err := filepath.Abs(o.Binary)
	if err != nil {
		return r, err
	}
	o.Binary = absolute
	r.BinarySHA256, err = digestFile(absolute)
	if err != nil {
		return r, err
	}
	signalContext, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	ctx, cancel := context.WithTimeout(signalContext, o.Outage+3*o.Phase+15*time.Minute)
	defer cancel()
	stamp, err := exec.CommandContext(ctx, o.Binary, "version").Output()
	if err != nil {
		return r, fmt.Errorf("inspect release executable: %w", err)
	}
	r.Binary = strings.TrimSpace(string(stamp))
	primary, err := makeFixtureDir(o.PrimaryRoot, "sahara-primary-")
	if err != nil {
		return r, err
	}
	defer os.RemoveAll(primary)
	replicaRoot := o.ReplicaRoot
	if replicaRoot == "" {
		replicaRoot = filepath.Dir(primary)
	}
	replica, err := makeFixtureDir(replicaRoot, "sahara-replica-")
	if err != nil {
		return r, err
	}
	defer os.RemoveAll(replica)
	primaryParent, err := os.Stat(filepath.Dir(primary))
	if err != nil {
		return r, err
	}
	replicaParent, err := os.Stat(filepath.Dir(replica))
	if err != nil {
		return r, err
	}
	r.SeparateRoots = !os.SameFile(primaryParent, replicaParent)
	if o.RequireDevices {
		if err = requireSeparateDevices(primary, replica); err != nil {
			return r, err
		}
		r.VerifiedDevices = true
	}
	rig, err := makeProductionRig(ctx, o, primary, replica)
	if err != nil {
		return r, fmt.Errorf("initialize load fixture: %w", err)
	}
	r.SeedSessions, r.SeedEvidence = o.Sessions, o.Sessions
	fmt.Fprintf(os.Stderr, "Seeded %d sessions with encrypted evidence\n", o.Sessions)
	defer rig.close()
	started := time.Now()
	if err = rig.start(ctx); err != nil {
		return r, err
	}
	r.StartupMS = time.Since(started).Milliseconds()

	for _, phase := range []struct {
		name string
		rate int
	}{
		{"steady", o.SteadyEPS}, {"burst", o.BurstEPS}, {"after_burst", o.SteadyEPS},
	} {
		result, runErr := rig.load(ctx, phase.name, phase.rate)
		r.Phases = append(r.Phases, result)
		fmt.Fprintf(os.Stderr, "%s confirmed %d of %d arrivals\n", phase.name, result.Confirmed, result.Offered)
		if runErr != nil {
			return r, runErr
		}
	}
	if o.LoadOnly {
		if err = rig.reconcile(ctx, rig.state, &productionRecovery{}, nil, true); err != nil {
			return r, err
		}
	} else {
		r.Recovery, err = rig.recover(ctx)
		if err != nil {
			return r, err
		}
	}
	err = r.evaluate(o)
	return r, err
}

func (r *productionReport) evaluate(o productionOptions) error {
	r.Passed = false
	for _, phase := range r.Phases {
		budget, minimum := o.MaxSteadyP99, o.MinSteadyEPS
		if phase.Name == "burst" {
			budget, minimum = o.MaxBurstP99, 0
		}
		if err := phase.checkBudget(minimum, budget, o.MeasureBurst && phase.Name == "burst"); err != nil {
			return err
		}
	}
	if !o.LoadOnly {
		if r.Recovery == nil || !r.Recovery.PostReplayReplicaVerified {
			return errors.New("replayed deliveries were not verified on the reattached replica")
		}
		if o.MaxRTO > 0 && r.Recovery.recoveryTime > o.MaxRTO {
			return errors.New("recovery missed its configured time budget")
		}
	}
	r.Passed = !o.MeasureBurst
	return nil
}

func makeFixtureDir(root, prefix string) (string, error) {
	if root == "" {
		root = os.TempDir()
	}
	root, err := filepath.Abs(root)
	if err != nil {
		return "", err
	}
	return privatefile.MkdirTemp(root, prefix)
}

func digestFile(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	sum := sha256.New()
	if _, err = io.Copy(sum, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(sum.Sum(nil)), nil
}

func jsonResult(v any) error {
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}

func reserveLoopback() (string, error) {
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return "", err
	}
	address := listener.Addr().String()
	return address, listener.Close()
}

func (phase productionPhase) checkBudget(minimum float64, budget time.Duration, measureBurst bool) error {
	for _, endpoint := range []string{"metrics", "overview", "workflow"} {
		reading := phase.Reads[endpoint]
		if reading.Errors > 0 || reading.Latency.N == 0 {
			return fmt.Errorf("%s phase had failed or missing %s reads", phase.Name, endpoint)
		}
	}
	if checkpoint := phase.Reads["metrics"].Checkpoint; checkpoint == nil || checkpoint.Errors != 0 {
		return fmt.Errorf("%s phase had missing or failed checkpoints", phase.Name)
	}
	if phase.Offered < 1 || phase.Confirmed+phase.ClientDropped+phase.Retryable != phase.Offered || phase.Failed != 0 ||
		phase.EndToEnd.N != phase.Confirmed || phase.OnWire.N != phase.Confirmed || phase.QueueWait.N != phase.Offered-phase.ClientDropped ||
		phase.Rejected.N != phase.Retryable || (!measureBurst && phase.Confirmed != phase.Offered) {
		return fmt.Errorf("%s phase did not confirm every arrival", phase.Name)
	}
	if phase.Throughput < minimum || (budget > 0 && phase.EndToEnd.P99 > float64(budget)/float64(time.Millisecond)) {
		return fmt.Errorf("%s phase missed its configured service budget", phase.Name)
	}
	return nil
}
