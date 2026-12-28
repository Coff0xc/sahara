package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/storage"
	"github.com/Coff0xc/sahara/internal/store"
	"github.com/Coff0xc/sahara/internal/updates"
)

const updatePreflightUsage = "sahara update preflight (--personal | --site ABS_DIR) [--cache ABS_DIR --trust ABS_FILE --trust-sha256 HEX [--bundle ABS_DIR] [--root ABS_DIR --head new|HEX [--action install|activate|rollback --sequence N --program-sha256 HEX]]] [--json]"

var errUpdatePreflight = errors.New("离线更新预检发现阻塞项。请按报告核对，未作任何变更。")

// Separate parsing: no confirmation flag, snapshot, key or writable operation
// reaches this command. Do not reflect arbitrary arguments in diagnostics.
type preflightOptions struct {
	installOptions
	action         string
	personal, json bool
}

func parseUpdatePreflight(args []string) (preflightOptions, bool) {
	var o preflightOptions
	o.op = "installed"
	seen := map[string]bool{}
	fail := func() (preflightOptions, bool) { return preflightOptions{}, false }
	for len(args) > 0 {
		name, value, supplied := strings.Cut(args[0], "=")
		args = args[1:]
		if seen[name] {
			return fail()
		}
		seen[name] = true
		if name == "--json" || name == "--personal" {
			if supplied {
				return fail()
			}
			o.json, o.personal = seen["--json"], seen["--personal"]
			continue
		}
		if !supplied && len(args) > 0 {
			value, args = args[0], args[1:]
		}
		if value == "" || strings.HasPrefix(value, "--") {
			return fail()
		}
		switch name {
		case "--site":
			o.site = value
		case "--cache":
			o.cache = value
		case "--trust":
			o.trustFile = value
		case "--trust-sha256":
			o.pin = value
		case "--bundle":
			o.bundle = value
		case "--root":
			o.root = value
		case "--head":
			o.head = value
		case "--action":
			if value != "install" && value != "activate" && value != "rollback" {
				return fail()
			}
			o.action = value
		case "--program-sha256":
			o.program = value
		case "--sequence":
			n, err := strconv.ParseUint(value, 10, 64)
			if err != nil || n == 0 || strconv.FormatUint(n, 10) != value {
				return fail()
			}
			o.sequence = n
		default:
			return fail()
		}
	}
	if o.personal == (o.site != "") ||
		(o.cache == "" && (o.trustFile != "" || o.pin != "" || o.bundle != "" || o.root != "")) ||
		(o.cache != "" && (o.trustFile == "" || !proofDigest(o.pin))) ||
		(o.root == "" && (o.head != "" || o.action != "")) ||
		(o.root != "" && o.head != "new" && !proofDigest(o.head)) ||
		(o.action == "" && (o.program != "" || o.sequence != 0)) ||
		(o.action != "" && (o.sequence == 0 || !proofDigest(o.program))) {
		return fail()
	}
	return o, true
}

func runUpdatePreflight(ctx context.Context, args []string, out io.Writer, manager loginManager) error {
	if len(args) == 1 && (args[0] == "--help" || args[0] == "-h") {
		_, err := fmt.Fprintln(out, updatePreflightUsage+"\n可在线只读检查。先指定已有站点，再按需提供独立信任材料、缓存和版本回执。仅首次安装使用 new。目标序号及摘要须另行核准。此处不接收备份、密钥或确认参数。")
		return err
	}
	o, ok := parseUpdatePreflight(args)
	if !ok {
		return errors.New("请核对参数和独立凭据，参见 sahara update preflight --help。")
	}
	r := newPreflightReport(o)
	o.inspect(ctx, &r, manager)
	if ctx.Err() != nil {
		r.block("interrupted")
	}
	r.finish(o)
	var err error
	if o.json {
		err = json.NewEncoder(out).Encode(r)
	} else {
		err = r.print(out)
	}
	if err != nil {
		return err
	}
	if len(r.Blockers) > 0 {
		return errUpdatePreflight
	}
	return nil
}

// Reject ambiguous components before opening their descendants. Unlike the
// create commands this must also accept an existing version tree from which
// the operator is running this very program.
func preflightPath(path string, allowMissing bool) bool {
	if !utf8.ValidString(path) || !supportLocalName(path) {
		return false
	}
	var chain []string
	for dir := path; dir != filepath.Dir(dir); dir = filepath.Dir(dir) {
		base := filepath.Base(dir)
		if !filepath.IsLocal(base) || strings.TrimRight(base, " .") != base || strings.ContainsAny(base, "\\/:*?\"<>|") {
			return false
		}
		chain = append(chain, dir)
	}
	for i := len(chain) - 1; i >= 0; i-- {
		fi, err := os.Lstat(chain[i])
		if allowMissing && i == 0 && errors.Is(err, os.ErrNotExist) {
			return true
		}
		if err != nil || fi.Mode()&os.ModeSymlink != 0 || privateDirRedirected(chain[i]) || i != 0 && !fi.IsDir() {
			return false
		}
	}
	return true
}

