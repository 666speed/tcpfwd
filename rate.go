package main

import (
	"container/list"
	"context"
	"math"
	"math/rand/v2"
	"sync"
	"time"
)

// At 1 Mbps a byte costs 8,000 ns. Allow for timer jitter but never bank
// seconds of unused bandwidth.
const (
	nanosPerByteAtOneMbps = 8_000
	pacingSlack           = 2 * time.Millisecond
)

// All connections, in both directions, use one FIFO queue and one budget.
type shaper struct {
	mu             sync.Mutex
	min, max, rate int
	period         time.Duration
	last, next     time.Time
	credit         float64 // bytes
	queue          list.List
}

type request struct {
	bytes float64
	ready chan struct{}
}

func newShaper(minMbps, maxMbps int, period time.Duration) *shaper {
	now := time.Now()
	return &shaper{
		min: minMbps, max: maxMbps, rate: minMbps + rand.IntN(maxMbps-minMbps+1),
		period: period, last: now, next: now.Add(period),
	}
}

func (s *shaper) currentMbps() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.advance(time.Now())
	return s.rate
}

// Account for each rate change during a pending write. When idle skip
// pairs of periods, preserving the phase even for two alternating values.
func (s *shaper) advance(now time.Time) {
	if s.min != s.max && !now.Before(s.next) {
		if s.queue.Len() == 0 {
			pairs := now.Sub(s.next) / s.period / 2
			s.next = s.next.Add(pairs * 2 * s.period)
		}
		for !now.Before(s.next) {
			s.accrue(s.next)
			// Uniformly choose any rate except the previous one.
			r := s.min + rand.IntN(s.max-s.min)
			if r >= s.rate {
				r++
			}
			s.rate = r
			s.next = s.next.Add(s.period)
		}
	}
	s.accrue(now)
}

func (s *shaper) accrue(until time.Time) {
	bytes := float64(until.Sub(s.last)) * float64(s.rate) / nanosPerByteAtOneMbps
	limit := float64(pacingSlack) * float64(s.rate) / nanosPerByteAtOneMbps
	// A large write may take multiple rate periods to fund. Only the head
	// can accumulate that extra credit. A late wakeup cannot release a backlog.
	if e := s.queue.Front(); e != nil {
		limit += e.Value.(*request).bytes
	}
	s.credit = min(s.credit+bytes, limit)
	s.last = until
}

// Only the front waiter uses a timer. No future time slots are reserved
// for canceled clients.
func (s *shaper) wait(ctx context.Context, n int) error {
	if err := ctx.Err(); err != nil || n <= 0 {
		return err
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	s.advance(time.Now())
	size := float64(n)
	if s.queue.Len() == 0 && s.credit >= size {
		s.credit -= size
		return nil
	}

	w := &request{bytes: size}
	e := s.queue.PushBack(w)
	defer func() {
		if s.queue.Front() == e && e.Next() != nil {
			close(e.Next().Value.(*request).ready)
		}
		s.queue.Remove(e)
	}()
	if s.queue.Front() != e {
		w.ready = make(chan struct{})
		s.mu.Unlock()
		select {
		case <-ctx.Done():
		case <-w.ready:
		}
		s.mu.Lock()
	}

	for {
		now := time.Now()
		s.advance(now)
		if err := ctx.Err(); err != nil {
			if s.queue.Front() == e {
				// Do not transfer the canceled write's accumulated credit.
				s.credit = 0
			}
			return err
		}
		if s.credit >= size {
			s.credit -= size
			return nil
		}
		ns := math.Ceil((size - s.credit) * nanosPerByteAtOneMbps / float64(s.rate))
		delay := time.Duration(min(ns, float64(time.Minute)))
		if s.min != s.max {
			delay = min(delay, s.next.Sub(now))
		}
		s.mu.Unlock()
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
		case <-timer.C:
		}
		s.mu.Lock()
	}
}
