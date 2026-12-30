package control

import (
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Coff0xc/sahara/internal/api"
	"github.com/Coff0xc/sahara/internal/llm"
	"github.com/Coff0xc/sahara/pkg/trialprotocol"
)

type taskRating struct {
	Task     string `json:"task"`
	Decision string `json:"decision"`
	MS       int64  `json:"ms"`
}
type taskPair struct {
	Sequence   int64      `json:"sequence"`
	Version    int        `json:"version"`
	ModelFirst bool       `json:"model_first"`
	Rules      taskRating `json:"rules"`
	Model      taskRating `json:"model"`
}
type timingComparison struct {
	Pairs      int                `json:"pairs"`
	ModelFirst int                `json:"model_first"`
	Corrected  [2]int             `json:"corrected"`
	Unknown    [2]int             `json:"unknown"`
	Elapsed    [2]int64           `json:"elapsed_ms"`
	Priced     int                `json:"priced"`
	Cost       map[string]float64 `json:"cost"`
	CostSource string             `json:"cost_source"`
	PerMinute  *float64           `json:"cost_per_minute_saved"`
}

// Pair only two readings of the same stored suggestion. Elapsed times and
// review judgements are operator observations, not independent ground truth.
func (s *Server) compareReviewTasks(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Slot  int        `json:"slot"`
		Pairs []taskPair `json:"pairs"`
	}
	if !api.DecodeJSON(w, r, &in, 32<<10) {
		return
	}
	if in.Slot < 1 || in.Slot > 8 || len(in.Pairs) < 2 || len(in.Pairs) > 30 || len(in.Pairs)%2 != 0 {
		api.Error(w, 422, "invalid_pairs")
		return
	}
	ctx := r.Context()
	out := timingComparison{Pairs: len(in.Pairs), Cost: map[string]float64{}, CostSource: "provider_exchange_receipt"}
	err := s.Store.Write(ctx, func(tx *sql.Tx) error {
		valid, err := s.Store.VerifyAuditTransaction(ctx, tx)
		if err != nil {
			return err
		}
		if !valid {
			return errReviewVersion
		}
		seen := map[int64]bool{}
		for _, p := range in.Pairs {
			if p.Sequence < 1 || seen[p.Sequence] {
				return errReviewVersion
			}
			seen[p.Sequence] = true
			var raw []byte
			err := tx.QueryRowContext(ctx, `SELECT record FROM review_runs WHERE slot=? AND seq=? AND version=?`, in.Slot, p.Sequence, p.Version).Scan(&raw)
			if err != nil {
				return err
			}
			var run reviewRun
			if err := json.Unmarshal(raw, &run); err != nil {
				return err
			}
			x := run.Result
			if x.Source != "model" || !x.Reserved || x.Baseline == "" || len(x.Tasks) == 0 || p.Rules.Task != x.Baseline || p.Model.Task != x.Tasks[0] {
				return errReviewVersion
			}
			price, verified, err := s.Store.ReviewRunExchange(ctx, tx, in.Slot, p.Sequence, p.Version, raw)
			if err != nil {
				return err
			}
			if !verified {
				return errReviewVersion
			}
			if p.ModelFirst {
				out.ModelFirst++
			}
			for i, v := range []taskRating{p.Rules, p.Model} {
				if v.MS < 1 || v.MS > 86400000 || !slices.Contains([]string{"accepted", "corrected", "unknown"}, v.Decision) {
					return errReviewVersion
				}
				out.Elapsed[i] += v.MS
				if v.Decision == "corrected" {
					out.Corrected[i]++
				}
				if v.Decision == "unknown" {
					out.Unknown[i]++
				}
			}
			if price != "" {
				value, currency, ok := strings.Cut(price, " ")
				amount, err := strconv.ParseFloat(value, 64)
				if !ok || err != nil {
					return errReviewVersion
				}
				out.Priced++
				out.Cost[currency] += amount
			}
		}
		if out.ModelFirst*2 != out.Pairs {
			return errReviewVersion
		}
		delta := out.Elapsed[0] - out.Elapsed[1]
		if delta > 0 && out.Priced == out.Pairs && len(out.Cost) == 1 && out.Unknown == [2]int{} && out.Corrected[1] <= out.Corrected[0] {
			for _, amount := range out.Cost {
				per := amount * 60000 / float64(delta)
				out.PerMinute = &per
			}
		}
		raw, _ := json.Marshal(in)
		return s.Store.Audit(ctx, tx, "review_task_comparison", map[string]any{"slot": in.Slot, "input_sha256": trialprotocol.HashHex(raw), "result": out})
	})
	if errors.Is(err, errReviewVersion) || errors.Is(err, sql.ErrNoRows) {
		api.Error(w, 409, "comparison_changed")
		return
	}
	if err != nil {
		s.storageError(w, err)
		return
	}
	api.JSON(w, 200, out)
}

