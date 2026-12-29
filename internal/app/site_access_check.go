package app

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Coff0xc/sahara/internal/config"
	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/storage"
	"github.com/Coff0xc/sahara/internal/store"
)

var (
	errAccessArgs    = errors.New("site-access-check requires --current DIR --restored DIR --archive FILE.tar.age --key FILE.key [--sensor-https-receipt HEX] [--json] [--strict]")
	errAccessUnknown = errors.New("offline access comparison could not be verified; keep both sites isolated")
	errAccessChanged = errors.New("access differs from the current site; reconcile before service")
)

type accessInput struct {
	current, restored, archive, key string
	sensorReceipt                   string
	strict, asJSON                  bool
}

func runSiteAccessCheck(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("site-access-check", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	var p accessInput
	for name, target := range map[string]*string{"current": &p.current, "restored": &p.restored, "archive": &p.archive, "key": &p.key, "sensor-https-receipt": &p.sensorReceipt} {
		fs.Func(name, "required private local input", func(s string) error {
			if *target != "" || strings.TrimSpace(s) == "" {
				return errAccessArgs
			}
			*target = s
			return nil
		})
	}
	for name, target := range map[string]*bool{"json": &p.asJSON, "strict": &p.strict} {
		fs.BoolFunc(name, "enable "+name+" mode", func(s string) error {
			if *target || s != "true" {
				return errAccessArgs
			}
			*target = true
			return nil
		})
	}
	if err := fs.Parse(args); errors.Is(err, flag.ErrHelp) {
		_, err = fmt.Fprintln(stderr, errAccessArgs.Error())
		return err
	} else if err != nil || fs.NArg() != 0 || p.current == "" || p.restored == "" || !strings.HasSuffix(p.archive, ".tar.age") || !strings.HasSuffix(p.key, ".key") ||
		p.sensorReceipt != "" && !proofDigest(p.sensorReceipt) {
		return errAccessArgs
	}
	r := p.compare(ctx)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if p.asJSON {
		if err := json.NewEncoder(stdout).Encode(r); err != nil {
			return err
		}
	} else if err := r.write(stdout); err != nil {
		return err
	}
	if r.Status == "unknown" {
		return errAccessUnknown
	}
	if p.strict && r.Status != "matched" {
		return errAccessChanged
	}
	return nil
}

type accessSite struct {
	root     string
	manifest siteManifest
	cfg      config.Config
	dbPath   string
	drift    bool
}

type accessArchive struct {
	site    accessSite
	tables  retainedControl
	schema  [32]byte
	digest  string
	created time.Time
}

func (s accessSite) unchanged(ctx context.Context) bool {
	after, err := inventorySite(ctx, s.root)
	return err == nil && s.manifest.unchanged(after) && requireSiteActive(s.root) == nil
}

func holdAccessLease(root string) (func(), error) {
	releaseGroup, err := lockSupervisor(root, true)
	if err != nil {
		return nil, errSiteBusy
	}
	release, err := lockSiteManifest(root, true)
	if err != nil {
		releaseGroup()
		return nil, errSiteBusy
	}
	done := func() { release(); releaseGroup() }
	for _, role := range localRoles {
		if roleOwnership(root, role) != "unmanaged_or_stopped" {
			done()
			return nil, errSiteBusy
		}
	}
	return done, nil
}

// Both sites use the same listener ports. Reserve them once after verifying
// both independent site leases. This never contacts running services.
func (p accessInput) compare(ctx context.Context) (out accessReport) {
	now := time.Now().UTC()
	unknown := func(reason string) accessReport { return unknownAccessReport(now, reason) }
	a, err := storage.CanonicalDirectory(p.current)
	if err != nil {
		return unknown("current_path")
	}
	b, err := storage.CanonicalDirectory(p.restored)
	if err != nil || snapshotUnder(a, b) || snapshotUnder(b, a) {
		return unknown("restored_path")
	}

	for _, dir := range []string{a, b} {
		release, err := holdAccessLease(dir)
		if err != nil {
			return unknown("offline_required")
		}
		defer release()
	}
	profile, err := readLocalSite(a)
	if err != nil {
		return unknown("current_invalid")
	}
	restored, err := readLocalSite(b)
	if err != nil || profile != restored {
		return unknown("site_mismatch")
	}
	release, err := reserveSite(profile)
	if err != nil {
		return unknown("offline_required")
	}
	defer release()

	current, err := loadAccessSite(ctx, a, true)
	if err != nil {
		return unknown("current_invalid")
	}
	copySite, err := loadAccessSite(ctx, b, false)
	if err != nil {
		return unknown("restored_invalid")
	}
	if !hmac.Equal([]byte(current.cfg.AuditKey), []byte(copySite.cfg.AuditKey)) ||
		current.hash("site.json") != copySite.hash("site.json") {
		return unknown("site_mismatch")
	}

	result := p.withVerifiedArchive(ctx, now, []string{a, b}, &copySite, func(archive accessArchive) accessReport {
		if !archive.matchesCurrent(ctx, current) {
			return unknown("lineage_mismatch")
		}
		result := compareAccessState(ctx, current, copySite, now, archive.created)
		diff, err := recoveryDifferences(ctx, current, copySite, archive.created)
		if err != nil {
			return unknown("registry_invalid")
		}
		result.Recovery = diff
		for _, d := range []recoveryDelta{diff.Events, diff.Committed, diff.Nodes, diff.OpenCases, diff.Policies} {
			if result.Status == "matched" && d.CurrentOnly+d.RestoredOnly+d.Changed > 0 {
				result.Status = "changed"
			}
		}
		return result
	})
	if !current.unchanged(ctx) || !copySite.unchanged(ctx) {
		return unknown("inputs_changed")
	}
	return result
}

func (p accessInput) withArchive(ctx context.Context, now time.Time, roots []string, visit func(accessArchive) accessReport) accessReport {
	return p.withVerifiedArchive(ctx, now, roots, nil, visit)
}

// Authenticate to the end of the age stream, replay the archive in a private
// location, and check the input identities after the read. A renewal receipt
// is meaningful only when comparing to a particular unstarted restoration.
func (p accessInput) withVerifiedArchive(ctx context.Context, now time.Time, roots []string, restored *accessSite, visit func(accessArchive) accessReport) (out accessReport) {
	unknown := func(reason string) accessReport { return unknownAccessReport(now, reason) }
	renewed := p.sensorReceipt != ""
	if renewed && (restored == nil || !proofDigest(p.sensorReceipt)) {
		return unknown("restore_mismatch")
	}
	archive, err := snapshotPath(p.archive, false)
	if err != nil {
		return unknown("archive_path")
	}
	key, err := snapshotPath(p.key, false)
	if err != nil {
		return unknown("key_path")
	}
	tmp, err := filepath.EvalSymlinks(os.TempDir())
	if err != nil || !filepath.IsAbs(tmp) || strings.HasPrefix(tmp, `\\`) {
		return unknown("workspace")
	}
	for _, root := range roots {
		if snapshotUnder(root, archive) {
			return unknown("archive_path")
		}
		if snapshotUnder(root, key) {
			return unknown("key_path")
		}
		if snapshotUnder(root, tmp) {
			return unknown("workspace")
		}
	}
	pass, err := snapshotPassphrase(key)
	if err != nil {
		return unknown("archive_invalid")
	}
	digest, err := retentionDigest(ctx, archive)
	if err != nil {
		return unknown("archive_invalid")
	}

	stage, err := privatefile.MkdirTemp(tmp, ".sahara-access-check-")
	if err != nil {
		return unknown("workspace")
	}
	info, err := os.Lstat(stage)
	if err != nil || !info.IsDir() {
		return unknown("workspace")
	}
	defer func() {
		// Remove only this invocation's independent, private reconstruction.
		if end, err := os.Lstat(stage); err != nil || !os.SameFile(info, end) || os.RemoveAll(stage) != nil {
			out = unknown("workspace")
		}
	}()
	m, err := decodeSiteArchive(ctx, archive, stage, pass)
	if errors.Is(err, errSnapshotIO) {
		return unknown("workspace")
	}
	if err != nil || m.Schema != store.SchemaVersion || m.Created.After(now) {
		return unknown("archive_invalid")
	}

	var archivedSensorAt time.Time
	if renewed {
		if !verifySensorRenewalReceipt(pass, m, restored.manifest, p.sensorReceipt) {
			return unknown("restore_mismatch")
		}
		archivedSensorAt = m.Created
	}
	verified, err := loadAccessSiteAt(ctx, stage, false, archivedSensorAt)
	if err != nil || !m.equal(verified.manifest) {
		return unknown("archive_invalid")
	}
	if renewed && (!verified.renewableSensor(m.Created) || !restored.renewableSensor(time.Now())) {
		return unknown("restore_mismatch")
	}
	archived, err := measureControl(ctx, verified.dbPath)
	if err != nil {
		return unknown("archive_invalid")
	}
	schema, err := accessSchema(ctx, verified.dbPath)
	if err != nil {
		return unknown("archive_invalid")
	}
	a := accessArchive{site: verified, tables: archived, schema: schema, digest: digest, created: m.Created}
	if restored != nil && !a.matchesRestore(ctx, *restored, renewed) {
		return unknown("restore_mismatch")
	}
	result := visit(a)
	if !verified.unchanged(ctx) {
		return unknown("inputs_changed")
	}
	if after, err := retentionDigest(ctx, archive); err != nil || after != digest {
		return unknown("inputs_changed")
	}
	if after, err := snapshotPassphrase(key); err != nil || !hmac.Equal([]byte(pass), []byte(after)) {
		return unknown("inputs_changed")
	}
	return result
}

func (s accessSite) renewableSensor(at time.Time) bool {
	site, err := readLocalSite(s.root)
	if err != nil {
		return false
	}
	node, err := site.roleConfig(s.root, "sensor")
	return err == nil && renewableSensorPair(node, at)
}

func (a accessArchive) matchesRestore(ctx context.Context, s accessSite, renewed bool) bool {
	if !sameRestoredFilesAfterRenewal(a.site.manifest, s.manifest, renewed) {
		return false
	}
	schema, err := accessSchema(ctx, s.dbPath)
	if err != nil || a.schema != schema {
		return false
	}
	tables, err := measureControl(ctx, s.dbPath)
	return err == nil && a.tables.Stream != tables.Stream && maps.Equal(a.tables.Tables, tables.Tables) &&
		sameAccessHistory(ctx, a.site, s, a.tables.Stream, tables.Stream)
}

func (a accessArchive) matchesCurrent(ctx context.Context, s accessSite) bool {
	schema, err := accessSchema(ctx, s.dbPath)
	return err == nil && schema == a.schema && s.hash("site.json") == a.site.hash("site.json") &&
		hmac.Equal([]byte(s.cfg.AuditKey), []byte(a.site.cfg.AuditKey)) && sameAccessHistory(ctx, s, a.site, a.tables.Stream, a.tables.Stream)
}

func (s accessSite) hash(name string) string {
	for _, f := range s.manifest.Files {
		if f.Name == name {
			return f.Hash
		}
	}
	return ""
}

func sameRestoredFiles(archive, restored siteManifest) bool {
	return sameRestoredFilesAfterRenewal(archive, restored, false)
}

func sameRestoredFilesAfterRenewal(archive, restored siteManifest, renewed bool) bool {
	outsideControl := func(m siteManifest) map[string]siteEntry {
		files := map[string]siteEntry{}
		for _, entry := range m.Files {
			switch entry.Name {
			case "control/control.db", "control/control.db-wal", "control/control.db-shm":
				continue
			}
			files[entry.Name] = entry
		}
		return files
	}
	before, after := outsideControl(archive), outsideControl(restored)
	if renewed {
		for _, name := range []string{"sensor/sensor-ca.pem", "sensor/sensor-cert.pem", "sensor/sensor-key.pem"} {
			left, right := before[name], after[name]
			if left.Hash == "" || right.Hash == "" || left.Hash == right.Hash {
				return false
			}
			delete(before, name)
			delete(after, name)
		}
	}
	return maps.Equal(before, after)
}

func loadAccessSite(ctx context.Context, root string, current bool) (accessSite, error) {
	return loadAccessSiteAt(ctx, root, current, time.Time{})
}

func loadAccessSiteAt(ctx context.Context, root string, current bool, archivedSensorAt time.Time) (accessSite, error) {
	invalid := func() (accessSite, error) { return accessSite{}, errAccessUnknown }
	m, err := inventorySite(ctx, root)
	if err != nil || m.Schema != store.SchemaVersion {
		return invalid()
	}
	configs, err := snapshotScope(root, m)
	if err != nil {
		return invalid()
	}
	hub := configs["control"]
	s := accessSite{root: root, manifest: m, cfg: hub, dbPath: filepath.Join(hub.StateDir, "control.db")}
	// Registry.List uses a read-only SQLite connection. Reject WAL-format
	// operator databases before that connection could create new sidecars.
	if s.hash("control/operators.db") != "" && !rollbackRegistry(filepath.Join(hub.StateDir, "operators.db")) {
		return invalid()
	}
	if !current {
		if validateSnapshotWithDoctor(ctx, root, m, &doctorReport{archivedSensorAt: archivedSensorAt}) != nil {
			return invalid()
		}
		return s, nil
	}
	// A node can be revoked or rotated at the center after the backup.
	// The resulting mismatch must be reported, not treated as a clean match.
	checks := doctorReport{Passed: true, ControlSchema: m.Schema}
	checks.inspectLocal(ctx, root, false)
	for _, check := range checks.Checks {
		if check.Status != "fail" {
			continue
		}
		if check.Name != "node.registration" {
			return invalid()
		}
		s.drift = true
	}
	if !checks.Passed && !s.drift {
		return invalid()
	}
	db, err := snapshotDatabase(s.dbPath)
	if err != nil {
		return invalid()
	}
	defer db.Close()
	var paired int
	if db.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM recovery_pair)").Scan(&paired) != nil || paired != 0 {
		return invalid()
	}
	status, err := verifyControlVersion(ctx, db, hub.AuditKey, m.Schema)
	if err != nil || status.AuditEntries == 0 {
		return invalid()
	}
	if s.hash("control/operators.db") != "" && verifySnapshotOperators(ctx, hub) != nil {
		return invalid()
	}
	return s, nil
}

