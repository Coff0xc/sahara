// Offline, immutable history comparison. This is intentionally separate from
// Open, its live shadow projection and the original SQLite Store.
package regional

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"hash"
	"math"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/Coff0xc/sahara/internal/enterprise"
	"github.com/Coff0xc/sahara/internal/store"
)

// HistoryManifest is the independently verified output of
// eval/recovery/enterprise_snapshot.py. It must come from the trusted
// preflight, never from a manifest supplied by the database being imported.
type HistoryManifest struct {
	Schema string                  `json:"schema_sha256"`
	Tables map[string]HistoryTable `json:"tables"`
}
type HistoryTable struct {
	Rows   int64  `json:"rows"`
	SHA256 string `json:"sha256"`
}
type HistoryReport struct {
	Manifest  string `json:"manifest_sha256"`
	Tables    int    `json:"tables"`
	Rows      int64  `json:"rows"`
	Replies   int    `json:"replies"`
	Rechecked bool   `json:"rechecked"`
}

var historyIdent = regexp.MustCompile("^[a-z_][a-z0-9_]{0,62}$")

func historyCatalog(ctx context.Context, src *sql.Tx, pin HistoryManifest) ([]string, error) {
	var ver, ro int
	if src.QueryRowContext(ctx, "PRAGMA user_version").Scan(&ver) != nil || ver != 23 ||
		src.QueryRowContext(ctx, "PRAGMA query_only").Scan(&ro) != nil || ro != 1 || !validSHA(pin.Schema) {
		return nil, ErrLayout
	}
	rows, err := src.QueryContext(ctx, `SELECT type,name,tbl_name,coalesce(sql,'') FROM sqlite_schema ORDER BY type,name LIMIT 513`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var objects [][4]string
	var names []string
	for rows.Next() {
		var r [4]string
		if err = rows.Scan(&r[0], &r[1], &r[2], &r[3]); err != nil {
			return nil, err
		}
		objects = append(objects, r)
		if r[0] == "table" {
			t, ok := pin.Tables[r[1]]
			if !ok || !historyIdent.MatchString(r[1]) || !validSHA(t.SHA256) || t.Rows < 0 || strings.HasPrefix(r[1], "history_") {
				return nil, ErrLayout
			}
			names = append(names, r[1])
		}
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if len(names) < 60 || len(names) != len(pin.Tables) || len(objects) > 512 || enc.Encode(objects) != nil {
		return nil, ErrLayout
	}
	digest := sha256.Sum256(bytes.TrimSuffix(buf.Bytes(), []byte("\n")))
	if hex.EncodeToString(digest[:]) != pin.Schema {
		return nil, ErrLayout
	}
	return names, nil
}

type historyPlan struct {
	name, dest                          string
	fields, columns, keys, defs, params []string
}

func planHistory(ctx context.Context, src *sql.Tx, b Backend, name string) (historyPlan, error) {
	p := historyPlan{name: name, dest: `"` + name + `"`}
	if name == "sqlite_sequence" {
		p.dest = `"history_sqlite_sequence"`
	}
	rows, err := src.QueryContext(ctx, `SELECT name,type,pk,hidden FROM pragma_table_xinfo(?) ORDER BY cid`, name)
	if err != nil {
		return p, err
	}
	defer rows.Close()
	primary := map[int]string{}
	for rows.Next() {
		var col, typ string
		var pk, hidden int
		if err = rows.Scan(&col, &typ, &pk, &hidden); err != nil {
			return p, err
		}
		if hidden != 0 || !historyIdent.MatchString(col) {
			return p, ErrLayout
		}
		q := `"` + col + `"`
		if name == "sqlite_sequence" {
			switch col {
			case "name":
				typ = "TEXT"
				pk = 1
			case "seq":
				typ = "INTEGER"
			default:
				return p, ErrLayout
			}
		}
		if pk > 0 {
			primary[pk] = q
		}
		switch strings.ToUpper(typ) {
		case "INTEGER":
			typ = "BIGINT"
		case "REAL":
			typ = "DOUBLE PRECISION"
		case "TEXT":
			typ = "TEXT"
			if b == Postgres {
				typ += ` COLLATE "C"`
			}
		case "BLOB":
			if b == Postgres {
				typ = "BYTEA"
			}
		default:
			return p, ErrLayout
		}
		p.fields = append(p.fields, col)
		p.columns = append(p.columns, q)
		p.defs = append(p.defs, q+" "+typ)
		p.params = append(p.params, "$"+strconv.Itoa(len(p.fields)))
	}
	if err = rows.Err(); err != nil {
		return p, err
	}
	for i := 1; i <= len(primary); i++ {
		if primary[i] == "" {
			return p, ErrLayout
		}
		p.keys = append(p.keys, primary[i])
	}
	if name == "chain_hits" {
		p.keys = p.columns
	} else if len(primary) > 0 {
		p.defs = append(p.defs, "PRIMARY KEY ("+strings.Join(p.keys, ",")+")")
	} else {
		return p, ErrLayout
	}
	return p, nil
}

// Match the Python digest byte for byte, including NULL vs empty data,
// signed integers and the original binary64 value of every timestamp.
func fieldHash(h hash.Hash, v any) error {
	var head [9]byte
	var body []byte
	switch x := v.(type) {
	case nil:
		h.Write([]byte{'N'})
		return nil
	case int64:
		head[0] = 'I'
		binary.BigEndian.PutUint64(head[1:], uint64(x))
	case float64:
		if math.IsNaN(x) || math.IsInf(x, 0) {
			return ErrIntegrity
		}
		head[0] = 'R'
		binary.BigEndian.PutUint64(head[1:], math.Float64bits(x))
	case string:
		if !utf8.ValidString(x) || strings.IndexByte(x, 0) >= 0 {
			return ErrIntegrity
		}
		head[0] = 'T'
		body = []byte(x)
		binary.BigEndian.PutUint64(head[1:], uint64(len(body)))
	case []byte:
		head[0] = 'B'
		body = x
		binary.BigEndian.PutUint64(head[1:], uint64(len(body)))
	default:
		return ErrIntegrity
	}
	h.Write(head[:])
	h.Write(body)
	return nil
}

// With an insert statement this streams one source row at a time. Without
// one, the same columns are independently read back from the destination.
func (p historyPlan) verify(ctx context.Context, tx *sql.Tx, insert *sql.Stmt, pin HistoryTable) error {
	name := p.dest
	if insert != nil {
		name = `"` + p.name + `"`
	}
	order := make([]string, len(p.keys))
	for i, k := range p.keys {
		if insert != nil {
			k += " COLLATE BINARY"
		}
		order[i] = k + " NULLS FIRST"
	}
	rows, err := tx.QueryContext(ctx, "SELECT "+strings.Join(p.columns, ",")+" FROM "+name+" ORDER BY "+strings.Join(order, ","))
	if err != nil {
		return err
	}
	defer rows.Close()
	h := sha256.New()
	h.Write([]byte("sahara-sqlite-v23-table-v1\x00"))
	if err = fieldHash(h, p.name); err != nil {
		return err
	}
	for _, f := range p.fields {
		if err = fieldHash(h, f); err != nil {
			return err
		}
	}
	args := make([]any, len(p.fields))
	refs := make([]any, len(args))
	for i := range args {
		refs[i] = &args[i]
	}
	var count int64
	for rows.Next() {
		if err = rows.Scan(refs...); err != nil {
			return err
		}
		count++
		if count > pin.Rows {
			return ErrIntegrity
		}
		h.Write([]byte{0xff})
		for i, v := range args {
			if err = fieldHash(h, v); err != nil {
				return err
			}
			// Some drivers expose an empty binary value as a typed nil slice.
			if x, ok := v.([]byte); ok && x == nil {
				args[i] = []byte{}
			}
		}
		if insert != nil {
			if _, err = insert.ExecContext(ctx, args...); err != nil {
				return err
			}
		}
	}
	if err = rows.Err(); err != nil {
		return err
	}
	if count != pin.Rows || hex.EncodeToString(h.Sum(nil)) != pin.SHA256 {
		return ErrIntegrity
	}
	return nil
}

func (p historyPlan) copy(ctx context.Context, src, dst *sql.Tx, pin HistoryTable) error {
	if _, err := dst.ExecContext(ctx, "CREATE TABLE "+p.dest+" ("+strings.Join(p.defs, ",")+")"); err != nil {
		return err
	}
	stmt, err := dst.PrepareContext(ctx, "INSERT INTO "+p.dest+"("+strings.Join(p.columns, ",")+") VALUES ("+strings.Join(p.params, ",")+")")
	if err != nil {
		return err
	}
	defer stmt.Close()
	return p.verify(ctx, src, stmt, pin)
}

// An expected reply belongs to one distinct source event. Repeating
// the same probe must not inflate the number of verified original replies.
func distinctProbes(probes []Commit) bool {
	seen := make(map[[16]byte]bool, len(probes))
	for _, p := range probes {
		id := p.Input.Observation.EventID
		if seen[id] {
			return false
		}
		seen[id] = true
	}
	return true
}

func historyProbe(ctx context.Context, tx *sql.Tx, s enterprise.EventScope, c Commit) error {
	r, err := enterprise.NewEventLedger(1).RecordVerified(s, c.Input, c.Authority)
	if err != nil || c.Input.Observation.Lifecycle != nil || !validReply(c.Reply) {
		return ErrConflict
	}
	var fp, sensor, key, id, response string
	if err = tx.QueryRowContext(ctx, `SELECT r.fingerprint,s.sensor_id,s.session_key,s.id,e.response FROM events e
 JOIN requests r ON r.event_id=e.id JOIN sessions s ON s.id=e.session_id WHERE e.id=$1`, r.Event.ID).Scan(&fp, &sensor, &key, &id, &response); err != nil {
		return ErrIntegrity
	}
	obs := c.Input.Observation
	want, err := json.Marshal(c.Reply)
	if err != nil || fp != r.Event.Fingerprint || obs.SensorID != sensor || obs.SessionKey != key || id != c.Reply.SessionID ||
		!bytes.Equal(want, []byte(response)) {
		return ErrConflict
	}
	return nil
}

func historyStart(ctx context.Context, dst *sql.Tx, b Backend, manifest string, pin HistoryManifest, create bool) (bool, error) {
	q := `SELECT name FROM sqlite_schema WHERE type IN('table','view') ORDER BY name`
	if b == Postgres {
		// An offline history schema contains only ordinary tables and their
		// primary key indexes. information_schema alone omits sequences,
		// functions, triggers and objects hidden by privileges.
		var unrelated bool
		err := dst.QueryRowContext(ctx, `SELECT EXISTS(
 SELECT 1 FROM pg_class c JOIN pg_namespace n ON n.oid=c.relnamespace
 WHERE n.nspname=current_schema() AND (c.relkind NOT IN ('r','i') OR
 (c.relkind='r' AND (c.relpersistence<>'p' OR c.relrowsecurity OR c.relforcerowsecurity)) OR
 (c.relkind='i' AND NOT EXISTS(SELECT 1 FROM pg_index i WHERE i.indexrelid=c.oid AND i.indisprimary)))
 UNION ALL SELECT 1 FROM pg_proc p JOIN pg_namespace n ON n.oid=p.pronamespace WHERE n.nspname=current_schema()
 UNION ALL SELECT 1 FROM pg_trigger t JOIN pg_class c ON c.oid=t.tgrelid JOIN pg_namespace n ON n.oid=c.relnamespace WHERE n.nspname=current_schema() AND NOT t.tgisinternal)`).Scan(&unrelated)
		if err != nil || unrelated {
			return false, ErrLayout
		}
		q = `SELECT c.relname FROM pg_class c JOIN pg_namespace n ON n.oid=c.relnamespace WHERE n.nspname=current_schema() AND c.relkind='r' ORDER BY c.relname`
	}
	rows, err := dst.QueryContext(ctx, q)
	if err != nil {
		return false, err
	}
	var names []string
	for rows.Next() {
		var name string
		if err = rows.Scan(&name); err != nil {
			rows.Close()
			return false, err
		}
		names = append(names, name)
	}
	if err = rows.Close(); err != nil {
		return false, err
	}
	if err = rows.Err(); err != nil {
		return false, err
	}
	if len(names) == 0 && create {
		_, err = dst.ExecContext(ctx, "CREATE TABLE history_meta(id INTEGER PRIMARY KEY CHECK(id=1), manifest TEXT NOT NULL, layout TEXT NOT NULL)")
		return false, err
	}
	if len(names) != len(pin.Tables)+1 {
		return false, ErrLayout
	}
	for _, n := range names {
		if n == "history_meta" {
			continue
		}
		if n == "history_sqlite_sequence" {
			n = "sqlite_sequence"
		}
		if _, ok := pin.Tables[n]; !ok {
			return false, ErrLayout
		}
	}
	var prior, layout string
	if dst.QueryRowContext(ctx, "SELECT manifest,layout FROM history_meta WHERE id=1").Scan(&prior, &layout) != nil || prior != manifest {
		return false, ErrLayout
	}
	digest, err := schemaDigest(ctx, dst, b)
	if err != nil || digest != layout {
		return false, ErrLayout
	}
	return true, nil
}

// ImportHistory accepts a query-only, preflighted, closed v23 copy and an
// empty dedicated target (or the identical import for full re-verification).
// Only fixtures and snapshots bound to one independently approved scope are
// supported. No dispatch, routing, or Store initialization is performed.
func ImportHistory(ctx context.Context, source, destination *sql.DB, b Backend, s enterprise.EventScope, pin HistoryManifest, audit *store.Store, probes []Commit) (HistoryReport, error) {
	var zero HistoryReport
	if source == nil || destination == nil || source == destination || b != SQLite && b != Postgres || !s.Valid() || audit == nil || len(audit.AuditKey) == 0 {
		return zero, ErrLayout
	}
	src, err := source.BeginTx(ctx, nil)
	if err != nil {
		return zero, err
	}
	defer src.Rollback()
	names, err := historyCatalog(ctx, src, pin)
	if err != nil {
		return zero, err
	}
	if ok, err := audit.VerifyAuditTransaction(ctx, src); err != nil || !ok {
		return zero, ErrIntegrity
	}
	if err = verifyHistoryScope(ctx, src, s, pin); err != nil {
		return zero, err
	}
	report := historyReport(s, pin)
	dst, err := destination.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelSerializable})
	if err != nil {
		return zero, err
	}
	defer dst.Rollback()
	report.Rechecked, err = historyStart(ctx, dst, b, report.Manifest, pin, true)
	if err != nil {
		return zero, err
	}
	for _, name := range names {
		plan, err := planHistory(ctx, src, b, name)
		if err != nil {
			return zero, fmt.Errorf("mapping %s: %w", name, ErrLayout)
		}
		t := pin.Tables[name]
		if report.Rechecked {
			read := plan
			read.dest = `"` + name + `"`
			err = read.verify(ctx, src, nil, t)
		} else {
			err = plan.copy(ctx, src, dst, t)
		}
		if err != nil {
			return zero, fmt.Errorf("source or copy %s: %w", name, ErrIntegrity)
		}
		if err = plan.verify(ctx, dst, nil, t); err != nil {
			return zero, fmt.Errorf("readback %s: %w", name, ErrIntegrity)
		}
		report.Rows += t.Rows
	}
	if ok, err := audit.VerifyAuditTransaction(ctx, dst); err != nil || !ok {
		return zero, ErrIntegrity
	}
	if !distinctProbes(probes) {
		return zero, ErrConflict
	}
	for _, c := range probes {
		if err = historyProbe(ctx, src, s, c); err != nil {
			return zero, err
		}
		if err = historyProbe(ctx, dst, s, c); err != nil {
			return zero, err
		}
		report.Replies++
	}
	if !report.Rechecked {
		layout, err := schemaDigest(ctx, dst, b)
		if err != nil {
			return zero, err
		}
		if _, err = dst.ExecContext(ctx, "INSERT INTO history_meta VALUES (1,$1,$2)", report.Manifest, layout); err != nil {
			return zero, err
		}
	}
	if err = ctx.Err(); err != nil {
		return zero, err
	}
	if err = dst.Commit(); err != nil {
		return zero, err
	}
	return report, nil
}

