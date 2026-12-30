package app

import (
	"bytes"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/engine"
	"github.com/Coff0xc/sahara/internal/enterprise"
	"github.com/Coff0xc/sahara/internal/model"
	"github.com/Coff0xc/sahara/internal/persona"
	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/regional"
	"github.com/Coff0xc/sahara/internal/store"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
)

func TestRegionalHistoryCLI(t *testing.T) {
	ctx := t.Context()
	root, err := privatefile.MkdirTemp(t.TempDir(), "history-")
	if err != nil {
		t.Fatal(err)
	}
	key := strings.Repeat("history-test-key-", 3)
	t.Setenv("TRAP_AUDIT_KEY", key)
	source := filepath.Join(root, "source.db")
	center, err := store.Open(ctx, source, key)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := center.DB.ExecContext(ctx, `INSERT INTO nodes VALUES('node-01','synthetic','lab','seed',1,1,0,'')`); err != nil {
		center.Close()
		t.Fatal(err)
	}
	producer := engine.Engine{Store: center, NodeID: "node-01", Persona: persona.FromSeed(strings.Repeat("c", 64), 2222, 8080), MaxEvents: 32}
	binding := enterprise.Binding{Tenant: "synthetic", Region: "apac", Site: "site-a", Residency: "local"}
	scope := enterprise.EventScope{Binding: binding, Lineage: "history-a"}
	now := time.Now().UTC()
	probe := regionalHistoryProbe{
		Input: enterprise.EventInput{Version: 2, Origin: "exercise", Observed: now, Received: now, Clock: "unknown", Result: "success",
			Observation: model.Observation{EventID: uuid.New(), SensorID: "node-01-http", Transport: "http", Method: "GET", Target: "status", Respond: true,
				SessionKey: strings.Repeat("a", 64), PeerRef: strings.Repeat("b", 24), Evidence: "sealed-synthetic-history"}},
		Directory: enterprise.Directory{Binding: binding, Revision: 1, Nodes: []enterprise.DirectoryNode{{Assignment: enterprise.Assignment{Node: "node-01", Generation: 2, Zone: "dmz"}}}},
		Node:      "node-01", Generation: 2,
	}
	probe.Reply, _, _, err = producer.InteractDelivery(ctx, probe.Input.Observation, strings.Repeat("a", 32), false)
	if err != nil {
		center.Close()
		t.Fatal(err)
	}
	if err := center.Write(ctx, func(tx *sql.Tx) error {
		return center.Audit(ctx, tx, "regional_history_fixture", map[string]any{"recorded": true})
	}); err != nil {
		center.Close()
		t.Fatal(err)
	}
	if err := center.Close(); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(source)
	if err != nil {
		t.Fatal(err)
	}
	py := "python3"
	if runtime.GOOS == "windows" {
		py = "python"
	}
	if _, err := exec.LookPath(py); err != nil {
		if os.Getenv("SAHARA_TEST_PG_PORT") != "" {
			t.Fatal("independent snapshot checker required")
		}
		t.Skip("requires Python independent snapshot checker")
	}
	cmd := exec.CommandContext(ctx, py, "-B", "-X", "utf8", "-c", `import enterprise_snapshot as s,json,sys
from pathlib import Path
print(json.dumps(s.pin_closed(Path(sys.argv[1]))))`, source)
	cmd.Dir = filepath.Join("..", "..", "eval", "recovery")
	for _, x := range os.Environ() {
		if !strings.HasPrefix(strings.ToUpper(x), "SAHARA_TEST_PG_") && !strings.HasPrefix(strings.ToUpper(x), "TRAP_AUDIT_KEY=") {
			cmd.Env = append(cmd.Env, x)
		}
	}
	manifestData, err := cmd.Output()
	if err != nil {
		t.Fatal("independent snapshot checker failed", err)
	}
	manifest := filepath.Join(root, "manifest.json")
	if err = privatefile.WriteExclusive(manifest, manifestData); err != nil {
		t.Fatal(err)
	}
	witness := filepath.Join(root, "witness.json")
	witnessData, err := json.Marshal(regionalHistoryWitness{Scope: scope, Probes: []regionalHistoryProbe{probe}})
	if err != nil || privatefile.WriteExclusive(witness, witnessData) != nil {
		t.Fatal("independent witness")
	}
	common := []string{"--manifest", manifest, "--manifest-sha256", fmt.Sprintf("%x", sha256.Sum256(manifestData)), "--witness", witness, "--witness-sha256", fmt.Sprintf("%x", sha256.Sum256(witnessData)), "--isolated-target"}
	run := func(t *testing.T, operation string, targetArgs []string, accepted bool, base []string) regional.HistoryReport {
		t.Helper()
		args := []string{"regional-history", operation}
		if operation == "import" {
			args = append(args, "--source", source)
		}
		args = append(append(args, base...), targetArgs...)
		var out, logs bytes.Buffer
		err := Run(ctx, args, &out, &logs)
		if (err == nil) != accepted || !accepted && out.Len() != 0 || strings.Contains(out.String()+logs.String()+fmt.Sprint(err), "sealed-synthetic-history") || strings.Contains(out.String()+logs.String()+fmt.Sprint(err), key) {
			t.Fatal("history command result", err, out.String(), logs.String())
		}
		var result regional.HistoryReport
		if accepted && (json.Unmarshal(out.Bytes(), &result) != nil || result.Replies != 1 || result.Tables < 60 || result.Rows < 1 || result.Manifest == "") {
			t.Fatal("history report", out.String())
		}
		return result
	}
	checkSource := func(t *testing.T) {
		t.Helper()
		after, err := os.ReadFile(source)
		if err != nil || !bytes.Equal(before, after) {
			t.Fatal("source changed")
		}
		for _, suffix := range []string{"-wal", "-shm", "-journal"} {
			if _, err := os.Stat(source + suffix); !os.IsNotExist(err) {
				t.Fatal("source sidecar created")
			}
		}
	}
	t.Run("SQLite", func(t *testing.T) {
		destination := filepath.Join(root, "mirror.db")
		target := []string{"--sqlite-target", destination}
		bad := append([]string(nil), common...)
		bad[3] = strings.Repeat("0", 64)
		run(t, "import", target, false, bad)
		if _, err := os.Stat(destination); !os.IsNotExist(err) {
			t.Fatal("target created before manifest approval")
		}
		run(t, "import", []string{"--sqlite-target", source}, false, common)
		wrong := probe
		wrong.Reply.Body += " changed"
		incorrect, _ := json.Marshal(regionalHistoryWitness{Scope: scope, Probes: []regionalHistoryProbe{wrong}})
		wrongPath := filepath.Join(root, "wrong-witness.json")
		if err := privatefile.WriteExclusive(wrongPath, incorrect); err != nil {
			t.Fatal(err)
		}
		bad = append([]string(nil), common...)
		bad[5], bad[7] = wrongPath, fmt.Sprintf("%x", sha256.Sum256(incorrect))
		run(t, "import", target, false, bad)
		if r := run(t, "import", target, true, common); r.Rechecked {
			t.Fatal("failed transaction changed target")
		}
		r := run(t, "import", target, true, common)
		if !r.Rechecked || run(t, "verify", target, true, common) != r {
			t.Fatal("durable readback on reopen")
		}
		db, err := regionalHistorySQLite(destination, false)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = db.ExecContext(ctx, `UPDATE events SET response='{}'`); err != nil {
			db.Close()
			t.Fatal(err)
		}
		db.Close()
		run(t, "verify", target, false, common)
		run(t, "import", target, false, common)
		checkSource(t)
	})
	t.Run("PostgreSQL", func(t *testing.T) {
		portText, password := os.Getenv("SAHARA_TEST_PG_PORT"), os.Getenv("SAHARA_TEST_PG_PASSWORD")
		if portText == "" && password == "" {
			t.Skip("requires disposable PostgreSQL launcher")
		}
		port, err := strconv.ParseUint(portText, 10, 16)
		if err != nil || port < 1024 || len(password) < 20 {
			t.Fatal("invalid disposable test configuration")
		}
		conf, err := pgx.ParseConfig("host=127.0.0.1 user=sahara_lab dbname=postgres sslmode=disable connect_timeout=5")
		if err != nil {
			t.Fatal("test driver")
		}
		conf.Port, conf.Password, conf.Fallbacks = uint16(port), password, nil
		admin := stdlib.OpenDB(*conf)
		defer admin.Close()
		schema := "sahara_history_" + strings.ReplaceAll(uuid.NewString(), "-", "")
		if _, err := admin.ExecContext(ctx, "CREATE SCHEMA "+schema); err != nil {
			t.Fatal("test schema creation")
		}
		configPath := filepath.Join(root, "postgres.json")
		data, err := json.Marshal(regionalHistoryPostgres{Port: uint16(port), User: "sahara_lab", Database: "postgres", Password: password, Schema: schema})
		if err != nil || privatefile.WriteExclusive(configPath, data) != nil {
			t.Fatal("test connection document")
		}
		target := []string{"--postgres-config", configPath}
		if _, err := admin.ExecContext(ctx, "CREATE SEQUENCE "+schema+".unrelated"); err != nil {
			t.Fatal("test unrelated object")
		}
		run(t, "import", target, false, common)
		if _, err := admin.ExecContext(ctx, "DROP SEQUENCE "+schema+".unrelated"); err != nil {
			t.Fatal("test unrelated object cleanup")
		}
		if r := run(t, "import", target, true, common); r.Rechecked {
			t.Fatal("unexpected prior import")
		}
		r := run(t, "import", target, true, common)
		if !r.Rechecked || run(t, "verify", target, true, common) != r {
			t.Fatal("durable PostgreSQL readback")
		}
		checkSource(t)
	})
}
