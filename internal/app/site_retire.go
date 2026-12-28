package app

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/storage"
	"github.com/Coff0xc/sahara/internal/store"
)

const retiredPrefix = ".sahara-retired-"

var (
	errSiteRetired    = errors.New("site disabled; use site-retire verify and site-retire enable with the matching archive and key")
	errRetireMarker   = errors.New("site retirement marker is invalid or inaccessible; preserve the site and verify the original encrypted backup separately")
	errRetireState    = errors.New("unexpected site state; check and disable require an active site, verify and enable require a disabled site")
	errRetireSnapshot = errors.New("the encrypted archive or its key could not be verified; check the original pair using site-snapshot verify")
	errRetireMismatch = errors.New("archive does not match this site or retirement marker; use a fresh archive before disabling or the original verified pair when enabling")
	errRetireOffline  = errors.New("cannot prove the site is offline; stop all three roles and maintenance tasks, check loopback ports and run doctor")
	errRetireDelivery = errors.New("undelivered observations or non-final notifications remain; review storage check, restore delivery and confirm all lanes before retiring")
	errRetireVersion  = errors.New("site or archive schema differs from this program; use the matching release or perform a staged site-upgrade while active")
)

type retirementResult struct {
	Action    string `json:"action"`
	Disabled  bool   `json:"disabled"`
	Changed   bool   `json:"changed"`
	Schema    int    `json:"control_schema"`
	Archive   string `json:"verified_archive_sha256"`
	Pending   int    `json:"undelivered"`
	RenewTLS  bool   `json:"tls_renewal_required"`
	Autostart string `json:"current_user_autostart"`
	Next      string `json:"next_step,omitempty"`
}

func runSiteRetire(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	return siteRetireWithLogin(ctx, args, stdout, stderr, platformLoginManager())
}