// VerifyHistory reconciles a copy on a read-only replica after the SQLite
// source has been taken offline. The scope, preflight manifest and expected
// input/reply pairs must be carried independently of the replica.
func VerifyHistory(ctx context.Context, db *sql.DB, b Backend, s enterprise.EventScope, pin HistoryManifest, audit *store.Store, probes []Commit) (HistoryReport, error) {
	var zero HistoryReport
	if db == nil || b != SQLite && b != Postgres || !s.Valid() || audit == nil || len(audit.AuditKey) == 0 || !validSHA(pin.Schema) || len(pin.Tables) < 60 || len(pin.Tables) > 512 {
		return zero, ErrLayout
	}
	tx, err := (&Ledger{db: db, backend: b}).begin(ctx, true)
	if err != nil {
		return zero, err
	}
	defer tx.Rollback()
	report := historyReport(s, pin)
	if _, err = historyStart(ctx, tx, b, report.Manifest, pin, false); err != nil {
		return zero, err
	}
	keys, err := historyPrimaryKeys(ctx, tx, b)
	if err != nil {
		return zero, err
	}
	for name, digest := range pin.Tables {
		if !historyIdent.MatchString(name) || !validSHA(digest.SHA256) || digest.Rows < 0 {
			return zero, ErrLayout
		}
		actual := name
		if name == "sqlite_sequence" {
			actual = "history_sqlite_sequence"
		}
		plan := historyPlan{name: name, dest: `"` + actual + `"`, keys: keys[actual]}
		rows, err := tx.QueryContext(ctx, "SELECT * FROM "+plan.dest+" LIMIT 0")
		if err != nil {
			return zero, ErrLayout
		}
		fields, err := rows.Columns()
		if closeErr := rows.Close(); err != nil || closeErr != nil {
			return zero, ErrLayout
		}
		for _, col := range fields {
			if !historyIdent.MatchString(col) {
				return zero, ErrLayout
			}
			plan.fields = append(plan.fields, col)
			plan.columns = append(plan.columns, `"`+col+`"`)
		}
		if name == "chain_hits" {
			plan.keys = plan.columns
		}
		if len(plan.keys) == 0 {
			return zero, ErrLayout
		}
		if err = plan.verify(ctx, tx, nil, digest); err != nil {
			return zero, fmt.Errorf("replica %s: %w", name, ErrIntegrity)
		}
		report.Rows += digest.Rows
	}
	if err = verifyHistoryScope(ctx, tx, s, pin); err != nil {
		return zero, err
	}
	if ok, err := audit.VerifyAuditTransaction(ctx, tx); err != nil || !ok {
		return zero, ErrIntegrity
	}
	if !distinctProbes(probes) {
		return zero, ErrConflict
	}
	for _, probe := range probes {
		if err = historyProbe(ctx, tx, s, probe); err != nil {
			return zero, err
		}
		report.Replies++
	}
	report.Rechecked = true
	return report, ctx.Err()
}

