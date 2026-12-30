package app

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/analytics"
	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/store"
	"github.com/google/uuid"
)

func TestAnalyticsSignedSitesCLI(t *testing.T) {
	dir, err := privatefile.MkdirTemp(t.TempDir(), "analytics-")
	if err != nil {
		t.Fatal(err)
	}
	src, err := privatefile.MkdirTemp(dir, "source-")
	if err != nil {
		t.Fatal(err)
	}
	pins := analytics.Trust{}
	trustFile := filepath.Join(dir, "pins.json")
	sqlFile := filepath.Join(dir, "export.sql")
	now := time.Now().UTC()
	write := func(name string, data any) {
		t.Helper()
		raw, err := json.Marshal(data)
		if err != nil || privatefile.WriteExclusive(name, raw) != nil {
			t.Fatal("write synthetic site")
		}
	}
	for i := range 2 {
		pub, key, err := ed25519.GenerateKey(nil)
		if err != nil {
			t.Fatal(err)
		}
		id := uuid.NewString()
		pins[id] = analytics.SitePin{PublicKey: hex.EncodeToString(pub), Lineage: uuid.NewString(), Expires: now.Add(time.Hour)}
		counts := analytics.TelemetryTotals{Totals: analytics.Totals{Counts: analytics.Counts{Interactions: 50000, Low: 50000}, Records: 50000, Assessed: 50000}}
		summary := analytics.SiteSummary{Version: 1, Window: analytics.Window{From: now.Add(-time.Hour), Until: now, Timezone: "UTC", Bucket: "hour"},
			StreamHealth: store.StreamHealth{Site: id, High: 50000, Retained: 50000}, Totals: counts, Protocols: analytics.Distribution{"http": counts}}
		ops := analytics.Operations{Generated: now, Nodes: map[string]int{"ready": 1}}
		signed, err := (analytics.SiteSnapshot{Summary: summary, Tasks: analytics.Distribution{"other": counts}, Operations: ops}).Sign(key)
		if err != nil {
			t.Fatal(err)
		}
		write(filepath.Join(src, fmt.Sprintf("%d.site.json", i)), signed)
	}
	write(trustFile, pins)
	var out, logs bytes.Buffer
	args := []string{"sites", "--source", src, "--trust", trustFile, "--postgres-sql", sqlFile}
	if err := runAnalytics(t.Context(), args, &out, &logs); err != nil {
		t.Fatal(err)
	}
	var result analytics.SiteArchive
	sql, err := os.ReadFile(sqlFile)
	if err != nil || json.Unmarshal(out.Bytes(), &result) != nil || result.Totals.Records != 100000 || result.SQLDigest != fmt.Sprintf("%x", sha256.Sum256(sql)) || len(result.Collection) != 64 ||
		bytes.Count(sql, []byte("INSERT INTO")) != 2 || !bytes.HasSuffix(sql, []byte("COMMIT;\n")) {
		t.Fatal("inconsistent export", err, out.String())
	}
	if err := runAnalytics(t.Context(), args, &out, &logs); err == nil {
		t.Fatal("overwrote existing SQL file")
	}
	out.Reset()
	if err := runAnalytics(t.Context(), args[:5], &out, &logs); err != nil {
		t.Fatal(err)
	}
	var repeat analytics.SiteArchive
	if json.Unmarshal(out.Bytes(), &repeat) != nil || repeat.Collection != result.Collection || repeat.SQLDigest != "" {
		t.Fatal("non-reproducible set")
	}
	if bin := os.Getenv("SAHARA_TEST_PG_BIN"); bin != "" {
		t.Run("PostgreSQL", func(t *testing.T) { runLocalSiteSQL(t, bin, dir, sqlFile, result.Collection, pins) })
	}
}

