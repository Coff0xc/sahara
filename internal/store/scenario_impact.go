package store

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"time"

	"github.com/Coff0xc/sahara/internal/job"
	"github.com/Coff0xc/sahara/internal/scenario"
	"github.com/Coff0xc/sahara/internal/world"
)

// A version comparison reads two registered definitions. A node preview
// resolves the baseline from its current assignment in the same transaction.
type ScenarioComparison struct {
	ScenarioID      string `json:"scenario_id"`
	From            int    `json:"from_revision,omitempty"`
	To              int    `json:"to_revision"`
	NodeID          string `json:"node_id,omitempty"`
	ExpectedVersion *int   `json:"expected_version,omitempty"`
	Bundle          string `json:"bundle_sha256,omitempty"`
	Standalone      bool   `json:"standalone,omitempty"`
	Rollback        bool   `json:"rollback,omitempty"`
	Offset          int    `json:"offset,omitempty"`
	Limit           int    `json:"limit,omitempty"`
}

type ScenarioImpact struct {
	ScenarioID            string             `json:"scenario_id"`
	Before                *ScenarioProfile   `json:"before,omitempty"`
	After                 ScenarioProfile    `json:"after"`
	Changed               []string           `json:"changed"`
	Node                  *ScenarioNodeView  `json:"node,omitempty"`
	Action                string             `json:"action"`
	PreviewSHA256         string             `json:"preview_sha256,omitempty"`
	Footprint             *ScenarioFootprint `json:"footprint,omitempty"`
	InventoryRelationship string             `json:"inventory_relationship,omitempty"`
	InventoryChanges      map[string]int     `json:"inventory_changes,omitempty"`
	ObservedAt            time.Time          `json:"observed_at"`
	VerificationAvailable bool               `json:"verification_available"`
}

// Never reflect an operator label, task string, object ID, alias, path, seed,
// inventory record or raw definition into this view.
type ScenarioProfile struct {
	Revision   int             `json:"revision"`
	Published  bool            `json:"published"`
	Bundle     string          `json:"bundle_sha256"`
	Workflow   string          `json:"workflow_sha256,omitempty"`
	Kind       string          `json:"object_kind,omitempty"`
	Permission string          `json:"permission,omitempty"`
	HTTPToSSH  bool            `json:"http_to_ssh"`
	SSHToMCP   bool            `json:"ssh_to_mcp"`
	Calendar   *ScenarioWindow `json:"calendar,omitempty"`
	Access     *ScenarioAccess `json:"access,omitempty"`
}

type ScenarioWindow struct {
	Template           string    `json:"template"`
	Language           string    `json:"language"`
	TimeZone           string    `json:"time_zone"`
	Start              string    `json:"start_date"`
	BusinessDays       []string  `json:"business_days"`
	ClosedDates        []string  `json:"closed_dates,omitempty"`
	ScheduleDays       int       `json:"schedule_days"`
	SnapshotMinutes    int       `json:"snapshot_minutes"`
	Rolling            bool      `json:"rolling"`
	HistoryEnd         time.Time `json:"history_end"`
	PlacementEnd       time.Time `json:"placement_until"`
	State              string    `json:"status"`
	Revision           int       `json:"business_revision"`
	SSHState           string    `json:"ssh_status"`
	SSHRevision        int       `json:"ssh_business_revision"`
	PlacementExpired   bool      `json:"placement_expired"`
	HistoryExpired     bool      `json:"history_expired"`
	DeviceLiveEligible *bool     `json:"device_live_eligible,omitempty"`
	DeviceSSHEligible  *bool     `json:"device_ssh_eligible,omitempty"`
}

type ScenarioAccess struct {
	Binding      string `json:"binding"`
	Assets       int    `json:"assets"`
	Roles        int    `json:"roles"`
	Dependencies int    `json:"dependencies"`
	Assignments  int    `json:"assignments"`
	Metadata     bool   `json:"read_metadata"`
	Preview      bool   `json:"preview_object"`
	Receipt      bool   `json:"review_receipt"`
	Snapshot     bool   `json:"snapshot_available"`
	Upstream     bool   `json:"upstream_ready"`
	DeviceGrant  *bool  `json:"device_grant,omitempty"`
}

