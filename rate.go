package main

import (
	"container/list"
	"context"
	"math"
	"math/rand/v2"
	"slices"
	"sync"
	"time"
)

// At 1 Mbps a byte costs 8,000 ns. Carry over a little scheduling
// slack to absorb timer jitter, but never bank idle seconds of bandwidth.
const (
	nanosPerByteAtOneMbps = 8_000
	pacingSlack           = 2 * time.Millisecond
)

type shaper struct {
	mu         sync.Mutex
	min, max   int
	period     time.Duration
	last, next time.Time
	combined   bool
	changeDown bool
	up, down   budget
}

type budget struct {
	rate   int
	credit float64 // bytes
	queue  list.List
}

type request struct {
	bytes float64
	ready chan struct{}
}

func newShaper(minMbps, maxMbps int, period time.Duration, combined bool) *shaper {
	now := time.Now()
	s := &shaper{
		min: minMbps, max: maxMbps,
		period: period, last: now, next: now.Add(period), combined: combined,
	}
	s.up.rate = s.draw()
	s.down.rate = s.up.rate
	if !combined && minMbps != maxMbps {
		s.down.rate = s.draw(s.up.rate)
		if maxMbps-minMbps >= 2 {
			s.next = now.Add(period / 2)
			s.changeDown = true
		}
	}
	return s
}

// Pick uniformly from the range after removing the distinct excluded values.
func (s *shaper) draw(exclude ...int) int {
	r := s.min + rand.IntN(s.max-s.min+1-len(exclude))
	slices.Sort(exclude)
	for _, skip := range exclude {
		if r >= skip {
			r++
		}
	}
	return r
}

func (s *shaper) currentRates() (up, down int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.advance(time.Now())
	return s.up.rate, s.down.rate
}

// Account for every rate boundary crossed by a pending write. During long
// idle stretches skip pairs of periods, preserving phase and swap parity.
func (s *shaper) advance(now time.Time) {
	if s.min != s.max && !now.Before(s.next) {
		if s.up.queue.Len() == 0 && s.down.queue.Len() == 0 {
			pairs := now.Sub(s.next) / s.period / 2
			s.next = s.next.Add(pairs * 2 * s.period)
		}
		for !now.Before(s.next) {
			s.accrue(s.next)
			switch {
			case s.combined:
				s.up.rate = s.draw(s.up.rate)
				s.down.rate = s.up.rate
				s.next = s.next.Add(s.period)
			case s.max-s.min == 1:
				// With two possible rates, only an atomic swap can change either.
				s.up.rate, s.down.rate = s.down.rate, s.up.rate
				s.next = s.next.Add(s.period)
			case s.changeDown:
				s.down.rate = s.draw(s.up.rate, s.down.rate)
				s.changeDown = false
				s.next = s.next.Add(s.period - s.period/2)
			default:
				s.up.rate = s.draw(s.up.rate, s.down.rate)
				s.changeDown = true
				s.next = s.next.Add(s.period / 2)
			}
		}
	}
	s.accrue(now)
}

func (s *shaper) accrue(until time.Time) {
	elapsed := until.Sub(s.last)
	s.up.add(elapsed)
	if !s.combined {
		s.down.add(elapsed)
	}
	s.last = until
}

func (b *budget) add(elapsed time.Duration) {
	bytes := float64(elapsed) * float64(b.rate) / nanosPerByteAtOneMbps
	limit := float64(pacingSlack) * float64(b.rate) / nanosPerByteAtOneMbps
	// A large write may take multiple rate periods to fund. Only the head
	// can accumulate that extra credit. A late wakeup cannot release a backlog.
	if e := b.queue.Front(); e != nil {
		limit += e.Value.(*request).bytes
	}
	b.credit = min(b.credit+bytes, limit)
}

// wait grants one write at a time in FIFO order per budget. Only the front
// waiter uses a timer. No future time slots are reserved for canceled clients.
func (s *shaper) wait(ctx context.Context, upload bool, n int) error {
	if err := ctx.Err(); err != nil || n <= 0 {
		return err
	}
	b := &s.up
	if !upload && !s.combined {
		b = &s.down
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	s.advance(time.Now())
	size := float64(n)
	if b.queue.Len() == 0 && b.credit >= size {
		b.credit -= size
		return nil
	}

	w := &request{bytes: size}
	e := b.queue.PushBack(w)
	defer func() {
		if b.queue.Front() == e && e.Next() != nil {
			close(e.Next().Value.(*request).ready)
		}
		b.queue.Remove(e)
	}()
	if b.queue.Front() != e {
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
			if b.queue.Front() == e {
				// Do not transfer the canceled write's accumulated credit.
				b.credit = 0
			}
			return err
		}
		if b.credit >= size {
			b.credit -= size
			return nil
		}
		ns := math.Ceil((size - b.credit) * nanosPerByteAtOneMbps / float64(b.rate))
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
