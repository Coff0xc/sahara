package app

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/Coff0xc/sahara/internal/storage"
)

const baselineUsage = `sahara access-baseline keygen --signing-key NEW.baseline.key --trust NEW.baseline.pub
sahara access-baseline capture (--site DIR | --state-dir DIR) --trust FILE.baseline.pub --trust-sha256 HEX --signing-key FILE.baseline.key --sequence N [--ttl 1h] [--no-operators] [--no-services] --output NEW.baseline.json
sahara access-baseline verify (--site DIR | --state-dir DIR) --trust FILE.baseline.pub --trust-sha256 HEX --baseline FILE.baseline.json --latest-sequence N --baseline-sha256 HEX [--expect-renewed-stream]
sahara access-baseline inspect --trust FILE.baseline.pub --trust-sha256 HEX --baseline FILE.baseline.json --sequence N --baseline-sha256 HEX
Use an independent trust pin and the latest custody receipt for verify. Stop all writers first. No command authorizes startup.`

var (
	errBaselineArgs    = errors.New("invalid access-baseline options; see access-baseline --help")
	errBaselinePath    = errors.New("use distinct private local directories for signing, trust, baseline and stopped control state")
	errBaselineBusy    = errors.New("cannot confirm exclusive offline state; stop every role, writer and database client, then resolve any SQLite sidecars")
	errBaselineState   = errors.New("control authorization, audit, site binding or supported configuration could not be verified; keep isolated")
	errBaselineUser    = errors.New("operator registry missing, unverified or inconsistent with declared use; verify its independent recovery")
	errBaselineService = errors.New("service account registry missing, unverified or inconsistent with declared use; verify entries and revocations")
	errBaselineReceipt = errors.New("unverified authorization baseline, independent trust, receipt, scope or sequence")
	errBaselineTime    = errors.New("authorization baseline is outside the permitted recovery window; keep isolated")
	errBaselineChanged = errors.New("authorization state differs from the witnessed baseline; keep isolated and reconcile the reported categories")
)

type baselineInput struct {
	proofInput
	site, state             string
	noOperators, noServices bool
	restoredStream          bool
}

func runAccessBaseline(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	if len(args) == 1 && (args[0] == "--help" || args[0] == "-h") || len(args) == 2 && args[1] == "--help" {
		_, err := fmt.Fprintln(stdout, baselineUsage)
		return err
	}
	p, err := parseBaseline(args)
	if err != nil {
		return err
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err := p.resolve(); err != nil {
		return err
	}
	if p.op == "keygen" {
		return p.generate(stdout)
	}
	out, err := p.evaluate(ctx)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil && !errors.Is(err, errBaselineChanged) {
		out = baselineReport{Action: p.op, Status: "unverified"}
		switch err {
		case errBaselineBusy:
			out.Reason = "offline_required"
		case errBaselineState:
			out.Reason = "control_invalid"
		case errBaselineUser:
			out.Reason = "operators_unverified"
		case errBaselineService:
			out.Reason = "services_unverified"
		case errBaselineTime:
			out.Reason = "time_window"
		case errProofOutput:
			out.Reason = "output_unverified"
		default:
			out.Reason = "trust_or_receipt"
		}
	}
	if e := json.NewEncoder(stdout).Encode(out); e != nil {
		return e
	}
	return err
}

func parseBaseline(args []string) (baselineInput, error) {
	var p baselineInput
	if len(args) == 0 {
		return p, errBaselineArgs
	}
	p.op, p.ttl = args[0], time.Hour
	fs := flag.NewFlagSet("access-baseline", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	set := func(name string, to *string) {
		fs.Func(name, "", func(s string) error {
			if *to != "" || strings.TrimSpace(s) == "" {
				return errBaselineArgs
			}
			*to = s
			return nil
		})
	}
	declare := func(name string, to *bool) {
		fs.BoolFunc(name, "", func(s string) error {
			if *to || s != "true" {
				return errBaselineArgs
			}
			*to = true
			return nil
		})
	}
	var seq, ttl string
	set("trust", &p.trust)
	if p.op != "keygen" {
		set("trust-sha256", &p.pin)
	}
	if p.op == "capture" || p.op == "verify" {
		set("site", &p.site)
		set("state-dir", &p.state)
	}
	switch p.op {
	case "keygen":
		set("signing-key", &p.signing)
	case "capture":
		set("signing-key", &p.signing)
		set("output", &p.file)
		set("sequence", &seq)
		set("ttl", &ttl)
		declare("no-operators", &p.noOperators)
		declare("no-services", &p.noServices)
	case "inspect", "verify":
		set("baseline", &p.file)
		set("baseline-sha256", &p.receipt)
		if p.op == "inspect" {
			set("sequence", &seq)
		} else {
			set("latest-sequence", &seq)
			declare("expect-renewed-stream", &p.restoredStream)
		}
	default:
		return p, errBaselineArgs
	}
	if err := fs.Parse(args[1:]); err != nil || fs.NArg() != 0 || !strings.HasSuffix(p.trust, ".baseline.pub") ||
		(p.op == "capture" || p.op == "keygen") && !strings.HasSuffix(p.signing, ".baseline.key") ||
		(p.op == "capture" || p.op == "verify") && (p.site == "") == (p.state == "") {
		return p, errBaselineArgs
	}
	if p.op == "keygen" {
		return p, nil
	}
	n, err := strconv.ParseUint(seq, 10, 53)
	if err != nil || n == 0 || strconv.FormatUint(n, 10) != seq || !strings.HasSuffix(p.file, ".baseline.json") ||
		!proofDigest(p.pin) || p.op != "capture" && !proofDigest(p.receipt) {
		return p, errBaselineArgs
	}
	p.sequence = n
	if ttl != "" {
		d, err := time.ParseDuration(ttl)
		if err != nil || d < time.Minute || d > proofMaxAge || d%time.Second != 0 {
			return p, errBaselineArgs
		}
		p.ttl = d
	}
	return p, nil
}

func (p *baselineInput) resolve() error {
	var parents []string
	if p.site != "" || p.state != "" {
		target := &p.site
		if p.state != "" {
			target = &p.state
		}
		dir, err := storage.CanonicalDirectory(*target)
		if err != nil || !separateUpdateRoot(dir) || !outsideFleetLayout(dir) {
			return errBaselinePath
		}
		*target = dir
		parents = append(parents, dir)
	}
	for _, file := range []*string{&p.trust, &p.signing, &p.file} {
		if *file == "" {
			continue
		}
		fresh := p.op == "keygen" || p.op == "capture" && file == &p.file
		path, err := fleetAdminPath(*file, fresh)
		if err != nil || !separateUpdateRoot(path) {
			return errBaselinePath
		}
		parent := filepath.Dir(path)
		for _, other := range parents {
			if snapshotUnder(parent, other) || snapshotUnder(other, parent) {
				return errBaselinePath
			}
		}
		*file = path
		parents = append(parents, parent)
	}
	return nil
}
