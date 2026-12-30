package app

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/Coff0xc/sahara/internal/enterprise"
	"github.com/Coff0xc/sahara/internal/model"
	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/regional"
	"github.com/Coff0xc/sahara/internal/scenario"
	"github.com/Coff0xc/sahara/internal/sqliteutil"
	"github.com/Coff0xc/sahara/internal/store"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
)

const regionalHistoryUsage = "regional-history import|verify [--source ABS_DB for import] --manifest ABS_JSON --manifest-sha256 HEX --witness ABS_JSON --witness-sha256 HEX (--sqlite-target ABS_DB | --postgres-config ABS_JSON) --isolated-target"

var errRegionalHistoryInput = errors.New("invalid or unapproved regional history material")
var errRegionalHistoryTarget = errors.New("regional history requires a dedicated, isolated target")

type regionalHistoryWitness struct {
	Scope  enterprise.EventScope  `json:"scope"`
	Probes []regionalHistoryProbe `json:"probes"`
}

// Historic node authority is carried independently of the candidate copy.
// The original event's wire type deliberately never decodes authority.
type regionalHistoryProbe struct {
	Input      enterprise.EventInput `json:"input"`
	Reply      model.Reply           `json:"reply"`
	Directory  enterprise.Directory  `json:"directory"`
	Node       string                `json:"node"`
	Generation int                   `json:"generation"`
}

type regionalHistoryPostgres struct {
	Port     uint16 `json:"port"`
	Database string `json:"database"`
	User     string `json:"user"`
	Password string `json:"password"`
	Schema   string `json:"schema"`
}

var historyPGName = regexp.MustCompile(`^[a-z_][a-z0-9_]{0,62}$`)

func regionalHistoryDocument[T any](path, pin string) (T, error) {
	var value T
	raw, err := readLedgerBytes(path, maxReportBytes, true)
	if err != nil || scenario.CheckJSON(raw) != nil {
		return value, errRegionalHistoryInput
	}
	if pin != "" {
		digest := sha256.Sum256(raw)
		if pin != hex.EncodeToString(digest[:]) {
			return value, errRegionalHistoryInput
		}
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&value) != nil || decoder.Decode(new(any)) != io.EOF {
		return value, errRegionalHistoryInput
	}
	return value, nil
}

// The source and verification target must be closed, private, unchanged
// snapshots. Immutable mode prevents opening journal/WAL sidecars.
func regionalHistoryClosed(path string) (os.FileInfo, error) {
	if !filepath.IsAbs(path) || strings.HasPrefix(path, `\\`) || privatefile.CheckDirectory(filepath.Dir(path)) != nil {
		return nil, errRegionalHistoryInput
	}
	info, err := privatefile.StatRegular(path)
	if err != nil {
		return nil, errRegionalHistoryInput
	}
	for _, suffix := range []string{"-wal", "-shm", "-journal"} {
		if _, err := os.Lstat(path + suffix); !errors.Is(err, os.ErrNotExist) {
			return nil, errRegionalHistoryInput
		}
	}
	return info, nil
}

func regionalHistorySQLite(path string, readOnly bool) (*sql.DB, error) {
	q := url.Values{"mode": {"rw"}, "_pragma": {"busy_timeout(10000)", "trusted_schema(OFF)", "foreign_keys(ON)"}}
	if readOnly {
		q.Set("mode", "ro")
		q.Set("immutable", "1")
		q.Add("_pragma", "query_only(ON)")
	} else {
		q.Add("_pragma", "synchronous(FULL)")
	}
	dsn, err := sqliteutil.DSN(path, q)
	if err != nil {
		return nil, errRegionalHistoryTarget
	}
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, errRegionalHistoryTarget
	}
	db.SetMaxOpenConns(1)
	return db, nil
}

func regionalHistoryPG(ctx context.Context, path string) (*sql.DB, error) {
	p, err := regionalHistoryDocument[regionalHistoryPostgres](path, "")
	if err != nil || p.Port < 1024 || len(p.Password) < 20 || !historyPGName.MatchString(p.Database) || !historyPGName.MatchString(p.User) ||
		!historyPGName.MatchString(p.Schema) || !strings.HasPrefix(p.Schema, "sahara_history_") {
		return nil, errRegionalHistoryTarget
	}
	// Only a locally provisioned, dedicated schema is accepted. No ambient
	// service profiles, fallback hosts or credentials are used.
	config, err := pgx.ParseConfig("host=127.0.0.1 port=5432 user=sahara_region dbname=postgres sslmode=disable connect_timeout=5")
	if err != nil {
		return nil, errRegionalHistoryTarget
	}
	config.Host, config.Port, config.Database, config.User, config.Password = "127.0.0.1", p.Port, p.Database, p.User, p.Password
	config.TLSConfig, config.Fallbacks = nil, nil
	config.RuntimeParams = map[string]string{"search_path": p.Schema, "application_name": "sahara-regional-history", "synchronous_commit": "on"}
	db := stdlib.OpenDB(*config)
	db.SetMaxOpenConns(1)
	var database, user, schema string
	if err := db.QueryRowContext(ctx, `SELECT current_database(),current_user,current_schema()`).Scan(&database, &user, &schema); err != nil || database != p.Database || user != p.User || schema != p.Schema {
		db.Close()
		return nil, errRegionalHistoryTarget
	}
	return db, nil
}

