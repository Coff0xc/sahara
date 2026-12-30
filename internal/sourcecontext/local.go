// Package sourcecontext reads selected projections from operator-supplied
// references in local files. It has no network client or result cache.
package sourcecontext

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/Coff0xc/sahara/internal/storage"
	maxminddb "github.com/oschwald/maxminddb-golang/v2"
)

const (
	maxDatabaseSize = 64 << 20
	MaxAge          = 90 * 24 * time.Hour
)

type Field struct {
	Status        string `json:"status"`
	BuiltAt       int64  `json:"built_at,omitempty"`
	SHA256Matched bool   `json:"sha256_matched,omitempty"`
	CountryCode   string `json:"country_code,omitempty"`
	Number        uint32 `json:"number,omitempty"`
	Organization  string `json:"organization,omitempty"`
}

type Result struct {
	Status    string           `json:"status"`
	Country   *Field           `json:"country,omitempty"`
	ASN       *Field           `json:"asn,omitempty"`
	Indicator *IndicatorResult `json:"indicator,omitempty"`
}

type database struct {
	reader     *maxminddb.Reader
	configured bool
	pinned     bool
}

type Reference struct {
	File   string
	SHA256 string
}

type Local struct {
	mu           sync.RWMutex
	country, asn database
	indicators   *indicatorIndex
}

// Managed profiles cannot depend on external geographic data files. A
// direct invocation using a managed state directory follows the same rule.
func Managed(path string) bool {
	dir, err := filepath.Abs(path)
	if err != nil {
		return true
	}
	if resolved, err := filepath.EvalSymlinks(dir); err == nil {
		dir = resolved
	}
	for ; dir != filepath.Dir(dir); dir = filepath.Dir(dir) {
		if _, err := os.Lstat(filepath.Join(dir, "site.json")); !errors.Is(err, os.ErrNotExist) {
			return true
		}
	}
	return false
}

func Open(state, country, asn string) *Local {
	return OpenWithIndicators(state, country, asn, "", "")
}

func OpenWithIndicators(state, country, asn, file, pin string) *Local {
	return OpenReferences(state, Reference{File: country}, Reference{File: asn}, file, pin)
}

func OpenReferences(state string, country, asn Reference, file, pin string) *Local {
	local := &Local{country: load(state, country, "Country"), asn: load(state, asn, "ASN")}
	if file != "" || pin != "" {
		index, err := loadIndicators(state, file, pin)
		if err != nil {
			index = &indicatorIndex{} // Optional reference unavailable. Never fall back to another file.
		}
		local.indicators = index
	}
	return local
}

func referenceDirectory(state, path string) string {
	dir, err := storage.CanonicalDirectory(filepath.Dir(path))
	if err != nil || Managed(dir) {
		return ""
	}
	local, err := filepath.Abs(state)
	if err != nil {
		return ""
	}
	if resolved, err := filepath.EvalSymlinks(local); err == nil {
		local = resolved
	}
	if rel, err := filepath.Rel(local, dir); err == nil && filepath.IsLocal(rel) {
		return ""
	}
	return dir
}

func referenceUnchanged(file string, opened *os.File, before os.FileInfo) bool {
	current, err := opened.Stat()
	if err != nil || !os.SameFile(before, current) || before.Size() != current.Size() || !before.ModTime().Equal(current.ModTime()) {
		return false
	}
	// A new hard link or changed ACL need not affect the file identity,
	// length or modification time. Repeat the private open at the currently
	// resolved location as well as checking the handle that supplied bytes.
	f, err := storage.OpenPrivate(file)
	if err != nil {
		return false
	}
	after, err := f.Stat()
	return f.Close() == nil && err == nil && os.SameFile(before, after) && before.Size() == after.Size() && before.ModTime().Equal(after.ModTime())
}

// Keep canonical local paths, including system aliases, but require the
// requested path to continue resolving to the same private directory.
func referenceDirectoryAfter(state, path string, before os.FileInfo) string {
	dir := referenceDirectory(state, path)
	if dir == "" {
		return ""
	}
	current, err := os.Open(dir)
	if err != nil {
		return ""
	}
	after, err := current.Stat()
	if current.Close() != nil || err != nil || !os.SameFile(before, after) {
		return ""
	}
	return dir
}