type ScenarioNodeView struct {
	NodeID              string  `json:"node_id"`
	Version             int     `json:"version"`
	Lifecycle           string  `json:"state"`
	Desired             int     `json:"desired_revision"`
	Reported            int     `json:"reported_revision"`
	ReportedAt          float64 `json:"reported_at"`
	Confirmation        string  `json:"confirmation"`
	RegistrationVersion int     `json:"registration_version"`
	RegistrationRevoked bool    `json:"registration_revoked"`
}

type ScenarioFootprint struct {
	Total        int                `json:"total"`
	Active       int                `json:"active"`
	From         int                `json:"from_desired"`
	To           int                `json:"to_desired"`
	Matched      int                `json:"matched"`
	Waiting      int                `json:"waiting"`
	Mismatched   int                `json:"mismatched"`
	Unknown      int                `json:"unknown"`
	Unregistered int                `json:"unregistered"`
	Offset       int                `json:"offset"`
	Limit        int                `json:"limit"`
	Items        []ScenarioNodeView `json:"items"`
}

func nodeView(a ScenarioAssignment) ScenarioNodeView {
	v := ScenarioNodeView{
		NodeID: a.NodeID, Version: a.Version, Lifecycle: a.State, Desired: a.DesiredRevision,
		Reported: a.ReportedRevision, ReportedAt: a.ReportedAt, Confirmation: "unknown",
		RegistrationVersion: a.RegistrationVersion, RegistrationRevoked: a.RegistrationRevoked,
	}
	switch {
	case a.RegistrationRevoked:
		v.Confirmation = "unregistered"
	case a.State == "unassigned":
		v.Confirmation = "unassigned"
	case a.State != "active":
		v.Confirmation = "inactive"
	case a.DesiredRevision < 1 || !validScenarioDigest(a.DesiredSHA256):
	case a.ReportedRevision == 0 && a.ReportedSHA256 == "" && a.ReportedAt == 0 && a.AppliedRevision == 0 && a.AppliedSHA256 == "" && a.AppliedAt == 0:
		v.Confirmation = "waiting"
	case a.RegistrationVersion != 1:
		// Historical self-reports carry no registration generation. Once
		// registration rotates, a retained report cannot establish the
		// current generation's match or mismatch, even if its digest agrees.
	case a.ReportedRevision < 1 || !validScenarioDigest(a.ReportedSHA256) || a.ReportedAt <= 0:
	case a.ReportedRevision != a.DesiredRevision || a.ReportedSHA256 != a.DesiredSHA256:
		v.Confirmation = "mismatched"
	case a.Applied && a.AppliedAt > 0:
		v.Confirmation = "matched"
	}
	return v
}

func releaseProfile(ctx context.Context, tx *sql.Tx, id string, revision int, now time.Time) (ScenarioProfile, *job.Definition, error) {
	p := ScenarioProfile{Revision: revision}
	var raw string
	err := tx.QueryRowContext(ctx, `SELECT bundle_sha256, workflow_sha256,
		CASE WHEN length(CAST(definition AS BLOB))<=? THEN definition ELSE '' END
		FROM scenario_workflow_releases WHERE scenario_id=? AND revision=?`, scenario.MaxSpecBytes, id, revision).Scan(&p.Bundle, &p.Workflow, &raw)
	if errors.Is(err, sql.ErrNoRows) {
		return p, nil, nil
	}
	if err != nil {
		return p, nil, err
	}
	var d job.Definition
	decoder := json.NewDecoder(strings.NewReader(raw))
	decoder.DisallowUnknownFields()
	if !validScenarioDigest(p.Bundle) || scenario.CheckJSON([]byte(raw)) != nil || decoder.Decode(&d) != nil ||
		d.Validate() != nil || scenario.WorkflowDigest(&d) != p.Workflow {
		return p, nil, ErrScenarioAssignmentConflict
	}
	p.Published = true
	p.Permission = d.Permission
	p.HTTPToSSH = d.Allows("http", "ssh")
	p.SSHToMCP = d.Allows("ssh", "mcp")
	switch d.ObjectKind {
	case "review", "artifact", "dataset", job.DeviceOrderKind, "purchase_order", "shipment_batch", "training_plan":
		p.Kind = d.ObjectKind
	default:
		p.Kind = "custom"
	}
	if e := d.Enterprise; e != nil {
		i := e.Input
		view, n := e.ProjectAt("http", now)
		ssh, snapshot := e.ProjectAt("ssh", now)
		p.Calendar = &ScenarioWindow{
			Template: i.Template, Language: i.Language, TimeZone: i.TimeZone, Start: i.StartDate,
			BusinessDays: i.BusinessDays, ClosedDates: i.ClosedDates, ScheduleDays: i.ScheduleDays, SnapshotMinutes: i.SnapshotMins,
			Rolling: i.Rolling, HistoryEnd: e.HistoryEnd, PlacementEnd: i.PlacementUntil,
			State: view.Status, Revision: n, SSHState: ssh.Status, SSHRevision: snapshot,
			PlacementExpired: !now.Before(i.PlacementUntil), HistoryExpired: !now.Before(e.HistoryEnd),
		}
		if i.Template == job.DeviceHandoff {
			inWindow := !p.Calendar.PlacementExpired && !p.Calendar.HistoryExpired && e.DeviceReviewAllowed()
			live, backup := inWindow && view.CanPreview(), inWindow && ssh.CanPreview()
			p.Calendar.DeviceLiveEligible, p.Calendar.DeviceSSHEligible = &live, &backup
		}
		if e.Inventory != nil && (e.Inventory.ScenarioID != id || e.Inventory.ScenarioRevision != revision) {
			return p, nil, ErrScenarioAssignmentConflict
		}
		p.Access = accessProfile(e)
	}
	return p, &d, nil
}

