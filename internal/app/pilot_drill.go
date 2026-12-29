package app

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/Coff0xc/sahara/internal/backup"
	"github.com/Coff0xc/sahara/internal/control"
	"github.com/Coff0xc/sahara/internal/model"
	"github.com/Coff0xc/sahara/internal/pilot"
	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/store"
)

// A local drill never opens existing sites. Its scope and wire format are
// deliberately different from field observations and reviewer statements.
type localDrill struct {
	Scope           string                `json:"scope"`
	Version         string                `json:"version"`
	Schema          int                   `json:"schema"`
	Candidate       string                `json:"candidate_sha256"`
	Mode            string                `json:"recovery_mode"`
	Workers         int                   `json:"concurrent_writers"`
	Requested       int                   `json:"requested_writes"`
	Conflicts       int                   `json:"write_conflicts"`
	MutexWait       uint64                `json:"writer_wait_ns"`
	WriteNS         int64                 `json:"write_ns"`
	Rate            float64               `json:"writes_per_second"`
	P95             int64                 `json:"write_p95_us"`
	Recovery        pilot.Drill           `json:"drill"`
	Lost            int64                 `json:"acknowledged_loss"`
	Directions      []pilot.BoundaryCheck `json:"policy_isolation"`
	ExpectedRate    int                   `json:"min_writes_per_second"`
	MaxMS           int64                 `json:"max_recovery_ms"`
	Issues          []string              `json:"issues"`
	ReleaseApproved bool                  `json:"release_approved"`
}

