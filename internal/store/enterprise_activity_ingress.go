package store

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"time"

	"github.com/Coff0xc/sahara/internal/canonical"
	"github.com/Coff0xc/sahara/internal/enterprise"
	"github.com/Coff0xc/sahara/internal/model"
	"github.com/Coff0xc/sahara/internal/operator"
	"github.com/google/uuid"
)

var (
	ErrActivityAuthorization = errors.New("enterprise activity authorization unavailable")
	ErrActivityConflict      = errors.New("enterprise activity identity or content conflict")
)

const maxActivityAuthorizations = 100000
const maxActivityConflicts = 16

// ActivityAuthorizationInput requests a single internal non-visitor event.
// The event ID is issued by the local authority, not selected by a node.
type ActivityAuthorizationInput struct {
	Operation  string `json:"operation_id"`
	Node       string `json:"node_id"`
	Generation int    `json:"node_generation"`
	Origin     string `json:"origin"`
	Expires    int64  `json:"expires_unix"`
}

type ActivityAuthorization struct {
	ActivityAuthorizationInput
	Scope   enterprise.EventScope `json:"scope"`
	EventID string                `json:"event_id"`
	Issued  int64                 `json:"issued_unix"`
	Issuer  ActivityIssuer        `json:"issuer"`
}

type ActivityIssuer struct {
	Account operator.Account `json:"account"`
	Session string           `json:"session_ref"`
	Policy  string           `json:"policy_sha256"`
	Expires int64            `json:"session_expires_unix"`
}

type ActivitySubmission struct {
	Authorization string `json:"authorization_id"`
	enterprise.EventInput
}

type activityRecord struct {
	Operation   string                  `json:"authorization_id"`
	Binding     string                  `json:"binding"`
	EventID     string                  `json:"event_id"`
	InputDigest string                  `json:"input_sha256"`
	Receipt     enterprise.EventReceipt `json:"receipt"`
}

func activityOrigin(origin string) bool {
	switch origin {
	case "operations", "inspection", "test", "generation", "exercise":
		return true
	}
	return false
}

func activityOperationID(raw string) bool {
	id, err := uuid.Parse(raw)
	return err == nil && id != uuid.Nil && id.String() == raw
}

func activityEventID(raw string) bool {
	id, err := uuid.Parse(raw)
	return err == nil && id.Version() == 7 && id.String() == raw
}

