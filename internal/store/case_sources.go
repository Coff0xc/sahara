package store

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"github.com/Coff0xc/sahara/internal/canonical"
	"github.com/Coff0xc/sahara/internal/casework"
)

// Source decisions are append-only annotations, independent of the signed
// case revision. They can never establish a handoff or grant access to a file.
type SourceDecision struct {
	Operation string                   `json:"operation_id"`
	Revision  int                      `json:"revision"`
	Action    string                   `json:"action"`
	Withdraws string                   `json:"withdraws,omitempty"`
	Event     string                   `json:"event_id,omitempty"`
	Kind      string                   `json:"kind,omitempty"`
	Source    string                   `json:"source_id,omitempty"`
	Record    string                   `json:"record_id,omitempty"`
	Digest    string                   `json:"sha256,omitempty"`
	Analysis  *casework.AnalysisReport `json:"analysis,omitempty"`
}

type SourceReceipt struct {
	SourceDecision
	Actor string `json:"actor"`
	At    int64  `json:"at_unix_ms"`
	Hash  string `json:"audit_sha256"`
	State string `json:"state"`
}

var ErrCaseSourceIntegrity = errors.New("case source audit unavailable")
var ErrCaseSourceWatermark = errors.New("case source snapshot changed")

// The watermark commits only to the authorized case's retained fact IDs and
// signed source decisions. Independent source availability remains current on
// every page and is never asserted to be an immutable cross-store snapshot.
func (s *Store) caseSourceWatermark(ctx context.Context, record casework.Case, retained map[string]bool, items []SourceReceipt) (string, error) {
	actor, _ := ctx.Value(actorKey{}).(auditActor)
	facts := make([]string, 0, len(retained))
	for id := range retained {
		facts = append(facts, id)
	}
	slices.Sort(facts)
	history := make([]string, 0, len(items))
	for _, item := range items {
		history = append(history, item.Hash)
	}
	material, err := canonical.Marshal(map[string]any{"case_id": record.ID, "revision": record.Revision,
		"retained": facts, "history": history, "actor": actor.ID, "role": actor.Role, "reference": actor.Reference})
	if err != nil {
		return "", err
	}
	mac := hmac.New(sha256.New, s.AuditKey)
	mac.Write([]byte("sahara/case-source-watermark/v1\x00"))
	mac.Write(material)
	return hex.EncodeToString(mac.Sum(nil)), nil
}

// CaseSources reconstructs a bounded case-specific history from the same
// transaction as audit verification and the current retained case facts.
func (s *Store) CaseSources(ctx context.Context, id string, change *SourceDecision, expectedWatermark string) (casework.Case, []SourceReceipt, string, error) {
	var record casework.Case
	var watermark string
	items := []SourceReceipt{}
	err := s.Write(ctx, func(tx *sql.Tx) error {
		snapshot, err := caseSnapshot(ctx, tx, id)
		if err != nil {
			return err
		}
		record = snapshot.Case
		if valid, err := s.verifyAudit(ctx, tx); err != nil {
			return err
		} else if !valid {
			return ErrCaseSourceIntegrity
		}
		rows, err := tx.QueryContext(ctx, `SELECT detail,hash FROM audit WHERE action='case_source_decision' AND json_extract(detail,'$.case_id')=? ORDER BY id`, id)
		if err != nil {
			return err
		}
		defer rows.Close()
		active := map[string]int{}
		retained := map[string]bool{}
		for _, f := range slices.Concat(snapshot.Facts, snapshot.Related) {
			retained[f.ID] = true
		}
		for rows.Next() {
			var raw, hash string
			if err := rows.Scan(&raw, &hash); err != nil {
				return err
			}
			var d struct {
				Decision SourceDecision `json:"decision"`
				Actor    string         `json:"actor"`
				At       int64          `json:"at_unix_ms"`
			}
			if json.Unmarshal([]byte(raw), &d) != nil || d.Actor == "" || len(items) >= 2*casework.MaxSources {
				return ErrCaseSourceIntegrity
			}
			item := SourceReceipt{SourceDecision: d.Decision, Actor: d.Actor, At: d.At, Hash: hash}
			if item.Action == "withdraw" {
				index, ok := active[item.Withdraws]
				if !ok {
					return ErrCaseSourceIntegrity
				}
				items[index].State = "withdrawn"
				delete(active, item.Withdraws)
				item.State = "withdrawal"
			} else {
				active[item.Operation] = len(items)
				if !retained[item.Event] {
					item.State = "event_missing"
				} else if record.Revision != item.Revision {
					item.State = "case_revised"
				}
			}
			items = append(items, item)
		}
		if err := rows.Err(); err != nil {
			return err
		}
		if err := rows.Close(); err != nil {
			return err
		}
		if change == nil {
			watermark, err = s.caseSourceWatermark(ctx, record, retained, items)
			if err != nil {
				return err
			}
			if expectedWatermark != "" && !hmac.Equal([]byte(watermark), []byte(expectedWatermark)) {
				return ErrCaseSourceWatermark
			}
			return s.Audit(ctx, tx, "case_sources_read", map[string]any{"case_id": id, "revision": record.Revision,
				"decisions": len(items), "watermark_checked": expectedWatermark != ""})
		}
		actor, ok := ctx.Value(actorKey{}).(auditActor)
		if !ok || actor.ID == "" || change.Revision != record.Revision {
			return ErrStateConflict
		}
		count := 0
		for _, item := range items {
			if item.Operation == change.Operation {
				return ErrStateConflict
			}
			if item.Action == "associate" {
				count++
			}
		}
		switch change.Action {
		case "withdraw":
			if _, ok := active[change.Withdraws]; !ok {
				return ErrStateConflict
			}
		case "associate":
			if !retained[change.Event] || count >= casework.MaxSources {
				return ErrStateConflict
			}
			for _, index := range active {
				item := items[index]
				if item.Kind == change.Kind && item.Source == change.Source && item.Record == change.Record {
					return ErrStateConflict
				}
			}
		default:
			return ErrStateConflict
		}
		return s.Audit(ctx, tx, "case_source_decision", map[string]any{"case_id": id, "decision": change, "at_unix_ms": time.Now().UnixMilli()})
	})
	if err != nil {
		return casework.Case{}, nil, "", err
	}
	return record, items, watermark, nil
}
