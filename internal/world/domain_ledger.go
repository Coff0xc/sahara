package world

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"
)

// All synthetic business applications use this transaction and replay
// machinery. Domain-specific object types, reducers and event wire formats
// remain separate. Every stored receipt is derived from the reducer output.
type domainState interface {
	ledgerPosition() (worldID string, revision, clock int64)
	ledgerActor(id string) (LedgerActor, bool)
	ledgerActorIDs() []string
}

type domainCommand interface {
	comparable
	validate() error
	ledgerCommandID() string
}

type domainReceipt[C domainCommand] struct {
	WorldID        string
	Sequence       int64
	Actor          string
	Role           LedgerRole
	Command        C
	EffectiveAt    int64
	ObservedAt     int64
	Changed        []string
	BeforeSHA256   string
	AfterSHA256    string
	PreviousSHA256 string
	SHA256         string
}

type domainEvent[C domainCommand] interface {
	ledgerReceipt() domainReceipt[C]
	digest() string
}

type domainLedgerSpec[S any, T domainState, C domainCommand, E domainEvent[C]] struct {
	filename      string
	applicationID int
	version       int
	initialize    func(S) (S, T, error)
	validate      func(S, T) error
	reduce        func(T, string, C) (T, []string, error)
	event         func(domainReceipt[C]) E
}

type domainLedger[S any, T domainState, C domainCommand, E domainEvent[C]] struct {
	db     *sql.DB
	domain domainLedgerSpec[S, T, C, E]
}

type domainCurrent[S any, T domainState] struct {
	spec                            S
	state                           T
	genesisSHA, currentSHA, headSHA string
}

type domainPreview[T domainState, C domainCommand] struct {
	WorldID      string
	Actor        string
	Role         LedgerRole
	Command      C
	BeforeSHA256 string
	AfterSHA256  string
	Changed      []string
	NextState    T
}

func createDomainLedger[S any, T domainState, C domainCommand, E domainEvent[C]](ctx context.Context, dir string, spec S, tokens map[string]string, domain domainLedgerSpec[S, T, C, E]) (*domainLedger[S, T, C, E], error) {
	spec, state, err := domain.initialize(spec)
	if err != nil {
		return nil, err
	}
	hashes, err := validateDomainTokens(state.ledgerActorIDs(), tokens)
	if err != nil {
		return nil, err
	}
	if err := createLedgerFile(ctx, dir, domain.filename, domain.applicationID, domain.version, spec, state, hashes); err != nil {
		return nil, err
	}
	return openDomainLedger(ctx, dir, domain)
}

func openDomainLedger[S any, T domainState, C domainCommand, E domainEvent[C]](ctx context.Context, dir string, domain domainLedgerSpec[S, T, C, E]) (*domainLedger[S, T, C, E], error) {
	db, err := openLedgerFile(ctx, dir, domain.filename)
	if err != nil {
		return nil, err
	}
	ledger := &domainLedger[S, T, C, E]{db: db, domain: domain}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		_ = db.Close()
		return nil, err
	}
	_, verifyErr := ledger.load(ctx, tx)
	if err := errors.Join(verifyErr, tx.Rollback()); err != nil {
		_ = db.Close()
		return nil, err
	}
	return ledger, nil
}

func (ledger *domainLedger[S, T, C, E]) Close() error { return ledger.db.Close() }

func decodeDomainEvent[C domainCommand, E domainEvent[C]](raw []byte, seq int64) (E, error) {
	var event E
	if err := json.Unmarshal(raw, &event); err != nil {
		return event, fmt.Errorf("%w: invalid recorded event", ErrLedgerIntegrity)
	}
	receipt := event.ledgerReceipt()
	if receipt.Sequence != seq || receipt.ObservedAt <= 0 || receipt.SHA256 != event.digest() || !slices.Equal(raw, ledgerJSON(event)) {
		return event, fmt.Errorf("%w: invalid recorded event", ErrLedgerIntegrity)
	}
	return event, nil
}

