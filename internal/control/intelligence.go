package control

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"time"

	"github.com/Coff0xc/sahara/internal/api"
	"github.com/Coff0xc/sahara/internal/operator"
	"github.com/Coff0xc/sahara/internal/siemimport"
	"github.com/Coff0xc/sahara/internal/store"
	"github.com/google/uuid"
)

type intelRef struct {
	Source  string `json:"source_id"`
	Event   string `json:"event_id"`
	Counter bool   `json:"counter"`
}
type intelFact struct {
	Protocol string `json:"protocol"`
	Outcome  string `json:"outcome"`
	Digest   string `json:"digest"`
	Counter  bool   `json:"counter"`
}
type intelPacket struct {
	ID       string      `json:"id"`
	Version  int         `json:"version"`
	Previous int         `json:"previous"`
	Status   string      `json:"status"`
	Scope    string      `json:"scope"`
	Updated  int64       `json:"updated"`
	Expires  int64       `json:"expires"`
	Support  int         `json:"distinct_sources"`
	Evidence []intelFact `json:"evidence"`
}
type intelReview struct {
	Packet intelPacket `json:"packet"`
	Refs   []intelRef  `json:"refs"`
}

var errIntelConflict = errors.New("intelligence revision or evidence changed")

const intelSchema = `CREATE TABLE IF NOT EXISTS intelligence_versions(
 id TEXT NOT NULL,version INTEGER NOT NULL,record BLOB NOT NULL,author TEXT NOT NULL,
 PRIMARY KEY(id,version))`

// Keep source UUIDs, authorization IDs and receipt times out of the portable
// packet. The local review can re-open a reference and check the ledger.
func (s *Server) intelEvidence(ctx context.Context, r *intelReview) error {
	p := &r.Packet
	p.Evidence = nil
	if len(r.Refs) < 1 || len(r.Refs) > 16 {
		return errIntelConflict
	}
	seen := map[string]bool{}
	sources := map[string]bool{}
	for _, ref := range r.Refs {
		if seen[ref.Event] {
			return errIntelConflict
		}
		seen[ref.Event] = true
		x, err := siemimport.Lookup(ctx, s.externalDirectory(), ref.Source, ref.Event)
		if err != nil || x.Observation == nil {
			return errIntelConflict
		}
		if !ref.Counter {
			sources[ref.Source] = true
		}
		d := sha256.Sum256([]byte(p.ID + "|" + x.Receipt.SHA256 + "|" + ref.Event))
		p.Evidence = append(p.Evidence, intelFact{x.Observation.Protocol, x.Observation.Outcome, fmt.Sprintf("%x", d), ref.Counter})
	}
	p.Support = len(sources)
	if p.Support == 0 {
		return errIntelConflict
	}
	return nil
}

