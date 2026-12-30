package control

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Coff0xc/sahara/internal/api"
	"github.com/Coff0xc/sahara/internal/job"
	"github.com/Coff0xc/sahara/internal/model"
	"github.com/Coff0xc/sahara/internal/operator"
	"github.com/Coff0xc/sahara/internal/sourcecontext"
	"github.com/Coff0xc/sahara/internal/workflow"
)

const (
	sessionPathRoute = "GET /api/v1/sessions/{session_id}/path"
	pathEventLimit   = 256
	pathLinkLimit    = 50
)

type pathStats struct {
	Seq   int     `json:"seq"`
	Count int     `json:"count"`
	First float64 `json:"first_at"`
	Last  float64 `json:"last_at"`
}

func (s *pathStats) add(at float64) {
	if s.Count == 0 {
		s.First, s.Last = at, at
	}
	s.Count++
	s.First, s.Last = min(s.First, at), max(s.Last, at)
}

type observedPathNode struct {
	ID       string `json:"id"`
	Label    string `json:"label"`
	Protocol string `json:"protocol"`
	Target   string `json:"target"`
	Selected bool   `json:"selected"`
	pathStats
}

type pathLink struct {
	From string `json:"from"`
	To   string `json:"to"`
}

type observedPathEdge struct {
	pathLink
	Basis string `json:"basis"`
	pathStats
}

type pathGap struct {
	Reason string `json:"reason"`
	Count  int    `json:"count"`
}

type observedPath struct {
	Nodes     []observedPathNode `json:"nodes"`
	Edges     []observedPathEdge `json:"edges"`
	Gaps      []pathGap          `json:"gaps"`
	Truncated bool               `json:"truncated"`
}

type plannedPathNode struct {
	ID    string `json:"id"`
	Label string `json:"label"`
	Layer string `json:"layer"`
}

type plannedPath struct {
	Status   string            `json:"status"`
	Revision int               `json:"revision,omitempty"`
	Nodes    []plannedPathNode `json:"nodes"`
	Edges    []swarmAutoLink   `json:"edges"`
}

// Observation grants do not grant read access to a site's deployment plan.
// The published revision is current, independent of the observation window.
func (s *Server) sessionPathPlan(ctx context.Context) plannedPath {
	p := plannedPath{Status: "restricted", Nodes: []plannedPathNode{}, Edges: []swarmAutoLink{}}
	actor, named := ctx.Value(operatorSessionKey{}).(operator.Session)
	if s.Config.EnterprisePolicyFile != "" || ctx.Value(policyContextKey{}) != nil ||
		(named && !permits(actor.Account.Role, "GET", "GET /api/v1/swarm")) {
		return p
	}
	s.swarm.mu.RLock()
	defer s.swarm.mu.RUnlock()
	p.Status = "unavailable"
	current := s.swarm.current
	if current.Revision < 1 || len(current.Cards) == 0 {
		return p
	}
	layers, links := swarmAutoTopology(current.Cards)
	if len(layers) == 0 {
		return p
	}
	p.Status, p.Revision = "available", current.Revision
	for _, item := range layers {
		p.Nodes = append(p.Nodes, plannedPathNode{ID: item.Node + "/" + item.Service, Label: item.Name, Layer: item.Layer})
	}
	p.Edges = links
	return p
}

func (s *Server) sessionPath(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	id, ok := pathUUID(w, r)
	if !ok {
		return
	}
	if r.URL.RawQuery != "" {
		api.Error(w, 422, "validation_failed")
		return
	}
	ctx := r.Context()
	var observed observedPath
	var refs []string
	var signals sourcecontext.Report
	var anomaly bool
	actor, named := ctx.Value(operatorSessionKey{}).(operator.Session)
	canReadAlerts := !named || permits(actor.Account.Role, "GET", "GET /api/v1/alerts")
	err := s.Store.Read(ctx, func(tx *sql.Tx) error {
		var steps int
		var protocol string
		if err := tx.QueryRowContext(ctx, `SELECT steps,transport,
   ? AND EXISTS(SELECT 1 FROM alerts WHERE session_id=s.id AND status IN ('open','acknowledged'))
   FROM sessions s WHERE id=?`, canReadAlerts, id).Scan(&steps, &protocol, &anomaly); err != nil {
			return err
		}
		events, err := readPathEvents(ctx, tx, id, protocol)
		if err != nil {
			return err
		}
		var tasks []workflow.Task
		if len(events) <= pathEventLimit && slices.ContainsFunc(events, func(e workflow.Event) bool { return job.Target(e.Action) || e.Action == job.Receipt }) {
			tasks, err = s.Store.WorkflowTasksTx(ctx, tx, id)
			if err != nil {
				return err
			}
		}
		observed = projectSessionPath(id, steps, events, tasks, model.Epoch(time.Now()))
		refs = sessionKEVReferences(ctx, tx, id)
		signals, err = sessionSignalsTx(ctx, tx, id)
		return err
	})
	if errors.Is(err, sql.ErrNoRows) {
		api.Error(w, 404, "session_not_found")
		return
	}
	if err != nil {
		s.storageError(w, err)
		return
	}
	api.JSON(w, 200, map[string]any{"session_id": id, "observed": observed, "planned": s.sessionPathPlan(ctx),
		"sources": signals, "public_advisories": sourcecontext.KEVContext(s.Config.StateDir, refs, anomaly)})
}

