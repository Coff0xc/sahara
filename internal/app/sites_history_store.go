package app

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/storage"
)

const (
	historyPlanName  = "plan.sites-history.json"
	historyPlanV1    = "sahara-sites-history-plan-v1"
	historyEntryV1   = "sahara-sites-history-entry-v1"
	historyKeyPrefix = "sahara-sites-history-key-v1."
	maxHistorySlots  = 1008
	maxHistoryWindow = 168
	maxHistoryEntry  = 64 << 10
)

var (
	errHistoryStore     = errors.New("use a dedicated private history directory and a separate private *.sites-history.key outside all managed state")
	errHistoryInput     = errors.New("history files, key, sequence or clock could not be verified. Preserve the complete directory and check custody before retrying")
	errHistoryBinding   = errors.New("registered sites or trust roots differ. Check the approved profile or initialize a separate history")
	errHistoryBusy      = errors.New("history in use. Retry after the current operation")
	errHistoryDuplicate = errors.New("current interval already recorded. Run sites-history report instead of sampling again")
	errHistoryEnded     = errors.New("history window closed. Keep the records and initialize a separate history")
	errHistoryPublish   = errors.New("publication not confirmed. Preserve all files, verify with sites-history report and never replace a record")
	errHistoryReview    = errors.New("observations need review. Inspect missing intervals, version continuity and site issues")
)

// Only local custody files contain these tags. They identify the authorized
// TLS endpoints and queue membership without copying credentials or node IDs.
type historySite struct {
	Alias    string `json:"alias"`
	Endpoint string `json:"endpoint_hmac"`
	Trust    string `json:"trust_hmac"`
}
type historyPlan struct {
	Format  string        `json:"format"`
	Created int64         `json:"created_at"`
	Every   int64         `json:"interval_seconds"`
	Slots   int           `json:"slots"`
	Sites   []historySite `json:"sites"`
	MAC     string        `json:"hmac_sha256,omitempty"`
}
type historyEntry struct {
	Format   string           `json:"format"`
	Slot     int              `json:"slot"`
	Started  int64            `json:"started_at"`
	Finished int64            `json:"finished_at"`
	Sites    []historyReading `json:"sites"`
	Previous string           `json:"previous"`
	MAC      string           `json:"hmac_sha256,omitempty"`
}
type sitesLedger struct {
	dir               string
	dirInfo, planInfo os.FileInfo
	plan              historyPlan
	key               []byte
	last              *historyEntry
	entries           map[int]*historyEntry
	latest            [maxObservedSites]int64 // latest verified center clock, across gaps and failures
	lease             *os.File
}

func historyMAC(key []byte, scope string, data any) string {
	raw, err := json.Marshal(data)
	if err != nil {
		return ""
	}
	mac := hmac.New(sha256.New, key)
	_, _ = mac.Write([]byte("sahara:sites-history:v1:" + scope + "\n"))
	_, _ = mac.Write(raw)
	return hex.EncodeToString(mac.Sum(nil))
}

func (p historyPlan) signature(key []byte) string {
	p.MAC = ""
	return historyMAC(key, "plan", p)
}
func (e historyEntry) signature(key []byte) string {
	e.MAC = ""
	return historyMAC(key, "sample", e)
}
func (p historyPlan) slot(at int64) int {
	if at < p.Created {
		return 0
	}
	return 1 + int((at-p.Created)/p.Every)
}
func (p historyPlan) start(slot int) int64 { return p.Created + int64(slot-1)*p.Every }
func historySampleName(slot int) string    { return fmt.Sprintf("%04d.sites-history.json", slot) }

// Every file in a history directory is part of its authenticated inventory.
// Never add another ledger, key or HTML report there.
func outsideSitesHistory(path string) bool {
	for parent := filepath.Dir(path); ; parent = filepath.Dir(parent) {
		if _, err := os.Lstat(filepath.Join(parent, historyPlanName)); !errors.Is(err, os.ErrNotExist) {
			return false
		}
		if parent == filepath.Dir(parent) {
			return true
		}
	}
}

