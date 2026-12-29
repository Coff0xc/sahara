package control

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/Coff0xc/sahara/internal/api"
	"github.com/Coff0xc/sahara/internal/casework"
	"github.com/Coff0xc/sahara/internal/hivm"
	"github.com/Coff0xc/sahara/internal/scenario"
	"github.com/Coff0xc/sahara/internal/store"
)

var validationLabel = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)
var leaseRef = regexp.MustCompile(`^[a-f0-9]{32}$`)

// These are authorized external summaries. No replay payload, guest files,
// terminal text or connection parameters enter the control database.
type validationRecord struct {
	Protocol      string        `json:"protocol"`
	Release       string        `json:"release"`
	Mode          string        `json:"mode"`
	Client        string        `json:"client"`
	Authorization string        `json:"authorization"`
	Proof         string        `json:"evidence_sha256"`
	Outcome       string        `json:"outcome"`
	Reason        string        `json:"reason,omitempty"`
	At            int64         `json:"at"`
	Case          string        `json:"case_id,omitempty"`
	Event         string        `json:"event_id,omitempty"`
	Lease         string        `json:"lease,omitempty"`
	End           string        `json:"end,omitempty"`
	Cleanup       string        `json:"cleanup,omitempty"`
	CPUSeconds    int           `json:"reserved_cpu_seconds,omitempty"`
	Replay        string        `json:"replay,omitempty"`
	Residue       string        `json:"residue,omitempty"`
	Task          string        `json:"task,omitempty"`
	State         string        `json:"state_sha256,omitempty"`
	Exit          *int          `json:"exit_code,omitempty"`
	LeaseProof    *poolEvidence `json:"lease_proof,omitempty"`
	ReplayEvent   string        `json:"replay_event,omitempty"`
}

// Explicit allowlist: the host's boot ID, guest data and server addresses
// are never submitted. Bind the input to the site's signed case snapshot.
type poolEvidence struct {
	Before    string           `json:"before_sha256"`
	After     string           `json:"after_sha256,omitempty"`
	Image     string           `json:"image_sha256"`
	Result    string           `json:"case_result"`
	Seconds   int              `json:"seconds"`
	Effective int              `json:"effective_seconds"`
	Events    []hivm.PoolEvent `json:"events"`
}

func (p poolEvidence) matches(v validationRecord, b casework.Bundle, site string) bool {
	expected, err := hivm.PrepareCaseReplay(b, site, v.Event, p.Seconds)
	if err != nil || p.Before != expected.Request.BeforeSHA256 || !scenario.ValidTokenHash(p.Image) || p.Effective < 5 || p.Effective > p.Seconds || v.CPUSeconds != p.Effective*expected.Request.VCPUs {
		return false
	}
	ev := p.Events
	if len(ev) < 3 || len(ev) > 5 || ev[0].State != "preparing" || ev[0].Reason != "reservation_persisted" {
		return false
	}
	for i, e := range ev {
		if e.At.IsZero() || e.At.Unix() > time.Now().Unix() || i > 0 && e.At.Before(ev[i-1].At) {
			return false
		}
	}
	i := 1
	if ev[i].State == "running" && ev[i].Reason == "verified_unit_active" {
		i++
	}
	if i >= len(ev)-1 || ev[i].State != "finalizing" || ev[i].Reason != v.End {
		return false
	}
	if v.Outcome == "pass" && i != 2 {
		return false
	}
	i++
	if i == len(ev)-2 && ev[i].State == "quarantined" && ev[i].Reason == "destruction_unverified" {
		i++
	}
	last := ev[i]
	if i != len(ev)-1 || last.Reason != v.Cleanup || last.At.Unix() != v.At ||
		!(last.State == "destroyed" && v.Cleanup == "unit_inactive_and_stage_absent" || last.State == "quarantined" && v.Cleanup == "destruction_unverified") {
		return false
	}
	switch p.Result {
	case "matched":
		return scenario.ValidTokenHash(p.After) && v.Replay == "present"
	case "missing":
		return p.After == "" && v.Replay == "missing"
	case "invalid":
		return p.After == "" && v.Replay == "unknown"
	case "":
		return last.State == "quarantined" && p.After == "" && v.Replay == "unknown"
	}
	return false
}