// Never use a peer, a time bucket, a credential hint or even consecutive
// requests to infer an edge. Session membership only scopes node counts.
func readPathEvents(ctx context.Context, tx *sql.Tx, id, protocol string) ([]workflow.Event, error) {
	rows, err := tx.QueryContext(ctx, `SELECT id,seq,created,target,
 CASE WHEN target='simflow' AND method='POST' AND json_valid(response)
 THEN json_extract(response,'$.simflow.entry') IS 'mcp' ELSE 0 END
 FROM events WHERE session_id=? ORDER BY seq DESC LIMIT ?`, id, pathEventLimit+1)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var events []workflow.Event
	for rows.Next() {
		e := workflow.Event{Session: id, Protocol: protocol}
		var mcp bool
		if err := rows.Scan(&e.ID, &e.Sequence, &e.Received, &e.Action, &mcp); err != nil {
			return nil, err
		}
		if protocol == "http" && (e.Action == job.Receipt || mcp) {
			e.Protocol = "mcp"
		}
		events = append(events, e)
	}
	slices.Reverse(events)
	return events, rows.Err()
}

func pathCategory(action string) (string, string) {
	switch action {
	case job.Open, job.List, job.Preview, job.Submit, job.Receipt:
		return "workflow", "业务流程"
	case "login", "ssh_login":
		return "login", "登录入口"
	case "simflow", "managed_decoy", "projects":
		return "business", "业务服务"
	case "root", "config", "robots", "status", "debug", "canary", "ai_api":
		return "web", "网页服务"
	case "pwd", "ls", "cat_config", "cat_passwd", "cd_app", "cd_root", "id", "uname", "whoami", "help", "exit", "ssh_connection":
		return "terminal", "终端交互"
	}
	return "unknown", "未分类"
}

// A successful redemption stays a historical fact after the issuance
// window closes. Compare the redemption timestamp with the deadline.
// Issuance alone, including expired or revoked references, proves no hop.
func pathHandoffGap(link workflow.Edge, from, to workflow.Event, parents int, now float64) string {
	switch {
	case link.RevokedAt != nil:
		return "revoked"
	case link.Association == "issued_only":
		if link.Expires <= now {
			return "expired"
		}
		return "issued_only"
	case link.Association == "investigation_review":
		return "unverified"
	case from.ID == "" || to.ID == "":
		return "missing_endpoint"
	case link.Association != "verified_reference" || parents != 1 || from.Session != link.OriginSession ||
		to.Session != link.DestinationSession || from.Session == to.Session || from.Received <= 0 || to.Received < from.Received || to.Received > now ||
		to.Protocol != link.Destination || !job.Target(from.Action) || (from.Node != "" && to.Node != "" && from.Node != to.Node):
		return "unverified"
	case to.Received >= link.Expires:
		return "expired"
	case from.Protocol == "http" && to.Protocol == "ssh" && to.Action == job.Open &&
		slices.Contains(from.Signals, job.SSHOffered) && slices.Contains(to.Signals, job.SSHJoined):
		return ""
	case from.Protocol == "ssh" && to.Protocol == "mcp" && to.Action == job.Receipt &&
		slices.Contains(from.Signals, job.MCPOffered) && slices.Contains(to.Signals, job.MCPJoined):
		return ""
	}
	return "unverified"
}

