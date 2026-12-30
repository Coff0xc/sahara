package world

import "context"

const printDatabase = "printing-ledger.db"
const printApplicationID = 0x5348504c // SHPL

type PrintEvent struct {
	WorldID        string       `json:"world_id"`
	Sequence       int64        `json:"sequence"`
	Actor          string       `json:"actor"`
	Role           LedgerRole   `json:"role"`
	Command        PrintCommand `json:"command"`
	EffectiveAt    int64        `json:"effective_at_unix_seconds"`
	ObservedAt     int64        `json:"observed_at_unix_nanoseconds"`
	ChangedObjects []string     `json:"changed_objects"`
	BeforeSHA256   string       `json:"before_sha256"`
	AfterSHA256    string       `json:"after_sha256"`
	PreviousSHA256 string       `json:"previous_sha256"`
	SHA256         string       `json:"sha256"`
}

func (event PrintEvent) digest() string { event.SHA256 = ""; return ledgerDigest(event) }

func printingEvent(r domainReceipt[PrintCommand]) PrintEvent {
	return PrintEvent{WorldID: r.WorldID, Sequence: r.Sequence, Actor: r.Actor, Role: r.Role, Command: r.Command, EffectiveAt: r.EffectiveAt, ObservedAt: r.ObservedAt,
		ChangedObjects: r.Changed, BeforeSHA256: r.BeforeSHA256, AfterSHA256: r.AfterSHA256, PreviousSHA256: r.PreviousSHA256, SHA256: r.SHA256}
}

func (event PrintEvent) ledgerReceipt() domainReceipt[PrintCommand] {
	return domainReceipt[PrintCommand]{WorldID: event.WorldID, Sequence: event.Sequence, Actor: event.Actor, Role: event.Role, Command: event.Command, EffectiveAt: event.EffectiveAt, ObservedAt: event.ObservedAt,
		Changed: event.ChangedObjects, BeforeSHA256: event.BeforeSHA256, AfterSHA256: event.AfterSHA256, PreviousSHA256: event.PreviousSHA256, SHA256: event.SHA256}
}

type PrintPreview struct {
	WorldID        string       `json:"world_id"`
	Actor          string       `json:"actor"`
	Role           LedgerRole   `json:"role"`
	Command        PrintCommand `json:"command"`
	BeforeSHA256   string       `json:"before_sha256"`
	AfterSHA256    string       `json:"after_sha256"`
	ChangedObjects []string     `json:"changed_objects"`
	NextState      PrintState   `json:"next_state"`
}

type PrintLedger struct {
	*domainLedger[PrintSpec, PrintState, PrintCommand, PrintEvent]
}

var printDomain = domainLedgerSpec[PrintSpec, PrintState, PrintCommand, PrintEvent]{filename: printDatabase, applicationID: printApplicationID, version: PrintVersion,
	initialize: initializePrint, validate: validatePrintState, reduce: reducePrint, event: printingEvent}

func CreatePrint(ctx context.Context, dir string, spec PrintSpec, tokens map[string]string) (*PrintLedger, error) {
	ledger, err := createDomainLedger(ctx, dir, spec, tokens, printDomain)
	if err != nil {
		return nil, err
	}
	return &PrintLedger{ledger}, nil
}
func OpenPrint(ctx context.Context, dir string) (*PrintLedger, error) {
	ledger, err := openDomainLedger(ctx, dir, printDomain)
	if err != nil {
		return nil, err
	}
	return &PrintLedger{ledger}, nil
}

// The customer projection includes only that synthetic customer's order
// quantities and status, their identity, and the public synthetic catalog.
// Paper stock, operator assignments, production batches and quality records
// remain with operational and audit roles. Digests cover the full authority.
func printCustomerView(state PrintState, customer string) PrintState {
	actor := state.Actors[state.actorIndex(customer)]
	orders := []PrintOrder{}
	for _, order := range state.Orders {
		if order.CustomerID == customer {
			orders = append(orders, order)
		}
	}
	state.Actors, state.Orders = []LedgerActor{actor}, orders
	state.Materials, state.Lines, state.Batches = []PrintMaterial{}, []PrintLine{}, []PrintBatch{}
	return state
}

func (ledger *PrintLedger) Snapshot(ctx context.Context, cred LedgerCredential) (PrintState, error) {
	state, err := ledger.domainLedger.Snapshot(ctx, cred)
	if err != nil {
		return PrintState{}, err
	}
	actor, found := state.ledgerActor(cred.Actor)
	if !found {
		return PrintState{}, ErrLedgerPermission
	}
	if actor.Role == PrintCustomer {
		state = printCustomerView(state, actor.ID)
	}
	return state, nil
}

func (ledger *PrintLedger) Preview(ctx context.Context, cred LedgerCredential, cmd PrintCommand) (PrintPreview, error) {
	p, err := ledger.preview(ctx, cred, cmd)
	if err != nil {
		return PrintPreview{}, err
	}
	if p.Role == PrintCustomer {
		p.NextState = printCustomerView(p.NextState, p.Actor)
	}
	return PrintPreview{WorldID: p.WorldID, Actor: p.Actor, Role: p.Role, Command: p.Command, BeforeSHA256: p.BeforeSHA256, AfterSHA256: p.AfterSHA256, ChangedObjects: p.Changed, NextState: p.NextState}, nil
}
