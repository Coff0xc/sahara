package app

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/Coff0xc/sahara/internal/control"
)

func TestOfflineSourceManagedProfileRejected(t *testing.T) {
	root, local := testLocalSite(t)
	cfg, err := local.roleConfig(root, "control")
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(siteSnapshotFolder(t), "sample.mmdb")
	cfg.GeoIPCountryDB = path
	if s, err := control.New(t.Context(), cfg); err == nil {
		s.Close()
		t.Fatal("direct managed state accepted external GeoIP")
	}
	f, err := os.OpenFile(filepath.Join(root, "control", ".env"), os.O_WRONLY|os.O_APPEND, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, err = f.WriteString("\nTRAP_GEOIP_COUNTRY_DB=" + path + "\n")
	if errors.Join(err, f.Close()) != nil {
		t.Fatal("profile")
	}
	if _, err := local.roleConfig(root, "control"); err == nil {
		t.Fatal("activated external data in a managed role")
	}
	key := filepath.Join(siteSnapshotFolder(t), "site.key")
	dst := filepath.Join(siteSnapshotFolder(t), "site.tar.age")
	runSnapshotTest(t, true, "keygen", "--key", key)
	runSnapshotTest(t, false, "create", "--site", root, "--key", key, "--output", dst)
	if _, err := os.Lstat(dst); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("managed snapshot published with external source data")
	}
}
