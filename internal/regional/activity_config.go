package regional

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"strings"

	"github.com/Coff0xc/sahara/internal/privatefile"
)

type ActivityConfig struct {
	ActivityIdentity
	SQLitePath string          `json:"sqlite_path,omitempty"`
	Postgres   *ReviewPostgres `json:"postgres,omitempty"`
}

func (c ActivityConfig) valid() bool {
	if !c.ActivityIdentity.Valid() {
		return false
	}
	if Backend(c.Backend) == SQLite {
		return c.Postgres == nil && reviewLocalPath(c.SQLitePath) && privatefile.CheckDirectory(filepath.Dir(c.SQLitePath)) == nil
	}
	p := c.Postgres
	return c.SQLitePath == "" && p != nil && p.Port >= 1024 && len(p.Password) >= 20 && reviewPGName.MatchString(p.Database) && reviewPGName.MatchString(p.User) &&
		reviewPGName.MatchString(p.Schema) && strings.HasPrefix(p.Schema, "sahara_activity_")
}

func LoadActivityConfig(path string) (ActivityConfig, error) {
	var c ActivityConfig
	if readReviewDocument(path, &c) != nil || !c.valid() {
		return ActivityConfig{}, ErrActivityAuthority
	}
	return c, nil
}

func (c ActivityConfig) connect(ctx context.Context, init, read bool) (*sql.DB, error) {
	if !c.valid() {
		return nil, ErrActivityAuthority
	}
	db, err := connectRegionalAuthority(ctx, Backend(c.Backend), c.SQLitePath, c.Postgres, "sahara-regional-activity", init, read)
	if err != nil {
		return nil, ErrActivityAuthority
	}
	return db, nil
}

// OpenConfiguredActivityAuthority is the production open path. It validates
// the explicit local destination, opens its private connections, and refuses
// uninitialized, differently bound or inconsistent historical state.
func OpenConfiguredActivityAuthority(ctx context.Context, c ActivityConfig, key []byte, initialize bool) (*ActivityAuthority, error) {
	if len(key) < 32 || !c.valid() {
		return nil, ErrActivityAuthority
	}
	db, err := c.connect(ctx, initialize, false)
	if err != nil {
		return nil, err
	}
	reader := db
	if Backend(c.Backend) == SQLite {
		reader, err = c.connect(ctx, false, true)
		if err != nil {
			db.Close()
			return nil, err
		}
	}
	a, err := openActivityAuthority(ctx, db, reader, c.ActivityIdentity, key, initialize)
	if err != nil {
		if reader != db {
			_ = reader.Close()
		}
		_ = db.Close()
		return nil, err
	}
	return a, nil
}

func (a *ActivityAuthority) Close() error {
	if a.reader != a.db {
		return errors.Join(a.reader.Close(), a.db.Close())
	}
	return a.db.Close()
}

// VerifyConfiguredActivityAuthority never opens a write or initialization
// path. Prefixes are independently retained local control confirmations.
func VerifyConfiguredActivityAuthority(ctx context.Context, c ActivityConfig, key []byte, prefixes ...ActivityCheckpoint) (ActivityAuthorityStatus, error) {
	if len(key) < 32 {
		return ActivityAuthorityStatus{}, ErrActivityAuthority
	}
	db, err := c.connect(ctx, false, true)
	if err != nil {
		return ActivityAuthorityStatus{}, err
	}
	defer db.Close()
	a := ActivityAuthority{identity: c.ActivityIdentity, reader: db, key: append([]byte(nil), key...)}
	return a.Status(ctx, prefixes...)
}
