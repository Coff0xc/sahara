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
	defer m.mu.Unlock()
	if len(m.receipts) == 0 {
		return
	}
	until := time.Now().UnixNano()
	payload := make([]byte, 0, len(m.receipts)*9)
	for _, r := range m.receipts {
		if r.at < m.since {
			continue
		}
		payload = binary.LittleEndian.AppendUint64(payload, uint64(r.at))
		payload = append(payload, r.flags())
		until = max(until, r.at+1)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := s.Store.AppendIngress(ctx, m.since, until, payload, s.Config.RetentionDays); err != nil {
		m.writeFailures++
		m.lastAttempt = time.Now().Add(5 * time.Second).UnixNano()
		return
	}
	m.since = until
	m.next = 0
	m.receipts = m.receipts[:0]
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
			v.count(ingressReceipt{at: at, state: b & 7, capacity: b&8 != 0, stream: b&16 != 0, timed: b&32 != 0, late: b&64 != 0, ackFailed: b&128 != 0})
			v.Persisted++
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
	case v.CoverageGaps > 0:
		v.State = "partial"
	default:
		v.State = "complete"
	}
	return v, nil
}
