package swarm

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"regexp"

	"github.com/google/uuid"
)

const RecentReadLimit = 8
const ReadBatchLimit = 32

// ReadAcknowledgement covers exactly one batch, including its original
// assignment and all result states. A fully duplicated retry has Added == 0.
type ReadAcknowledgement struct {
	Accepted int    `json:"accepted"`
	Added    int    `json:"added"`
	Batch    string `json:"batch_sha256"`
}

func (batch ReadBatch) Acknowledgement(added int) ReadAcknowledgement {
	// ReadBatch consists entirely of strings, integers and slices.
	raw, _ := json.Marshal(batch)
	return ReadAcknowledgement{Accepted: len(batch.Outcomes), Added: added, Batch: fmt.Sprintf("%x", sha256.Sum256(raw))}
}

func (ack ReadAcknowledgement) Matches(batch ReadBatch) bool {
	return ack.Accepted > 0 && ack.Added >= 0 && ack.Added <= ack.Accepted && ack == batch.Acknowledgement(ack.Added)
}

// HTTP assignments belong to a node. Match the node ID grammar here because
// config depends on this package through the scenario catalog.
var readSensorID = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,31}-http$`)

// ReadBatch carries final writer outcomes independently of the rolling
// diagnostics. Its generation is fixed at admission, including across retries.
type ReadBatch struct {
	SensorID   string        `json:"sensor_id"`
	Generation int           `json:"generation"`
	Outcomes   []ReadOutcome `json:"outcomes"`
}

func (batch ReadBatch) Valid() bool {
	if !readSensorID.MatchString(batch.SensorID) || batch.Generation < 1 || len(batch.Outcomes) < 1 || len(batch.Outcomes) > ReadBatchLimit {
		return false
	}
	seen := make(map[string]bool, len(batch.Outcomes))
	for _, outcome := range batch.Outcomes {
		if !outcome.Valid() || seen[outcome.EventID] {
			return false
		}
		seen[outcome.EventID] = true
	}
	return true
}

// ReadEvidenceInput is used for the evidence input digest only. Keep the
// public summary unchanged and bind it to the exact program at admission.
func ReadEvidenceInput(summary string, generation, revision int) string {
	return fmt.Sprintf("swarm-read-v2\n%d\n%d\n%s", generation, revision, summary)
}

// ReadResults is a bounded sensor report for one assignment. A successful
// write only means the local HTTP writer accepted the response. This channel
// cannot confirm client receipt or complete a business review.
type ReadResults struct {
	RenderFailed int64         `json:"render_failed"`
	WriteFailed  int64         `json:"write_failed"`
	Recent       []ReadOutcome `json:"recent"`
}

type ReadOutcome struct {
	EventID  string `json:"event_id"`
	Revision int    `json:"plan_revision"`
	Service  string `json:"service"`
	Method   string `json:"method"`
	State    string `json:"state"`
	Reason   string `json:"reason"`
}

func (outcome ReadOutcome) Valid() bool {
	id, err := uuid.Parse(outcome.EventID)
	item, known := Lookup(outcome.Service)
	if err != nil || id == uuid.Nil || id.String() != outcome.EventID || !known ||
		outcome.Revision < 1 || (outcome.Method != "GET" && outcome.Method != "HEAD") {
		return false
	}
	switch outcome.State {
	case "render_failed":
		switch outcome.Reason {
		case "invalid_filter":
			return item.Group == "fulfillment"
		case "binding_unavailable", "review_unavailable", "revision_mismatch", "invalid_content", "paused", "observation_queued":
			return true
		}
	case "write_failed":
		return outcome.Reason == "canceled" || outcome.Method == "GET" && (outcome.Reason == "write_error" || outcome.Reason == "short_write")
	case "write_succeeded":
		return outcome.Reason == "receipt_unknown"
	case "result_unknown":
		return outcome.Reason == "interrupted"
	}
	return false
}

func (results ReadResults) valid(report Report) bool {
	if results.RenderFailed < 0 || results.WriteFailed < 0 || len(results.Recent) == 0 || len(results.Recent) > RecentReadLimit {
		return false
	}
	seen := map[string]bool{}
	success := map[string]int64{}
	var render, write int64
	for _, outcome := range results.Recent {
		if !outcome.Valid() || seen[outcome.EventID] || outcome.Revision > report.Revision {
			return false
		}
		seen[outcome.EventID] = true
		n, ok := report.Counts[outcome.Service]
		if !ok {
			return false
		}
		switch outcome.State {
		case "render_failed":
			render++
		case "write_failed":
			write++
		case "write_succeeded":
			success[outcome.Service]++
			if success[outcome.Service] > n {
				return false
			}
		default:
			// Interrupted operations only appear in the durable journal.
			return false
		}
	}
	return render <= results.RenderFailed && write <= results.WriteFailed
}
