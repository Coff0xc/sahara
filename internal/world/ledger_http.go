package world

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"mime"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Coff0xc/sahara/internal/canonical"
)

const MaxLedgerCommandBytes = 8192

// DecodeLedgerCommand strictly parses a wire-format domain command. In
// particular, revision zero must be supplied explicitly for a new world;
// JSON nulls and case-alias fields cannot silently overwrite typed fields.
func DecodeLedgerCommand(raw []byte) (LedgerCommand, error) {
	var command LedgerCommand
	fields, err := decodeLedgerFields(raw, []string{"id", "action", "expected_world_revision", "order_id", "expected_order_revision", "item_id", "units", "deadline_unix_seconds", "advance_to_unix_seconds", "target_actor"})
	if err != nil || json.Unmarshal(raw, &command) != nil || command.validate() != nil {
		return LedgerCommand{}, ErrLedgerRule
	}
	required := []string{"id", "action", "expected_world_revision"}
	switch command.Action {
	case LedgerDraft:
		required = append(required, "order_id", "item_id", "units", "deadline_unix_seconds")
	case LedgerAdvance:
		required = append(required, "advance_to_unix_seconds")
	case LedgerRevoke:
		required = append(required, "target_actor")
	default:
		required = append(required, "order_id", "expected_order_revision")
	}
	if !exactLedgerFields(fields, required) {
		return LedgerCommand{}, ErrLedgerRule
	}
	return command, nil
}

func exactLedgerFields(fields map[string]json.RawMessage, required []string) bool {
	if len(fields) != len(required) {
		return false
	}
	for _, key := range required {
		if _, found := fields[key]; !found {
			return false
		}
	}
	return true
}

func decodeLedgerFields(raw []byte, allowed []string) (map[string]json.RawMessage, error) {
	var fields map[string]json.RawMessage
	if len(raw) == 0 || len(raw) > MaxLedgerCommandBytes || canonical.ValidateUniqueJSONKeys(raw) != nil || json.Unmarshal(raw, &fields) != nil || fields == nil {
		return nil, ErrLedgerRule
	}
	for name, value := range fields {
		if !slices.Contains(allowed, name) || bytes.Equal(bytes.TrimSpace(value), []byte("null")) {
			return nil, ErrLedgerRule
		}
	}
	for _, required := range []string{"id", "action", "expected_world_revision"} {
		if _, ok := fields[required]; !ok {
			return nil, ErrLedgerRule
		}
	}
	return fields, nil
}

// LedgerHTTPServer is a local, normal synthetic purchase application. It
// exposes the same authority as the CLI, never opens external listeners,
// and does not execute non-domain actions or use real business data.
type LedgerHTTPServer struct {
	server   *http.Server
	listener net.Listener
	guard    *atomic.Pointer[LedgerHTTPAdmissionGuard]
	activity *ledgerHTTPActivity
}

type ledgerHTTPActivity struct {
	mu       sync.Mutex
	closing  bool
	active   int
	finished chan struct{}
}

func (activity *ledgerHTTPActivity) enter() bool {
	activity.mu.Lock()
	defer activity.mu.Unlock()
	if activity.closing {
		return false
	}
	activity.active++
	return true
}

func (activity *ledgerHTTPActivity) leave() {
	activity.mu.Lock()
	defer activity.mu.Unlock()
	activity.active--
	if activity.closing && activity.active == 0 {
		close(activity.finished)
	}
}

func (activity *ledgerHTTPActivity) stop() {
	activity.mu.Lock()
	defer activity.mu.Unlock()
	if !activity.closing {
		activity.closing = true
		if activity.active == 0 {
			close(activity.finished)
		}
	}
}