func (s *Server) intelligence(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	ctx := r.Context()
	if r.Method == http.MethodGet {
		s.intelHistory(w, r)
		return
	}
	var in struct {
		ID       string     `json:"id"`
		Expected int        `json:"expected"`
		Action   string     `json:"action"`
		Scope    string     `json:"scope"`
		Days     int        `json:"days"`
		Refs     []intelRef `json:"refs"`
	}
	if !api.DecodeJSON(w, r, &in, 8192) {
		return
	}
	actor, role := "legacy:admin", operator.Administrator
	if session, ok := ctx.Value(operatorSessionKey{}).(operator.Session); ok {
		actor, role = "operator:"+session.Account.ID, session.Account.Role
	}
	if role != operator.Administrator && in.Action != "approve" {
		api.Error(w, 403, "review_only")
		return
	}
	if in.ID == "" && in.Expected == 0 && in.Action == "trial" {
		in.ID = uuid.NewString()
	}
	if !validUUID(in.ID) || in.Expected < 0 || !slices.Contains([]string{"trial", "approve", "withdraw"}, in.Action) {
		api.Error(w, 422, "invalid_intelligence")
		return
	}
	now := time.Now()
	next := intelReview{}
	if in.Action == "trial" {
		if !slices.Contains([]string{"procurement", "operations", "identity", "other"}, in.Scope) || in.Days < 1 || in.Days > 90 {
			api.Error(w, 422, "invalid_intelligence")
			return
		}
		next.Refs = in.Refs
		next.Packet = intelPacket{ID: in.ID, Scope: in.Scope, Expires: now.Add(time.Duration(in.Days) * 24 * time.Hour).Unix(), Status: "trial"}
		if err := s.intelEvidence(ctx, &next); err != nil {
			api.Error(w, 422, "invalid_intelligence_evidence")
			return
		}
	}

	if in.Action == "approve" {
		prior, err := s.intelVersion(ctx, in.ID, in.Expected)
		if err != nil || prior.Packet.Status != "trial" || prior.Packet.Expires <= now.Unix() {
			api.Error(w, 409, "intel_conflict")
			return
		}
		next = prior
		if s.intelEvidence(ctx, &next) != nil || !slices.Equal(prior.Packet.Evidence, next.Packet.Evidence) {
			api.Error(w, 409, "intel_evidence_changed")
			return
		}
		next.Packet.Status = "reviewed"
	}
	err := s.Store.Write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, intelSchema); err != nil {
			return err
		}
		var version int
		var author string
		var raw []byte
		err := tx.QueryRowContext(ctx, `SELECT version,record,author FROM intelligence_versions WHERE id=? ORDER BY version DESC LIMIT 1`, in.ID).Scan(&version, &raw, &author)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if version != in.Expected {
			return errIntelConflict
		}
		var prior intelReview
		if version > 0 {
			if err = json.Unmarshal(raw, &prior); err != nil {
				return err
			}
		}
		switch in.Action {
		case "approve":
			if author == actor || prior.Packet.Status != "trial" || prior.Packet.Expires <= time.Now().Unix() {
				return errIntelConflict
			}
		case "withdraw":
			if version == 0 || prior.Packet.Status == "withdrawn" {
				return errIntelConflict
			}
			next = prior
			next.Packet.Status = "withdrawn"
		case "trial":
			if version != 0 && prior.Packet.Status != "withdrawn" && prior.Packet.Expires > now.Unix() {
				return errIntelConflict
			}
		}
		next.Packet.Updated = now.Unix()
		next.Packet.Previous = version
		next.Packet.Version = version + 1
		raw, err = json.Marshal(next)
		if err != nil {
			return err
		}
		if _, err = tx.ExecContext(ctx, `INSERT INTO intelligence_versions VALUES(?,?,?,?)`, in.ID, version+1, raw, actor); err != nil {
			return err
		}
		return s.Store.Audit(ctx, tx, "intelligence_revision", map[string]any{"id": in.ID, "version": version + 1, "action": in.Action,
			"record_sha256": fmt.Sprintf("%x", sha256.Sum256(raw))})
	})
	if errors.Is(err, errIntelConflict) {
		api.Error(w, 409, "intel_conflict")
		return
	}
	if err != nil {
		s.storageError(w, err)
		return
	}
	api.JSON(w, 200, next)
}

func (s *Server) intelVersion(ctx context.Context, id string, version int) (intelReview, error) {
	var item intelReview
	var raw []byte
	err := s.Store.DB.QueryRowContext(ctx, `SELECT record FROM intelligence_versions WHERE id=? AND version=?`, id, version).Scan(&raw)
	if err == nil {
		err = json.Unmarshal(raw, &item)
	}
	return item, err
}

