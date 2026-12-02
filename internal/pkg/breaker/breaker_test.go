package breaker

import (
	"errors"
	"sync"
	"testing"
	"time"
)

func TestBreakerOpensAfterThresholdAndClosesOnProbe(t *testing.T) {
	now := time.Unix(0, 0)
	b := New(3, 30*time.Second)
	b.SetClock(func() time.Time { return now })

	for i := 0; i < 2; i++ {
		if err := b.Allow(); err != nil {
			t.Fatalf("call %d refused: %v", i, err)
		}
		b.Failure()
	}
	if b.State() != Closed {
		t.Fatalf("state = %s, want closed", b.State())
	}
	if err := b.Allow(); err != nil {
		t.Fatal(err)
	}
	b.Failure()
	if b.State() != Open {
		t.Fatalf("state = %s, want open", b.State())
	}
	if err := b.Allow(); !errors.Is(err, ErrOpen) {
		t.Fatalf("allow while open = %v, want ErrOpen", err)
	}

	now = now.Add(31 * time.Second)
	if err := b.Allow(); err != nil {
		t.Fatalf("cooldown probe refused: %v", err)
	}
	if b.State() != HalfOpen {
		t.Fatalf("state = %s, want half-open", b.State())
	}
	if err := b.Allow(); !errors.Is(err, ErrOpen) {
		t.Fatalf("second probe = %v, want ErrOpen", err)
	}
	b.Success()
	if b.State() != Closed {
		t.Fatalf("state = %s, want closed", b.State())
	}
}

func TestBreakerHalfOpenFailureReopens(t *testing.T) {
	now := time.Unix(0, 0)
	b := New(1, time.Second)
	b.SetClock(func() time.Time { return now })
	_ = b.Allow()
	b.Failure()
	now = now.Add(2 * time.Second)
	_ = b.Allow()
	b.Failure()
	if b.State() != Open {
		t.Fatalf("state = %s, want open", b.State())
	}
}

func TestBreakerConcurrentAllow(t *testing.T) {
	b := New(5, time.Second)
	var wg sync.WaitGroup
	var allowed syncMu
	for i := 0; i < 50; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if b.Allow() == nil {
				allowed.add()
				b.Success()
			}
		}()
	}
	wg.Wait()
	if allowed.n == 0 {
		t.Fatal("no goroutine was allowed")
	}
}

type syncMu struct {
	mu sync.Mutex
	n  int
}

func (s *syncMu) add() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.n++
}