func accessProfile(e *job.Enterprise) *ScenarioAccess {
	a := &ScenarioAccess{Binding: "default", Metadata: true, Preview: true, Receipt: true, Snapshot: true, Upstream: true}
	if e.Inventory != nil {
		i := e.Inventory.Inventory
		a.Binding = "unbound"
		a.Assets, a.Roles, a.Dependencies, a.Assignments = len(i.Assets), len(i.Roles), len(i.Dependencies), len(i.Assignments)
		if state := e.Inventory.WorkflowState(); state != nil {
			a.Binding = "bound"
			a.Metadata, a.Preview, a.Receipt = state.ReadMetadata, state.PreviewObject, state.ReviewReceipt
			a.Snapshot, a.Upstream = state.SnapshotAvailable, state.UpstreamReady
		}
	}
	if e.Input.Template == job.DeviceHandoff {
		eligible := e.DeviceReviewAllowed()
		a.DeviceGrant = &eligible
	}
	return a
}

func impactChanges(before, after *job.Definition, a, b ScenarioProfile) []string {
	out := []string{}
	add := func(changed bool, key string) {
		if changed {
			out = append(out, key)
		}
	}
	add(a.Bundle != b.Bundle, "bundle")
	add(a.Workflow != b.Workflow, "workflow")
	if before == nil || after == nil {
		return out
	}
	add(before.ObjectName != after.ObjectName || before.ObjectKind != after.ObjectKind, "object")
	add(before.ReceiptName != after.ReceiptName, "receipt")
	add(!reflect.DeepEqual(before.Roles, after.Roles), "roles")
	add(!reflect.DeepEqual(before.Links, after.Links) || !reflect.DeepEqual(before.Stages, after.Stages), "steps")
	left, right := before.Enterprise, after.Enterprise
	add((left == nil) != (right == nil), "history")
	if left == nil || right == nil {
		return out
	}
	add(left.ObjectID != right.ObjectID || left.Project != right.Project || left.Device != right.Device, "identity")
	add(left.Input.Template != right.Input.Template, "template")
	add(left.Input.Language != right.Input.Language, "language")
	add(left.Input.Seed != right.Input.Seed, "seed")
	add(left.Input.SnapshotMins != right.Input.SnapshotMins, "snapshot")
	add(left.Input.TimeZone != right.Input.TimeZone || left.Input.StartDate != right.Input.StartDate ||
		left.Input.Rolling != right.Input.Rolling || left.Input.ScheduleDays != right.Input.ScheduleDays ||
		!reflect.DeepEqual(left.Input.BusinessDays, right.Input.BusinessDays) ||
		!left.HistoryEnd.Equal(right.HistoryEnd) || !left.Input.PlacementUntil.Equal(right.Input.PlacementUntil), "calendar")
	add(!reflect.DeepEqual(left.Inventory, right.Inventory), "inventory")
	add(!reflect.DeepEqual(a.Access, b.Access), "access")
	add(!reflect.DeepEqual(left.Events, right.Events), "events")
	return out
}

