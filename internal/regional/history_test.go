package regional

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/engine"
	"github.com/Coff0xc/sahara/internal/model"
	"github.com/Coff0xc/sahara/internal/persona"
	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/sqliteutil"
	"github.com/Coff0xc/sahara/internal/store"
	"github.com/google/uuid"
)

type historyFixture struct {
	src    *sql.DB
	pin    HistoryManifest
	probes []Commit
	path   string
	before [32]byte
}

func historyPython(t *testing.T, program string, args ...string) []byte {
	t.Helper()
	py := "python3"
	if runtime.GOOS == "windows" {
		py = "python"
	}
	if _, err := exec.LookPath(py); err != nil {
		if os.Getenv("SAHARA_TEST_PG_PORT") != "" {
			t.Fatal("missing preflight interpreter")
		}
		t.Skip("requires Python 3 for independent recovery preflight")
	}
	cmd := exec.CommandContext(t.Context(), py, append([]string{"-B", "-X", "utf8", "-c", program}, args...)...)
	cmd.Dir = filepath.Join("..", "..", "eval", "recovery")
	// The catalog checker does not need the test server environment.
	for _, x := range os.Environ() {
		if !strings.HasPrefix(strings.ToUpper(x), "SAHARA_TEST_PG_") {
			cmd.Env = append(cmd.Env, x)
		}
	}
	data, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("preflight: %v %s", err, data)
	}
	return data
}

func snapshotFileHash(t *testing.T, path string) [32]byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return sha256.Sum256(data)
}

func historySource(t *testing.T, full bool, key string) historyFixture {
	t.Helper()
	ctx := t.Context()
	dir := filepath.Join(t.TempDir(), "private")
	if err := privatefile.Mkdir(dir); err != nil {
		t.Fatal(err)
	}
	f := historyFixture{path: filepath.Join(dir, "history.db")}
	db, err := store.Open(ctx, f.path, key)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if full {
		ddl := historyPython(t, `import enterprise_snapshot_test as f
import sys; sys.stdout.buffer.write(";\n".join(f.optional_ddl()).encode("utf-8"))`)
		if _, err = db.DB.ExecContext(ctx, string(ddl)); err != nil {
			t.Fatal("fixture optional layout", err)
		}
		if _, err = db.DB.ExecContext(ctx, `INSERT INTO nodes VALUES('node-01','synthetic','lab','seed',1,1,0,'')`); err != nil {
			t.Fatal(err)
		}
		production := engine.Engine{Store: db, NodeID: "node-01", Persona: persona.FromSeed(strings.Repeat("c", 64), 2222, 8080), MaxEvents: 32}
		_, c := syntheticCommit()
		c.Input.Observation.Respond = true
		c.Input.Observation.EventID[13] = 0x55
		c.Input.Observation.SessionKey = strings.Repeat("8", 64)
		c.Case.ID = uuid.NewString()
		for i := 0; i < 2; i++ {
			if i > 0 {
				c.Input.Observation.EventID = uuid.New()
				c.Input.Observation.Target = "robots"
				c.Case = nil
			}
			first, _, retry, err := production.InteractDelivery(ctx, c.Input.Observation, strings.Repeat("a", 32), false)
			if err != nil || retry {
				t.Fatal("engine first observation", err)
			}
			duplicate, _, retry, err := production.InteractDelivery(ctx, c.Input.Observation, strings.Repeat("a", 32), false)
			if err != nil || !retry || !reflect.DeepEqual(duplicate, first) {
				t.Fatal("engine replay", err)
			}
			c.Reply = first
			f.probes = append(f.probes, c)
		}
		lc := model.Observation{EventID: uuid.New(), SensorID: "node-01-ssh", SessionKey: strings.Repeat("e", 64), PeerRef: strings.Repeat("d", 24), Transport: "ssh", Target: "ssh_connection", Method: "SSH", Signals: []model.Signal{}, Evidence: "synthetic", Lifecycle: &model.SSHLifecycle{ConnectionID: uuid.NewString(), Stage: "connected"}}
		if err = db.RecordSSHLifecycle(ctx, "node-01", strings.Repeat("a", 32), lc, 1, 3); err != nil {
			t.Fatal("lifecycle", err)
		}
		p := f.probes[0]
		event, related, id := p.Input.Observation.EventID.String(), c.Input.Observation.EventID.String(), p.Case.ID
		err = db.Write(ctx, func(tx *sql.Tx) error {
			for _, q := range []struct {
				query string
				args  []any
			}{
				{`INSERT INTO workflow_handoffs VALUES('proof','node-01','ssh','lab',?,'',10,1)`, []any{event}},
				{`INSERT INTO workflow_handoff_revocations VALUES(?,5)`, []any{event}},
				{`INSERT INTO investigation_cases VALUES(?,?,?,3,1000)`, []any{id, event, p.Reply.SessionID}},
				{`INSERT INTO investigation_case_reviews VALUES(?,'op',2,?,'{"action":"associate"}'),
      (?,'withdrawal',3,'{"action":"withdraw","withdraws":"op"}','{"withdraws":"op"}')`, []any{id, fmt.Sprintf(`{"action":"associate","event_id":"%s"}`, related), id}},
				{`INSERT INTO investigation_case_assignments VALUES(?,1,'lab','open',2000)`, []any{id}},
				{`INSERT INTO investigation_case_assignment_history VALUES(?,1,'claim','lab','claim','lab','open',2000)`, []any{id}},
				{`INSERT INTO chain_hits VALUES('重复',?,?,?,NULL,NULL),('重复',?,?,?,NULL,NULL)`, []any{event, related, event, event, related, event}},
				{`INSERT INTO swarm_plans VALUES(1,X'00FFFF'),(2,X'')`, nil},
				{`INSERT INTO notification_events VALUES('notice','lab','{}',1.25)`, nil},
			} {
				if _, err := tx.ExecContext(ctx, q.query, q.args...); err != nil {
					return err
				}
			}
			for _, a := range []string{"synthetic_association", "synthetic_withdrawal"} {
				if err := db.Audit(ctx, tx, a, map[string]any{"case": id}); err != nil {
					return err
				}
			}
			return nil
		})
		if err != nil {
			t.Fatal("history", err)
		}
	}
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}
	f.before = snapshotFileHash(t, f.path)
	raw := historyPython(t, `import enterprise_snapshot as s,json,sys
from pathlib import Path
print(json.dumps(s.pin_closed(Path(sys.argv[1]))))`, f.path)
	if err = json.Unmarshal(raw, &f.pin); err != nil {
		t.Fatal(err)
	}
	if !full && len(f.pin.Tables) != 60 || full && len(f.pin.Tables) != 86 {
		t.Fatal("tables", len(f.pin.Tables))
	}
	dsn, err := sqliteutil.DSN(f.path, url.Values{"mode": {"ro"}, "immutable": {"1"}, "_pragma": {"query_only(ON)", "trusted_schema(OFF)"}})
	if err != nil {
		t.Fatal(err)
	}
	f.src, err = sql.Open("sqlite", dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { f.src.Close() })
	return f
}

