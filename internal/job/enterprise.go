package job

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"time"
	_ "time/tzdata" // Keep IANA calendars available in minimal container images.

	"github.com/Coff0xc/sahara/internal/world"
)

const EnterpriseVersion = 1

var syntheticSite = regexp.MustCompile(`^[a-z][a-z0-9-]{0,30}[a-z0-9]$|^[a-z]$`)

type EnterpriseInput struct {
	Version        int       `json:"version"`
	Site           string    `json:"site"`
	Organization   string    `json:"organization"`
	Industry       string    `json:"industry"`
	Size           string    `json:"size"`
	Region         string    `json:"region"`
	Language       string    `json:"language"`
	Template       string    `json:"template"`
	Seed           uint64    `json:"seed"`
	StartDate      string    `json:"start_date"`
	TimeZone       string    `json:"time_zone"`
	BusinessDays   []string  `json:"business_days"`
	ScheduleDays   int       `json:"schedule_days"`
	SnapshotMins   int       `json:"snapshot_minutes"`
	MaxEvents      int       `json:"max_events"`
	PlacementUntil time.Time `json:"placement_until"`
	Rolling        bool      `json:"rolling,omitempty"`
}

type Enterprise struct {
	Input      EnterpriseInput `json:"input"`
	Project    string          `json:"project"`
	Groups     []string        `json:"groups"`
	Device     string          `json:"device"`
	ObjectID   string          `json:"object_id"`
	Events     []BusinessEvent `json:"events"`
	HistoryEnd time.Time       `json:"history_end"`
	Inventory  *world.Frozen   `json:"inventory,omitempty"`
}

type BusinessEvent struct {
	ID              string    `json:"id"`
	Source          string    `json:"source"`
	Kind            string    `json:"kind"`
	At              time.Time `json:"effective_at"`
	Edition         int       `json:"edition,omitempty"`
	Revision        int       `json:"revision,omitempty"`
	Previous        string    `json:"previous_event,omitempty"`
	InventorySHA256 string    `json:"inventory_sha256,omitempty"`
	AssetID         string    `json:"asset_id,omitempty"`
	Reason          string    `json:"reason,omitempty"`
}

type BusinessRecord struct {
	Project     string            `json:"project"`
	OwnerGroup  string            `json:"owner_group"`
	Location    string            `json:"location"`
	Edition     int               `json:"edition"`
	Permission  string            `json:"permission"`
	Maintenance *MaintenanceOrder `json:"maintenance,omitempty"`
}

type BusinessView struct {
	Status                string               `json:"status"`
	Edition               int                  `json:"edition,omitempty"`
	Language              string               `json:"language"`
	Source                string               `json:"source"`
	SourceEvent           string               `json:"source_event,omitempty"`
	EffectiveAt           *time.Time           `json:"effective_at,omitempty"`
	SnapshotAt            time.Time            `json:"snapshot_at"`
	ObservedAt            time.Time            `json:"observed_at"`
	MaxStalenessSecond    int                  `json:"max_staleness_seconds"`
	ContentSHA256         string               `json:"content_sha256,omitempty"`
	Record                *BusinessRecord      `json:"record,omitempty"`
	PreviewAllowed        *bool                `json:"preview_allowed,omitempty"`
	InventorySHA256       string               `json:"inventory_sha256,omitempty"`
	InventoryRevision     int                  `json:"inventory_revision,omitempty"`
	InventoryAccess       *world.WorkflowState `json:"inventory_access,omitempty"`
	InventorySite         string               `json:"inventory_site,omitempty"`
	PreviousRevisionEvent string               `json:"previous_revision_event,omitempty"`
}

// CompileEnterprise freezes only schema-validated synthetic facts. It neither
// imports user records nor calls a model. Never use the seed to mint credentials.
func CompileEnterprise(input EnterpriseInput) (*Enterprise, error) {
	return CompileEnterpriseForInventory(input, nil)
}

