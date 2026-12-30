package world

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/Coff0xc/sahara/internal/canonical"
)

const shipmentDatabase = "shipment-ledger.db"
const shipmentApplicationID = 0x5348534d // SHSM

type ShipmentEvent struct {
	WorldID        string          `json:"world_id"`
	Sequence       int64           `json:"sequence"`
	Actor          string          `json:"actor"`
	Role           LedgerRole      `json:"role"`
	Command        ShipmentCommand `json:"command"`
	EffectiveAt    int64           `json:"effective_at_unix_seconds"`
	ObservedAt     int64           `json:"observed_at_unix_nanoseconds"`
	ChangedObjects []string        `json:"changed_objects"`
	BeforeSHA256   string          `json:"before_sha256"`
	AfterSHA256    string          `json:"after_sha256"`
	PreviousSHA256 string          `json:"previous_sha256"`
	SHA256         string          `json:"sha256"`
}

func (event ShipmentEvent) digest() string { event.SHA256 = ""; return ledgerDigest(event) }

func shipmentEvent(r domainReceipt[ShipmentCommand]) ShipmentEvent {
	return ShipmentEvent{WorldID: r.WorldID, Sequence: r.Sequence, Actor: r.Actor, Role: r.Role, Command: r.Command, EffectiveAt: r.EffectiveAt, ObservedAt: r.ObservedAt,
		ChangedObjects: r.Changed, BeforeSHA256: r.BeforeSHA256, AfterSHA256: r.AfterSHA256, PreviousSHA256: r.PreviousSHA256, SHA256: r.SHA256}
}

func (event ShipmentEvent) ledgerReceipt() domainReceipt[ShipmentCommand] {
	return domainReceipt[ShipmentCommand]{WorldID: event.WorldID, Sequence: event.Sequence, Actor: event.Actor, Role: event.Role, Command: event.Command, EffectiveAt: event.EffectiveAt, ObservedAt: event.ObservedAt,
		Changed: event.ChangedObjects, BeforeSHA256: event.BeforeSHA256, AfterSHA256: event.AfterSHA256, PreviousSHA256: event.PreviousSHA256, SHA256: event.SHA256}
}

type ShipmentPreview struct {
	WorldID        string          `json:"world_id"`
	Actor          string          `json:"actor"`
	Role           LedgerRole      `json:"role"`
	Command        ShipmentCommand `json:"command"`
	BeforeSHA256   string          `json:"before_sha256"`
	AfterSHA256    string          `json:"after_sha256"`
	ChangedObjects []string        `json:"changed_objects"`
	NextState      ShipmentState   `json:"next_state"`
}

type ShipmentLedger struct {
	*domainLedger[ShipmentSpec, ShipmentState, ShipmentCommand, ShipmentEvent]
}

var shipmentDomain = domainLedgerSpec[ShipmentSpec, ShipmentState, ShipmentCommand, ShipmentEvent]{filename: shipmentDatabase, applicationID: shipmentApplicationID, version: ShipmentVersion,
	initialize: initializeShipment, validate: validateShipmentState, reduce: reduceShipment, event: shipmentEvent}

func CreateShipment(ctx context.Context, dir string, spec ShipmentSpec, tokens map[string]string) (*ShipmentLedger, error) {
	ledger, err := createDomainLedger(ctx, dir, spec, tokens, shipmentDomain)
	if err != nil {
		return nil, err
	}
	return &ShipmentLedger{ledger}, nil
}
func OpenShipment(ctx context.Context, dir string) (*ShipmentLedger, error) {
	ledger, err := openDomainLedger(ctx, dir, shipmentDomain)
	if err != nil {
		return nil, err
	}
	return &ShipmentLedger{ledger}, nil
}

func shipmentView(s ShipmentState, id string) ShipmentState {
	actor, ok := s.ledgerActor(id)
	if !ok {
		return ShipmentState{}
	}
	if actor.Role != LedgerBuyer {
		return s
	}
	orders := []ShipmentOrder{}
	for _, order := range s.Orders {
		if order.BuyerID == id {
			orders = append(orders, order)
		}
	}
	s.Actors, s.Stock, s.Orders = []LedgerActor{actor}, []ShipmentStock{}, orders
	return s
}