func historyTarget(t *testing.T, b Backend) *sql.DB {
	t.Helper()
	if b == SQLite {
		return sqliteDB(t)
	}
	db := postgresDB(t)
	db.SetMaxOpenConns(1)
	name := "lab_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	for _, q := range []string{"CREATE SCHEMA " + name, "SET search_path TO " + name} {
		if _, err := db.ExecContext(t.Context(), q); err != nil {
			t.Fatal(err)
		}
	}
	return db
}

func TestRegionalHistory(t *testing.T) {
	ctx := t.Context()
	key := strings.Repeat("s", 48)
	audit := &store.Store{AuditKey: []byte(key)}
	scope, _ := syntheticCommit()
	fixtures := []historyFixture{historySource(t, false, key), historySource(t, true, key)}
	var reference [2]HistoryReport
	for _, b := range []Backend{SQLite, Postgres} {
		label := "SQLite"
		if b == Postgres {
			label = "PostgreSQL"
		}
		t.Run(label, func(t *testing.T) {
			for i, f := range fixtures {
				dst := historyTarget(t, b)
				if i == 1 {
					bad := &store.Store{AuditKey: []byte(strings.Repeat("x", 48))}
					if _, err := ImportHistory(ctx, f.src, dst, b, scope, f.pin, bad, nil); !errors.Is(err, ErrIntegrity) {
						t.Fatal("audit", err)
					}
					pin := f.pin
					pin.Schema = strings.Repeat("0", 64)
					if _, err := ImportHistory(ctx, f.src, dst, b, scope, pin, audit, nil); !errors.Is(err, ErrLayout) {
						t.Fatal("catalog", err)
					}
					forged := f.probes[0]
					forged.Reply.Body += "x"
					if _, err := ImportHistory(ctx, f.src, dst, b, scope, f.pin, audit, []Commit{forged}); !errors.Is(err, ErrConflict) {
						t.Fatal("reply", err)
					}
					if _, err := dst.ExecContext(ctx, "SELECT 1 FROM history_meta"); err == nil {
						t.Fatal("partial transaction")
					}
					cancelled, cancel := context.WithCancel(ctx)
					cancel()
					if _, err := ImportHistory(cancelled, f.src, dst, b, scope, f.pin, audit, nil); err == nil {
						t.Fatal("cancelled")
					}
				}
				start := time.Now()
				result, err := ImportHistory(ctx, f.src, dst, b, scope, f.pin, audit, f.probes)
				if err != nil || result.Rechecked || result.Replies != len(f.probes) {
					t.Fatal("first", result, err)
				}
				t.Logf("v23 tables=%d rows=%d signed_audit=%d replies=%d first_ms=%.3f", result.Tables, result.Rows, f.pin.Tables["audit"].Rows, result.Replies, float64(time.Since(start).Microseconds())/1000)
				if b == SQLite {
					reference[i] = result
				} else if result != reference[i] {
					t.Fatal("backend difference")
				}
				check, err := ImportHistory(ctx, f.src, dst, b, scope, f.pin, audit, f.probes)
				result.Rechecked = true
				if err != nil || check != result {
					t.Fatal("recheck", check, err)
				}
				if len(f.probes) > 0 {
					dup := []Commit{f.probes[0], f.probes[0]}
					if _, err := ImportHistory(ctx, f.src, dst, b, scope, f.pin, audit, dup); !errors.Is(err, ErrConflict) {
						t.Fatal("duplicate import", err)
					}
					if _, err := VerifyHistory(ctx, dst, b, scope, f.pin, audit, dup); !errors.Is(err, ErrConflict) {
						t.Fatal("duplicate readback", err)
					}
				}
				payload, err := json.Marshal(f.probes)
				var transported []Commit
				if err != nil || json.Unmarshal(payload, &transported) != nil {
					t.Fatal("history witness encoding")
				}
				_, local := syntheticCommit()
				if len(transported) > 0 {
					if _, err := VerifyHistory(ctx, dst, b, scope, f.pin, audit, transported); !errors.Is(err, ErrConflict) {
						t.Fatal("missing local authority", err)
					}
				}
				for i := range transported {
					transported[i].Authority = local.Authority
				}
				replica, err := VerifyHistory(ctx, dst, b, scope, f.pin, audit, transported)
				if err != nil || replica != result {
					t.Fatal("replica read", replica, err)
				}
				other := scope
				other.Site = "other-site"
				if _, err := ImportHistory(ctx, f.src, dst, b, other, f.pin, audit, nil); !errors.Is(err, ErrLayout) {
					t.Fatal("wrong binding", err)
				}
				if i == 1 {
					shadow, err := Open(ctx, historyTarget(t, b), b)
					if err != nil {
						t.Fatal(err)
					}
					for _, probe := range f.probes {
						for _, retry := range []bool{false, true} {
							r, err := shadow.Accept(ctx, scope, probe)
							if err != nil || r.Replayed != retry || !reflect.DeepEqual(r.Reply, probe.Reply) {
								t.Fatal("shadow", err)
							}
						}
					}
					changed := f.probes[0]
					changed.Input.Observation.Target = "robots"
					if _, err := shadow.Accept(ctx, scope, changed); !errors.Is(err, ErrConflict) {
						t.Fatal("changed input", err)
					}
					if _, err = dst.ExecContext(ctx, "UPDATE investigation_case_reviews SET receipt='{}' WHERE revision=3"); err != nil {
						t.Fatal(err)
					}
					if _, err = ImportHistory(ctx, f.src, dst, b, scope, f.pin, audit, f.probes); !errors.Is(err, ErrIntegrity) {
						t.Fatal("drift", err)
					}
					if _, err = VerifyHistory(ctx, dst, b, scope, f.pin, audit, f.probes); !errors.Is(err, ErrIntegrity) {
						t.Fatal("replica drift", err)
					}
				}
				if snapshotFileHash(t, f.path) != f.before {
					t.Fatal("source changed")
				}
			}
		})
	}
}
