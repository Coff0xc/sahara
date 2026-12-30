package world

import (
	"encoding/json"
	"errors"
	"slices"

	"github.com/Coff0xc/sahara/internal/canonical"
)

// DecodeMaintenanceSpec checks nested object field names before normalizing
// typed genesis records. In particular Go's case-insensitive JSON matching
// must not allow a second spelling of an asset or actor field.
func DecodeMaintenanceSpec(raw []byte) (MaintenanceSpec, error) {
	var spec MaintenanceSpec
	if len(raw) == 0 || len(raw) > 64<<10 || canonical.ValidateUniqueJSONKeys(raw) != nil || json.Unmarshal(raw, &spec) != nil {
		return spec, ErrLedgerRule
	}
	fields, err := exactLedgerObject(raw, []string{"version", "world_id", "site", "clock_unix_seconds", "assets", "actors"})
	if err != nil {
		return MaintenanceSpec{}, err
	}
	var assets, actors []json.RawMessage
	if json.Unmarshal(fields["assets"], &assets) != nil || json.Unmarshal(fields["actors"], &actors) != nil || len(assets) != len(spec.Assets) || len(actors) != len(spec.Actors) {
		return MaintenanceSpec{}, ErrLedgerRule
	}
	for _, asset := range assets {
		if _, err := exactLedgerObject(asset, []string{"id", "trade", "inspection_interval_seconds"}); err != nil {
			return MaintenanceSpec{}, err
		}
	}
	for i, actor := range actors {
		required := []string{"id", "role"}
		if spec.Actors[i].Role == maintenanceTechnician {
			required = append(required, "trade")
		}
		if _, err := exactLedgerObject(actor, required); err != nil {
			return MaintenanceSpec{}, err
		}
	}
	return spec, nil
}

func exactLedgerObject(raw []byte, required []string) (map[string]json.RawMessage, error) {
	var fields map[string]json.RawMessage
	if json.Unmarshal(raw, &fields) != nil || len(fields) != len(required) {
		return nil, ErrLedgerRule
	}
	for key, value := range fields {
		if !slices.Contains(required, key) || string(value) == "null" {
			return nil, ErrLedgerRule
		}
	}
	return fields, nil
}

// DecodeLedgerCredential is for private CLI credential documents. Tokens are
// authenticated by the domain authority, with no permissive field aliases.
func DecodeLedgerCredential(raw []byte) (LedgerCredential, error) {
	var credential LedgerCredential
	if len(raw) == 0 || len(raw) > 1024 || canonical.ValidateUniqueJSONKeys(raw) != nil || json.Unmarshal(raw, &credential) != nil {
		return credential, ErrLedgerRule
	}
	if _, err := exactLedgerObject(raw, []string{"actor", "token"}); err != nil {
		return LedgerCredential{}, err
	}
	return credential, nil
}

// DecodeMaintenanceCommand accepts only the exact fields required by the
// selected business operation, including an explicit initial world revision.
func DecodeMaintenanceCommand(raw []byte) (MaintenanceCommand, error) {
	var command MaintenanceCommand
	fields, err := decodeLedgerFields(raw, []string{"id", "action", "expected_world_revision", "ticket_id", "expected_ticket_revision", "kind", "asset_id", "requested_minutes", "deadline_unix_seconds", "technician_id", "start_unix_seconds", "work_minutes", "advance_to_unix_seconds", "target_actor"})
	if err != nil || json.Unmarshal(raw, &command) != nil || command.validate() != nil {
		return MaintenanceCommand{}, ErrLedgerRule
	}
	required := []string{"id", "action", "expected_world_revision"}
	switch command.Action {
	case MaintenanceRequest:
		required = append(required, "ticket_id", "kind", "asset_id", "requested_minutes", "deadline_unix_seconds")
	case MaintenanceAdvance:
		required = append(required, "advance_to_unix_seconds")
	case MaintenanceRevoke:
		required = append(required, "target_actor")
	default:
		required = append(required, "ticket_id", "expected_ticket_revision")
		if command.Action == MaintenanceSchedule {
			required = append(required, "technician_id", "start_unix_seconds")
		}
		if command.Action == MaintenanceFinish {
			required = append(required, "work_minutes")
		}
	}
	if !exactLedgerFields(fields, required) {
		return MaintenanceCommand{}, ErrLedgerRule
	}
	return command, nil
}

// ListenMaintenanceHTTP exposes the same local maintenance authority via
// the shared literal-loopback and credential-checked HTTP acceptor.
func ListenMaintenanceHTTP(ledger *MaintenanceLedger, bind string) (*LedgerHTTPServer, error) {
	if ledger == nil {
		return nil, errors.New("maintenance HTTP requires a local ledger")
	}
	return listenDomainLedgerHTTP[MaintenanceCommand, MaintenancePreview, MaintenanceState, MaintenanceEvent](ledger, bind, DecodeMaintenanceCommand)
}