func (v validationRecord) valid() bool {
	if !validationLabel.MatchString(v.Release) || !validationLabel.MatchString(v.Client) || !validationLabel.MatchString(v.Authorization) || !scenario.ValidTokenHash(v.Proof) || v.At < 1 || v.At > time.Now().Unix() || !slices.Contains([]string{"pass", "fail", "unknown"}, v.Outcome) || v.Outcome != "pass" && !validationLabel.MatchString(v.Reason) || v.Outcome == "pass" && v.Reason != "" {
		return false
	}
	if !slices.ContainsFunc(currentProtocolCatalog().Services, func(p protocolCapability) bool { return p.Protocol == v.Protocol }) {
		return false
	}
	if v.Mode == "protocol" {
		return v.Lease == "" && v.Case == "" && v.Event == "" && v.Task == "" && v.State == "" && v.Exit == nil && v.Replay == "" && v.Residue == "" && v.End == "" && v.Cleanup == "" && v.CPUSeconds == 0
	}
	if v.Protocol != "ssh" && (v.Mode != "pool" || v.Protocol != "http" && v.Protocol != "mcp") || !slices.Contains([]string{"present", "missing", "unknown"}, v.Replay) || !slices.Contains([]string{"clear", "detected", "unknown"}, v.Residue) || !validationLabel.MatchString(v.Task) {
		return false
	}
	if v.Outcome == "pass" && (v.Replay != "present" || v.Residue != "clear") {
		return false
	}
	if v.Mode == "pool" {
		return validUUID(v.Case) && validUUID(v.Event) && leaseRef.MatchString(v.Lease) && v.Task == "case-"+v.Event && v.CPUSeconds > 0 && v.CPUSeconds <= 32*3600 && v.Exit == nil && v.State == "" &&
			slices.Contains([]string{"operator_stop", "lease_expired", "interrupted_lifecycle", "running_unit_unverified", "pool_disabled", "launch_failed", "unverified_launch"}, v.End) &&
			slices.Contains([]string{"unit_inactive_and_stage_absent", "destruction_unverified", "unknown"}, v.Cleanup) &&
			(v.Outcome != "pass" || v.Cleanup == "unit_inactive_and_stage_absent" && v.End != "launch_failed" && v.End != "unverified_launch")
	}
	return slices.Contains([]string{"exec", "pty", "directory"}, v.Mode) && v.Case == "" && v.Event == "" && v.Lease == "" && v.CPUSeconds == 0 && v.End == "" && v.Cleanup == "" &&
		(v.State == "" && v.Outcome != "pass" || scenario.ValidTokenHash(v.State)) && (v.Exit != nil && *v.Exit >= 0 && *v.Exit <= 255 || v.Exit == nil && v.Outcome != "pass")
}

