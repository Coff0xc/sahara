// Package serviceaccount manages local, individually revocable read-only
// integrations, separate from the control database and its rollback history.
package serviceaccount

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/Coff0xc/sahara/internal/privatefile"
)

const (
	Monitor     = "monitor"
	SIEM        = "siem"
	prefix      = "sa1."
	maxLifetime = 365 * 24 * time.Hour
)

var accountID = regexp.MustCompile("^[a-z][a-z0-9-]{0,31}$")
var errInvalid = errors.New("invalid, untrusted or unavailable service account")

type Account struct {
	ID      string `json:"id"`
	Role    string `json:"role"`
	Issued  int64  `json:"issued_at"`
	Expires int64  `json:"expires_at"`
	Status  string `json:"status"`
}

type record struct {
	Account
	Digest string `json:"digest"`
	MAC    string `json:"mac"`
}

type Registry struct {
	StateDir string
	AuditKey string
}

func (r Registry) directory() string     { return filepath.Join(r.StateDir, "service-accounts") }
func (r Registry) path(id string) string { return filepath.Join(r.directory(), "account-"+id+".json") }
func roleValid(role string) bool         { return role == Monitor || role == SIEM }

func (r Registry) signature(rec record) string {
	mac := hmac.New(sha256.New, []byte(r.AuditKey))
	fmt.Fprintf(mac, "sahara-service-account-v1/%s/%s/%d/%d/%s", rec.ID, rec.Role, rec.Issued, rec.Expires, rec.Digest)
	return hex.EncodeToString(mac.Sum(nil))
}

func tokenDigest(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

// Issue writes the client token once, outside the registry. No raw token
// is returned, logged, or persisted by the control service.
func (r Registry) Issue(id, role, output string, lifetime time.Duration, now time.Time) (Account, error) {
	if !accountID.MatchString(id) || !roleValid(role) || output == "" || len(r.AuditKey) < 32 || lifetime < time.Minute || lifetime > maxLifetime {
		return Account{}, errors.New("require a lowercase account ID (1-32 characters), monitor or siem role, new token file and lifetime from 1 minute to 365 days")
	}
	if err := privatefile.CheckDirectory(r.StateDir); err != nil {
		return Account{}, err
	}
	if err := privatefile.MkdirAll(r.directory()); err != nil {
		return Account{}, err
	}
	if err := privatefile.CheckDirectory(r.directory()); err != nil {
		return Account{}, err
	}
	parent, err := os.Stat(filepath.Dir(output))
	registry, statErr := os.Stat(r.directory())
	if err != nil || statErr != nil || os.SameFile(parent, registry) {
		return Account{}, errors.New("choose a token file under an existing directory outside the account registry")
	}
	for _, path := range []string{r.path(id), r.path(id) + ".revoked"} {
		if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
			return Account{}, errors.New("service account ID unavailable, use a new ID for rotation")
		}
	}
	token := prefix + id + "." + rand.Text() + rand.Text()
	rec := record{Account: Account{ID: id, Role: role, Issued: now.Unix(), Expires: now.Add(lifetime).Unix(), Status: "active"}, Digest: tokenDigest(token)}
	rec.MAC = r.signature(rec)
	data, err := json.Marshal(rec)
	if err != nil {
		return Account{}, err
	}
	if err := privatefile.WriteExclusive(output, []byte(token+"\n")); err != nil {
		return Account{}, err
	}
	if err := privatefile.WriteExclusive(r.path(id), data); err != nil {
		return Account{}, errors.Join(err, os.Remove(output))
	}
	return rec.Account, nil
}

func (r Registry) load(id string, now time.Time) (record, error) {
	if !accountID.MatchString(id) || len(r.AuditKey) < 32 || privatefile.CheckDirectory(r.StateDir) != nil || privatefile.CheckDirectory(r.directory()) != nil {
		return record{}, errInvalid
	}
	path := r.path(id)
	info, err := privatefile.StatRegular(path)
	if err != nil || info.Size() > 2048 {
		return record{}, errInvalid
	}
	f, err := os.Open(path)
	if err != nil {
		return record{}, errInvalid
	}
	defer f.Close()
	if opened, err := f.Stat(); err != nil || !os.SameFile(info, opened) {
		return record{}, errInvalid
	}
	raw, err := io.ReadAll(io.LimitReader(f, 2049))
	var rec record
	if err != nil || len(raw) > 2048 || json.Unmarshal(raw, &rec) != nil || rec.ID != id || !roleValid(rec.Role) || !hmac.Equal([]byte(rec.MAC), []byte(r.signature(rec))) {
		return record{}, errInvalid
	}
	rec.Status = "active"
	switch _, err := os.Lstat(path + ".revoked"); {
	case err == nil:
		rec.Status = "revoked"
	case !errors.Is(err, os.ErrNotExist):
		return record{}, errInvalid
	case now.Unix() < rec.Issued:
		rec.Status = "not_yet_valid"
	case now.Unix() >= rec.Expires:
		rec.Status = "expired"
	}
	return rec, nil
}

func (r Registry) Authenticate(token, role string, now time.Time) (Account, bool) {
	raw, ok := strings.CutPrefix(token, prefix)
	id, _, found := strings.Cut(raw, ".")
	if !ok || !found || len(token) > 128 || !roleValid(role) {
		return Account{}, false
	}
	rec, err := r.load(id, now)
	if err != nil || rec.Status != "active" || rec.Role != role || !hmac.Equal([]byte(rec.Digest), []byte(tokenDigest(token))) {
		return Account{}, false
	}
	return rec.Account, true
}

func (r Registry) Revoke(id string, now time.Time) (Account, error) {
	rec, err := r.load(id, now)
	if err != nil {
		return Account{}, err
	}
	// A marker is monotonic. Restoring only a control.db cannot undo it.
	if err := privatefile.WriteExclusive(r.path(id)+".revoked", []byte(now.UTC().Format(time.RFC3339Nano)+"\n")); err != nil && !errors.Is(err, os.ErrExist) {
		return Account{}, err
	}
	rec.Status = "revoked"
	return rec.Account, nil
}

func (r Registry) List(now time.Time) ([]Account, error) {
	result := []Account{}
	if err := privatefile.CheckDirectory(r.directory()); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return result, nil
		}
		return nil, err
	}
	entries, err := os.ReadDir(r.directory())
	if err != nil {
		return nil, err
	}
	for _, entry := range entries {
		name := entry.Name()
		if !strings.HasPrefix(name, "account-") || !strings.HasSuffix(name, ".json") {
			continue
		}
		rec, err := r.load(strings.TrimSuffix(strings.TrimPrefix(name, "account-"), ".json"), now)
		if err != nil {
			return nil, err
		}
		result = append(result, rec.Account)
	}
	return result, nil
}
