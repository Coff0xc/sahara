package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/store"
)

func catalogPrivacy(t *testing.T, raw string, secrets ...string) {
	t.Helper()
	for _, s := range append(secrets, "fixture-secret", "offline-1", "私密备份", os.TempDir(), t.Name(), ".tar.age", "site.json", "control.db", "TRAP_") {
		if s != "" && strings.Contains(raw, s) {
			t.Fatal("backup report revealed a private input")
		}
	}
}

func catalogCommand(t *testing.T, want error, args ...string) catalogReport {
	t.Helper()
	var out, diag bytes.Buffer
	err := Run(t.Context(), append([]string{"site-backups", "--json"}, args...), &out, &diag)
	if !errors.Is(err, want) || diag.Len() != 0 {
		t.Fatalf("unexpected backups result: %v", err)
	}
	catalogPrivacy(t, out.String()+diag.String()+fmt.Sprint(err))
	var r catalogReport
	if json.Unmarshal(out.Bytes(), &r) != nil || r.Format != "sahara-site-backups-v1" || r.Evaluated.IsZero() || r.Signature || r.Current || r.Release ||
		r.Status != "ok" && r.Status != "review" || (r.Status == "ok") != (want == nil) {
		t.Fatal("unexpected catalog summary")
	}
	return r
}

func catalogFile(t *testing.T, path string, raw []byte) {
	t.Helper()
	if err := privatefile.WriteExclusive(path, raw); err != nil {
		t.Fatal("could not create catalog test material")
	}
}

func catalogKey(t *testing.T, dir, stem string) string {
	t.Helper()
	key := filepath.Join(dir, stem+".key")
	runSnapshotTest(t, true, "keygen", "--key", key)
	return key
}

func catalogFixture(t *testing.T, site, key, archive string, at time.Time) string {
	t.Helper()
	m, err := inventorySite(t.Context(), site)
	if err != nil {
		t.Fatal(err)
	}
	m.Created = at.UTC()
	pass, err := snapshotPassphrase(key)
	if err != nil {
		t.Fatal(err)
	}
	if err := encodeSiteArchive(t.Context(), site, archive, pass, m); err != nil {
		t.Fatal(err)
	}
	hash, err := retentionDigest(t.Context(), archive)
	if err != nil {
		t.Fatal(err)
	}
	return hash
}

