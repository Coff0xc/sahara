package app

import (
	"bytes"
	"context"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"time"

	"github.com/Coff0xc/sahara/internal/fleet"
	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/sensor"
	"github.com/Coff0xc/sahara/internal/storage"
	"github.com/Coff0xc/sahara/internal/terminal"
	"golang.org/x/crypto/ssh"
)

var fleetRoles = [...]string{"sensor", "terminal"}

func fleetQueue(role string) string {
	if role == "terminal" {
		return "terminal-outbox.db"
	}
	return "outbox.db"
}

func (d fleetDevice) sshFingerprint() (string, error) {
	raw, err := readUpdateFile(filepath.Join(d.root, "terminal", fleetNodeHostKey), 64<<10)
	if err != nil {
		return "", errFleetAuth
	}
	defer clear(raw)
	signer, err := ssh.ParsePrivateKey(raw)
	if err != nil || signer.PublicKey().Type() != ssh.KeyAlgoED25519 {
		return "", errFleetAuth
	}
	return ssh.FingerprintSHA256(signer.PublicKey()), nil
}

func (d fleetDevice) initRole(ctx context.Context, role string) error {
	cfg, err := d.config(role)
	if err != nil {
		return err
	}
	if privatefile.Mkdir(cfg.StateDir) != nil || privatefile.WriteExclusive(filepath.Join(cfg.StateDir, "role.lock"), []byte(role+"\n")) != nil {
		return errFleetIO
	}
	// Build the actual queue and host key, without starting the synchronizer.
	ctor := sensor.NewHTTP
	if role == "terminal" {
		ctor = sensor.NewTerminal
	}
	runtime, err := ctor(ctx, cfg)
	if err != nil {
		return errFleetIO
	}
	if role == "terminal" {
		_, err = terminal.NewServer(runtime)
	}
	if errors.Join(err, runtime.Close()) != nil || syncUpdateDir(cfg.StateDir) != nil {
		return errFleetIO
	}
	_, err = d.queue(ctx, role)
	return err
}