func TestAnalyticsSignedSitesRejectsUnapprovedOperations(t *testing.T) {
	const marker = "synthetic-local-node-identity"
	root, err := privatefile.MkdirTemp(t.TempDir(), "analytics-closed-")
	if err != nil {
		t.Fatal(err)
	}
	source, err := privatefile.MkdirTemp(root, "source-")
	if err != nil {
		t.Fatal(err)
	}
	trust := analytics.Trust{}
	now := time.Now().UTC()
	var corrected []byte
	for i := range 2 {
		public, private, err := ed25519.GenerateKey(nil)
		if err != nil {
			t.Fatal(err)
		}
		stream := uuid.NewString()
		trust[stream] = analytics.SitePin{PublicKey: hex.EncodeToString(public), Lineage: uuid.NewString(), Expires: now.Add(time.Hour)}
		counts := analytics.TelemetryTotals{Totals: analytics.Totals{Counts: analytics.Counts{Interactions: 1, Low: 1}, Records: 1, Assessed: 1}}
		site := analytics.SiteSnapshot{
			Summary: analytics.SiteSummary{Version: 1, Window: analytics.Window{From: now.Add(-time.Hour), Until: now, Timezone: "UTC", Bucket: "hour"},
				StreamHealth: store.StreamHealth{Site: stream, High: 1, Retained: 1}, Totals: counts, Protocols: analytics.Distribution{"http": counts}},
			Tasks: analytics.Distribution{"other": counts}, Operations: analytics.Operations{Generated: now, Nodes: map[string]int{"ready": 1}},
		}
		if i == 0 {
			valid, err := site.Sign(private)
			if err != nil {
				t.Fatal(err)
			}
			corrected, err = json.Marshal(valid)
			if err != nil {
				t.Fatal(err)
			}
			site.Operations.Nodes[marker] = 1
		}
		// Independently sign the original v1 envelope with a trusted key.
		// Historical signatures must not exempt input from the field rules.
		body, err := json.Marshal(site)
		if err != nil {
			t.Fatal(err)
		}
		message := append([]byte("sahara-site-telemetry-v1\n"), body...)
		digest := sha256.Sum256(message)
		item := analytics.SignedSite{SiteSnapshot: site, Digest: hex.EncodeToString(digest[:]), Signature: hex.EncodeToString(ed25519.Sign(private, message))}
		data, err := json.Marshal(item)
		if err != nil || privatefile.WriteExclusive(filepath.Join(source, fmt.Sprintf("%d.site.json", i)), data) != nil {
			t.Fatal("could not write the private synthetic site report", err)
		}
	}
	pins := filepath.Join(root, "pins.json")
	data, err := json.Marshal(trust)
	if err != nil || privatefile.WriteExclusive(pins, data) != nil {
		t.Fatal("could not write the independent private trust registry", err)
	}
	output := filepath.Join(root, "export.sql")
	var out, logs bytes.Buffer
	args := []string{"sites", "--source", source, "--trust", pins, "--postgres-sql", output}
	if err := runAnalytics(t.Context(), args, &out, &logs); err == nil || strings.Contains(err.Error(), marker) || strings.Contains(out.String(), marker) || strings.Contains(logs.String(), marker) {
		t.Fatal("invalid signed operations reached the export path or disclosed its key", err)
	}
	if _, err := os.Stat(output); !os.IsNotExist(err) {
		t.Fatal("refused signed arithmetic created a SQL export", err)
	}
	// Correct the same private fixture and use the existing CLI again.
	if err := os.WriteFile(filepath.Join(source, "0.site.json"), corrected, 0600); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	logs.Reset()
	if err := runAnalytics(t.Context(), args, &out, &logs); err != nil {
		t.Fatal("corrected legitimate site set could not be exported", err)
	}
	var result analytics.SiteArchive
	if json.Unmarshal(out.Bytes(), &result) != nil || result.Totals.Records != 2 {
		t.Fatal("corrected site set changed its denominator", out.String())
	}
	sql, err := os.ReadFile(output)
	if err != nil || strings.Contains(string(sql), hex.EncodeToString([]byte(marker))) || bytes.Count(sql, []byte("INSERT INTO")) != 2 || result.SQLDigest != fmt.Sprintf("%x", sha256.Sum256(sql)) {
		t.Fatal("corrected SQL export contains the invalid key or is incomplete", err)
	}
}

// Opt-in live contract. Only a new ephemeral cluster on loopback is used.
// Never connect to an existing service or inherit a libpq connection profile.
func runLocalSiteSQL(t *testing.T, bin, dir, script, collection string, trust analytics.Trust) {
	if !filepath.IsAbs(bin) {
		t.Fatal("set an absolute PostgreSQL bin directory")
	}

	cluster := filepath.Join(dir, "pgdata")
	password := rand.Text()
	passwordFile := filepath.Join(dir, "init-pass")
	if err := privatefile.WriteExclusive(passwordFile, []byte(password+"\n")); err != nil {
		t.Fatal(err)
	}
	listen, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := strconv.Itoa(listen.Addr().(*net.TCPAddr).Port)
	listen.Close()
	run := func(name string, args ...string) string {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, filepath.Join(bin, name), args...)
		for _, env := range os.Environ() {
			if !strings.HasPrefix(strings.ToUpper(env), "PG") {
				cmd.Env = append(cmd.Env, env)
			}
		}
		cmd.Dir = dir
		if name == "psql" {
			cmd.Env = append(cmd.Env, "PGPASSWORD="+password)
		}
		if name == "pg_ctl" {
			// The server inherits pg_ctl handles on Windows. A CombinedOutput
			// pipe would not reach EOF until after the very shutdown we await.
			if err := cmd.Run(); err != nil {
				t.Fatalf("pg_ctl: %v", err)
			}
			return ""
		}
		raw, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%s: %v %s", name, err, strings.ReplaceAll(string(raw), password, "[redacted]"))
		}
		return strings.TrimSpace(string(raw))
	}
	t.Log(run("psql", "--version"))
	run("initdb", "-D", cluster, "-U", "fixture", "--no-locale", "--encoding=UTF8", "--auth=scram-sha-256", "--pwfile="+passwordFile)
	run("pg_ctl", "-D", cluster, "-l", filepath.Join(dir, "pg.log"), "-o", "-h 127.0.0.1 -p "+port, "-w", "start")
	defer run("pg_ctl", "-D", cluster, "-w", "-m", "fast", "stop")
	args := []string{"-X", "-w", "-h", "127.0.0.1", "-p", port, "-U", "fixture", "-d", "postgres", "-qAt", "--set", "ON_ERROR_STOP=on"}
	for range 2 {
		run("psql", append(args, "-f", script)...)
	}
	text := run("psql", append(args, "-c", "SELECT collection,count(*),sum(records),sum(gaps) FROM sahara_analytics.site_totals_v1 GROUP BY collection")...)
	if text != collection+"|2|100000|0" {
		t.Fatal(text)
	}
	payload := run("psql", append(args, "-c", "SELECT json_agg(envelope) FROM sahara_analytics.site_snapshot_v1")...)
	var sites []analytics.SignedSite
	if err := json.Unmarshal([]byte(payload), &sites); err != nil {
		t.Fatal(err)
	}
	if _, err := analytics.VerifySites(sites, trust, time.Now()); err != nil {
		t.Fatal(err)
	}
	t.Log("duplicate import, totals and read-back signatures verified", text)
}