// AwaitClosedHandlers waits for actual admitted request handlers to leave.
// The controller can verify the final authoritative ledger after this point.
func (server *LedgerHTTPServer) AwaitClosedHandlers(ctx context.Context) error {
	server.activity.stop()
	select {
	case <-server.activity.finished:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// LedgerHTTPAdmissionGuard is installed once by the local application
// coordinator. It fences new business requests against its durable runtime
// authority without changing the individual domain transaction contract.
type LedgerHTTPAdmissionGuard func(context.Context, string, string) error

func (server *LedgerHTTPServer) SetAdmissionGuard(guard LedgerHTTPAdmissionGuard) error {
	if guard == nil || server.guard == nil || !server.guard.CompareAndSwap(nil, &guard) {
		return errors.New("local ledger admission guard must be set once")
	}
	return nil
}

func ledgerLoopback(addr netip.Addr) bool {
	return addr == netip.MustParseAddr("127.0.0.1") || addr == netip.IPv6Loopback()
}

// ListenLedgerHTTP accepts only a literal 127.0.0.1 or ::1 endpoint. Port
// zero may be used for an independently allocated local test instance.
func ListenLedgerHTTP(ledger *Ledger, bind string) (*LedgerHTTPServer, error) {
	if ledger == nil {
		return nil, errors.New("ledger HTTP requires a local ledger")
	}
	return listenDomainLedgerHTTP[LedgerCommand, LedgerPreview, LedgerState, LedgerEvent](ledger, bind, DecodeLedgerCommand)
}

type ledgerHTTPApplication[C, P, S, E any] interface {
	Snapshot(context.Context, LedgerCredential) (S, error)
	Replay(context.Context, LedgerCredential, int64) (LedgerReplay[S], error)
	Verify(context.Context, LedgerCredential) (LedgerVerification, error)
	History(context.Context, LedgerCredential, int64, int) ([]E, error)
	Preview(context.Context, LedgerCredential, C) (P, error)
	Apply(context.Context, LedgerCredential, C) (E, error)
}

func listenDomainLedgerHTTP[C, P, S, E any](ledger ledgerHTTPApplication[C, P, S, E], bind string, decode func([]byte) (C, error)) (*LedgerHTTPServer, error) {
	address, err := netip.ParseAddrPort(bind)
	if err != nil || !ledgerLoopback(address.Addr()) {
		return nil, errors.New("ledger HTTP requires an explicit loopback address and port")
	}
	listener, err := net.Listen("tcp", address.String())
	if err != nil {
		return nil, err
	}
	guard := &atomic.Pointer[LedgerHTTPAdmissionGuard]{}
	activity := &ledgerHTTPActivity{finished: make(chan struct{})}
	server := &http.Server{Handler: ledgerHTTPHandler[C, P, S, E]{ledger: ledger, decode: decode, host: listener.Addr().String(), inflight: make(chan struct{}, 16), guard: guard, activity: activity},
		ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 5 * time.Second, WriteTimeout: 10 * time.Second,
		IdleTimeout: 15 * time.Second, MaxHeaderBytes: 8192, ErrorLog: log.New(io.Discard, "", 0)}
	return &LedgerHTTPServer{server: server, listener: listener, guard: guard, activity: activity}, nil
}

func (server *LedgerHTTPServer) Address() string { return server.listener.Addr().String() }

func (server *LedgerHTTPServer) Close() {
	server.activity.stop()
	_ = server.server.Close()
	_ = server.listener.Close()
}

func (server *LedgerHTTPServer) Serve(ctx context.Context) error {
	defer server.Close()
	if err := ctx.Err(); err != nil {
		return err
	}
	server.server.BaseContext = func(net.Listener) context.Context { return ctx }
	stop := context.AfterFunc(ctx, server.Close)
	defer stop()
	err := server.server.Serve(server.listener)
	if errors.Is(err, http.ErrServerClosed) || errors.Is(err, net.ErrClosed) && ctx.Err() != nil {
		return nil
	}
	return err
}

type ledgerHTTPHandler[C, P, S, E any] struct {
	ledger   ledgerHTTPApplication[C, P, S, E]
	decode   func([]byte) (C, error)
	host     string
	inflight chan struct{}
	guard    *atomic.Pointer[LedgerHTTPAdmissionGuard]
	activity *ledgerHTTPActivity
}

func ledgerHTTPWrite(w http.ResponseWriter, status int, payload any) {
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func ledgerHTTPError(w http.ResponseWriter, status int, reason string) {
	ledgerHTTPWrite(w, status, struct {
		Error string `json:"error"`
	}{reason})
}

func ledgerHTTPFailure(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, ErrLedgerPermission):
		ledgerHTTPError(w, http.StatusForbidden, "permission_denied")
	case errors.Is(err, ErrLedgerConflict):
		ledgerHTTPError(w, http.StatusConflict, "version_or_command_conflict")
	case errors.Is(err, ErrLedgerRule):
		ledgerHTTPError(w, http.StatusUnprocessableEntity, "business_rule_rejected")
	default:
		// Never expose local database paths, credentials, SQL diagnostics or
		// underlying error details to the client.
		ledgerHTTPError(w, http.StatusServiceUnavailable, "ledger_unavailable")
	}
}

func ledgerHTTPCredential(r *http.Request) (LedgerCredential, bool) {
	auth, actors := r.Header.Values("Authorization"), r.Header.Values("X-World-Actor")
	if len(auth) != 1 || len(actors) != 1 || !ledgerID(actors[0], "actor") || !strings.HasPrefix(auth[0], "Bearer ") {
		return LedgerCredential{}, false
	}
	token := strings.TrimPrefix(auth[0], "Bearer ")
	if _, valid := ledgerTokenHash(token); !valid {
		return LedgerCredential{}, false
	}
	return LedgerCredential{Actor: actors[0], Token: token}, true
}

func (h ledgerHTTPHandler[C, P, S, E]) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cross-Origin-Resource-Policy", "same-origin")
	if h.activity != nil {
		if !h.activity.enter() {
			ledgerHTTPError(w, http.StatusServiceUnavailable, "runtime_authority_unavailable")
			return
		}
		defer h.activity.leave()
	}
	// Defend the loopback boundary against DNS rebinding, cross-site browser
	// requests and unsolicited proxy origins, even with a valid credential.
	peer, err := netip.ParseAddrPort(r.RemoteAddr)
	if err != nil || !ledgerLoopback(peer.Addr().Unmap()) || r.Host != h.host || r.URL.IsAbs() || r.URL.RawPath != "" ||
		len(r.Header.Values("Origin")) > 0 || len(r.Header.Values("Referer")) > 0 || r.Header.Get("Sec-Fetch-Site") == "cross-site" ||
		len(r.Header.Values("Forwarded")) > 0 || len(r.Header.Values("X-Forwarded-For")) > 0 || len(r.Header.Values("X-Forwarded-Host")) > 0 {
		ledgerHTTPError(w, http.StatusForbidden, "local_boundary_required")
		return
	}
	credential, valid := ledgerHTTPCredential(r)
	if !valid {
		ledgerHTTPError(w, http.StatusUnauthorized, "credential_required")
		return
	}
	select {
	case h.inflight <- struct{}{}:
		defer func() { <-h.inflight }()
	default:
		ledgerHTTPError(w, http.StatusServiceUnavailable, "request_limit")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	r = r.WithContext(ctx)
	if h.guard != nil {
		if guard := h.guard.Load(); guard != nil && (*guard)(ctx, r.Method, r.URL.Path) != nil {
			ledgerHTTPError(w, http.StatusServiceUnavailable, "runtime_authority_unavailable")
			return
		}
	}
	var result any
	switch r.URL.Path {
	case "/v1/snapshot", "/v1/verify", "/v1/history", "/v1/replay":
		if !ledgerHTTPMethod(w, r, http.MethodGet) {
			return
		}
		if r.ContentLength != 0 || len(r.TransferEncoding) != 0 || r.URL.Path != "/v1/history" && r.URL.Path != "/v1/replay" && (r.URL.RawQuery != "" || r.URL.ForceQuery) {
			ledgerHTTPError(w, http.StatusBadRequest, "invalid_read_request")
			return
		}
		switch r.URL.Path {
		case "/v1/snapshot":
			result, err = h.ledger.Snapshot(r.Context(), credential)
		case "/v1/replay":
			raw, ok := strings.CutPrefix(r.URL.RawQuery, "revision=")
			revision, parseErr := strconv.ParseInt(raw, 10, 64)
			if !ok || parseErr != nil || revision < 0 || revision > MaxLedgerEvents || raw != strconv.FormatInt(revision, 10) {
				ledgerHTTPError(w, http.StatusBadRequest, "invalid_replay_revision")
				return
			}
			result, err = h.ledger.Replay(r.Context(), credential, revision)
		case "/v1/verify":
			result, err = h.ledger.Verify(r.Context(), credential)
		case "/v1/history":
			after, limit, valid := ledgerHistoryPage(r)
			if !valid {
				ledgerHTTPError(w, http.StatusBadRequest, "invalid_history_page")
				return
			}
			result, err = h.ledger.History(r.Context(), credential, after, limit)
		}
	case "/v1/preview", "/v1/apply":
		if !ledgerHTTPMethod(w, r, http.MethodPost) {
			return
		}
		command, ok := ledgerHTTPCommand(w, r, h.decode)
		if !ok {
			return
		}
		if r.URL.Path == "/v1/preview" {
			result, err = h.ledger.Preview(r.Context(), credential, command)
		} else {
			result, err = h.ledger.Apply(r.Context(), credential, command)
		}
	default:
		ledgerHTTPError(w, http.StatusNotFound, "unknown_business_path")
		return
	}
	if err != nil {
		ledgerHTTPFailure(w, err)
		return
	}
	ledgerHTTPWrite(w, http.StatusOK, result)
}

func ledgerHTTPMethod(w http.ResponseWriter, r *http.Request, allowed string) bool {
	if r.Method == allowed {
		return true
	}
	w.Header().Set("Allow", allowed)
	ledgerHTTPError(w, http.StatusMethodNotAllowed, "unsupported_method")
	return false
}

func ledgerHistoryPage(r *http.Request) (int64, int, bool) {
	if r.URL.ForceQuery || len(r.URL.RawQuery) > 64 {
		return 0, 0, false
	}
	values, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		return 0, 0, false
	}
	var after int64
	limit := 100
	for key, entries := range values {
		if len(entries) != 1 || entries[0] == "" || strings.Trim(entries[0], "0123456789") != "" {
			return 0, 0, false
		}
		n, err := strconv.ParseInt(entries[0], 10, 64)
		if err != nil || n < 0 {
			return 0, 0, false
		}
		switch key {
		case "after":
			after = n
		case "limit":
			if n == 0 || n > 256 {
				return 0, 0, false
			}
			limit = int(n)
		default:
			return 0, 0, false
		}
	}
	return after, limit, true
}