func TestSiteBackupsGroupsAndRecency(t *testing.T) {
	root, _ := backupTestSite(t)
	a, b, keys := testPrivateParent(t), testPrivateParent(t), testPrivateParent(t)
	key := catalogKey(t, keys, "fixture-secret")
	last := filepath.Join(b, "fixture-secret-new.tar.age")
	old := filepath.Join(a, "fixture-secret-old.tar.age")
	now := time.Now().UTC().Truncate(time.Second)
	oldDigest := catalogFixture(t, root, key, old, now.Add(-10*24*time.Hour))
	lastDigest := catalogFixture(t, root, key, last, now.Add(-30*time.Minute))
	if err := os.Chtimes(last, now.Add(-365*24*time.Hour), now.Add(-365*24*time.Hour)); err != nil {
		t.Fatal(err)
	}
	// A byte-identical second copy is a distinct file, not a new recovery point.
	catalogFile(t, filepath.Join(b, "a-copy.tar.age"), updateRead(t, old))
	restored := filepath.Join(testPrivateParent(t), "branch")
	runSnapshotTest(t, true, "restore", "--input", last, "--key", key, "--restore-to", restored, "--accept-identity-rollback")
	catalogFixture(t, restored, key, filepath.Join(b, "z-branch.tar.age"), now.Add(-15*time.Minute))
	before := []map[string]sampleFile{}
	roots := []string{root, a, b, keys, restored}
	for _, dir := range roots {
		before = append(before, storageFiles(t, dir))
	}
	args := []string{"--directory", a, "--directory", b}
	list := catalogCommand(t, nil, args...)
	if list.Check != "list" || len(list.Dirs) != 2 || len(list.Items) != 4 || list.Verified != 0 || len(list.Groups) != 0 || list.AgeSeconds != 0 {
		t.Fatal("unexpected listing")
	}
	for _, v := range list.Items {
		if v.Status != "listed" || !proofDigest(v.Digest) || v.Decryption != "not_run" || v.Site != "not_run" || v.Created != nil || v.Match != "not_supplied" {
			t.Fatal("listing overstated confidence")
		}
	}
	full := append(args, "--check", "full", "--key", key)
	r := catalogCommand(t, nil, full...)
	if len(r.Groups) != 2 || r.Expired != 2 || r.Decrypted != 4 || r.Verified != 4 || r.AgeSeconds != 604800 || r.Items[1].SameAs != "D1-001" ||
		r.Groups[0].Latest != "D2-002" || r.Groups[0].Current != "D2-002" || r.Groups[1].Current != "D2-003" || r.Items[2].Digest != lastDigest ||
		r.Items[3].Group == r.Items[2].Group || r.Items[0].Group != r.Items[2].Group {
		t.Fatal("unstable group, time or duplicate handling")
	}
	selected := catalogCommand(t, nil, append(full, "--sha256", strings.ToUpper(lastDigest))...)
	if selected.Verified != 1 || selected.Excluded != 3 || selected.Digests != 1 || selected.Missing != 0 || selected.Items[2].Match != "matched" || selected.Items[0].Decryption != "not_run" || len(selected.Groups) != 1 {
		t.Fatal("digest selection ignored")
	}
	missing := catalogCommand(t, errCatalogReview, append(args, "--sha256", lastDigest, "--sha256", strings.Repeat("f", 64))...)
	if missing.Missing != 1 || len(missing.MissingRefs) != 1 || missing.MissingRefs[0] != 2 || missing.Items[2].Record != 1 || missing.Excluded != 3 || missing.Digests != 2 {
		t.Fatal("missing independent record not reported")
	}
	stale := catalogCommand(t, errCatalogReview, "--directory", a, "--check", "full", "--key", key, "--sha256", oldDigest, "--max-age", "1h")
	if len(stale.Groups) != 1 || stale.Groups[0].Latest != "D1-001" || stale.Groups[0].Current != "" || stale.Expired != 1 {
		t.Fatal("expired source recommended")
	}
	var human bytes.Buffer
	if err := r.write(&human); err != nil || !strings.Contains(human.String(), "D2-002") || !strings.Contains(human.String(), "未验证签名") {
		t.Fatal("missing operator guidance")
	}
	catalogPrivacy(t, human.String(), strings.TrimSpace(string(updateRead(t, key))))
	for i, dir := range roots {
		if !maps.Equal(before[i], storageFiles(t, dir)) {
			t.Fatal("changed catalog source")
		}
	}
}

