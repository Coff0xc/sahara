package regional

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/Coff0xc/sahara/internal/enterprise"
	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/sqliteutil"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
	_ "modernc.org/sqlite"
)

const ReviewAuthorityFormat = "sahara-regional-review-authority-v1"

var ErrReviewAuthority = errors.New("regional review authority unavailable")
var ErrReviewDenied = errors.New("regional review evidence not approved")
var ErrReviewMissing = errors.New("regional review receipt missing")

type ReviewIdentity struct {
	Format  string                `json:"format"`
	ID      string                `json:"authority_id"`
	Backend Backend               `json:"backend"`
	Scope   enterprise.EventScope `json:"scope"`
}

type ReviewPostgres struct {
	Port     uint16 `json:"port"`
	Database string `json:"database"`
	User     string `json:"user"`
	Password string `json:"password"`
	Schema   string `json:"schema"`
}

type ReviewConfig struct {
	ReviewIdentity
	SQLitePath string          `json:"sqlite_path,omitempty"`
	Postgres   *ReviewPostgres `json:"postgres,omitempty"`
	TrustDir   string          `json:"trust_dir"`
}

var reviewPGName = regexp.MustCompile(`^[a-z_][a-z0-9_]{0,62}$`)

func reviewLocalPath(path string) bool {
	return filepath.IsAbs(path) && !strings.HasPrefix(path, `\\`) && !strings.HasPrefix(path, "//")
}

func (c ReviewConfig) valid() bool {
	if c.Format != ReviewAuthorityFormat || !validID(c.ID) || !c.Scope.Valid() || !reviewLocalPath(c.TrustDir) || privatefile.CheckDirectory(c.TrustDir) != nil {
		return false
	}
	if c.Backend == SQLite {
		return c.Postgres == nil && reviewLocalPath(c.SQLitePath) && privatefile.CheckDirectory(filepath.Dir(c.SQLitePath)) == nil
	}
	if c.Backend != Postgres || c.SQLitePath != "" || c.Postgres == nil {
		return false
	}
	p := c.Postgres
	return p.Port >= 1024 && len(p.Password) >= 20 && reviewPGName.MatchString(p.Database) && reviewPGName.MatchString(p.User) &&
		reviewPGName.MatchString(p.Schema) && strings.HasPrefix(p.Schema, "sahara_review_")
}

func readReviewDocument(path string, dest any) error {
	if !reviewLocalPath(path) || privatefile.CheckDirectory(filepath.Dir(path)) != nil {
		return ErrReviewAuthority
	}
	info, err := privatefile.StatRegular(path)
	if err != nil || info.Size() <= 0 || info.Size() > 1<<20 {
		return ErrReviewAuthority
	}
	f, err := os.Open(path)
	if err != nil {
		return ErrReviewAuthority
	}
	defer f.Close()
	opened, err := f.Stat()
	if err != nil || !os.SameFile(info, opened) {
		return ErrReviewAuthority
	}
	raw, err := io.ReadAll(io.LimitReader(f, (1<<20)+1))
	current, statErr := privatefile.StatRegular(path)
	if err != nil || statErr != nil || int64(len(raw)) != info.Size() || !os.SameFile(opened, current) || !info.ModTime().Equal(current.ModTime()) || enterprise.Decode(bytes.NewReader(raw), dest) != nil {
		return ErrReviewAuthority
	}
	return nil
}

func LoadReviewConfig(path string) (ReviewConfig, error) {
	var c ReviewConfig
	if readReviewDocument(path, &c) != nil || !c.valid() {
		return ReviewConfig{}, ErrReviewAuthority
	}
	return c, nil
}

func (c ReviewConfig) connect(ctx context.Context, init, readOnly bool) (*sql.DB, error) {
	if !c.valid() {
		return nil, ErrReviewAuthority
	}
	return connectRegionalAuthority(ctx, c.Backend, c.SQLitePath, c.Postgres, "sahara-regional-review", init, readOnly)
}

// The independently configured review and activity authorities share the
// same private SQLite and dedicated loopback PostgreSQL connection contract.
// Each caller validates its own identity and distinct namespace first.
func connectRegionalAuthority(ctx context.Context, backend Backend, sqlitePath string, postgres *ReviewPostgres, application string, init, readOnly bool) (*sql.DB, error) {
	var db *sql.DB
	if backend == SQLite {
		if init && privatefile.EnsureStateDatabase(sqlitePath) != nil {
			return nil, ErrReviewAuthority
		}
		if _, err := privatefile.StatRegular(sqlitePath); err != nil {
			return nil, ErrReviewAuthority
		}
		for _, suffix := range []string{"-wal", "-shm", "-journal"} {
			if _, err := privatefile.StatRegular(sqlitePath + suffix); err != nil && !errors.Is(err, os.ErrNotExist) {
				return nil, ErrReviewAuthority
			}
		}
		q := url.Values{"mode": {"rw"}, "_pragma": {"busy_timeout(3000)", "trusted_schema(OFF)", "foreign_keys(ON)", "synchronous(FULL)"}, "_txlock": {"immediate"}}
		if readOnly {
			q.Set("mode", "ro")
			q.Del("_txlock")
			q.Add("_pragma", "query_only(ON)")
		}
		dsn, err := sqliteutil.DSN(sqlitePath, q)
		if err != nil {
			return nil, ErrReviewAuthority
		}
		db, err = sql.Open("sqlite", dsn)
		if err != nil {
			return nil, ErrReviewAuthority
		}
	} else {
		p := postgres
		cfg, err := pgx.ParseConfig("host=127.0.0.1 user=sahara_review dbname=postgres sslmode=disable connect_timeout=3")
		if err != nil {
			return nil, ErrReviewAuthority
		}
		cfg.Host, cfg.Port, cfg.Database, cfg.User, cfg.Password = "127.0.0.1", p.Port, p.Database, p.User, p.Password
		cfg.Fallbacks, cfg.TLSConfig = nil, nil
		cfg.RuntimeParams = map[string]string{"search_path": p.Schema, "synchronous_commit": "on", "application_name": application}
		db = stdlib.OpenDB(*cfg)
		var database, user, schema string
		if err := db.QueryRowContext(ctx, `SELECT current_database(),current_user,current_schema()`).Scan(&database, &user, &schema); err != nil || database != p.Database || user != p.User || schema != p.Schema {
			db.Close()
			return nil, ErrReviewAuthority
		}
	}
	db.SetMaxOpenConns(1)
	return db, nil
}

func (c ReviewConfig) trust(id string) (TakeoverTrust, error) {
	var trust TakeoverTrust
	if !validID(id) || readReviewDocument(filepath.Join(c.TrustDir, id+".json"), &trust) != nil || trust.ReviewID != id {
		return TakeoverTrust{}, ErrReviewDenied
	}
	return trust, nil
}
