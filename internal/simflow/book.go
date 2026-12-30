// Package simflow models synthetic fulfillment and maintenance reservations.
// A Book has no persistence, external services or host operations.
package simflow

import (
	"crypto/sha256"
	"fmt"
	"regexp"
	"strings"
	"sync"
	"time"
)

const (
	maxSessions = 512
	maxOrders   = 32
	maxReceipts = 128
	maxHistory  = 64
	idleTTL     = 30 * time.Minute
)

type Command struct {
	Action    string `json:"action"`
	ID        string `json:"id,omitempty"`
	Item      string `json:"item,omitempty"`
	Quantity  int    `json:"quantity,omitempty"`
	Revision  int    `json:"revision,omitempty"`
	RequestID string `json:"request_id,omitempty"`
}

type Item struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Available int    `json:"available"`
	Reserved  int    `json:"reserved"`
}

type Order struct {
	ID          string   `json:"id"`
	Item        string   `json:"item"`
	State       string   `json:"state"`
	Quantity    int      `json:"quantity"`
	Revision    int      `json:"revision"`
	NextActions []string `json:"next_actions"`
}

type Event struct {
	Sequence int    `json:"sequence"`
	Action   string `json:"action"`
	Order    Order  `json:"order"`
}

type Result struct {
	Status      int      `json:"status"`
	Code        string   `json:"code"`
	Replayed    bool     `json:"replayed"`
	Items       []Item   `json:"items,omitempty"`
	Orders      []Order  `json:"orders,omitempty"`
	Order       *Order   `json:"order,omitempty"`
	History     []Event  `json:"history,omitempty"`
	NextActions []string `json:"next_actions"`
}

// Keep the synthetic WH-1 lots distinct from the immutable shipment snapshots.
// Maintenance capacity is measured in service slots, never real work requests.
var catalog = [...]Item{
	{ID: "SKU-1001", Name: "WH-1 / A-12", Available: 24},
	{ID: "SKU-1002", Name: "WH-1 / B-14", Available: 16},
	{ID: "SKU-1003", Name: "WH-1 / C-16", Available: 12},
	{ID: "MNT-1001", Name: "WH-1 / Conveyor inspection slots", Available: 4},
	{ID: "MNT-1002", Name: "WH-2 / Scanner maintenance slots", Available: 6},
}

