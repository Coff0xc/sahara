package sourcecontext

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"net/netip"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/storage"
)

// Build a minimal, synthetic IPv4 MMDB with a single TEST-NET-2 prefix.
// Never ship database files or contact a public data service in tests.
func syntheticDatabase(kind, org string, build time.Time) []byte {
	var buf bytes.Buffer
	write := func(v ...byte) { buf.Write(v) }
	text := func(v string) {
		if len(v) < 29 {
			write(0x40 + byte(len(v)))
		} else {
			write(0x5d, byte(len(v)-29))
		}
		buf.WriteString(v)
	}
	const nodes = 24
	prefix := [3]byte{198, 51, 100}
	for i := 0; i < nodes; i++ {
		child := [2]byte{nodes, nodes}
		next := byte(i + 1)
		if i == nodes-1 {
			next = nodes + 16
		}
		child[(prefix[i/8]>>(7-i%8))&1] = next
		write(0, 0, child[0], 0, 0, child[1])
	}
	buf.Write(make([]byte, 16))
	write(0xe3)
	if kind == "Country" {
		text("country")
		write(0xe1)
		text("iso_code")
		text("ZZ")
		text("city")
		text("fixture-city")
	} else {
		text("autonomous_system_number")
		write(0xc2, 0xfb, 0xf0)
		text("autonomous_system_organization")
		text(org)
	}
	text("other")
	text("must-not-leak")
	write(0xab, 0xcd, 0xef)
	buf.WriteString("MaxMind.com")
	write(0xe9)
	text("binary_format_major_version")
	write(0xa1, 2)
	text("binary_format_minor_version")
	write(0xa0)
	text("ip_version")
	write(0xa1, 4)
	text("node_count")
	write(0xc1, nodes)
	text("record_size")
	write(0xa1, 24)
	text("database_type")
	text("GeoLite2-" + kind)
	text("description")
	write(0xe1)
	text("en")
	text("Synthetic TEST-NET")
	text("languages")
	write(1, 4)
	text("en")
	text("build_epoch")
	write(4, 2)
	buf.Write(binary.BigEndian.AppendUint32(nil, uint32(build.Unix())))
	return buf.Bytes()
}

func mmdbFile(t *testing.T, contents []byte) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "offline-private")
	if err := privatefile.Mkdir(dir); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "fixture.mmdb")
	if err := privatefile.WriteExclusive(path, contents); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestOfflineContextLocalReader(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	state := t.TempDir()
	country := mmdbFile(t, syntheticDatabase("Country", "", now))
	asn := mmdbFile(t, syntheticDatabase("ASN", "Synthetic Networks", now))
	data := Open(state, country, asn)
	defer data.Close()
	ip := netip.MustParseAddr("198.51.100.7")
	checked := data.lookup(ip, 0, now)
	if checked.Country.CountryCode != "ZZ" || checked.ASN.Number != 64496 || checked.ASN.Organization != "Synthetic Networks" || checked.ASN.BuiltAt != now.Unix() {
		t.Fatalf("bad MMDB projections %+v %+v", checked.Country, checked.ASN)
	}
	encoded, err := json.Marshal(checked)
	if err != nil || strings.Contains(string(encoded), "fixture-city") || strings.Contains(string(encoded), "must-not-leak") {
		t.Fatal("unrequested fields")
	}
	if err := os.Truncate(country, 1); err != nil {
		t.Fatal(err)
	}
	if data.lookup(ip, 0, now).Country.CountryCode != "ZZ" {
		t.Fatal("unverified database reloaded")
	}
	if r := data.lookup(netip.MustParseAddr("192.0.2.10"), 0, now); r.Country.Status != "not_found" || r.ASN.Status != "not_found" {
		t.Fatal("unexpected match")
	}
	if r := data.lookup(ip, 0, now.Add(MaxAge+time.Second)); r.Country.Status != "stale" || r.Country.CountryCode != "" || r.ASN.Number != 0 {
		t.Fatal("stale data")
	}
	if r := data.lookup(ip, 0, now.Add(-time.Second)); r.Country.Status != "unavailable" || r.ASN.Status != "unavailable" {
		t.Fatal("future data")
	}
	for _, ip := range []string{"", "not-ip", "127.0.0.1", "::1", "10.0.0.3", "198.51.100.7", "::ffff:198.51.100.7", "2001:db8::3", "fe80::1%zone", "172.21.1.1", "100.64.1.1", "224.0.0.1"} {
		if data.LookupAt(ip, 0, now).Status != "non_public" {
			t.Fatal("private or reserved peer passed filter")
		}
	}
	data.Close()
	if data.lookup(ip, 0, now).ASN.Status != "unavailable" {
		t.Fatal("reader still open")
	}
}

