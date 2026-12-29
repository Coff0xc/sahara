package control

import (
	"cmp"
	"database/sql"
	"encoding/json"
	"maps"
	"net/http"
	"slices"
	"time"

	"github.com/Coff0xc/sahara/internal/api"
	"github.com/Coff0xc/sahara/internal/casework"
	"github.com/Coff0xc/sahara/pkg/trialprotocol"
)

var receiverStages = []string{"sent", "received", "queryable", "ticket", "signed"}

type receiverRecord struct {
	Event    string `json:"event_id"`
	Stage    string `json:"stage"`
	Time     int64  `json:"at_ms"`
	Proof    string `json:"proof_sha256"`
	Replaces string `json:"replaces_sha256,omitempty"`
	Withdraw bool   `json:"withdraw,omitempty"`
}
type receiverBatch struct {
	Packet        string           `json:"packet_id,omitempty"`
	Version       int              `json:"packet_version,omitempty"`
	Receiver      string           `json:"receiver_sha256"`
	Authorization string           `json:"authorization_sha256"`
	AsOf          int64            `json:"as_of_ms"`
	Deadlines     map[string]int64 `json:"deadlines_ms"`
	Records       []receiverRecord `json:"records"`
}
type receiverEvent struct {
	Event  string            `json:"event_id"`
	State  map[string]string `json:"state"`
	Times  map[string]int64  `json:"times_ms"`
	Copies int               `json:"received_copies"`
}
type receiverReport struct {
	Files         int             `json:"files"`
	MatchedLocal  int             `json:"retained_here"`
	Items         []receiverEvent `json:"items"`
	Batch         string          `json:"batch_sha256"`
	Sent          int             `json:"sent"`
	Received      int             `json:"received"`
	Missing       int             `json:"missing"`
	Duplicates    int             `json:"duplicate_receipts"`
	Replays       int             `json:"replayed_rows"`
	Corrections   int             `json:"corrections"`
	Signed        int             `json:"signed"`
	Orphans       int             `json:"unmatched"`
	MissingRate   *float64        `json:"missing_rate"`
	DuplicateRate *float64        `json:"duplicate_rate"`
	SignedRate    *float64        `json:"signed_rate"`
	QueryCount    int             `json:"query_count"`
	QueryP50      *int64          `json:"query_p50_ms"`
	QueryP95      *int64          `json:"query_p95_ms"`
}

func receiverRate(n, d int) *float64 {
	if d == 0 {
		return nil
	}
	x := float64(n) / float64(d)
	return &x
}

// The batch is a complete, authorized offline extract. Only its digest
// and aggregate counts are audited. Replays are distinct from new copies.
func (b receiverBatch) reconcile() (receiverReport, bool) {
	var report receiverReport
	if !trialprotocol.ValidSHA256(b.Receiver) || !trialprotocol.ValidSHA256(b.Authorization) || b.Receiver == b.Authorization ||
		b.AsOf <= 0 || b.AsOf > time.Now().UnixMilli() || len(b.Records) == 0 || len(b.Records) > 10000 || len(b.Deadlines) != 4 {
		return report, false
	}
	for _, stage := range receiverStages[1:] {
		if d := b.Deadlines[stage]; d <= 0 || d > (30*24*time.Hour).Milliseconds() {
			return report, false
		}
	}
	seen := map[string]receiverRecord{}
	active := map[string]receiverRecord{}
	for _, r := range b.Records {
		if !casework.ValidID(r.Event) || !slices.Contains(receiverStages, r.Stage) || !trialprotocol.ValidSHA256(r.Proof) ||
			r.Time <= 0 || r.Time > b.AsOf || (r.Withdraw && r.Replaces == "") {
			return report, false
		}
		if prior, ok := seen[r.Proof]; ok {
			if prior != r {
				return report, false
			}
			report.Replays++
			continue
		}
		if r.Replaces != "" {
			prior, ok := active[r.Replaces]
			if !ok || prior.Event != r.Event || prior.Stage != r.Stage {
				return report, false
			}
			delete(active, r.Replaces)
			report.Corrections++
		}
		seen[r.Proof] = r
		if !r.Withdraw {
			active[r.Proof] = r
		}
	}
	grouped := map[string]*receiverEvent{}
	var ids []string
	for _, r := range active {
		e := grouped[r.Event]
		if e == nil {
			e = &receiverEvent{Event: r.Event, Times: map[string]int64{}, State: map[string]string{}}
			grouped[r.Event] = e
			ids = append(ids, r.Event)
		}
		if at := e.Times[r.Stage]; at == 0 || r.Time < at {
			e.Times[r.Stage] = r.Time
		}
		if r.Stage == "received" {
			e.Copies++
		}
	}
	slices.Sort(ids)
	var delays []int64
	for _, id := range ids {
		e := grouped[id]
		sent := e.Times["sent"]
		if sent == 0 {
			report.Orphans++
			e.State["sent"] = "unmatched"
		} else {
			report.Sent++
			e.State["sent"] = "observed"
		}
		for _, stage := range receiverStages[1:] {
			at := e.Times[stage]
			switch {
			case sent == 0:
				e.State[stage] = "unmatched"
			case at == 0 && b.AsOf-sent >= b.Deadlines[stage]:
				e.State[stage] = "timeout"
				if stage == "received" {
					report.Missing++
				}
			case at == 0:
				e.State[stage] = "pending"
			case at < sent || (stage == "signed" && at < e.Times["ticket"]):
				e.State[stage] = "conflict"
			case stage == "signed" && e.Times["ticket"] < sent:
				e.State[stage] = "unlinked"
			default:
				e.State[stage] = "observed"
				if at-sent > b.Deadlines[stage] {
					e.State[stage] = "late"
				}
				switch stage {
				case "received":
					report.Received++
					report.Duplicates += e.Copies - 1
				case "queryable":
					delays = append(delays, at-sent)
				case "signed":
					report.Signed++
				}
			}
		}
		report.Items = append(report.Items, *e)
	}
	report.QueryCount = len(delays)
	if n := len(delays); n > 0 {
		slices.Sort(delays)
		report.QueryP50, report.QueryP95 = &delays[(50*n-1)/100], &delays[(95*n-1)/100]
	}
	report.MissingRate = receiverRate(report.Missing, report.Missing+report.Received)
	report.DuplicateRate = receiverRate(report.Duplicates, report.Duplicates+report.Received)
	report.SignedRate = receiverRate(report.Signed, report.Sent)
	raw, _ := json.Marshal(b)
	report.Batch = trialprotocol.HashHex(raw)
	return report, true
}

