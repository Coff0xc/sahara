package store

import (
	"context"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/Coff0xc/sahara/internal/casework"
	"github.com/Coff0xc/sahara/internal/config"
	"github.com/Coff0xc/sahara/internal/enterprise"
)

const maxNodeLabelRevisions = 4096
const standaloneNodeLabelScope = "standalone"

var ErrNodeLabelAuthority = errors.New("node label does not match signed history")

type NodeLabelState struct {
	Node       string `json:"node_id"`
	Label      string `json:"label"`
	Generation int    `json:"registration_generation"`
	Revision   int    `json:"label_revision"`
	Revoked    bool   `json:"revoked"`
}

type NodeLabelMutation struct {
	RequestID          string `json:"request_id"`
	ExpectedGeneration int    `json:"expected_generation"`
	ExpectedRevision   int    `json:"expected_label_revision"`
	ExpectedLabel      string `json:"expected_label"`
	Label              string `json:"label"`
}

func validNodeLabel(label string) bool {
	return label != "" && len(label) <= 64 && utf8.ValidString(label) && strings.TrimSpace(label) == label && strings.IndexFunc(label, unicode.IsControl) < 0
}

func (m NodeLabelMutation) Valid() bool {
	return casework.ValidID(m.RequestID) && m.ExpectedGeneration > 0 && m.ExpectedRevision >= 0 && m.ExpectedRevision <= maxNodeLabelRevisions && len(m.ExpectedLabel) > 0 && len(m.ExpectedLabel) <= 64 && utf8.ValidString(m.ExpectedLabel) && validNodeLabel(m.Label) && m.ExpectedLabel != m.Label
}

type NodeLabelChange struct {
	Node             string `json:"node_id"`
	RequestID        string `json:"request_id"`
	Scope            string `json:"scope"`
	Generation       int    `json:"registration_generation"`
	Revision         int    `json:"label_revision"`
	Before           string `json:"previous_label"`
	Label            string `json:"label"`
	ManagerID        string `json:"manager_id"`
	ManagerRevision  int    `json:"manager_revision"`
	ManagerReference string `json:"manager_reference"`
	PolicyDigest     string `json:"policy_digest,omitempty"`
}

type NodeLabelDetails struct {
	Current NodeLabelState    `json:"current"`
	History []NodeLabelChange `json:"history"`
}

type NodeLabelOutcome struct {
	Current  NodeLabelState  `json:"current"`
	Change   NodeLabelChange `json:"change"`
	Replayed bool            `json:"replayed"`
}

func nodeLabelScope(ctx context.Context, tx *sql.Tx, home *enterprise.Binding) (string, error) {
	if home != nil {
		if err := requireEnterpriseHome(ctx, tx, *home, false); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return "", enterprise.ErrScope
			}
			return "", err
		}
		return home.Key(), nil
	}
	var bound bool
	if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM sqlite_schema WHERE type='table' AND name='enterprise_inventory')").Scan(&bound); err != nil {
		return "", err
	}
	if bound {
		var committed bool
		if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM enterprise_inventory)").Scan(&committed); err != nil {
			return "", err
		}
		if committed {
			return "", enterprise.ErrScope
		}
	}
	var historic bool
	if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM audit WHERE action IN ('enterprise_inventory_updated','enterprise_inventory_confirmed'))").Scan(&historic); err != nil {
		return "", err
	}
	if historic {
		return "", enterprise.ErrScope
	}
	return standaloneNodeLabelScope, nil
}

func validLabelPolicyDigest(value string) bool {
	if value == "" {
		return true
	}
	raw, err := hex.DecodeString(value)
	return err == nil && len(raw) == 32 && hex.EncodeToString(raw) == value
}

// The signed control audit also serves as label history. This avoids a
// migration or an unsigned receipt index for existing registrations.
func (s *Store) readNodeLabel(ctx context.Context, tx *sql.Tx, home *enterprise.Binding, id string) (NodeLabelDetails, string, error) {
	scope, err := nodeLabelScope(ctx, tx, home)
	if err != nil {
		return NodeLabelDetails{}, "", err
	}
	if !config.ValidNodeID(id) {
		return NodeLabelDetails{}, "", ErrOperationMissing
	}
	current := NodeLabelState{Node: id}
	err = tx.QueryRowContext(ctx, "SELECT label,version,revoked FROM nodes WHERE id=?", id).Scan(&current.Label, &current.Generation, &current.Revoked)
	if errors.Is(err, sql.ErrNoRows) {
		return NodeLabelDetails{}, "", ErrOperationMissing
	}
	if err != nil {
		return NodeLabelDetails{}, "", err
	}
	verified, err := s.VerifyAuditTransaction(ctx, tx)
	if err != nil {
		return NodeLabelDetails{}, "", err
	}
	if !verified {
		return NodeLabelDetails{}, "", ErrNodeLabelAuthority
	}
	rows, err := tx.QueryContext(ctx, `SELECT detail FROM audit WHERE action='node_renamed' AND json_extract(detail,'$.change.node_id')=? ORDER BY id LIMIT ?`, id, maxNodeLabelRevisions+1)
	if err != nil {
		return NodeLabelDetails{}, "", err
	}
	defer rows.Close()
	history := []NodeLabelChange{}
	seen := map[string]bool{}
	lastBound := false
	for rows.Next() {
		var raw string
		var receipt struct {
			Change    NodeLabelChange `json:"change"`
			Node      string          `json:"node_id"`
			Version   int             `json:"version"`
			Actor     string          `json:"actor"`
			Role      string          `json:"actor_role"`
			Reference string          `json:"actor_session"`
		}
		if err := rows.Scan(&raw); err != nil {
			return NodeLabelDetails{}, "", err
		}
		if len(history) >= maxNodeLabelRevisions || json.Unmarshal([]byte(raw), &receipt) != nil {
			return NodeLabelDetails{}, "", ErrNodeLabelAuthority
		}
		c := receipt.Change
		if c.Node != id || receipt.Node != id || receipt.Version != c.Generation || !casework.ValidID(c.RequestID) || seen[c.RequestID] || c.Revision != len(history)+1 || c.Generation < 1 || c.Generation > current.Generation || receipt.Role != "administrator" || receipt.Actor == "" || receipt.Reference == "" || receipt.Actor != c.ManagerID || receipt.Reference != c.ManagerReference || c.ManagerRevision < 1 || !validLabelPolicyDigest(c.PolicyDigest) || !validNodeLabel(c.Label) || c.Before == c.Label || c.Before == "" || len(c.Before) > 64 || !utf8.ValidString(c.Before) {
			return NodeLabelDetails{}, "", ErrNodeLabelAuthority
		}
		if c.Scope == standaloneNodeLabelScope {
			if lastBound {
				return NodeLabelDetails{}, "", ErrNodeLabelAuthority
			}
		} else if c.Scope != scope {
			return NodeLabelDetails{}, "", enterprise.ErrScope
		} else {
			lastBound = true
		}
		if len(history) > 0 {
			prior := history[len(history)-1]
			if prior.Label != c.Before || prior.Generation > c.Generation {
				return NodeLabelDetails{}, "", ErrNodeLabelAuthority
			}
		}
		seen[c.RequestID] = true
		history = append(history, c)
	}
	if err := rows.Err(); err != nil {
		return NodeLabelDetails{}, "", err
	}
	if len(history) > 0 && history[len(history)-1].Label != current.Label {
		return NodeLabelDetails{}, "", ErrNodeLabelAuthority
	}
	current.Revision = len(history)
	return NodeLabelDetails{Current: current, History: history}, scope, nil
}