func (s *Server) recordSwarmValidation(w http.ResponseWriter, r *http.Request, c swarmChange) {
	v := c.Record
	if !c.Confirm || v == nil || !v.valid() || v.LeaseProof != nil || c.LeaseEvidence != nil && v.Mode != "pool" ||
		v.Mode == "pool" && c.LeaseEvidence == nil && v.Outcome == "pass" ||
		v.ReplayEvent != "" && (!validUUID(v.ReplayEvent) || v.Mode == "pool" || v.Mode == "protocol") {
		api.Error(w, 422, "invalid_validation")
		return
	}
	ctx := r.Context()
	var revision int
	if v.Case != "" {
		snapshot, err := s.Store.ReadCase(ctx, v.Case)
		if errors.Is(err, store.ErrOperationMissing) {
			api.Error(w, 409, "missing_case")
			return
		}
		if err != nil {
			s.storageError(w, err)
			return
		}
		i := slices.IndexFunc(snapshot.Facts, func(f casework.Fact) bool { return f.ID == v.Event })
		if i < 0 || !slices.Contains([]string{"http", "ssh", "mcp"}, snapshot.Facts[i].Protocol) {
			api.Error(w, 409, "event_not_retained")
			return
		}
		v.Protocol, revision = snapshot.Facts[i].Protocol, snapshot.Case.Revision
		if c.LeaseEvidence != nil {
			fact := snapshot.Facts[i]
			if fact.Business == nil {
				api.Error(w, 409, "case_proof_required")
				return
			}
			b, err := s.Store.ExportCase(ctx, v.Case, s.caseSigningKey)
			if err != nil {
				s.storageError(w, err)
				return
			}
			if b.Snapshot.Case.Revision != revision || !c.LeaseEvidence.matches(*v, b, fact.Business.Site) {
				api.Error(w, 409, "case_replay_mismatch")
				return
			}
			v.LeaseProof = c.LeaseEvidence
		}
	}
	raw, _ := json.Marshal(v)
	err := s.Store.Write(ctx, func(tx *sql.Tx) error {
		if v.ReplayEvent != "" {
			var ok bool
			if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM events e JOIN event_evidence v ON v.event_id=e.id
			JOIN sessions s ON s.id=e.session_id WHERE e.id=? AND s.transport='ssh' AND e.method='SSH' AND e.target!='ssh_login')`, v.ReplayEvent).Scan(&ok); err != nil {
				return err
			}
			if !ok {
				return errSwarmConflict
			}
		}
		if v.Case != "" {
			var ok bool
			if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM investigation_cases WHERE id=? AND revision=?) AND EXISTS(SELECT 1 FROM events WHERE id=?)", v.Case, revision, v.Event).Scan(&ok); err != nil {
				return err
			}
			if !ok {
				return errSwarmConflict
			}
		}
		if _, err := tx.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS swarm_validation(
   id INTEGER PRIMARY KEY,protocol TEXT NOT NULL,proof TEXT NOT NULL,mode TEXT NOT NULL,observed INTEGER NOT NULL,body TEXT NOT NULL,UNIQUE(protocol,proof,mode));
   CREATE UNIQUE INDEX IF NOT EXISTS swarm_validation_lease ON swarm_validation(json_extract(body,'$.lease')) WHERE mode='pool';
   CREATE INDEX IF NOT EXISTS swarm_validation_recent ON swarm_validation(protocol,mode,observed DESC)`); err != nil {
			return err
		}
		result, err := tx.ExecContext(ctx, `INSERT INTO swarm_validation(protocol,proof,mode,observed,body) VALUES(?,?,?,?,?) ON CONFLICT DO NOTHING`, v.Protocol, v.Proof, v.Mode, v.At, string(raw))
		if err != nil {
			return err
		}
		if n, err := result.RowsAffected(); err != nil {
			return err
		} else if n == 0 {
			return errSwarmConflict
		}
		return s.Store.Audit(ctx, tx, "swarm_validation_recorded", map[string]any{"protocol": v.Protocol, "mode": v.Mode, "release": v.Release, "proof": v.Proof, "outcome": v.Outcome, "case_id": v.Case, "case_revision": revision})
	})
	if errors.Is(err, errSwarmConflict) {
		api.Error(w, 409, "evidence_missing_or_repeated")
		return
	}
	if err != nil {
		s.storageError(w, err)
		return
	}
	api.JSON(w, 200, v)
}