func (ledger *domainLedger[S, T, C, E]) load(ctx context.Context, tx *sql.Tx) (domainCurrent[S, T], error) {
	var current domainCurrent[S, T]
	if err := verifyLedgerLayout(ctx, tx, ledger.domain.applicationID, ledger.domain.version); err != nil {
		return current, err
	}
	var rawSpec, rawState []byte
	if err := tx.QueryRowContext(ctx, "SELECT spec,state,genesis_sha,current_sha,head_sha FROM ledger_world WHERE id=1").Scan(&rawSpec, &rawState, &current.genesisSHA, &current.currentSHA, &current.headSHA); err != nil {
		return current, err
	}
	if json.Unmarshal(rawSpec, &current.spec) != nil || json.Unmarshal(rawState, &current.state) != nil ||
		!slices.Equal(rawSpec, ledgerJSON(current.spec)) || !slices.Equal(rawState, ledgerJSON(current.state)) || current.genesisSHA != ledgerDigest(current.spec) || current.currentSHA != ledgerDigest(current.state) {
		return current, fmt.Errorf("%w: invalid state or genesis digest", ErrLedgerIntegrity)
	}
	if err := ledger.domain.validate(current.spec, current.state); err != nil {
		return current, err
	}
	if err := validateDomainCredentialLayout(ctx, tx, current.state.ledgerActorIDs()); err != nil {
		return current, err
	}
	worldID, revision, _ := current.state.ledgerPosition()
	var count, lastSequence, invalidCommandIndex int64
	// The command ID index is part of write authority, not just historical
	// reporting. Check every stored index entry against the command receipt
	// and require contiguous positive sequences before admitting another write.
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*),COALESCE(MAX(seq),0),COALESCE(SUM(
  CASE WHEN json_valid(CAST(event AS TEXT)) THEN
    CASE WHEN json_type(CAST(event AS TEXT),'$.command.id')='text' AND json_extract(CAST(event AS TEXT),'$.command.id')=command_id THEN 0 ELSE 1 END
  ELSE 1 END),0) FROM ledger_events`).Scan(&count, &lastSequence, &invalidCommandIndex); err != nil {
		return current, err
	}
	if count != revision || lastSequence != count || invalidCommandIndex != 0 {
		return current, fmt.Errorf("%w: history sequence or command index differs from receipt", ErrLedgerIntegrity)
	}
	if count == 0 {
		_, genesis, err := ledger.domain.initialize(current.spec)
		if err != nil || current.headSHA != current.genesisSHA || current.currentSHA != ledgerDigest(genesis) {
			return current, fmt.Errorf("%w: genesis differs from state", ErrLedgerIntegrity)
		}
	} else {
		var raw []byte
		var commandID string
		if err := tx.QueryRowContext(ctx, "SELECT command_id,event FROM ledger_events WHERE seq=?", count).Scan(&commandID, &raw); err != nil {
			return current, err
		}
		head, err := decodeDomainEvent[C, E](raw, count)
		if err != nil {
			return current, err
		}
		receipt := head.ledgerReceipt()
		if receipt.Command.ledgerCommandID() != commandID || receipt.SHA256 != current.headSHA || receipt.AfterSHA256 != current.currentSHA || receipt.WorldID != worldID {
			return current, fmt.Errorf("%w: history head differs from state", ErrLedgerIntegrity)
		}
	}
	return current, nil
}

func (ledger *domainLedger[S, T, C, E]) begin(ctx context.Context, cred LedgerCredential) (*sql.Tx, domainCurrent[S, T], LedgerActor, error) {
	var current domainCurrent[S, T]
	tx, err := ledger.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, current, LedgerActor{}, err
	}
	current, err = ledger.load(ctx, tx)
	if err != nil {
		_ = tx.Rollback()
		return nil, current, LedgerActor{}, err
	}
	actor, err := authenticateDomain(ctx, tx, current.state, cred)
	if err != nil {
		_ = tx.Rollback()
		return nil, current, LedgerActor{}, err
	}
	return tx, current, actor, nil
}

func (ledger *domainLedger[S, T, C, E]) Apply(ctx context.Context, cred LedgerCredential, command C) (E, error) {
	var zero E
	tx, current, actor, err := ledger.begin(ctx, cred)
	if err != nil {
		return zero, err
	}
	defer tx.Rollback()
	if err := command.validate(); err != nil {
		return zero, err
	}
	commandID := command.ledgerCommandID()
	var sequence int64
	var raw []byte
	if err := tx.QueryRowContext(ctx, "SELECT seq,event FROM ledger_events WHERE command_id=?", commandID).Scan(&sequence, &raw); err == nil {
		previous, err := decodeDomainEvent[C, E](raw, sequence)
		if err != nil {
			return zero, err
		}
		receipt := previous.ledgerReceipt()
		if receipt.Actor != actor.ID || receipt.Command != command {
			return zero, ErrLedgerConflict
		}
		return previous, nil
	} else if !errors.Is(err, sql.ErrNoRows) {
		return zero, err
	}
	next, changed, err := ledger.domain.reduce(current.state, actor.ID, command)
	if err != nil {
		return zero, err
	}
	if err := ledger.domain.validate(current.spec, next); err != nil {
		return zero, err
	}
	worldID, revision, clock := next.ledgerPosition()
	fields := domainReceipt[C]{WorldID: worldID, Sequence: revision, Actor: actor.ID, Role: actor.Role, Command: command,
		EffectiveAt: clock, ObservedAt: time.Now().UTC().UnixNano(), Changed: changed,
		BeforeSHA256: current.currentSHA, AfterSHA256: ledgerDigest(next), PreviousSHA256: current.headSHA}
	fields.SHA256 = ledger.domain.event(fields).digest()
	event := ledger.domain.event(fields)
	if _, err := tx.ExecContext(ctx, "INSERT INTO ledger_events(seq,command_id,event) VALUES(?,?,?)", revision, commandID, ledgerJSON(event)); err != nil {
		return zero, err
	}
	result, err := tx.ExecContext(ctx, "UPDATE ledger_world SET state=?,current_sha=?,head_sha=? WHERE id=1 AND current_sha=? AND head_sha=?",
		ledgerJSON(next), fields.AfterSHA256, fields.SHA256, current.currentSHA, current.headSHA)
	if err != nil {
		return zero, err
	}
	if affected, err := result.RowsAffected(); err != nil || affected != 1 {
		return zero, ErrLedgerConflict
	}
	if err := tx.Commit(); err != nil {
		return zero, err
	}
	return event, nil
}

func (ledger *domainLedger[S, T, C, E]) Snapshot(ctx context.Context, cred LedgerCredential) (T, error) {
	var zero T
	tx, current, _, err := ledger.begin(ctx, cred)
	if err != nil {
		return zero, err
	}
	defer tx.Rollback()
	return current.state, nil
}

func (ledger *domainLedger[S, T, C, E]) preview(ctx context.Context, cred LedgerCredential, command C) (domainPreview[T, C], error) {
	var zero domainPreview[T, C]
	tx, current, actor, err := ledger.begin(ctx, cred)
	if err != nil {
		return zero, err
	}
	defer tx.Rollback()
	if err := command.validate(); err != nil {
		return zero, err
	}
	var already bool
	if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM ledger_events WHERE command_id=?)", command.ledgerCommandID()).Scan(&already); err != nil {
		return zero, err
	}
	if already {
		return zero, ErrLedgerConflict
	}
	next, changed, err := ledger.domain.reduce(current.state, actor.ID, command)
	if err != nil {
		return zero, err
	}
	if err := ledger.domain.validate(current.spec, next); err != nil {
		return zero, err
	}
	worldID, _, _ := next.ledgerPosition()
	return domainPreview[T, C]{WorldID: worldID, Actor: actor.ID, Role: actor.Role, Command: command,
		BeforeSHA256: current.currentSHA, AfterSHA256: ledgerDigest(next), Changed: changed, NextState: next}, nil
}

func (ledger *domainLedger[S, T, C, E]) History(ctx context.Context, cred LedgerCredential, after int64, limit int) ([]E, error) {
	if after < 0 || limit < 1 || limit > 256 {
		return nil, fmt.Errorf("%w: invalid history page", ErrLedgerRule)
	}
	tx, _, actor, err := ledger.begin(ctx, cred)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	if actor.Role != LedgerAuditor && actor.Role != LedgerAdmin {
		return nil, ErrLedgerPermission
	}
	rows, err := tx.QueryContext(ctx, "SELECT seq,command_id,event FROM ledger_events WHERE seq>? ORDER BY seq LIMIT ?", after, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	events := []E{}
	for rows.Next() {
		var seq int64
		var commandID string
		var raw []byte
		if err := rows.Scan(&seq, &commandID, &raw); err != nil {
			return nil, err
		}
		event, err := decodeDomainEvent[C, E](raw, seq)
		if err != nil {
			return nil, err
		}
		if event.ledgerReceipt().Command.ledgerCommandID() != commandID {
			return nil, fmt.Errorf("%w: history command index mismatch", ErrLedgerIntegrity)
		}
		events = append(events, event)
	}
	return events, rows.Err()
}

// Verify re-executes every committed domain command from genesis rather
// than trusting stored projections or receipt claims.
func (ledger *domainLedger[S, T, C, E]) Verify(ctx context.Context, cred LedgerCredential) (LedgerVerification, error) {
	return ledger.verify(ctx, cred, -1, nil)
}

// LedgerReplay separates the synthetic clock in State from the actual
// receipt time. Genesis has no receipt. The proof identifies the exact
// revision even when several commands share the same synthetic instant.
type LedgerReplay[T any] struct {
	State        T                  `json:"state"`
	Verification LedgerVerification `json:"verification"`
	ObservedAt   *time.Time         `json:"observed_at,omitempty"`
}

// Replay reconstructs one immutable revision. Always check the remaining
// history against the live head before returning any historical state.
func (ledger *domainLedger[S, T, C, E]) Replay(ctx context.Context, cred LedgerCredential, revision int64) (LedgerReplay[T], error) {
	var result LedgerReplay[T]
	if revision < 0 || revision > MaxLedgerEvents {
		return result, ErrLedgerRule
	}
	if _, err := ledger.verify(ctx, cred, revision, &result); err != nil {
		return LedgerReplay[T]{}, err
	}
	return result, nil
}

func (ledger *domainLedger[S, T, C, E]) verify(ctx context.Context, cred LedgerCredential, target int64, replay *LedgerReplay[T]) (LedgerVerification, error) {
	tx, current, actor, err := ledger.begin(ctx, cred)
	if err != nil {
		return LedgerVerification{}, err
	}
	defer tx.Rollback()
	if actor.Role != LedgerAdmin && actor.Role != LedgerAuditor {
		return LedgerVerification{}, ErrLedgerPermission
	}
	_, currentRevision, _ := current.state.ledgerPosition()
	if target > currentRevision {
		return LedgerVerification{}, ErrLedgerRule
	}
	_, state, err := ledger.domain.initialize(current.spec)
	if err != nil {
		return LedgerVerification{}, ErrLedgerIntegrity
	}
	rows, err := tx.QueryContext(ctx, "SELECT seq,command_id,event FROM ledger_events ORDER BY seq")
	if err != nil {
		return LedgerVerification{}, err
	}
	defer rows.Close()
	previous, stateSHA := current.genesisSHA, ledgerDigest(state)
	proof := func() LedgerVerification {
		worldID, revision, _ := state.ledgerPosition()
		return LedgerVerification{WorldID: worldID, Revision: revision, Events: revision,
			GenesisSHA256: current.genesisSHA, StateSHA256: stateSHA, HeadSHA256: previous}
	}
	if target == 0 {
		*replay = LedgerReplay[T]{State: state, Verification: proof()}
	}
	for rows.Next() {
		var sequence int64
		var commandID string
		var raw []byte
		if err := rows.Scan(&sequence, &commandID, &raw); err != nil {
			return LedgerVerification{}, err
		}
		event, err := decodeDomainEvent[C, E](raw, sequence)
		if err != nil {
			return LedgerVerification{}, err
		}
		receipt := event.ledgerReceipt()
		worldID, revision, _ := state.ledgerPosition()
		if sequence != revision+1 || receipt.Command.ledgerCommandID() != commandID || receipt.WorldID != worldID || receipt.PreviousSHA256 != previous || receipt.BeforeSHA256 != stateSHA {
			return LedgerVerification{}, fmt.Errorf("%w: history sequence %d", ErrLedgerIntegrity, sequence)
		}
		actor, found := state.ledgerActor(receipt.Actor)
		if !found || actor.Role != receipt.Role {
			return LedgerVerification{}, fmt.Errorf("%w: history role", ErrLedgerIntegrity)
		}
		next, changed, err := ledger.domain.reduce(state, receipt.Actor, receipt.Command)
		if err != nil {
			return LedgerVerification{}, fmt.Errorf("%w: history reducer sequence %d", ErrLedgerIntegrity, sequence)
		}
		_, _, clock := next.ledgerPosition()
		if !slices.Equal(changed, receipt.Changed) || clock != receipt.EffectiveAt || ledgerDigest(next) != receipt.AfterSHA256 {
			return LedgerVerification{}, fmt.Errorf("%w: history reducer sequence %d", ErrLedgerIntegrity, sequence)
		}
		if err := ledger.domain.validate(current.spec, next); err != nil {
			return LedgerVerification{}, err
		}
		state, previous, stateSHA = next, receipt.SHA256, receipt.AfterSHA256
		if sequence == target {
			at := time.Unix(0, receipt.ObservedAt).UTC()
			*replay = LedgerReplay[T]{State: state, Verification: proof(), ObservedAt: &at}
		}
	}
	if err := rows.Err(); err != nil {
		return LedgerVerification{}, err
	}
	_, revision, _ := state.ledgerPosition()
	if revision != currentRevision || previous != current.headSHA || stateSHA != current.currentSHA {
		return LedgerVerification{}, fmt.Errorf("%w: reconstructed state differs", ErrLedgerIntegrity)
	}
	if replay != nil && ledgerDigest(replay.State) != replay.Verification.StateSHA256 {
		return LedgerVerification{}, ErrLedgerIntegrity
	}
	return proof(), nil
}
