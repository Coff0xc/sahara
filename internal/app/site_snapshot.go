package app

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/storage"
	"github.com/Coff0xc/sahara/internal/store"
)

const snapshotFormat = "sahara-local-snapshot-v1"

var (
	errSnapshotPath    = errors.New("site snapshot requires private local directories, regular single-link files and new output names outside the site")
	errSnapshotScope   = errors.New("unsupported site files, external configuration, paired replica or unclean database; stop services and review the snapshot scope")
	errSnapshotVerify  = errors.New("site snapshot failed verification; check the key, version, archive, registration, database and account integrity")
	errSnapshotIO      = errors.New("snapshot I/O failed; check available space and private directory permissions")
	errSnapshotChanged = errors.New("site changed while taking the snapshot; stop all writers before retrying")
)

type snapshotSummary struct {
	Format           string    `json:"format"`
	Action           string    `json:"action"`
	Created          time.Time `json:"created_at"`
	Files            int       `json:"files"`
	Bytes            int64     `json:"logical_bytes"`
	IdentityRollback bool      `json:"identity_rollback_acknowledged"`
	Schema           int       `json:"control_schema"`
	StreamRenewed    bool      `json:"siem_stream_renewed"`
	SensorRenewal    string    `json:"sensor_https_renewal,omitempty"`
	SensorReceipt    string    `json:"sensor_https_receipt,omitempty"`
}

func runSiteSnapshot(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	if len(args) == 0 {
		return errors.New("site-snapshot requires keygen, create, verify or restore")
	}
	op := args[0]
	fs := flag.NewFlagSet("site-snapshot "+op, flag.ContinueOnError)
	fs.SetOutput(stderr)
	var site, archive, dest, key string
	var accepted, renew, renewalSet bool
	fs.StringVar(&key, "key", "", "independent private key file created by site-snapshot keygen")
	switch op {
	case "keygen":
	case "create":
		fs.StringVar(&site, "site", "", "stopped setup site")
		fs.StringVar(&archive, "output", "", "new encrypted .tar.age file outside the site")
	case "verify", "restore":
		fs.BoolFunc("renew-sensor-https", "replace the local setup sensor certificate, key and CA in the private recovery copy", func(value string) error {
			if renewalSet || value != "true" && value != "false" {
				return errors.New("specify --renew-sensor-https once, optionally with =true or =false")
			}
			renewalSet, renew = true, value == "true"
			return nil
		})
		fs.StringVar(&archive, "input", "", "private encrypted site snapshot")
		if op == "restore" {
			fs.StringVar(&dest, "restore-to", "", "new site directory in a private parent")
			fs.BoolVar(&accepted, "accept-identity-rollback", false, "acknowledge that restoring credentials and revocation records can restore previously removed access")
		}
	default:
		return errors.New("site-snapshot requires keygen, create, verify or restore")
	}
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	if fs.NArg() != 0 || key == "" || op != "keygen" && archive == "" || op == "create" && site == "" {
		return errors.New("specify the required site-snapshot options")
	}
	if op == "restore" && (!accepted || dest == "") {
		return errors.New("restore requires a new --restore-to and --accept-identity-rollback; isolate the original site and reconcile credentials and revocations before starting")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if !strings.HasSuffix(key, ".key") || (op != "keygen" && !strings.HasSuffix(archive, ".tar.age")) {
		return errors.New("use a .key file for the private key and .tar.age for the encrypted archive")
	}
	key, err := snapshotPath(key, op == "keygen")
	if err != nil {
		return err
	}
	if op == "keygen" {
		var secret [32]byte
		if _, err := rand.Read(secret[:]); err != nil {
			return errSnapshotIO
		}
		if err := privatefile.WriteExclusive(key, []byte(base64.RawURLEncoding.EncodeToString(secret[:])+"\n")); err != nil {
			return errSnapshotPath
		}
		return json.NewEncoder(stdout).Encode(map[string]string{"action": "keygen", "status": "created"})
	}
	archive, err = snapshotPath(archive, op == "create")
	if err != nil || strings.EqualFold(archive, key) {
		return errSnapshotPath
	}
	if op == "create" {
		site, err = storage.CanonicalDirectory(site)
		if err != nil || snapshotUnder(site, key) || snapshotUnder(site, archive) {
			return errSnapshotPath
		}
	}
	if op == "restore" {
		dest, err = snapshotPath(dest, true)
		if err != nil {
			return err
		}
	}
	pass, err := snapshotPassphrase(key)
	if err != nil {
		return err
	}
	var manifest siteManifest
	var receipt string
	if op == "create" {
		manifest, err = createSiteSnapshot(ctx, site, archive, pass)
	} else if renew {
		manifest, err = installSiteSnapshotWithRenewal(ctx, archive, dest, pass, "", siteManifest{}, &receipt)
	} else {
		manifest, err = checkSiteSnapshot(ctx, archive, dest, pass)
	}
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return err
	}
	summary := snapshotSummary{Format: manifest.Format, Action: op, Created: manifest.Created, Files: len(manifest.Files), IdentityRollback: accepted, Schema: manifest.Schema, StreamRenewed: op == "restore"}
	if renew {
		summary.SensorRenewal = "rehearsed"
		if op == "restore" {
			summary.SensorRenewal = "installed"
			summary.SensorReceipt = receipt
		}
	}
	for _, entry := range manifest.Files {
		summary.Bytes += entry.Size
	}
	return json.NewEncoder(stdout).Encode(summary)
}

