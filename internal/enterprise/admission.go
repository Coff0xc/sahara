package enterprise

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"time"

	"github.com/Coff0xc/sahara/internal/job"
	"github.com/Coff0xc/sahara/internal/privatefile"
)

var ErrAdmission = errors.New("invalid synthetic template admission evidence")

type AdmissionValue struct {
	Template string   `json:"template"`
	Tasks    int      `json:"independent_tasks"`
	Correct  int      `json:"correct_closed"`
	Verified int64    `json:"verified_task_millicny"`
	Other    int64    `json:"unassigned_millicny"`
	Total    *int64   `json:"total_millicny"`
	PerClose *float64 `json:"millicny_per_correct_close"`
	Missing  int      `json:"unpriced_operations"`
}

type AdmissionValueResult struct {
	Lines     []AdmissionValue `json:"lines"`
	Digest    string           `json:"valuation_sha256"`
	Decision  string           `json:"decision"`
	Preferred string           `json:"preferred,omitempty"`
}

// Recompute independent tasks and all costs before comparing. Unattributed
// spending is included in the line budget but never adds an independent
// task. No weighted trade-off or absolute return threshold is assumed.
func CompareAdmissionValue(batch ValueBatch) (AdmissionValueResult, error) {
	value, err := ReconcileValue(batch)
	if err != nil {
		return AdmissionValueResult{}, err
	}
	report := AdmissionValueResult{Digest: digest(value), Decision: "insufficient"}
	complete := value.Deferred == 0
	for _, line := range capabilityLines {
		item := AdmissionValue{Template: line}
		for _, group := range value.Groups {
			if group.Template != line {
				continue
			}
			item.Tasks += group.Tasks
			item.Correct += group.Valid
			item.Missing += group.Costs.Missing + group.Excluded.Missing
			item.Verified += group.Costs.Minutes*value.LaborRate + group.Costs.Known.Model + group.Costs.Known.Retention
			item.Other += group.Excluded.Minutes*value.LaborRate + group.Excluded.Known.Model + group.Excluded.Known.Retention
		}
		if item.Missing == 0 {
			cost := item.Verified + item.Other
			item.Total = &cost
			if item.Correct > 0 {
				ratio := float64(cost) / float64(item.Correct)
				item.PerClose = &ratio
			}
		}
		if item.Tasks < 100 || item.PerClose == nil {
			complete = false
		}
		report.Lines = append(report.Lines, item)
	}
	if !complete {
		return report, nil
	}
	report.Decision = "no_dominant_line"
	for i, a := range report.Lines {
		b := report.Lines[1-i]
		// Compare exact fractions. ValueBatch bounds charges and row counts.
		y1, y2 := a.Correct*b.Tasks, b.Correct*a.Tasks
		c1, c2 := *a.Total*int64(b.Correct), *b.Total*int64(a.Correct)
		if y1 >= y2 && c1 <= c2 && (y1 > y2 || c1 < c2) {
			report.Decision = "deepen_existing"
			report.Preferred = a.Template
		}
	}
	return report, nil
}

type AdmissionObservation struct {
	At       time.Time `json:"observed_at"`
	Status   string    `json:"state"`
	Revision int       `json:"revision"`
	Visible  bool      `json:"preview_allowed"`
	Source   string    `json:"source_sha256"`
	Content  string    `json:"record_sha256"`
}

type AdmissionTrial struct {
	Template    string               `json:"template"`
	Roles       []job.View           `json:"roles"`
	Definition  string               `json:"definition_sha256"`
	Inventory   string               `json:"inventory_sha256"`
	Positive    AdmissionObservation `json:"positive"`
	Negative    AdmissionObservation `json:"negative"`
	Expired     AdmissionObservation `json:"expired"`
	Restored    bool                 `json:"historical_projection_restored"`
	Reactivated bool                 `json:"reactivated"`
	Purged      bool                 `json:"temporary_files_removed"`
}

func admissionSample(e *job.Enterprise, at time.Time) (AdmissionObservation, error) {
	v, n := e.ProjectAt("http", at)
	if n < 1 || v.InventoryAccess == nil || !calendarDigest(v.SourceEvent) || !calendarDigest(v.ContentSHA256) || v.Record == nil {
		return AdmissionObservation{}, ErrAdmission
	}
	// Exercise the installed local object decoder. This round trip does
	// not establish an independent client's product or version.
	object := job.Object{ID: e.ObjectID, Revision: n, Generation: 1, Business: &v}
	raw, err := json.Marshal(struct {
		Object job.Object `json:"object"`
	}{object})
	if err != nil {
		return AdmissionObservation{}, ErrAdmission
	}
	decoded, ok := job.ReadObject(string(raw))
	if !ok || decoded.Business == nil || digest(decoded) != digest(object) {
		return AdmissionObservation{}, ErrAdmission
	}
	view := decoded.Business
	return AdmissionObservation{at, view.Status, decoded.Revision, view.CanPreview(), view.SourceEvent, view.ContentSHA256}, nil
}

