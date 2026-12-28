package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/storage"
	"github.com/Coff0xc/sahara/internal/store"
	"github.com/google/uuid"
)

// Only the ordinal references and ciphertext hashes are exported. In particular
// the key path, key digest and grouping inputs never enter a catalogReport.
type catalogRoot struct {
	path    string
	info    os.FileInfo
	names   []string
	summary catalogDirectory
}
type catalogSource struct{ manifest, stream string }
type catalogInput struct {
	root         int
	archive, key retentionInput
	item         catalogItem
	source       catalogSource
}
type catalogScan struct {
	opts          catalogOptions
	roots         []catalogRoot
	keyDir        catalogRoot
	temp          string
	budget        int64
	stopTemporary bool
	entries       []catalogInput
}

func catalogDirectoryInfo(path string) os.FileInfo {
	if privateDirLocation(path) != "" {
		return nil
	}
	// Check ancestors in order, without requiring permission to write to the
	// archive directory. In particular, do not follow a directory junction.
	var chain []string
	for p := path; p != filepath.Dir(p); p = filepath.Dir(p) {
		chain = append(chain, p)
	}
	var info os.FileInfo
	for i := len(chain) - 1; i >= 0; i-- {
		p := chain[i]
		var err error
		info, err = os.Lstat(p)
		if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 || privateDirRedirected(p) {
			return nil
		}
		for _, marker := range []string{fleetNodeManifest, fleetAdminManifest, "role.lock", restartFile} {
			if _, err := os.Lstat(filepath.Join(p, marker)); !errors.Is(err, os.ErrNotExist) {
				return nil
			}
		}
	}
	if !privateDirVolume(path) || privatefile.CheckDirectory(path) != nil || !separateUpdateRoot(filepath.Join(path, "candidate")) {
		return nil
	}
	if canonical, err := storage.CanonicalDirectory(path); err != nil || !strings.EqualFold(canonical, path) {
		return nil
	}
	return info
}

func (d catalogRoot) same() bool {
	if d.info == nil {
		return false
	}
	now := catalogDirectoryInfo(d.path)
	return now != nil && os.SameFile(now, d.info) && now.ModTime().Equal(d.info.ModTime())
}

func (d catalogRoot) discover() ([]string, string) {
	if d.info == nil {
		return nil, "directory_unavailable"
	}
	f, err := os.Open(d.path)
	if err != nil {
		return nil, "directory_unavailable"
	}
	defer f.Close()
	if opened, err := f.Stat(); err != nil || !os.SameFile(opened, d.info) {
		return nil, "directory_changed"
	}
	var names []string
	seen := 0
	for {
		entries, err := f.ReadDir(min(128, maxCatalogEntries+1-seen))
		if err != nil && !errors.Is(err, io.EOF) {
			return nil, "directory_unavailable"
		}
		seen += len(entries)
		if seen > maxCatalogEntries {
			return nil, "directory_limit"
		}
		for _, e := range entries {
			if strings.HasSuffix(e.Name(), ".tar.age") {
				names = append(names, e.Name())
			}
		}
		if len(entries) == 0 || errors.Is(err, io.EOF) {
			break
		}
	}
	if len(names) == 0 {
		return nil, "empty"
	}
	slices.Sort(names)
	return names, "ok"
}

func (s *catalogScan) discover(ctx context.Context) error {
	o := s.opts
	if o.keys != "" {
		s.keyDir = catalogRoot{path: o.keys, info: catalogDirectoryInfo(o.keys)}
	}
	remaining := maxCatalogFiles
	for i, path := range o.roots {
		if err := ctx.Err(); err != nil {
			return err
		}
		d := catalogRoot{path: path, info: catalogDirectoryInfo(path), summary: catalogDirectory{Ref: fmt.Sprintf("D%d", i+1)}}
		if d.info != nil {
			if s.keyDir.info != nil && os.SameFile(d.info, s.keyDir.info) {
				return errCatalogArgs
			}
			for _, prior := range s.roots {
				if prior.info != nil && os.SameFile(d.info, prior.info) {
					return errCatalogArgs
				}
			}
		}
		d.names, d.summary.Status = d.discover()
		d.summary.Candidates = len(d.names)
		if len(d.names) > remaining {
			// Never silently rank a partial prefix as the latest recovery point.
			d.names = nil
			d.summary.Status = "candidate_limit"
		}
		remaining -= len(d.names)
		s.roots = append(s.roots, d)
	}
	if o.mode == "full" {
		tmp, err := selfTestParent(os.TempDir())
		if err == nil && privateDirVolume(tmp) && separateUpdateRoot(filepath.Join(tmp, "catalog")) && !snapshotUnder(o.keys, tmp) {
			s.temp = tmp
			for _, p := range o.roots {
				if snapshotUnder(p, tmp) {
					s.temp = ""
					break
				}
			}
		}
	}
	return nil
}

