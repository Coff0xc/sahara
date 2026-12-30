package simflow

import (
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"time"
)

var (
	ErrLedgerUnavailable = errors.New("simulation ledger unavailable")
	ErrLedgerCapacity    = errors.New("simulation ledger full")
	ErrLedgerConflict    = errors.New("simulation ledger changed")
	ErrLedgerInvalid     = errors.New("simulation workspace unavailable")
)

const (
	ledgerTTL    = 24 * time.Hour
	ledgerPrefix = "sf1."
	// Room for 4096 business receipts, their bounded records and all
	// legacy order facts. The same ceiling is enforced by both stores.
	maxLedgerSnapshot = 5 << 20
)

// Ledger shares synthetic workspaces only within a trusted site and exercise
// generation. Protocol sessions retain the code, never a database path or ID.
type Ledger struct {
	db       *sql.DB
	realm    [32]byte
	now      func() time.Time
	postgres bool
	health   ledgerHealthCache
	cache    journalCache
	scope    ledgerScopeCache
}

// ValidLedgerCode checks syntax only. Check verifies the workspace itself.
func ValidLedgerCode(code string) bool {
	if len(code) != len(ledgerPrefix)+32 || !strings.HasPrefix(code, ledgerPrefix) {
		return false
	}
	decoded, err := base64.RawURLEncoding.DecodeString(code[len(ledgerPrefix):])
	return err == nil && len(decoded) == 24
}

func (l *Ledger) key(code string) [32]byte {
	return sha256.Sum256(append(l.realm[:], code...))
}

func (l *Ledger) Close() error {
	if err := l.db.Close(); err != nil {
		return ErrLedgerUnavailable
	}
	return nil
}

func (l *Ledger) Create() (string, error) {
	return l.CreateChecked(nil)
}

// CreateChecked only issues a code after delivery succeeds and the empty
// workspace commits. Another process may fill the last slot during delivery.
func (l *Ledger) CreateChecked(check func() error) (string, error) {
	if err := l.checkCapacity(); err != nil {
		return "", err
	}
	if check != nil {
		if err := check(); err != nil {
			return "", err
		}
	}
	var raw [24]byte
	rand.Read(raw[:])
	code := ledgerPrefix + base64.RawURLEncoding.EncodeToString(raw[:])
	if err := l.insert(l.key(code)); err != nil {
		return "", err
	}
	return code, nil
}

// Check does not extend the fixed expiry or change any session binding.
func (l *Ledger) Check(code string) error {
	_, _, err := l.load(code)
	return err
}

func (l *Ledger) Open(code string) error { return l.Check(code) }

// Keep a stable, bounded request fingerprint. Even a continuation code
// accidentally reused as a request ID must not reach disk.
func ledgerCommand(cmd Command) Command {
	if cmd.RequestID != "" {
		sum := sha256.Sum256([]byte(cmd.RequestID))
		cmd.RequestID = hex.EncodeToString(sum[:])
	}
	return cmd
}

// ApplyChecked previews a detached snapshot using the in-memory domain rules.
// No connection or transaction is held across check. An accepted preview is
// not a commit acknowledgement: retry ErrLedgerConflict with the original
// request ID. The callback is never retried, including on write contention.
func (l *Ledger) ApplyChecked(code string, cmd Command, check func(Result) error) (Result, error) {
	s, version, err := l.load(code)
	if err != nil {
		return Result{}, err
	}
	r := failure(400, "invalid_command")
	if cmd.valid() {
		cmd = ledgerCommand(cmd)
		r = s.preview(cmd)
	}
	if check != nil {
		if err := check(r.detached()); err != nil {
			return Result{}, err
		}
	}
	if r.Replayed || r.Status == 400 || r.Status == 429 || r.Code == "request_conflict" ||
		(r.Order == nil && cmd.RequestID == "") {
		return r, nil
	}
	s.commit(cmd, r)
	if err := l.save(l.key(code), version, s); err != nil {
		return Result{}, err
	}
	return r, nil
}

// Only domain facts and bounded idempotency records survive restart. Inventory
// and permitted next actions are derived by session, just as in Book.
type ledgerSnapshot struct {
	Orders   []Order
	History  []Event
	Sequence int
	Receipts []ledgerReceipt
	Business businessWorkspace `json:",omitzero"`
	Journal  journalHead       `json:",omitzero"`
}

type ledgerReceipt struct {
	Command Command
	Result  Result
}

func encodeLedger(s *session) ([]byte, error) {
	return encodeSnapshot(s, s.business, journalHead{})
}

func encodeSnapshot(s *session, business businessWorkspace, head journalHead) ([]byte, error) {
	snapshot := ledgerSnapshot{Orders: s.orders, History: s.history, Sequence: s.sequence, Business: business, Journal: head}
	for _, v := range s.receipts {
		snapshot.Receipts = append(snapshot.Receipts, ledgerReceipt{v.cmd, v.result})
	}
	return json.Marshal(snapshot)
}

func decodeLedger(data []byte) (*session, error) {
	var snapshot ledgerSnapshot
	// Each order can also retain one successful terminal receipt even when
	// all general-purpose request slots have been consumed.
	if len(data) > maxLedgerSnapshot || json.Unmarshal(data, &snapshot) != nil || !snapshot.Business.Restore() || len(snapshot.Orders) > maxOrders ||
		len(snapshot.History) != min(snapshot.Sequence, maxHistory) || len(snapshot.Receipts) > maxReceipts+len(snapshot.Orders) {
		return nil, ErrLedgerUnavailable
	}
	s := &session{orders: snapshot.Orders, history: snapshot.History, sequence: snapshot.Sequence, receipts: make(map[string]receipt)}
	s.business = snapshot.Business
	s.journal = snapshot.Journal
	for _, v := range snapshot.Receipts {
		id := v.Command.RequestID
		if _, exists := s.receipts[id]; exists || len(id) != 64 || !v.Command.valid() {
			return nil, ErrLedgerUnavailable
		}
		s.receipts[id] = receipt{cmd: v.Command, result: v.Result}
	}
	if s.budget().free() < 0 {
		return nil, ErrLedgerUnavailable
	}
	return s, nil
}