// WorkflowTasksTx already checks authenticated investigation revisions,
// endpoint ownership, ambiguous parents and cycles. Recompute reachability
// after additional filtering so that a rejected middle hop cannot expose
// its downstream observations. Only the two endpoints of a hop are added.
func pathHandoffs(id string, tasks []workflow.Task, events map[string]workflow.Event, gaps map[string]int, now float64) []workflow.Edge {
	index := map[string]workflow.Event{}
	parents := map[string]int{}
	var candidates []workflow.Edge
	for _, task := range tasks {
		for _, e := range task.Events {
			if e.EvidenceSource == "event" {
				index[e.ID] = e
			}
		}
		for _, link := range task.Edges {
			if link.DestinationSession != "" {
				parents[link.DestinationSession]++
			}
			candidates = append(candidates, link)
			if len(candidates) > pathLinkLimit {
				gaps["truncated"]++
				return nil
			}
		}
	}
	reached := map[string]bool{id: true}
	var links []workflow.Edge
	for {
		progress := false
		pending := candidates[:0]
		for _, link := range candidates {
			if !reached[link.OriginSession] && !reached[link.DestinationSession] {
				pending = append(pending, link)
				continue
			}
			from, to := index[link.OriginEvent], index[link.DestinationEvent]
			if reason := pathHandoffGap(link, from, to, parents[link.DestinationSession], now); reason != "" {
				gaps[reason]++
				continue
			}
			reached[from.Session], reached[to.Session] = true, true
			events[from.ID], events[to.ID] = from, to
			links = append(links, link)
			progress = true
		}
		if !progress {
			break
		}
		candidates = pending
	}
	for _, task := range tasks {
		for _, gap := range task.Gaps {
			if session, ok := strings.CutPrefix(gap, "retention_gap:"); ok && session != id && reached[session] {
				gaps["retention_gap"]++
			}
		}
		for _, e := range task.Events {
			if e.Session == id && parents[id] == 0 && (slices.Contains(e.Signals, job.SSHJoined) || slices.Contains(e.Signals, job.MCPJoined)) {
				gaps["missing_endpoint"]++
			}
		}
	}
	return links
}

func projectSessionPath(id string, steps int, local []workflow.Event, tasks []workflow.Task, now float64) observedPath {
	out := observedPath{Nodes: []observedPathNode{}, Edges: []observedPathEdge{}, Gaps: []pathGap{}}
	gaps := map[string]int{}
	events := map[string]workflow.Event{}
	if len(local) > pathEventLimit {
		local = local[len(local)-pathEventLimit:]
		gaps["truncated"]++
	}
	for i, e := range local {
		if (i == 0 && gaps["truncated"] == 0 && e.Sequence != 1) || (i > 0 && e.Sequence != local[i-1].Sequence+1) {
			gaps["retention_gap"] = 1
		}
		events[e.ID] = e
	}
	if len(local) == 0 && steps > 0 || len(local) > 0 && local[len(local)-1].Sequence != steps {
		gaps["retention_gap"] = 1
	}
	var links []workflow.Edge
	if gaps["truncated"] == 0 {
		links = pathHandoffs(id, tasks, events, gaps, now)
	}
	if len(links) == 0 {
		gaps["no_verified_link"]++
	}
	ordered := slices.Collect(maps.Values(events))
	slices.SortFunc(ordered, func(a, b workflow.Event) int {
		return cmp.Or(cmp.Compare(a.Received, b.Received), cmp.Compare(a.Session, b.Session), cmp.Compare(a.Sequence, b.Sequence), cmp.Compare(a.ID, b.ID))
	})
	type group struct{ session, protocol, category string }
	groups := map[group]int{}
	endpoints := map[string]string{}
	for _, e := range ordered {
		protocol := e.Protocol
		if !model.ValidTransport(protocol) && protocol != "mcp" {
			protocol = "unknown"
		}
		category, label := pathCategory(e.Action)
		if category == "unknown" || protocol == "unknown" {
			gaps["unknown"]++
		}
		key := group{e.Session, protocol, category}
		i, ok := groups[key]
		if !ok {
			i = len(out.Nodes)
			groups[key] = i
			out.Nodes = append(out.Nodes, observedPathNode{ID: "n" + strconv.Itoa(i+1), Label: strings.ToUpper(protocol) + " · " + label,
				Protocol: protocol, Target: category, Selected: e.Session == id, pathStats: pathStats{Seq: i + 1}})
		}
		out.Nodes[i].add(e.Received)
		endpoints[e.ID] = out.Nodes[i].ID
	}
	slices.SortFunc(links, func(a, b workflow.Edge) int {
		return cmp.Or(cmp.Compare(events[a.DestinationEvent].Received, events[b.DestinationEvent].Received), cmp.Compare(a.OriginEvent, b.OriginEvent))
	})
	positions := map[pathLink]int{}
	for _, link := range links {
		key := pathLink{endpoints[link.OriginEvent], endpoints[link.DestinationEvent]}
		i, ok := positions[key]
		if !ok {
			i = len(out.Edges)
			positions[key] = i
			out.Edges = append(out.Edges, observedPathEdge{pathLink: key, Basis: "workflow_handoff", pathStats: pathStats{Seq: i + 1}})
		}
		out.Edges[i].add(events[link.DestinationEvent].Received)
	}
	for _, reason := range slices.Sorted(maps.Keys(gaps)) {
		out.Gaps = append(out.Gaps, pathGap{reason, gaps[reason]})
	}
	out.Truncated = gaps["truncated"] > 0
	return out
}
