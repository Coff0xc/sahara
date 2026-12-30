package app

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Coff0xc/sahara/internal/canonical"
	"github.com/Coff0xc/sahara/internal/config"
	"github.com/Coff0xc/sahara/internal/directoryreview"
	"github.com/Coff0xc/sahara/internal/operator"
	"github.com/Coff0xc/sahara/internal/staffsso"
	"github.com/Coff0xc/sahara/internal/storage"
	"github.com/Coff0xc/sahara/internal/store"
	"golang.org/x/term"
)

const directoryUsage = "sahara directory-review --state-dir ABS_DIR --input ABS.directory.json --sha256 HEX [--receipt ABS.receipt.json --receipt-key HEX] [--max-age 24h] [--json] [--local-details]" +
	"\n  sahara directory-review --state-dir ABS_DIR --ldap-map ABS.ldap-map.json --sha256 HEX --receipt ABS.receipt.json --receipt-key HEX --ldap-ca ABS_CA --ldap-bind-secret ABS_SECRET [--max-age 24h] [--json]"

var (
	errDirectoryArgs    = errors.New(directoryUsage)
	errDirectoryUnknown = errors.New("目录复核未能确认全部对应关系，请先核实材料和站点状态")
	errDirectoryChanged = errors.New("目录状态与现有授权存在差异，请由负责人复核")
)

type directoryOptions struct {
	state, input, pin           string
	receipt, receiptKey         string
	ldapMap, ldapCA, ldapSecret string
	maxAge                      time.Duration
	json, local                 bool
}

type directoryReadout struct {
	offline directoryreview.Report
	live    directoryreview.LDAPReport
}

