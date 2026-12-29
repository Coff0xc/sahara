package control

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/Coff0xc/sahara/internal/api"
	"github.com/Coff0xc/sahara/internal/operator"
	"github.com/Coff0xc/sahara/internal/swarm"
)

// This is the compiled read-only catalog, independent of deployments. One
// immutable index per binary, with no per-query or per-user cache.
var catalogIndex = sync.OnceValues(func() (*swarm.CatalogSnapshot, error) {
	return swarm.NewCatalogSnapshot(swarm.Capabilities(), len(swarm.Catalog))
})

type catalogResponse struct {
	swarm.CatalogPage
	Snapshot string `json:"snapshot"`
	Next     string `json:"next_cursor,omitempty"`
}

// The normal admin middleware rechecks current access on every request.
// Bind both detail links and continuations to the same authorization context.
func (s *Server) catalogToken(fields ...string) string {
	mac := hmac.New(sha256.New, s.Store.AuditKey)
	mac.Write([]byte("sahara/resource-catalog/v1\x00"))
	data, _ := json.Marshal(fields)
	mac.Write(data)
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

func (s *Server) catalogScope(r *http.Request, digest string) string {
	login, _ := r.Context().Value(operatorSessionKey{}).(operator.Session)
	grant, _ := r.Context().Value(policyContextKey{}).(policyContext)
	return s.catalogToken("snapshot", digest, s.Config.StateDir, s.Config.EnterpriseSite, grant.digest,
		login.Reference, login.Account.ID, login.Account.Role, strconv.Itoa(login.Account.Revision))
}

func (s *Server) swarmCatalog(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	invalid := func() { api.Error(w, 422, "validation_failed") }
	stale := func() { api.Error(w, 409, "catalog_snapshot_changed") }
	if len(r.URL.RawQuery) > 2048 {
		invalid()
		return
	}
	q, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		invalid()
		return
	}
	for key, values := range q {
		switch key {
		case "view", "id", "q", "group", "limit", "cursor", "snapshot":
		default:
			invalid()
			return
		}
		if len(values) != 1 || !utf8.ValidString(values[0]) || strings.ContainsRune(values[0], '\x00') {
			invalid()
			return
		}
	}
	index, err := catalogIndex()
	if err != nil {
		api.Error(w, 503, "catalog_unavailable")
		return
	}
	snapshot := s.catalogScope(r, index.Digest())
	if q.Has("snapshot") && !hmac.Equal([]byte(snapshot), []byte(q.Get("snapshot"))) {
		stale()
		return
	}
	if q.Has("id") {
		if q.Get("id") == "" || !q.Has("snapshot") || q.Has("limit") || q.Has("cursor") || q.Has("q") || q.Has("group") {
			invalid()
			return
		}
		item, ok := index.Detail(q.Get("id"))
		if !ok {
			api.Error(w, 404, "catalog_item_missing")
			return
		}
		api.JSON(w, 200, map[string]any{"snapshot": snapshot, "item": item})
		return
	}
	query, group := strings.TrimSpace(q.Get("q")), q.Get("group")
	limit, err := queryInt(q.Get("limit"), 50, 1, swarm.MaxCatalogPage)
	if err != nil || len(query) > 256 || len(group) > 64 {
		invalid()
		return
	}
	cursor := func(offset int) string {
		pos := strconv.Itoa(offset)
		return pos + "." + s.catalogToken("page", snapshot, query, group, strconv.Itoa(limit), pos)
	}
	offset := 0
	if q.Has("cursor") {
		raw := q.Get("cursor")
		pos, _, found := strings.Cut(raw, ".")
		offset, err = strconv.Atoi(pos)
		if !found || err != nil || offset < 1 || !hmac.Equal([]byte(cursor(offset)), []byte(raw)) {
			stale()
			return
		}
	}
	page, err := index.Page(query, group, offset, limit)
	if err != nil {
		stale()
		return
	}
	res := catalogResponse{CatalogPage: page, Snapshot: snapshot}
	if offset+page.Count < page.Matched {
		res.Next = cursor(offset + page.Count)
	}
	api.JSON(w, 200, res)
}
