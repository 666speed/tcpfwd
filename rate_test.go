package main

import (
	"context"
	"testing"
	"time"
)

func TestStaggeredRateChange(t *testing.T) {
	s := newShaper(8, 10, 100*time.Millisecond, false)
	s.up.rate, s.down.rate = 8, 9
	s.up.queue.PushBack(&request{bytes: 1_000_000})
	s.down.queue.PushBack(&request{bytes: 1_000_000})
	// Simulate a blocked write in both directions across a rate change.
	start := s.last
	s.advance(start.Add(140 * time.Millisecond))
	// Upload 100 ms at 8 then 40 ms at 9. Download 50 ms at 9 then 90 ms at 10.
	if s.up.rate != 9 || s.down.rate != 10 || s.up.credit != 145_000 || s.down.credit != 168_750 {
		t.Fatalf("rate=%d/%d, upload=%g download=%g", s.up.rate, s.down.rate, s.up.credit, s.down.credit)
	}
	s.advance(start.Add(200 * time.Millisecond))
	if s.up.rate != 10 || s.down.rate != 8 || s.up.credit != 212_500 || s.down.credit != 231_250 {
		t.Fatalf("rate=%d/%d, upload=%g download=%g", s.up.rate, s.down.rate, s.up.credit, s.down.credit)
	}
}

func TestRateSchedule(t *testing.T) {
	for _, hi := range []int{80, 81, 82, 100} {
		for _, combined := range []bool{false, true} {
			s := newShaper(80, hi, time.Second, combined)
			up, down := s.currentRates()
			start := s.last
			for tick := range 1000 {
				fixed := hi == 80
				if up < 80 || up > hi || down < 80 || down > hi || (up == down) != (fixed || combined) {
					t.Fatalf("80-%d, combined=%v, tick %d: invalid limits %d/%d", hi, combined, tick, up, down)
				}
				s.advance(start.Add(time.Duration(tick+1) * time.Second / 2))
				wantUp := !fixed && tick%2 == 1
				wantDown := wantUp
				if !combined && hi >= 82 {
					wantDown = !wantUp
				}
				if (s.up.rate != up) != wantUp || (s.down.rate != down) != wantDown {
					t.Fatalf("80-%d, combined=%v, tick %d: unexpected change %d/%d -> %d/%d", hi, combined, tick, up, down, s.up.rate, s.down.rate)
				}
				up, down = s.up.rate, s.down.rate
			}
		}
	}
}

func TestIdleCreditIsBounded(t *testing.T) {
	s := newShaper(80, 100, 15*time.Second, false)
	now := s.last
	for range 100 {
		now = now.Add(time.Hour)
		s.advance(now)
		if s.up.rate == s.down.rate || !s.next.Equal(now.Add(s.period/2)) {
			t.Fatalf("unexpected rate or change time after idle")
		}
		if s.up.credit > 25_000 || s.down.credit > 25_000 {
			t.Fatalf("idle credit grew beyond 2 ms")
		}
	}
}

func TestDifferentDirectionalThroughput(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	s := newShaper(4, 16, 10*time.Second, false)
	s.up.rate, s.down.rate = 4, 16
	start := time.Now()
	type result struct {
		upload  bool
		elapsed time.Duration
		err     error
	}
	results := make(chan result, 2)
	for _, upload := range []bool{false, true} {
		go func(upload bool) {
			err := s.wait(ctx, upload, 200_000)
			results <- result{upload, time.Since(start), err}
		}(upload)
	}
	for range 2 {
		got := <-results
		want := 100 * time.Millisecond
		if got.upload {
			want = 400 * time.Millisecond
		}
		t.Logf("upload=%v, 200 kB in %s", got.upload, got.elapsed)
		if got.err != nil || got.elapsed < want-5*time.Millisecond || got.elapsed > want+150*time.Millisecond {
			t.Fatalf("upload=%v, expected about %s, got %s (%v)", got.upload, want, got.elapsed, got.err)
		}
	}
}

func TestLargeWriteSpansRateChanges(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	start := time.Now()
	s := newShaper(1, 2, 30*time.Millisecond, false)
	// Six complete cycles at 1 and 2 Mbps transfer 67,500 bytes in 360 ms.
	if err := s.wait(ctx, true, 67_500); err != nil {
		t.Fatal(err)
	}
	elapsed := time.Since(start)
	if elapsed < 350*time.Millisecond || elapsed > 500*time.Millisecond {
		t.Fatalf("expected 360 ms for a pending write, got %s", elapsed)
	}
}

func TestConcurrentThroughput(t *testing.T) {
	for _, tc := range []struct {
		name     string
		combined bool
		elapsed  time.Duration
	}{
		{"each-direction", false, 200 * time.Millisecond},
		{"combined", true, 400 * time.Millisecond},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			start := time.Now()
			s := newShaper(8, 8, time.Second, tc.combined)
			done := make(chan error, 4)
			for i := range 4 {
				go func(upload bool) {
					for range 10 {
						if err := s.wait(ctx, upload, 10_000); err != nil {
							done <- err
							return
						}
					}
					done <- nil
				}(i%2 == 0)
			}
			for range 4 {
				if err := <-done; err != nil {
					t.Fatal(err)
				}
			}
			elapsed := time.Since(start)
			t.Logf("two writers each direction, 200 kB up and 200 kB down in %s", elapsed)
			if elapsed < tc.elapsed-5*time.Millisecond || elapsed > tc.elapsed+150*time.Millisecond {
				t.Fatalf("expected about %s, got %s", tc.elapsed, elapsed)
			}
		})
	}
}

func TestQueueCancellation(t *testing.T) {
	s := newShaper(1, 1, time.Second, true)
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	enqueue := func(size, position int) (context.CancelFunc, <-chan error) {
		c, stop := context.WithCancel(ctx)
		done := make(chan error, 1)
		go func() { done <- s.wait(c, true, size) }()
		for {
			s.mu.Lock()
			length := s.up.queue.Len()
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