func (ledger *ShipmentLedger) Snapshot(ctx context.Context, cred LedgerCredential) (ShipmentState, error) {
	s, err := ledger.domainLedger.Snapshot(ctx, cred)
	if err != nil {
		return ShipmentState{}, err
	}
	return shipmentView(s, cred.Actor), nil
}

func (ledger *ShipmentLedger) Preview(ctx context.Context, cred LedgerCredential, cmd ShipmentCommand) (ShipmentPreview, error) {
	p, err := ledger.preview(ctx, cred, cmd)
	if err != nil {
		return ShipmentPreview{}, err
	}
	return ShipmentPreview{WorldID: p.WorldID, Actor: p.Actor, Role: p.Role, Command: p.Command, BeforeSHA256: p.BeforeSHA256, AfterSHA256: p.AfterSHA256, ChangedObjects: p.Changed, NextState: shipmentView(p.NextState, p.Actor)}, nil
}

func BackupShipmentWorld(ctx context.Context, stateDir, artifact string, cred LedgerCredential) (DomainBackupReceipt, error) {
	return backupDomain(ctx, stateDir, artifact, cred, "shipment", shipmentDomain)
}

func RestoreShipmentWorld(ctx context.Context, stateDir, artifact, expectedSHA256 string, cred LedgerCredential) (DomainBackupReceipt, error) {
	return restoreDomain(ctx, stateDir, artifact, expectedSHA256, cred, "shipment", shipmentDomain)
}

func DecodeShipmentSpec(raw []byte) (ShipmentSpec, error) {
	var spec ShipmentSpec
	if len(raw) == 0 || len(raw) > 64<<10 || canonical.ValidateUniqueJSONKeys(raw) != nil || json.Unmarshal(raw, &spec) != nil {
		return ShipmentSpec{}, ErrLedgerRule
	}
	fields, err := exactLedgerObject(raw, []string{"version", "world_id", "clock_unix_seconds", "stock", "actors"})
	if err != nil {
		return ShipmentSpec{}, err
	}
	for key, names := range map[string][]string{"stock": {"site", "item_id", "on_hand", "unit_cents"}, "actors": {"id", "role"}} {
		var rows []json.RawMessage
		if json.Unmarshal(fields[key], &rows) != nil {
			return ShipmentSpec{}, ErrLedgerRule
		}
		for _, row := range rows {
			if _, err := exactLedgerObject(row, names); err != nil {
				return ShipmentSpec{}, ErrLedgerRule
			}
		}
	}
	_, _, err = initializeShipment(spec)
	if err != nil {
		return ShipmentSpec{}, err
	}
	return spec, nil
}

func DecodeShipmentCommand(raw []byte) (ShipmentCommand, error) {
	var c ShipmentCommand
	if len(raw) == 0 || len(raw) > MaxLedgerCommandBytes || canonical.ValidateUniqueJSONKeys(raw) != nil || json.Unmarshal(raw, &c) != nil || c.validate() != nil {
		return ShipmentCommand{}, ErrLedgerRule
	}
	// After domain validation, the non-optional fields and non-zero optional
	// fields form the only valid wire shape for the requested operation.
	var canonicalFields map[string]json.RawMessage
	if json.Unmarshal(ledgerJSON(c), &canonicalFields) != nil {
		return ShipmentCommand{}, ErrLedgerRule
	}
	required := make([]string, 0, len(canonicalFields))
	for name := range canonicalFields {
		required = append(required, name)
	}
	if _, err := exactLedgerObject(raw, required); err != nil {
		return ShipmentCommand{}, ErrLedgerRule
	}
	return c, nil
}

func ListenShipmentHTTP(ledger *ShipmentLedger, bind string) (*LedgerHTTPServer, error) {
	if ledger == nil {
		return nil, errors.New("shipment HTTP requires a local ledger")
	}
	return listenDomainLedgerHTTP[ShipmentCommand, ShipmentPreview, ShipmentState, ShipmentEvent](ledger, bind, DecodeShipmentCommand)
}
