package app

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/storage"
	"github.com/Coff0xc/sahara/internal/store"
	"github.com/Coff0xc/sahara/internal/updates"
)

var (
	errInstallUsage     = errors.New("usage: sahara update install|activate|rollback|installed --root DIR --site DIR --cache DIR --trust FILE --trust-sha256 HEX --head new|HEX [--sequence N --program-sha256 HEX --snapshot ARCHIVE --key FILE --confirm]")
	errInstallRoot      = errors.New("use a new private installation path or the matching managed root outside the site, trust material and cache")
	errInstallJournal   = errors.New("installation receipt, files, cache history or independent head mismatch; preserve all copies for verification")
	errInstallChoice    = errors.New("invalid selection or independent program digest; check staged, pending and previous sequences")
	errInstallLogin     = errors.New("remove the current user's managed login registration and resolve any conflicts before changing versions")
	errInstallSnapshot  = errors.New("require a verified encrypted snapshot matching the stopped site and current control schema")
	errInstallWrite     = errors.New("cannot commit installation safely; keep the site stopped and preserve all files and receipts")
	errInstallReconcile = errors.New("no single verified receipt matches the retained head and independently approved change; preserve the installation history")
)

const updateReconcileUsage = "sahara update reconcile --root DIR --site DIR --cache DIR --trust FILE --trust-sha256 HEX --head new|HEX --action install|activate|rollback --sequence N --program-sha256 HEX --snapshot-sha256 HEX"

type installOptions struct {
	updateOptions
	root, site, head, archive, keyFile, program string
	expectedAction, expectedSnapshot            string
	confirm                                     bool
	rootLocation                                updateLocation
	siteIdentity                                os.FileInfo
}

type installReport struct {
	Action           string            `json:"action"`
	Changed          bool              `json:"changed"`
	Installed        bool              `json:"installed"`
	Head             string            `json:"head"`
	Changes          int               `json:"changes"`
	Highest          uint64            `json:"highest_installed_sequence"`
	Pending          uint64            `json:"pending_sequence"`
	Selected         uint64            `json:"selected_sequence"`
	Previous         uint64            `json:"previous_sequence"`
	SelectedVersion  string            `json:"selected_version,omitempty"`
	CurrentPolicy    bool              `json:"selected_policy_current"`
	SelectedProgram  string            `json:"selected_program,omitempty"`
	SelectedDigest   string            `json:"selected_sha256,omitempty"`
	Target           uint64            `json:"target_sequence,omitempty"`
	Version          string            `json:"target_version,omitempty"`
	Program          *updates.Artifact `json:"verified_program,omitempty"`
	Snapshot         string            `json:"snapshot_sha256,omitempty"`
	ReconciledAction string            `json:"reconciled_action,omitempty"`
}

