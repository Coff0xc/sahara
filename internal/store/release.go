package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"
)

const planTable = `CREATE TABLE IF NOT EXISTS swarm_plans (revision INTEGER PRIMARY KEY, cards BLOB NOT NULL);`
const swarmTables = planTable + `
CREATE TABLE IF NOT EXISTS swarm_releases(
 revision INTEGER PRIMARY KEY REFERENCES swarm_plans(revision) ON DELETE CASCADE,
 owner TEXT NOT NULL,created INTEGER NOT NULL,action TEXT NOT NULL,trial BLOB NOT NULL);
CREATE TABLE IF NOT EXISTS swarm_drafts(
 owner TEXT PRIMARY KEY, version INTEGER NOT NULL, base INTEGER NOT NULL, created INTEGER NOT NULL, cards BLOB NOT NULL);`

type ReleaseCard struct {
	Language        string   `json:"language"`
	Node            string   `json:"node"`
	Generation      int      `json:"generation"`
	RequirePurchase bool     `json:"require_purchase,omitempty"`
	RequireArtifact bool     `json:"require_artifact,omitempty"`
	X               int      `json:"x"`
	Y               int      `json:"y"`
	Services        []string `json:"services"`
}

var ErrReleaseConflict = errors.New("swarm configuration changed")

type ReleaseRecord struct {
	Revision, Draft int
	Created         int64
	Owner, Action   string
	Cards, Trial    []byte
}

type ReleaseCommand struct {
	Placement                *PlacementGuard
	EnterpriseSite           string
	Expected                 int
	Owner, Action, TrialNode string
	Cards, Desired           []ReleaseCard
	Trial                    []byte
	VerifyNode               string
	Verify                   func(WorkflowDeployment) error
}

// One read transaction for the plan, trial and optional per-operator draft.
// The old plans-only schema stays read-only until the next approved write.
func (s *Store) ReleaseHistory(ctx context.Context, owner string, limit int) ([]ReleaseRecord, *ReleaseRecord, error) {
	var result []ReleaseRecord
	var draft *ReleaseRecord
	if limit < 1 || limit > 30 {
		return nil, nil, errors.New("invalid release history limit")
	}
	err := s.Read(ctx, func(tx *sql.Tx) error {
		var plans, meta bool
		if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM sqlite_schema WHERE name='swarm_plans'), EXISTS(SELECT 1 FROM sqlite_schema WHERE name='swarm_releases')").Scan(&plans, &meta); err != nil || !plans {
			return err
		}
		query := "SELECT revision,cards,'',0,'',NULL FROM swarm_plans ORDER BY revision DESC LIMIT ?"
		if meta {
			if owner != "" {
				item := ReleaseRecord{Owner: owner, Action: "draft"}
				err := tx.QueryRowContext(ctx, "SELECT version,base,created,cards FROM swarm_drafts WHERE owner=?", owner).Scan(&item.Draft, &item.Revision, &item.Created, &item.Cards)
				if err == nil {
					draft = &item
				} else if !errors.Is(err, sql.ErrNoRows) {
					return err
				}
			}
			query = "SELECT p.revision,p.cards,coalesce(r.owner,''),coalesce(r.created,0),coalesce(r.action,''),r.trial FROM swarm_plans p LEFT JOIN swarm_releases r ON r.revision=p.revision ORDER BY p.revision DESC LIMIT ?"
		}
		rows, err := tx.QueryContext(ctx, query, limit)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var item ReleaseRecord
			if err = rows.Scan(&item.Revision, &item.Cards, &item.Owner, &item.Created, &item.Action, &item.Trial); err != nil {
				return err
			}
			result = append(result, item)
		}
		return rows.Err()
	})
	return result, draft, err
}

func checkSwarmTargets(ctx context.Context, tx *sql.Tx, cards []ReleaseCard) error {
	for _, c := range cards {
		var ok bool
		if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM nodes WHERE id=? AND version=? AND revoked=0)", c.Node, c.Generation).Scan(&ok); err != nil {
			return err
		}
		if !ok {
			return ErrReleaseConflict
		}
	}
	return nil
}

