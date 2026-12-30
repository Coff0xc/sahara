package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"

	"github.com/Coff0xc/sahara/internal/enterprise"
)

const sharedTenantAction = "control_tenant_bound"

// CheckSharedTenantBinding also runs at the ordinary single-site startup.
// Once an isolated database belongs to a tenant, changing or omitting its
// configured home cannot move its existing records to another tenant.
func (s *Store) CheckSharedTenantBinding(ctx context.Context, home string) error {
	return s.Read(ctx, func(tx *sql.Tx) error {
		_, err := s.sharedTenantBinding(ctx, tx, home)
		return err
	})
}

// BindSharedTenant fixes the configured home in the site's existing signed
// audit authority. It is an idempotent local operation, never an API input.
func (s *Store) BindSharedTenant(ctx context.Context, binding enterprise.Binding) error {
	return s.Write(ctx, func(tx *sql.Tx) error {
		present, err := s.sharedTenantBinding(ctx, tx, binding.Key())
		if err != nil || present {
			return err
		}
		if err := requireEnterpriseHome(ctx, tx, binding, true); err != nil {
			return err
		}
		valid, err := s.VerifyAuditTransaction(ctx, tx)
		if err != nil {
			return err
		}
		if !valid {
			return enterprise.ErrScope
		}
		return s.Audit(ctx, tx, sharedTenantAction, map[string]any{"binding": binding.Key()})
	})
}

func (s *Store) sharedTenantBinding(ctx context.Context, tx *sql.Tx, home string) (bool, error) {
	var detail string
	err := tx.QueryRowContext(ctx, `SELECT detail FROM audit WHERE action=? ORDER BY id DESC LIMIT 1`, sharedTenantAction).Scan(&detail)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	var prior struct {
		Binding string `json:"binding"`
	}
	binding, err := enterprise.ParseBinding(home)
	if err != nil || json.Unmarshal([]byte(detail), &prior) != nil || prior.Binding != binding.Key() {
		return true, enterprise.ErrScope
	}
	var count int
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM audit WHERE action=?`, sharedTenantAction).Scan(&count); err != nil {
		return true, err
	}
	if count != 1 {
		return true, enterprise.ErrScope
	}
	valid, err := s.VerifyAuditTransaction(ctx, tx)
	if err != nil {
		return true, err
	}
	if !valid {
		return true, enterprise.ErrScope
	}
	return true, requireEnterpriseHome(ctx, tx, binding, true)
}