// Reopen only the packet's already approved, explicit de-identified source
// references. A missing receipt or changed digest cannot establish a current
// case relationship, even though historical packet material remains visible.
func (s *Server) intelCaseReferences(ctx context.Context, item intelReview) ([]store.IntelligenceCaseReference, int, string) {
	p := item.Packet
	if p.Status == "withdrawn" {
		return nil, 0, "packet_withdrawn"
	}
	if p.Expires <= time.Now().Unix() {
		return nil, 0, "packet_expired"
	}
	if p.Status != "trial" && p.Status != "reviewed" || len(item.Refs) < 1 || len(item.Refs) > 16 || len(item.Refs) != len(p.Evidence) {
		return nil, 0, "packet_unavailable"
	}
	refs := []store.IntelligenceCaseReference{}
	seen := map[string]bool{}
	for i, ref := range item.Refs {
		if seen[ref.Event] {
			return nil, 0, "packet_unavailable"
		}
		seen[ref.Event] = true
		fact := p.Evidence[i]
		x, err := siemimport.Lookup(ctx, s.externalDirectory(), ref.Source, ref.Event)
		if err != nil || x.Observation == nil || x.Receipt.Verification != "retained_digest_verified" {
			continue
		}
		digest := fmt.Sprintf("%x", sha256.Sum256([]byte(p.ID+"|"+x.Receipt.SHA256+"|"+ref.Event)))
		if fact != (intelFact{x.Observation.Protocol, x.Observation.Outcome, digest, ref.Counter}) {
			continue
		}
		refs = append(refs, store.IntelligenceCaseReference{Source: ref.Source, Record: ref.Event, Digest: x.Receipt.SHA256})
	}
	if p.Expires <= time.Now().Unix() {
		return nil, 0, "packet_expired"
	}
	unavailable := len(item.Refs) - len(refs)
	if unavailable != 0 {
		return refs, unavailable, "partial"
	}
	return refs, 0, "verified_current"
}