func (s *Store) prepareRelease(ctx context.Context, tx *sql.Tx, cards []ReleaseCard) error {
	if err := checkSwarmTargets(ctx, tx, cards); err != nil {
		return err
	}
	return s.managementSchema(ctx, tx, swarmTables, "swarm_plans", "swarm_releases", "swarm_drafts")
}

func (s *Store) SaveReleaseDraft(ctx context.Context, owner string, expected, version int, cards []ReleaseCard) error {
	raw, err := json.Marshal(cards)
	if err != nil {
		return err
	}
	return s.Write(ctx, func(tx *sql.Tx) error {
		if err := s.prepareRelease(ctx, tx, cards); err != nil {
			return err
		}
		var current, base int
		if err := tx.QueryRowContext(ctx, "SELECT coalesce((SELECT version FROM swarm_drafts WHERE owner=?),0),coalesce(max(revision),0) FROM swarm_plans", owner).Scan(&current, &base); err != nil {
			return err
		}
		if version != current || base != expected {
			return ErrReleaseConflict
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO swarm_drafts(owner,version,base,created,cards) VALUES(?,?,?,?,?)
 ON CONFLICT(owner) DO UPDATE SET version=excluded.version,base=excluded.base,created=excluded.created,cards=excluded.cards`, owner, version+1, expected, time.Now().Unix(), raw); err != nil {
			return err
		}
		return s.Audit(ctx, tx, "swarm_draft_saved", map[string]any{"base": base, "draft": version + 1, "nodes": len(cards)})
	})
}

func (s *Store) CommitRelease(ctx context.Context, c ReleaseCommand) error {
	raw, err := json.Marshal(c.Cards)
	if err != nil {
		return err
	}
	if !json.Valid(c.Trial) {
		return errors.New("invalid trial payload")
	}
	return s.Write(ctx, func(tx *sql.Tx) error {
		if err := s.prepareRelease(ctx, tx, c.Cards); err != nil {
			return err
		}
		if err := checkSwarmTargets(ctx, tx, c.Desired); err != nil {
			return err
		}
		if c.Action == "" || c.Action == "promote" {
			checks, err := s.releaseChecksTx(ctx, tx, c.Cards, c.EnterpriseSite)
			if err != nil {
				return err
			}
			for _, check := range checks {
				if check.Reason != "ok" {
					return ErrReleaseConflict
				}
			}
		}
		if c.Verify != nil {
			d, err := WorkflowDeploymentTx(ctx, tx, c.VerifyNode)
			if err != nil {
				return err
			}
			if err = c.Verify(d); err != nil {
				return err
			}
		}
		var head int
		if err := tx.QueryRowContext(ctx, "SELECT coalesce(max(revision),0) FROM swarm_plans").Scan(&head); err != nil {
			return err
		}
		if head != c.Expected {
			return ErrReleaseConflict
		}
		if c.Placement != nil {
			if err := s.advancePlacement(ctx, tx, c); err != nil {
				return err
			}
		}
		revision := head + 1
		if _, err := tx.ExecContext(ctx, "INSERT INTO swarm_plans(revision,cards) VALUES(?,?)", revision, raw); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, "INSERT INTO swarm_releases(revision,owner,created,action,trial) VALUES(?,?,?,?,?)", revision, c.Owner, time.Now().Unix(), c.Action, c.Trial); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, "DELETE FROM swarm_plans WHERE revision < ?", revision-29); err != nil {
			return err
		}
		if err := s.Audit(ctx, tx, "swarm_published", map[string]any{"revision": revision, "nodes": len(c.Cards), "plan": string(raw), "action": c.Action, "trial_node": c.TrialNode}); err != nil {
			return err
		}
		return s.queueManagement(ctx, tx, ManagementUpdate{Topic: "swarm", Revision: revision})
	})
}
