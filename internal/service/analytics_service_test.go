package service

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/benkivuva/storefront-backend/internal/domain"
)

type fakeAnalyticsReader struct {
	mu       sync.Mutex
	calls    int
	failNext int
	err      error
}

func (f *fakeAnalyticsReader) record() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	if f.failNext > 0 {
		f.failNext--
		return f.err
	}
	return nil
}

func (f *fakeAnalyticsReader) Sales(context.Context, domain.AnalyticsWindow) ([]domain.SalesPoint, error) {
	if err := f.record(); err != nil {
		return nil, err
	}
	return []domain.SalesPoint{{Date: time.Unix(0, 0), OrdersCount: 2, GrossMinor: 500}}, nil
}

func (f *fakeAnalyticsReader) TopCustomers(context.Context, domain.AnalyticsWindow, int) ([]domain.TopCustomer, error) {
	if err := f.record(); err != nil {
		return nil, err
	}
	return []domain.TopCustomer{{UserID: "u1"}}, nil
}

func (f *fakeAnalyticsReader) TopProducts(context.Context, domain.AnalyticsWindow, int) ([]domain.TopProduct, error) {
	if err := f.record(); err != nil {
		return nil, err
	}
	return []domain.TopProduct{{SKU: "s1"}}, nil
}

func (f *fakeAnalyticsReader) DataAsOf(context.Context) (time.Time, error) {
	return time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), nil
}

func (f *fakeAnalyticsReader) callCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}

type memAnalyticsCache struct {
	mu sync.Mutex
	m  map[string][]byte
}

func newMemAnalyticsCache() *memAnalyticsCache {
	return &memAnalyticsCache{m: map[string][]byte{}}
}

func (m *memAnalyticsCache) Get(_ context.Context, key string) ([]byte, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	v, ok := m.m[key]
	return v, ok, nil
}

func (m *memAnalyticsCache) Set(_ context.Context, key string, value []byte, _ time.Duration) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.m[key] = value
	return nil
}

type fixedClock struct{ t time.Time }

func (c fixedClock) Now() time.Time { return c.t }

func newTestAnalytics(reader domain.AnalyticsReader, cache AnalyticsCache) *AnalyticsService {
	return NewAnalyticsService(reader, cache, fixedClock{t: time.Date(2026, 1, 15, 12, 0, 0, 0, time.UTC)}, AnalyticsConfig{
		Currency: "KES", CacheTTL: time.Minute, Timeout: time.Second,
		CircuitFailures: 2, CircuitCooldown: time.Millisecond,
	})
}

func TestAnalyticsWindowValidation(t *testing.T) {
	svc := newTestAnalytics(&fakeAnalyticsReader{}, newMemAnalyticsCache())
	for _, raw := range []string{"2d", "365d", "week", "-1d"} {
		if _, err := svc.Window(raw); !errors.Is(err, ErrAnalyticsRangeInvalid) {
			t.Fatalf("range %q error = %v", raw, err)
		}
	}
	window, err := svc.Window("7d")
	if err != nil {
		t.Fatal(err)
	}
	if window.Range != "7d" || window.Currency != "KES" {
		t.Fatalf("window = %+v", window)
	}
	if got := window.End.Sub(window.Start); got != 6*24*time.Hour {
		t.Fatalf("window span = %v, want 6 days", got)
	}
}

func TestAnalyticsLimitValidation(t *testing.T) {
	svc := newTestAnalytics(&fakeAnalyticsReader{}, newMemAnalyticsCache())
	ctx := context.Background()
	if _, err := svc.TopCustomers(ctx, "7d", 51); !errors.Is(err, ErrAnalyticsLimitInvalid) {
		t.Fatalf("limit 51 error = %v", err)
	}
	if _, err := svc.TopProducts(ctx, "7d", -1); !errors.Is(err, ErrAnalyticsLimitInvalid) {
		t.Fatalf("limit -1 error = %v", err)
	}
	out, err := svc.TopCustomers(ctx, "7d", 0)
	if err != nil {
		t.Fatal(err)
	}
	if out.Limit != defaultAnalyticsLimit {
		t.Fatalf("default limit = %d", out.Limit)
	}
}

func TestAnalyticsCacheHit(t *testing.T) {
	reader := &fakeAnalyticsReader{}
	svc := newTestAnalytics(reader, newMemAnalyticsCache())
	ctx := context.Background()

	first, err := svc.Sales(ctx, "7d")
	if err != nil {
		t.Fatal(err)
	}
	if first.Cached {
		t.Fatal("first response should not be cached")
	}
	second, err := svc.Sales(ctx, "7d")
	if err != nil {
		t.Fatal(err)
	}
	if !second.Cached {
		t.Fatal("second response should be cached")
	}
	if reader.callCount() != 1 {
		t.Fatalf("reader calls = %d, want 1", reader.callCount())
	}
	encoded, err := json.Marshal(first)
	if err != nil || len(encoded) == 0 {
		t.Fatalf("result must be JSON encodable: %v", err)
	}
}

func TestAnalyticsCircuitBreaker(t *testing.T) {
	reader := &fakeAnalyticsReader{failNext: 2, err: errors.New("warehouse down")}
	svc := newTestAnalytics(reader, newMemAnalyticsCache())
	ctx := context.Background()

	for i := 0; i < 2; i++ {
		if _, err := svc.Sales(ctx, "7d"); !errors.Is(err, ErrAnalyticsUnavailable) {
			t.Fatalf("query %d error = %v", i, err)
		}
	}
	calls := reader.callCount()
	if _, err := svc.Sales(ctx, "7d"); !errors.Is(err, ErrAnalyticsUnavailable) {
		t.Fatalf("open breaker error = %v", err)
	}
	if reader.callCount() != calls {
		t.Fatal("open breaker still called the reader")
	}

	time.Sleep(5 * time.Millisecond)
	if _, err := svc.Sales(ctx, "7d"); err != nil {
		t.Fatalf("half-open probe error = %v", err)
	}
	if _, err := svc.Sales(ctx, "7d"); err != nil {
		t.Fatalf("closed breaker error = %v", err)
	}
}
