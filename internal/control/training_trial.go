package control

import (
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/Coff0xc/sahara/internal/api"
	"github.com/Coff0xc/sahara/internal/casework"
	"github.com/Coff0xc/sahara/internal/operator"
	"github.com/Coff0xc/sahara/internal/store"
	"github.com/Coff0xc/sahara/internal/study"
	"github.com/google/uuid"
)

type timelineAttempt struct {
	study.TimelineAnswer
	Started int64  `json:"started_ms"`
	Subject string `json:"subject"`
}

type timelineResult struct {
	Pin       string                   `json:"plan_sha256"`
	Seats     int                      `json:"seats"`
	Limit     int                      `json:"limit_ms"`
	Attempt   string                   `json:"attempt,omitempty"`
	Order     int                      `json:"order,omitempty"`
	Remaining int                      `json:"remaining_ms,omitempty"`
	Card      *study.TimelineCard      `json:"card,omitempty"`
	Failed    bool                     `json:"failed,omitempty"`
	Done      bool                     `json:"done,omitempty"`
	Report    *study.ProductComparison `json:"report,omitempty"`
}

func timelineManifest() string {
	digest := sha256.New()
	for _, name := range []string{"web/training.js", "web/workflow-timeline.js", "web/workflow-replay.js", "web/findings.js"} {
		data, err := assets.ReadFile(name)
		if err != nil {
			return ""
		}
		fmt.Fprintf(digest, "%s/%x", name, sha256.Sum256(data))
	}
	return fmt.Sprintf("%x", digest.Sum(nil))
}

