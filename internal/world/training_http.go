package world

import (
	"encoding/json"
	"errors"

	"github.com/Coff0xc/sahara/internal/canonical"
)

func DecodeTrainingSpec(raw []byte) (TrainingSpec, error) {
	var spec TrainingSpec
	if len(raw) == 0 || len(raw) > 64<<10 || canonical.ValidateUniqueJSONKeys(raw) != nil || json.Unmarshal(raw, &spec) != nil {
		return TrainingSpec{}, ErrLedgerRule
	}
	fields, err := exactLedgerObject(raw, []string{"version", "world_id", "site", "clock_unix_seconds", "courses", "actors"})
	if err != nil {
		return TrainingSpec{}, err
	}
	var courses, actors []json.RawMessage
	if json.Unmarshal(fields["courses"], &courses) != nil || json.Unmarshal(fields["actors"], &actors) != nil || len(courses) != len(spec.Courses) || len(actors) != len(spec.Actors) {
		return TrainingSpec{}, ErrLedgerRule
	}
	for i, rawCourse := range courses {
		course, err := exactLedgerObject(rawCourse, []string{"id", "capacity", "starts_unix_seconds", "ends_unix_seconds", "instructor_id", "assessor_id", "pass_percent", "modules"})
		if err != nil {
			return TrainingSpec{}, err
		}
		var modules []json.RawMessage
		if json.Unmarshal(course["modules"], &modules) != nil || len(modules) != len(spec.Courses[i].Modules) {
			return TrainingSpec{}, ErrLedgerRule
		}
		for _, module := range modules {
			if _, err := exactLedgerObject(module, []string{"id", "min_minutes"}); err != nil {
				return TrainingSpec{}, err
			}
		}
	}
	for _, actor := range actors {
		if _, err := exactLedgerObject(actor, []string{"id", "role"}); err != nil {
			return TrainingSpec{}, err
		}
	}
	return spec, nil
}

func DecodeTrainingCommand(raw []byte) (TrainingCommand, error) {
	var cmd TrainingCommand
	fields, err := decodeLedgerFields(raw, []string{"id", "action", "expected_world_revision", "enrollment_id", "expected_enrollment_revision", "course_id", "module_id", "score_percent", "advance_to_unix_seconds", "target_actor"})
	if err != nil || json.Unmarshal(raw, &cmd) != nil || cmd.validate() != nil {
		return TrainingCommand{}, ErrLedgerRule
	}
	required := []string{"id", "action", "expected_world_revision"}
	switch cmd.Action {
	case TrainingRequest:
		required = append(required, "enrollment_id", "course_id")
	case TrainingAdvance:
		required = append(required, "advance_to_unix_seconds")
	case TrainingRevoke:
		required = append(required, "target_actor")
	default:
		required = append(required, "enrollment_id", "expected_enrollment_revision")
		if cmd.Action == TrainingRecordProgress {
			required = append(required, "module_id")
		}
		if cmd.Action == TrainingAssess {
			required = append(required, "score_percent")
		}
	}
	if !exactLedgerFields(fields, required) {
		return TrainingCommand{}, ErrLedgerRule
	}
	return cmd, nil
}

func ListenTrainingHTTP(ledger *TrainingLedger, bind string) (*LedgerHTTPServer, error) {
	if ledger == nil {
		return nil, errors.New("training HTTP requires a local ledger")
	}
	return listenDomainLedgerHTTP[TrainingCommand, TrainingPreview, TrainingState, TrainingEvent](ledger, bind, DecodeTrainingCommand)
}