var (
	orderRef   = regexp.MustCompile(`^ORD-[0-9]{4}$`)
	requestRef = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,64}$`)
)

func (c Command) valid() bool {
	if c.Revision < 0 || c.Revision > 2147483647 || len(c.RequestID) > 64 || (c.RequestID != "" && !requestRef.MatchString(c.RequestID)) {
		return false
	}
	qty := c.Quantity >= 1 && c.Quantity <= 99
	switch c.Action {
	case "list", "history":
		return c == (Command{Action: c.Action})
	case "create":
		if c.ID != "" || !qty || c.Revision != 0 {
			return false
		}
		for _, item := range catalog {
			if c.Item == item.ID {
				return true
			}
		}
	case "update", "confirm", "cancel":
		if c.Item != "" || len(c.ID) != 8 || !orderRef.MatchString(c.ID) {
			return false
		}
		if c.Action == "update" {
			return qty
		}
		return c.Quantity == 0
	}
	return false
}

// Book is safe for concurrent use. Callers must derive scope from a trusted
// tenant and session identity, never from a client-supplied key or IP address.
type Book struct {
	mu       sync.Mutex
	sessions map[[32]byte]*session
	now      func() time.Time
}

func New() *Book {
	return &Book{sessions: make(map[[32]byte]*session), now: time.Now}
}

type session struct {
	// Book.mu protects users and expires, including while queued for mu.
	users   int
	expires time.Time

	mu       sync.Mutex
	orders   []Order
	history  []Event
	sequence int
	receipts map[string]receipt
}

type receipt struct {
	cmd    Command
	result Result
}

func (b *Book) acquire(key [32]byte) *session {
	b.mu.Lock()
	defer b.mu.Unlock()
	now := b.now()
	for id, s := range b.sessions {
		if s.users == 0 && !now.Before(s.expires) {
			delete(b.sessions, id)
		}
	}
	s := b.sessions[key]
	if s == nil {
		if len(b.sessions) >= maxSessions {
			return nil
		}
		s = &session{}
		b.sessions[key] = s
	}
	s.users++
	return s
}

func (b *Book) release(key [32]byte, s *session, accepted bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	s.users--
	if accepted {
		s.expires = b.now().Add(idleTTL)
	}
	if s.users == 0 && len(s.orders) == 0 && len(s.receipts) == 0 {
		delete(b.sessions, key)
	}
}

func (b *Book) Apply(scope string, cmd Command) Result {
	r, _ := b.ApplyChecked(scope, cmd, nil)
	return r
}

// ApplyChecked calls check once before publishing a result, including errors
// and replays. If check fails, no order, history or receipt is committed.
// The callback must not re-enter the same scope. Other scopes remain usable.
func (b *Book) ApplyChecked(scope string, cmd Command, check func(Result) error) (Result, error) {
	publish := func(r Result) (Result, error) {
		if check != nil {
			if err := check(r.detached()); err != nil {
				return Result{}, err
			}
		}
		return r, nil
	}
	if len(scope) > 512 || strings.TrimSpace(scope) == "" {
		return publish(failure(400, "invalid_scope"))
	}
	if !cmd.valid() {
		return publish(failure(400, "invalid_command"))
	}
	key := sha256.Sum256([]byte(scope))
	s := b.acquire(key)
	if s == nil {
		return publish(failure(429, "session_limit"))
	}
	s.mu.Lock()
	accepted := false
	defer func() {
		b.release(key, s, accepted)
		s.mu.Unlock()
	}()
	r := s.preview(cmd)
	if _, err := publish(r); err != nil {
		return Result{}, err
	}
	accepted = true
	if !r.Replayed && r.Code != "request_conflict" && r.Status != 429 {
		s.commit(cmd, r)
	}
	return r, nil
}

func failure(status int, code string) Result {
	return Result{Status: status, Code: code, NextActions: []string{"list", "history"}}
}

// Orders in the ledger have no slices. Rebuild the action lists at the API
// boundary so that the caller cannot change either the ledger or a receipt.
func (o Order) view() Order {
	o.NextActions = []string{"history"}
	if o.State == "draft" {
		o.NextActions = []string{"update", "confirm", "cancel"}
	}
	return o
}

func (r Result) detached() Result {
	r.NextActions = append([]string(nil), r.NextActions...)
	if r.Order != nil {
		o := r.Order.view()
		r.Order = &o
	}
	r.Items = append([]Item(nil), r.Items...)
	r.Orders = append([]Order(nil), r.Orders...)
	for i := range r.Orders {
		r.Orders[i] = r.Orders[i].view()
	}
	r.History = append([]Event(nil), r.History...)
	for i := range r.History {
		r.History[i].Order = r.History[i].Order.view()
	}
	return r
}

// Derive both balances from the bounded ledger. Confirming consumes the
// original reservation exactly once and cancelling frees it in full.
func (s *session) inventory() []Item {
	items := catalog
	for _, o := range s.orders {
		for i := range items {
			if items[i].ID == o.Item && o.State != "cancelled" {
				items[i].Available -= o.Quantity
				if o.State == "draft" {
					items[i].Reserved += o.Quantity
				}
			}
		}
	}
	return items[:]
}

func (s *session) preview(c Command) Result {
	r := Result{Status: 200, Code: "ok", NextActions: []string{"list", "history"}}
	switch c.Action {
	case "list":
		r.Items = s.inventory()
		if len(s.orders) < maxOrders {
			r.NextActions = append(r.NextActions, "create")
		}
		for _, o := range s.orders {
			r.Orders = append(r.Orders, o.view())
		}
		return r
	case "history":
		r.History = s.history
		return r.detached()
	}
	if c.RequestID != "" {
		if old, ok := s.receipts[c.RequestID]; ok {
			if old.cmd != c {
				return failure(409, "request_conflict")
			}
			r = old.result.detached()
			r.Replayed = true
			return r
		}
		// Never evict an active idempotency key to make room for another.
		if len(s.receipts) >= maxReceipts {
			return failure(429, "receipt_limit")
		}
	}
	var o Order
	if c.Action == "create" {
		if len(s.orders) >= maxOrders {
			return failure(429, "order_limit")
		}
		o = Order{ID: fmt.Sprintf("ORD-%04d", len(s.orders)+1), Item: strings.Clone(c.Item), State: "draft"}
	} else {
		for _, existing := range s.orders {
			if existing.ID == c.ID {
				o = existing
				break
			}
		}
		if o.ID == "" {
			return failure(404, "order_not_found")
		}
		if c.Revision != 0 && c.Revision != o.Revision {
			return failure(409, "revision_conflict")
		}
		if o.State != "draft" {
			return failure(409, "state_conflict")
		}
	}
	switch c.Action {
	case "create", "update":
		for _, item := range s.inventory() {
			if item.ID == o.Item && c.Quantity > item.Available+o.Quantity {
				return failure(409, "insufficient_stock")
			}
		}
		o.Quantity = c.Quantity
		r.NextActions = append(r.NextActions, "update", "confirm", "cancel")
	case "confirm":
		o.State = "confirmed"
	case "cancel":
		o.State = "cancelled"
	}
	o.Revision++
	o = o.view()
	r.Order = &o
	return r
}

func (s *session) commit(c Command, r Result) {
	// Retain only the validated, short substrings, never a backing request.
	c.Action = strings.Clone(c.Action)
	if c.RequestID != "" {
		if s.receipts == nil {
			s.receipts = make(map[string]receipt)
		}
		c.RequestID = strings.Clone(c.RequestID)
		c.ID = strings.Clone(c.ID)
		c.Item = strings.Clone(c.Item)
		s.receipts[c.RequestID] = receipt{cmd: c, result: r.detached()}
	}
	if r.Order == nil {
		return
	}
	o := *r.Order
	o.NextActions = nil
	if c.Action == "create" {
		s.orders = append(s.orders, o)
	} else {
		for i := range s.orders {
			if s.orders[i].ID == o.ID {
				s.orders[i] = o
				break
			}
		}
	}
	s.sequence++
	if len(s.history) == maxHistory {
		copy(s.history, s.history[1:])
		s.history = s.history[:maxHistory-1]
	}
	s.history = append(s.history, Event{Sequence: s.sequence, Action: c.Action, Order: o})
}