func (s *Server) validationRecords(ctx context.Context, latest bool, caseID string) ([]validationRecord, error) {
	list := []validationRecord{}
	var present bool
	if err := s.Store.DB.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM sqlite_schema WHERE name='swarm_validation')").Scan(&present); err != nil || !present {
		return list, err
	}
	query := "SELECT body FROM swarm_validation ORDER BY observed DESC,id DESC LIMIT 200"
	var args []any
	if caseID != "" {
		query = "SELECT body FROM swarm_validation WHERE mode='pool' AND json_extract(body,'$.case_id')=? ORDER BY observed DESC,id DESC LIMIT 200"
		args = append(args, caseID)
	}
	if latest {
		query = `SELECT body FROM swarm_validation v WHERE mode='protocol' AND id=(SELECT id FROM swarm_validation t WHERE t.protocol=v.protocol AND t.mode=v.mode ORDER BY observed DESC,id DESC LIMIT 1)`
	}
	rows, err := s.Store.DB.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var text string
		if err := rows.Scan(&text); err != nil {
			return nil, err
		}
		var item validationRecord
		if err := json.Unmarshal([]byte(text), &item); err != nil {
			return nil, err
		}
		list = append(list, item)
	}
	return list, rows.Err()
}

func (s *Server) swarmValidation(w http.ResponseWriter, r *http.Request) {
	id := r.URL.Query().Get("case_id")
	if id != "" && !validUUID(id) {
		api.Error(w, 422, "invalid_case")
		return
	}
	list, err := s.validationRecords(r.Context(), false, id)
	if err != nil {
		s.storageError(w, err)
		return
	}
	type stats struct {
		Records   int `json:"records"`
		Missing   int `json:"missing"`
		Residue   int `json:"residue"`
		Unknown   int `json:"unknown"`
		Uncleared int `json:"uncleared"`
		Recovery  int `json:"recovered"`
		CPU       int `json:"reserved_cpu_seconds"`
		Bound     int `json:"case_bound"`
	}
	byMode := map[string]*stats{}
	type comparison struct {
		Mode, Task, Release string
		Clients             int
		Verdict             string
	}
	type pair struct {
		clients map[string]validationRecord
		first   validationRecord
	}
	groups := map[string]*pair{}
	for _, v := range list {
		if v.Mode == "protocol" {
			continue
		}
		a := byMode[v.Mode]
		if a == nil {
			a = &stats{}
			byMode[v.Mode] = a
		}
		a.Records++
		if v.Replay == "missing" {
			a.Missing++
		}
		if v.Residue == "detected" {
			a.Residue++
		}
		if v.Replay == "unknown" || v.Residue == "unknown" || v.Outcome == "unknown" {
			a.Unknown++
		}
		if v.Mode == "pool" {
			if v.LeaseProof != nil {
				a.Bound++
			}
			a.CPU += v.CPUSeconds
			if v.Cleanup != "unit_inactive_and_stage_absent" {
				a.Uncleared++
			} else if v.End == "interrupted_lifecycle" || v.End == "running_unit_unverified" {
				a.Recovery++
			}
			continue
		}
		k := strings.Join([]string{v.Task, v.Mode, v.Release, v.Authorization}, "/")
		if groups[k] == nil {
			groups[k] = &pair{map[string]validationRecord{}, v}
		}
		if _, seen := groups[k].clients[v.Client]; !seen {
			groups[k].clients[v.Client] = v
		}
	}
	pairs := []comparison{}
	for _, group := range groups {
		f := group.first
		p := comparison{f.Mode, f.Task, f.Release, len(group.clients), "consistent"}
		if p.Clients < 2 {
			p.Verdict = "unknown"
		}
		var reference *validationRecord
		for _, v := range group.clients {
			if v.State == "" || v.Exit == nil || v.Replay != "present" {
				p.Verdict = "unknown"
				continue
			}
			if reference == nil {
				reference = &v
				continue
			}
			if v.State != reference.State || *v.Exit != *reference.Exit {
				p.Verdict = "diverged"
				break
			}
		}
		pairs = append(pairs, p)
	}
	api.JSON(w, 200, map[string]any{"records": list, "by_mode": byMode, "comparisons": pairs, "catalog": currentProtocolCatalog()})
}