func runUpdateInstall(ctx context.Context, args []string, stdout, stderr io.Writer, manager loginManager) error {
	o := installOptions{updateOptions: updateOptions{op: args[0]}}
	fs := flag.NewFlagSet("update "+o.op, flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.StringVar(&o.site, "site", "", "existing managed site")
	fs.StringVar(&o.root, "root", "", "dedicated private version root")
	fs.StringVar(&o.cache, "cache", "", "original signed release cache")
	fs.StringVar(&o.trustFile, "trust", "", "private trust list")
	fs.StringVar(&o.pin, "trust-sha256", "", "independent trust fingerprint")
	fs.StringVar(&o.head, "head", "", "independently saved last receipt head, or new for the first installation")
	if o.op == "reconcile" {
		fs.StringVar(&o.expectedAction, "action", "", "independently approved last action (install, activate or rollback)")
		fs.Uint64Var(&o.sequence, "sequence", 0, "independently approved release sequence")
		fs.StringVar(&o.program, "program-sha256", "", "independently approved program digest")
		fs.StringVar(&o.expectedSnapshot, "snapshot-sha256", "", "independently retained digest of the approved encrypted snapshot")
	} else if o.op != "installed" {
		fs.Uint64Var(&o.sequence, "sequence", 0, "approved target release sequence")
		fs.StringVar(&o.program, "program-sha256", "", "independently verified target program digest")
		fs.StringVar(&o.archive, "snapshot", "", "encrypted snapshot of this stopped site")
		fs.StringVar(&o.keyFile, "key", "", "private snapshot key file")
		fs.BoolVar(&o.confirm, "confirm", false, "commit this action after preflight")
	}
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	first := o.head == "new" && (o.op == "install" || o.op == "reconcile" && o.expectedAction == "install")
	if fs.NArg() != 0 || o.root == "" || o.site == "" || o.cache == "" || o.trustFile == "" || !proofDigest(o.pin) || !first && !proofDigest(o.head) {
		return errInstallUsage
	}
	if o.op == "reconcile" {
		if o.sequence == 0 || !proofDigest(o.program) || !proofDigest(o.expectedSnapshot) || (o.expectedAction != "install" && o.expectedAction != "activate" && o.expectedAction != "rollback") {
			return errors.New("usage: " + updateReconcileUsage)
		}
	} else if o.op != "installed" && (o.sequence == 0 || !proofDigest(o.program) || !strings.HasSuffix(o.archive, ".tar.age") || !strings.HasSuffix(o.keyFile, ".key")) {
		return errInstallUsage
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := o.paths(); err != nil {
		return err
	}
	return o.apply(ctx, stdout, manager)
}

func (o *installOptions) paths() error {
	if err := o.resolve(); err != nil {
		return err
	}
	var err error
	o.site, err = storage.CanonicalDirectory(o.site)
	if err != nil {
		return errInstallRoot
	}
	o.siteIdentity, err = fleetDirectoryIdentity(o.site)
	if err != nil {
		return errInstallRoot
	}
	o.root, err = snapshotPath(o.root, o.head == "new" && o.op != "reconcile")
	if err != nil || !separateUpdateRoot(o.root) {
		return errInstallRoot
	}
	o.rootLocation, err = pinUpdateLocation(o.root)
	if err != nil {
		return errInstallRoot
	}
	paths := []string{o.site, o.root, o.cache, o.trustFile}
	if o.op != "installed" && o.op != "reconcile" {
		for _, p := range []*string{&o.archive, &o.keyFile} {
			*p, err = snapshotPath(*p, false)
			if err != nil {
				return errInstallRoot
			}
			paths = append(paths, *p)
		}
	}
	for i, a := range paths {
		for _, b := range paths[i+1:] {
			if snapshotUnder(a, b) || snapshotUnder(b, a) {
				return errInstallRoot
			}
		}
	}
	return nil
}

func (o installOptions) unchanged(h updateHistory) bool {
	return o.rootLocation.unchanged() && fleetDirectoryUnchanged(o.site, o.siteIdentity) && h.unchanged()
}

func (o installOptions) target(ctx context.Context, h updateHistory, s installState) (updateCandidate, error) {
	var c updateCandidate
	var err error
	switch o.op {
	case "install":
		if o.sequence != h.latest.Sequence || o.sequence <= s.highest {
			return c, updates.ErrReplay
		}
		c, err = o.stagedProgram(ctx, h)
		if err != nil {
			return c, err
		}
		parent := o.root
		if o.head == "new" {
			parent = filepath.Dir(parent)
		}
		space, err := storage.Available(parent)
		if err != nil || space < c.entry.Bytes+(1<<20) {
			return c, errInstallWrite
		}
	case "activate", "rollback":
		if o.op == "activate" && (s.pending != o.sequence || h.latest.Sequence != o.sequence) ||
			o.op == "rollback" && (s.previous != o.sequence || s.pending != 0) {
			return c, errInstallChoice
		}
		if o.op == "activate" {
			if _, err := o.stagedProgram(ctx, h); err != nil {
				return c, err
			}
		}
		c, err = o.localRelease(o.sequence, h.records[o.sequence])
		if err != nil {
			return c, err
		}
	default:
		return c, errInstallUsage
	}
	if o.program != c.entry.SHA256 {
		return c, errInstallChoice
	}
	return c, o.authorize(c)
}

func (o installOptions) stagedProgram(ctx context.Context, h updateHistory) (updateCandidate, error) {
	dir := candidateDir(o.cache, o.sequence)
	c, err := loadUpdate(dir, o.trust)
	if err != nil || c.manifest.Sequence != o.sequence || updates.Digest(c.raw) != h.digest {
		return c, errUpdateCache
	}
	return c, c.program(ctx, filepath.Join(dir, stagedName), io.Discard)
}

func (o installOptions) authorize(c updateCandidate) error {
	if o.op == "rollback" {
		return c.manifest.CheckInstalled(o.trust, store.SchemaVersion, time.Now().UTC())
	}
	return c.current()
}

func (o *installOptions) copyRelease(ctx context.Context, c updateCandidate) error {
	if o.head == "new" {
		if !o.rootLocation.mkdir() || syncUpdateDir(filepath.Dir(o.root)) != nil {
			return errInstallWrite
		}
	}
	dir := filepath.Join(o.root, installDir(o.sequence))
	release, err := pinUpdateLocation(dir)
	if err != nil || !o.rootLocation.unchanged() || !os.SameFile(o.rootLocation.dir, release.parent) || !release.mkdir() {
		return errInstallWrite
	}
	stable := func() bool { return o.rootLocation.unchanged() && release.unchanged() }
	for name, data := range map[string][]byte{updates.ManifestName: c.raw, updates.SignatureName: c.sig, updates.ProvenanceName: c.provenance, updates.SumsName: c.sums} {
		if ctx.Err() != nil || !stable() || privatefile.WriteExclusive(filepath.Join(dir, name), data) != nil {
			return errInstallWrite
		}
	}
	dst := filepath.Join(o.root, installProgram(o.sequence))
	if !stable() {
		return errInstallWrite
	}
	f, err := privatefile.CreateExclusive(dst)
	if err != nil {
		return errInstallWrite
	}
	copyErr := c.program(ctx, filepath.Join(candidateDir(o.cache, o.sequence), stagedName), f)
	if copyErr == nil && runtime.GOOS != "windows" {
		copyErr = f.Chmod(0700)
	}
	if errors.Join(copyErr, f.Sync(), f.Close()) != nil || !stable() || syncUpdateDir(dir) != nil || syncUpdateDir(o.root) != nil {
		return errInstallWrite
	}
	return nil
}

func (o installOptions) checkSnapshot(ctx context.Context, source siteManifest) (string, error) {
	pass, err := snapshotPassphrase(o.keyFile)
	if err != nil {
		return "", errInstallSnapshot
	}
	digest, err := retentionDigest(ctx, o.archive)
	if err != nil {
		return "", errInstallSnapshot
	}
	restored, err := checkSiteSnapshot(ctx, o.archive, "", pass)
	if err != nil || !restored.equal(source) {
		return "", errInstallSnapshot
	}
	return digest, nil
}

func (o installOptions) apply(ctx context.Context, stdout io.Writer, manager loginManager) error {
	if !fleetDirectoryUnchanged(o.site, o.siteIdentity) || !o.rootLocation.unchanged() {
		return errInstallRoot
	}
	supervisor, err := lockSupervisor(o.site, true)
	if err != nil {
		return err
	}
	defer supervisor()
	release, err := stopGuard(o.site)
	if err != nil {
		return err
	}
	defer release()
	site, err := readLocalSite(o.site)
	if err != nil {
		return errSnapshotScope
	}
	hub, err := site.roleConfig(o.site, "control")
	if err != nil || len(hub.AuditKey) < 32 {
		return errSnapshotScope
	}
	h, unlock, err := o.history(ctx)
	if err != nil {
		return err
	}
	defer unlock()
	if h.count == 0 {
		return errUpdateCache
	}
	s, err := o.readInstall(ctx, h, hub.AuditKey)
	if err != nil {
		return err
	}
	report := installReport{Action: o.op}
	if o.op == "reconcile" {
		release := s.releases[s.last.Sequence]
		program, err := release.Program(runtime.GOOS + "/" + runtime.GOARCH)
		if err != nil {
			return errInstallReconcile
		}
		report.ReconciledAction, report.Target, report.Version, report.Program, report.Snapshot = s.last.Action, s.last.Sequence, s.last.Version, &program, s.last.Snapshot
	} else if o.op != "installed" {
		if err := o.change(ctx, manager, h, &s, hub.AuditKey, &report); err != nil {
			return err
		}
	}
	if !o.unchanged(h) {
		return errInstallJournal
	}
	if !o.trustUnchanged() {
		return updates.ErrTrust
	}
	report.Installed, report.Head, report.Changes = s.highest != 0, s.last.Head, s.last.Number
	report.Highest, report.Pending, report.Selected, report.Previous = s.highest, s.pending, s.selected, s.previous
	if s.selected != 0 {
		m := s.releases[s.selected]
		report.SelectedVersion = m.Version
		if m.CheckInstalled(o.trust, store.SchemaVersion, time.Now().UTC()) == nil {
			report.CurrentPolicy = true
			a, _ := m.Program(runtime.GOOS + "/" + runtime.GOARCH)
			report.SelectedProgram = filepath.ToSlash(installProgram(s.selected))
			report.SelectedDigest = a.SHA256
		}
	}
	return json.NewEncoder(stdout).Encode(report)
}

func (o *installOptions) change(ctx context.Context, manager loginManager, h updateHistory, s *installState, key string, report *installReport) error {
	c, err := o.target(ctx, h, *s)
	if err != nil {
		return err
	}
	clear := func() bool {
		status := retirementLoginState(manager, o.site)
		return status == "absent" || status == "unsupported"
	}
	if !clear() {
		return errInstallLogin
	}
	source, err := inventorySite(ctx, o.site)
	if err != nil || source.Schema != store.SchemaVersion || validateSnapshotSite(ctx, o.site, source) != nil {
		return errInstallSnapshot
	}
	keyInput, err := readUpdateFile(o.keyFile, 44)
	if err != nil {
		return errInstallSnapshot
	}
	digest, err := o.checkSnapshot(ctx, source)
	if err != nil {
		return err
	}
	report.Target, report.Version, report.Program, report.Snapshot = o.sequence, c.manifest.Version, &c.entry, digest
	if err := ctx.Err(); err != nil {
		return err
	}
	if !o.unchanged(h) {
		return errInstallJournal
	}
	if !o.trustUnchanged() {
		return updates.ErrTrust
	}
	if o.confirm && o.op == "install" {
		if err := o.copyRelease(ctx, c); err != nil {
			return err
		}
	}
	after, err := inventorySite(ctx, o.site)
	hash, digestErr := retentionDigest(ctx, o.archive)
	currentKey, keyErr := readUpdateFile(o.keyFile, 44)
	if err != nil || !source.unchanged(after) || digestErr != nil || hash != digest || keyErr != nil || updates.Digest(currentKey) != updates.Digest(keyInput) {
		return errInstallSnapshot
	}
	if o.confirm || o.op != "install" {
		c, err = o.localRelease(o.sequence, h.records[o.sequence])
		if err != nil || c.program(ctx, filepath.Join(o.root, installProgram(o.sequence)), io.Discard) != nil {
			return errInstallJournal
		}
	}
	if err := o.authorize(c); err != nil {
		return err
	}
	if !o.trustUnchanged() {
		return updates.ErrTrust
	}
	if !clear() {
		return errInstallLogin
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if !o.unchanged(h) {
		return errInstallJournal
	}
	r := installReceipt{Number: s.last.Number + 1, When: time.Now().UTC(), Action: o.op, Sequence: o.sequence, Version: c.manifest.Version, Schema: c.manifest.Schema,
		Manifest: updates.Digest(c.raw), Program: c.entry.SHA256, Snapshot: digest, Trust: o.pin, Previous: s.last.Head}
	r.Head = o.signReceipt(r, key)
	next := *s
	next.releases = maps.Clone(s.releases)
	if err := next.advance(r, c.manifest); err != nil {
		return err
	}
	if !o.confirm {
		return nil
	}
	raw, _ := json.Marshal(r)
	if !o.unchanged(h) || privatefile.WriteExclusive(filepath.Join(o.root, installReceiptName(r.Number)), raw) != nil || syncUpdateDir(o.root) != nil {
		return errInstallWrite
	}
	o.head = r.Head
	committed, err := o.readInstall(ctx, h, key)
	if err != nil {
		return errInstallWrite
	}
	*s, report.Changed = committed, true
	return nil
}
