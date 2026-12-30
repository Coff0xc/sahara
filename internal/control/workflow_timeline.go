package control

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/Coff0xc/sahara/internal/api"
	"github.com/Coff0xc/sahara/internal/operator"
	"github.com/Coff0xc/sahara/internal/store"
	"github.com/Coff0xc/sahara/internal/workflow"
)

var workflowVersionFilter = regexp.MustCompile(`^[a-z0-9][a-z0-9@-]{0,63}$`)

type timelineFilter struct {
	stage, severity, version, gap string
	offset                        int
}

type timelinePage struct {
	filter     timelineFilter
	generation int64
	scope      [sha256.Size]byte
	Items      []store.WorkflowListItem `json:"items"`
	Versions   []string                 `json:"versions"`
	More       bool                     `json:"has_more"`
	Next       string                   `json:"next_cursor,omitempty"`
	Previous   string                   `json:"previous_cursor,omitempty"`
}

// The payload contains only a generation and an offset in an immutable,
// ordered projection. Scope, filters and login stay on the server. Reopening
// a store or restoring a snapshot creates a different projection epoch.
func (s *Server) timelineScope(r *http.Request, f timelineFilter, epoch string) [sha256.Size]byte {
	session, _ := r.Context().Value(operatorSessionKey{}).(operator.Session)
	grant, _ := r.Context().Value(policyContextKey{}).(policyContext)
	fields := []string{"sahara/workflow-timeline/v1", epoch, s.Config.EnterpriseSite, grant.digest, session.Reference,
		session.Account.ID, session.Account.Role, strconv.Itoa(session.Account.Revision), f.stage, f.severity, f.version, f.gap}
	return sha256.Sum256([]byte(strings.Join(fields, "\x00")))
}

func (s *Server) timelineCursor(scope [sha256.Size]byte, generation int64, offset int) string {
	raw := make([]byte, 12, 12+sha256.Size)
	binary.BigEndian.PutUint64(raw, uint64(generation))
	binary.BigEndian.PutUint32(raw[8:], uint32(offset))
	mac := hmac.New(sha256.New, s.Store.AuditKey)
	mac.Write([]byte("sahara/workflow-timeline/v1\x00"))
	mac.Write(scope[:])
	mac.Write(raw)
	return base64.RawURLEncoding.EncodeToString(mac.Sum(raw))
}

func (value *Server) workflowTimeline(writer http.ResponseWriter, request *http.Request) {
	value.flow.reading.Add(1)
	defer value.flow.reading.Add(-1)
	writer.Header().Set("Cache-Control", "no-store")
	query, parseErr := url.ParseQuery(request.URL.RawQuery)
	for _, field := range []string{"stage", "risk", "version", "gap", "offset", "cursor"} {
		if len(query[field]) > 1 {
			api.Error(writer, 422, "validation_failed")
			return
		}
	}
	stage, severity, version, gap := query.Get("stage"), query.Get("risk"), query.Get("version"), query.Get("gap")
	offset, err := queryInt(query.Get("offset"), 0, 0, 1<<30)
	if parseErr != nil || err != nil || !workflow.ValidTimelineStage(stage) ||
		!slices.Contains([]string{"", "low", "medium", "high", "unknown"}, severity) ||
		(version != "" && !workflowVersionFilter.MatchString(version)) ||
		!slices.Contains([]string{"", "any", "none", "retention_gap", "origin_unavailable", "retained_destination_missing", "investigation_review_required"}, gap) {
		api.Error(writer, http.StatusUnprocessableEntity, "validation_failed")
		return
	}
	stale := func() { api.Error(writer, http.StatusConflict, "workflow_cursor_expired") }
	expected := int64(-1)
	cursor := query.Get("cursor")
	if query.Has("cursor") {
		if len(cursor) != base64.RawURLEncoding.EncodedLen(12+sha256.Size) {
			stale()
			return
		}
		raw, err := base64.RawURLEncoding.Strict().DecodeString(cursor)
		if err != nil || len(raw) != 12+sha256.Size {
			stale()
			return
		}
		expected = int64(binary.BigEndian.Uint64(raw))
		position := binary.BigEndian.Uint32(raw[8:12])
		if expected < 0 || position > 1<<30 || query.Has("offset") && int(position) != offset {
			stale()
			return
		}
		offset = int(position)
	}
	filter := timelineFilter{stage, severity, version, gap, offset}
	idx, err := value.Store.WorkflowTimeline(request.Context(), expected)
	if errors.Is(err, store.ErrTimelineChanged) {
		stale()
		return
	}
	if err != nil {
		value.storageError(writer, err)
		return
	}
	generation := idx.Generation()
	scope := value.timelineScope(request, filter, idx.Epoch())
	if cursor != "" && !hmac.Equal([]byte(cursor), []byte(value.timelineCursor(scope, generation, offset))) {
		stale()
		return
	}
	page := value.timeline.Load()
	if page == nil || page.filter != filter || page.generation != generation || page.scope != scope {
		result := &timelinePage{filter: filter, generation: generation, scope: scope}
		result.Items, result.Versions, result.More = idx.Page(stage, severity, version, gap, offset)
		if result.More {
			result.Next = value.timelineCursor(scope, generation, offset+len(result.Items))
		}
		if offset > 0 {
			result.Previous = value.timelineCursor(scope, generation, max(0, offset-20))
		}
		if page == nil || page.generation <= generation {
			value.timeline.CompareAndSwap(page, result)
		}
		page = result
	}
	api.JSON(writer, http.StatusOK, page)
}