// An audit transaction assigns one slot per account, serializes duplicate
// clicks and binds both timed responses to the same preregistered build.
// The generic training exercise remains stateless and can be cleared.
func (s *Server) timelineTrial(w http.ResponseWriter, r *http.Request, in trainingRequest) {
	ctx := r.Context()
	if in.Action == "timeline_register" {
		if in.Seats < 2 || in.Seats > 64 || in.Seats%2 != 0 {
			api.Error(w, 422, "invalid_seat_count")
			return
		}
	} else if len(in.Pin) != 64 || in.Action == "timeline_answer" && (!casework.ValidID(in.Run) || len(in.Answers) != 1 || !slices.Contains([]string{"linked", "separate", "unknown", "failed"}, in.Answers[0])) {
		api.Error(w, 422, "invalid_trial_response")
		return
	}
	owner := store.LegacyCaseOwner
	if session, ok := ctx.Value(operatorSessionKey{}).(operator.Session); ok {
		owner = session.Account.ID
	}
	out := timelineResult{Pin: in.Pin, Seats: in.Seats}
	manifest := timelineManifest()
	err := s.Store.Write(ctx, func(tx *sql.Tx) error {
		create := in.Action == "timeline_register"
		var id string
		version := Version
		if !create {
			var savedManifest, savedVersion string
			err := tx.QueryRowContext(ctx, `SELECT json_extract(detail,'$.trial'),json_extract(detail,'$.seats'),json_extract(detail,'$.manifest'),json_extract(detail,'$.version') FROM audit
 WHERE action='timeline_trial_register' AND json_extract(detail,'$.plan_sha256')=? ORDER BY id DESC LIMIT 1`, in.Pin).Scan(&id, &out.Seats, &savedManifest, &savedVersion)
			if errors.Is(err, sql.ErrNoRows) {
				return store.ErrStateConflict
			}
			if err != nil {
				return err
			}
			// Historical reports keep the registered renderer digest. New
			// responses must always come from the exact registered build.
			if in.Action == "timeline_report" {
				manifest, version = savedManifest, savedVersion
			}
		} else {
			id = strings.ReplaceAll(uuid.NewString(), "-", "")
		}
		trial, err := study.NewTimelineTrial(id, version, manifest, out.Seats)
		if err != nil {
			return err
		}
		plan, err := trial.Compare(nil, true)
		if err != nil {
			return err
		}
		out.Limit = trial.Limit()
		if create {
			out.Pin = plan.InputSHA256["plan"]
			out.Report = &plan
			return s.Store.Audit(ctx, tx, "timeline_trial_register", map[string]any{"trial": id, "seats": out.Seats, "plan_sha256": out.Pin, "truth_sha256": plan.InputSHA256["truth"], "manifest": manifest, "version": Version, "limit_ms": out.Limit, "goal": plan.Goal})
		}
		if plan.InputSHA256["plan"] != in.Pin {
			return store.ErrStateConflict
		}
		rows, err := tx.QueryContext(ctx, `SELECT action,json_extract(detail,'$.attempt') FROM audit
 WHERE action IN ('timeline_trial_open','timeline_trial_answer') AND json_extract(detail,'$.plan_sha256')=? ORDER BY id`, in.Pin)
		if err != nil {
			return err
		}
		defer rows.Close()
		subject := fmt.Sprintf("%x", sha256.Sum256([]byte(id+"/"+owner)))
		var own timelineAttempt
		var submitted bool
		var attempts []timelineAttempt
		answers := map[string]study.TimelineAnswer{}
		assigned := 0
		for rows.Next() {
			var action, data string
			if err = rows.Scan(&action, &data); err != nil {
				return err
			}
			var record timelineAttempt
			if err = json.Unmarshal([]byte(data), &record); err != nil {
				return err
			}
			if action == "timeline_trial_open" {
				attempts = append(attempts, record)
				assigned = max(assigned, record.Seat)
			} else {
				answers[record.Attempt] = record.TimelineAnswer
			}
			if record.Subject == subject {
				own = record
				submitted = action == "timeline_trial_answer"
			}
		}
		if err = rows.Err(); err != nil {
			return err
		}
		now := time.Now().UnixMilli()
		if in.Action == "timeline_report" {
			var observations []study.TimelineAnswer
			for _, a := range attempts {
				row, ok := answers[a.Attempt]
				if !ok {
					if now-a.Started < int64(out.Limit) {
						continue
					}
					row = a.TimelineAnswer
					row.Elapsed = out.Limit
				}
				observations = append(observations, row)
			}
			report, err := trial.Compare(observations, false)
			if err != nil {
				return err
			}
			out.Report = &report
			return s.Store.Audit(ctx, tx, "timeline_trial_report", map[string]any{"plan_sha256": out.Pin, "pairs": report.Pairs, "inputs": report.InputSHA256})
		}
		write := func(action string) error {
			return s.Store.Audit(ctx, tx, action, map[string]any{"plan_sha256": out.Pin, "attempt": own})
		}
		if in.Action == "timeline_answer" {
			if own.Attempt != in.Run || submitted || own.Started > now {
				return store.ErrStateConflict
			}
			own.Elapsed = max(1, min(int(now-own.Started), out.Limit))
			out.Failed = own.Elapsed >= out.Limit || in.Answers[0] == "failed"
			if !out.Failed {
				own.Answer = in.Answers[0]
			}
			out.Order, out.Done = own.Order, own.Order == 2
			return write("timeline_trial_answer")
		}
		if submitted && own.Order == 2 {
			out.Done = true
			return nil
		}
		if own.Seat == 0 || submitted {
			if own.Seat == 0 {
				own.Seat = assigned + 1
			}
			if own.Seat > out.Seats {
				return store.ErrStateConflict
			}
			own = timelineAttempt{TimelineAnswer: study.TimelineAnswer{Seat: own.Seat, Order: own.Order + 1, Attempt: uuid.NewString()}, Started: now, Subject: subject}
			if err = write("timeline_trial_open"); err != nil {
				return err
			}
		}
		if own.Started > now {
			return store.ErrStateConflict
		}
		out.Order, out.Attempt = own.Order, own.Attempt
		out.Remaining = max(0, out.Limit-int(now-own.Started))
		if out.Remaining > 0 {
			card := trial.Card(own.Seat, own.Order)
			out.Card = &card
		} else {
			out.Failed = true
		}
		return nil
	})
	if err != nil {
		s.operationsError(w, err)
		return
	}
	api.JSON(w, 200, out)
}
