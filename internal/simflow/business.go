package simflow

import (
	"crypto/sha256"
	"errors"
	"maps"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/Coff0xc/sahara/internal/bizsim"
)

type businessWorkspace = bizsim.Workspace

func checkBusiness(r bizsim.Result, check func(bizsim.Result) error) (bizsim.Result, error) {
	if check != nil {
		if err := check(r.Clone()); err != nil {
			return bizsim.Result{}, err
		}
	}
	return r, nil
}

// ApplyBusinessChecked shares the trusted scope and idle timeout with orders.
func (b *Book) ApplyBusinessChecked(scope string, scene bizsim.Scene, cmd bizsim.Command, check func(bizsim.Result) error) (bizsim.Result, error) {
	return b.ApplyBusinessAtChecked(scope, scene, b.now(), cmd, check)
}

// ApplyBusinessAtChecked receives a trusted scene and its corresponding server
// clock together. The callback must not reenter the same scope.
func (b *Book) ApplyBusinessAtChecked(scope string, scene bizsim.Scene, now time.Time, cmd bizsim.Command, check func(bizsim.Result) error) (bizsim.Result, error) {
	if len(scope) > 512 || strings.TrimSpace(scope) == "" {
		return checkBusiness(bizsim.Result{Simulated: true, Status: 400, Code: "invalid_scope"}, check)
	}
	key := sha256.Sum256([]byte(scope))
	s := b.acquire(key)
	if s == nil {
		return checkBusiness(bizsim.Result{Simulated: true, Status: 429, Code: "session_limit"}, check)
	}
	s.mu.Lock()
	accepted := false
	defer func() {
		b.release(key, s, accepted)
		s.mu.Unlock()
	}()
	preview := s.business
	r, err := checkBusiness(preview.Apply(scene, now, cmd), check)
	if err != nil {
		return bizsim.Result{}, err
	}
	accepted = r.Status != 400 && r.Status < 500
	s.business = preview
	return r, nil
}

func (l *Ledger) ApplyBusinessChecked(code string, scene bizsim.Scene, cmd bizsim.Command, check func(bizsim.Result) error) (bizsim.Result, error) {
	return l.ApplyBusinessAtChecked(code, scene, l.now(), cmd, check)
}

// ApplyBusinessAtChecked uses the same whole-workspace CAS as fulfillment.
// No DB locks span evidence delivery. A failed CAS never retries the callback.
// Reads persist only a newly observed clock watermark, never generated rows.
func (l *Ledger) ApplyBusinessAtChecked(code string, scene bizsim.Scene, now time.Time, cmd bizsim.Command, check func(bizsim.Result) error) (bizsim.Result, error) {
	return l.ApplyBusinessAtConfirmed(code, scene, now, cmd, check, nil)
}

// ApplyBusinessAtConfirmed binds an admitted event to the exact successful
// ledger commit. A supplied confirmation callback must return a reference
// for new mutations. Neither callback runs in a DB transaction or on a retry.
func (l *Ledger) ApplyBusinessAtConfirmed(code string, scene bizsim.Scene, now time.Time, cmd bizsim.Command, check func(bizsim.Result) error, confirmation func() *BusinessConfirmation) (bizsim.Result, error) {
	s, version, err := l.loadWorkspace(code, true)
	if err != nil {
		return bizsim.Result{}, err
	}
	// Freeze mutable inputs across the callback and any later revalidation.
	cmd.Fields = maps.Clone(cmd.Fields)
	scene = scene.Clone()
	before := s.business
	r, err := checkBusiness(s.business.Apply(scene, now, cmd), check)
	if err != nil {
		return bizsim.Result{}, err
	}
	if len(before.Receipts) == len(s.business.Receipts) && slices.Equal(before.Clocks, s.business.Clocks) {
		return r, nil
	}
	var pending *BusinessConfirmation
	if confirmation != nil && r.Status == 200 && r.Record != nil && !r.Replayed {
		ref := confirmation()
		if ref == nil {
			return bizsim.Result{}, ErrLedgerUnavailable
		}
		frozen := *ref
		pending = &frozen
	}
	// Only a successful update of an existing document can be rebased.
	// Re-evaluate from the latest full journal, including cross-resource
	// derivations and quotas. Never merge individual maps or reuse an ID.
	for attempt := 0; ; attempt++ {
		err = l.saveWorkspace(l.key(code), version, s, pending, true)
		if err == nil {
			return r, nil
		}
		if !errors.Is(err, ErrLedgerConflict) || attempt >= 5 || r.Status != 200 ||
			r.Record == nil || r.Replayed || cmd.Action == "create" {
			return bizsim.Result{}, err
		}
		s, version, err = l.loadWorkspace(code, true)
		if errors.Is(err, ErrLedgerInvalid) {
			return bizsim.Result{}, ErrLedgerConflict
		}
		if err != nil {
			return bizsim.Result{}, err
		}
		if len(s.business.Receipts) <= len(before.Receipts) {
			return bizsim.Result{}, ErrLedgerConflict
		}
		before = s.business
		next := s.business.Apply(scene, now, cmd)
		// The remaining slots are advisory and may have decreased. Every
		// business fact, including revision, tick and projection, must match.
		r.ReceiptsRemaining = next.ReceiptsRemaining
		if !reflect.DeepEqual(r, next) {
			return bizsim.Result{}, ErrLedgerConflict
		}
	}
}
