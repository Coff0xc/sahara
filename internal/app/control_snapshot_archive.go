package app

import (
	"context"
	"os"
	"path/filepath"
	"time"

	"github.com/Coff0xc/sahara/internal/privatefile"
)

func (o *controlSnapshot) create(ctx context.Context) (err error) {
	release, err := controlProfileLease(o.root, true)
	if err != nil {
		return errControlSnapshotBusy
	}
	defer release()
	body := baselineBody{NoOperators: o.noOps, NoServices: o.noServices}
	m, err := inventoryControl(ctx, o.root, body, true)
	if err != nil {
		return err
	}
	v, err := o.inspect(ctx, o.root, body, false)
	if err != nil {
		return err
	}
	o.describe(m)
	o.report.Created = nil
	o.report.Status = "preview"
	parent := filepath.Dir(o.archive)
	if !retentionSpace(parent, o.report.Bytes+(o.report.Bytes>>10)+(32<<20), v.reserve) {
		return errControlSnapshotSpace
	}
	same := func() bool {
		pass, err := snapshotPassphrase(o.key)
		if err != nil || pass != o.pass {
			return false
		}
		now, err := inventoryControl(ctx, o.root, body, true)
		return err == nil && m.unchanged(now) && ctx.Err() == nil
	}
	if !same() {
		return errSnapshotChanged
	}
	if !o.apply {
		return nil
	}
	stage, err := privatefile.MkdirTemp(parent, ".sahara-control-cipher-")
	if err != nil {
		return errControlSnapshotOutput
	}
	defer func() {
		if os.RemoveAll(stage) != nil {
			err = errControlSnapshotOutput
		}
	}()
	temp := filepath.Join(stage, "snapshot.tar.age")
	if err = encodeSiteArchive(ctx, o.root, temp, o.pass, m); err != nil {
		return err
	}
	checked, err := decodeScopedArchive(ctx, temp, "", o.pass, controlArchiveScope)
	if err != nil || !m.equal(checked) || !m.Created.Equal(checked.Created) {
		return errControlSnapshotArchive
	}
	pin, err := retentionDigest(ctx, temp)
	if err != nil || !same() {
		return errSnapshotChanged
	}
	if privatefile.Publish(temp, o.archive) != nil {
		return errControlSnapshotOutput
	}
	o.report.ArchiveVerified = true
	o.report.ArchiveDigest = pin
	o.report.Created = &m.Created
	o.report.Status = "created"
	return nil
}

func (o *controlSnapshot) witnessBody() (baselineBody, error) {
	pub, err := o.witness.public()
	if err != nil {
		return baselineBody{}, errBaselineReceipt
	}
	b, err := o.witness.read(pub, time.Now().UTC())
	if err != nil {
		return baselineBody{}, err
	}
	if b.Kind != "standalone" {
		return baselineBody{}, errBaselineReceipt
	}
	return b, nil
}

