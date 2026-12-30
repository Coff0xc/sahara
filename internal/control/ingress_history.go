package control

import (
	"context"
	"encoding/binary"
	"errors"
	"time"

	"github.com/Coff0xc/sahara/internal/analytics"
)

// Records contain only completion nanoseconds and the handler outcome.
// A process can exit before flushing. Coverage is therefore a union of
// committed intervals and the current observed span, never a restart guess.
func (r ingressReceipt) flags() byte {
	b := r.state
	for i, yes := range [...]bool{r.capacity, r.stream, r.timed, r.late, r.ackFailed} {
		if yes {
			b |= 8 << i
		}
	}
	return b
}

func (s *Server) tryFlushIngress() {
	m := &s.telemetryMeter
	if !m.flushMu.TryLock() {
		return
	}
	defer m.flushMu.Unlock()
	s.commitIngress()
}

func (s *Server) flushIngress() {
	m := &s.telemetryMeter
	m.flushMu.Lock()
	defer m.flushMu.Unlock()
	s.commitIngress()
}

func (s *Server) commitIngress() {
	m := &s.telemetryMeter
	m.mu.Lock()
	if len(m.receipts) == 0 {
		m.mu.Unlock()
		return
	}
	since := m.since
	until := m.now().UnixNano()
	payload := make([]byte, 0, len(m.receipts)*9)
	for _, r := range m.receipts {
		if r.at < m.since {
			continue
		}
		payload = binary.LittleEndian.AppendUint64(payload, uint64(r.at))
		payload = append(payload, r.flags())
		until = max(until, r.at+1)
	}
	// Freeze the half-open interval. Do not hold the receipt ring lock while
	// waiting for a database write: even a rejected request must be able to
	// record its outcome while the primary writer is busy. New arrivals use
	// timestamps at or after until, including on a coarse or fixed clock.
	m.flushingUntil = until
	m.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	err := s.Store.AppendIngress(ctx, since, until, payload, s.Config.RetentionDays)
	m.mu.Lock()
	defer m.mu.Unlock()
	m.flushingUntil = 0
	if err != nil {
		m.writeFailures++
		m.lastAttempt = m.now().Add(5 * time.Second).UnixNano()
		return
	}
	// A ring overwrite may already have moved the observed floor beyond the
	// persisted interval, in which case the intervening coverage stays missing.
	m.since = max(m.since, until)
	kept := make([]ingressReceipt, 0, len(m.receipts))
	for i := range m.receipts {
		// When the ring is full next is its oldest slot. Keep the surviving
		// post-batch receipts in ring order, even if the ring wrapped mid-write.
		r := m.receipts[(m.next+i)%len(m.receipts)]
		if r.at >= m.since {
			kept = append(kept, r)
		}
	}
	m.next = 0
	m.receipts = kept
}

func (s *Server) ingressHistory(ctx context.Context, w analytics.Window) (ingressTotals, error) {
	m := &s.telemetryMeter
	// Prevent a batch moving out of the ring between the two reads. Normal
	// deliveries continue to append while the indexed history is scanned.
	m.flushMu.Lock()
	defer m.flushMu.Unlock()
	v := m.snapshot(w)
	v.WriteFailures = m.writeFailures
	cursor := w.From.UnixNano()
	end := w.Until.UnixNano()
	current := v.Since.UnixNano()
	observed := false
	cover := func(start, stop int64) {
		if start >= end || stop <= w.From.UnixNano() {
			return
		}
		if start > cursor {
			v.CoverageGaps++
		}
		if !observed || start < v.Since.UnixNano() {
			v.Since = time.Unix(0, start).UTC()
		}
		if !observed || stop > v.Through.UnixNano() {
			v.Through = time.Unix(0, stop).UTC()
		}
		observed = true
		cursor = max(cursor, stop)
	}
	now := v.Through.UnixNano()
	err := s.Store.VisitIngress(ctx, w.From.UnixNano(), end, func(start, stop int64, data []byte) error {
		cover(start, stop)
		for len(data) > 0 {
			at := int64(binary.LittleEndian.Uint64(data))
			b := data[8]
			data = data[9:]
			if at < start || at >= stop || b&7 > replayIngress {
				return errors.New("invalid ingress receipt")
			}
			if at < w.From.UnixNano() || at >= end {
				continue
			}
			if v.count(ingressReceipt{at: at, state: b & 7, capacity: b&8 != 0, stream: b&16 != 0, timed: b&32 != 0, late: b&64 != 0, ackFailed: b&128 != 0}) {
				v.Persisted++
			}
		}
		return nil
	})
	if err != nil {
		return ingressTotals{}, err
	}
	cover(current, now)
	if cursor < end {
		v.CoverageGaps++
	}
	switch {
	case !observed:
		v.State = "unavailable"
	case v.CoverageGaps > 0 || v.Invalid > 0:
		v.State = "partial"
	default:
		v.State = "complete"
	}
	return v, nil
}