func historyReport(s enterprise.EventScope, pin HistoryManifest) HistoryReport {
	return HistoryReport{Manifest: editHash([]any{"sahara-history-v1", s, pin}), Tables: len(pin.Tables)}
}

func verifyHistoryScope(ctx context.Context, tx *sql.Tx, s enterprise.EventScope, pin HistoryManifest) error {
	if _, ok := pin.Tables["enterprise_inventory"]; !ok {
		return nil
	}
	var different bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM enterprise_inventory WHERE binding<>$1 OR binding IS NULL)`, s.Binding.Key()).Scan(&different); err != nil || different {
		return enterprise.ErrScope
	}
	return nil
}

func historyPrimaryKeys(ctx context.Context, tx *sql.Tx, b Backend) (map[string][]string, error) {
	q := `SELECT t.name, p.name FROM sqlite_schema t, pragma_table_xinfo(t.name) p
 WHERE t.type='table' AND p.pk>0 ORDER BY t.name,p.pk`
	if b == Postgres {
		q = `SELECT k.table_name,k.column_name FROM information_schema.key_column_usage k
 JOIN information_schema.table_constraints c USING(constraint_catalog,constraint_schema,constraint_name,table_catalog,table_schema,table_name)
 WHERE k.table_schema=current_schema() AND c.constraint_type='PRIMARY KEY' ORDER BY k.table_name,k.ordinal_position`
	}
	rows, err := tx.QueryContext(ctx, q)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	keys := map[string][]string{}
	for rows.Next() {
		var name, col string
		if err = rows.Scan(&name, &col); err != nil || !historyIdent.MatchString(col) {
			return nil, ErrLayout
		}
		keys[name] = append(keys[name], `"`+col+`"`)
	}
	return keys, rows.Err()
}
