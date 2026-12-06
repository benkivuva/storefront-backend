package apitest

import (
	"context"
	"fmt"
	"net/http"
	"sync"
	"sync/atomic"
	"testing"
)

// TestSprint10_Refund_ConcurrentFiftyRequests fires fifty simultaneous
// full-amount refunds for the same paid order, each with its own idempotency
// key. The service must serialise on the payment and allow exactly one, so the
// refunded total can never exceed the captured amount.
func TestSprint10_Refund_ConcurrentFiftyRequests(t *testing.T) {
	t.Parallel()
	s := newTestServer(t, serverOpts{})
	f := setupOrder(t, s, true)

	const n = 50
	var created, conflicted, other int64
	var wg sync.WaitGroup
	start := make(chan struct{})

	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			rec := f.refund(t, s, f.totalMinor, "concurrent fifty",
				fmt.Sprintf("s10-conc-%d-%s", i, uniqueXFF(t)))
			switch rec.Code {
			case http.StatusCreated:
				atomic.AddInt64(&created, 1)
			case http.StatusConflict:
				atomic.AddInt64(&conflicted, 1)
			default:
				atomic.AddInt64(&other, 1)
				t.Errorf("unexpected refund status %d: %s", rec.Code, rec.Body.String())
			}
		}(i)
	}
	close(start)
	wg.Wait()

	if created != 1 {
		t.Errorf("created %d refunds, want exactly 1", created)
	}
	if conflicted != n-1 {
		t.Errorf("conflicted %d refunds, want %d", conflicted, n-1)
	}
	if other != 0 {
		t.Errorf("%d requests returned an unexpected status", other)
	}

	var rows int
	var refunded int64
	if err := s.Pool.QueryRow(context.Background(),
		`SELECT count(*), coalesce(sum(amount_minor), 0)
		   FROM refunds WHERE order_id = $1 AND status = 'SUCCEEDED'`, f.orderID).
		Scan(&rows, &refunded); err != nil {
		t.Fatalf("read refunds: %v", err)
	}
	if rows != 1 {
		t.Errorf("refund rows = %d, want 1", rows)
	}
	if refunded != f.totalMinor {
		t.Errorf("refunded total = %d, want %d", refunded, f.totalMinor)
	}
	if got := orderStatus(t, s, f.orderID); got != "REFUNDED" {
		t.Errorf("order status = %s, want REFUNDED", got)
	}
}