// CompileEnterpriseForInventory applies only the frozen synthetic workflow
// graph. Older inventories have no workflow binding and keep their calendar.
func CompileEnterpriseForInventory(input EnterpriseInput, inventory *world.Frozen) (*Enterprise, error) {
	if input.Version != EnterpriseVersion ||
		!syntheticSite.MatchString(input.Site) || !safeLabel.MatchString(input.Organization) ||
		!safeName.MatchString(input.Industry) || !safeName.MatchString(input.Region) ||
		!slices.Contains([]string{"small", "medium", "large"}, input.Size) ||
		!slices.Contains([]string{"en", "zh-CN"}, input.Language) ||
		!slices.Contains([]string{"artifact-search", "data-catalog", DeviceHandoff}, input.Template) {
		return nil, errors.New("invalid synthetic enterprise identity, template, or locale")
	}
	if input.ScheduleDays < 1 || input.ScheduleDays > 14 ||
		input.SnapshotMins < 2 || input.SnapshotMins > 15 ||
		input.MaxEvents < 1 || input.MaxEvents > 87 ||
		len(input.BusinessDays) == 0 || len(input.BusinessDays) > 7 {
		return nil, errors.New("enterprise calendar or event budget is out of bounds")
	}
	if input.TimeZone == "" || input.TimeZone == "Local" {
		return nil, errors.New("explicit IANA time zone required")
	}
	location, err := time.LoadLocation(input.TimeZone)
	if err != nil {
		return nil, fmt.Errorf("invalid IANA time zone: %w", err)
	}
	start, err := time.ParseInLocation(time.DateOnly, input.StartDate, location)
	if err != nil || start.Year() < 2020 || start.Year() > 2099 {
		return nil, errors.New("invalid start date; expected YYYY-MM-DD in 2020–2100")
	}
	workdays := make(map[time.Weekday]bool, len(input.BusinessDays))
	days := []string{"sun", "mon", "tue", "wed", "thu", "fri", "sat"}
	for _, label := range input.BusinessDays {
		day := slices.Index(days, label)
		if day < 0 || workdays[time.Weekday(day)] {
			return nil, errors.New("invalid or repeated business day")
		}
		workdays[time.Weekday(day)] = true
	}
	if !workdays[start.Weekday()] {
		return nil, errors.New("start date must be a scheduled business day")
	}
	input.BusinessDays = slices.DeleteFunc(slices.Clone(days), func(day string) bool {
		return !slices.Contains(input.BusinessDays, day)
	})
	input.PlacementUntil = input.PlacementUntil.UTC()
	historyEnd := start.AddDate(0, 0, input.ScheduleDays).UTC()
	if input.PlacementUntil.Before(historyEnd) || input.PlacementUntil.After(historyEnd.AddDate(1, 0, 0)) {
		return nil, errors.New("placement expiration must cover the calendar and end within one year after it")
	}

	if inventory != nil {
		if err := inventory.Validate(input.Site); err != nil {
			return nil, err
		}
		frozen := inventory.Clone()
		inventory = &frozen
	}
	state := inventory.WorkflowState()
	identifier := enterpriseDigest(struct {
		Site, Template string
	}{input.Site, input.Template})
	content := enterpriseDigest(input)
	enterprise := &Enterprise{
		Input: input, Project: input.Template + "-" + content[:8],
		Groups: []string{"artifact-maintainers", "catalog-maintainers"},
		Device: "backup-" + content[8:16], ObjectID: identifier[:32], HistoryEnd: historyEnd, Inventory: inventory,
	}
	if input.Rolling {
		enterprise.HistoryEnd = input.PlacementUntil
	}
	if input.Template == DeviceHandoff {
		if inventory != nil && state == nil {
			return nil, errors.New("device handoff requires a workflow binding for an imported inventory")
		}
		enterprise.Device = "unit-" + identifier[:8]
		enterprise.Groups = []string{"inspection-team", "shift-review"}
	}
	revision := 0
	appendEvent := func(at time.Time, kind string, edition int, changesObject bool, reason string) {
		event := BusinessEvent{Source: "synthetic_schedule", Kind: kind, At: at.UTC(), Edition: edition, Reason: reason}
		if state != nil {
			event.Source, event.InventorySHA256, event.AssetID = "inventory_schedule", inventory.SHA256, state.AssetID
		}
		if changesObject {
			revision++
			event.Revision = revision
		}
		if len(enterprise.Events) != 0 {
			event.Previous = enterprise.Events[len(enterprise.Events)-1].ID
		}
		event.ID = enterpriseDigest(struct {
			History string
			Event   BusinessEvent
		}{content, event})
		enterprise.Events = append(enterprise.Events, event)
	}
	add := func(at time.Time, kind string, edition int, changesObject bool) {
		appendEvent(at, kind, edition, changesObject, "")
	}
	// Calendar construction uses wall time for shift changes across DST.
	at := func(day time.Time, hour, minute int) time.Time {
		return time.Date(day.Year(), day.Month(), day.Day(), hour, minute, 0, 0, location)
	}
	prepare, failure, success := "shift_scheduled", "build_failed", "build_succeeded"
	if input.Template == "data-catalog" {
		prepare, failure, success = "catalog_shift_scheduled", "ingest_failed", "ingest_succeeded"
	}
	edition := 42
	if input.Template == DeviceHandoff {
		edition = 1
	} else {
		add(at(start.AddDate(0, 0, -7), 9, 0), prepare, 0, false)
		add(at(start.AddDate(0, 0, -7), 9, 20), failure, 0, false)
		add(at(start.AddDate(0, 0, -7), 9, 30), "shift_handover", 0, false)
	}
	for offset := range input.ScheduleDays {
		day := start.AddDate(0, 0, offset)
		if !workdays[day.Weekday()] {
			continue
		}
		if input.Template == DeviceHandoff {
			enterprise.deviceDay(day, edition, state, func(at time.Time, kind, reason string) {
				appendEvent(at, kind, edition, true, reason)
			})
			edition++
			continue
		}
		add(at(day, 7, 0), prepare, 0, false)
		ready := at(day, 8, 15+int((input.Seed+uint64(offset))%15))
		end := at(day, 18, 0)
		if state == nil {
			add(ready, success, edition, false)
			add(at(day, 9, 0), "approved", edition, true)
			add(at(day, 9, 4), "withdrawn", edition, true)
			add(at(day, 10, 0), "reapproved", edition, true)
			add(end, "expired", edition, true)
		} else {
			appendInventoryDay(state, ready, end, edition, success, appendEvent)
		}
		edition++
	}
	if len(enterprise.Events) > input.MaxEvents {
		return nil, errors.New("compiled history exceeds the configured event budget")
	}
	return enterprise, nil
}

