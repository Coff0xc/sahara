package enterprise

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/Coff0xc/sahara/internal/operator"
	"github.com/Coff0xc/sahara/internal/privatefile"
)

const PolicyFormat = "sahara-site-policy-v1"

var ErrPolicy = errors.New("enterprise policy unavailable or permission denied")

// Permission is a pair. A grant on summary data never permits the same action
// on the inventory or on original evidence. No role implies another role.
type Permission struct {
	Action string `json:"action"`
	Class  string `json:"data_class"`
}

type SiteGrant struct {
	Operator    string       `json:"operator_id"`
	Revision    int          `json:"account_revision"`
	Role        string       `json:"role"`
	Level       string       `json:"level"`
	Permissions []Permission `json:"permissions"`
}

type SitePolicy struct {
	Format   string      `json:"format"`
	Binding  Binding     `json:"binding"`
	Revision int         `json:"revision"`
	From     time.Time   `json:"valid_from"`
	Until    time.Time   `json:"expires_at"`
	Grants   []SiteGrant `json:"grants"`
}

func (g SiteGrant) accepts(p Permission) bool {
	if !operator.ValidRole(g.Role) || (g.Level != "headquarters" && g.Level != "region" && g.Level != "site") {
		return false
	}
	switch p {
	case Permission{"read", "summary"}, Permission{"export", "summary"}, Permission{"overview", "summary"}:
		return true
	case Permission{"handoff", "cases"}:
		return g.Level == "region" && g.Role == operator.Administrator
	case Permission{"read", "inventory"}:
		return g.Level == "site" && g.Role == operator.Administrator
	case Permission{"assign", "inventory"}:
		return g.Level == "site" && g.Role == operator.Administrator
	case Permission{"plan", "inventory"}:
		return g.Level == "site" && g.Role == operator.Administrator
	case Permission{"investigate", "observations"}:
		return g.Level == "site" && g.Role == operator.Analyst
	case Permission{"request", "evidence"}, Permission{"read", "original"}:
		return g.Level == "site" && g.Role == operator.Evidence
	case Permission{"review", "evidence"}, Permission{"hold", "evidence"}, Permission{"review", "placement"}, Permission{"review", "recovery"}:
		return g.Level == "region" && g.Role == operator.Approver
	case Permission{"publish", "scenario"}, Permission{"publish", "placement"}:
		return g.Level == "site" && g.Role == operator.Publisher
	}
	return false
}

// Only use the local operator trust boundary. This document is never accepted
// via a client request. Fail closed on an absent, oversized or replaced file.
func LoadSitePolicy(path string) (SitePolicy, error) {
	var zero SitePolicy
	if !filepath.IsAbs(path) || privatefile.CheckDirectory(filepath.Dir(path)) != nil {
		return zero, ErrPolicy
	}
	info, err := privatefile.StatRegular(path)
	if err != nil || info.Size() > 1<<20 {
		return zero, ErrPolicy
	}
	f, err := os.Open(path)
	if err != nil {
		return zero, ErrPolicy
	}
	defer f.Close()
	opened, err := f.Stat()
	if err != nil || !os.SameFile(info, opened) {
		return zero, ErrPolicy
	}
	raw, err := io.ReadAll(io.LimitReader(f, (1<<20)+1))
	if err != nil || int64(len(raw)) != info.Size() {
		return zero, ErrPolicy
	}
	current, err := privatefile.StatRegular(path)
	if err != nil || !os.SameFile(opened, current) {
		return zero, ErrPolicy
	}
	var p SitePolicy
	if Decode(bytes.NewReader(raw), &p) != nil || !exactPolicyKeys(raw) {
		return zero, ErrPolicy
	}
	return p, nil
}

// encoding/json also accepts case-insensitive aliases. Require the canonical
// lower-case field names, so a differently cased key cannot override a grant.
func exactPolicyKeys(raw []byte) bool {
	var v any
	if json.Unmarshal(raw, &v) != nil {
		return false
	}
	var check func(any) bool
	check = func(item any) bool {
		switch t := item.(type) {
		case map[string]any:
			for k, value := range t {
				if strings.ToLower(k) != k || !check(value) {
					return false
				}
			}
		case []any:
			for _, value := range t {
				if !check(value) {
					return false
				}
			}
		}
		return true
	}
	return check(v)
}

// Authorize requires a currently authenticated account and an independently
// resolved home site. The resulting digest binds all pending work to this
// exact grant set, even if a replacement file reuses the policy revision.
func (p SitePolicy) Authorize(b Binding, account operator.Account, want Permission, now time.Time) (string, error) {
	parsed, err := ParseBinding(b.Key())
	if err != nil || parsed != b || p.Binding != b || p.Format != PolicyFormat || p.Revision < 1 || p.From.IsZero() || now.Before(p.From) || !now.Before(p.Until) || len(p.Grants) > operator.MaxUsers || account.At(now).Status != "active" {
		return "", ErrPolicy
	}
	seen := map[string]bool{}
	allowed := false
	for _, g := range p.Grants {
		if !validID(g.Operator) || len(g.Operator) > 32 || strings.Contains(g.Operator, "_") || g.Revision < 1 || seen[g.Operator] || len(g.Permissions) == 0 || len(g.Permissions) > 16 {
			return "", ErrPolicy
		}
		seen[g.Operator] = true
		for i, permission := range g.Permissions {
			if !g.accepts(permission) || slices.Contains(g.Permissions[:i], permission) {
				return "", ErrPolicy
			}
			if g.Operator == account.ID && g.Role == account.Role && g.Revision == account.Revision && permission == want {
				allowed = true
			}
		}
	}
	if !allowed {
		return "", ErrPolicy
	}
	// time.Parse permits some offsets that RFC3339 serialization rejects.
	// Validate those before hashing the typed grant for delayed work.
	if _, err := p.From.MarshalJSON(); err != nil {
		return "", ErrPolicy
	}
	if _, err := p.Until.MarshalJSON(); err != nil {
		return "", ErrPolicy
	}
	return digest(p), nil
}
