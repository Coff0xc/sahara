package staffsso

import (
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/operator"
)

const validSSO = `{"origin":"https://console.example.invalid","issuer":"https://identity.example.invalid/realm","client_id":"sahara-fixture","client_secret":"synthetic-test-only-value","authorization_endpoint":"https://identity.example.invalid/authorize","token_endpoint":"https://identity.example.invalid/token","jwks_uri":"https://identity.example.invalid/keys"}`

func TestOIDCStrictSettings(t *testing.T) {
	s, err := parse([]byte(validSSO))
	if err != nil || !s.amr {
		t.Fatal("missing default MFA", err)
	}
	configured := strings.TrimSuffix(validSSO, "}") + `,"require_amr_mfa":false,"required_acr":"urn:example:staff"}`
	if s, err = parse([]byte(configured)); err != nil || s.amr || s.acr != "urn:example:staff" {
		t.Fatal("ACR policy", err)
	}
	for _, text := range []string{
		validSSO + "{}",
		strings.TrimSuffix(validSSO, "}") + `,"client_id":"two"}`,
		strings.TrimSuffix(validSSO, "}") + `,"require_amr_mfa":false}`,
		strings.TrimSuffix(validSSO, "}") + `,"unknown":true}`,
		strings.Replace(validSSO, "identity.example.invalid/token", "other.invalid/token", 1),
		strings.Replace(validSSO, "/keys", "/token", 1),
		strings.Replace(validSSO, "/authorize", "/authorize?redirect=bad", 1),
		strings.Replace(validSSO, "https://console", "http://console", 1),
		strings.Replace(validSSO, "console.example.invalid", "identity.example.invalid:8443", 1),
		strings.Replace(validSSO, "https://console", "https://test@console", 1),
		strings.Replace(validSSO, "https://console", "https://console.example.invalid/auth", 1),
		strings.Replace(validSSO, "/token", "/../token", 1),
		strings.Replace(validSSO, "/keys", "/keys#", 1),
		strings.Replace(validSSO, `"client_secret"`, `"CLIENT_SECRET"`, 1),
		strings.Replace(validSSO, "synthetic-test-only-value", "", 1),
	} {
		if _, err := parse([]byte(text)); !errors.Is(err, ErrSettings) {
			t.Error("unexpected settings accepted")
		}
	}
}

func TestOIDCFlowLifetimeAndBounds(t *testing.T) {
	s, err := parse([]byte(validSSO))
	if err != nil {
		t.Fatal(err)
	}
	c := New(s)
	now := time.Now()
	a := operator.Account{Login: operator.OIDC}
	for range maxFlows {
		if _, _, err := c.Begin(now); err != nil {
			t.Fatal(err)
		}
		if _, err := c.Ticket(a, now.Add(time.Hour), now); err != nil {
			t.Fatal(err)
		}
	}
	if _, _, err := c.Begin(now); err != ErrCapacity {
		t.Fatal("unbounded flow", err)
	}
	if _, err := c.Ticket(a, now.Add(time.Hour), now); err != ErrCapacity {
		t.Fatal("unbounded tickets", err)
	}
	raw, err := c.Ticket(a, now.Add(time.Hour), now.Add(ExchangeWindow))
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := c.Redeem(raw, now.Add(2*ExchangeWindow)); err != ErrFlow {
		t.Fatal("expired ticket", err)
	}
	now = now.Add(LoginWindow)
	if _, _, err := c.Begin(now); err != nil {
		t.Fatal(err)
	}
	raw, err = c.Ticket(a, now.Add(time.Hour), now)
	if err != nil {
		t.Fatal(err)
	}
	var successes atomic.Int32
	var wg sync.WaitGroup
	for range 12 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, _, err := c.Redeem(raw, now); err == nil {
				successes.Add(1)
			}
		}()
	}
	wg.Wait()
	if successes.Load() != 1 {
		t.Fatal("one-time exchange", successes.Load())
	}
}
