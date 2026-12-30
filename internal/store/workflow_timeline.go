package store

import (
	"cmp"
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"slices"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/Coff0xc/sahara/internal/workflow"
)

var ErrTimelineChanged = errors.New("workflow timeline generation changed")

// Only projection data can survive the request. Do not extend these records
// with events, business objects, links, raw gap references or risk decisions.
type WorkflowListItem struct {
	Session string  `json:"session_id"`
	Entry   string  `json:"entry"`
	Version string  `json:"scenario_version"`
	Risk    string  `json:"risk_level"`
	Last    float64 `json:"last_event_at"`
	Gaps    int     `json:"gap_count"`
}

type workflowListRow struct {
	item     WorkflowListItem
	observed uint32
	gaps     uint8
	aliases  []string
	// Only multi-session tasks need the old membership to detect a split.
	members []string
}

type WorkflowTimelineIndex struct {
	generation  int64
	epoch       string
	versions    []string
	rows        []workflowListRow
	incremental bool
	reprojected int
}

type workflowTimelineCache struct {
	once    sync.Once
	build   chan struct{}
	current atomic.Pointer[WorkflowTimelineIndex]
	changes timelineChanges
}

var listStages = []string{workflow.Display, workflow.Attempt, workflow.Admission, workflow.Use, workflow.Selection, workflow.Revision, workflow.Handoff, workflow.Issuance, workflow.Redemption, workflow.Receipt, workflow.Denial, workflow.Timeout, workflow.Stop, workflow.Alert}
var listGaps = []string{"retention_gap", "origin_unavailable", "retained_destination_missing", "investigation_review_required"}

func projectTimeline(ctx context.Context, tasks []workflow.Task, generation int64) (*WorkflowTimelineIndex, error) {
	idx := &WorkflowTimelineIndex{generation: generation, epoch: rand.Text(), versions: []string{}, rows: make([]workflowListRow, 0, len(tasks))}
	for i, task := range tasks {
		if i%128 == 0 && ctx.Err() != nil {
			return nil, ctx.Err()
		}
		last := task.Events[len(task.Events)-1]
		row := workflowListRow{item: WorkflowListItem{Session: last.Session, Entry: task.Entry, Version: task.ScenarioVersion, Risk: task.RiskLevel, Last: last.Received, Gaps: len(task.Gaps)}}
		if len(task.Sessions) > 1 {
			row.members = task.Sessions
		}
		for bit, name := range listStages {
			if task.Stages[name] == "observed" {
				row.observed |= 1 << bit
			}
		}
		for _, gap := range task.Gaps {
			kind, _, _ := strings.Cut(gap, ":")
			if bit := slices.Index(listGaps, kind); bit >= 0 {
				row.gaps |= 1 << bit
			}
		}
		for _, e := range task.Events {
			if v := e.ScenarioVersion; v != "" && v != row.item.Version && !slices.Contains(row.aliases, v) {
				row.aliases = append(row.aliases, v)
			}
		}
		idx.rows = append(idx.rows, row)
	}
	idx.reprojected = len(idx.rows)
	slices.SortFunc(idx.rows, timelineLess)
	idx.rebuildVersions()
	return idx, ctx.Err()
}

func timelineLess(a, b workflowListRow) int {
	if n := cmp.Compare(b.item.Last, a.item.Last); n != 0 {
		return n
	}
	return cmp.Compare(a.item.Session, b.item.Session)
}

func (idx *WorkflowTimelineIndex) rebuildVersions() {
	idx.versions = []string{}
	seen := map[string]bool{}
	add := func(version string) {
		if !seen[version] {
			seen[version] = true
			idx.versions = append(idx.versions, version)
		}
	}
	for i := range idx.rows {
		add(idx.rows[i].item.Version)
		for _, alias := range idx.rows[i].aliases {
			add(alias)
		}
	}
	slices.Sort(idx.versions)
}

func (idx *WorkflowTimelineIndex) Generation() int64 { return idx.generation }
func (idx *WorkflowTimelineIndex) Epoch() string     { return idx.epoch }

// Page filters small scalar records in stable order. Stop at the first
// matching extra row instead of copying a result proportional to the history.
func (idx *WorkflowTimelineIndex) Page(stage, risk, version, gap string, offset int) ([]WorkflowListItem, []string, bool) {
	items := make([]WorkflowListItem, 0, 20)
	stageBit, gapBit := slices.Index(listStages, stage), slices.Index(listGaps, gap)
	rows := idx.rows
	if stage == "" && risk == "" && version == "" && gap == "" {
		rows = rows[min(offset, len(rows)):]
		offset = 0
	}
	for _, row := range rows {
		if stage != "" && (stageBit < 0 || row.observed&(1<<stageBit) == 0) ||
			risk != "" && risk != row.item.Risk ||
			version != "" && version != row.item.Version && !slices.Contains(row.aliases, version) {
			continue
		}
		switch gap {
		case "":
		case "any":
			if row.item.Gaps == 0 {
				continue
			}
		case "none":
			if row.item.Gaps != 0 {
				continue
			}
		default:
			if gapBit < 0 || row.gaps&(1<<gapBit) == 0 {
				continue
			}
		}
		if offset > 0 {
			offset--
			continue
		}
		if len(items) == cap(items) {
			return items, slices.Clone(idx.versions), true
		}
		items = append(items, row.item)
	}
	return items, slices.Clone(idx.versions), false
}

// WorkflowTimeline returns one immutable, generation-consistent projection
// per store. A nonnegative expected generation is the cursor's pinned read.
// Cold loads coalesce. Grouping and sorting run after releasing the SQL reader.
func (s *Store) WorkflowTimeline(ctx context.Context, expected int64) (*WorkflowTimelineIndex, error) {
	const revision = "SELECT generation FROM workflow_revision WHERE id=1"
	cache := &s.summary.timeline
	lookup := func(generation int64) (*WorkflowTimelineIndex, error) {
		if expected >= 0 && expected != generation {
			return nil, ErrTimelineChanged
		}
		if index := cache.current.Load(); index != nil && index.generation == generation {
			return index, nil
		}
		return nil, nil
	}
	var generation int64
	if err := s.DB.QueryRowContext(ctx, revision).Scan(&generation); err != nil {
		return nil, err
	}
	if idx, err := lookup(generation); idx != nil || err != nil {
		return idx, err
	}
	cache.once.Do(func() { cache.build = make(chan struct{}, 1) })
	select {
	case cache.build <- struct{}{}:
		defer func() { <-cache.build }()
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	var index *WorkflowTimelineIndex
	var pending timelineRead
	err := s.Read(ctx, func(tx *sql.Tx) error {
		if err := tx.QueryRowContext(ctx, revision).Scan(&generation); err != nil {
			return err
		}
		var err error
		index, err = lookup(generation)
		if err != nil || index != nil {
			return err
		}
		pending, err = cache.readProjection(ctx, tx, generation, s)
		return err
	})
	if err != nil || index != nil {
		return index, err
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	index, err = pending.project(ctx, generation)
	if err != nil {
		return nil, err
	}
	cache.current.Store(index)
	return index, nil
}
