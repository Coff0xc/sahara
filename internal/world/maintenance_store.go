package world

import "context"

const maintenanceDatabase = "maintenance-ledger.db"
const maintenanceApplicationID = 0x53484d4c // SHML

type MaintenanceEvent struct {
	WorldID        string             `json:"world_id"`
	Sequence       int64              `json:"sequence"`
	Actor          string             `json:"actor"`
	Role           LedgerRole         `json:"role"`
	Command        MaintenanceCommand `json:"command"`
	EffectiveAt    int64              `json:"effective_at_unix_seconds"`
	ObservedAt     int64              `json:"observed_at_unix_nanoseconds"`
	ChangedTickets []string           `json:"changed_tickets"`
	BeforeSHA256   string             `json:"before_sha256"`
	AfterSHA256    string             `json:"after_sha256"`
	PreviousSHA256 string             `json:"previous_sha256"`
	SHA256         string             `json:"sha256"`
}

func (event MaintenanceEvent) digest() string { event.SHA256 = ""; return ledgerDigest(event) }

func maintenanceEvent(r domainReceipt[MaintenanceCommand]) MaintenanceEvent {
	return MaintenanceEvent{WorldID: r.WorldID, Sequence: r.Sequence, Actor: r.Actor, Role: r.Role,
		Command: r.Command, EffectiveAt: r.EffectiveAt, ObservedAt: r.ObservedAt, ChangedTickets: r.Changed,
		BeforeSHA256: r.BeforeSHA256, AfterSHA256: r.AfterSHA256, PreviousSHA256: r.PreviousSHA256, SHA256: r.SHA256}
}

func (event MaintenanceEvent) ledgerReceipt() domainReceipt[MaintenanceCommand] {
	return domainReceipt[MaintenanceCommand]{WorldID: event.WorldID, Sequence: event.Sequence, Actor: event.Actor, Role: event.Role,
		Command: event.Command, EffectiveAt: event.EffectiveAt, ObservedAt: event.ObservedAt, Changed: event.ChangedTickets,
		BeforeSHA256: event.BeforeSHA256, AfterSHA256: event.AfterSHA256, PreviousSHA256: event.PreviousSHA256, SHA256: event.SHA256}
}

type MaintenancePreview struct {
	WorldID        string             `json:"world_id"`
	Actor          string             `json:"actor"`
	Role           LedgerRole         `json:"role"`
	Command        MaintenanceCommand `json:"command"`
	BeforeSHA256   string             `json:"before_sha256"`
	AfterSHA256    string             `json:"after_sha256"`
	ChangedTickets []string           `json:"changed_tickets"`
	NextState      MaintenanceState   `json:"next_state"`
}

type MaintenanceLedger struct {
	*domainLedger[MaintenanceSpec, MaintenanceState, MaintenanceCommand, MaintenanceEvent]
}

var maintenanceDomain = domainLedgerSpec[MaintenanceSpec, MaintenanceState, MaintenanceCommand, MaintenanceEvent]{
	filename: maintenanceDatabase, applicationID: maintenanceApplicationID, version: MaintenanceVersion,
	initialize: initializeMaintenance, validate: validateMaintenanceState, reduce: reduceMaintenance, event: maintenanceEvent,
}

func CreateMaintenance(ctx context.Context, dir string, spec MaintenanceSpec, tokens map[string]string) (*MaintenanceLedger, error) {
	ledger, err := createDomainLedger(ctx, dir, spec, tokens, maintenanceDomain)
	if err != nil {
		return nil, err
	}
	return &MaintenanceLedger{ledger}, nil
}

func OpenMaintenance(ctx context.Context, dir string) (*MaintenanceLedger, error) {
	ledger, err := openDomainLedger(ctx, dir, maintenanceDomain)
	if err != nil {
		return nil, err
	}
	return &MaintenanceLedger{ledger}, nil
}

func (ledger *MaintenanceLedger) Preview(ctx context.Context, cred LedgerCredential, cmd MaintenanceCommand) (MaintenancePreview, error) {
	p, err := ledger.preview(ctx, cred, cmd)
	if err != nil {
		return MaintenancePreview{}, err
	}
	return MaintenancePreview{WorldID: p.WorldID, Actor: p.Actor, Role: p.Role, Command: p.Command,
		BeforeSHA256: p.BeforeSHA256, AfterSHA256: p.AfterSHA256, ChangedTickets: p.Changed, NextState: p.NextState}, nil
}
