package app

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/Coff0xc/sahara/internal/config"
	"github.com/Coff0xc/sahara/internal/control"
	"github.com/Coff0xc/sahara/internal/pilot"
	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/storage"
	"github.com/Coff0xc/sahara/internal/store"
)

const pilotPlanFile = "plan.pilot.json"

func runPilot(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	if len(args) == 1 && (args[0] == "--help" || args[0] == "-h") || len(args) == 2 && args[1] == "--help" {
		_, err := fmt.Fprintln(stdout, pilotUsage)
		return err
	}
	if len(args) > 0 && args[0] == "drill" {
		return runPilotDrill(ctx, args[1:], stdout, stderr)
	}
	if len(args) > 0 && args[0] == "measure" {
		return runPilotMeasure(ctx, args[1:], stdout, stderr)
	}
	c, err := parsePilot(args)
	if err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := c.paths(); err != nil {
		return err
	}
	if c.op == "keygen" {
		return (proofInput{signing: c.signing, trust: c.trust}).generate(stdout)
	}
	var key ed25519.PrivateKey
	if c.op != "verify" {
		key, err = pilotPrivate(c.signing)
		if err != nil {
			return err
		}
		defer clear(key)
	}
	if c.op == "plan" {
		return c.create(ctx, key, stdout)
	}
	path := filepath.Join(c.ledger, pilotPlanFile)
	f, err := storage.OpenPrivate(path)
	if err != nil {
		return errPilotPath
	}
	defer f.Close()
	if lockSiteFile(f, c.op == "sample") != nil {
		return errPilotPath
	}
	defer unlockSiteFile(f)
	raw, err := io.ReadAll(io.LimitReader(f, pilot.MaxLineBytes+1))
	if err != nil {
		return errPilotPath
	}
	info, err := f.Stat()
	if err != nil {
		return errPilotPath
	}
	c.frozenPlan = retentionInput{path: path, hash: pilot.Digest(raw), info: info}
	p, err := pilot.Open(raw, c.pin)
	if err != nil {
		return err
	}
	if c.op != "verify" && !p.EqualPlanKey(key, c.op == "witness") {
		return pilot.ErrTrust
	}
	if !c.stable(ctx) {
		return errPilotPath
	}
	if err := c.inventory(); err != nil {
		return err
	}
	if c.op == "witness" && c.day == 0 {
		return c.seal(ctx, p, key, pilot.Day{}, stdout)
	}
	c.approval, err = readRetentionInput(ctx, c.witnessFile(0), pilot.MaxLineBytes)
	if err != nil {
		return pilot.ErrTrust
	}
	approval, err := readUpdateFile(c.witnessFile(0), pilot.MaxLineBytes)
	if err != nil || pilot.VerifyWitness(p, c.pin, pilot.Day{}, approval) != nil || !c.stable(ctx) {
		return pilot.ErrTrust
	}
	switch c.op {
	case "sample":
		return c.collect(ctx, p, key, stdout)
	case "witness":
		records, receipt, err := c.daily(c.day)
		if err != nil || receipt != nil {
			return errPilotPath
		}
		day, err := pilot.ReadDay(p, c.pin, c.day, records)
		if err != nil {
			return err
		}
		if day.Head != c.dayPin {
			return pilot.ErrTrust
		}
		return c.seal(ctx, p, key, day, stdout)
	case "verify":
		var days [pilot.Days + 1][2]string
		report, err := pilot.Verify(p, c.pin, approval, func(day int) ([]byte, []byte, error) {
			if ctx.Err() != nil {
				return nil, nil, ctx.Err()
			}
			records, receipt, err := c.daily(day)
			if err == nil {
				days[day] = [2]string{pilot.Digest(records), pilot.Digest(receipt)}
			}
			return records, receipt, err
		})
		if err != nil {
			return err
		}
		// A changed or newly arrived file during verification requires a new
		// review. Do not claim that a previously read day is still on disk.
		for day := 1; day <= pilot.Days; day++ {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			records, receipt, err := c.daily(day)
			if err != nil || days[day] != ([2]string{pilot.Digest(records), pilot.Digest(receipt)}) {
				return errPilotPath
			}
		}
		if !c.stable(ctx) || c.inventory() != nil {
			return errPilotPath
		}
		if report.Status == "observations_within_budget" && time.Now().Unix() < p.End() {
			return pilot.ErrWindow
		}
		if c.readable {
			_, err = io.WriteString(stdout, report.Readable())
		} else {
			err = json.NewEncoder(stdout).Encode(report)
		}
		if err != nil {
			return err
		}
		if c.strict && report.Status != "observations_within_budget" {
			return errPilotReport
		}
		return nil
	}
	return errPilotArgs
}

