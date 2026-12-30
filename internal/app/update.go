package app

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/Coff0xc/sahara/internal/control"
	"github.com/Coff0xc/sahara/internal/storage"
	"github.com/Coff0xc/sahara/internal/store"
	"github.com/Coff0xc/sahara/internal/updates"
)

var (
	errUpdateUsage = errors.New("usage: sahara update prepare|verify|stage|status|install|activate|rollback|installed|reconcile --trust FILE --trust-sha256 HEX [options]")
	errUpdatePath  = errors.New("use separate private local paths for update trust, bundle and candidate cache, outside sites")
	errUpdateCache = errors.New("candidate cache is busy, incomplete, invalid or full; preserve its history and check the latest trusted backup")
)

type updateOptions struct {
	op, trustFile, pin, bundle, cache, expires string
	sequence                                   uint64
	trust                                      updates.Trust
	cacheLocation                              updateLocation
}

type updateResult struct {
	Action    string           `json:"action"`
	Version   string           `json:"version"`
	Schema    int              `json:"control_schema"`
	Sequence  uint64           `json:"sequence"`
	Expires   time.Time        `json:"expires_at"`
	Commit    string           `json:"commit"`
	Signer    string           `json:"signer_spki_sha256"`
	Programs  int              `json:"signed_programs"`
	Program   updates.Artifact `json:"verified_program"`
	History   int              `json:"staged_count"`
	Installed bool             `json:"installed"`
}