func enterpriseDigest(value any) string {
	raw, _ := json.Marshal(value) // Only fixed JSON-serializable schema values are hashed.
	digest := sha256.Sum256(raw)
	return hex.EncodeToString(digest[:])
}

func (e Enterprise) Clone() Enterprise {
	e.Input.BusinessDays = slices.Clone(e.Input.BusinessDays)
	e.Groups = slices.Clone(e.Groups)
	e.Events = slices.Clone(e.Events)
	if e.Inventory != nil {
		inventory := e.Inventory.Clone()
		e.Inventory = &inventory
	}
	return e
}

// ProjectAt derives an immutable revision as of the protocol's visible time.
// SSH refreshes on schedule; HTTP and MCP read the same live state.
func (e Enterprise) ProjectAt(protocol string, now time.Time) (BusinessView, int) {
	now = now.UTC()
	view := BusinessView{Status: "pending", Source: "live", Language: e.Input.Language, SnapshotAt: now, ObservedAt: now}
	if e.Inventory != nil {
		view.InventorySHA256 = e.Inventory.SHA256
		view.InventoryRevision = e.Inventory.Inventory.Revision
	}
	view.InventoryAccess = e.Inventory.WorkflowState()
	if view.InventoryAccess != nil {
		view.InventorySite = e.Input.Site
	}
	if protocol == "ssh" {
		if view.InventoryAccess != nil && !view.InventoryAccess.SnapshotAvailable {
			view.Source, view.Status = "backup_snapshot", "unavailable"
			return view, 0
		}
		interval := time.Duration(e.Input.SnapshotMins) * time.Minute
		// Align to local midnight so the configured lag has the same meaning in every zone.
		location, err := time.LoadLocation(e.Input.TimeZone)
		if err != nil {
			view.Status, view.Source = "unavailable", "backup_snapshot"
			return view, 0
		}
		local := now.In(location)
		start := time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, location).UTC()
		view.Source = "backup_snapshot"
		view.SnapshotAt = start.Add(now.Sub(start).Truncate(interval))
		view.MaxStalenessSecond = int(interval / time.Second)
	}
	event, previous := e.latestRevision(view.SnapshotAt, view.InventoryAccess)
	if event.Revision != 0 {
		view.Status = event.Kind
		if !now.Before(e.HistoryEnd) {
			view.Status = "unavailable"
		}
		view.Edition = event.Edition
		view.SourceEvent = event.ID
		view.EffectiveAt = &event.At
		if view.InventoryAccess != nil {
			view.PreviousRevisionEvent = previous
		}
		record := BusinessRecord{Project: e.Project, OwnerGroup: "artifact-maintainers", Edition: event.Edition,
			Permission: "preview_only", Location: fmt.Sprintf("releases/%d/manifest.json", event.Edition)}
		if e.Input.Template == "data-catalog" {
			record.OwnerGroup = "catalog-maintainers"
			record.Location = fmt.Sprintf("catalog/%d/dictionary.json", event.Edition)
		} else if e.Input.Template == DeviceHandoff {
			if view.Status == "unavailable" {
				return view, event.Revision
			}
			e.deviceRecord(event, &record)
		}
		if access := view.InventoryAccess; access != nil {
			if !access.ReadMetadata {
				return view, event.Revision
			}
			record.Project, record.OwnerGroup = access.Alias, access.OwnerGroup
			if !access.PreviewObject || !access.UpstreamReady {
				record.Permission = "metadata_only"
			}
		}
		view.Record = &record
		if record.Maintenance != nil {
			// Authorization changes with observation time. Keep it out of the
			// immutable record hash so a legitimate old snapshot stays verifiable.
			allowed := view.CanPreview()
			view.PreviewAllowed = &allowed
		}
		view.ContentSHA256 = enterpriseDigest(struct {
			Object string
			Event  BusinessEvent
			Record BusinessRecord
		}{e.ObjectID, event, record})
		return view, event.Revision
	}
	return view, 0
}

func (e Enterprise) latestRevision(at time.Time, state *world.WorkflowState) (BusinessEvent, string) {
	if e.Input.Rolling {
		if event, previous := e.rollingRevision(at, state); event.Revision != 0 {
			return event, previous
		}
	}
	var latest BusinessEvent
	for i := len(e.Events) - 1; i >= 0; i-- {
		event := e.Events[i]
		if event.Revision == 0 || event.At.After(at) {
			continue
		}
		if latest.Revision != 0 {
			return latest, event.ID
		}
		latest = event
	}
	return latest, ""
}
