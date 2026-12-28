package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"time"

	"github.com/Coff0xc/sahara/internal/study"
	"github.com/Coff0xc/sahara/pkg/trialprotocol"
)

// runTrialNormalObservations produces only local synthetic fixture observations.
// The separate adapter still handles enrollment, signing and durable receipts.
func runTrialNormalObservations(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	flags := flag.NewFlagSet("trial normal-observations", flag.ContinueOnError)
	flags.SetOutput(stderr)
	task := flags.String("task", "", "registered synthetic task ID")
	output := flags.String("output", "", "new NDJSON observations path")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 || *task == "" || *output == "" {
		return errors.New("trial normal-observations requires --task ID --output FILE")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	var buffer bytes.Buffer
	encoder := json.NewEncoder(&buffer)
	now := time.Now().UTC().Round(0)
	for _, arm := range []string{trialprotocol.ArmControl, trialprotocol.ArmTreatment} {
		outcome, err := study.NormalFixtureOutcome(*task, arm)
		if err != nil {
			return err
		}
		for _, entry := range []struct{ stage, action string }{{trialprotocol.StageTaskStarted, "normal-start"}, {trialprotocol.StageTaskCompleted, outcome}} {
			observation := adapterObservation{ObservationID: arm + "-" + entry.stage, Arm: arm, ExecutionID: "fixture-" + arm, Stage: entry.stage, Action: entry.action, EvidenceMethod: trialprotocol.MethodRuntimeCallback, EvidenceReference: study.NormalTaskCatalogRevision + ":" + *task, ObservedAt: now}
			if err := encoder.Encode(observation); err != nil {
				return err
			}
		}
	}
	if err := writeExclusiveFile(*output, buffer.Bytes()); err != nil {
		return err
	}
	_, err := fmt.Fprintln(stdout, "Created paired local synthetic observations for "+*task+". Submit with sahara trial adapter.")
	return err
}
