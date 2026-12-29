package control

import (
	"context"
	"errors"
	"net/http"
	"sync"
	"time"

	"github.com/Coff0xc/sahara/internal/api"
	"github.com/Coff0xc/sahara/internal/enterprise"
	"github.com/Coff0xc/sahara/internal/operator"
	"github.com/google/uuid"
)

type siteTotals struct {
	Home       enterprise.Binding `json:"binding"`
	Revision   int                `json:"revision"`
	Registered int                `json:"registered_nodes"`
	Unassigned int                `json:"unassigned_nodes"`
	Revoked    int                `json:"revoked_nodes"`
	Desired    int                `json:"desired_instances"`
}

func (s *Server) siteTotals(ctx context.Context, grant policyContext) (siteTotals, error) {
	view, err := s.Store.Inventory(ctx, grant.home, nil, false)
	if err != nil {
		return siteTotals{}, err
	}
	if view.Revision < 1 {
		return siteTotals{}, enterprise.ErrScope
	}
	result := siteTotals{Home: grant.home, Revision: view.Revision}
	for _, n := range view.Nodes {
		if n.Revoked {
			result.Revoked++
			continue
		}
		result.Registered++
		if n.Zone == "" {
			result.Unassigned++
		}
		result.Desired += len(n.Instances)
	}
	return result, nil
}

func (s *Server) enterpriseSummary(w http.ResponseWriter, r *http.Request) {
	if r.URL.RawQuery != "" {
		api.Error(w, 400, "invalid_summary_query")
		return
	}
	grant := r.Context().Value(policyContextKey{}).(policyContext)
	result, err := s.siteTotals(r.Context(), grant)
	if err != nil {
		s.storageError(w, err)
		return
	}
	api.JSON(w, 200, result)
}

// A job holds the public login reference, no bearer or raw data. Memory is
// per control process and bounded. Restart discards all outstanding exports.
type summaryJob struct {
	id      string
	session operator.Session
	grant   policyContext
	end     time.Time
	ready   chan struct{}
	totals  siteTotals
	err     error
}
type summaryExports struct {
	server  *Server
	mu      sync.Mutex
	items   map[string]*summaryJob
	workers chan struct{}
}

func (q *summaryExports) queue(w http.ResponseWriter, r *http.Request) {
	if r.URL.RawQuery != "" || r.ContentLength != 0 {
		api.Error(w, 400, "invalid_export_request")
		return
	}
	now := time.Now()
	job := &summaryJob{id: uuid.NewString(), session: r.Context().Value(operatorSessionKey{}).(operator.Session), grant: r.Context().Value(policyContextKey{}).(policyContext), end: now.Add(5 * time.Minute), ready: make(chan struct{})}
	q.mu.Lock()
	for id, old := range q.items {
		if !now.Before(old.end) {
			delete(q.items, id)
		}
	}
	if len(q.items) >= 32 {
		q.mu.Unlock()
		api.Error(w, 503, "export_capacity")
		return
	}
	if q.workers == nil {
		q.workers = make(chan struct{}, 2)
	}
	q.items[job.id] = job
	q.mu.Unlock()
	go q.run(job)
	api.JSON(w, 202, map[string]string{"id": job.id})
}

func (q *summaryExports) current(ctx context.Context, job *summaryJob) bool {
	now := time.Now()
	s := q.server
	if !now.Before(job.end) || s.operatorRegistry().Current(ctx, job.session.Account, now) != nil {
		return false
	}
	for _, active := range s.operatorSessions.Active(job.session.Account, now) {
		if active.Reference == job.session.Reference {
			grant, err := s.checkSiteGrant(ctx, active, job.grant.permission)
			return err == nil && grant == job.grant
		}
	}
	return false
}

func (q *summaryExports) run(job *summaryJob) {
	defer close(job.ready)
	ctx, cancel := context.WithTimeout(withOperator(context.Background(), job.session), 15*time.Second)
	defer cancel()
	select {
	case q.workers <- struct{}{}:
		defer func() { <-q.workers }()
	case <-ctx.Done():
		job.err = ctx.Err()
		return
	}
	if !q.current(ctx, job) {
		job.err = enterprise.ErrPolicy
		if err := q.server.operatorAudit(ctx, "enterprise_export_canceled", exportRoute); err != nil {
			job.err = err
		}
		return
	}
	totals, err := q.server.siteTotals(ctx, job.grant)
	if err != nil {
		job.err = err
		return
	}
	if !q.current(ctx, job) {
		job.err = enterprise.ErrPolicy
		return
	}
	if err = q.server.operatorAudit(ctx, "enterprise_export_ready", exportRoute); err != nil {
		job.err = err
		return
	}
	job.totals = totals
}

func (q *summaryExports) download(w http.ResponseWriter, r *http.Request) {
	if r.URL.RawQuery != "" {
		api.Error(w, 400, "invalid_export_request")
		return
	}
	session := r.Context().Value(operatorSessionKey{}).(operator.Session)
	grant := r.Context().Value(policyContextKey{}).(policyContext)
	q.mu.Lock()
	job := q.items[r.PathValue("id")]
	q.mu.Unlock()
	if job == nil || job.session.Reference != session.Reference || job.session.Account != session.Account || job.grant != grant || !time.Now().Before(job.end) {
		api.Error(w, 404, "export_unavailable")
		return
	}
	select {
	case <-job.ready:
		if errors.Is(job.err, enterprise.ErrPolicy) {
			q.server.rejectSiteGrant(w, r)
			return
		}
		if job.err != nil {
			q.server.storageError(w, job.err)
			return
		}
		w.Header().Set("Content-Disposition", `attachment; filename="site-summary.json"`)
		api.JSON(w, 200, job.totals)
	default:
		w.Header().Set("Retry-After", "1")
		api.JSON(w, 202, map[string]string{"id": job.id})
	}
}