// Only the two installed review domains are in this comparison. The caller
// cannot submit domain content, roles, credentials, node IDs or destinations.
func admissionCompile(name string) (AdmissionTrial, CalendarObject, error) {
	var trial AdmissionTrial
	var bad CalendarObject
	if name != "shipment-review" && name != "training-review" {
		return trial, bad, ErrAdmission
	}
	domain, ok := job.FindDomain(name)
	if !ok {
		return trial, bad, ErrAdmission
	}
	def := domain.Definition("zh-CN")
	if def.Validate() != nil || def.Permission != "preview_only" || len(def.Roles) != 3 || !def.Allows("http", "ssh") || !def.Allows("ssh", "mcp") {
		return trial, bad, ErrAdmission
	}
	b := Binding{"synthetic", "synthetic-lab", "synthetic-template", "synthetic-lab"}
	spec := SyntheticCalendar(b)
	obj, engine, err := calendarObject(spec, name, time.Date(2027, 2, 24, 5, 0, 0, 0, time.UTC))
	if err != nil {
		return trial, bad, err
	}
	trial = AdmissionTrial{Template: name, Roles: def.Roles, Definition: digest(def), Inventory: obj.Inventory.SHA256}
	at := time.Date(2027, 2, 22, 14, 0, 0, 0, time.UTC)
	trial.Positive, err = admissionSample(engine, at)
	if err != nil || !trial.Positive.Visible || trial.Positive.Status != "approved" {
		return AdmissionTrial{}, bad, ErrAdmission
	}
	trial.Negative, err = admissionSample(engine, at.Add(4*time.Minute))
	if err != nil || trial.Negative.Visible || trial.Negative.Status != "withdrawn" || trial.Negative.Revision <= trial.Positive.Revision {
		return AdmissionTrial{}, bad, ErrAdmission
	}
	trial.Expired, err = admissionSample(engine, at.Add(9*time.Hour))
	if err != nil || trial.Expired.Visible || trial.Expired.Status != "expired" || trial.Expired.Revision <= trial.Negative.Revision {
		return AdmissionTrial{}, bad, ErrAdmission
	}
	return trial, obj, nil
}

func admissionReload(raw []byte, pin string) (AdmissionTrial, error) {
	var obj CalendarObject
	if Decode(bytes.NewReader(raw), &obj) != nil || digest(obj) != pin {
		return AdmissionTrial{}, ErrAdmission
	}
	trial, expected, err := admissionCompile(obj.Template)
	if err != nil || digest(expected) != pin {
		return AdmissionTrial{}, ErrAdmission
	}
	return trial, nil
}

// RunTemplateTrial creates only private local projections. Recovery is an
// archival replay. Deleting the active copy or restoring the retained
// material never schedules a service or renews the authorization.
func RunTemplateTrial(name string) (AdmissionTrial, error) {
	var bad AdmissionTrial
	trial, obj, err := admissionCompile(name)
	if err != nil {
		return bad, err
	}
	raw, err := json.Marshal(obj)
	if err != nil {
		return bad, err
	}
	dir, err := privatefile.MkdirTemp("", "sahara-admission-")
	if err != nil {
		return bad, err
	}
	done := false
	defer func() {
		if !done {
			_ = os.Remove(dir)
		}
	}()
	if privatefile.CheckDirectory(dir) != nil {
		return bad, ErrAdmission
	}
	active := filepath.Join(dir, "projection.json")
	archived := filepath.Join(dir, "archive.json")
	for _, path := range []string{active, archived} {
		if err := privatefile.WriteExclusive(path, raw); err != nil {
			return bad, err
		}
		defer func() {
			if !done {
				_ = os.Remove(path)
			}
		}()
	}
	pin := digest(obj)
	recoverFile := func(path string) (AdmissionTrial, error) {
		info, err := privatefile.StatRegular(path)
		if err != nil || info.Size() != int64(len(raw)) {
			return bad, ErrAdmission
		}
		data, err := os.ReadFile(path)
		if err != nil || !bytes.Equal(raw, data) {
			return bad, ErrAdmission
		}
		return admissionReload(data, pin)
	}
	initial, err := recoverFile(active)
	if err != nil || digest(initial) != digest(trial) || initial.Expired.Visible || os.Remove(active) != nil {
		return bad, ErrAdmission
	}
	if _, err = os.Lstat(active); !errors.Is(err, os.ErrNotExist) {
		return bad, ErrAdmission
	}
	replay, err := recoverFile(archived)
	if err != nil || digest(replay) != digest(initial) {
		return bad, ErrAdmission
	}
	trial.Restored = true
	trial.Reactivated = replay.Expired.Visible
	if err = os.Remove(archived); err != nil {
		return bad, err
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 0 || os.Remove(dir) != nil {
		return bad, ErrAdmission
	}
	trial.Purged = true
	done = true
	return trial, nil
}
