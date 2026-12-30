package simflow

import (
	"crypto/sha256"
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
	s, version, err := l.load(code)
	if err != nil {
		return bizsim.Result{}, err
	}
	before := s.business
	r, err := checkBusiness(s.business.Apply(scene, now, cmd), check)
	if err != nil {
		return bizsim.Result{}, err
	}
	if len(before.Receipts) != len(s.business.Receipts) || !slices.Equal(before.Clocks, s.business.Clocks) {
		if err := l.save(l.key(code), version, s); err != nil {
			return bizsim.Result{}, err
		}
	}
	return r, nil
}
