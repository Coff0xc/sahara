package store

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"time"

	"github.com/Coff0xc/sahara/internal/enterprise"
)

// Only approval metadata and hashes are retained. A publisher must supply
// the original input for the server to independently compile a trial.
const placementSchema = `CREATE TABLE IF NOT EXISTS enterprise_release_reviews(
 id TEXT PRIMARY KEY, review BLOB NOT NULL,
 stage TEXT NOT NULL CHECK(stage IN ('review','trial','promote','rollback')),
 revision INTEGER NOT NULL CHECK(revision>=0));`

type PlacementReview struct {
	Zones           string             `json:"zone_policy"`
	ID              string             `json:"review_id"`
	Home            enterprise.Binding `json:"home"`
	Reviewer        string             `json:"reviewer"`
	AccountRevision int                `json:"reviewer_revision"`
	Policy          string             `json:"policy_sha256"`
	Directory       int                `json:"directory_revision"`
	Base            int                `json:"base"`
	Canary          string             `json:"canary"`
	Plan            string             `json:"plan_sha256"`
	Input           string             `json:"request_sha256"`
	Material        string             `json:"cards_sha256"`
	Expires         int64              `json:"expires_at"`
}

type PlacementGuard struct {
	Review  PlacementReview
	Recheck func(PlacementReview) error
}

type PlacementReceipt struct {
	PlacementReview
	Stage    string `json:"stage"`
	Revision int    `json:"revision"`
}

// This covers the full frozen server plan, including unselected cards.
func PlacementMaterial(before, after []ReleaseCard, canary string) string {
	raw, err := json.Marshal(struct {
		Before, After []ReleaseCard
		Canary        string
	}{before, after, canary})
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func readPlacement(ctx context.Context, tx *sql.Tx, id string) (PlacementReceipt, error) {
	var a PlacementReceipt
	var raw []byte
	var exists bool
	if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM sqlite_schema WHERE type='table' AND name='enterprise_release_reviews')").Scan(&exists); err != nil {
		return a, err
	}
	if !exists {
		return a, ErrReleaseConflict
	}
	err := tx.QueryRowContext(ctx, "SELECT review,stage,revision FROM enterprise_release_reviews WHERE id=?", id).Scan(&raw, &a.Stage, &a.Revision)
	if errors.Is(err, sql.ErrNoRows) {
		return a, ErrReleaseConflict
	}
	if err != nil {
		return a, err
	}
	if json.Unmarshal(raw, &a.PlacementReview) != nil || a.ID != id {
		return PlacementReceipt{}, ErrReleaseConflict
	}
	return a, nil
}

func (s *Store) Placement(ctx context.Context, b enterprise.Binding, id string) (PlacementReceipt, error) {
	var a PlacementReceipt
	err := s.Read(ctx, func(tx *sql.Tx) error {
		if err := requireEnterpriseHome(ctx, tx, b, false); err != nil {
			return err
		}
		var err error
		a, err = readPlacement(ctx, tx, id)
		if err == nil && a.Home != b {
			return enterprise.ErrScope
		}
		return err
	})
	if err != nil {
		return PlacementReceipt{}, err
	}
	return a, nil
}

func checkPlacementBase(ctx context.Context, tx *sql.Tx, r PlacementReview) error {
	d, _, _, err := readDirectory(ctx, tx, r.Home)
	if err != nil {
		return err
	}
	if d.Revision != r.Directory || d.Plan != r.Base || r.Directory < 1 {
		return ErrReleaseConflict
	}
	plan, live, err := liveDirectory(ctx, tx)
	if err != nil {
		return err
	}
	v, err := enterprise.Project(r.Home, d, plan, live, nil)
	if err != nil || v.Changed || plan != r.Base {
		return ErrReleaseConflict
	}
	return nil
}

