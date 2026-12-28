package operator

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	IdleLifetime = 30 * time.Minute
	Lifetime     = 8 * time.Hour
	MaxSessions  = 128
	perAccount   = 4
)

// Only the caller receives the clear session secret, once. Reference is
// an independent, non-authorizing identifier suitable for audit records.
type Session struct {
	Account   Account   `json:"account"`
	Reference string    `json:"reference"`
	Started   time.Time `json:"started_at"`
	Seen      time.Time `json:"last_used_at"`
	End       time.Time `json:"expires_at"`
}
type Sessions struct {
	mu    sync.Mutex
	items map[[32]byte]Session
}

func (s Session) expired(now time.Time) bool {
	return now.Before(s.Started) || !now.Before(s.End) || !now.Before(s.Seen.Add(IdleLifetime))
}

func (s *Sessions) Start(a Account, now time.Time) (Session, string, error) {
	if a.Login != "" || a.Role == Administrator {
		return Session{}, "", ErrInvalid
	}
	return s.start(a, now, now.Add(Lifetime))
}

// Federated sessions cannot outlive the signed assertion, the local grant or
// the short reauthentication interval. No provider refresh tokens are stored.
func (s *Sessions) StartOIDC(a Account, now, until time.Time) (Session, string, error) {
	if a.Login != OIDC || !until.After(now) {
		return Session{}, "", ErrInvalid
	}
	if max := now.Add(15 * time.Minute); until.After(max) {
		until = max
	}
	return s.start(a, now, until)
}

func (s *Sessions) start(a Account, now, end time.Time) (Session, string, error) {
	if a.At(now).Status != "active" || !ValidRole(a.Role) || a.Revision < 1 {
		return Session{}, "", ErrInvalid
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.items == nil {
		s.items = make(map[[32]byte]Session)
	}
	count := 0
	var oldest [32]byte
	var seen time.Time
	for digest, item := range s.items {
		if (!now.Before(item.Started) && item.expired(now)) || (item.Account.ID == a.ID && item.Account.Revision < a.Revision) {
			delete(s.items, digest)
			continue
		}
		if item.Account.ID == a.ID {
			if item.Account.Revision > a.Revision {
				return Session{}, "", ErrInvalid
			}
			count++
			if seen.IsZero() || item.Seen.Before(seen) {
				oldest, seen = digest, item.Seen
			}
		}
	}
	if count >= perAccount {
		delete(s.items, oldest)
	}
	if len(s.items) >= MaxSessions {
		return Session{}, "", ErrLimit
	}
	if expiry := time.Unix(a.Expires, 0); expiry.Before(end) {
		end = expiry
	}
	item := Session{Account: a, Reference: rand.Text(), Started: now, Seen: now, End: end}
	key := "os1." + rand.Text() + rand.Text()
	s.items[sha256.Sum256([]byte(key))] = item
	return item, key, nil
}

func IsSession(key string) bool { return len(key) <= 128 && strings.HasPrefix(key, "os1.") }

func (s *Sessions) Verify(ctx context.Context, r Registry, key string, now time.Time) (Session, error) {
	if !IsSession(key) {
		return Session{}, ErrInvalid
	}
	digest := sha256.Sum256([]byte(key))
	s.mu.Lock()
	item, ok := s.items[digest]
	if !ok || item.expired(now) {
		delete(s.items, digest)
		s.mu.Unlock()
		return Session{}, ErrInvalid
	}
	s.mu.Unlock()
	if err := r.Current(ctx, item.Account, now); err != nil {
		if errors.Is(err, ErrInvalid) {
			s.End(key)
		}
		return Session{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	// Logout during the registry read must never resurrect a session.
	current, ok := s.items[digest]
	if !ok || current.Reference != item.Reference {
		return Session{}, ErrInvalid
	}
	if now.After(current.Seen) {
		current.Seen = now
	}
	s.items[digest] = current
	return current, nil
}

// End works even when the registry or the audit store is unavailable.
func (s *Sessions) End(key string) (Session, bool) {
	digest := sha256.Sum256([]byte(key))
	s.mu.Lock()
	defer s.mu.Unlock()
	item, ok := s.items[digest]
	delete(s.items, digest)
	return item, ok
}

// Active snapshots only the exact current grant. A request holding an older
// grant must not affect sessions issued after an account transition.
func (s *Sessions) Active(a Account, now time.Time) []Session {
	items := make([]Session, 0, perAccount)
	if a.At(now).Status != "active" {
		return items
	}
	s.mu.Lock()
	for digest, item := range s.items {
		if now.Before(item.Started) {
			continue // A different request may have started it after this snapshot.
		}
		if item.expired(now) {
			delete(s.items, digest)
		} else if item.Account == a {
			items = append(items, item)
		}
	}
	s.mu.Unlock()
	sort.Slice(items, func(i, j int) bool {
		if items[i].Started.Equal(items[j].Started) {
			return items[i].Reference < items[j].Reference
		}
		return items[i].Started.After(items[j].Started)
	})
	return items
}

// EndReferences affects only the references previously displayed and audited.
// There is no registry or audit I/O under the session mutex.
func (s *Sessions) EndReferences(a Account, references []string, keep string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	count := 0
	for k, item := range s.items {
		if item.Account != a || item.Reference == keep {
			continue
		}
		for _, ref := range references {
			if item.Reference == ref {
				delete(s.items, k)
				count++
				break
			}
		}
	}
	return count
}
