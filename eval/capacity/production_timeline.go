package main

import (
	"slices"
	"time"
)

// Each arrival owns a fixed slot. The dispatcher writes lag before handing the
// job to a worker. The result consumer fills in the remaining times. Sorting
// and percentile calculation happen only after all dispatch and I/O has ended.
type arrivalTiming struct {
	lag, wait, prepare, service, elapsed time.Duration
	outcome                              arrivalOutcome
}

type arrivalOutcome uint8

const (
	notDispatched arrivalOutcome = iota
	queueFull
	confirmed
	retryable
	failed
)

type timedStage struct {
	N   int     `json:"n"`
	P99 float64 `json:"p99_ms"`
	Max float64 `json:"max_ms"`
}

type slowestAck struct {
	Scheduled float64 `json:"scheduled_ms"`
	Dispatch  float64 `json:"dispatch_lag_ms"`
	Queue     float64 `json:"queue_wait_ms"`
	Prepare   float64 `json:"prepare_ms"`
	Service   float64 `json:"request_to_ack_ms"`
	Ledger    float64 `json:"ack_to_ledger_ms"`
	Total     float64 `json:"total_ms"`
}

type scheduledSecond struct {
	Second        int         `json:"second"`
	Offered       int         `json:"offered"`
	Confirmed     int         `json:"confirmed"`
	ClientDropped int         `json:"client_queue_full"`
	Retryable     int         `json:"retryable_rejections"`
	Failed        int         `json:"other_failures"`
	NotDispatched int         `json:"not_dispatched"`
	QueuePeak     int         `json:"queue_peak"`
	Dispatch      timedStage  `json:"dispatch_lag"`
	Queue         timedStage  `json:"queue_wait"`
	Prepare       timedStage  `json:"prepare"`
	Service       timedStage  `json:"request_to_ack"`
	Ledger        timedStage  `json:"ack_to_ledger"`
	EndToEnd      timedStage  `json:"scheduled_to_ack"`
	Slowest       *slowestAck `json:"slowest_ack,omitempty"`
}

func ms(t time.Duration) float64 {
	return float64(t) / float64(time.Millisecond)
}

func stageSummary(d []time.Duration) timedStage {
	if len(d) == 0 {
		return timedStage{}
	}
	slices.Sort(d)
	return timedStage{len(d), ms(d[(len(d)*99+99)/100-1]), ms(d[len(d)-1])}
}

func plannedOffset(index, rate int) time.Duration {
	return time.Duration(index) * time.Second / time.Duration(rate)
}

func (p *productionPhase) summarizeTimeline(arrivals []arrivalTiming) {
	p.BySecond = make([]scheduledSecond, len(p.QueuePeaks))
	p.AcksBySecond = make([]int, len(p.QueuePeaks))
	// Reuse bounded scratch buffers across seconds, including partial seconds.
	dispatch, queue := make([]time.Duration, 0, p.Rate), make([]time.Duration, 0, p.Rate)
	prepare, service := make([]time.Duration, 0, p.Rate), make([]time.Duration, 0, p.Rate)
	ledger, total := make([]time.Duration, 0, p.Rate), make([]time.Duration, 0, p.Rate)
	for second, peak := range p.QueuePeaks {
		first := second * p.Rate
		window := arrivals[first:min(first+p.Rate, len(arrivals))]
		b := &p.BySecond[second]
		b.Second, b.QueuePeak, b.Offered = second, peak, len(window)
		dispatch, queue, prepare, service, ledger, total = dispatch[:0], queue[:0], prepare[:0], service[:0], ledger[:0], total[:0]
		var slowest time.Duration
		for j, s := range window {
			if s.outcome == notDispatched {
				b.NotDispatched++
				continue
			}
			dispatch = append(dispatch, s.lag)
			if s.outcome == queueFull {
				b.ClientDropped++
				continue
			}
			queue = append(queue, s.wait-s.lag)
			switch s.outcome {
			case retryable:
				b.Retryable++
				continue
			case failed:
				b.Failed++
				continue
			}
			b.Confirmed++
			scheduled := plannedOffset(first+j, p.Rate)
			ack := s.wait + s.prepare + s.service
			ackSecond := int((scheduled + ack) / time.Second)
			if ackSecond >= len(p.AcksBySecond) {
				p.AcksBySecond = append(p.AcksBySecond, make([]int, ackSecond+1-len(p.AcksBySecond))...)
			}
			p.AcksBySecond[ackSecond]++
			prepare = append(prepare, s.prepare)
			service = append(service, s.service)
			ledger = append(ledger, s.elapsed-ack)
			total = append(total, s.elapsed)
			if b.Slowest == nil || s.elapsed > slowest {
				slowest = s.elapsed
				b.Slowest = &slowestAck{ms(scheduled), ms(s.lag), ms(s.wait - s.lag), ms(s.prepare), ms(s.service), ms(s.elapsed - ack), ms(s.elapsed)}
			}
		}
		b.Dispatch, b.Queue, b.Prepare = stageSummary(dispatch), stageSummary(queue), stageSummary(prepare)
		b.Service, b.Ledger, b.EndToEnd = stageSummary(service), stageSummary(ledger), stageSummary(total)
	}
}