func TestSiteBackupsMixedMaterials(t *testing.T) {
	root, _ := backupTestSite(t)
	vault, keys := testPrivateParent(t), testPrivateParent(t)
	key := catalogKey(t, keys, "a-fixture-secret")
	archive := filepath.Join(vault, "a-fixture-secret.tar.age")
	hash := catalogFixture(t, root, key, archive, time.Now().Add(-time.Hour))
	raw := updateRead(t, archive)
	catalogFile(t, filepath.Join(vault, "b-wrong.tar.age"), raw)
	catalogKey(t, keys, "b-wrong")
	catalogFile(t, filepath.Join(vault, "c-missing.tar.age"), raw)
	catalogFile(t, filepath.Join(vault, "d-malformed.tar.age"), raw)
	catalogFile(t, filepath.Join(keys, "d-malformed.key"), []byte("fixture-secret"))
	catalogFile(t, filepath.Join(vault, "e-truncated.tar.age"), raw[:len(raw)-1])
	catalogFile(t, filepath.Join(keys, "e-truncated.key"), updateRead(t, key))
	catalogFile(t, filepath.Join(vault, "f-trailing.tar.age"), append(bytes.Clone(raw), byte(0)))
	catalogFile(t, filepath.Join(keys, "f-trailing.key"), updateRead(t, key))
	// Off-scope age material does not become a whole-site recovery point.
	m := siteManifest{Format: snapshotFormat, Created: time.Now().UTC(), Schema: store.SchemaVersion, Files: []siteEntry{{Name: "empty", Hash: strings.Repeat("0", 64)}}}
	pass, _ := snapshotPassphrase(key)
	catalogFile(t, filepath.Join(root, "empty"), nil)
	// Supply the empty-file digest so encoding itself also exercises the normal checks.
	m.Files[0].Hash, _ = retentionDigest(t.Context(), filepath.Join(root, "empty"))
	if err := encodeSiteArchive(t.Context(), root, filepath.Join(vault, "g-other.tar.age"), pass, m); err != nil {
		t.Fatal(err)
	}
	catalogFile(t, filepath.Join(keys, "g-other.key"), updateRead(t, key))
	catalogFile(t, filepath.Join(vault, "not-a-candidate.txt"), []byte("fixture-secret"))
	nested := filepath.Join(vault, "ignored")
	if err := privatefile.Mkdir(nested); err != nil {
		t.Fatal(err)
	}
	catalogFile(t, filepath.Join(nested, "not-read.tar.age"), raw)
	before, sourceKeys := storageFiles(t, vault), storageFiles(t, keys)
	r := catalogCommand(t, errCatalogReview, "--directory", vault, "--key-dir", keys, "--check", "full")
	want := []string{"verified", "archive_invalid", "key_missing", "key_invalid", "archive_invalid", "archive_invalid", "unsupported_scope"}
	if len(r.Items) != len(want) || r.Verified != 1 || r.Failed != len(want)-1 || len(r.Groups) != 1 || r.Groups[0].Current != "D1-001" {
		t.Fatal("unrelated failure hid good point")
	}
	for i, v := range r.Items {
		if v.Status != want[i] {
			t.Fatalf("item %d got %s, want %s", i, v.Status, want[i])
		}
	}
	r = catalogCommand(t, nil, "--directory", vault, "--check", "decrypt", "--key", key, "--sha256", hash)
	if r.Decrypted != 4 || r.Verified != 0 || r.Excluded != 3 || len(r.Groups) != 0 || r.Items[0].Site != "not_run" {
		t.Fatal("decryption tier overstated or dropped duplicates")
	}
	if !maps.Equal(before, storageFiles(t, vault)) || !maps.Equal(sourceKeys, storageFiles(t, keys)) {
		t.Fatal("mixed scan modified inputs")
	}
}

func TestSiteBackupsScopeAndAge(t *testing.T) {
	root, _ := backupTestSite(t)
	vault := testPrivateParent(t)
	key := catalogKey(t, testPrivateParent(t), "fixture-secret")
	catalogFixture(t, previousTestSite(t), key, filepath.Join(vault, "a-legacy.tar.age"), time.Now().Add(-10*time.Minute))
	catalogFixture(t, root, key, filepath.Join(vault, "b-future.tar.age"), time.Now().Add(4*time.Minute))
	// A valid, decryptable but incomplete installation fails whole-site validation.
	catalogFile(t, filepath.Join(root, "unsupported-private-file"), []byte("fixture-secret"))
	catalogFixture(t, root, key, filepath.Join(vault, "c-incomplete.tar.age"), time.Now().Add(-time.Minute))
	r := catalogCommand(t, errCatalogReview, "--directory", vault, "--key", key, "--check", "full")
	if len(r.Items) != 3 || r.Verified != 1 || r.Decrypted != 3 || len(r.Groups) != 1 || r.Groups[0].Current != "" || r.Groups[0].Latest != "D1-001" || r.Items[0].Schema != previousSiteSchema ||
		r.Items[1].Status != "future_time" || r.Items[2].Status != "site_invalid" || r.Items[2].Decryption != "passed" || r.Items[2].Site != "failed" {
		t.Fatal("legacy, future or incomplete material treated as ready")
	}
}