// AuthorizeEnterpriseActivity binds the approved event to the confirmed site
// and live registration. The signed authorization, including its expiry, is
// immutable and consumes no visitor or alert accounting.
func (s *Store) AuthorizeEnterpriseActivity(ctx context.Context, b enterprise.Binding, input ActivityAuthorizationInput, approve func(time.Time) (ActivityIssuer, error)) (ActivityAuthorization, error) {
	var grant ActivityAuthorization
	actor, _ := ctx.Value(actorKey{}).(auditActor)
	if actor.ID == "" || actor.Role != operator.Administrator || actor.Reference == "" || approve == nil ||
		!activityOperationID(input.Operation) || input.Generation < 1 || input.Node == "" || !activityOrigin(input.Origin) ||
		input.Expires <= 0 {
		return grant, ErrActivityAuthorization
	}
	err := s.Write(ctx, func(tx *sql.Tx) error {
		scope, directory, err := activeActivityScope(ctx, tx, b, input.Node, input.Generation)
		if err != nil {
			return err
		}
		if _, err = directory.Resolve(b, input.Node, input.Generation); err != nil {
			return err
		}
		if err := s.verifyActivityAudit(ctx, tx); err != nil {
			return err
		}
		now := time.Now().UTC()
		issuer, err := approve(now)
		if err != nil {
			return err
		}
		if issuer.Account.Role != operator.Administrator || issuer.Account.Login != operator.OIDC ||
			actor.ID != "operator:"+issuer.Account.ID || actor.Reference != issuer.Session || issuer.Policy == "" {
			return ErrActivityAuthorization
		}
		previous, found, err := readActivityAuthorization(ctx, tx, input.Operation)
		if err != nil {
			return err
		}
		if found {
			if previous.Scope != scope || previous.ActivityAuthorizationInput != input || previous.Issuer != issuer {
				return ErrActivityConflict
			}
			grant = previous
			return nil
		}
		if input.Expires <= now.Unix() || input.Expires > now.Add(time.Hour).Unix() || input.Expires > issuer.Expires {
			return ErrActivityAuthorization
		}
		var count int
		if err := tx.QueryRowContext(ctx, "SELECT COUNT(*) FROM audit WHERE action='enterprise_activity_authorized'").Scan(&count); err != nil {
			return err
		}
		if count >= maxActivityAuthorizations {
			return enterprise.ErrEventLimit
		}
		id, err := uuid.NewV7()
		if err != nil {
			return err
		}
		grant = ActivityAuthorization{ActivityAuthorizationInput: input, Scope: scope, EventID: id.String(), Issued: now.Unix(), Issuer: issuer}
		var occupied bool
		if err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM audit WHERE action='enterprise_activity_authorized'
 AND json_extract(detail,'$.grant.event_id')=?) OR EXISTS(SELECT 1 FROM events WHERE id=?)
 OR EXISTS(SELECT 1 FROM ssh_lifecycle WHERE id=?)`, grant.EventID, grant.EventID, grant.EventID).Scan(&occupied); err != nil {
			return err
		}
		if occupied {
			return ErrActivityConflict
		}
		return s.Audit(ctx, tx, "enterprise_activity_authorized", map[string]any{"operation_id": input.Operation, "grant": grant})
	})
	if err != nil {
		return ActivityAuthorization{}, err
	}
	return grant, nil
}

func activeActivityScope(ctx context.Context, tx *sql.Tx, b enterprise.Binding, node string, generation int) (enterprise.EventScope, enterprise.Directory, error) {
	if err := requireEnterpriseHome(ctx, tx, b, false); err != nil {
		return enterprise.EventScope{}, enterprise.Directory{}, err
	}
	var active bool
	if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM nodes WHERE id=? AND version=? AND revoked=0)", node, generation).Scan(&active); err != nil {
		return enterprise.EventScope{}, enterprise.Directory{}, err
	}
	if !active {
		return enterprise.EventScope{}, enterprise.Directory{}, enterprise.ErrScope
	}
	directory, _, _, err := readDirectory(ctx, tx, b)
	if err != nil {
		return enterprise.EventScope{}, enterprise.Directory{}, err
	}
	scope, err := enterpriseEventScopeTx(ctx, tx, b)
	return scope, directory, err
}

func (s *Store) verifyActivityAudit(ctx context.Context, tx *sql.Tx) error {
	valid, err := s.VerifyAuditTransaction(ctx, tx)
	if err != nil {
		return err
	}
	if !valid {
		return errors.New("enterprise activity audit is invalid")
	}
	return nil
}

func readActivityAuthorization(ctx context.Context, tx *sql.Tx, operation string) (ActivityAuthorization, bool, error) {
	var out struct {
		Grant ActivityAuthorization `json:"grant"`
	}
	rows, err := tx.QueryContext(ctx, `SELECT detail FROM audit WHERE action='enterprise_activity_authorized'
 AND json_extract(detail,'$.operation_id')=? ORDER BY id LIMIT 2`, operation)
	if err != nil {
		return out.Grant, false, err
	}
	defer rows.Close()
	if !rows.Next() {
		return out.Grant, false, rows.Err()
	}
	var raw string
	if err = rows.Scan(&raw); err != nil {
		return out.Grant, false, err
	}
	if json.Unmarshal([]byte(raw), &out) != nil || out.Grant.Operation != operation || !activityEventID(out.Grant.EventID) || rows.Next() {
		return ActivityAuthorization{}, false, errors.New("invalid activity authorization history")
	}
	return out.Grant, true, rows.Err()
}

// This deliberately uses a separate non-visitor status-observation contract.
// There is no session identity, visitor reference, response, sealed evidence,
// credential, workflow or arbitrary action in an authorized activity record.
func validActivityInput(e enterprise.EventInput, node string) bool {
	if e.Version != 2 || !activityOrigin(e.Origin) {
		return false
	}
	o := e.Observation
	if len(o.Signals) == 0 {
		o.Signals = nil
	}
	if len(o.Disclosures) == 0 {
		o.Disclosures = nil
	}
	return activityEventID(o.EventID.String()) && reflect.DeepEqual(o, model.Observation{
		EventID: o.EventID, SensorID: node + "-http", Transport: "http", Method: "GET", Target: "status",
		SessionKey: strings.Repeat("0", 64), PeerRef: strings.Repeat("0", 24),
	}) && e.Observation.Validate() == nil
}

func activityInputDigest(e enterprise.EventInput) (string, error) {
	e.Received = time.Time{}
	e.Observed = e.Observed.UTC()
	raw, err := canonical.Marshal(e)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:]), nil
}

// AdmitEnterpriseActivity uses the current authenticated node generation and
// an independently approved one-event authorization. Receipt and quarantine
// history share the durable signed audit transaction with conflict checks.
func (s *Store) AdmitEnterpriseActivity(ctx context.Context, b enterprise.Binding, node string, generation int, input ActivitySubmission, validate func(ActivityIssuer, time.Time) error) (enterprise.EventReceipt, error) {
	var receipt enterprise.EventReceipt
	e := input.EventInput
	if !activityOperationID(input.Authorization) || !validActivityInput(e, node) || validate == nil {
		return receipt, enterprise.ErrEvent
	}
	inputDigest, err := activityInputDigest(e)
	if err != nil {
		return receipt, err
	}
	id := e.Observation.EventID.String()
	err = s.Write(ctx, func(tx *sql.Tx) error {
		scope, directory, err := activeActivityScope(ctx, tx, b, node, generation)
		if err != nil {
			return err
		}
		if err := s.verifyActivityAudit(ctx, tx); err != nil {
			return err
		}
		grant, found, err := readActivityAuthorization(ctx, tx, input.Authorization)
		if err != nil {
			return err
		}
		if !found || grant.Scope != scope || grant.EventID != id || grant.Node != node ||
			grant.Generation != generation || grant.Origin != e.Origin {
			return ErrActivityAuthorization
		}
		now := time.Now().UTC()
		e.Received = now.UTC()
		// Use the existing E09 normalizer and origin rules. It never sees
		// visitor or alert authority in this dedicated path.
		next, err := enterprise.NewEventLedger(1).RecordVerified(scope, e, enterprise.EventAuthority{
			Directory: directory, Node: node, Generation: generation, Origin: grant.Origin})
		if err != nil {
			return err
		}
		previous, found, err := readActivityRecord(ctx, tx, scope, id)
		if err != nil {
			return err
		}
		if found {
			if previous.Operation != grant.Operation {
				return ErrActivityConflict
			}
			receipt = previous.Receipt
			if inputDigest == previous.InputDigest {
				receipt.Status = "replayed"
				return nil
			}
			if now.Unix() >= grant.Expires {
				return ErrActivityAuthorization
			}
			receipt.Status, receipt.RejectedDigest = "quarantined", next.ContentDigest
			return s.quarantineActivity(ctx, tx, scope, id, inputDigest, receipt.RejectedDigest, "different_activity_content")
		}
		if now.Unix() >= grant.Expires || e.Observed.Before(time.Unix(grant.Issued, 0)) ||
			e.Observed.After(now.Add(5*time.Minute)) {
			return ErrActivityAuthorization
		}
		if err := validate(grant.Issuer, now); err != nil {
			return err
		}
		var legacy bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM events WHERE id=?) OR EXISTS(SELECT 1 FROM ssh_lifecycle WHERE id=?)
 OR EXISTS(SELECT 1 FROM audit WHERE action='enterprise_activity_quarantined' AND json_extract(detail,'$.event_id')=?
 AND json_extract(detail,'$.reason')='legacy_identity_conflict')`, id, id, id).Scan(&legacy); err != nil {
			return err
		}
		if legacy {
			receipt.Status, receipt.RejectedDigest = "quarantined", next.ContentDigest
			return s.quarantineActivity(ctx, tx, scope, id, inputDigest, receipt.RejectedDigest, "legacy_identity_conflict")
		}
		receipt = next
		return s.Audit(ctx, tx, "enterprise_activity_accepted", map[string]any{
			"authorization_id": grant.Operation, "binding": b.Key(), "event_id": id, "input_sha256": inputDigest, "receipt": receipt})
	})
	if err != nil {
		return enterprise.EventReceipt{}, err
	}
	return receipt, nil
}