func siteRetireWithLogin(ctx context.Context, args []string, stdout, stderr io.Writer, manager loginManager) error {
	usage := errors.New("usage: sahara site-retire check|disable|verify|enable --site DIR --archive FILE.tar.age --key FILE.key [--confirm]")
	if len(args) == 0 {
		return usage
	}
	op := args[0]
	change := op == "enable" || op == "disable"
	if !change && op != "check" && op != "verify" {
		return usage
	}
	fs := flag.NewFlagSet("site-retire "+op, flag.ContinueOnError)
	fs.SetOutput(stderr)
	site := fs.String("site", "", "stopped managed setup site")
	keyFile := fs.String("key", "", "existing private .key outside the site")
	archiveFile := fs.String("archive", "", "matching encrypted .tar.age outside the site")
	confirm := fs.Bool("confirm", false, "explicitly create or remove the empty retirement marker")
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	if fs.NArg() != 0 || *site == "" || !strings.HasSuffix(*keyFile, ".key") || !strings.HasSuffix(*archiveFile, ".tar.age") {
		return usage
	}
	if change != *confirm {
		return errors.New("only disable and enable require --confirm; run check or verify first")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	root, err := storage.CanonicalDirectory(*site)
	if err != nil {
		return errSnapshotPath
	}
	archive, err := snapshotPath(*archiveFile, false)
	if err != nil || snapshotUnder(root, archive) {
		return errSnapshotPath
	}
	key, err := snapshotPath(*keyFile, false)
	if err != nil || snapshotUnder(root, key) {
		return errSnapshotPath
	}
	pass, err := snapshotPassphrase(key)
	if err != nil {
		return errRetireSnapshot
	}
	release, err := lockRawSiteManifest(root, true)
	if err != nil {
		return errRetireOffline
	}
	defer release()
	marker, err := siteRetirementMarker(root)
	if err != nil {
		return err
	}
	if (marker != "") != (op == "enable" || op == "verify") {
		return errRetireState
	}
	profile, err := readLocalSite(root)
	if err != nil {
		return err
	}
	closePorts, err := reserveSite(profile)
	if err != nil {
		return errRetireOffline
	}
	defer closePorts()
	for _, role := range localRoles {
		if roleOwnership(root, role) != "unmanaged_or_stopped" {
			return errRetireOffline
		}
	}
	if err := retirementSchema(ctx, root); err != nil {
		return err
	}
	source, err := inventorySite(ctx, root)
	if err != nil {
		return err
	}
	if source.Schema != store.SchemaVersion {
		return errRetireVersion
	}
	if marker == "" {
		if err := validateSnapshotSite(ctx, root, source); err != nil {
			return err
		}
	}
	if err := requireDelivered(ctx, root, source); err != nil {
		return err
	}
	cfg, err := profile.roleConfig(root, "control")
	if err != nil {
		return errSnapshotScope
	}
	digest, err := retentionDigest(ctx, archive)
	if err != nil {
		return errRetireSnapshot
	}
	expected := retirementName(cfg.AuditKey, digest)
	if marker != "" && !hmac.Equal([]byte(marker), []byte(expected)) {
		return errRetireMismatch
	}
	renew, err := verifyRetirementArchive(ctx, root, source, archive, pass, marker != "")
	if err != nil {
		return err
	}
	if current, err := retentionDigest(ctx, archive); err != nil || current != digest {
		return errRetireMismatch
	}
	after, err := inventorySite(ctx, root)
	if err != nil || !source.unchanged(after) {
		return errSnapshotChanged
	}
	if actual, err := siteRetirementMarker(root); err != nil || marker != actual {
		return errRetireMarker
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	login := retirementLoginState(manager, root)
	if op == "enable" && login == "registered" {
		return errors.New("remove this user's login entry before reactivation; preview site-autostart remove --site DIR")
	}
	if change {
		// Only the empty directory changes. There is no partially written
		// marker file to interpret after interruption. Do not recurse.
		path := filepath.Join(root, expected)
		if op == "disable" {
			err = privatefile.Mkdir(path)
		} else {
			err = removeRetirementDirectory(path)
		}
		if err != nil {
			return errRetireMarker
		}
		if syncUpdateDir(root) != nil {
			return errors.New("site marker changed but its directory flush failed; recheck site status before proceeding")
		}
	}
	report := retirementResult{Action: op, Disabled: op == "disable" || op == "verify", Changed: change, Schema: source.Schema, Archive: digest, RenewTLS: renew, Autostart: login}
	if renew {
		report.Next = "证书在停用期间到期。启用后保持停机，更新中心证书、私钥及两端 CA，执行 doctor 检查通过后再启动。"
	}
	if login != "absent" && login != "unsupported" {
		report.Next += "当前用户登录启动项未确认移除。请用 site-autostart status 检查，退役不会自动卸载系统登记。"
	}
	return json.NewEncoder(stdout).Encode(report)
}

func retirementSchema(ctx context.Context, root string) error {
	path := filepath.Join(root, "control", "control.db")
	if !cleanLocalDatabase(path) {
		return errors.New("unclean control database; preserve all logs and run doctor before retirement")
	}
	f, err := storage.OpenPrivate(path)
	if err != nil {
		return errSnapshotPath
	}
	f.Close()
	db, err := snapshotDatabase(path)
	if err != nil {
		return errSnapshotVerify
	}
	defer db.Close()
	var schema int
	if db.QueryRowContext(ctx, "PRAGMA user_version").Scan(&schema) != nil {
		return errSnapshotVerify
	}
	if schema != store.SchemaVersion {
		return errRetireVersion
	}
	return nil
}

// This path can only inspect the original archive and unchanged site. It
// never publishes a restored database and cannot be used to start a service.
func verifyRetirementArchive(ctx context.Context, root string, source siteManifest, archive, pass string, disabled bool) (renew bool, err error) {
	stage, err := privatefile.MkdirTemp("", ".sahara-retirement-")
	if err != nil {
		return false, errSnapshotIO
	}
	defer func() {
		if os.RemoveAll(stage) != nil {
			err = errSnapshotIO
		}
	}()
	checked, err := decodeSiteArchive(ctx, archive, stage, pass)
	if err != nil {
		return false, errRetireSnapshot
	}
	if checked.Schema != source.Schema {
		return false, errRetireVersion
	}
	if !checked.equal(source) {
		return false, errRetireMismatch
	}
	for _, location := range []string{stage, root} {
		if location == root && !disabled {
			continue
		}
		checks := &doctorReport{}
		if disabled {
			checks.retiredTLSAt = checked.Created
		}
		if validateSnapshotWithDoctor(ctx, location, checked, checks) != nil {
			return false, errSnapshotVerify
		}
		renew = renew || checks.renewTLS
	}
	after, err := inventorySite(ctx, stage)
	if err != nil || !after.equal(checked) {
		return false, errRetireSnapshot
	}
	return renew, nil
}

func (r *doctorReport) expiredWhileDisabled(leaf *x509.Certificate, options x509.VerifyOptions) bool {
	now := time.Now()
	if r.retiredTLSAt.IsZero() || !r.retiredTLSAt.Before(now) {
		return false
	}
	options.CurrentTime = r.retiredTLSAt
	chains, err := leaf.Verify(options)
	if err != nil {
		return false
	}
	for _, chain := range chains {
		for _, cert := range chain {
			if cert.NotAfter.Before(now) {
				return true
			}
		}
	}
	return false
}

func retirementName(key, digest string) string {
	mac := hmac.New(sha256.New, []byte(key))
	_, _ = mac.Write([]byte("sahara/retirement/v1\x00" + digest))
	return retiredPrefix + hex.EncodeToString(mac.Sum(nil))
}

func siteRetirementMarker(root string) (string, error) {
	dir, err := os.Open(root)
	if err != nil {
		return "", errRetireMarker
	}
	defer dir.Close()
	names, err := dir.Readdirnames(maxSnapshotFiles + 1)
	if err != nil || len(names) > maxSnapshotFiles {
		return "", errRetireMarker
	}
	marker := ""
	for _, name := range names {
		if !strings.HasPrefix(strings.ToLower(name), retiredPrefix) {
			continue
		}
		code, ok := strings.CutPrefix(name, retiredPrefix)
		raw, err := hex.DecodeString(code)
		if marker != "" || !ok || err != nil || len(raw) != sha256.Size || hex.EncodeToString(raw) != code {
			return "", errRetireMarker
		}
		path := filepath.Join(root, name)
		if privatefile.CheckDirectory(path) != nil {
			return "", errRetireMarker
		}
		f, err := os.Open(path)
		if err != nil {
			return "", errRetireMarker
		}
		_, err = f.Readdirnames(1)
		if f.Close() != nil || !errors.Is(err, io.EOF) {
			return "", errRetireMarker
		}
		marker = name
	}
	return marker, nil
}

func requireSiteActive(root string) error {
	marker, err := siteRetirementMarker(root)
	if err != nil {
		return err
	}
	if marker != "" {
		return errSiteRetired
	}
	return nil
}

func requireDelivered(ctx context.Context, root string, source siteManifest) error {
	for _, entry := range source.Files {
		var query string
		switch entry.Name {
		case "control/control.db":
			query = "SELECT EXISTS(SELECT 1 FROM notification_deliveries WHERE status NOT IN ('delivered','canceled','retracted'))"
		case "sensor/outbox.db", "terminal/terminal-outbox.db":
			query = "SELECT EXISTS(SELECT 1 FROM outbox) OR EXISTS(SELECT 1 FROM outbox_depth WHERE depth<>0)"
		default:
			continue
		}
		db, err := snapshotDatabase(filepath.Join(root, filepath.FromSlash(entry.Name)))
		if err != nil {
			return errSnapshotVerify
		}
		var pending int
		if errors.Join(db.QueryRowContext(ctx, query).Scan(&pending), db.Close()) != nil {
			return errSnapshotVerify
		}
		if pending != 0 {
			return errRetireDelivery
		}
	}
	return nil
}