func historyPaths(dir, key string, fresh bool) (string, string, error) {
	if !strings.HasSuffix(key, ".sites-history.key") || dir == "" {
		return "", "", errHistoryStore
	}
	dir, err := fleetAdminPath(dir, fresh)
	if err != nil || !separateUpdateRoot(dir) || !outsideSitesHistory(dir) {
		return "", "", errHistoryStore
	}
	key, err = fleetAdminPath(key, fresh)
	if err != nil || !separateUpdateRoot(key) || !outsideSitesHistory(key) || strings.EqualFold(dir, key) || snapshotUnder(dir, key) {
		return "", "", errHistoryStore
	}
	if !fresh {
		resolved, err := storage.CanonicalDirectory(dir)
		if err != nil || resolved != dir || !separateUpdateRoot(filepath.Join(dir, historyPlanName)) {
			return "", "", errHistoryStore
		}
	}
	return dir, key, nil
}

func bindHistorySite(key []byte, t siteTarget) historySite {
	return historySite{
		Alias:    t.profile.Alias,
		Endpoint: historyMAC(key, "endpoint", []string{t.profile.Alias, t.authority, t.dial}),
		Trust:    historyMAC(key, "trust", t.ca),
	}
}

func (o historyOptions) create(ctx context.Context, now time.Time) (historyPlan, error) {
	dir, keyPath, err := historyPaths(o.dir, o.key, true)
	if err != nil {
		return historyPlan{}, err
	}
	targets, err := readSitesProfile(o.config)
	if err != nil {
		return historyPlan{}, err
	}
	p := historyPlan{Format: historyPlanV1, Created: now.Unix(), Every: int64(o.every / time.Second), Slots: o.slots}
	key := make([]byte, 32)
	defer clear(key)
	if _, err := rand.Read(key); err != nil {
		return historyPlan{}, errHistoryPublish
	}
	for _, target := range targets {
		if target.failure != "" {
			return historyPlan{}, errSitesInput
		}
		p.Sites = append(p.Sites, bindHistorySite(key, target))
	}
	p.MAC = p.signature(key)
	body, err := json.Marshal(p)
	if err != nil || !p.valid(key, now.Unix()) {
		return historyPlan{}, errHistoryInput
	}
	if err := ctx.Err(); err != nil {
		return historyPlan{}, err
	}
	// Only create new paths. Partial initialization never overwrites or
	// removes someone else's data, and must be retried with fresh names.
	if privatefile.Mkdir(dir) != nil || privatefile.CheckDirectory(dir) != nil {
		return historyPlan{}, errHistoryPublish
	}
	if privatefile.WriteExclusive(keyPath, []byte(historyKeyPrefix+base64.RawURLEncoding.EncodeToString(key)+"\n")) != nil ||
		syncUpdateDir(filepath.Dir(keyPath)) != nil || privatefile.WriteExclusive(filepath.Join(dir, historyPlanName), body) != nil ||
		syncUpdateDir(dir) != nil || syncUpdateDir(filepath.Dir(dir)) != nil {
		return historyPlan{}, errHistoryPublish
	}
	l, err := o.open(ctx, now, false)
	if err != nil {
		return historyPlan{}, errHistoryPublish
	}
	defer l.close()
	if l.plan.MAC != p.MAC {
		return historyPlan{}, errHistoryPublish
	}
	return p, nil
}

func (p historyPlan) valid(key []byte, now int64) bool {
	if p.Format != historyPlanV1 || p.Created <= 0 || p.Created > now || p.Slots < 2 || p.Slots > maxHistorySlots ||
		p.Every < 60 || p.Every > 86400 || p.Every%60 != 0 || len(p.Sites) < 1 || len(p.Sites) > maxObservedSites ||
		!proofDigest(p.MAC) || !hmac.Equal([]byte(p.MAC), []byte(p.signature(key))) {
		return false
	}
	seen := map[string]bool{}
	for _, site := range p.Sites {
		if !siteAlias.MatchString(site.Alias) || seen[site.Alias] || !proofDigest(site.Endpoint) || !proofDigest(site.Trust) {
			return false
		}
		seen[site.Alias] = true
	}
	return true
}

