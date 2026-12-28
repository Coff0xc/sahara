package app

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"time"

	"filippo.io/age"
	"github.com/Coff0xc/sahara/internal/fleet"
	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/storage"
)

const (
	fleetColdFormat = "sahara-fleet-queues-v1"
	fleetColdMax    = 2 << 30
	fleetAuthorized = "fleet-authorized"
)

var (
	errFleetColdArchive = errors.New("device backup failed authentication, size, enrollment or queue checks; preserve the original backup and offline records")
	errFleetColdStorage = errors.New("device recovery requires private local space for both queues (up to 2 GiB total) and 64 MiB in reserve")
	errFleetColdCleanup = errors.New("private temporary directory cleanup could not be confirmed; preserve the remaining materials and check actual recovery status")
	fleetColdNames      = [3]string{fleetNodeManifest, "sensor/outbox.db", "terminal/terminal-outbox.db"}
)

func (d fleetDevice) coldInventory(ctx context.Context) (siteManifest, error) {
	m := siteManifest{Format: fleetColdFormat, Schema: 1, Created: time.Now().UTC(), source: map[string]os.FileInfo{}}
	var n int64
	for i, name := range fleetColdNames {
		path := filepath.Join(d.root, filepath.FromSlash(name))
		info, err := privatefile.StatRegular(path)
		if err != nil || info.Size() < 1 || info.Size() > fleetColdMax-n || i == 0 && info.Size() > 4096 {
			return siteManifest{}, errFleetColdArchive
		}
		n += info.Size()
		if i > 0 && !cleanLocalDatabase(path) {
			return siteManifest{}, errFleetHot
		}
		hash, err := retentionDigest(ctx, path)
		if err != nil {
			return siteManifest{}, errFleetColdArchive
		}
		m.Files = append(m.Files, siteEntry{Name: name, Size: info.Size(), Hash: hash})
		m.source[name] = info
	}
	return m, nil
}

// The X25519 device identity never enters the archive. The existing age
// scrypt writer authenticates both the encrypted manifest and both queues;
// possession of just the public recipient cannot forge a backup.
func fleetPass(identity string) string { return "sahara/fleet/cold/v1:" + identity }