// A count of a revoked or granted permission needs two inventories with a
// verified parent link. Equal totals on unrelated snapshots prove nothing.
// The center never returns the IDs, aliases, sites or raw diff.
func inventoryImpact(before, after *job.Definition) (string, map[string]int) {
	if before == nil || after == nil || before.Enterprise == nil || after.Enterprise == nil {
		return "", nil
	}
	left, right := before.Enterprise.Inventory, after.Enterprise.Inventory
	if left == nil && right == nil {
		return "", nil
	}
	if left == nil || right == nil {
		return "incomplete", nil
	}
	if left.SHA256 == right.SHA256 {
		return "same", nil
	}
	reverse := left.ScenarioRevision > right.ScenarioRevision
	if reverse {
		left, right = right, left
	}
	delta, err := world.Compare(left, *right, right.Inventory.Site)
	if err != nil {
		return "unlinked", nil
	}
	// Allow only fixed categories from world.Compare. Reverse the direction
	// when reviewing the impact of restoring an earlier inventory.
	pairs := map[string]string{
		"asset_added": "asset_removed", "asset_removed": "asset_added",
		"role_added": "role_revoked", "role_revoked": "role_added",
		"assignment_added": "assignment_revoked", "assignment_revoked": "assignment_added",
		"permission_granted": "permission_revoked", "permission_revoked": "permission_granted",
		"dependency_added": "dependency_removed", "dependency_removed": "dependency_added",
		"workflow_binding_changed": "workflow_binding_changed", "asset_renamed": "asset_renamed",
		"asset_kind_changed": "asset_kind_changed", "role_renamed": "role_renamed",
	}
	counts := map[string]int{}
	for _, change := range delta.Changes {
		opposite, known := pairs[change.Kind]
		if !known {
			return "incomplete", nil
		}
		if reverse {
			counts[opposite]++
		} else {
			counts[change.Kind]++
		}
	}
	if reverse {
		return "reverse", counts
	}
	return "direct", counts
}

// CompareScenario only reads published synthetic state. An assignment preview
// is intentionally limited to its selected node. A catalog comparison counts
// every assignment for the scenario and pages through the node list.
func (s *Store) CompareScenario(ctx context.Context, q ScenarioComparison) (ScenarioImpact, error) {
	var result ScenarioImpact
	err := s.Read(ctx, func(tx *sql.Tx) error {
		var err error
		result, err = scenarioImpactTx(ctx, tx, q, time.Now().UTC())
		return err
	})
	return result, err
}

