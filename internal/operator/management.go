package operator

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/google/uuid"
)

var ErrManagementDenied = errors.New("managed operator change not authorized")

// ManagedMutation changes an existing grant. Provisioning, password/token
// rotation, administrator grants and organization enrollment remain local
// owner operations. RequestID identifies an exact managed change to this ID.
type ManagedMutation struct {
	ID               string `json:"-"`
	RequestID        string `json:"request_id"`
	Action           string `json:"action"`
	ExpectedRevision int    `json:"expected_revision"`
	Role             string `json:"role,omitempty"`
}

func (m ManagedMutation) Valid() bool {
	if !validID.MatchString(m.ID) || !managementRequestID(m.RequestID) || m.ExpectedRevision < 1 || m.ExpectedRevision > MaxRevisions {
		return false
	}
	switch m.Action {
	case "role":
		return ValidRole(m.Role) && m.Role != Administrator
	case "suspend", "resume", "revoke":
		return m.Role == ""
	default:
		return false
	}
}

func managementRequestID(value string) bool {
	id, err := uuid.Parse(value)
	return err == nil && id != uuid.Nil && id.String() == value
}

// ManagementRecord is authenticated by the same MAC chain as the account
// transition. It contains only a resolved administrator identity, grant
// revision and non-authorizing session reference, never login secrets.
type ManagementRecord struct {
	RequestID        string `json:"request_id"`
	ManagerID        string `json:"manager_id"`
	ManagerRevision  int    `json:"manager_revision"`
	ManagerReference string `json:"manager_reference"`
	ExpectedRevision int    `json:"expected_revision"`
	RequestedRole    string `json:"requested_role,omitempty"`
}

type ManagedOutcome struct {
	Change   Change  `json:"change"`
	Current  Account `json:"current"`
	Replayed bool    `json:"replayed"`
}

func validManagementReference(ref string) bool {
	if len(ref) < 1 || len(ref) > 64 {
		return false
	}
	for _, r := range ref {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_') {
			return false
		}
	}
	return true
}

func validManagedChange(change Change) bool {
	m := change.Management
	if m == nil {
		return true
	} // Historic and local-owner changes retain their v1 format.
	if !managementRequestID(m.RequestID) || !validID.MatchString(m.ManagerID) || m.ManagerID == change.ID || m.ManagerRevision < 1 || m.ManagerRevision > MaxRevisions ||
		!validManagementReference(m.ManagerReference) || m.ExpectedRevision < 1 || m.ExpectedRevision != change.Revision-1 || change.Role == Administrator {
		return false
	}
	switch change.Action {
	case "role":
		return ValidRole(m.RequestedRole) && m.RequestedRole != Administrator && m.RequestedRole == change.Role
	case "suspend":
		return m.RequestedRole == "" && change.Status == "suspended"
	case "resume":
		return m.RequestedRole == "" && change.Status == "active"
	case "revoke":
		return m.RequestedRole == "" && change.Status == "revoked"
	default:
		return false
	}
}

func sameManagedMutation(change Change, request ManagedMutation, manager Session) bool {
	m := change.Management
	return m != nil && m.RequestID == request.RequestID && change.Action == request.Action && m.ManagerID == manager.Account.ID &&
		m.ManagerRevision == manager.Account.Revision && m.ExpectedRevision == request.ExpectedRevision && m.RequestedRole == request.Role
}

// ApplyManaged is called only with a named administrator session resolved by
// the control authentication boundary. Recheck its current signed grant in
// the same write transaction as the proposed target change. A changed grant
// cannot commit even if an earlier HTTP authorization succeeded.
func (r Registry) ApplyManaged(ctx context.Context, manager Session, request ManagedMutation, now time.Time) (ManagedOutcome, error) {
	started := time.Now()
	if !request.Valid() {
		return ManagedOutcome{}, ErrConflict
	}
	if manager.Account.Role != Administrator || manager.Account.Login != OIDC || manager.Account.ID == request.ID || manager.expired(now) || !validManagementReference(manager.Reference) {
		return ManagedOutcome{}, ErrManagementDenied
	}
	db, err := r.open(ctx, true, false)
	if err != nil {
		return ManagedOutcome{}, err
	}
	defer db.Close()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return ManagedOutcome{}, err
	}
	defer tx.Rollback()
	if err := verifyRegistryLayout(ctx, tx); err != nil {
		return ManagedOutcome{}, err
	}
	grant, err := r.currentRecord(ctx, tx, manager.Account.ID)
	if errors.Is(err, sql.ErrNoRows) {
		return ManagedOutcome{}, ErrManagementDenied
	}
	if err != nil {
		return ManagedOutcome{}, err
	}
	if _, err := r.checkHistory(ctx, tx, grant); err != nil {
		return ManagedOutcome{}, err
	}
	checkedAt := now.Add(time.Since(started))
	if grant.Account != manager.Account || grant.At(checkedAt).Status != "active" || manager.expired(checkedAt) {
		return ManagedOutcome{}, ErrManagementDenied
	}
	target, err := r.currentRecord(ctx, tx, request.ID)
	if errors.Is(err, sql.ErrNoRows) {
		return ManagedOutcome{}, ErrConflict
	}
	if err != nil {
		return ManagedOutcome{}, err
	}
	if target.Role == Administrator {
		return ManagedOutcome{}, ErrManagementDenied
	}
	history, err := r.checkHistory(ctx, tx, target)
	if err != nil {
		return ManagedOutcome{}, err
	}
	checkedAt = now.Add(time.Since(started))
	if grant.At(checkedAt).Status != "active" || manager.expired(checkedAt) {
		return ManagedOutcome{}, ErrManagementDenied
	}
	for _, change := range history {
		if change.Management == nil || change.Management.RequestID != request.RequestID {
			continue
		}
		if !sameManagedMutation(change, request, manager) {
			return ManagedOutcome{}, ErrConflict
		}
		return ManagedOutcome{Change: change, Current: target.At(checkedAt), Replayed: true}, nil
	}
	if target.Revision != request.ExpectedRevision || target.Status == "revoked" {
		return ManagedOutcome{}, ErrConflict
	}
	// Preserve the final revision slot for irreversible withdrawal.
	if target.Revision >= MaxRevisions || target.Revision == MaxRevisions-1 && request.Action != "revoke" {
		return ManagedOutcome{}, ErrLimit
	}
	mutation := Mutation{ID: request.ID, Action: request.Action, Revision: request.ExpectedRevision, Role: request.Role}
	if err := transitionAccount(&target, mutation, checkedAt); err != nil {
		return ManagedOutcome{}, err
	}
	metadata := &ManagementRecord{RequestID: request.RequestID, ManagerID: manager.Account.ID, ManagerRevision: manager.Account.Revision, ManagerReference: manager.Reference, ExpectedRevision: request.ExpectedRevision, RequestedRole: request.Role}
	change, err := r.recordAccountChange(ctx, tx, &target, request.Action, checkedAt, metadata)
	if err != nil {
		return ManagedOutcome{}, err
	}
	commitAt := now.Add(time.Since(started))
	if grant.At(commitAt).Status != "active" || manager.expired(commitAt) {
		return ManagedOutcome{}, ErrManagementDenied
	}
	if err := tx.Commit(); err != nil {
		return ManagedOutcome{}, err
	}
	return ManagedOutcome{Change: change, Current: target.At(commitAt)}, nil
}