func runRegionalHistory(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	if len(args) == 0 || args[0] != "import" && args[0] != "verify" {
		return errors.New(regionalHistoryUsage)
	}
	importing := args[0] == "import"
	flags := flag.NewFlagSet("regional-history", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	source := flags.String("source", "", "closed SQLite source")
	manifest := flags.String("manifest", "", "independent snapshot manifest")
	manifestPin := flags.String("manifest-sha256", "", "independent manifest file SHA256")
	witness := flags.String("witness", "", "independent site/reply witness")
	witnessPin := flags.String("witness-sha256", "", "independent witness file SHA256")
	sqliteTarget := flags.String("sqlite-target", "", "isolated SQLite history file")
	postgresConfig := flags.String("postgres-config", "", "private local PostgreSQL connection document")
	isolated := flags.Bool("isolated-target", false, "confirm dedicated offline history target")
	if err := flags.Parse(args[1:]); err != nil || flags.NArg() != 0 || !*isolated || (*sqliteTarget == "") == (*postgresConfig == "") ||
		importing != (*source != "") || !filepath.IsAbs(*manifest) || !filepath.IsAbs(*witness) || len(*manifestPin) != 64 || len(*witnessPin) != 64 {
		return errors.New(regionalHistoryUsage)
	}
	key := os.Getenv("TRAP_AUDIT_KEY")
	if len(key) < 32 {
		return errRegionalHistoryInput
	}
	pin, err := regionalHistoryDocument[regional.HistoryManifest](*manifest, *manifestPin)
	if err != nil {
		return err
	}
	w, err := regionalHistoryDocument[regionalHistoryWitness](*witness, *witnessPin)
	if err != nil || !w.Scope.Valid() || len(w.Probes) > 10000 || pin.Tables["requests"].Rows > 0 && len(w.Probes) == 0 {
		return errRegionalHistoryInput
	}
	probes := make([]regional.Commit, len(w.Probes))
	for i, p := range w.Probes {
		probes[i] = regional.Commit{Input: p.Input, Reply: p.Reply, Authority: enterprise.EventAuthority{Directory: p.Directory, Node: p.Node, Generation: p.Generation, Origin: p.Input.Origin}}
	}
	var src *sql.DB
	var sourceInfo os.FileInfo
	if importing {
		sourceInfo, err = regionalHistoryClosed(*source)
		if err != nil {
			return err
		}
		src, err = regionalHistorySQLite(*source, true)
		if err != nil {
			return errRegionalHistoryInput
		}
		defer src.Close()
	}
	var target *sql.DB
	var targetInfo os.FileInfo
	backend := regional.Postgres
	if *sqliteTarget != "" {
		backend = regional.SQLite
		if !filepath.IsAbs(*sqliteTarget) || privatefile.CheckDirectory(filepath.Dir(*sqliteTarget)) != nil {
			return errRegionalHistoryTarget
		}
		_, statErr := privatefile.StatRegular(*sqliteTarget)
		if importing && errors.Is(statErr, os.ErrNotExist) {
			if err := privatefile.EnsureStateDatabase(*sqliteTarget); err != nil {
				return errRegionalHistoryTarget
			}
		}
		targetInfo, err = regionalHistoryClosed(*sqliteTarget)
		if err != nil || (importing && os.SameFile(sourceInfo, targetInfo)) {
			return errRegionalHistoryTarget
		}
		target, err = regionalHistorySQLite(*sqliteTarget, !importing)
	} else {
		if !filepath.IsAbs(*postgresConfig) {
			return errRegionalHistoryTarget
		}
		target, err = regionalHistoryPG(ctx, *postgresConfig)
	}
	if err != nil {
		return errRegionalHistoryTarget
	}
	defer target.Close()
	var result regional.HistoryReport
	audit := &store.Store{AuditKey: []byte(key)}
	if importing {
		result, err = regional.ImportHistory(ctx, src, target, backend, w.Scope, pin, audit, probes)
		after, fileErr := regionalHistoryClosed(*source)
		if fileErr != nil || !os.SameFile(sourceInfo, after) || sourceInfo.Size() != after.Size() || !sourceInfo.ModTime().Equal(after.ModTime()) {
			return errRegionalHistoryInput
		}
	} else {
		result, err = regional.VerifyHistory(ctx, target, backend, w.Scope, pin, audit, probes)
		if backend == regional.SQLite {
			after, fileErr := regionalHistoryClosed(*sqliteTarget)
			if fileErr != nil || !os.SameFile(targetInfo, after) || targetInfo.Size() != after.Size() || !targetInfo.ModTime().Equal(after.ModTime()) {
				return errRegionalHistoryTarget
			}
		}
	}
	if err != nil {
		// Driver errors can include source data, SQL, or credentials.
		switch {
		case errors.Is(err, regional.ErrIntegrity):
			return regional.ErrIntegrity
		case errors.Is(err, regional.ErrConflict):
			return regional.ErrConflict
		case errors.Is(err, regional.ErrLayout):
			return regional.ErrLayout
		default:
			return errors.New("regional history transaction did not complete")
		}
	}
	return json.NewEncoder(stdout).Encode(struct {
		Backend         regional.Backend `json:"backend"`
		Operation       string           `json:"operation"`
		ManifestFileSHA string           `json:"manifest_file_sha256"`
		WitnessFileSHA  string           `json:"witness_file_sha256"`
		regional.HistoryReport
	}{backend, args[0], *manifestPin, *witnessPin, result})
}