func TestOfflineContextRejectUnsafeInputs(t *testing.T) {
	now := time.Now().UTC()
	state := t.TempDir()
	valid := mmdbFile(t, syntheticDatabase("ASN", "Test", now))
	country := mmdbFile(t, syntheticDatabase("Country", "", now))
	badOrg := mmdbFile(t, syntheticDatabase("ASN", "Synthetic\u202eNetworks", now))
	ip := netip.MustParseAddr("198.51.100.7")
	for _, path := range []string{country, badOrg, mmdbFile(t, []byte("not an mmdb")), filepath.Join(state, "missing.mmdb")} {
		d := Open(state, "", path)
		result := d.lookup(ip, 0, now)
		if result.ASN.Status != "unavailable" || result.Country != nil || result.ASN.Organization != "" {
			t.Fatal("unsafe or wrong database accepted")
		}
		d.Close()
	}
	if Open(filepath.Dir(valid), "", valid).asn.reader != nil {
		t.Fatal("accepted state database path")
	}
	if err := os.Link(valid, filepath.Join(filepath.Dir(valid), "copy.mmdb")); err == nil && Open(state, "", valid).asn.reader != nil {
		t.Fatal("hard link accepted")
	}
	if err := privatefile.WriteExclusive(filepath.Join(filepath.Dir(country), "site.json"), []byte("{}")); err != nil {
		t.Fatal(err)
	}
	if !Managed(filepath.Dir(country)) || Open(state, country, "").country.reader != nil {
		t.Fatal("managed path accepted")
	}
}

func TestOfflineReferenceFinalFileCheck(t *testing.T) {
	path := mmdbFile(t, syntheticDatabase("Country", "", time.Now().UTC()))
	f, err := storage.OpenPrivate(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	before, err := f.Stat()
	if err != nil || !referenceUnchanged(path, f, before) {
		t.Fatal("unchanged private file rejected")
	}
	t.Run("added_link", func(t *testing.T) {
		link := filepath.Join(filepath.Dir(path), "second.mmdb")
		if err := os.Link(path, link); err != nil {
			t.Skip("local filesystem does not permit this hard link")
		}
		defer os.Remove(link)
		if referenceUnchanged(path, f, before) {
			t.Fatal("new hard link passed the final check")
		}
	})
	t.Run("changed_permissions", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("POSIX permission change case")
		}
		if err := os.Chmod(path, 0644); err != nil {
			t.Fatal(err)
		}
		defer os.Chmod(path, 0600)
		if referenceUnchanged(path, f, before) {
			t.Fatal("changed permissions passed the final check")
		}
	})
	if !referenceUnchanged(path, f, before) {
		t.Fatal("restored private file rejected")
	}
}

func TestOfflineReferenceFinalDirectoryCheck(t *testing.T) {
	state := t.TempDir()
	path := mmdbFile(t, syntheticDatabase("Country", "", time.Now().UTC()))
	dir := referenceDirectory(state, path)
	if dir == "" {
		t.Fatal("private reference directory rejected")
	}
	f, err := os.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	before, err := f.Stat()
	if err != nil || referenceDirectoryAfter(state, path, before) == "" {
		t.Fatal("unchanged directory rejected")
	}
	t.Run("changed_alias", func(t *testing.T) {
		other := mmdbFile(t, syntheticDatabase("Country", "", time.Now().UTC()))
		otherDir := referenceDirectory(state, other)
		if otherDir == "" {
			t.Fatal("second private reference directory rejected")
		}
		alias := filepath.Join(t.TempDir(), "reference-parent")
		if err := os.Symlink(filepath.Dir(dir), alias); err != nil {
			t.Skip("local filesystem does not permit this symbolic link")
		}
		aliasPath := filepath.Join(alias, filepath.Base(dir), filepath.Base(path))
		if err := os.Remove(alias); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(filepath.Dir(otherDir), alias); err != nil {
			t.Fatal(err)
		}
		if referenceDirectoryAfter(state, aliasPath, before) != "" {
			t.Fatal("changed directory alias passed the final check")
		}
	})
	if err := privatefile.WriteExclusive(filepath.Join(dir, "site.json"), []byte("{}")); err != nil {
		t.Fatal(err)
	}
	if referenceDirectoryAfter(state, path, before) != "" {
		t.Fatal("new managed state marker passed the final check")
	}
}