func scanSiteBackups(ctx context.Context, o catalogOptions, progress io.Writer) (catalogReport, error) {
	s := catalogScan{opts: o, budget: maxCatalogBytes}
	if err := s.discover(ctx); err != nil {
		return catalogReport{}, err
	}
	for i, dir := range s.roots {
		for j, name := range dir.names {
			if err := ctx.Err(); err != nil {
				return catalogReport{}, err
			}
			ref := fmt.Sprintf("%s-%03d", dir.summary.Ref, j+1)
			if _, err := fmt.Fprintln(progress, "正在检查", ref); err != nil {
				return catalogReport{}, errCatalogOutput
			}
			s.entries = append(s.entries, s.inspect(ctx, i, ref, name))
		}
	}
	return s.finish(ctx)
}

func emptyCatalogItem(ref string) catalogItem {
	return catalogItem{Ref: ref, Match: "unknown", Decryption: "not_run", Site: "not_run", Freshness: "unknown"}
}

func (s *catalogScan) inspect(ctx context.Context, root int, ref, name string) catalogInput {
	v := catalogInput{root: root, item: emptyCatalogItem(ref)}
	v.item.Status = s.read(ctx, &v, name)
	return v
}

func (s *catalogScan) read(ctx context.Context, v *catalogInput, name string) string {
	dir := s.roots[v.root]
	if !dir.same() {
		return "directory_changed"
	}
	path := filepath.Join(dir.path, name)
	if name == ".tar.age" || privateDirLocation(path) != "" {
		return "archive_unavailable"
	}
	fi, err := privatefile.StatRegular(path)
	if err != nil || fi.Size() <= 0 {
		return "archive_unavailable"
	}
	if fi.Size() > maxCatalogOne || fi.Size() > s.budget {
		return "size_limit"
	}
	s.budget -= fi.Size()
	v.archive, err = readRetentionInput(ctx, path, fi.Size())
	if err != nil || !os.SameFile(v.archive.info, fi) || v.archive.info.Size() != fi.Size() || !v.archive.info.ModTime().Equal(fi.ModTime()) {
		return "archive_unavailable"
	}
	item := &v.item
	item.Size = fi.Size()
	item.Digest = v.archive.hash
	item.Match = "not_supplied"
	if len(s.opts.digests) != 0 {
		item.Record = s.opts.digests[item.Digest]
		if item.Record == 0 {
			item.Match = "not_selected"
			return "excluded"
		}
		item.Match = "matched"
	}
	if s.opts.mode == "list" {
		return "listed"
	}
	// The isolated doctor rejects external AI journals. Distinguish an
	// incompatible checking environment from a damaged backup, and avoid
	// opening key material when the site cannot be checked here.
	if s.opts.mode == "full" && checkLocalEnvironment() != nil {
		return "environment_conflict"
	}
	if !s.keyDir.same() {
		return "key_directory_unavailable"
	}
	key := s.opts.key
	if key == "" {
		key = filepath.Join(s.keyDir.path, strings.TrimSuffix(name, ".tar.age")+".key")
	}
	if !catalogKeyName(key) || privateDirLocation(key) != "" {
		return "key_invalid"
	}
	if _, err := os.Lstat(key); errors.Is(err, os.ErrNotExist) {
		return "key_missing"
	}
	v.key, err = readRetentionInput(ctx, key, 44)
	if err != nil || v.key.info.Size() != 44 {
		return "key_invalid"
	}
	pass, err := snapshotPassphrase(key)
	if err != nil {
		return "key_invalid"
	}
	return s.check(ctx, v, pass)
}