func (o preflightOptions) inspect(ctx context.Context, r *preflightReport, manager loginManager) {
	if ctx.Err() != nil {
		return
	}
	if o.personal {
		o.site, _ = personalSitePath()
	}
	if !preflightPath(o.site, false) || !separateUpdateRoot(o.site) {
		r.block("site_path")
		return
	}
	site, err := selectExistingSite(o.site)
	if err != nil {
		if errors.Is(err, errSiteRetired) || errors.Is(err, errRetireMarker) {
			r.block("retired")
		} else {
			r.block("site_path")
		}
		return
	}
	o.site = site.root
	siteIdentity, err := fleetDirectoryIdentity(site.root)
	if err != nil {
		r.block("site_path")
		return
	}
	r.Site = "checked"
	if checkLocalEnvironment() != nil {
		r.block("environment")
	}
	r.space("site", site.root, 0)
	r.Login = retirementLoginState(manager, site.root)
	if r.Login != "absent" && r.Login != "unsupported" {
		if o.action != "" {
			r.block("login")
		} else {
			r.note("login")
		}
	}
	r.Locks = "none_observed"
	var audit string
	for _, role := range localRoles {
		cfg, err := site.site.roleConfig(site.root, role)
		if err != nil {
			r.Site = "unavailable"
			r.Locks = "unavailable"
			r.block("profile")
			return
		}
		if cfg.RecoveryReplica != "" || cfg.TrialTLSCert != "" || cfg.TrialTLSKey != "" {
			r.block("scope")
		}
		for _, ref := range []string{cfg.ControlCA, cfg.ControlTLSCert, cfg.ControlTLSKey, cfg.SensorTLSCert, cfg.SensorTLSKey, cfg.SensorTLSCA, cfg.CaseSigningKeyFile, cfg.ScenarioBundle} {
			// Only inspect references already in memory. Opening their
			// targets here could follow an external deployment path.
			if ref != "" && !snapshotUnder(site.root, ref) {
				r.block("scope")
			}
		}
		if role == "control" {
			if len(cfg.AuditKey) < 32 {
				r.Site = "unavailable"
				r.block("profile")
				return
			}
			audit = cfg.AuditKey
		}
		switch roleOwnership(site.root, role) {
		case "held":
			r.Locks = "observed"
		case "unknown":
			r.Locks = "unavailable"
			r.block("profile")
			return
		}
	}
	path := filepath.Join(site.root, "control", "control.db")
	db, err := storage.OpenPrivate(path)
	if err != nil || privatefile.CheckDatabase(path) != nil {
		if db != nil {
			_ = db.Close()
		}
		r.block("database")
		return
	}
	fi, err := db.Stat()
	_ = db.Close()
	if err != nil {
		r.block("database")
		return
	}
	clean := cleanLocalDatabase(path)
	version, err := controlBaseVersion(ctx, path)
	if err != nil || version < 0 {
		r.block("database")
		return
	}
	r.SiteSchema = version
	r.Database = "base_file"
	if !clean || !cleanLocalDatabase(path) || r.Locks == "observed" {
		r.Database = "base_only"
		r.note("online")
	}
	if version == 22 && store.SchemaVersion == 23 {
		r.block("upgrade_site")
	} else if version != store.SchemaVersion {
		r.block("schema")
	}
	if o.cache != "" && ctx.Err() == nil {
		o.materials(ctx, r, audit)
	}
	// installSiteSnapshot uses the system temporary directory. The true
	// requirement includes the archive and restored files and is unknown
	// until the offline preview. Check only the fixed reserve used by
	// decodeSiteArchive. Do not test writability by creating a file.
	dir, err := selfTestParent(os.TempDir())
	if err != nil || !separateUpdateRoot(filepath.Join(dir, "temporary")) {
		r.Space = append(r.Space, preflightSpace{Use: "temporary", State: "unavailable"})
		r.block("temporary")
	} else {
		r.space("temporary", dir, 64<<20)
	}
	// No lease spans the operation. Reject observable profile or database
	// replacements without mistaking ordinary live writes for a new site.
	after, statErr := privatefile.StatRegular(path)
	hub, configErr := site.site.roleConfig(site.root, "control")
	if site.check() != nil || !fleetDirectoryUnchanged(site.root, siteIdentity) || statErr != nil || !os.SameFile(fi, after) || configErr != nil || hub.AuditKey != audit {
		r.block("changed")
	}
}

// Compare against the invoked program only. A running service can still be
// using a different build. Never expose either digest or executable path.
func preflightProgram(ctx context.Context, expected string) string {
	path, err := os.Executable()
	if err != nil {
		return "unavailable"
	}
	f, err := os.Open(path)
	if err != nil {
		return "unavailable"
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > updates.MaxBinaryBytes {
		return "unavailable"
	}
	digest, err := copySiteBytes(ctx, io.Discard, f, info.Size())
	if err != nil {
		return "unavailable"
	}
	after, statErr := f.Stat()
	current, pathErr := os.Stat(path)
	if statErr != nil || pathErr != nil || !os.SameFile(info, current) || after.Size() != info.Size() || !after.ModTime().Equal(info.ModTime()) {
		return "unavailable"
	}
	if digest == expected {
		return "same_bytes"
	}
	return "different"
}

type preflightSpace struct {
	Use     string `json:"use"`
	State   string `json:"state"`
	Free    int64  `json:"available_mib"`
	Minimum int64  `json:"minimum_mib,omitempty"`
}

func (r *preflightReport) space(use, path string, minimum int64) {
	const mib = 1 << 20
	free, err := storage.Available(path)
	entry := preflightSpace{Use: use, State: "observed", Minimum: (minimum + mib - 1) / mib}
	if err != nil {
		entry.State = "unavailable"
		r.block("space")
	} else {
		entry.Free = free / mib
		if free < minimum || free == 0 {
			entry.State = "insufficient"
			r.block("space")
		}
	}
	r.Space = append(r.Space, entry)
}