func runUpdate(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	if len(args) == 0 {
		return errUpdateUsage
	}
	switch args[0] {
	case "preflight":
		return runUpdatePreflight(ctx, args[1:], stdout, platformLoginManager())
	case "install", "activate", "rollback", "installed", "reconcile":
		return runUpdateInstall(ctx, args, stdout, stderr, platformLoginManager())
	}
	o := updateOptions{op: args[0]}
	fs := flag.NewFlagSet("update "+o.op, flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.StringVar(&o.trustFile, "trust", "", "separately provisioned, private update trust list")
	fs.StringVar(&o.pin, "trust-sha256", "", "SHA-256 of the trust list, from an independent trusted channel")
	switch o.op {
	case "prepare":
		fs.Uint64Var(&o.sequence, "sequence", 0, "strictly increasing release sequence")
		fs.StringVar(&o.expires, "expires", "", "UTC expiry in RFC3339 format, within 90 days")
	case "stage", "verify", "status":
		fs.StringVar(&o.cache, "cache", "", "dedicated candidate cache outside any site")
	default:
		return errUpdateUsage
	}
	if o.op != "status" {
		fs.StringVar(&o.bundle, "bundle", "", "private release directory")
	}
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	if fs.NArg() != 0 || o.trustFile == "" || o.pin == "" || o.op != "status" && o.bundle == "" || o.op != "prepare" && o.cache == "" {
		return errUpdateUsage
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := o.resolve(); err != nil {
		return err
	}
	if o.op == "prepare" {
		return o.prepare(ctx, stdout)
	}

	var candidate updateCandidate
	var err error
	if o.op != "status" {
		candidate, err = loadUpdate(o.bundle, o.trust)
		if err != nil {
			return err
		}
		if err = candidate.current(); err != nil {
			return err
		}
		if err = candidate.program(ctx, filepath.Join(o.bundle, candidate.entry.Name), io.Discard); err != nil {
			return err
		}
	}
	history, release, err := o.history(ctx)
	if err != nil {
		return err
	}
	defer release()
	if o.op == "status" {
		if history.count == 0 {
			return errors.New("no staged candidate in this cache")
		}
		root := candidateDir(o.cache, history.latest.Sequence)
		candidate, err = loadUpdate(root, o.trust)
		if err != nil {
			return err
		}
		if updates.Digest(candidate.raw) != history.digest {
			return errUpdateCache
		}
		if err = candidate.current(); err != nil {
			return err
		}
		if err = candidate.program(ctx, filepath.Join(root, stagedName), io.Discard); err != nil {
			return err
		}
	} else if history.count > 0 {
		if err = candidate.manifest.Follows(history.latest); err != nil {
			return err
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := candidate.current(); err != nil {
		return err
	}
	if !o.trustUnchanged() {
		return updates.ErrTrust
	}
	if !history.unchanged() {
		return errUpdateCache
	}
	if o.op == "stage" {
		if err := o.stage(ctx, candidate, history); err != nil {
			return err
		}
		history.count++
	}
	m := candidate.manifest
	return json.NewEncoder(stdout).Encode(updateResult{Action: o.op, Version: m.Version, Schema: m.Schema, Sequence: m.Sequence,
		Expires: m.Expires, Commit: m.Commit, Signer: m.Key, Programs: len(m.Programs), Program: candidate.entry, History: history.count})
}

func (o *updateOptions) resolve() error {
	var err error
	o.trustFile, err = snapshotPath(o.trustFile, false)
	if err != nil || !separateUpdateRoot(o.trustFile) {
		return errUpdatePath
	}
	if o.bundle != "" {
		o.bundle, err = storage.CanonicalDirectory(o.bundle)
		if err != nil || snapshotUnder(o.bundle, o.trustFile) || !separateUpdateRoot(filepath.Join(o.bundle, updates.ManifestName)) {
			return errUpdatePath
		}
	}
	if o.cache != "" {
		o.cache, err = snapshotPath(o.cache, false)
		if err != nil || snapshotUnder(o.cache, o.trustFile) || o.bundle != "" && (snapshotUnder(o.cache, o.bundle) || snapshotUnder(o.bundle, o.cache)) {
			return errUpdatePath
		}
		if !separateUpdateRoot(o.cache) {
			return errUpdatePath
		}
		o.cacheLocation, err = pinUpdateLocation(o.cache)
		if err != nil {
			return errUpdatePath
		}
	}
	raw, err := readUpdateFile(o.trustFile, 32<<10)
	if err != nil {
		return updates.ErrTrust
	}
	o.trust, err = updates.ReadTrust(raw, o.pin)
	return err
}

func (o updateOptions) trustUnchanged() bool {
	raw, err := readUpdateFile(o.trustFile, 32<<10)
	return err == nil && updates.Digest(raw) == o.pin
}

// Never initialize update state within a site, database directory, cache
// or another version tree.
func separateUpdateRoot(path string) bool {
	for dir := filepath.Dir(path); dir != filepath.Dir(dir); dir = filepath.Dir(dir) {
		for _, file := range []string{"site.json", "control.db", "outbox.db", "terminal-outbox.db", "agent-outbox.db", "agent-state.db", "ai-events.db", "trials.db", "publicai-budget.db", "operators.db", historyName, installReceiptName(1)} {
			if _, err := os.Lstat(filepath.Join(dir, file)); !errors.Is(err, os.ErrNotExist) {
				return false
			}
		}
	}
	return true
}

func readUpdateFile(path string, limit int64) ([]byte, error) {
	file, err := storage.OpenPrivate(path)
	if err != nil {
		return nil, errUpdatePath
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, limit+1))
	if err != nil || len(data) == 0 || int64(len(data)) > limit {
		return nil, errUpdatePath
	}
	return data, nil
}

func readUpdateInventory(root string) ([]byte, []byte, error) {
	raw, err := readUpdateFile(filepath.Join(root, updates.ProvenanceName), 64<<10)
	if err != nil {
		return nil, nil, updates.ErrRelease
	}
	sums, err := readUpdateFile(filepath.Join(root, updates.SumsName), 8<<10)
	if err != nil {
		return nil, nil, updates.ErrRelease
	}
	return raw, sums, nil
}

func (o updateOptions) prepare(ctx context.Context, stdout io.Writer) error {
	expiry, err := time.Parse(time.RFC3339, o.expires)
	if err != nil || !strings.HasSuffix(o.expires, "Z") || o.sequence == 0 {
		return errUpdateUsage
	}
	raw, sums, err := readUpdateInventory(o.bundle)
	if err != nil {
		return err
	}
	m, extra, err := updates.Prepare(raw, sums, o.trust, o.sequence, store.SchemaVersion, time.Now().UTC(), expiry)
	if err != nil {
		return err
	}
	for i, a := range m.Programs {
		size, err := inspectProgram(ctx, filepath.Join(o.bundle, a.Name), io.Discard, m.Toolchain, a)
		if err != nil {
			return err
		}
		m.Programs[i].Bytes = size
		delete(extra, a.Name)
	}
	for name, digest := range extra {
		if _, err := inspectProgram(ctx, filepath.Join(o.bundle, name), io.Discard, m.Toolchain, updates.Artifact{Name: name, SHA256: digest}); err != nil {
			return err
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if !time.Now().Before(m.Expires) {
		return updates.ErrPolicy
	}
	if !o.trustUnchanged() {
		return updates.ErrTrust
	}
	b, err := m.Bytes()
	if err != nil {
		return updates.ErrRelease
	}
	_, err = stdout.Write(b)
	return err
}

type updateCandidate struct {
	manifest                   updates.Manifest
	entry                      updates.Artifact
	trust                      updates.Trust
	raw, sig, provenance, sums []byte
}

func loadUpdate(root string, trust updates.Trust) (updateCandidate, error) {
	var c updateCandidate
	var err error
	c.trust = trust
	c.raw, c.sig, c.manifest, err = readSignedManifest(root, trust)
	if err != nil {
		return c, err
	}
	c.provenance, c.sums, err = readUpdateInventory(root)
	if err != nil {
		return c, err
	}
	if err = c.manifest.CheckInventory(c.provenance, c.sums); err != nil {
		return c, err
	}
	c.entry, err = c.manifest.Program(runtime.GOOS + "/" + runtime.GOARCH)
	return c, err
}

func readSignedManifest(root string, trust updates.Trust) ([]byte, []byte, updates.Manifest, error) {
	raw, err := readUpdateFile(filepath.Join(root, updates.ManifestName), 16<<10)
	if err != nil {
		return nil, nil, updates.Manifest{}, updates.ErrSignature
	}
	sig, err := readUpdateFile(filepath.Join(root, updates.SignatureName), 64)
	if err != nil {
		return nil, nil, updates.Manifest{}, updates.ErrSignature
	}
	m, err := updates.Authenticate(raw, sig, trust)
	return raw, sig, m, err
}

func (c updateCandidate) current() error {
	return c.manifest.Current(c.trust, control.Version, store.SchemaVersion, time.Now().UTC())
}

func (c updateCandidate) program(ctx context.Context, path string, w io.Writer) error {
	_, err := inspectProgram(ctx, path, w, c.manifest.Toolchain, c.entry)
	return err
}

// The six native programs have explicit targets. The two isolation helpers
// have fixed release asset names. Other assets are verified by digest.
func inspectProgram(ctx context.Context, path string, w io.Writer, toolchain string, a updates.Artifact) (int64, error) {
	f, err := storage.OpenPrivate(path)
	if err != nil {
		return 0, updates.ErrRelease
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || info.Size() <= 0 || info.Size() > 4<<30 || a.Target != "" && info.Size() > updates.MaxBinaryBytes || a.Bytes > 0 && info.Size() != a.Bytes {
		return 0, updates.ErrRelease
	}
	hash, err := copySiteBytes(ctx, w, f, info.Size())
	if ctx.Err() != nil {
		return 0, ctx.Err()
	}
	if err != nil || hash != a.SHA256 {
		return 0, updates.ErrRelease
	}
	if updates.CheckAssetBuild(io.NewSectionReader(f, 0, info.Size()), toolchain, a) != nil {
		return 0, updates.ErrRelease
	}
	after, err := f.Stat()
	if err != nil || after.Size() != info.Size() || !after.ModTime().Equal(info.ModTime()) {
		return 0, updates.ErrRelease
	}
	return info.Size(), nil
}