var errCatalogShape = errors.New("unsupported whole-site archive inventory")

// Other Sahara products use the same .tar.age envelope. A manifest that
// lacks required roles is never counted as a decrypted whole-site backup.
func catalogShape(m siteManifest) error {
	required := map[string]bool{"site.json": true, "control/control.db": true, "control/.env": true, "sensor/.env": true, "terminal/.env": true}
	for _, e := range m.Files {
		if required[e.Name] && e.Size > 0 {
			delete(required, e.Name)
		}
	}
	if len(required) != 0 {
		return errCatalogShape
	}
	return nil
}

func (s *catalogScan) check(ctx context.Context, v *catalogInput, pass string) (status string) {
	stage := ""
	item := &v.item
	if s.opts.mode == "full" {
		if s.temp == "" || s.stopTemporary {
			return "workspace"
		}
		var err error
		stage, err = privatefile.MkdirTemp(s.temp, ".sahara-catalog-")
		if err != nil {
			return "workspace"
		}
		info, err := os.Lstat(stage)
		if err != nil || !info.IsDir() || privatefile.CheckDirectory(stage) != nil {
			s.stopTemporary = true
			return "cleanup_unverified"
		}
		defer func() {
			// Only this invocation's unpublished temporary reconstruction is
			// eligible for cleanup, never either input or a restore destination.
			end, err := os.Lstat(stage)
			if err != nil || !os.SameFile(end, info) || privatefile.CheckDirectory(stage) != nil || os.RemoveAll(stage) != nil {
				s.stopTemporary = true
				status = "cleanup_unverified"
			}
		}()
	}
	if !catalogInputStable(v.archive) || !catalogInputStable(v.key) {
		return "inputs_changed"
	}
	m, err := decodeScopedArchive(ctx, v.archive.path, stage, pass, catalogShape)
	if errors.Is(err, errSnapshotIO) {
		item.Decryption = "incomplete"
		return "workspace"
	}
	if errors.Is(err, errCatalogShape) {
		item.Decryption = "incomplete"
		return "unsupported_scope"
	}
	if err != nil {
		item.Decryption = "failed"
		return "archive_invalid"
	}
	item.Decryption = "passed"
	created := m.Created.UTC()
	if created.Year() < 1 || created.Year() > 9999 {
		return "archive_invalid"
	}
	item.Created = &created
	item.Schema = m.Schema
	if created.After(time.Now().UTC()) {
		return "future_time"
	}
	if stage == "" {
		return "decrypted"
	}
	item.Site = "failed"
	if validateSnapshotSite(ctx, stage, m) != nil {
		return "site_invalid"
	}
	after, err := inventorySite(ctx, stage)
	if err != nil || !m.equal(after) {
		return "site_invalid"
	}
	// A restored branch receives a new stream UUID. Do not merge it with
	// the original just because the device label and ports are unchanged.
	db, err := snapshotDatabase(filepath.Join(stage, "control", "control.db"))
	if err != nil {
		return "site_invalid"
	}
	var stream string
	err = db.QueryRowContext(ctx, "SELECT uuid FROM siem_stream WHERE id=1").Scan(&stream)
	if errors.Join(err, db.Close()) != nil {
		return "site_invalid"
	}
	id, err := uuid.Parse(stream)
	if err != nil || id == uuid.Nil {
		return "site_invalid"
	}
	v.source = catalogSource{manifest: (accessSite{manifest: m}).hash("site.json"), stream: id.String()}
	item.Site = "passed"
	return "verified"
}

func catalogInputStable(v retentionInput) bool {
	if v.info == nil {
		return true
	}
	current, err := privatefile.StatRegular(v.path)
	return err == nil && os.SameFile(v.info, current) && current.Size() == v.info.Size() && current.ModTime().Equal(v.info.ModTime())
}