func runPilotDrill(ctx context.Context, args []string, out, stderr io.Writer) error {
	flags := flag.NewFlagSet("pilot drill", flag.ContinueOnError)
	flags.SetOutput(stderr)
	d := localDrill{Scope: "synthetic_local_two_control_stores", Version: control.Version, Schema: store.SchemaVersion, Issues: []string{}}
	flags.StringVar(&d.Mode, "mode", "backup", "backup or replica")
	flags.IntVar(&d.Requested, "writes", 64, "total mixed transactions")
	flags.IntVar(&d.Workers, "workers", 4, "concurrent writers")
	flags.IntVar(&d.ExpectedRate, "min-writes-per-second", 0, "minimum sustained write rate, zero omits the gate")
	flags.Int64Var(&d.MaxMS, "max-recovery-ms", 0, "maximum restore and verification time, zero omits the gate")
	if flags.Parse(args) != nil || flags.NArg() != 0 || (d.Mode != "replica" && d.Mode != "backup") || d.Requested < 2 || d.Requested > 10000 || d.Workers < 1 || d.Workers > min(16, d.Requested) || d.ExpectedRate < 0 || d.MaxMS < 0 {
		return errPilotArgs
	}
	path, err := os.Executable()
	if err != nil {
		return err
	}
	var candidate restartPolicy
	if err = candidate.verifyProgram(ctx, path); err != nil {
		return err
	}
	d.Candidate = candidate.programHash
	root, err := privatefile.MkdirTemp("", "sahara-drill-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(root)
	if err = d.measure(ctx, root); err != nil {
		return err
	}
	if err = candidate.verifyProgram(ctx, path); err != nil {
		return err
	}
	if err = json.NewEncoder(out).Encode(d); err != nil {
		return err
	}
	if len(d.Issues) > 0 {
		return errPilotReport
	}
	return nil
}

func (d *localDrill) measure(ctx context.Context, root string) error {
	key := rand.Text() + rand.Text()
	replica := ""
	if d.Mode == "replica" {
		replica = filepath.Join(root, "replica.db")
	}
	primary, err := store.OpenWriter(ctx, filepath.Join(root, "main.db"), key, replica)
	if err != nil {
		return err
	}
	closed := false
	defer func() {
		if !closed {
			primary.Close()
		}
	}()
	peer, err := store.Open(ctx, filepath.Join(root, "independent.db"), rand.Text()+rand.Text())
	if err != nil {
		return err
	}
	defer peer.Close()
	// A distinct node policy in each database must be scoped only there.
	nodes := [2]string{"a", "b"}
	for i, db := range []*store.Store{primary, peer} {
		if err := db.Write(ctx, func(tx *sql.Tx) error {
			_, err := tx.ExecContext(ctx, "INSERT INTO nodes(id,label,token_hash,persona_seed,version,created) VALUES(?,'drill','unused','synthetic',1,?)", nodes[i], model.Epoch(time.Now()))
			return err
		}); err != nil {
			return err
		}
		current, err := db.Policy(ctx, nodes[i])
		if err != nil {
			return err
		}
		_, ok, err := db.ChangePolicy(ctx, model.PolicyChange{ExpectedVersion: current.Version, Mode: "paused", SamplePercent: 100, TTLSeconds: 3600}, nodes[i])
		if err != nil {
			return err
		}
		if !ok {
			return errors.New("synthetic policy setup failed")
		}
	}
	waits := primary.WriteWait()
	latencies := make([]int64, d.Requested)
	failures := make([]error, d.Requested)
	var wg sync.WaitGroup
	began := time.Now()
	for worker := range d.Workers {
		wg.Go(func() {
			for i := worker; i < d.Requested; i += d.Workers {
				if ctx.Err() != nil {
					return
				}
				start := time.Now()
				// One client counter and one durable audit record per
				// transaction. Odd rows additionally write a sensor heartbeat.
				failures[i] = primary.Write(ctx, func(tx *sql.Tx) error {
					if i%2 == 1 {
						if _, e := tx.ExecContext(ctx, "INSERT INTO sensors VALUES(?,?,?)", fmt.Sprintf("drill-%d", i), model.Epoch(time.Now()), i); e != nil {
							return e
						}
					}
					return primary.Audit(ctx, tx, "pilot_drill", map[string]any{"ordinal": i, "writer": worker})
				})
				latencies[i] = time.Since(start).Microseconds()
			}
		})
	}
	wg.Wait()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	d.WriteNS = time.Since(began).Nanoseconds()
	d.MutexWait = primary.WriteWait().MutexNanos - waits.MutexNanos
	for _, failure := range failures {
		if failure == nil {
			d.Recovery.Acknowledged++
			continue
		}
		var coded interface{ Code() int }
		if !errors.As(failure, &coded) || !slices.Contains([]int{5, 6}, coded.Code()&255) {
			return failure
		}
		d.Conflicts++
	}
	d.Rate = float64(d.Recovery.Acknowledged) * 1e9 / float64(d.WriteNS)
	slices.Sort(latencies)
	d.P95 = latencies[(95*d.Requested-1)/100]
	image := filepath.Join(root, "checkpoint.db")
	if replica == "" {
		if err := primary.Backup(ctx, image); err != nil {
			return err
		}
	}
	if err := primary.Close(); err != nil {
		return err
	}
	closed = true
	recovering := time.Now()
	if replica != "" {
		if err := store.MaterializeReplica(ctx, replica, image, key); err != nil {
			return err
		}
	}
	path, err := backup.Restore(ctx, image, filepath.Join(root, "restored"), key)
	if err != nil {
		return err
	}
	restored, err := store.Open(ctx, path, key)
	if err != nil {
		return err
	}
	defer restored.Close()
	ok, err := restored.VerifyAudit(ctx)
	if err != nil {
		return err
	}
	if !ok {
		return pilot.ErrTrust
	}
	recovered := int64(0)
	rows, err := restored.DB.QueryContext(ctx, `SELECT json_extract(detail,'$.ordinal') FROM audit WHERE action='pilot_drill'`)
	if err != nil {
		return err
	}
	seen := map[int]bool{}
	for rows.Next() {
		var i int
		if rows.Scan(&i) != nil || i < 0 || i >= d.Requested || failures[i] != nil || seen[i] {
			rows.Close()
			return pilot.ErrHistory
		}
		seen[i] = true
		recovered++
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return err
	}
	d.Recovery.Recovered = &recovered
	d.Lost = d.Recovery.Acknowledged - recovered
	d.Recovery.RecoveryMS = (time.Since(recovering).Microseconds() + 999) / 1000
	// Roll back an actual transaction and check the new writer is usable.
	cancel := errors.New("intentional rollback")
	err = restored.Write(ctx, func(tx *sql.Tx) error {
		if err := restored.Audit(ctx, tx, "pilot_cancel", nil); err != nil {
			return err
		}
		return cancel
	})
	if !errors.Is(err, cancel) {
		return err
	}
	if err := restored.Write(ctx, func(tx *sql.Tx) error { return restored.Audit(ctx, tx, "pilot_resume", nil) }); err != nil {
		return err
	}
	var discarded, resumed int
	if err := restored.DB.QueryRowContext(ctx, `SELECT sum(action='pilot_cancel'),sum(action='pilot_resume') FROM audit`).Scan(&discarded, &resumed); err != nil {
		return err
	}
	d.Recovery.Rollback = "pass"
	if discarded != 0 || resumed != 1 {
		d.Recovery.Rollback = "fail"
		d.Issues = append(d.Issues, "transaction_rollback")
	}
	for i, db := range []*store.Store{restored, peer} {
		local, scoped, err := db.PolicyWithOverride(ctx, nodes[i])
		if err != nil {
			return err
		}
		if !scoped || local.Mode != "paused" {
			d.Issues = append(d.Issues, "own_policy_missing")
		}
		_, cross, err := db.PolicyWithOverride(ctx, nodes[1-i])
		if err != nil {
			return err
		}
		crossed := int64(0)
		if cross {
			crossed = 1
			d.Issues = append(d.Issues, "cross_store_policy")
		}
		d.Directions = append(d.Directions, pilot.BoundaryCheck{From: 1 - i, To: i, Decisions: 1, Crossed: &crossed})
	}
	if d.Conflicts > 0 {
		d.Issues = append(d.Issues, "write_conflicts")
	}
	if d.Lost > 0 {
		d.Issues = append(d.Issues, "acknowledged_records_lost")
	}
	if d.MaxMS > 0 && d.Recovery.RecoveryMS > d.MaxMS {
		d.Issues = append(d.Issues, "recovery_budget")
	}
	if d.Rate < float64(d.ExpectedRate) {
		d.Issues = append(d.Issues, "write_rate_budget")
	}
	return nil
}