func scenarioImpactTx(ctx context.Context, tx *sql.Tx, q ScenarioComparison, now time.Time) (ScenarioImpact, error) {
	out := ScenarioImpact{ScenarioID: q.ScenarioID, ObservedAt: now, Changed: []string{}, Action: "compare"}
	if !scenarioIDPattern.MatchString(q.ScenarioID) || q.To < 1 || q.To > 1_000_000 || q.From < 0 || q.From > 1_000_000 ||
		q.Offset < 0 || q.Offset > 1_000_000 || q.Limit < 0 || q.Limit > 100 {
		return out, ErrScenarioAssignmentInvalid
	}
	var current ScenarioAssignment
	var registration int
	if q.NodeID == "" {
		if q.From == 0 || q.ExpectedVersion != nil || q.Bundle != "" || q.Rollback || q.Standalone {
			return out, ErrScenarioAssignmentInvalid
		}
	} else {
		if len(q.NodeID) > 32 || !scenarioIDPattern.MatchString(q.NodeID) || q.From != 0 || q.ExpectedVersion == nil || *q.ExpectedVersion < 0 ||
			!validScenarioDigest(q.Bundle) || q.Offset != 0 || q.Limit != 0 {
			return out, ErrScenarioAssignmentInvalid
		}
		err := tx.QueryRowContext(ctx, "SELECT version FROM nodes WHERE id=? AND revoked=0", q.NodeID).Scan(&registration)
		if errors.Is(err, sql.ErrNoRows) {
			return out, ErrScenarioAssignmentMissing
		}
		if err != nil {
			return out, err
		}
		current, err = assignmentWithLifecycleTx(ctx, tx, q.ScenarioID, q.NodeID)
		if errors.Is(err, ErrScenarioAssignmentMissing) {
			current = ScenarioAssignment{NodeID: q.NodeID, State: "unassigned", RegistrationVersion: registration}
		} else if err != nil {
			return out, err
		}
		if current.Version != *q.ExpectedVersion || current.DesiredRevision == q.To || q.Rollback != (q.To < current.DesiredRevision) {
			return out, ErrScenarioAssignmentConflict
		}
		q.From = current.DesiredRevision
		selected := nodeView(current)
		out.Node = &selected
		out.Action = "assign"
		if q.Rollback {
			out.Action = "rollback"
		} else if q.From > 0 {
			out.Action = "upgrade"
		}
	}
	var from *job.Definition
	if q.From > 0 {
		before, d, err := releaseProfile(ctx, tx, q.ScenarioID, q.From, now)
		if err != nil {
			return out, err
		}
		if q.NodeID == "" && d == nil {
			return out, ErrScenarioAssignmentMissing
		}
		if q.NodeID != "" {
			if !validScenarioDigest(current.DesiredSHA256) || (d != nil && before.Bundle != current.DesiredSHA256) {
				return out, ErrScenarioAssignmentConflict
			}
			before.Bundle = current.DesiredSHA256
		}
		out.Before, from = &before, d
	}
	after, to, err := releaseProfile(ctx, tx, q.ScenarioID, q.To, now)
	if err != nil {
		return out, err
	}
	if q.NodeID == "" {
		if to == nil {
			return out, ErrScenarioAssignmentMissing
		}
		out.Footprint, err = scenarioFootprintTx(ctx, tx, q)
		if err != nil {
			return out, err
		}
	} else {
		if to == nil {
			if !q.Standalone || from != nil || q.Rollback {
				return out, ErrScenarioAssignmentConflict
			}
			after.Bundle = q.Bundle
		} else {
			if q.Standalone || q.Bundle != after.Bundle || (q.Rollback && from == nil) {
				return out, ErrScenarioAssignmentConflict
			}
			if err := checkWorkflowSlot(ctx, tx, q.ScenarioID, q.NodeID); err != nil {
				return out, err
			}
		}
	}
	out.After = after
	if out.Before != nil {
		out.Changed = impactChanges(from, to, *out.Before, after)
		out.InventoryRelationship, out.InventoryChanges = inventoryImpact(from, to)
	}
	if out.Node != nil {
		// Matching heartbeats refresh reported_at without changing the impact.
		// Bind all semantic states and the registration version, not that clock.
		current.ReportedAt = 0
		payload, err := json.Marshal(struct {
			Scenario             string
			Registration         int
			Current              ScenarioAssignment
			Before               *ScenarioProfile
			After                ScenarioProfile
			Action, Confirmation string
		}{q.ScenarioID, registration, current, out.Before, after, out.Action, out.Node.Confirmation})
		if err != nil {
			return out, err
		}
		sum := sha256.Sum256(payload)
		out.PreviewSHA256 = hex.EncodeToString(sum[:])
	}
	return out, nil
}

func scenarioFootprintTx(ctx context.Context, tx *sql.Tx, q ScenarioComparison) (*ScenarioFootprint, error) {
	if q.Limit == 0 {
		q.Limit = 10
	}
	f := &ScenarioFootprint{Offset: q.Offset, Limit: q.Limit, Items: []ScenarioNodeView{}}
	rows, err := tx.QueryContext(ctx, assignmentSelect+" WHERE a.scenario_id=? ORDER BY a.node_id", q.ScenarioID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		a, err := scanScenarioAssignment(rows)
		if err != nil {
			return nil, err
		}
		view := nodeView(a)
		if f.Total >= q.Offset && len(f.Items) < q.Limit {
			f.Items = append(f.Items, view)
		}
		f.Total++
		if a.RegistrationRevoked {
			f.Unregistered++
			continue
		}
		if a.State != "active" {
			continue
		}
		f.Active++
		if a.DesiredRevision == q.From {
			f.From++
		}
		if a.DesiredRevision == q.To {
			f.To++
		}
		switch view.Confirmation {
		case "matched":
			f.Matched++
		case "waiting":
			f.Waiting++
		case "mismatched":
			f.Mismatched++
		default:
			f.Unknown++
		}
	}
	return f, rows.Err()
}