func pilotPrivate(path string) (ed25519.PrivateKey, error) {
	raw, err := readUpdateFile(path, 512)
	if err != nil {
		return nil, pilot.ErrTrust
	}
	defer clear(raw)
	parsed, err := x509.ParsePKCS8PrivateKey(raw)
	key, ok := parsed.(ed25519.PrivateKey)
	if err != nil || !ok || len(key) != ed25519.PrivateKeySize {
		return nil, pilot.ErrTrust
	}
	rebuilt, err := x509.MarshalPKCS8PrivateKey(key)
	defer clear(rebuilt)
	if err != nil || !bytes.Equal(raw, rebuilt) {
		clear(key)
		return nil, pilot.ErrTrust
	}
	return key, nil
}

func (c *pilotOptions) paths() error {
	for _, path := range []*string{&c.signing, &c.trust, &c.spec, &c.ledger, &c.receipts, &c.metrics} {
		if *path == "" {
			continue
		}
		fresh := c.op == "keygen" || c.op == "plan" && path == &c.ledger
		fixed, err := fleetAdminPath(*path, fresh)
		if err != nil {
			return errPilotPath
		}
		if !fresh && (path == &c.ledger || path == &c.receipts) {
			if root, err := storage.CanonicalDirectory(fixed); err != nil || root != fixed {
				return errPilotPath
			}
			identity, err := fleetDirectoryIdentity(fixed)
			if err != nil {
				return errPilotPath
			}
			if path == &c.ledger {
				c.ledgerID = identity
			} else {
				c.receiptID = identity
			}
		} else if fresh && path == &c.ledger {
			c.ledgerOutput, err = pinFleetOutput(fixed)
			if err != nil {
				return errPilotPath
			}
		}
		*path = fixed
	}
	for _, a := range []string{c.ledger, c.receipts} {
		if a == "" {
			continue
		}
		for _, b := range []string{c.signing, c.trust, c.spec, c.profile, c.site, c.metrics} {
			if b == "" {
				continue
			}
			full, err := filepath.Abs(b)
			if err != nil || snapshotUnder(a, full) || snapshotUnder(full, a) {
				return errPilotPath
			}
		}
	}
	if c.receipts != "" && (snapshotUnder(c.ledger, c.receipts) || snapshotUnder(c.receipts, c.ledger)) {
		return errPilotPath
	}
	return nil
}

func (c pilotOptions) stable(ctx context.Context) bool {
	return ctx.Err() == nil && fleetDirectoryUnchanged(c.ledger, c.ledgerID) && fleetDirectoryUnchanged(c.receipts, c.receiptID) &&
		(c.frozenPlan.path == "" || c.frozenPlan.unchanged(ctx)) && (c.approval.path == "" || c.approval.unchanged(ctx))
}

func pilotProgram(ctx context.Context, expected string) error {
	path, err := os.Executable()
	var check restartPolicy
	if err != nil || check.verifyProgram(ctx, path) != nil || expected != check.programHash {
		return errPilotCandidate
	}
	return nil
}