func snapshotPath(name string, newOnly bool) (string, error) {
	parent, err := storage.CanonicalDirectory(filepath.Dir(name))
	base := filepath.Base(name)
	if err != nil || !filepath.IsLocal(base) || base == "." || strings.ContainsAny(base, "\\/:") || strings.TrimRight(base, " .") != base {
		return "", errSnapshotPath
	}
	name = filepath.Join(parent, base)
	if newOnly {
		if _, err := os.Lstat(name); !errors.Is(err, os.ErrNotExist) {
			return "", errSnapshotPath
		}
	}
	return name, nil
}

func snapshotUnder(root, path string) bool {
	rel, err := filepath.Rel(root, path)
	return err == nil && filepath.IsLocal(rel)
}

func snapshotPassphrase(path string) (string, error) {
	f, err := storage.OpenPrivate(path)
	if err != nil {
		return "", errSnapshotPath
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, 45))
	if err != nil || len(raw) != 44 || raw[43] != '\n' {
		return "", errSnapshotVerify
	}
	pass := string(raw[:43])
	if data, err := base64.RawURLEncoding.Strict().DecodeString(pass); err != nil || len(data) != 32 {
		return "", errSnapshotVerify
	}
	return pass, nil
}

func reserveSite(site localSite) (func(), error) {
	var listeners []net.Listener
	release := func() {
		for _, l := range listeners {
			_ = l.Close()
		}
	}
	for _, role := range localRoles {
		l, err := net.Listen("tcp4", site.address(role))
		if err != nil {
			release()
			return nil, errSiteBusy
		}
		listeners = append(listeners, l)
	}
	return release, nil
}

func stopGuard(root string) (func(), error) {
	release, err := lockSiteManifest(root, true)
	if err != nil {
		return nil, err
	}
	site, err := readLocalSite(root)
	if err != nil {
		release()
		return nil, errSnapshotScope
	}
	closePorts, err := reserveSite(site)
	if err != nil {
		release()
		return nil, err
	}
	return func() { closePorts(); release() }, nil
}

func createSiteSnapshot(ctx context.Context, root, output, pass string) (siteManifest, error) {
	release, err := stopGuard(root)
	if err != nil {
		return siteManifest{}, err
	}
	defer release()
	return writeStoppedSnapshot(ctx, root, output, pass, store.SchemaVersion)
}

func writeStoppedSnapshot(ctx context.Context, root, output, pass string, expected int) (result siteManifest, err error) {
	manifest, err := inventorySite(ctx, root)
	if err != nil {
		return result, err
	}
	if manifest.Schema != expected {
		return result, errSiteVersion
	}
	if err := validateSnapshotSite(ctx, root, manifest); err != nil {
		return result, err
	}
	stage, err := privatefile.MkdirTemp(filepath.Dir(output), ".sahara-snapshot-")
	if err != nil {
		return result, errSnapshotIO
	}
	defer func() {
		if os.RemoveAll(stage) != nil {
			err = errSnapshotIO
		}
	}()
	temp := filepath.Join(stage, "snapshot.tar.age")
	if err := encodeSiteArchive(ctx, root, temp, pass, manifest); err != nil {
		return result, err
	}
	checked, err := decodeSiteArchive(ctx, temp, "", pass)
	if err != nil || !manifest.equal(checked) || !manifest.Created.Equal(checked.Created) {
		return result, errSnapshotVerify
	}
	after, err := inventorySite(ctx, root)
	if err != nil || !manifest.unchanged(after) {
		return result, errSnapshotChanged
	}
	if err := ctx.Err(); err != nil {
		return result, err
	}
	if privatefile.Publish(temp, output) != nil {
		return result, errSnapshotIO
	}
	return manifest, nil
}