func (s *Store) NodeLabel(ctx context.Context, home *enterprise.Binding, id string) (NodeLabelDetails, error) {
	var out NodeLabelDetails
	err := s.Read(ctx, func(tx *sql.Tx) error { var err error; out, _, err = s.readNodeLabel(ctx, tx, home, id); return err })
	return out, err
}

// RenameNodeLabelTx changes display metadata only, preserving the node's
// registration generation and all credential, placement and event identity.
// The caller has revalidated the manager in this transaction's admission.
func (s *Store) RenameNodeLabelTx(ctx context.Context, tx *sql.Tx, home *enterprise.Binding, id string, request NodeLabelMutation, managerRevision int, policyDigest string) (NodeLabelOutcome, error) {
	actor, _ := ctx.Value(actorKey{}).(auditActor)
	if actor.Role != "administrator" || actor.ID == "" || actor.Reference == "" || managerRevision < 1 || !validLabelPolicyDigest(policyDigest) {
		return NodeLabelOutcome{}, enterprise.ErrScope
	}
	if !request.Valid() {
		return NodeLabelOutcome{}, ErrStateConflict
	}
	detail, scope, err := s.readNodeLabel(ctx, tx, home, id)
	if err != nil {
		return NodeLabelOutcome{}, err
	}
	current := detail.Current
	if current.Revoked || current.Generation != request.ExpectedGeneration {
		return NodeLabelOutcome{}, ErrStateConflict
	}
	for _, old := range detail.History {
		if old.RequestID != request.RequestID {
			continue
		}
		if old.Scope != scope || old.Generation != request.ExpectedGeneration || old.Revision != request.ExpectedRevision+1 || old.Before != request.ExpectedLabel || old.Label != request.Label || old.ManagerID != actor.ID || old.ManagerRevision != managerRevision {
			return NodeLabelOutcome{}, ErrStateConflict
		}
		return NodeLabelOutcome{Current: current, Change: old, Replayed: true}, nil
	}
	if current.Revision != request.ExpectedRevision || current.Label != request.ExpectedLabel {
		return NodeLabelOutcome{}, ErrStateConflict
	}
	if current.Revision >= maxNodeLabelRevisions {
		return NodeLabelOutcome{}, ErrOperationCapacity
	}
	change := NodeLabelChange{Node: id, RequestID: request.RequestID, Scope: scope, Generation: current.Generation, Revision: current.Revision + 1, Before: current.Label, Label: request.Label, ManagerID: actor.ID, ManagerRevision: managerRevision, ManagerReference: actor.Reference, PolicyDigest: policyDigest}
	result, err := tx.ExecContext(ctx, "UPDATE nodes SET label=? WHERE id=? AND version=? AND label=? AND revoked=0", change.Label, id, current.Generation, current.Label)
	if err != nil {
		return NodeLabelOutcome{}, err
	}
	count, err := result.RowsAffected()
	if err != nil {
		return NodeLabelOutcome{}, err
	}
	if count != 1 {
		return NodeLabelOutcome{}, ErrStateConflict
	}
	if err := s.Audit(ctx, tx, "node_renamed", map[string]any{"change": change, "node_id": id, "version": current.Generation}); err != nil {
		return NodeLabelOutcome{}, err
	}
	confirmed, _, err := s.readNodeLabel(ctx, tx, home, id)
	if err != nil {
		return NodeLabelOutcome{}, err
	}
	if confirmed.Current.Revision != change.Revision || confirmed.Current.Label != change.Label || confirmed.Current.Generation != current.Generation || confirmed.Current.Revoked || confirmed.History[len(confirmed.History)-1] != change {
		return NodeLabelOutcome{}, ErrNodeLabelAuthority
	}
	return NodeLabelOutcome{Current: confirmed.Current, Change: change}, nil
}
