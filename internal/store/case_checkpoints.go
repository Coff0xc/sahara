package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Coff0xc/sahara/internal/casework"
	"github.com/Coff0xc/sahara/internal/job"
	"github.com/Coff0xc/sahara/internal/scenario"
)

func caseCheckpoints(ctx context.Context, tx *sql.Tx, facts []casework.Fact) ([]casework.BusinessCheckpoint, error) {
	var checkpoints []casework.BusinessCheckpoint
	for _, fact := range casework.CheckpointCandidates(facts) {
		proof := fact.Business
		scenarioID, revisionText, ok := strings.Cut(fact.ScenarioVersion, "@")
		revision, err := strconv.Atoi(revisionText)
		if !ok || err != nil || proof.Revision <= 1 {
			continue
		}
		var raw string
		item := casework.BusinessCheckpoint{Event: fact.ID}
		err = tx.QueryRowContext(ctx, `SELECT bundle_sha256,workflow_sha256,definition
		   FROM scenario_workflow_releases WHERE scenario_id=? AND revision=?`,
			scenarioID, revision).Scan(&item.Bundle, &item.Workflow, &raw)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return nil, err
		}
		var definition job.Definition
		if err := json.Unmarshal([]byte(raw), &definition); err != nil {
			return nil, err
		}
		world := definition.Enterprise
		if world == nil || !world.Input.Rolling || len(world.Events) == 0 ||
			proof.Revision <= world.Events[len(world.Events)-1].Revision ||
			scenario.WorkflowDigest(&definition) != item.Workflow {
			continue
		}
		// The retained snapshot time already accounts for SSH lag. Rebuild the
		// live state at that historical instant using the immutable release.
		view, rev := world.ProjectAt("http", time.UnixMilli(proof.SnapshotMS))
		reconstructed := casework.ProjectBusiness(job.Object{
			Generation: proof.Generation, Revision: rev, Business: &view,
		}, fact.Received, proof.ReplyStatus)
		if reconstructed != nil && *reconstructed == *proof {
			checkpoints = append(checkpoints, item)
		}
	}
	slices.SortFunc(checkpoints, func(a, b casework.BusinessCheckpoint) int { return strings.Compare(a.Event, b.Event) })
	return checkpoints, nil
}
