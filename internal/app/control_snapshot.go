package app

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"time"

	"github.com/Coff0xc/sahara/internal/storage"
	"github.com/Coff0xc/sahara/internal/store"
)

const controlSnapshotUsage = `sahara site-snapshot keygen --key NEW.key
sahara control-snapshot create --state-dir DIR --key FILE.key --output NEW.tar.age [--apply] [--no-operators] [--no-services]
sahara control-snapshot verify --input FILE.tar.age --archive-sha256 HEX --key FILE.key [--inspect-at NEW_DIR]
sahara control-snapshot restore --input FILE.tar.age --archive-sha256 HEX --key FILE.key --restore-to NEW_DIR --trust FILE.baseline.pub --trust-sha256 HEX --baseline FILE.baseline.json --latest-sequence N --baseline-sha256 HEX --accept-identity-rollback
For local OIDC on create, deep inspection or restore, add --oidc-file ABS.oidc.json [--issuer-ca ABS_FILE].
Stop all standalone control writers. Create defaults to a read-only preview. Verify without --inspect-at is an archive check only.
Use independently retained receipts. Keep the original and the restored copy isolated. No command starts or authorizes service.`

var (
	errControlSnapshotArgs    = errors.New("invalid control-snapshot options; restore requires a latest witnessed access-baseline and explicit acknowledgement; see control-snapshot --help")
	errControlSnapshotScope   = errors.New("unsupported standalone snapshot scope; check schema 23, unpaired control, private files, expected registries and explicit OIDC inputs")
	errControlSnapshotArchive = errors.New("standalone archive verification failed; check the independent receipt, key, file inventory and authenticated stream")
	errControlSnapshotOutput  = errors.New("cannot safely complete isolated output; keep any partially written new directory private and offline")
	errControlSnapshotBusy    = errors.New("cannot confirm offline control; stop writers and resolve SQLite sidecars before retrying")
	errControlSnapshotSpace   = errors.New("insufficient or unverifiable free space for standalone control snapshot and isolated recovery")
)

type controlSnapshotReport struct {
	Action                  string           `json:"action"`
	Status                  string           `json:"status"`
	Created                 *time.Time       `json:"created_at,omitempty"`
	Schema                  int              `json:"control_schema"`
	Bytes                   int64            `json:"logical_bytes"`
	Files                   int              `json:"files"`
	OperatorDB              bool             `json:"operators_included"`
	Services                bool             `json:"service_accounts_included"`
	ArchiveVerified         bool             `json:"archive_verified"`
	ArchiveDigest           string           `json:"archive_sha256,omitempty"`
	Coverage                *controlRecovery `json:"checked_database,omitempty"`
	Counts                  *baselineCounts  `json:"checked_registries,omitempty"`
	Offsets                 *int64           `json:"siem_retained_offsets,omitempty"`
	HighWater               *int64           `json:"siem_high_water,omitempty"`
	StreamRenewed           bool             `json:"siem_stream_renewed"`
	Matched                 int              `json:"matched_tables_excluding_stream"`
	Sequence                uint64           `json:"witness_sequence,omitempty"`
	At                      *time.Time       `json:"matched_at_capture,omitempty"`
	Expires                 *time.Time       `json:"witness_expires_at,omitempty"`
	Differences             []string         `json:"differences,omitempty"`
	ExternalReview          bool             `json:"external_files_and_authorization_review_required"`
	CheckpointStatusSkipped bool             `json:"local_checkpoint_status_excluded"`
	Started                 bool             `json:"services_started"`
	Approved                bool             `json:"release_authorized"`
}

type controlSnapshot struct {
	op, root, archive, key, pin, output string
	oidc, issuerCA, pass                string
	apply, noOps, noServices            bool
	witness                             baselineInput
	report                              controlSnapshotReport
}

