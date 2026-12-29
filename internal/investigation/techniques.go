package investigation

import (
	"context"
	"database/sql"
	"encoding/json"
	"github.com/Coff0xc/sahara/internal/agentmark"

	"github.com/Coff0xc/sahara/internal/engine"
	"github.com/Coff0xc/sahara/internal/model"
	"github.com/Coff0xc/sahara/internal/siem"
)

const exampleLimit = 20

type techniqueEvent struct {
	ID      string  `json:"event_id"`
	Seq     int     `json:"seq"`
	Created float64 `json:"received_at"`
}

type techniqueGroup struct {
	model.Technique
	Count     int              `json:"count"`
	Events    []techniqueEvent `json:"events"`
	Truncated bool             `json:"truncated"`
}

type techniqueReview struct {
	RuleVersion string           `json:"rule_version"`
	Catalog     string           `json:"catalog"`
	Retained    int              `json:"retained"`
	Mapped      int              `json:"mapped"`
	Unmapped    int              `json:"unmapped"`
	Invalid     int              `json:"unreadable_metadata"`
	Missing     int              `json:"unavailable_steps"`
	Items       []techniqueGroup `json:"items"`
}

// Preserve the old three-field array for clients displaying a simple list.
// All data is now derived from retained rows, even if a former signal remains
// in the lifetime session summary.
func (r techniqueReview) compact() []map[string]string {
	result := make([]map[string]string, 0, len(r.Items))
	for _, g := range r.Items {
		name := g.Label
		switch g.ID {
		case "T1552.001":
			name = "Files"
		case "T1190":
			name = "Exploit Public-Facing Application"
		case "T1059.004":
			name = "Unix Shell"
		case "T1595":
			name = "Active Scanning"
		case "T1078":
			name = "Valid Accounts"
		}
		result = append(result, map[string]string{"id": g.ID, "name": name, "basis": g.Basis})
	}
	return result
}

// One ordered pass avoids a query per signal. Match exact decoded names and
// keep a bounded sample. An event with two labels counts once in Mapped.
// No evidence, session key, peer or response text is read here.
func retainedActivity(ctx context.Context, tx *sql.Tx, session sessionValue) ([]map[string]any, techniqueReview, error) {
	result := techniqueReview{RuleVersion: model.TechniqueRules, Catalog: model.TechniqueCatalog, Items: []techniqueGroup{}}
	rows, err := tx.QueryContext(ctx, `SELECT id,seq,created,target,method,CASE WHEN length(signals)<=4096 THEN signals ELSE '' END
   FROM events WHERE session_id=? ORDER BY seq`, session.ID)
	if err != nil {
		return nil, techniqueReview{}, err
	}
	defer rows.Close()
	groups := map[string]*techniqueGroup{}
	samples := map[string][]map[string]any{}
	for _, signal := range session.Signals {
		if _, known := signalBasis[signal]; known || agentmark.Dynamic(signal) {
			samples[signal] = []map[string]any{}
		}
	}
	for rows.Next() {
		var event techniqueEvent
		var action, method, raw string
		if err := rows.Scan(&event.ID, &event.Seq, &event.Created, &action, &method, &raw); err != nil {
			return nil, techniqueReview{}, err
		}
		result.Retained++
		var signals []string
		if len(raw) > 4096 || json.Unmarshal([]byte(raw), &signals) != nil {
			result.Invalid++
			continue
		}
		event.ID = siem.Reference(event.ID)
		seen := map[string]bool{}
		for _, signal := range signals {
			if list, known := samples[signal]; known && !seen[signal] && len(list) <= exampleLimit {
				seen[signal] = true
				samples[signal] = append(list, map[string]any{"id": event.ID, "seq": event.Seq, "created": event.Created})
			}
		}
		matches := model.EventTechniques(session.Transport, method, action, signals)
		if len(matches) == 0 {
			result.Unmapped++
			continue
		}
		result.Mapped++
		for _, id := range matches {
			group := groups[id]
			if group == nil {
				entry, _ := model.TechniqueByID(id)
				group = &techniqueGroup{Technique: entry}
				groups[id] = group
			}
			group.Count++
			if group.Count <= exampleLimit {
				group.Events = append(group.Events, event)
			} else {
				group.Truncated = true
			}
		}
	}
	if err := rows.Err(); err != nil {
		return nil, techniqueReview{}, err
	}
	if err := rows.Close(); err != nil {
		return nil, techniqueReview{}, err
	}
	result.Missing = max(0, session.Steps-result.Retained)
	for _, entry := range model.Techniques() {
		if group := groups[entry.ID]; group != nil {
			result.Items = append(result.Items, *group)
		}
	}
	explanations := []map[string]any{}
	for _, signal := range session.Signals {
		list, ok := samples[signal]
		if !ok {
			continue
		}
		basis := signalBasis[signal]
		if agentmark.Dynamic(signal) {
			basis = "命中公开规则库中的客户端标记，需结合行为链复核。"
		}
		explanations = append(explanations, map[string]any{
			"signal": signal, "basis": basis, "weight": engine.Weights[signal],
			"events": list[:min(len(list), exampleLimit)], "events_truncated": len(list) > exampleLimit,
		})
		delete(samples, signal)
	}
	return explanations, result, nil
}