// Files may change while a later, unrelated archive is being checked.
// Recheck both material identities and the selected directory inventory
// before considering even the first successful result.
func (s *catalogScan) finish(ctx context.Context) (catalogReport, error) {
	for i := range s.entries {
		if err := ctx.Err(); err != nil {
			return catalogReport{}, err
		}
		v := &s.entries[i]
		if v.archive.info != nil && (!s.roots[v.root].same() || !v.archive.unchanged(ctx)) ||
			v.key.info != nil && (!s.keyDir.same() || !v.key.unchanged(ctx)) {
			v.item = emptyCatalogItem(v.item.Ref)
			v.item.Status = "inputs_changed"
		}
	}
	for i := range s.roots {
		dir := &s.roots[i]
		if dir.summary.Status != "ok" {
			continue
		}
		if !dir.same() {
			dir.summary.Status = "directory_changed"
			continue
		}
		names, code := dir.discover()
		if code != "ok" || !slices.Equal(names, dir.names) {
			dir.summary.Status = "directory_changed"
		}
	}
	// Comparing the digests of many large files can itself take time.
	// Finish with a bounded metadata pass over all previously read files.
	keysStable := s.keyDir.same()
	for i := range s.entries {
		v := &s.entries[i]
		if v.item.Status == "inputs_changed" || !catalogInputStable(v.archive) || v.key.info != nil && (!keysStable || !catalogInputStable(v.key)) {
			v.item = emptyCatalogItem(v.item.Ref)
			v.item.Status = "inputs_changed"
		}
	}
	if err := ctx.Err(); err != nil {
		return catalogReport{}, err
	}
	return s.summarize(time.Now().UTC()), nil
}

func (s *catalogScan) summarize(now time.Time) catalogReport {
	r := catalogReport{
		Format: "sahara-site-backups-v1", Evaluated: now, Status: "ok", Check: s.opts.mode,
		AgeSeconds: int64(s.opts.age / time.Second), Digests: len(s.opts.digests),
		Items: []catalogItem{}, Groups: []catalogGroup{}, CleanupUnknown: s.stopTemporary,
	}
	for _, d := range s.roots {
		r.Dirs = append(r.Dirs, d.summary)
		if d.summary.Status != "ok" {
			r.Status = "review"
		}
	}
	matched := map[int]bool{}
	first := map[string]string{}
	groups := map[catalogSource]int{}
	dates := map[string]time.Time{}
	fresh := false
	for _, v := range s.entries {
		item := v.item
		if r.Dirs[v.root].Status != "ok" {
			item = emptyCatalogItem(item.Ref)
			item.Status = "directory_changed"
		}
		if item.Digest != "" {
			item.SameAs = first[item.Digest]
			if item.SameAs == "" {
				first[item.Digest] = item.Ref
			}
			if item.Match == "matched" {
				matched[item.Record] = true
			}
		}
		if item.Decryption == "passed" {
			r.Decrypted++
		}
		if item.Created != nil {
			switch {
			case item.Created.After(now) || item.Status == "future_time":
				item.Status = "future_time"
			case now.Sub(*item.Created) > s.opts.age:
				item.Freshness = "older_than_limit"
				r.Expired++
			default:
				item.Freshness = "within_age"
			}
		}
		switch item.Status {
		case "listed":
		case "excluded":
			r.Excluded++
		case "decrypted":
			fresh = fresh || item.Freshness == "within_age"
		case "verified":
			r.Verified++
			index, ok := groups[v.source]
			if !ok {
				index = len(r.Groups)
				groups[v.source] = index
				r.Groups = append(r.Groups, catalogGroup{Ref: fmt.Sprintf("S%d", index+1)})
			}
			g := &r.Groups[index]
			item.Group = g.Ref
			dates[item.Ref] = *item.Created
			if g.Latest == "" || item.Created.After(dates[g.Latest]) {
				g.Latest = item.Ref
			}
			if item.Schema == store.SchemaVersion && item.Freshness == "within_age" && (g.Current == "" || item.Created.After(dates[g.Current])) {
				g.Current = item.Ref
			}
		default:
			r.Failed++
		}
		r.Items = append(r.Items, item)
	}
	for n := 1; n <= r.Digests; n++ {
		if !matched[n] {
			r.MissingRefs = append(r.MissingRefs, n)
		}
	}
	r.Missing = len(r.MissingRefs)
	for _, g := range r.Groups {
		if g.Current == "" {
			r.Status = "review"
		}
	}
	if r.CleanupUnknown || r.Failed > 0 || r.Missing > 0 || len(r.Items) == r.Excluded || r.Check == "decrypt" && !fresh || r.Check == "full" && r.Verified == 0 {
		r.Status = "review"
	}
	return r
}