func ledgerHTTPCommand[C any](w http.ResponseWriter, r *http.Request, decode func([]byte) (C, error)) (C, bool) {
	var zero C
	if r.URL.RawQuery != "" || r.URL.ForceQuery {
		ledgerHTTPError(w, http.StatusBadRequest, "unexpected_query")
		return zero, false
	}
	types := r.Header.Values("Content-Type")
	mediaType, params, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if len(types) != 1 || err != nil || mediaType != "application/json" || len(params) > 1 || len(params) == 1 && !strings.EqualFold(params["charset"], "utf-8") || len(r.Header.Values("Content-Encoding")) > 0 {
		ledgerHTTPError(w, http.StatusUnsupportedMediaType, "json_required")
		return zero, false
	}
	if r.ContentLength > MaxLedgerCommandBytes {
		ledgerHTTPError(w, http.StatusRequestEntityTooLarge, "command_too_large")
		return zero, false
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, MaxLedgerCommandBytes))
	if err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			ledgerHTTPError(w, http.StatusRequestEntityTooLarge, "command_too_large")
		} else {
			ledgerHTTPError(w, http.StatusBadRequest, "unreadable_command")
		}
		return zero, false
	}
	command, err := decode(body)
	if err != nil {
		ledgerHTTPError(w, http.StatusBadRequest, "invalid_command")
		return zero, false
	}
	return command, true
}
