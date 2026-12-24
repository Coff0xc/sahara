package control

import (
	"database/sql"
	"net/http"
	"regexp"
	"slices"
	"strings"

	"github.com/Coff0xc/sahara/internal/api"
	"github.com/Coff0xc/sahara/internal/store"
	"github.com/Coff0xc/sahara/internal/workflow"
)

var workflowVersionFilter = regexp.MustCompile(`^[a-z0-9][a-z0-9@-]{0,63}$`)

type timelineItem struct {
	Session string  `json:"session_id"`
	Entry   string  `json:"entry"`
	Version string  `json:"scenario_version"`
	Risk    string  `json:"risk_level"`
	Last    float64 `json:"last_event_at"`
	Gaps    int     `json:"gap_count"`
}

type timelineFilter struct {
	stage, severity, version, gap string
	offset                        int
}

type timelinePage struct {
	filter     timelineFilter
	generation int64
	Items      []timelineItem `json:"items"`
	Versions   []string       `json:"versions"`
	More       bool           `json:"has_more"`
}

func (value *Server) workflowTimeline(writer http.ResponseWriter, request *http.Request) {
	query := request.URL.Query()
	stage, severity, version, gap := query.Get("stage"), query.Get("risk"), query.Get("version"), query.Get("gap")
	offset, err := queryInt(query.Get("offset"), 0, 0, 1<<30)
	if err != nil || !workflow.ValidTimelineStage(stage) ||
		!slices.Contains([]string{"", "low", "medium", "high", "unknown"}, severity) ||
		(version != "" && !workflowVersionFilter.MatchString(version)) ||
		!slices.Contains([]string{"", "any", "none", "retention_gap", "origin_unavailable", "retained_destination_missing"}, gap) {
		api.Error(writer, http.StatusUnprocessableEntity, "validation_failed")
		return
	}
	ctx := request.Context()
	filter := timelineFilter{stage, severity, version, gap, offset}
	var page *timelinePage
	var generation int64
	var tasks []workflow.Task
	err = value.Store.Read(ctx, func(tx *sql.Tx) error {
		if err := tx.QueryRowContext(ctx, "SELECT generation FROM workflow_revision WHERE id=1").Scan(&generation); err != nil {
			return err
		}
		if cached := value.timeline.Load(); cached != nil && cached.filter == filter && cached.generation == generation {
			page = cached
			return nil
		}
		var err error
		tasks, err = store.WorkflowTasksTx(ctx, tx, "")
		return err
	})
	if err != nil {
		value.storageError(writer, err)
		return
	}
	if page == nil {
		page = filter.page(tasks, generation)
		value.timeline.Store(page)
	}
	writer.Header().Set("Cache-Control", "no-store")
	api.JSON(writer, http.StatusOK, page)
}

func (f timelineFilter) page(tasks []workflow.Task, generation int64) *timelinePage {
	stage, severity, version, gap := f.stage, f.severity, f.version, f.gap
	items := []timelineItem{}
	versions := []string{}
	for _, task := range tasks {
		if !slices.Contains(versions, task.ScenarioVersion) {
			versions = append(versions, task.ScenarioVersion)
		}
		if (stage != "" && task.Stages[stage] != "observed") ||
			(severity != "" && severity != task.RiskLevel) ||
			(version != "" && version != task.ScenarioVersion &&
				!slices.ContainsFunc(task.Events, func(event workflow.Event) bool { return event.ScenarioVersion == version })) ||
			!matchesTimelineGap(gap, task.Gaps) {
			continue
		}
		last := task.Events[len(task.Events)-1]
		items = append(items, timelineItem{last.Session, task.Entry, task.ScenarioVersion, task.RiskLevel, last.Received, len(task.Gaps)})
	}
	slices.Sort(versions)
	slices.SortStableFunc(items, func(a, b timelineItem) int {
		switch {
		case a.Last > b.Last:
			return -1
		case a.Last < b.Last:
			return 1
		default:
			return strings.Compare(a.Session, b.Session)
		}
	})
	start := min(f.offset, len(items))
	end := min(start+20, len(items))
	// Copy only one bounded page so a large result cannot pin all tasks.
	return &timelinePage{filter: f, generation: generation, Items: slices.Clone(items[start:end]), Versions: versions, More: end < len(items)}
}

func matchesTimelineGap(filter string, gaps []string) bool {
	switch filter {
	case "":
		return true
	case "any":
		return len(gaps) > 0
	case "none":
		return len(gaps) == 0
	default:
		return slices.ContainsFunc(gaps, func(gap string) bool {
			kind, _, _ := strings.Cut(gap, ":")
			return kind == filter
		})
	}
}