func (o *controlSnapshot) check(ctx context.Context) (err error) {
	var body baselineBody
	if o.op == "restore" {
		body, err = o.witnessBody()
		if err != nil {
			return err
		}
	}
	archive, err := readRetentionInput(ctx, o.archive, controlCipherLimit)
	if err != nil || archive.hash != o.pin {
		return errControlSnapshotArchive
	}
	same := func() bool {
		pass, err := snapshotPassphrase(o.key)
		return err == nil && pass == o.pass && archive.unchanged(ctx) && ctx.Err() == nil
	}
	m, err := decodeScopedArchive(ctx, o.archive, "", o.pass, controlArchiveScope)
	if err != nil || !same() {
		return errControlSnapshotArchive
	}
	o.describe(m)
	o.report.ArchiveVerified = true
	o.report.ArchiveDigest = archive.hash
	o.report.Status = "archive_only"
	if o.output == "" {
		return nil
	}
	if o.op == "restore" {
		if body.NoOperators == o.report.OperatorDB || body.NoServices == o.report.Services {
			return errBaselineReceipt
		}
	} else {
		body.NoOperators, body.NoServices = !o.report.OperatorDB, !o.report.Services
	}
	if !retentionSpace(filepath.Dir(o.output), archive.info.Size()*2, 64<<20) {
		return errControlSnapshotSpace
	}
	if privatefile.Mkdir(o.output) != nil {
		return errControlSnapshotOutput
	}
	stage, err := privatefile.MkdirTemp(o.output, ".sahara-control-isolated-")
	if err != nil {
		return errControlSnapshotOutput
	}
	defer func() {
		if os.RemoveAll(stage) != nil {
			err = errControlSnapshotOutput
		}
	}()
	extracted, err := decodeScopedArchive(ctx, o.archive, stage, o.pass, controlArchiveScope)
	if err != nil || !m.equal(extracted) || !m.Created.Equal(extracted.Created) {
		return errControlSnapshotArchive
	}
	before, err := inventoryControl(ctx, stage, body, false)
	if err != nil || !m.equal(before) {
		return errControlSnapshotArchive
	}
	src, err := o.inspect(ctx, stage, body, false)
	if err != nil {
		return err
	}
	current, err := inventoryControl(ctx, stage, body, false)
	if err != nil || !before.unchanged(current) || !same() {
		return errSnapshotChanged
	}
	if o.op == "verify" {
		o.report.Status = "inspected_without_authorization"
		return nil
	}
	if !retentionSpace(stage, archive.info.Size(), src.reserve) {
		return errControlSnapshotSpace
	}
	if _, err = o.witnessBody(); err != nil {
		return err
	}
	if renewSnapshotControl(ctx, "", filepath.Join(stage, "control.db"), false) != nil {
		return errControlUpgradeReconcile
	}
	after, err := inventoryControl(ctx, stage, body, false)
	if err != nil {
		return err
	}
	dst, err := o.inspect(ctx, stage, body, true)
	if err != nil {
		return err
	}
	if !compareRenewedControl(src, dst, before, after) {
		return errControlUpgradeReconcile
	}
	current, err = inventoryControl(ctx, stage, body, false)
	if err != nil || !after.unchanged(current) || !same() {
		return errSnapshotChanged
	}
	if _, err = o.witnessBody(); err != nil {
		return err
	}
	if err = o.publish(ctx, stage, after); err != nil {
		return err
	}
	o.report.Status = "restored_isolated"
	o.report.StreamRenewed = true
	o.report.Matched = len(src.hub.rows.Tables)
	o.report.At, o.report.Expires, o.report.Sequence = &body.Captured, &body.Expires, body.Sequence
	return nil
}

// Keep the configuration out of the published directory until all data has
// been checked. Never delete or replace a pre-existing destination.
func (o *controlSnapshot) publish(ctx context.Context, stage string, m siteManifest) error {
	publish := func(name string) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		from, to := filepath.Join(stage, filepath.FromSlash(name)), filepath.Join(o.output, filepath.FromSlash(name))
		if privatefile.CheckDirectory(o.output) != nil || privatefile.MkdirAll(filepath.Dir(to)) != nil || privatefile.CheckDirectory(filepath.Dir(to)) != nil ||
			privatefile.Publish(from, to) != nil || os.Remove(from) != nil {
			return errControlSnapshotOutput
		}
		return nil
	}
	for _, entry := range m.Files {
		if entry.Name != ".env" && entry.Name != "control.db" {
			if err := publish(entry.Name); err != nil {
				return err
			}
		}
	}
	if _, err := o.witnessBody(); err != nil {
		return err
	}
	if err := publish("control.db"); err != nil {
		return err
	}
	if _, err := o.witnessBody(); err != nil {
		return err
	}
	if err := publish(".env"); err != nil {
		return err
	}
	// The database flush can take long enough for a short witness window to
	// elapse. Only report a successful isolated copy with a still-valid receipt.
	if err := ctx.Err(); err != nil {
		return err
	}
	_, err := o.witnessBody()
	return err
}