func TestSiteBackupsBoundaries(t *testing.T) {
	good, bad, missing := testPrivateParent(t), testPrivateParent(t), filepath.Join(testPrivateParent(t), "missing")
	catalogFile(t, filepath.Join(good, "one.tar.age"), []byte("fixture-secret"))
	for i := 0; i <= maxCatalogFiles; i++ {
		catalogFile(t, filepath.Join(bad, fmt.Sprintf("f-%03d.tar.age", i)), []byte("synthetic"))
	}
	r := catalogCommand(t, errCatalogReview, "--directory", bad, "--directory", missing, "--directory", good)
	if len(r.Dirs) != 3 || r.Dirs[0].Status != "candidate_limit" || r.Dirs[1].Status != "directory_unavailable" || len(r.Items) != 1 || r.Items[0].Ref != "D3-001" {
		t.Fatal("bounded discovery failed")
	}
	safe := []string{"--directory", good}
	for _, extra := range [][]string{{"--directory", good}, {"--directory", filepath.Join(good, "inside")}, {"--directory", "relative"}, {"--personal"}, {"--json", "--json"}, {"--key-dir", bad}, {"--check", "decrypt"}, {"--check", "full", "--key-dir", good}, {"--check", "full", "--key", filepath.Join(bad, "name.access.key")}, {"--check", "full", "--key-dir", bad, "--key", filepath.Join(bad, "key.key")}, {"--max-age", "1h"}, {"--check", "full", "--key-dir", bad, "--max-age", "1.5s"}, {"--check", "full", "--key-dir", bad, "--max-age", "0"}, {"--check", "full", "--key-dir", bad, "--max-age", "8761h"}, {"--sha256", "fixture-secret"}, {"--sha256", strings.Repeat("a", 64), "--sha256", strings.Repeat("A", 64)}, {"--bad-fixture-secret"}, {"positional"}} {
		var out, diag bytes.Buffer
		err := runSiteBackups(t.Context(), append(safe, extra...), &out, &diag)
		if !errors.Is(err, errCatalogArgs) || out.Len() != 0 || diag.Len() != 0 {
			t.Fatal("bad arguments accepted or reflected")
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := runSiteBackups(ctx, safe, io.Discard, io.Discard); !errors.Is(err, context.Canceled) {
		t.Fatal("cancellation ignored")
	}
	site, _ := backupTestSite(t)
	r = catalogCommand(t, errCatalogReview, "--directory", site)
	if len(r.Dirs) != 1 || r.Dirs[0].Status != "directory_unavailable" {
		t.Fatal("managed site scanned")
	}
}

func TestSiteBackupsDeadlineAndTies(t *testing.T) {
	at := time.Date(2026, 1, 10, 12, 0, 0, 0, time.UTC)
	created := at.Add(-time.Hour)
	s := catalogScan{opts: catalogOptions{mode: "full", age: time.Hour}, roots: []catalogRoot{{summary: catalogDirectory{Ref: "D1", Status: "ok", Candidates: 2}}}}
	for _, ref := range []string{"D1-001", "D1-002"} {
		s.entries = append(s.entries, catalogInput{source: catalogSource{manifest: "same", stream: "first"}, item: catalogItem{Ref: ref, Status: "verified", Decryption: "passed", Site: "passed", Created: &created, Schema: store.SchemaVersion}})
	}
	r := s.summarize(at)
	if r.Status != "ok" || len(r.Groups) != 1 || r.Groups[0].Current != "D1-001" || r.Expired != 0 {
		t.Fatal("exact deadline or deterministic ordering failed")
	}
	r = s.summarize(at.Add(time.Nanosecond))
	if r.Status != "review" || r.Expired != 2 || r.Groups[0].Latest != "D1-001" || r.Groups[0].Current != "" {
		t.Fatal("overdue entries suggested for recovery")
	}
}

func TestSiteBackupsDirectoryEntryLimit(t *testing.T) {
	vault := testPrivateParent(t)
	// Only disposable zero-byte marker files in a private fixture. They do
	// not need archive contents or keys and must never be opened by the scan.
	for i := 0; i < maxCatalogEntries; i++ {
		if err := os.WriteFile(filepath.Join(vault, fmt.Sprintf("marker-%04d", i)), nil, 0600); err != nil {
			t.Fatal("cannot create directory limit fixture")
		}
	}
	r := catalogCommand(t, errCatalogReview, "--directory", vault)
	if len(r.Items) != 0 || r.Dirs[0].Status != "empty" {
		t.Fatal("exact directory limit rejected")
	}
	catalogFile(t, filepath.Join(vault, "beyond.tar.age"), []byte("synthetic"))
	r = catalogCommand(t, errCatalogReview, "--directory", vault)
	if len(r.Items) != 0 || r.Dirs[0].Status != "directory_limit" {
		t.Fatal("partial directory incorrectly ranked")
	}
}
