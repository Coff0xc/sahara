package app

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"time"

	"github.com/Coff0xc/sahara/internal/control"
	"github.com/Coff0xc/sahara/internal/store"
	"github.com/Coff0xc/sahara/internal/updates"
)

// Report only authenticated release metadata after checking the local
// program. Never project arguments, paths, signer IDs, digests or receipts.
type preflightVersion struct {
	State    string `json:"state"`
	Version  string `json:"version,omitempty"`
	Sequence uint64 `json:"sequence,omitempty"`
	Schema   int    `json:"schema,omitempty"`
	Expires  string `json:"expires_at,omitempty"`
}

func updatePolicy(m updates.Manifest, trust updates.Trust, installed bool, now time.Time) preflightVersion {
	if m.Sequence == 0 {
		return preflightVersion{State: "not_registered"}
	}
	v := preflightVersion{State: "current", Version: m.Version, Sequence: m.Sequence, Schema: m.Schema, Expires: m.Expires.Format(time.RFC3339)}
	switch {
	case m.Schema != store.SchemaVersion:
		v.State = "schema_mismatch"
	case now.Before(m.Issued):
		v.State = "future"
	case !now.Before(m.Expires):
		v.State = "expired"
	case m.CheckInstalled(trust, store.SchemaVersion, now) != nil:
		v.State = "inactive_key"
	case !installed && m.Current(trust, control.Version, store.SchemaVersion, now) != nil:
		v.State = "not_newer"
	}
	return v
}

func (o preflightOptions) materials(ctx context.Context, r *preflightReport, audit string) {
	if !preflightPath(o.cache, true) || !preflightPath(o.trustFile, false) || !separateUpdateRoot(o.trustFile) ||
		o.bundle != "" && (!preflightPath(o.bundle, false) || !separateUpdateRoot(filepath.Join(o.bundle, updates.ManifestName))) ||
		o.root != "" && !preflightPath(o.root, true) ||
		!separateBackupPaths(o.site, o.cache, o.trustFile, o.bundle, o.root) {
		r.block("material_paths")
		return
	}
	var err error
	if o.root == "" {
		err = o.resolve()
	} else {
		err = o.paths()
	}
	if err != nil {
		switch {
		case errors.Is(err, updates.ErrTrust):
			r.block("trust")
		case errors.Is(err, errInstallRoot):
			r.block("root")
		default:
			r.block("material_paths")
		}
		return
	}
	r.Trust = "matched"
	// history() can create a directory only for the staging operation.
	// Keep the read-only operation fixed until after its shared lease.
	h, unlock, err := o.history(ctx)
	if err != nil {
		r.block("cache")
		return
	}
	defer unlock()
	r.Cache = "checked"
	r.StagedCount = h.count
	if h.count == 0 {
		r.Cache = "not_registered"
		r.Staged.State = "not_registered"
	} else {
		latest := o.installOptions
		latest.sequence = h.latest.Sequence
		if _, err := latest.stagedProgram(ctx, h); err != nil {
			r.block("cached_program")
		} else {
			r.Staged = updatePolicy(h.latest, o.trust, false, time.Now().UTC())
			if r.Staged.State != "current" {
				r.note("staged_policy")
			}
		}
	}
	var stageBytes int64
	if o.bundle != "" {
		stageBytes = o.checkBundle(ctx, h, r)
	}
	cache := o.cache
	if _, err := os.Lstat(cache); errors.Is(err, os.ErrNotExist) {
		cache = filepath.Dir(cache)
	}
	r.space("cache", cache, stageBytes)
	if o.root != "" && ctx.Err() == nil {
		o.ledger(ctx, h, r, audit)
	}
	if !o.trustUnchanged() || !h.unchanged() {
		r.block("changed")
	}
}