func (d fleetDevice) install(ctx context.Context, output fleetOutput, sealed []byte, identity string) (retErr error) {
	if _, err := d.config("sensor"); err != nil {
		return err
	}
	release, err := d.reserve()
	if err != nil {
		return err
	}
	defer release()
	if output.path != d.root || !output.unchanged(true) {
		return errFleetPath
	}
	parent := filepath.Dir(d.root)
	space, err := storage.Available(parent)
	if err != nil || space < 64<<20 {
		return errFleetIO
	}
	stage, err := privatefile.MkdirTemp(parent, ".fleet-install-")
	if err != nil {
		return errFleetIO
	}
	stageID, err := fleetDirectoryIdentity(stage)
	if err != nil {
		return errFleetIO
	}
	defer func() {
		if !fleetDirectoryUnchanged(stage, stageID) || os.RemoveAll(stage) != nil {
			retErr = errors.Join(retErr, errFleetIO)
		}
	}()
	temp := d
	temp.root = stage
	for _, role := range fleetRoles {
		if err := temp.initRole(ctx, role); err != nil {
			return err
		}
	}
	d.receipt.HostKey, err = temp.sshFingerprint()
	if err != nil {
		return err
	}
	d.receipt.MAC = d.receipt.tag(d.root, identity)
	raw, err := json.Marshal(d.receipt)
	if err != nil {
		return errFleetIO
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if time.Now().Unix() >= d.bundle.Expires {
		return fleet.ErrBundle
	}
	// Only the private staging directory is disposable. Reserve a never-used
	// destination and block standalone roles immediately. Incomplete installs
	// cannot pass openFleetDevice; never remove or merge a user directory.
	if !fleetDirectoryUnchanged(stage, stageID) {
		return errFleetPath
	}
	rootID, err := output.mkdir(ctx)
	if err != nil {
		return errFleetPath
	}
	stable := func() bool {
		return output.unchanged(false) && fleetDirectoryUnchanged(d.root, rootID) && fleetDirectoryUnchanged(stage, stageID)
	}
	if !stable() || privatefile.WriteExclusive(filepath.Join(d.root, fleetNodeManifest), raw) != nil || !stable() ||
		privatefile.WriteExclusive(filepath.Join(d.root, fleetNodeBundle), sealed) != nil ||
		syncUpdateDir(d.root) != nil {
		return errFleetIO
	}
	for _, role := range fleetRoles {
		if ctx.Err() != nil || !stable() || os.Rename(filepath.Join(stage, role), filepath.Join(d.root, role)) != nil {
			return errFleetIO
		}
	}
	if !stable() || syncUpdateDir(d.root) != nil || syncUpdateDir(parent) != nil {
		return errFleetIO
	}
	return nil
}

func (d fleetDevice) lock(role string) (func(), error) {
	if !d.pathsUnchanged(role) {
		return nil, errFleetBusy
	}
	path := filepath.Join(d.root, role, "role.lock")
	f, err := storage.OpenPrivate(path)
	if err != nil {
		return nil, errFleetBusy
	}
	if lockSiteFile(f, true) != nil {
		f.Close()
		return nil, errFleetBusy
	}
	release := func() { unlockSiteFile(f); _ = f.Close() }
	info, err := privatefile.StatRegular(path)
	actual, statErr := f.Stat()
	data, readErr := io.ReadAll(io.LimitReader(f, 32))
	if err != nil || statErr != nil || readErr != nil || !os.SameFile(info, actual) || string(data) != role+"\n" || !d.pathsUnchanged(role) {
		release()
		return nil, errFleetBusy
	}
	return release, nil
}

func (d fleetDevice) inspect(role string) error {
	if !d.pathsUnchanged(role) {
		return errFleetPath
	}
	dir := filepath.Join(d.root, role)
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) > 8 {
		return errFleetPath
	}
	name := fleetQueue(role)
	for _, entry := range entries {
		var maximum int64
		switch entry.Name() {
		case name, name + "-wal", name + "-shm", "role.lock":
		case "policy-cache.json":
			maximum = 16 << 10
		case terminal.NodeBootFile:
			if role != "terminal" {
				return errFleetPath
			}
			if _, err := terminal.ReadNodeBoot(dir); err != nil {
				return errFleetPath
			}
			continue
		case "terminal-health.json", fleetNodeHostKey:
			if role != "terminal" {
				return errFleetPath
			}
			maximum = 64 << 10
		default:
			return errFleetPath
		}
		f, err := storage.OpenPrivate(filepath.Join(dir, entry.Name()))
		if err != nil {
			return errFleetPath
		}
		info, err := f.Stat()
		if f.Close() != nil || err != nil || (maximum != 0 && info.Size() > maximum) {
			return errFleetPath
		}
	}
	if _, err := privatefile.StatRegular(filepath.Join(dir, name)); err != nil {
		return errFleetQueue
	}
	if role == "terminal" {
		value, err := d.sshFingerprint()
		if err != nil || value != d.receipt.HostKey {
			return errFleetAuth
		}
	}
	return nil
}

type fleetQueueDepth struct {
	Ordinary  int64 `json:"ordinary"`
	Lifecycle int64 `json:"lifecycle"`
}

func (d fleetDevice) queue(ctx context.Context, role string) (fleetQueueDepth, error) {
	var depth fleetQueueDepth
	cfg, err := d.config(role)
	if err != nil {
		return depth, err
	}
	name := fleetQueue(role)
	path := filepath.Join(cfg.StateDir, name)
	if !cleanLocalDatabase(path) {
		return depth, errFleetHot
	}
	if verifySnapshotQueue(ctx, cfg, name, []string{cfg.EvidenceKey}) != nil {
		return depth, errFleetQueue
	}
	db, err := snapshotDatabase(path)
	if err != nil {
		return depth, errFleetQueue
	}
	defer db.Close()
	err = db.QueryRowContext(ctx, `SELECT
   (SELECT depth FROM outbox_depth WHERE lane='ordinary'),
   (SELECT depth FROM outbox_depth WHERE lane='lifecycle')`).Scan(&depth.Ordinary, &depth.Lifecycle)
	if err != nil || depth.Ordinary < 0 || depth.Lifecycle < 0 || (role == "sensor" && depth.Lifecycle != 0) {
		return fleetQueueDepth{}, errFleetQueue
	}
	return depth, nil
}