func (s *Server) intelHistory(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	id := r.URL.Query().Get("id")
	if id != "" && !validUUID(id) {
		api.Error(w, 422, "invalid_id")
		return
	}
	items := []intelReview{}
	var latestDigest string
	var exists bool
	if err := s.Store.DB.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM sqlite_schema WHERE name='intelligence_versions')`).Scan(&exists); err != nil {
		s.storageError(w, err)
		return
	}
	if exists {
		query := `SELECT record FROM intelligence_versions v WHERE (?='' AND NOT EXISTS (SELECT 1 FROM intelligence_versions i WHERE i.id=v.id AND i.version>v.version)) OR v.id=? ORDER BY rowid DESC LIMIT 50`
		rows, err := s.Store.DB.QueryContext(ctx, query, id, id)
		if err != nil {
			s.storageError(w, err)
			return
		}
		defer rows.Close()
		for rows.Next() {
			var x intelReview
			var b []byte
			if err = rows.Scan(&b); err == nil {
				err = json.Unmarshal(b, &x)
			}
			if err != nil {
				s.storageError(w, err)
				return
			}
			if len(items) == 0 {
				latestDigest = fmt.Sprintf("%x", sha256.Sum256(b))
			}
			if x.Packet.Status != "withdrawn" && time.Now().Unix() >= x.Packet.Expires {
				x.Packet.Status = "expired"
			}
			items = append(items, x)
		}
		rows.Close()
		if err = rows.Err(); err != nil {
			s.storageError(w, err)
			return
		}
	}
	if r.URL.Query().Get("export") == "true" {
		if id == "" || len(items) == 0 {
			api.Error(w, 404, "missing_packet")
			return
		}
		x := items[0]
		if x.Packet.Status == "reviewed" {
			facts := x.Packet.Evidence
			if s.intelEvidence(ctx, &x) != nil || !slices.Equal(facts, x.Packet.Evidence) {
				api.Error(w, 409, "intel_evidence_changed")
				return
			}
		} else if x.Packet.Status != "withdrawn" {
			api.Error(w, 409, "not_reviewed")
			return
		}
		err := s.Store.Write(ctx, func(tx *sql.Tx) error {
			var latest int
			if err := tx.QueryRowContext(ctx, `SELECT max(version) FROM intelligence_versions WHERE id=?`, id).Scan(&latest); err != nil {
				return err
			}
			if latest != x.Packet.Version || x.Packet.Status == "reviewed" && x.Packet.Expires <= time.Now().Unix() {
				return errIntelConflict
			}
			return s.Store.Audit(ctx, tx, "intelligence_export", map[string]any{"id": id, "version": x.Packet.Version})
		})
		if errors.Is(err, errIntelConflict) {
			api.Error(w, 409, "intel_conflict")
			return
		}
		if err != nil {
			s.storageError(w, err)
			return
		}
		api.JSON(w, 200, x.Packet)
		return
	}
	current := store.IntelligenceCaseReferences{Cases: []string{}, Status: "not_applicable"}
	user, named := ctx.Value(operatorSessionKey{}).(operator.Session)
	if id != "" && len(items) > 0 && (!named || user.Account.Role == operator.Administrator || user.Account.Role == operator.Analyst) {
		// Only an explicitly selected packet may show existing verified
		// cases. Auditors and general packet lists retain their previous scope.
		item := items[0]
		var err error
		if item.Packet.ID != id {
			api.Error(w, 409, "intel_reference_integrity")
			return
		}
		current, err = s.Store.CurrentIntelligenceCaseReferences(ctx, id, item.Packet.Version, latestDigest, func(ctx context.Context) ([]store.IntelligenceCaseReference, int, string) {
			return s.intelCaseReferences(ctx, item)
		})
		if errors.Is(err, store.ErrStateConflict) || errors.Is(err, store.ErrCaseSourceIntegrity) {
			api.Error(w, 409, "intel_reference_integrity")
			return
		}
		if err != nil {
			s.storageError(w, err)
			return
		}
	}
	var dependencies []map[string]any
	if id != "" && (!named || user.Account.Role == operator.Administrator) {
		rows, err := s.Store.DB.QueryContext(ctx, `SELECT action,detail FROM audit WHERE (action='review_rule_updated' AND json_extract(detail,'$.config.packet_id')=?) OR (action='receiver_reconciliation' AND json_extract(detail,'$.packet_id')=?) ORDER BY id DESC LIMIT 100`, id, id)
		if err != nil {
			s.storageError(w, err)
			return
		}
		defer rows.Close()
		for rows.Next() {
			var kind string
			var raw []byte
			if err := rows.Scan(&kind, &raw); err != nil {
				s.storageError(w, err)
				return
			}
			var data struct {
				Config        reviewRule `json:"config"`
				Slot          int        `json:"slot"`
				Version       int        `json:"version"`
				PacketVersion int        `json:"packet_version"`
				Batch         string     `json:"batch_sha256"`
				Sent          int        `json:"sent"`
				Received      int        `json:"received"`
				Signed        int        `json:"signed"`
			}
			if err := json.Unmarshal(raw, &data); err != nil {
				s.storageError(w, err)
				return
			}
			if kind == "review_rule_updated" {
				dependencies = append(dependencies, map[string]any{"kind": "rule", "slot": data.Slot, "version": data.Version, "packet_version": data.Config.PacketVersion})
			} else {
				dependencies = append(dependencies, map[string]any{"kind": "receipt", "batch_sha256": data.Batch, "packet_version": data.PacketVersion, "sent": data.Sent, "received": data.Received, "signed": data.Signed})
			}
		}
		if err := rows.Err(); err != nil {
			s.storageError(w, err)
			return
		}
	}
	api.JSON(w, 200, map[string]any{"items": items, "related_cases": current.Cases, "dependencies": dependencies,
		"related_cases_status": current.Status, "related_cases_unavailable_references": current.UnavailableSources,
		"related_cases_unverified_count": current.UnverifiedCases, "related_cases_truncated": current.Truncated})
}

// Advisory citation only. It never changes a rule's trigger or grants access.
