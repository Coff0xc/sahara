package sourcecontext

import (
	"crypto/sha256"
	"encoding/hex"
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
	"github.com/Coff0xc/sahara/internal/testutil"
)

// All sourcecontext unit tests use TEST-NET-2; ordinary control tests use
// an independently constructed synthetic source record without networking.
func syntheticDatabase(kind, org string, build time.Time) []byte {
	return testutil.SyntheticMMDB(kind, org, build, [3]byte{198, 51, 100})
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

func TestOfflineContextPinnedReferenceReplacement(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	state := t.TempDir()
	digest := func(data []byte) string {
		sum := sha256.Sum256(data)
		return hex.EncodeToString(sum[:])
	}
	old := syntheticDatabase("Country", "", now.Add(-time.Second))
	newVersion := syntheticDatabase("Country", "", now)
	asnBytes := syntheticDatabase("ASN", "Synthetic Networks", now)
	country := Reference{File: mmdbFile(t, old), SHA256: digest(old)}
	asn := Reference{File: mmdbFile(t, asnBytes), SHA256: digest(asnBytes)}
	reader := OpenReferences(state, country, asn, "", "")
	defer reader.Close()
	ip := netip.MustParseAddr("198.51.100.7")
	if r := reader.lookup(ip, 0, now); !r.Country.SHA256Matched || r.Country.BuiltAt != now.Add(-time.Second).Unix() || !r.ASN.SHA256Matched || r.ASN.Status != "available" {
		t.Fatal("approved database bytes did not match", r)
	}
	if err := os.WriteFile(country.File, newVersion, 0o600); err != nil {
		t.Fatal(err)
	}
	if r := reader.lookup(ip, 0, now); r.Country.BuiltAt != now.Add(-time.Second).Unix() || !r.Country.SHA256Matched {
		t.Fatal("live reader silently changed its approved version", r.Country)
	}
	restarted := OpenReferences(state, country, asn, "", "")
	defer restarted.Close()
	if r := restarted.lookup(ip, 0, now); r.Country.Status != "unavailable" || r.Country.SHA256Matched || r.Country.CountryCode != "" || r.ASN.Status != "available" || !r.ASN.SHA256Matched {
		t.Fatal("unapproved replacement was accepted or affected independent reference", r)
	}
	country.SHA256 = digest(newVersion)
	approved := OpenReferences(state, country, asn, "", "")
	defer approved.Close()
	if r := approved.lookup(ip, 0, now); r.Country.BuiltAt != now.Unix() || !r.Country.SHA256Matched || r.Country.Status != "available" {
		t.Fatal("new independently approved version was not loaded", r.Country)
	}
	if r := approved.lookup(netip.MustParseAddr("192.0.2.10"), 0, now); r.Country.Status != "not_found" || !r.Country.SHA256Matched || r.Country.CountryCode != "" {
		t.Fatal("verified file incorrectly converted missing record into a match", r.Country)
	}
	legacy := Open(state, country.File, asn.File)
	defer legacy.Close()
	if r := legacy.lookup(ip, 0, now); r.Country.Status != "available" || r.Country.SHA256Matched || r.ASN.SHA256Matched {
		t.Fatal("legacy file incorrectly labelled independently confirmed", r)
	}
	t.Log("two actual synthetic MMDB files independently pinned; replaced bytes retained only in original reader, refused on restart until reapproved")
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