type fleetDeviceReport struct {
	ID          string                     `json:"id"`
	Batch       string                     `json:"batch_id"`
	Digest      string                     `json:"bundle_sha256"`
	Installed   int64                      `json:"installed"`
	Origin      string                     `json:"origin"`
	CASHA256    string                     `json:"ca_pem_sha256"`
	CAExpires   int64                      `json:"ca_expires"`
	Sensor      string                     `json:"sensor_id"`
	Terminal    string                     `json:"terminal_id"`
	HTTP        string                     `json:"http_address"`
	SSH         string                     `json:"ssh_address"`
	Fingerprint string                     `json:"ssh_fingerprint"`
	Pending     map[string]fleetQueueDepth `json:"pending"`
	Recovered   int                        `json:"recovered_databases"`
	Online      bool                       `json:"online_verified"`
}

func (d fleetDevice) doctor(ctx context.Context, recoverWAL bool, stdout io.Writer) error {
	for _, role := range fleetRoles {
		release, err := d.lock(role)
		if err != nil {
			return err
		}
		defer release()
		if err := d.inspect(role); err != nil {
			return err
		}
	}
	if !d.unchanged() {
		return errFleetAuth
	}
	release, err := d.reserve()
	if err != nil {
		return err
	}
	defer release()
	block, _ := pem.Decode(bytes.TrimSpace(d.bundle.CA))
	if block == nil {
		return fleet.ErrCA
	}
	cert, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		return fleet.ErrCA
	}
	r := fleetDeviceReport{
		ID: d.bundle.ID, Installed: d.receipt.Installed, Origin: d.bundle.Origin, CASHA256: fleet.SHA256(d.bundle.CA),
		Batch: d.bundle.BatchID, Digest: d.receipt.SHA256, CAExpires: cert.NotAfter.Unix(),
		Sensor: d.bundle.ID + "-http", Terminal: d.bundle.ID + "-ssh", HTTP: d.address("sensor"), SSH: d.address("terminal"),
		Fingerprint: d.receipt.HostKey, Pending: make(map[string]fleetQueueDepth),
	}
	if recoverWAL {
		r.Recovered, err = d.recover(ctx)
		if err != nil {
			return err
		}
	}
	for _, role := range fleetRoles {
		depth, err := d.queue(ctx, role)
		if err != nil {
			return err
		}
		r.Pending[role] = depth
	}
	if !d.unchanged() {
		return errFleetAuth
	}
	for _, role := range fleetRoles {
		if d.inspect(role) != nil {
			return errFleetAuth
		}
	}
	return json.NewEncoder(stdout).Encode(r)
}

func (d fleetDevice) serve(ctx context.Context, role string) error {
	release, err := d.lock(role)
	if err != nil {
		return err
	}
	defer release()
	if err := d.inspect(role); err != nil {
		return err
	}
	if _, err := d.queue(ctx, role); err != nil {
		return err
	}
	cfg, err := d.config(role)
	if err != nil {
		return err
	}
	address := d.address(role)
	l, err := net.Listen("tcp4", address)
	if err != nil {
		return errFleetPort
	}
	if l.Close() != nil {
		return errFleetPort
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if !d.unchanged() || d.inspect(role) != nil {
		return errFleetAuth
	}
	serve := serveSensor
	if role == "terminal" {
		serve = serveTerminal
	}
	if err := serve(ctx, cfg, address); err != nil && !errors.Is(err, context.Canceled) {
		return errors.New("device role failed; stop both roles and run fleet doctor")
	}
	return nil
}
