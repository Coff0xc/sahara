package control

import (
	"context"
	"database/sql"
	"time"

	"github.com/Coff0xc/sahara/internal/model"
	"github.com/Coff0xc/sahara/internal/store"
)

// Count accepted preflights, not ledger commits. This query is local to one
// control store. Neither individual observations nor unrecognized labels
// cross the aggregation boundary. Omitted groups have no usable observations.
func sceneActivity(ctx context.Context, tx *sql.Tx, now time.Time) (map[string][3]int, error) {
	rows, err := tx.QueryContext(ctx, `
 WITH recent AS (
  SELECT json_extract(response,'$.simflow.group') AS industry,
         json_extract(response,'$.simflow.action') IN ('list','history') AS reading,
         json_extract(response,'$.simflow.status')=200 AS accepted
  FROM events WHERE created>? AND created<=? AND target='simflow'
  AND CASE WHEN json_valid(response) THEN
   json_extract(response,'$.simflow.kind')='business'
   AND json_type(response,'$.simflow.replayed')='false'
   AND json_extract(response,'$.simflow.entry') IN ('http','mcp')
   AND json_extract(response,'$.simflow.status') IN (200,400,404,409,429)
  END
 )
 SELECT industry,sum(accepted AND reading),sum(accepted AND NOT reading),sum(NOT accepted)
 FROM recent WHERE industry IN ('manufacturing','logistics','hospitality','support','commerce','operations')
 GROUP BY industry`, model.Epoch(now.Add(-time.Hour)), model.Epoch(now))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := make(map[string][3]int)
	for rows.Next() {
		var group string
		var counts [3]int
		if err = rows.Scan(&group, &counts[0], &counts[1], &counts[2]); err != nil {
			return nil, err
		}
		result[group] = sceneBands(counts)
	}
	return result, rows.Err()
}

func sceneBands(counts [3]int) [3]int {
	for i, count := range counts {
		band := 0
		for _, threshold := range [...]int{1, 2, 6, 21, 101} {
			if count >= threshold {
				band++
			}
		}
		counts[i] = band
	}
	return counts
}

func sceneConfirmed(ctx context.Context, tx *sql.Tx, now time.Time) (map[string][3]int, map[string][3]int, error) {
	committed, err := store.SceneCommitCounts(ctx, tx, now)
	if err != nil {
		return nil, nil, err
	}
	reviews, err := store.SceneReviewCounts(ctx, tx, now)
	if err != nil {
		return nil, nil, err
	}
	for group, counts := range committed {
		committed[group] = sceneBands(counts)
	}
	for group, counts := range reviews {
		reviews[group] = sceneBands(counts)
	}
	return committed, reviews, nil
}