func checkSiteSnapshot(ctx context.Context, archive, dest, pass string) (result siteManifest, err error) {
	return installSiteSnapshot(ctx, archive, dest, pass, "", siteManifest{})
}

func installSiteSnapshot(ctx context.Context, archive, dest, pass, upgradeSource string, expected siteManifest) (siteManifest, error) {
	return installSiteSnapshotWithRenewal(ctx, archive, dest, pass, upgradeSource, expected, nil)
}

func installSiteSnapshotWithRenewal(ctx context.Context, archive, dest, pass, upgradeSource string, expected siteManifest, receipt *string) (result siteManifest, err error) {
	if receipt != nil && upgradeSource != "" {
		return result, errSnapshotVerify
	}
	parent := ""
	if dest != "" {
		parent = filepath.Dir(dest)
	}
	stage, err := privatefile.MkdirTemp(parent, ".sahara-check-site-")
	if err != nil {
		return result, errSnapshotIO
	}
	defer func() {
		if os.RemoveAll(stage) != nil {
			err = errSnapshotIO
		}
	}()
	manifest, err := decodeSiteArchive(ctx, archive, stage, pass)
	if err != nil {
		return result, err
	}
	if upgradeSource != "" && (!manifest.equal(expected) || !manifest.Created.Equal(expected.Created)) {
		return result, errSnapshotChanged
	}
	checks := &doctorReport{}
	if receipt != nil {
		if manifest.Created.After(time.Now()) {
			return result, errSnapshotVerify
		}
		checks.archivedSensorAt = manifest.Created
	}
	if err := validateSnapshotWithDoctor(ctx, stage, manifest, checks); err != nil {
		return result, err
	}
	after, err := inventorySite(ctx, stage)
	if err != nil || !manifest.equal(after) {
		return result, errSnapshotVerify
	}
	recovered := manifest
	if receipt != nil {
		recovered, err = renewArchivedSensorHTTPS(ctx, stage, after, manifest.Created)
		if err != nil {
			return result, err
		}
	}
	if dest != "" {
		if upgradeSource == "" {
			site, err := readLocalSite(stage)
			if err != nil {
				return result, errSnapshotVerify
			}
			closePorts, err := reserveSite(site)
			if err != nil {
				return result, err
			}
			defer closePorts()
		}
		publish, err := prepareRestoredSite(ctx, stage, recovered, upgradeSource != "")
		if err != nil {
			return result, err
		}
		if upgradeSource != "" {
			current, err := inventorySite(ctx, upgradeSource)
			if err != nil || !expected.unchanged(current) {
				return result, errSnapshotChanged
			}
		}
		if receipt != nil {
			*receipt = sensorRenewalReceipt(pass, manifest, publish)
			if *receipt == "" {
				return result, errSnapshotVerify
			}
		}
		if err := publishSite(ctx, stage, dest, publish); err != nil {
			return result, err
		}
	}
	return manifest, nil
}

// The destination must be new. Publish the public entry point last, and
// never recursively clean a destination if another process interferes.
func publishSite(ctx context.Context, stage, dest string, m siteManifest) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if privatefile.Mkdir(dest) != nil {
		return errSnapshotPath
	}
	publish := func(name string) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		from, to := filepath.Join(stage, filepath.FromSlash(name)), filepath.Join(dest, filepath.FromSlash(name))
		if privatefile.MkdirAll(filepath.Dir(to)) != nil || privatefile.CheckDirectory(filepath.Dir(to)) != nil || privatefile.Publish(from, to) != nil {
			return errSnapshotIO
		}
		if os.Remove(from) != nil {
			return errSnapshotIO
		}
		return nil
	}
	for _, entry := range m.Files {
		if entry.Name != "site.json" {
			if err := publish(entry.Name); err != nil {
				return err
			}
		}
	}
	return publish("site.json")
}