// Join authorized extracts before replay. Never reuse a correction across
// receivers, authorization scopes, packet versions or deadline policies.
func combineReceivers(parts []receiverBatch) (receiverBatch, bool) {
	if len(parts) == 0 || len(parts) > 32 {
		return receiverBatch{}, false
	}
	slices.SortStableFunc(parts, func(a, b receiverBatch) int { return cmp.Compare(a.AsOf, b.AsOf) })
	out := parts[0]
	out.Records = nil
	for _, p := range parts {
		if len(p.Records) == 0 || p.AsOf <= 0 || p.Receiver != out.Receiver || p.Authorization != out.Authorization || p.Packet != out.Packet || p.Version != out.Version || !maps.Equal(p.Deadlines, out.Deadlines) || len(p.Records)+len(out.Records) > 10000 {
			return receiverBatch{}, false
		}
		for _, r := range p.Records {
			if r.Time > p.AsOf {
				return receiverBatch{}, false
			}
		}
		out.Records = append(out.Records, p.Records...)
		out.AsOf = p.AsOf
	}
	return out, true
}

func (s *Server) reconcileReceiver(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	var batch receiverBatch
	files := 1
	if r.URL.Query().Get("series") == "true" {
		var parts []receiverBatch
		if !api.DecodeJSON(w, r, &parts, 4<<20) {
			return
		}
		var ok bool
		files = len(parts)
		if batch, ok = combineReceivers(parts); !ok {
			api.Error(w, 422, "incompatible_receiver_series")
			return
		}
	} else if !api.DecodeJSON(w, r, &batch, 4<<20) {
		return
	}
	if batch.Packet != "" || batch.Version != 0 {
		if !validUUID(batch.Packet) || batch.Version < 1 {
			api.Error(w, 422, "packet_reference")
			return
		}
		v, err := s.intelVersion(r.Context(), batch.Packet, batch.Version)
		if err != nil || (v.Packet.Status != "reviewed" && v.Packet.Status != "withdrawn") || batch.AsOf < v.Packet.Updated*1000 {
			api.Error(w, 422, "packet_reference")
			return
		}
		for _, row := range batch.Records {
			if row.Stage == "sent" && row.Time < v.Packet.Updated*1000 {
				api.Error(w, 422, "packet_time")
				return
			}
		}
	}
	report, ok := batch.reconcile()
	if !ok {
		api.Error(w, 422, "invalid_receiver_evidence")
		return
	}
	report.Files = files
	ids := make([]string, 0, len(report.Items))
	for _, item := range report.Items {
		if item.Times["sent"] > 0 {
			ids = append(ids, item.Event)
		}
	}
	keys, _ := json.Marshal(ids)
	if err := s.Store.DB.QueryRowContext(r.Context(), `SELECT count(*) FROM json_each(?) j JOIN events e ON e.id=j.value`, string(keys)).Scan(&report.MatchedLocal); err != nil {
		s.storageError(w, err)
		return
	}
	if err := s.Store.Write(r.Context(), func(tx *sql.Tx) error {
		return s.Store.Audit(r.Context(), tx, "receiver_reconciliation", map[string]any{"packet_id": batch.Packet, "packet_version": batch.Version, "batch_sha256": report.Batch, "receiver_sha256": batch.Receiver, "authorization_sha256": batch.Authorization, "sent": report.Sent, "received": report.Received, "signed": report.Signed, "corrections": report.Corrections})
	}); err != nil {
		s.storageError(w, err)
		return
	}
	api.JSON(w, 200, report)
}