func runDirectoryReview(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	var o directoryOptions
	o.maxAge = 24 * time.Hour
	fs := flag.NewFlagSet("directory-review", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	for name, ref := range map[string]*string{"state-dir": &o.state, "input": &o.input, "sha256": &o.pin, "receipt": &o.receipt, "receipt-key": &o.receiptKey,
		"ldap-map": &o.ldapMap, "ldap-ca": &o.ldapCA, "ldap-bind-secret": &o.ldapSecret} {
		fs.Func(name, "", func(v string) error {
			if *ref != "" || v == "" || v != strings.TrimSpace(v) {
				return errDirectoryArgs
			}
			*ref = v
			return nil
		})
	}
	for name, ref := range map[string]*bool{"json": &o.json, "local-details": &o.local} {
		fs.BoolFunc(name, "", func(v string) error {
			if *ref || v != "true" {
				return errDirectoryArgs
			}
			*ref = true
			return nil
		})
	}
	ageSet := false
	fs.Func("max-age", "", func(v string) error {
		n, err := time.ParseDuration(v)
		if err != nil || ageSet || n < time.Minute || n > 24*time.Hour || n%time.Second != 0 {
			return errDirectoryArgs
		}
		o.maxAge, ageSet = n, true
		return nil
	})
	if err := fs.Parse(args); errors.Is(err, flag.ErrHelp) {
		_, err = fmt.Fprintln(stderr, directoryUsage+"\n停机只读复核本站 OIDC 授权。可选择私有清单，或者独立签收的单主体 LDAPS 方案。默认只输出汇总，--local-details 仅适用于离线清单的交互终端。")
		return err
	} else if err != nil || fs.NArg() != 0 || !proofDigest(o.pin) || !directoryAbsolute(o.state) || o.local && o.json ||
		(o.receipt == "") != (o.receiptKey == "") ||
		o.receipt != "" && (!directoryAbsolute(o.receipt) || !strings.HasSuffix(o.receipt, ".receipt.json") || !proofDigest(o.receiptKey)) {
		return errDirectoryArgs
	}
	live := o.ldapMap != ""
	if live {
		if o.input != "" || o.local || o.receipt == "" || !directoryAbsolute(o.ldapMap) || !strings.HasSuffix(o.ldapMap, ".ldap-map.json") ||
			!directoryAbsolute(o.ldapCA) || !directoryAbsolute(o.ldapSecret) {
			return errDirectoryArgs
		}
		o.input = o.ldapMap
	} else if o.ldapCA != "" || o.ldapSecret != "" || !directoryAbsolute(o.input) || !strings.HasSuffix(o.input, ".directory.json") {
		return errDirectoryArgs
	}
	if o.local {
		f, ok := stdout.(*os.File)
		if !ok || !term.IsTerminal(int(f.Fd())) {
			return errors.New("本地账号明细只可在交互终端查看，不能重定向或与 JSON 合用")
		}
	}
	result := o.reviewInput(ctx)
	if err := ctx.Err(); err != nil {
		return err
	}
	status := result.offline.Status
	if live {
		status = result.live.Status
		if o.json {
			if err := json.NewEncoder(stdout).Encode(result.live); err != nil {
				return err
			}
		} else if err := displayLDAPReview(stdout, result.live); err != nil {
			return err
		}
	} else if o.json {
		if err := json.NewEncoder(stdout).Encode(result.offline); err != nil {
			return err
		}
	} else if err := displayDirectoryReview(stdout, result.offline, o.local); err != nil {
		return err
	}
	switch status {
	case "matched":
		return nil
	case "review_required":
		return errDirectoryChanged
	default:
		return errDirectoryUnknown
	}
}

func directoryAbsolute(raw string) bool {
	return filepath.IsAbs(raw) && filepath.Clean(raw) == raw && !strings.HasPrefix(filepath.FromSlash(raw), `\\`) && localSelfTestVolume(raw)
}

func directoryStandalone(dir string) bool {
	if !outsideFleetLayout(dir) {
		return false
	}
	for ; dir != filepath.Dir(dir); dir = filepath.Dir(dir) {
		if _, err := os.Lstat(filepath.Join(dir, "site.json")); !errors.Is(err, os.ErrNotExist) {
			return false
		}
	}
	return true
}

func (o directoryOptions) review(ctx context.Context) directoryreview.Report {
	return o.reviewInput(ctx).offline
}

func (o directoryOptions) reviewInput(ctx context.Context) directoryReadout {
	live := o.ldapMap != ""
	fail := func(reason string) directoryReadout {
		if live {
			return directoryReadout{live: directoryreview.UnknownLDAP(time.Now(), reason)}
		}
		return directoryReadout{offline: directoryreview.Unknown(time.Now(), o.maxAge, reason)}
	}
	root, err := storage.CanonicalDirectory(o.state)
	if err != nil || !directoryStandalone(root) || !separateUpdateRoot(root) {
		return fail("standalone_required")
	}
	input, err := snapshotPath(o.input, false)
	if err != nil || snapshotUnder(root, input) || !directoryStandalone(filepath.Dir(input)) || !separateUpdateRoot(input) {
		return fail("snapshot_path")
	}
	done, err := controlProfileLease(root, true)
	if err != nil {
		return fail("offline_required")
	}
	defer done()

	type observedPath struct {
		retentionInput
		original string
	}
	var inputs []observedPath
	watch := func(path string, limit int64) bool {
		if !directoryAbsolute(path) {
			return false
		}
		name, err := snapshotPath(path, false)
		if err != nil {
			return false
		}
		item, err := readRetentionInput(ctx, name, limit)
		if err != nil {
			return false
		}
		inputs = append(inputs, observedPath{item, path})
		return true
	}
	inputLimit := int64(directoryreview.MaxInput)
	if live {
		inputLimit = directoryreview.MaxLDAPPlan
	}
	if !watch(input, inputLimit) {
		return fail("snapshot_path")
	}
	if inputs[0].hash != o.pin {
		return fail("digest_mismatch")
	}
	var receipt []byte
	var receiptPath string
	if o.receipt != "" {
		path, err := snapshotPath(o.receipt, false)
		if err != nil || snapshotUnder(root, path) || !directoryStandalone(filepath.Dir(path)) || !separateUpdateRoot(path) || !watch(path, directoryreview.MaxReceipt) {
			return fail("receipt_invalid")
		}
		receipt, err = readUpdateFile(path, directoryreview.MaxReceipt)
		if err != nil {
			return fail("receipt_invalid")
		}
		defer clear(receipt)
		if sum := sha256.Sum256(receipt); hex.EncodeToString(sum[:]) != inputs[len(inputs)-1].hash {
			return fail("inputs_changed")
		}
		receiptPath = path
	}
	if !watch(filepath.Join(root, ".env"), 64<<10) {
		return fail("profile_invalid")
	}
	cfg, err := config.LoadDirectory(root)
	if err != nil || cfg.NodeID != "" || cfg.ControlTLSCert == "" || cfg.ControlTLSKey == "" ||
		len(cfg.AuditKey) < 32 || !watch(cfg.OperatorOIDCFile, 16<<10) {
		return fail("profile_invalid")
	}
	// Resolve an optional private CA locally before the existing OIDC loader
	// parses the exact settings. The review never constructs an HTTP client.
	provider := inputs[len(inputs)-1].path
	raw, err := readUpdateFile(provider, 16<<10)
	if err != nil {
		return fail("profile_invalid")
	}
	var refs map[string]json.RawMessage
	var issuerCA string
	valid := canonical.ValidateUniqueJSONKeys(raw) == nil && json.Unmarshal(raw, &refs) == nil
	if field, present := refs["issuer_ca_file"]; present {
		valid = valid && json.Unmarshal(field, &issuerCA) == nil && issuerCA != ""
	}
	for _, field := range refs {
		clear(field)
	}
	clear(raw)
	if !valid || issuerCA != "" && !watch(issuerCA, 256<<10) {
		return fail("profile_invalid")
	}
	settings, err := staffsso.Load(provider)
	if err != nil {
		return fail("profile_invalid")
	}
	base := filepath.Join(root, "control.db")
	registry := filepath.Join(root, "operators.db")
	quiet := func() bool { return standaloneQuiet(base) && standaloneQuiet(registry) }
	if !quiet() {
		return fail("offline_required")
	}
	file, err := storage.OpenPrivate(base)
	if err != nil {
		return fail("control_invalid")
	}
	defer file.Close()
	before, err := file.Stat()
	if err != nil {
		return fail("control_invalid")
	}
	version, err := controlBaseVersion(ctx, base)
	if err != nil || version != store.SchemaVersion {
		return fail("control_invalid")
	}
	if !rollbackRegistry(registry) || !watch(registry, 512<<20) {
		return fail("registry_unavailable")
	}
	// A valid current account MAC alone cannot establish consistency with the
	// retained authorization changes. Refuse a damaged history or orphan row.
	if verifySnapshotOperators(ctx, cfg) != nil {
		return fail("registry_unavailable")
	}
	payload, err := readUpdateFile(input, inputLimit)
	if err != nil {
		return fail("snapshot_path")
	}
	defer clear(payload)
	scope := directoryreview.Scope{
		Registry: operator.Registry{StateDir: root, AuditKey: cfg.AuditKey},
		Issuer:   settings.Issuer, ClientID: settings.ClientID, MaxAge: o.maxAge,
	}
	unchanged := func() bool {
		for _, item := range inputs {
			resolved, err := snapshotPath(item.original, false)
			if err != nil || resolved != item.path || !item.unchanged(ctx) {
				return false
			}
		}
		return true
	}
	stableState := func() bool {
		after, last := os.Lstat(base)
		stateNow, stateErr := storage.CanonicalDirectory(o.state)
		inputNow, inputErr := snapshotPath(o.input, false)
		return last == nil && os.SameFile(before, after) && before.ModTime().Equal(after.ModTime()) && before.Size() == after.Size() &&
			stateErr == nil && stateNow == root && inputErr == nil && inputNow == input && quiet() &&
			directoryStandalone(root) && separateUpdateRoot(root) && directoryStandalone(filepath.Dir(input)) && separateUpdateRoot(input)
	}
	var result directoryReadout
	if live {
		readMaterial := func(original string, limit int64) ([]byte, bool) {
			path, err := snapshotPath(original, false)
			if err != nil || snapshotUnder(root, path) || !directoryStandalone(filepath.Dir(path)) || !separateUpdateRoot(path) {
				return nil, false
			}
			for _, known := range inputs {
				if known.path == path {
					return nil, false
				}
			}
			if !watch(original, limit) || inputs[len(inputs)-1].path != path {
				return nil, false
			}
			raw, err := readUpdateFile(path, limit)
			digest := sha256.Sum256(raw)
			if err != nil || hex.EncodeToString(digest[:]) != inputs[len(inputs)-1].hash {
				clear(raw)
				return nil, false
			}
			return raw, true
		}
		ca, ok := readMaterial(o.ldapCA, directoryreview.MaxLDAPCA)
		if !ok {
			return fail("trust_material_invalid")
		}
		defer clear(ca)
		secret, ok := readMaterial(o.ldapSecret, directoryreview.MaxLDAPBindSecret)
		if !ok {
			return fail("trust_material_invalid")
		}
		defer clear(secret)
		key, err := hex.DecodeString(o.receiptKey)
		if err != nil || !unchanged() || !stableState() {
			return fail("inputs_changed")
		}
		result.live = scope.EvaluateLDAP(ctx, directoryreview.LDAPInputs{Plan: payload, Receipt: receipt, CA: ca, Secret: secret,
			Pin: o.pin, Site: cfg.EnterpriseSite, PublicKey: ed25519.PublicKey(key)}, time.Now().UTC())
	} else {
		now := time.Now().UTC()
		if o.receipt != "" {
			key, err := hex.DecodeString(o.receiptKey)
			if err != nil || !directoryreview.VerifyReceipt(receipt, payload, cfg.EnterpriseSite, ed25519.PublicKey(key), now) {
				return fail("receipt_invalid")
			}
		}
		result.offline = scope.Evaluate(ctx, payload, o.pin, now)
		result.offline.ReceiptVerified = o.receipt != ""
	}
	if !unchanged() {
		return fail("inputs_changed")
	}
	if receiptPath != "" {
		current, err := snapshotPath(o.receipt, false)
		if err != nil || current != receiptPath || !directoryStandalone(filepath.Dir(current)) || !separateUpdateRoot(current) {
			return fail("inputs_changed")
		}
	}
	if !stableState() {
		return fail("inputs_changed")
	}
	if live {
		result.live = result.live.Finish(time.Now())
	} else {
		result.offline = result.offline.Finish(time.Now())
	}
	return result
}
