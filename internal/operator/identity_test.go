package operator

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestOIDCEnrollmentLifecycle(t *testing.T) {
	r, local, now := newRegistry(t)
	ctx := t.Context()
	id := Identity{"https://login.example.invalid/tenant", "client-one", "opaque-subject-test-44"}
	m := Mutation{Action: "enroll", Role: Auditor, ID: "sso-auditor", Identity: id, Lifetime: 2 * time.Hour}
	a, err := r.Apply(ctx, m, now)
	if err != nil || a.Login != OIDC || a.Revision != 1 {
		t.Fatal("enrollment", err)
	}
	blob, err := os.ReadFile(filepath.Join(r.StateDir, "operators.db"))
	if err != nil || bytes.Contains(blob, []byte(id.Subject)) || bytes.Contains(blob, []byte(id.Issuer)) {
		t.Fatal("plaintext identity in registry", err)
	}
	if _, err := r.FederatedAccount(ctx, id, now); err != nil {
		t.Fatal(err)
	}
	m.ID = "second-staff"
	if _, err := r.Apply(ctx, m, now); !errors.Is(err, ErrConflict) {
		t.Fatal("subject already used", err)
	}
	for _, other := range []Identity{
		{id.Issuer, id.ClientID, id.Subject + "2"}, {id.Issuer, id.ClientID + "2", id.Subject},
		{id.Issuer + "/other", id.ClientID, id.Subject}, {id.Issuer, id.ClientID, ""}, {id.Issuer, id.ClientID, "line\nbreak"},
	} {
		if _, err := r.FederatedAccount(ctx, other, now); !errors.Is(err, ErrInvalid) {
			t.Fatal("identity mismatch", err)
		}
	}
	local.ID, local.Action, local.Role, local.Revision = a.ID, "rotate", "", 1
	if _, err := r.Apply(ctx, local, now); !errors.Is(err, ErrConflict) {
		t.Fatal("local login rotation for SSO", err)
	}
	if _, err := os.Stat(local.Output); !os.IsNotExist(err) {
		t.Fatal("issued local key")
	}
	var sessions Sessions
	if _, _, err := sessions.Start(a, now); err == nil {
		t.Fatal("wrong login type")
	}
	sess, key, err := sessions.StartOIDC(a, now, now.Add(5*time.Minute))
	if err != nil || !sess.End.Equal(now.Add(5*time.Minute)) {
		t.Fatal(err, sess.End)
	}
	if _, err := sessions.Verify(ctx, r, key, now.Add(5*time.Minute)); err == nil {
		t.Fatal("assertion expired")
	}
	sess, key, err = sessions.StartOIDC(a, now, now.Add(2*time.Hour))
	if err != nil || !sess.End.Equal(now.Add(15*time.Minute)) {
		t.Fatal(err, sess.End)
	}
	for i, action := range []string{"suspend", "resume", "renew", "role", "revoke"} {
		command := Mutation{ID: a.ID, Action: action, Revision: i + 1}
		if action == "renew" {
			command.Lifetime = time.Hour
		}
		if action == "role" {
			command.Role = Analyst
		}
		if _, err = r.Apply(ctx, command, now); err != nil {
			t.Fatal(action, err)
		}
		if _, err := sessions.Verify(ctx, r, key, now); err == nil {
			t.Fatal("old session accepted")
		}
		_, err := r.FederatedAccount(ctx, id, now)
		active := action != "suspend" && action != "revoke"
		if (err == nil) != active {
			t.Fatal(action, err)
		}
	}
	if _, err := r.Apply(ctx, m, now); !errors.Is(err, ErrConflict) {
		t.Fatal("reused revoked subject", err)
	}
	h, err := r.History(ctx, a.ID)
	data, _ := json.Marshal(h)
	if err != nil || len(h) != 6 || bytes.Contains(data, []byte(id.Subject)) || bytes.Contains(data, []byte("digest")) {
		t.Fatal("SSO history", err)
	}
}
