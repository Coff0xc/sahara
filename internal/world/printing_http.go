package world

import (
	"encoding/json"
	"errors"

	"github.com/Coff0xc/sahara/internal/canonical"
)

func DecodePrintSpec(raw []byte) (PrintSpec, error) {
	var spec PrintSpec
	if len(raw) == 0 || len(raw) > 64<<10 || canonical.ValidateUniqueJSONKeys(raw) != nil || json.Unmarshal(raw, &spec) != nil {
		return PrintSpec{}, ErrLedgerRule
	}
	fields, err := exactLedgerObject(raw, []string{"version", "world_id", "site", "clock_unix_seconds", "materials", "products", "lines", "actors"})
	if err != nil {
		return PrintSpec{}, err
	}
	for _, group := range []struct {
		key      string
		required []string
		count    int
	}{
		{"materials", []string{"id", "sheets"}, len(spec.Materials)},
		{"products", []string{"id", "material_id", "line_class", "sheets_per_unit", "minutes_per_unit"}, len(spec.Products)},
		{"lines", []string{"id", "class", "operator_id"}, len(spec.Lines)},
		{"actors", []string{"id", "role"}, len(spec.Actors)},
	} {
		var rows []json.RawMessage
		if json.Unmarshal(fields[group.key], &rows) != nil || len(rows) != group.count {
			return PrintSpec{}, ErrLedgerRule
		}
		for _, row := range rows {
			if _, err := exactLedgerObject(row, group.required); err != nil {
				return PrintSpec{}, err
			}
		}
	}
	return spec, nil
}

func DecodePrintCommand(raw []byte) (PrintCommand, error) {
	var cmd PrintCommand
	fields, err := decodeLedgerFields(raw, []string{"id", "action", "expected_world_revision", "order_id", "expected_order_revision", "product_id", "units", "deadline_unix_seconds", "batch_id", "expected_batch_revision", "line_id", "start_unix_seconds", "accepted_units", "advance_to_unix_seconds", "target_actor"})
	if err != nil || json.Unmarshal(raw, &cmd) != nil || cmd.validate() != nil {
		return PrintCommand{}, ErrLedgerRule
	}
	required := []string{"id", "action", "expected_world_revision"}
	switch cmd.Action {
	case PrintRequest:
		required = append(required, "order_id", "product_id", "units", "deadline_unix_seconds")
	case PrintScheduleBatch:
		required = append(required, "order_id", "expected_order_revision", "batch_id", "line_id", "units", "start_unix_seconds")
	case PrintApprove, PrintDecline, PrintDeliver, PrintCancelOrder:
		required = append(required, "order_id", "expected_order_revision")
	case PrintStartBatch, PrintFinishBatch, PrintCancelBatch:
		required = append(required, "batch_id", "expected_batch_revision")
	case PrintInspect:
		required = append(required, "batch_id", "expected_batch_revision", "accepted_units")
	case PrintAdvance:
		required = append(required, "advance_to_unix_seconds")
	case PrintRevoke:
		required = append(required, "target_actor")
	}
	if !exactLedgerFields(fields, required) {
		return PrintCommand{}, ErrLedgerRule
	}
	return cmd, nil
}

func ListenPrintHTTP(ledger *PrintLedger, bind string) (*LedgerHTTPServer, error) {
	if ledger == nil {
		return nil, errors.New("printing HTTP requires a local ledger")
	}
	return listenDomainLedgerHTTP[PrintCommand, PrintPreview, PrintState, PrintEvent](ledger, bind, DecodePrintCommand)
}
