package main

import (
	"context"
	"testing"
	"time"
)

func TestPendingWriteAccounting(t *testing.T) {
	s := newShaper(8, 9, 100*time.Millisecond, 100*time.Millisecond)
	s.rate = 8
	s.queue.PushBack(&request{bytes: 1_000_000})
	start := s.last
	s.advance(start.Add(340 * time.Millisecond))
	// 200 ms at 8 Mbps and 140 ms at 9 Mbps.
	if s.rate != 9 || s.credit != 357_500 {
		t.Fatalf("rate=%d, credit=%g", s.rate, s.credit)
	}
}

func TestRateSchedule(t *testing.T) {
	for _, hi := range []int{80, 81, 100} {
		s := newShaper(80, hi, time.Second, time.Second)
		prev := s.currentMbps()
		start := s.last
		for tick := range 1000 {
			s.advance(start.Add(time.Duration(tick+1) * time.Second / 2))
			changed := hi > 80 && tick%2 == 1
			if s.rate < 80 || s.rate > hi || (s.rate != prev) != changed {
				t.Fatalf("80-%d, tick %d: unexpected change %d -> %d", hi, tick, prev, s.rate)
			}
			prev = s.rate
		}
	}
}

func TestIdleCreditIsBounded(t *testing.T) {
	s := newShaper(80, 100, 15*time.Second, 15*time.Second)
	now := s.last
	for range 100 {
		now = now.Add(time.Hour)
		s.advance(now)
		if !s.next.Equal(now.Add(s.minPeriod)) {
			t.Fatalf("unexpected change time after idle")
		}
		if s.credit > float64(s.rate)*250 {
			t.Fatalf("idle credit grew beyond 2 ms")
		}
	}
}

func TestLargeWriteSpansRateChanges(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	start := time.Now()
	s := newShaper(1, 2, 30*time.Millisecond, 30*time.Millisecond)
	// Six complete cycles at 1 and 2 Mbps transfer 67,500 bytes in 360 ms.
	if err := s.wait(ctx, 67_500); err != nil {
		t.Fatal(err)
	}
	elapsed := time.Since(start)
	if elapsed < 350*time.Millisecond || elapsed > 500*time.Millisecond {
		t.Fatalf("expected 360 ms for a pending write, got %s", elapsed)
	}
}

func TestConcurrentThroughput(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	start := time.Now()
	s := newShaper(8, 8, time.Second, time.Second)
	done := make(chan error, 4)
	for range 4 {
		go func() {
			for range 10 {
				if err := s.wait(ctx, 10_000); err != nil {
					done <- err
					return
				}
			}
			done <- nil
		}()
	}
	for range 4 {
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
	elapsed := time.Since(start)
	t.Logf("four writers, 400 kB total in %s", elapsed)
	if elapsed < 395*time.Millisecond || elapsed > 550*time.Millisecond {
		t.Fatalf("expected about 400 ms, got %s", elapsed)
	}
}

func TestQueueCancellation(t *testing.T) {
	s := newShaper(1, 1, time.Second, time.Second)
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	enqueue := func(size, position int) (context.CancelFunc, <-chan error) {
		c, stop := context.WithCancel(ctx)
		done := make(chan error, 1)
		go func() { done <- s.wait(c, size) }()
		for {
			s.mu.Lock()
			length := s.queue.Len()
			s.mu.Unlock()
			if length == position {
				return stop, done
			}
			if ctx.Err() != nil {
				t.Fatalf("queue never reached %d", position)
			}
			time.Sleep(time.Millisecond)
		}
	}
	stopHead, head := enqueue(1_000_000, 1)
	stopMiddle, middle := enqueue(1_000_000, 2)
	stopTail, tail := enqueue(1_000, 3)
	defer stopTail()
	stopMiddle()
	if err := <-middle; err != context.Canceled {
		t.Fatalf("middle waiter got %v", err)
	}
	stopHead()
	if err := <-head; err != context.Canceled {
		t.Fatalf("head waiter got %v", err)
	}
	if err := <-tail; err != nil {
		t.Fatalf("tail blocked by canceled requests: %v", err)
	}
}

func TestVariablePeriod(t *testing.T) {
	s := newShaper(80, 100, 20*time.Second, 30*time.Second)
	for i := range 11 {
		got := s.interval(func(n int) int {
			if n != 11 {
				t.Fatalf("expected 11 choices, got %d", n)
			}
			return i
		})
		if got != time.Duration(20+i)*time.Second {
			t.Fatalf("interval %v", got)
		}
	}
	for range 1000 {
		delay := s.next.Sub(s.last)
		if delay < 20*time.Second || delay > 30*time.Second || delay%time.Second != 0 {
			t.Fatalf("invalid delay %v", delay)
		}
		boundary, rate := s.next, s.rate
		s.advance(boundary.Add(-time.Nanosecond))
		if s.rate != rate || !s.next.Equal(boundary) {
			t.Fatal("early change")
		}
		s.advance(boundary)
		if s.rate == rate || s.rate < 80 || s.rate > 100 {
			t.Fatal("expected a new rate at the boundary")
		}
	}
	now := s.last.Add(10 * 365 * 24 * time.Hour)
	s.advance(now)
	if delay := s.next.Sub(now); delay < s.minPeriod || delay > s.maxPeriod || s.credit > float64(s.rate)*250 {
		t.Fatalf("idle restart delay %v, credit %g", delay, s.credit)
	}
}

func TestVariablePeriodCredit(t *testing.T) {
	s := newShaper(8, 9, 20*time.Second, 30*time.Second)
	s.rate = 8
	s.queue.PushBack(&request{bytes: 100_000_000})
	first := s.next.Sub(s.last)
	s.advance(s.next.Add(time.Second))
	want := float64(first/time.Second)*1_000_000 + 1_125_000
	if s.credit != want {
		t.Fatalf("expected credit %g, got %g", want, s.credit)
	}
}