func coldExtract(ctx context.Context, path, stage, identity, digest string) (siteManifest, error) {
	var empty siteManifest
	f, err := storage.OpenPrivate(path)
	if err != nil {
		return empty, errFleetPath
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || info.Size() <= 0 || info.Size() > fleetColdMax+(4<<20) {
		return empty, errFleetColdArchive
	}
	hash, err := copySiteBytes(ctx, io.Discard, f, info.Size())
	if err != nil || hash != digest {
		return empty, errFleetColdArchive
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return empty, errFleetColdArchive
	}
	free, err := storage.Available(stage)
	if err != nil || free-info.Size() < 64<<20 {
		return empty, errFleetColdStorage
	}
	key, err := age.NewScryptIdentity(fleetPass(identity))
	if err != nil {
		return empty, errFleetColdArchive
	}
	key.SetMaxWorkFactor(snapshotWorkFactor)
	ciphertext := &io.LimitedReader{R: f, N: info.Size()}
	cipherDigest := sha256.New()
	plaintext, err := age.Decrypt(io.TeeReader(ciphertext, cipherDigest), key)
	if err != nil {
		return empty, errFleetColdArchive
	}
	tr := tar.NewReader(plaintext)
	next := func(name string, limit int64) (int64, error) {
		h, err := tr.Next()
		if err != nil || h.Name != name || h.Linkname != "" || h.Typeflag != tar.TypeReg || h.Mode != 0600 || h.Size < 1 || h.Size > limit {
			return 0, errFleetColdArchive
		}
		return h.Size, nil
	}
	if _, err := next("manifest.json", 8192); err != nil {
		return empty, err
	}
	raw, err := io.ReadAll(tr)
	var m siteManifest
	if err != nil || !decodeFleetJSON(raw, &m) || m.Format != fleetColdFormat || m.Schema != 1 || m.Created.IsZero() || m.Created.After(time.Now().UTC()) || len(m.Files) != len(fleetColdNames) {
		return empty, errFleetColdArchive
	}
	canonical, _ := json.Marshal(m)
	if !bytes.Equal(raw, canonical) {
		return empty, errFleetColdArchive
	}
	remaining := min(int64(fleetColdMax), info.Size())
	for i, name := range fleetColdNames {
		e := m.Files[i]
		if e.Name != name || e.Size <= 0 || e.Size > remaining || i == 0 && e.Size > 4096 || len(e.Hash) != 64 {
			return empty, errFleetColdArchive
		}
		n, err := next(name, e.Size)
		if err != nil || n != e.Size {
			return empty, errFleetColdArchive
		}
		path := filepath.Join(stage, filepath.FromSlash(name))
		if privatefile.MkdirAll(filepath.Dir(path)) != nil {
			return empty, errFleetPath
		}
		file, err := privatefile.CreateExclusive(path)
		if err != nil {
			return empty, errFleetPath
		}
		sum, err := copySiteBytes(ctx, file, tr, n)
		if errors.Join(err, file.Sync(), file.Close()) != nil || sum != e.Hash {
			return empty, errFleetColdArchive
		}
		remaining -= n
	}
	if _, err := tr.Next(); err != io.EOF {
		return empty, errFleetColdArchive
	}
	// Drain through the authenticated end-of-stream, not merely the TAR footer.
	if n, err := io.ReadFull(plaintext, make([]byte, 1)); n != 0 || err != io.EOF {
		return empty, errFleetColdArchive
	}
	if ciphertext.N != 0 || hex.EncodeToString(cipherDigest.Sum(nil)) != digest {
		return empty, errFleetColdArchive
	}
	after, err := privatefile.StatRegular(path)
	if err != nil || !os.SameFile(info, after) || info.Size() != after.Size() || !info.ModTime().Equal(after.ModTime()) {
		return empty, errFleetColdArchive
	}
	return m, nil
}

func coldReceipt(stage string, m siteManifest) (fleetReceipt, error) {
	var r fleetReceipt
	raw, err := readUpdateFile(filepath.Join(stage, fleetNodeManifest), 4096)
	if err != nil || !decodeFleetJSON(raw, &r) || r.Format != fleetNodeFormat || r.Installed <= 0 || r.Installed > m.Created.Unix() || !r.validReferences() {
		return fleetReceipt{}, errFleetColdArchive
	}
	return r, nil
}

func (d fleetDevice) coldCheck(ctx context.Context) (map[string]fleetQueueDepth, error) {
	depths := map[string]fleetQueueDepth{}
	for _, role := range fleetRoles {
		n, err := d.queue(ctx, role)
		if err != nil {
			return nil, err
		}
		depths[role] = n
	}
	return depths, nil
}

func (c *fleetCold) backup(ctx context.Context) (out fleetColdReport, retErr error) {
	d, err := openFleetDevice(c.node, c.identity, time.Now())
	if err != nil {
		return out, err
	}
	for _, role := range fleetRoles {
		release, err := d.lock(role)
		if err != nil {
			return out, err
		}
		defer release()
		if err := d.inspect(role); err != nil {
			return out, err
		}
	}
	release, err := d.reserve()
	if err != nil {
		return out, err
	}
	defer release()
	m, err := d.coldInventory(ctx)
	if err != nil {
		return out, err
	}
	if _, err := d.coldCheck(ctx); err != nil {
		return out, err
	}
	if !c.archiveOutput.unchanged(true) || !d.unchanged() {
		return out, errFleetPath
	}
	stage, err := privatefile.MkdirTemp(filepath.Dir(c.archive), ".fleet-backup-")
	if err != nil {
		return out, errFleetPath
	}
	stageID, err := fleetDirectoryIdentity(stage)
	if err != nil {
		return out, errFleetColdCleanup
	}
	defer func() {
		if !fleetDirectoryUnchanged(stage, stageID) || os.RemoveAll(stage) != nil {
			retErr = errors.Join(retErr, errFleetColdCleanup)
		}
	}()
	temp := filepath.Join(stage, "device.tar.age")
	if err := encodeSiteArchive(ctx, d.root, temp, fleetPass(c.identity), m); err != nil {
		return out, errFleetColdStorage
	}
	digest, err := retentionDigest(ctx, temp)
	if err != nil {
		return out, errFleetColdArchive
	}
	recovered, err := coldExtract(ctx, temp, stage, c.identity, digest)
	if err != nil {
		return out, err
	}
	receipt, err := coldReceipt(stage, recovered)
	if err != nil || !m.equal(recovered) || !m.Created.Equal(recovered.Created) || receipt != d.receipt {
		return out, errFleetColdArchive
	}
	copy := d
	copy.root = stage
	pending, err := copy.coldCheck(ctx)
	if err != nil {
		return out, err
	}
	after, err := d.coldInventory(ctx)
	if err != nil || !m.unchanged(after) {
		return out, errSnapshotChanged
	}
	final, err := openFleetDevice(c.node, c.identity, time.Now())
	if err != nil || final.receipt != d.receipt || ctx.Err() != nil || !d.unchanged() || !fleetDirectoryUnchanged(stage, stageID) {
		return out, errFleetColdArchive
	}
	for _, role := range fleetRoles {
		if d.inspect(role) != nil {
			return out, errFleetColdArchive
		}
	}
	if !c.archiveOutput.unchanged(true) || privatefile.Publish(temp, c.archive) != nil || !c.archiveOutput.unchanged(false) || syncUpdateDir(filepath.Dir(c.archive)) != nil {
		return out, errFleetPath
	}
	return fleetColdReport{State: "verified", Archive: digest, Created: m.Created, Pending: pending}, nil
}

// Cold storage includes no encrypted enrollment, private SSH key, policy
// cache or reusable token. The original protected batch serves only to
// authenticate the recipient, address, static configuration and evidence.
func (c *fleetCold) recoverQueues(ctx context.Context, stage string, b fleet.Batch) (fleetDevice, siteManifest, fleetColdReport, error) {
	var d fleetDevice
	var out fleetColdReport
	m, err := coldExtract(ctx, c.archive, stage, c.identity, c.confirm)
	if err != nil {
		return d, m, out, err
	}
	r, err := coldReceipt(stage, m)
	if err != nil || r.ID != c.id || r.Origin != b.Origin {
		return d, m, out, errFleetColdArchive
	}
	original := r.SHA256
	if r.Initial != "" {
		original = r.Initial
	}
	for _, item := range b.Nodes {
		if item.ID != r.ID || item.SHA256 != original {
			continue
		}
		bundle, err := fleet.Open(item.Bundle, c.identity, original, c.id, c.origin, time.Unix(b.Created, 0))
		if err != nil || bundle.BatchID != b.BatchID || !bytes.Equal(bundle.CA, c.ca) || bundle.Recipient != item.Recipient || r.Installed < b.Created {
			return d, m, out, errFleetColdArchive
		}
		d = fleetDevice{root: stage, receipt: r, bundle: bundle}
		pending, err := d.coldCheck(ctx)
		if err != nil {
			return d, m, out, err
		}
		out = fleetColdReport{State: "verified", Archive: c.confirm, Created: m.Created, Pending: pending}
		return d, m, out, nil
	}
	return d, m, out, errFleetColdArchive
}