func (s *Store) ApprovePlacement(ctx context.Context, g PlacementGuard) error {
	r := g.Review
	actor, _ := ctx.Value(actorKey{}).(auditActor)
	if actor.Role != "approver" || actor.Reference == "" || actor.ID != "operator:"+r.Reviewer || r.AccountRevision < 1 || g.Recheck == nil || r.ID == "" || r.Canary == "" || len(r.Policy) != 64 || len(r.Material) != 64 || len(r.Plan) != 64 || len(r.Input) != 64 {
		return enterprise.ErrPolicy
	}
	raw, err := json.Marshal(r)
	if err != nil {
		return err
	}
	return s.Write(ctx, func(tx *sql.Tx) error {
		if err := checkPlacementBase(ctx, tx, r); err != nil {
			return err
		}
		if err := s.managementSchema(ctx, tx, placementSchema, "enterprise_release_reviews"); err != nil {
			return err
		}
		if err := g.Recheck(r); err != nil {
			return err
		}
		if time.Now().Unix() >= r.Expires {
			return ErrReleaseConflict
		}
		if _, err := tx.ExecContext(ctx, "INSERT INTO enterprise_release_reviews(id,review,stage,revision) VALUES(?,?,'review',?)", r.ID, raw, r.Base); err != nil {
			return err
		}
		return s.Audit(ctx, tx, "enterprise_release_reviewed", map[string]any{"review": r})
	})
}

// Called within the same write transaction as head CAS, generation checks,
// release history, audit and projection queue. No separate network delivery.
func (s *Store) advancePlacement(ctx context.Context, tx *sql.Tx, c ReleaseCommand) error {
	guard := c.Placement
	actor, _ := ctx.Value(actorKey{}).(auditActor)
	r := guard.Review
	if actor.Role != "publisher" || actor.Reference == "" || actor.ID == "operator:"+r.Reviewer || actor.ID != c.Owner || guard.Recheck == nil {
		return enterprise.ErrPolicy
	}
	old, err := readPlacement(ctx, tx, r.ID)
	if err != nil {
		return err
	}
	if old.PlacementReview != r || old.Revision != c.Expected {
		return ErrReleaseConflict
	}
	if err = requireEnterpriseHome(ctx, tx, r.Home, false); err != nil {
		return err
	}
	switch c.Action {
	case "trial":
		if old.Stage != "review" || r.Base != c.Expected || r.Canary != c.TrialNode {
			return ErrReleaseConflict
		}
		if err = checkPlacementBase(ctx, tx, r); err != nil {
			return err
		}
		var raw []byte
		current := []ReleaseCard{}
		if r.Base != 0 {
			if err = tx.QueryRowContext(ctx, "SELECT cards FROM swarm_plans WHERE revision=?", r.Base).Scan(&raw); err != nil {
				return err
			}
			if json.Unmarshal(raw, &current) != nil {
				return ErrReleaseConflict
			}
		}
		if PlacementMaterial(current, c.Desired, r.Canary) != r.Material {
			return ErrReleaseConflict
		}
	case "promote", "rollback":
		if old.Stage != "trial" || r.Base+1 != c.Expected {
			return ErrReleaseConflict
		}
		if c.Action == "promote" {
			d, _, _, err := readDirectory(ctx, tx, r.Home)
			if err != nil {
				return err
			}
			if d.Revision != r.Directory {
				return ErrReleaseConflict
			}
		}
	default:
		return ErrReleaseConflict
	}
	if err = guard.Recheck(r); err != nil {
		return err
	}
	if c.Action != "rollback" && time.Now().Unix() >= r.Expires {
		return ErrReleaseConflict
	}
	_, err = tx.ExecContext(ctx, "UPDATE enterprise_release_reviews SET stage=?,revision=? WHERE id=?", c.Action, c.Expected+1, r.ID)
	if err != nil {
		return err
	}
	return s.Audit(ctx, tx, "enterprise_release_advanced", map[string]any{"review": r.ID, "digest": r.Plan, "stage": c.Action, "revision": c.Expected + 1, "site": r.Home.Site, "canary": r.Canary})
}