type advisoryCheck struct {
	Slot        int    `json:"slot"`
	Sequence    int64  `json:"sequence"`
	Event       string `json:"event"`
	Revision    string `json:"revision"`
	Product     string `json:"product_sha256"`
	Version     string `json:"version_scope"`
	Maintenance bool   `json:"maintenance"`
	Proof       string `json:"proof_sha256"`
	Impact      string `json:"impact_sha256"`
}
type advisoryDecision struct {
	advisoryCheck
	Status string `json:"status"`
	At     int64  `json:"at"`
}

// Pin the operator's inventory evidence to a still-retained event and the
// particular feed that produced this match. Do not receive the asset name.
func (s *Server) assessAdvisory(w http.ResponseWriter, r *http.Request) {
	var in advisoryCheck
	if !api.DecodeJSON(w, r, &in, 2048) {
		return
	}
	if !trialprotocol.ValidSHA256(in.Product) || !trialprotocol.ValidSHA256(in.Revision) || !trialprotocol.ValidSHA256(in.Proof) || in.Impact != "" && (!trialprotocol.ValidSHA256(in.Impact) || in.Proof == in.Impact) || !slices.Contains([]string{"unknown", "included", "excluded"}, in.Version) {
		api.Error(w, 422, "invalid_inventory")
		return
	}
	ctx := r.Context()
	decision := advisoryDecision{in, "unverified", time.Now().Unix()}
	err := s.Store.Write(ctx, func(tx *sql.Tx) error {
		var record, feed []byte
		err := tx.QueryRowContext(ctx, `SELECT r.record,c.advisories FROM review_runs r JOIN review_rules c ON c.id=r.slot AND c.version=r.version JOIN events e ON e.id=? AND e.session_id=r.session WHERE r.slot=? AND r.seq=?`, in.Event, in.Slot, in.Sequence).Scan(&record, &feed)
		if err != nil {
			return err
		}
		var run reviewRun
		if err = json.Unmarshal(record, &run); err != nil {
			return err
		}
		var items []llm.ReviewAdvisory
		if err = json.Unmarshal(feed, &items); err != nil {
			return err
		}
		if !slices.ContainsFunc(items, func(x llm.ReviewAdvisory) bool {
			raw, _ := json.Marshal(x)
			return trialprotocol.HashHex(raw) == in.Revision
		}) {
			return errReviewVersion
		}
		for _, x := range run.Result.Matches {
			if in.Event != x.Event || in.Revision != x.Revision {
				continue
			}
			switch {
			case x.ProductDigest != in.Product:
				decision.Status = "different_product"
			case in.Version == "excluded":
				decision.Status = "excluded"
			case in.Maintenance:
				decision.Status = "maintenance"
			case in.Version == "included":
				decision.Status = "in_scope"
			}
			if _, err = tx.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS advisory_checks(slot INTEGER,seq INTEGER,event TEXT REFERENCES events(id) ON DELETE CASCADE,revision TEXT,body BLOB NOT NULL,PRIMARY KEY(slot,seq,event,revision),FOREIGN KEY(slot,seq) REFERENCES review_runs(slot,seq) ON DELETE CASCADE)`); err != nil {
				return err
			}
			raw, _ := json.Marshal(decision)
			if _, err = tx.ExecContext(ctx, "INSERT OR REPLACE INTO advisory_checks VALUES (?,?,?,?,?)", in.Slot, in.Sequence, in.Event, in.Revision, raw); err != nil {
				return err
			}
			return s.Store.Audit(ctx, tx, "advisory_review", map[string]any{"slot": in.Slot, "sequence": in.Sequence, "status": decision.Status, "review_sha256": trialprotocol.HashHex(raw)})
		}
		return errReviewVersion
	})
	if errors.Is(err, errReviewVersion) || errors.Is(err, sql.ErrNoRows) {
		api.Error(w, 409, "advisory_changed")
		return
	}
	if err != nil {
		s.storageError(w, err)
		return
	}
	api.JSON(w, 200, decision)
}