func (s *Store) quarantineActivity(ctx context.Context, tx *sql.Tx, scope enterprise.EventScope, id, inputDigest, rejectedDigest, reason string) error {
	var previous, count int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*),COALESCE(SUM(json_extract(detail,'$.input_sha256')=?),0)
 FROM audit WHERE action='enterprise_activity_quarantined' AND json_extract(detail,'$.event_id')=?`, inputDigest, id).Scan(&count, &previous); err != nil {
		return err
	}
	if previous > 0 {
		return nil
	}
	if count >= maxActivityConflicts {
		return enterprise.ErrEventLimit
	}
	return s.Audit(ctx, tx, "enterprise_activity_quarantined", map[string]any{"binding": scope.Binding.Key(),
		"site_lineage": scope.Lineage, "event_id": id, "input_sha256": inputDigest, "rejected_sha256": rejectedDigest, "reason": reason})
}

func readActivityRecord(ctx context.Context, tx *sql.Tx, scope enterprise.EventScope, id string) (activityRecord, bool, error) {
	var out activityRecord
	rows, err := tx.QueryContext(ctx, `SELECT detail FROM audit WHERE action='enterprise_activity_accepted'
 AND json_extract(detail,'$.event_id')=? ORDER BY id LIMIT 2`, id)
	if err != nil {
		return out, false, err
	}
	defer rows.Close()
	if !rows.Next() {
		return out, false, rows.Err()
	}
	var raw string
	if err = rows.Scan(&raw); err != nil {
		return out, false, err
	}
	if json.Unmarshal([]byte(raw), &out) != nil || out.Binding != scope.Binding.Key() || out.EventID != id ||
		out.Receipt.Event.ID != id || out.Receipt.Event.EventScope != scope || out.Receipt.Status != "accepted" || rows.Next() {
		return activityRecord{}, false, errors.New("invalid accepted activity history")
	}
	return out, true, rows.Err()
}

// Only server-issued v7 events can belong to the dedicated activity intake.
// Other legacy UUID versions need no audit lookup. A legacy v7 remains
// admissible unless an actual accepted activity already owns that identity.
func (s *Store) hasEnterpriseActivityTx(ctx context.Context, tx *sql.Tx, id string) (bool, error) {
	if !activityEventID(id) {
		return false, nil
	}
	var bound bool
	if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM sqlite_schema WHERE name='enterprise_inventory' AND type='table')").Scan(&bound); err != nil || !bound {
		return false, err
	}
	if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM enterprise_inventory WHERE revision=1)").Scan(&bound); err != nil || !bound {
		return false, err
	}
	if err := s.verifyActivityAudit(ctx, tx); err != nil {
		return false, err
	}
	var found bool
	err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM audit WHERE action='enterprise_activity_accepted'
 AND json_extract(detail,'$.event_id')=?)`, id).Scan(&found)
	return found, err
}
