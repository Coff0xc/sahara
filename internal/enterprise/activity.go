package enterprise

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"reflect"
	"strings"
	"time"

	"github.com/Coff0xc/sahara/internal/canonical"
	"github.com/Coff0xc/sahara/internal/model"
	"github.com/Coff0xc/sahara/internal/operator"
	"github.com/google/uuid"
)

var (
	ErrActivityAuthorization = errors.New("enterprise activity authorization unavailable")
	ErrActivityConflict      = errors.New("enterprise activity identity or content conflict")
)

const (
	MaxActivityAuthorizations = 100000
	MaxActivityConflicts      = 16
	ActivityDifferentContent  = "different_activity_content"
	ActivityLegacyIdentity    = "legacy_identity_conflict"
)

// ActivityAuthorization is the existing approved one-event status contract.
// Its event ID and issuer are fixed by the owning control authority.
type ActivityAuthorizationInput struct {
	Operation  string `json:"operation_id"`
	Node       string `json:"node_id"`
	Generation int    `json:"node_generation"`
	Origin     string `json:"origin"`
	Expires    int64  `json:"expires_unix"`
}

type ActivityAuthorization struct {
	ActivityAuthorizationInput
	Scope   EventScope     `json:"scope"`
	EventID string         `json:"event_id"`
	Issued  int64          `json:"issued_unix"`
	Issuer  ActivityIssuer `json:"issuer"`
}

type ActivityIssuer struct {
	Account operator.Account `json:"account"`
	Session string           `json:"session_ref"`
	Policy  string           `json:"policy_sha256"`
	Expires int64            `json:"session_expires_unix"`
}

type ActivitySubmission struct {
	Authorization string `json:"authorization_id"`
	EventInput
}

type ActivityRecord struct {
	Operation   string       `json:"authorization_id"`
	Binding     string       `json:"binding"`
	EventID     string       `json:"event_id"`
	InputDigest string       `json:"input_sha256"`
	Receipt     EventReceipt `json:"receipt"`
}

type ActivityConflict struct {
	Binding        string `json:"binding"`
	Lineage        string `json:"site_lineage"`
	EventID        string `json:"event_id"`
	InputDigest    string `json:"input_sha256"`
	RejectedDigest string `json:"rejected_sha256"`
	Reason         string `json:"reason"`
}

func ActivityOrigin(origin string) bool {
	switch origin {
	case "operations", "inspection", "test", "generation", "exercise":
		return true
	}
	return false
}

func ActivityOperationID(raw string) bool {
	id, err := uuid.Parse(raw)
	return err == nil && id != uuid.Nil && id.String() == raw
}

func ActivityEventID(raw string) bool {
	id, err := uuid.Parse(raw)
	return err == nil && id.Version() == 7 && id.String() == raw
}

func activitySHA(raw string) bool {
	if len(raw) != 64 || raw != strings.ToLower(raw) {
		return false
	}
	_, err := hex.DecodeString(raw)
	return err == nil
}

func (g ActivityAuthorization) Valid() bool {
	i := g.Issuer
	return g.Scope.Valid() && ActivityOperationID(g.Operation) && ActivityEventID(g.EventID) &&
		g.Node != "" && g.Generation > 0 && ActivityOrigin(g.Origin) && g.Issued > 0 &&
		g.Expires > g.Issued && g.Expires-g.Issued <= int64(time.Hour/time.Second) &&
		g.Expires <= i.Expires && i.Expires <= i.Account.Expires && i.Account.Revision > 0 &&
		validID(i.Account.ID) && i.Account.Role == operator.Administrator && i.Account.Login == operator.OIDC &&
		i.Account.At(time.Unix(g.Issued, 0)).Status == "active" && i.Session != "" && activitySHA(i.Policy)
}

func activityObservation(id uuid.UUID, node string) model.Observation {
	return model.Observation{EventID: id, SensorID: node + "-http", Transport: "http", Method: "GET", Target: "status",
		SessionKey: strings.Repeat("0", 64), PeerRef: strings.Repeat("0", 24)}
}

// The only admissible wire observation is the existing status record. This
// rejects any visitor/session identity, response, evidence or extra action.
func ValidActivityInput(e EventInput, node string) bool {
	if e.Version != 2 || !ActivityOrigin(e.Origin) {
		return false
	}
	o := e.Observation
	if len(o.Signals) == 0 {
		o.Signals = nil
	}
	if len(o.Disclosures) == 0 {
		o.Disclosures = nil
	}
	return ActivityEventID(o.EventID.String()) && reflect.DeepEqual(o, activityObservation(o.EventID, node)) && e.Observation.Validate() == nil
}

func ActivityInputDigest(e EventInput) (string, error) {
	e.Received = time.Time{}
	e.Observed = e.Observed.UTC()
	raw, err := canonical.Marshal(e)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:]), nil
}

// Valid checks a durable accepted record independently of mutable zone
// assignments. The fixed original status observation can be reconstructed
// from its envelope; both historical null and empty signals forms were legal.
func (r ActivityRecord) Valid(g ActivityAuthorization) bool {
	e := r.Receipt.Event
	if r.Operation != g.Operation || r.Binding != g.Scope.Binding.Key() || r.EventID != g.EventID ||
		e.EventScope != g.Scope || e.ID != g.EventID || e.Node != g.Node || e.Generation != g.Generation ||
		e.Origin != g.Origin || e.Version != 2 || e.Action != "status" || !validID(e.Zone) ||
		e.EvidenceRef != "" || e.DecisionRef != "" || r.Receipt.Status != "accepted" || r.Receipt.RejectedDigest != "" ||
		!activitySHA(r.InputDigest) || !activitySHA(e.Fingerprint) || !activitySHA(r.Receipt.ContentDigest) ||
		e.Received.Unix() < g.Issued || e.Received.Unix() >= g.Expires || e.Observed.Before(time.Unix(g.Issued, 0)) || e.Observed.After(e.Received.Add(5*time.Minute)) {
		return false
	}
	id, err := uuid.Parse(e.ID)
	if err != nil {
		return false
	}
	in := EventInput{Version: e.Version, Origin: e.Origin, Observed: e.Observed, Received: e.Received, Clock: e.Clock,
		ErrorMS: e.ErrorMS, ObjectRevision: e.ObjectRevision, Result: e.Result, Observation: activityObservation(id, e.Node)}
	content := e
	content.Received = time.Time{}
	if !eventValid(in) || r.Receipt.ContentDigest != digest(content) {
		return false
	}
	for _, signals := range [][]model.Signal{nil, {}} {
		in.Observation.Signals = signals
		raw, err := canonical.Marshal(in.Observation)
		if err != nil {
			return false
		}
		fp := sha256.Sum256(raw)
		input, err := ActivityInputDigest(in)
		if err == nil && input == r.InputDigest && hex.EncodeToString(fp[:]) == e.Fingerprint {
			return true
		}
	}
	return false
}

func (c ActivityConflict) Valid(g ActivityAuthorization, accepted *ActivityRecord) bool {
	if c.EventID != g.EventID || c.Binding != g.Scope.Binding.Key() || c.Lineage != g.Scope.Lineage ||
		!activitySHA(c.InputDigest) || !activitySHA(c.RejectedDigest) {
		return false
	}
	switch c.Reason {
	case ActivityDifferentContent:
		return accepted != nil && c.InputDigest != accepted.InputDigest
	case ActivityLegacyIdentity:
		return accepted == nil
	}
	return false
}