func rollbackRegistry(path string) bool {
	f, err := storage.OpenPrivate(path)
	if err != nil {
		return false
	}
	defer f.Close()
	var header [20]byte
	_, err = io.ReadFull(f, header[:])
	return err == nil && string(header[:16]) == "SQLite format 3\x00" && header[18] == 1 && header[19] == 1
}

func accessSchema(ctx context.Context, path string) ([32]byte, error) {
	var sum [32]byte
	db, err := snapshotDatabase(path)
	if err != nil {
		return sum, err
	}
	defer db.Close()
	// Include indexes, views and triggers. Physical page numbers can differ
	// after maintenance and are intentionally outside this comparison.
	rows, err := db.QueryContext(ctx, "SELECT type,name,tbl_name,coalesce(sql,'') FROM sqlite_schema ORDER BY type,name")
	if err != nil {
		return sum, err
	}
	defer rows.Close()
	hash := sha256.New()
	enc := json.NewEncoder(hash)
	for rows.Next() {
		var item [4]string
		if err := rows.Scan(&item[0], &item[1], &item[2], &item[3]); err != nil {
			return sum, err
		}
		if err := enc.Encode(item); err != nil {
			return sum, err
		}
	}
	copy(sum[:], hash.Sum(nil))
	return sum, rows.Err()
}

// A stream change is expected only on the restored side. The verified
// audit hash at the restored head must exist at the same current sequence.
func sameAccessHistory(ctx context.Context, current, restored accessSite, archiveStream, restoredStream string) bool {
	a, err := snapshotDatabase(current.dbPath)
	if err != nil {
		return false
	}
	defer a.Close()
	b, err := snapshotDatabase(restored.dbPath)
	if err != nil {
		return false
	}
	defer b.Close()
	var stream, original, head, match string
	var seq int64
	const oneStream = "SELECT uuid FROM siem_stream WHERE id=1 AND (SELECT COUNT(*) FROM siem_stream)=1"
	return a.QueryRowContext(ctx, oneStream).Scan(&stream) == nil && stream == archiveStream &&
		b.QueryRowContext(ctx, oneStream).Scan(&original) == nil && original == restoredStream &&
		b.QueryRowContext(ctx, "SELECT id,hash FROM audit ORDER BY id DESC LIMIT 1").Scan(&seq, &head) == nil && seq > 0 &&
		a.QueryRowContext(ctx, "SELECT hash FROM audit WHERE id=?", seq).Scan(&match) == nil &&
		hmac.Equal([]byte(match), []byte(head))
}
