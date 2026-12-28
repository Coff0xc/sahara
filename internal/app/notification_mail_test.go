package app

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Coff0xc/sahara/internal/config"
	"github.com/Coff0xc/sahara/internal/privatefile"
)

func TestNotificationMailExcludedFromLocalSitesAndSnapshots(t *testing.T) {
	checkExcludedNotificationFile(t, "MAIL", ".mail.json", "notification mail")
}
func TestNotificationHandoffExcludedFromLocalSitesAndSnapshots(t *testing.T) {
	checkExcludedNotificationFile(t, "HANDOFF", ".handoff.json", "external handoffs")
}

func checkExcludedNotificationFile(t *testing.T, kind, suffix, message string) {
	t.Helper()
	ctx := t.Context()
	root, site := testLocalSite(t)
	dir := siteSnapshotFolder(t)
	relay := filepath.Join(dir, "private-relay"+suffix)
	env, err := os.OpenFile(filepath.Join(root, "control", ".env"), os.O_WRONLY|os.O_APPEND, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, err = env.WriteString("\nTRAP_NOTIFICATION_" + kind + "_FILE=" + relay + "\n")
	if err = errors.Join(err, env.Close()); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.LoadDirectory(filepath.Join(root, "control"))
	if err != nil || (kind == "MAIL" && cfg.NotificationMailFile != relay) || (kind == "HANDOFF" && cfg.NotificationHandoffFile != relay) {
		t.Fatal("standalone env setting not parsed", err)
	}
	if _, err = site.roleConfig(root, "control"); err == nil {
		t.Fatal("external relay accepted by managed site")
	}
	var output bytes.Buffer
	if err = runDoctor(ctx, []string{"--site", root, "--json"}, &output, io.Discard); err == nil || !strings.Contains(output.String(), message) || strings.Contains(output.String(), "private-relay") {
		t.Fatal("doctor failed to reject or redact mail setting")
	}
	archive := filepath.Join(dir, "archive.age")
	const pass = "synthetic-fixture-only"
	if _, err = createSiteSnapshot(ctx, root, archive, pass); !errors.Is(err, errSnapshotScope) {
		t.Fatal("snapshot accepted external relay setting", err)
	}
	if _, err = os.Stat(archive); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("unsafe snapshot published")
	}
	// An imported archive can be correctly encrypted but contain settings
	// unsupported by managed sites. Check restore before publishing a target.
	m, err := inventorySite(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = checkSiteFiles(root, m, true); !errors.Is(err, errSnapshotScope) {
		t.Fatal("recovery accepted external relay", err)
	}
	if err = encodeSiteArchive(ctx, root, archive, pass, m); err != nil {
		t.Fatal(err)
	}
	dest := filepath.Join(dir, "restored")
	if _, err = checkSiteSnapshot(ctx, archive, dest, pass); !errors.Is(err, errSnapshotScope) {
		t.Fatal("unsafe restore accepted", err)
	}
	if _, err = os.Stat(dest); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("unsafe restore published")
	}
	root, _ = testLocalSite(t)
	if err = privatefile.WriteExclusive(filepath.Join(root, "control", "extra"+suffix), []byte("{}")); err != nil {
		t.Fatal(err)
	}
	if _, err = createSiteSnapshot(ctx, root, filepath.Join(dir, "unlisted.age"), pass); !errors.Is(err, errSnapshotScope) {
		t.Fatal("unlisted mail profile accepted", err)
	}
}
