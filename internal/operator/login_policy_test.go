package operator

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/privatefile"
)

func TestOrganizationAdministratorGrant(t *testing.T) {
	ctx := t.Context()
	root, err := privatefile.MkdirTemp(t.TempDir(), "staff-")
	if err != nil {
		t.Fatal("fixture directory")
	}
	r := Registry{StateDir: root, AuditKey: strings.Repeat("test", 12)}
	now := time.Now().UTC().Truncate(time.Second)
	local := Mutation{Action: "create", ID: "local", Role: Administrator, Lifetime: time.Hour,
		Output: filepath.Join(root, "local.token"), Password: []byte("synthetic local credentials")}
	if _, err := r.Apply(ctx, local, now); err == nil {
		t.Fatal("administrator must be an OIDC grant")
	}
	var sessions Sessions
	if _, _, err := sessions.Start(Account{ID: "local", Role: Administrator, Revision: 1, Issued: now.Unix(),
		Expires: now.Add(time.Hour).Unix(), Status: "active"}, now); !errors.Is(err, ErrInvalid) {
		t.Fatal("an administrator received a local session")
	}
	a, err := r.Apply(ctx, Mutation{ID: "duty", Role: Administrator, Action: "enroll", Lifetime: time.Hour,
		Identity: Identity{Issuer: "https://idp.example.invalid", ClientID: "test", Subject: "synthetic-subject"}}, now)
	if err != nil {
		t.Fatal("OIDC grant")
	}
	first, second := [32]byte{1}, [32]byte{2}
	binding, err := r.LoginBinding(ctx, a, first, now)
	if err != nil || binding == "" {
		t.Fatal("no binding")
	}
	if changed, err := r.LoginBinding(ctx, a, second, now); err != nil || binding == changed {
		t.Fatal("grant transferred to a different provider")
	}
	for _, at := range []time.Time{now.Add(-time.Second), now.Add(time.Hour)} {
		if grants, err := r.ActiveLogins(ctx, first, at); err != nil || len(grants) != 0 {
			t.Fatal("inactive administrator counted")
		}
		if _, err := r.LoginBinding(ctx, a, first, at); !errors.Is(err, ErrInvalid) {
			t.Fatal("inactive grant binding accepted")
		}
	}
	b, err := r.Apply(ctx, Mutation{ID: a.ID, Revision: 1, Action: "renew", Lifetime: time.Hour}, now)
	if err != nil {
		t.Fatal("renew")
	}
	if changed, err := r.LoginBinding(ctx, b, first, now); err != nil || binding == changed {
		t.Fatal("renewal retained the old proof")
	}
	if _, err := r.LoginBinding(ctx, a, first, now); !errors.Is(err, ErrInvalid) {
		t.Fatal("superseded grant accepted")
	}
}