func (c pilotOptions) create(ctx context.Context, key ed25519.PrivateKey, out io.Writer) error {
	var s pilot.Spec
	raw, err := readUpdateFile(c.spec, 32<<10)
	if err != nil || !decodeFleetJSON(raw, &s) {
		return pilot.ErrPolicy
	}
	// A split ledger observes one control center. Apply its configuration
	// limits only at enrollment so older signed plans remain verifiable.
	if s.Topology == "split" {
		limits := config.Defaults()
		limits.MaxNodes = s.Nodes
		if err := limits.Validate(); err != nil {
			return fmt.Errorf("%w: split node count: %v", pilot.ErrPolicy, err)
		}
	}
	if err := pilotProgram(ctx, s.Candidate); err != nil {
		return err
	}
	review, err := (proofInput{trust: c.trust, pin: c.reviewPin}).public()
	if err != nil {
		return pilot.ErrTrust
	}
	source, err := c.source(ctx, s, key)
	if err != nil {
		return err
	}
	data, err := pilot.Create(s, control.Version, store.SchemaVersion, source.profile, key, review)
	if err != nil {
		return err
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err := pilotProgram(ctx, s.Candidate); err != nil {
		return err
	}
	identity, err := c.ledgerOutput.mkdir(ctx)
	if err != nil || !fleetDirectoryUnchanged(c.ledger, identity) || writeProofFile(filepath.Join(c.ledger, pilotPlanFile), data) != nil ||
		!c.ledgerOutput.unchanged(false) || !fleetDirectoryUnchanged(c.ledger, identity) || syncUpdateDir(filepath.Dir(c.ledger)) != nil {
		return errPilotPath
	}
	if got, err := readUpdateFile(filepath.Join(c.ledger, pilotPlanFile), pilot.MaxLineBytes); err != nil || !bytes.Equal(got, data) {
		return errPilotPath
	}
	return json.NewEncoder(out).Encode(map[string]any{"plan_sha256": pilot.Digest(data), "scope": s.Scope, "start_utc": s.Start, "approval_required": true})
}

func (c pilotOptions) dayFile(day int) string {
	return filepath.Join(c.ledger, fmt.Sprintf("day-%02d.pilot.ndjson", day))
}
func (c pilotOptions) witnessFile(day int) string {
	return filepath.Join(c.receipts, fmt.Sprintf("review-%02d.pilot.json", day))
}

// Dedicated directories accept only the frozen plan, one append-only file
// per UTC day and independent, write-once daily or pre-start approvals.
func (c pilotOptions) inventory() error {
	for _, dir := range []string{c.ledger, c.receipts} {
		f, err := os.Open(dir)
		if err != nil {
			return errPilotPath
		}
		entries, err := f.ReadDir(pilot.Days + 2)
		f.Close()
		if err != nil && !errors.Is(err, io.EOF) || len(entries) > pilot.Days+1 {
			return errPilotPath
		}
		for _, entry := range entries {
			name := entry.Name()
			if !entry.Type().IsRegular() {
				return errPilotPath
			}
			if dir == c.ledger && name == pilotPlanFile {
				continue
			}
			found := false
			for i := 0; i <= pilot.Days; i++ {
				if dir == c.ledger && i > 0 && filepath.Base(c.dayFile(i)) == name || dir == c.receipts && filepath.Base(c.witnessFile(i)) == name {
					found = true
					break
				}
			}
			if !found {
				return errPilotPath
			}
		}
	}
	return nil
}

func pilotMaybe(path string, limit int64) ([]byte, error) {
	if _, err := os.Lstat(path); errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	raw, err := readUpdateFile(path, limit)
	if err != nil || len(raw) == 0 {
		return nil, errPilotPath
	}
	return raw, nil
}
func (c pilotOptions) daily(day int) ([]byte, []byte, error) {
	raw, err := pilotMaybe(c.dayFile(day), pilot.MaxDayBytes)
	if err != nil {
		return nil, nil, err
	}
	seal, err := pilotMaybe(c.witnessFile(day), pilot.MaxLineBytes)
	return raw, seal, err
}

func (c pilotOptions) dayUnchanged(p pilot.Plan, d pilot.Day, witness []byte) bool {
	if d.Number == 0 {
		actual, err := pilotMaybe(c.witnessFile(0), pilot.MaxLineBytes)
		return err == nil && bytes.Equal(actual, witness)
	}
	records, actual, err := c.daily(d.Number)
	if err != nil || !bytes.Equal(actual, witness) {
		return false
	}
	now, err := pilot.ReadDay(p, c.pin, d.Number, records)
	return err == nil && now.Head == d.Head && len(now.Records) == len(d.Records)
}

func (c pilotOptions) seal(ctx context.Context, p pilot.Plan, key ed25519.PrivateKey, d pilot.Day, out io.Writer) error {
	var metrics *pilot.Measurements
	if c.metrics != "" {
		raw, err := readUpdateFile(c.metrics, 16<<10)
		if err != nil || !decodeFleetJSON(raw, &metrics) || metrics == nil {
			return pilot.ErrPolicy
		}
	}
	data, err := pilot.WitnessWithMetrics(p, c.pin, d, key, metrics)
	if err != nil {
		return err
	}
	if !c.stable(ctx) || !c.dayUnchanged(p, d, nil) || writeProofFile(c.witnessFile(d.Number), data) != nil ||
		!c.stable(ctx) || !c.dayUnchanged(p, d, data) || pilot.VerifyWitness(p, c.pin, d, data) != nil {
		return errPilotPath
	}
	return json.NewEncoder(out).Encode(map[string]any{"plan_sha256": c.pin, "scope": p.Spec.Scope, "day": d.Number, "captured": len(d.Records), "receipt_sha256": pilot.Digest(data)})
}

func (c pilotOptions) laterDay(number int) bool {
	for next := number + 1; next <= pilot.Days; next++ {
		for _, path := range []string{c.dayFile(next), c.witnessFile(next)} {
			if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
				return true
			}
		}
	}
	return false
}