func parseControlSnapshot(args []string) (controlSnapshot, error) {
	var o controlSnapshot
	if len(args) == 0 {
		return o, errControlSnapshotArgs
	}
	o.op = args[0]
	fs := flag.NewFlagSet("control-snapshot", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	set := func(name string, to *string) {
		fs.Func(name, "", func(v string) error {
			if *to != "" || strings.TrimSpace(v) == "" {
				return errControlSnapshotArgs
			}
			*to = v
			return nil
		})
	}
	on := func(name string, to *bool) {
		fs.BoolFunc(name, "", func(v string) error {
			if *to || v != "true" {
				return errControlSnapshotArgs
			}
			*to = true
			return nil
		})
	}
	set("key", &o.key)
	set("oidc-file", &o.oidc)
	set("issuer-ca", &o.issuerCA)
	var accepted bool
	var trust, pin, baseline, seq, receipt string
	switch o.op {
	case "create":
		set("state-dir", &o.root)
		set("output", &o.archive)
		on("apply", &o.apply)
		on("no-operators", &o.noOps)
		on("no-services", &o.noServices)
	case "verify", "restore":
		set("input", &o.archive)
		set("archive-sha256", &o.pin)
		if o.op == "verify" {
			set("inspect-at", &o.output)
		} else {
			set("restore-to", &o.output)
			set("trust", &trust)
			set("trust-sha256", &pin)
			set("baseline", &baseline)
			set("latest-sequence", &seq)
			set("baseline-sha256", &receipt)
			on("accept-identity-rollback", &accepted)
		}
	default:
		return o, errControlSnapshotArgs
	}
	if fs.Parse(args[1:]) != nil || fs.NArg() != 0 || !strings.HasSuffix(o.key, ".key") || !strings.HasSuffix(o.archive, ".tar.age") ||
		o.op == "create" && o.root == "" || o.op != "create" && !proofDigest(o.pin) ||
		o.op == "verify" && o.output == "" && o.oidc != "" || o.issuerCA != "" && o.oidc == "" {
		return o, errControlSnapshotArgs
	}
	if o.op == "restore" {
		if o.output == "" || !accepted {
			return o, errControlSnapshotArgs
		}
		p, err := parseBaseline([]string{"verify", "--state-dir", o.output, "--trust", trust, "--trust-sha256", pin, "--baseline", baseline, "--latest-sequence", seq, "--baseline-sha256", receipt})
		if err != nil {
			return o, errControlSnapshotArgs
		}
		o.witness = p
	}
	return o, nil
}

func (o *controlSnapshot) paths() error {
	var dirs []string
	add := func(dir string) bool {
		for _, other := range dirs {
			if snapshotUnder(other, dir) || snapshotUnder(dir, other) {
				return false
			}
		}
		dirs = append(dirs, dir)
		return true
	}
	if o.root != "" {
		root, err := storage.CanonicalDirectory(o.root)
		if err != nil || !separateUpdateRoot(root) || !outsideFleetLayout(root) || !add(root) {
			return errSnapshotPath
		}
		o.root = root
	}
	for _, file := range []*string{&o.key, &o.archive, &o.witness.trust, &o.witness.file, &o.output} {
		if *file == "" {
			continue
		}
		path, err := fleetAdminPath(*file, file == &o.output || file == &o.archive && o.op == "create")
		if err != nil || !separateUpdateRoot(path) {
			return errSnapshotPath
		}
		*file = path
		location := filepath.Dir(path)
		if file == &o.output {
			location = path
		}
		if !add(location) {
			return errSnapshotPath
		}
	}
	for _, extra := range []string{o.oidc, o.issuerCA} {
		if extra == "" {
			continue
		}
		if !filepath.IsAbs(extra) || filepath.Clean(extra) != extra || strings.HasPrefix(filepath.FromSlash(extra), `\\`) ||
			strings.Contains(extra[len(filepath.VolumeName(extra)):], ":") {
			return errControlSnapshotScope
		}
		for _, d := range dirs {
			if snapshotUnder(d, extra) {
				return errControlSnapshotScope
			}
		}
	}
	pass, err := snapshotPassphrase(o.key)
	if err != nil {
		return errControlSnapshotArchive
	}
	o.pass = pass
	return nil
}

func runControlSnapshot(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	if len(args) == 1 && (args[0] == "--help" || args[0] == "-h") || len(args) == 2 && args[1] == "--help" {
		_, err := fmt.Fprintln(stdout, controlSnapshotUsage)
		return err
	}
	o, err := parseControlSnapshot(args)
	if err != nil {
		return err
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if store.SchemaVersion != 23 {
		return errControlSnapshotScope
	}
	if err = o.paths(); err != nil {
		return err
	}
	o.report = controlSnapshotReport{Action: o.op, Schema: store.SchemaVersion, ExternalReview: true, CheckpointStatusSkipped: true}
	if o.op == "create" {
		err = o.create(ctx)
	} else {
		err = o.check(ctx)
	}
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		switch err {
		case errControlUpgradeScope, errControlUpgradeLayout:
			return errControlSnapshotScope
		case errControlUpgradeBusy:
			return errControlSnapshotBusy
		case errBaselineChanged:
			_ = json.NewEncoder(stderr).Encode(map[string]any{"action": o.op, "status": "changed", "differences": o.report.Differences, "release_authorized": false, "services_started": false})
		}
		return err
	}
	return json.NewEncoder(stdout).Encode(o.report)
}