func (l *sitesLedger) head() string {
	if l.last != nil {
		return l.last.MAC
	}
	return l.plan.MAC
}

func (l *sitesLedger) validEntry(e *historyEntry, now int64) bool {
	if e.Format != historyEntryV1 || e.Slot < 1 || e.Slot > l.plan.Slots || e.Slot != l.plan.slot(e.Started) ||
		e.Finished < e.Started || e.Finished > now || e.Finished-e.Started > 30 || e.Previous != l.head() ||
		(l.last != nil && (e.Slot <= l.last.Slot || e.Started < l.last.Finished)) ||
		len(e.Sites) != len(l.plan.Sites) || !proofDigest(e.MAC) || !hmac.Equal([]byte(e.MAC), []byte(e.signature(l.key))) {
		return false
	}
	for i, reading := range e.Sites {
		if !reading.valid(l.plan.Sites[i].Alias, e.Started, e.Finished) {
			return false
		}
		if s := reading.Site.Snapshot; s != nil && s.Checked <= l.latest[i] {
			return false
		}
	}
	return true
}

func (l *sitesLedger) accept(entry *historyEntry) {
	l.entries[entry.Slot] = entry
	l.last = entry
	for i, reading := range entry.Sites {
		if s := reading.Site.Snapshot; s != nil {
			l.latest[i] = s.Checked
		}
	}
}

func readHistoryJSON(path string, output any) bool {
	raw, err := readUpdateFile(path, maxHistoryEntry)
	if err != nil || json.Unmarshal(raw, output) != nil {
		return false
	}
	// Only exact canonical, machine-written files are accepted. This also
	// excludes ambiguous names, duplicate fields and trailing content.
	want, err := json.Marshal(output)
	return err == nil && bytes.Equal(raw, want)
}

func (l *sitesLedger) close() {
	if l.lease != nil {
		unlockSiteFile(l.lease)
		_ = l.lease.Close()
		l.lease = nil
	}
	clear(l.key)
}
func (l *sitesLedger) locked() bool {
	if l.lease == nil || l.dirInfo == nil || l.planInfo == nil {
		return false
	}
	dir, dirErr := os.Lstat(l.dir)
	path := filepath.Join(l.dir, historyPlanName)
	open, err := l.lease.Stat()
	here, e := privatefile.StatRegular(path)
	if dirErr != nil || privatefile.CheckDirectory(l.dir) != nil || !os.SameFile(dir, l.dirInfo) || err != nil || e != nil ||
		!os.SameFile(here, open) || !os.SameFile(here, l.planInfo) || here.Size() != l.planInfo.Size() || !here.ModTime().Equal(l.planInfo.ModTime()) {
		return false
	}
	// The lease protects cooperating readers and writers. Recognize edits
	// by external tools as well, including a same-size, same-time rewrite.
	var current historyPlan
	return readHistoryJSON(path, &current) && current.MAC == l.plan.MAC && hmac.Equal([]byte(current.MAC), []byte(current.signature(l.key)))
}

func (l *sitesLedger) names() ([]string, error) {
	d, err := os.Open(l.dir)
	if err != nil {
		return nil, errHistoryInput
	}
	names, err := d.Readdirnames(l.plan.Slots + 2)
	_ = d.Close()
	if err != nil || len(names) > l.plan.Slots+1 || !slices.Contains(names, historyPlanName) {
		return nil, errHistoryInput
	}
	slices.Sort(names)
	return names, nil
}

// Verify that the authenticated set retained in memory is still present.
// The bound is one plan plus at most maxHistorySlots of maxHistoryEntry bytes.
func (l *sitesLedger) unchanged(ctx context.Context) bool {
	if ctx.Err() != nil || !l.locked() {
		return false
	}
	names, err := l.names()
	if err != nil || len(names) != len(l.entries)+1 {
		return false
	}
	for _, name := range names {
		if ctx.Err() != nil {
			return false
		}
		if name == historyPlanName {
			continue
		}
		var current historyEntry
		if !strings.HasSuffix(name, ".sites-history.json") || len(name) != len(historySampleName(1)) ||
			!readHistoryJSON(filepath.Join(l.dir, name), &current) || historySampleName(current.Slot) != name {
			return false
		}
		expected := l.entries[current.Slot]
		if expected == nil || current.MAC != expected.MAC || !hmac.Equal([]byte(current.MAC), []byte(current.signature(l.key))) {
			return false
		}
	}
	return ctx.Err() == nil && l.locked()
}