func (c pilotOptions) collect(ctx context.Context, p pilot.Plan, key ed25519.PrivateKey, out io.Writer) error {
	slot := p.Slot(time.Now().Unix())
	if slot < 0 {
		return pilot.ErrWindow
	}
	if err := pilotProgram(ctx, p.Spec.Candidate); err != nil {
		return err
	}
	if p.Version != control.Version || p.Schema != store.SchemaVersion {
		return errPilotCandidate
	}
	number := slot/p.SamplesPerDay() + 1
	if !c.stable(ctx) {
		return errPilotPath
	}
	if c.laterDay(number) {
		return pilot.ErrSlot
	}
	raw, receipt, err := c.daily(number)
	if err != nil || receipt != nil {
		return pilot.ErrHistory
	}
	day, err := pilot.ReadDay(p, c.pin, number, raw)
	if err != nil {
		return err
	}
	if len(day.Records) > 0 && day.Records[len(day.Records)-1].Slot >= slot {
		return pilot.ErrSlot
	}
	start := time.Now()
	source, err := c.source(ctx, p.Spec, key)
	observation := pilotUnknown("configuration")
	if err == nil && source.profile == p.Profile {
		observation = source.probe(ctx, p, key)
	}
	elapsed := time.Since(start).Milliseconds()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err := pilotProgram(ctx, p.Spec.Candidate); err != nil {
		return err
	}
	if !c.stable(ctx) || c.laterDay(number) || !c.dayUnchanged(p, day, nil) {
		return pilot.ErrHistory
	}
	observation.ElapsedMS = elapsed
	line, err := pilot.NewSample(p, c.pin, day, slot, observation, key)
	if err != nil {
		return err
	}
	if len(line)+len(raw) > pilot.MaxDayBytes {
		return pilot.ErrHistory
	}
	if err := appendPilot(ctx, c.dayFile(number), raw, line); err != nil {
		return err
	}
	stored, seal, err := c.daily(number)
	if err != nil {
		return errPilotPath
	}
	committed, err := pilot.ReadDay(p, c.pin, number, stored)
	head := pilot.Digest(bytes.TrimSuffix(line, []byte{'\n'}))
	if err != nil || committed.Head != head || len(committed.Records) != len(day.Records)+1 || seal != nil && pilot.VerifyWitness(p, c.pin, committed, seal) != nil {
		return pilot.ErrHistory
	}
	if !c.stable(ctx) || c.inventory() != nil {
		return errPilotPath
	}
	complete := len(observation.Devices) == p.Spec.Nodes
	for _, d := range observation.Devices {
		complete = complete && d.HTTP.Recovery != nil && d.SSH.Recovery != nil
	}
	return json.NewEncoder(out).Encode(map[string]any{
		"scope": p.Spec.Scope, "slot": slot, "day": number, "status": observation.State(),
		"control": observation.Control, "diagnostic": observation.Reason,
		"capacity_counters_complete": complete, "disk_observed": observation.Free != nil,
		"sample_sha256": head,
	})
}

func appendPilot(ctx context.Context, path string, old, line []byte) error {
	if ctx.Err() != nil || len(old)+len(line) > pilot.MaxDayBytes {
		return errPilotPath
	}
	if old == nil {
		if privatefile.WriteExclusive(path, line) != nil || syncUpdateDir(filepath.Dir(path)) != nil {
			return errPilotPath
		}
	} else {
		reader, err := storage.OpenPrivate(path)
		if err != nil {
			return errPilotPath
		}
		defer reader.Close()
		before, err := reader.Stat()
		if err != nil || before.Size() != int64(len(old)) {
			return errPilotPath
		}
		f, err := os.OpenFile(path, os.O_RDWR|os.O_APPEND, 0)
		if err != nil {
			return errPilotPath
		}
		info, err := f.Stat()
		current, readErr := io.ReadAll(io.LimitReader(f, pilot.MaxDayBytes+1))
		if err != nil || readErr != nil || !os.SameFile(before, info) || info.Size() != before.Size() || !bytes.Equal(current, old) || ctx.Err() != nil {
			f.Close()
			return errPilotPath
		}
		n, writeErr := f.Write(line)
		if errors.Join(writeErr, f.Sync(), f.Close()) != nil || n != len(line) {
			return errPilotPath
		}
	}
	// Verify the persisted file before issuing a sample receipt. A same-size
	// edit during a probe or a competing append must not look successful.
	actual, err := readUpdateFile(path, pilot.MaxDayBytes)
	if err != nil || len(actual) != len(old)+len(line) || !bytes.Equal(actual[:len(old)], old) || !bytes.Equal(actual[len(old):], line) {
		return errPilotPath
	}
	return nil
}