func (o preflightOptions) checkBundle(ctx context.Context, h updateHistory, r *preflightReport) int64 {
	c, err := loadUpdate(o.bundle, o.trust)
	if errors.Is(err, updates.ErrSignature) {
		r.block("signature")
		return 0
	}
	if err != nil || c.program(ctx, filepath.Join(o.bundle, c.entry.Name), io.Discard) != nil {
		r.block("bundle")
		return 0
	}
	r.Bundle = updatePolicy(c.manifest, o.trust, false, time.Now().UTC())
	switch {
	case h.count > 0 && updates.Digest(c.raw) == h.digest:
		// The same delivery can be included while planning installation.
		// verify/stage must still reject replay of the cached release.
		r.Delivery = "already_staged"
		r.note("already_staged")
	case h.count > 0 && c.manifest.Follows(h.latest) != nil:
		r.Delivery = "replay"
		r.block("replay")
	case h.count >= maxHistory:
		r.Delivery = "full"
		r.block("capacity")
	default:
		r.Delivery = "new"
	}
	if r.Bundle.State != "current" {
		r.block("bundle_policy")
	}
	if r.Delivery == "new" {
		return c.entry.Bytes + (1 << 20)
	}
	return 0
}

func (o preflightOptions) ledger(ctx context.Context, h updateHistory, r *preflightReport, audit string) {
	s, err := o.readInstall(ctx, h, audit)
	if err != nil {
		r.block("journal")
		return
	}
	dir := o.root
	r.Root = "checked"
	if o.head == "new" {
		dir = filepath.Dir(dir)
		r.Root = "not_registered"
	}
	r.Highest = s.highest
	now := time.Now().UTC()
	r.Selected = updatePolicy(s.releases[s.selected], o.trust, true, now)
	r.Pending = updatePolicy(s.releases[s.pending], o.trust, false, now)
	r.Previous = updatePolicy(s.releases[s.previous], o.trust, true, now)
	if s.selected != 0 {
		a, _ := s.releases[s.selected].Program(runtime.GOOS + "/" + runtime.GOARCH)
		r.Program = preflightProgram(ctx, a.SHA256)
		if r.Selected.State != "current" {
			r.note("selection_policy")
		}
	} else {
		r.Program = "not_applicable"
	}
	if s.pending != 0 && s.pending != h.latest.Sequence {
		r.note("superseded")
	}
	if s.previous != 0 && s.pending != 0 {
		r.note("pending")
	}
	if s.last.Number >= maxInstallChanges {
		r.block("capacity")
	}
	var minimum int64
	if h.latest.Sequence > s.highest && r.Staged.State == "current" {
		entry, _ := h.latest.Program(runtime.GOOS + "/" + runtime.GOARCH)
		if o.action == "" || o.action == "install" {
			minimum = entry.Bytes + (1 << 20)
		}
	}
	r.space("versions", dir, minimum)
	if o.action != "" {
		// Reuse exact version-choice rules. Never call apply, change, stage
		// or the snapshot machinery, even with confirmation disabled.
		o.op = o.action
		r.Target = "blocked"
		switch {
		case h.count == 0:
			r.block("stage_first")
		case o.head == "new" && o.op != "install":
			r.block("choice")
		case r.Delivery == "new" && o.op != "rollback":
			r.block("stage_first")
		default:
			_, err := o.target(ctx, h, s)
			switch {
			case err == nil:
				r.Target = "matched"
			case errors.Is(err, updates.ErrPolicy):
				r.block("target_policy")
			case errors.Is(err, errInstallWrite):
				r.block("space")
			case errors.Is(err, updates.ErrReplay):
				r.block("sequence")
			default:
				r.block("choice")
			}
		}
	}
	// The version directory can change independently while the cache
	// lease is held. Detect an installation or selection committed mid-read.
	if o.head == "new" {
		if _, err := os.Lstat(o.root); !errors.Is(err, os.ErrNotExist) {
			r.block("changed")
		}
	} else if n, err := installCount(o.root, maxHistory+maxInstallChanges); err != nil || n != s.last.Number+len(s.releases) {
		r.block("changed")
	}
	if !o.unchanged(h) {
		r.block("changed")
	}
}