func (o historyOptions) open(ctx context.Context, now time.Time, write bool) (*sitesLedger, error) {
	dir, keyPath, err := historyPaths(o.dir, o.key, false)
	if err != nil {
		return nil, err
	}
	raw, err := readUpdateFile(keyPath, 128)
	if err != nil {
		return nil, errHistoryStore
	}
	defer clear(raw)
	if !bytes.HasPrefix(raw, []byte(historyKeyPrefix)) || len(raw) != len(historyKeyPrefix)+44 || raw[len(raw)-1] != '\n' {
		return nil, errHistoryInput
	}
	key, err := base64.RawURLEncoding.Strict().DecodeString(string(raw[len(historyKeyPrefix) : len(raw)-1]))
	if err != nil || len(key) != 32 {
		return nil, errHistoryInput
	}
	dirInfo, err := sitesDirectoryInfo(dir)
	if err != nil {
		clear(key)
		return nil, errHistoryStore
	}
	l := &sitesLedger{dir: dir, dirInfo: dirInfo, key: key, entries: make(map[int]*historyEntry)}
	success := false
	defer func() {
		if !success {
			l.close()
		}
	}()
	path := filepath.Join(dir, historyPlanName)
	file, err := storage.OpenPrivate(path)
	if err != nil {
		return nil, errHistoryInput
	}
	if lockSiteFile(file, write) != nil {
		_ = file.Close()
		return nil, errHistoryBusy
	}
	l.lease = file
	l.planInfo, err = file.Stat()
	if err != nil || !readHistoryJSON(path, &l.plan) || !l.plan.valid(key, now.Unix()) || !l.locked() {
		return nil, errHistoryInput
	}
	names, err := l.names()
	if err != nil {
		return nil, errHistoryInput
	}
	for _, name := range names {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if name == historyPlanName {
			continue
		}
		entry := new(historyEntry)
		if !strings.HasSuffix(name, ".sites-history.json") || len(name) != len(historySampleName(1)) ||
			!readHistoryJSON(filepath.Join(dir, name), entry) || name != historySampleName(entry.Slot) || !l.validEntry(entry, now.Unix()) {
			return nil, errHistoryInput
		}
		l.accept(entry)
	}
	if !l.unchanged(ctx) {
		return nil, errHistoryInput
	}
	success = true
	return l, nil
}

func (l *sitesLedger) publish(ctx context.Context, e *historyEntry) error {
	e.MAC = e.signature(l.key)
	raw, err := json.Marshal(e)
	if err != nil || len(raw) > maxHistoryEntry || !l.validEntry(e, e.Finished) || !l.unchanged(ctx) {
		return errHistoryPublish
	}
	target := filepath.Join(l.dir, historySampleName(e.Slot))
	stage := filepath.Join(l.dir, "pending-"+rand.Text()+".sites-history.json")
	if privatefile.WriteExclusive(stage, raw) != nil {
		return errHistoryPublish
	}
	// Publish via a no-replace hard link under the plan's exclusive lock.
	// The stage is our own new file. Existing history is never removed.
	if err := privatefile.Publish(stage, target); err != nil {
		_ = os.Remove(stage)
		return errHistoryPublish
	}
	if os.Remove(stage) != nil || syncUpdateDir(l.dir) != nil {
		return errHistoryPublish
	}
	var checked historyEntry
	if !l.locked() || !readHistoryJSON(target, &checked) || !l.validEntry(&checked, e.Finished) || checked.MAC != e.MAC {
		return errHistoryPublish
	}
	l.accept(&checked)
	if !l.unchanged(context.WithoutCancel(ctx)) {
		return errHistoryPublish
	}
	return nil
}