func referenceBytes(state, path, suffix string, max int64) []byte {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path || !strings.HasSuffix(path, suffix) ||
		strings.HasPrefix(filepath.FromSlash(path), `\\`) || strings.Contains(path[len(filepath.VolumeName(path)):], ":") {
		return nil
	}
	dir := referenceDirectory(state, path)
	if dir == "" {
		return nil
	}
	folder, err := os.Open(dir)
	if err != nil {
		return nil
	}
	defer folder.Close()
	beforeDir, err := folder.Stat()
	if err != nil || !beforeDir.IsDir() {
		return nil
	}
	file := filepath.Join(dir, filepath.Base(path))
	f, err := storage.OpenPrivate(file)
	if err != nil {
		return nil
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || info.Size() < 1 || info.Size() > max {
		return nil
	}
	data := make([]byte, info.Size())
	if _, err := io.ReadFull(f, data); err != nil {
		clear(data)
		return nil
	}
	currentDir := referenceDirectoryAfter(state, path, beforeDir)
	if currentDir == "" || !referenceUnchanged(filepath.Join(currentDir, filepath.Base(path)), f, info) {
		clear(data)
		return nil
	}
	return data
}

func load(state string, reference Reference, kind string) database {
	d := database{configured: reference.File != "" || reference.SHA256 != ""}
	data := referenceBytes(state, reference.File, ".mmdb", maxDatabaseSize)
	if data == nil {
		return d
	}
	if reference.SHA256 != "" {
		digest := sha256.Sum256(data)
		if hex.EncodeToString(digest[:]) != reference.SHA256 {
			clear(data)
			return d
		}
	}
	db, err := maxminddb.OpenBytes(data)
	if err != nil {
		return d
	}
	name := db.Metadata.DatabaseType
	if (name != "GeoLite2-"+kind && name != "GeoIP2-"+kind) || db.Metadata.BuildEpoch == 0 || db.Verify() != nil {
		_ = db.Close()
		return d
	}
	d.reader = db
	d.pinned = reference.SHA256 != ""
	return d
}

func (local *Local) Close() {
	local.mu.Lock()
	defer local.mu.Unlock()
	if local.indicators != nil {
		clear(local.indicators.entries)
		*local.indicators = indicatorIndex{}
	}
	for _, d := range []*database{&local.country, &local.asn} {
		if d.reader != nil {
			_ = d.reader.Close()
			d.reader = nil
		}
	}
}

// Do not infer public context from private, documentation or transition
// networks, even if a supplied database contains a matching supernet.
var special = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"), netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("192.0.0.0/24"), netip.MustParsePrefix("192.0.2.0/24"),
	netip.MustParsePrefix("192.88.99.0/24"), netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("198.51.100.0/24"), netip.MustParsePrefix("203.0.113.0/24"), netip.MustParsePrefix("240.0.0.0/4"),
	netip.MustParsePrefix("2001::/23"), netip.MustParsePrefix("2001:db8::/32"), netip.MustParsePrefix("2002::/16"),
	netip.MustParsePrefix("3fff::/20"),
}

func publicAddress(peer string) (netip.Addr, bool) {
	ip, err := netip.ParseAddr(peer)
	if err != nil || ip.Zone() != "" {
		return netip.Addr{}, false
	}
	ip = ip.Unmap()
	if !ip.IsGlobalUnicast() || ip.IsPrivate() || ip.Is6() && !netip.MustParsePrefix("2000::/3").Contains(ip) {
		return netip.Addr{}, false
	}
	for _, p := range special {
		if p.Contains(ip) {
			return netip.Addr{}, false
		}
	}
	return ip, true
}

func (local *Local) LookupAt(peer string, observed float64, now time.Time) Result {
	ip, ok := publicAddress(peer)
	if !ok {
		return Result{Status: "non_public"}
	}
	return local.lookup(ip, observed, now)
}

func (local *Local) lookup(ip netip.Addr, observed float64, now time.Time) Result {
	local.mu.RLock()
	defer local.mu.RUnlock()
	return Result{Status: "checked", Country: local.country.lookup(ip, now, true), ASN: local.asn.lookup(ip, now, false),
		Indicator: local.indicators.lookup(ip, observed, now)}
}

func (d database) lookup(ip netip.Addr, now time.Time, country bool) *Field {
	if !d.configured {
		return nil
	}
	out := &Field{Status: "unavailable"}
	if d.reader == nil {
		return out
	}
	out.SHA256Matched = d.pinned
	built := d.reader.Metadata.BuildTime()
	if built.Unix() <= 0 || built.After(now) {
		return out
	}
	out.BuiltAt = built.Unix()
	if now.Sub(built) > MaxAge {
		out.Status = "stale"
		return out
	}
	if d.reader.Metadata.IPVersion == 4 && ip.Is6() {
		out.Status = "not_found"
		return out
	}
	record := d.reader.Lookup(ip)
	if record.Err() != nil {
		return out
	}
	if !record.Found() {
		out.Status = "not_found"
		return out
	}
	if country {
		var item struct {
			Country struct {
				ISOCode string `maxminddb:"iso_code"`
			} `maxminddb:"country"`
		}
		if record.Decode(&item) != nil {
			return out
		}
		code := item.Country.ISOCode
		if code == "" {
			out.Status = "not_found"
			return out
		}
		if len(code) != 2 || code[0] < 'A' || code[0] > 'Z' || code[1] < 'A' || code[1] > 'Z' {
			return out
		}
		out.CountryCode = code
	} else {
		var item struct {
			Number       uint32 `maxminddb:"autonomous_system_number"`
			Organization string `maxminddb:"autonomous_system_organization"`
		}
		if record.Decode(&item) != nil {
			return out
		}
		name := item.Organization
		if item.Number == 0 || item.Number == ^uint32(0) || len(name) > 256 || !utf8.ValidString(name) || strings.IndexFunc(name, func(r rune) bool { return !unicode.IsPrint(r) }) >= 0 {
			return out
		}
		out.Number, out.Organization = item.Number, strings.TrimSpace(name)
	}
	out.Status = "available"
	return out
}
