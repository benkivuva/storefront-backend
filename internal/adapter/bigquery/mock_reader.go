package bigquery

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/benkivuva/storefront-backend/internal/domain"
)

// mockAsOf is the fixed warehouse watermark mock mode reports. A stable value
// keeps dashboard tests and demos repeatable.
var mockAsOf = time.Date(2026, 1, 15, 0, 0, 0, 0, time.UTC)

// MockReader returns deterministic rows for every allowed range. It never
// contacts Google Cloud.
type MockReader struct {
	mu       sync.Mutex
	failures int
	fail     error
}

func NewMockReader() *MockReader { return &MockReader{} }

// FailNext scripts a failure for each of the next calls, across any method.
func (m *MockReader) FailNext(err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.fail = err
	m.failures++
}

func (m *MockReader) takeFailure() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.failures == 0 {
		return nil
	}
	m.failures--
	return m.fail
}

func (m *MockReader) Sales(_ context.Context, w domain.AnalyticsWindow) ([]domain.SalesPoint, error) {
	if err := m.takeFailure(); err != nil {
		return nil, err
	}
	days, ok := domain.AnalyticsRangeDays(w.Range)
	if !ok {
		return nil, fmt.Errorf("mock reader: invalid range %q", w.Range)
	}
	out := make([]domain.SalesPoint, 0, days)
	for i := 0; i < days; i++ {
		date := w.End.AddDate(0, 0, -i)
		orders := int64(10 + i)
		gross := orders * 25_000
		out = append(out, domain.SalesPoint{
			Date:         date,
			OrdersCount:  orders,
			GrossMinor:   gross,
			TaxMinor:     gross * 16 / 116,
			RefundsMinor: 1_000,
			NetMinor:     gross - 1_000,
			Currency:     w.Currency,
		})
	}
	return out, nil
}

func (m *MockReader) TopCustomers(_ context.Context, w domain.AnalyticsWindow, limit int) ([]domain.TopCustomer, error) {
	if err := m.takeFailure(); err != nil {
		return nil, err
	}
	out := make([]domain.TopCustomer, 0, limit)
	for i := 0; i < limit; i++ {
		out = append(out, domain.TopCustomer{
			UserID:      fmt.Sprintf("00000000-0000-0000-0000-%012d", i+1),
			OrdersCount: int64(12 - i),
			GrossMinor:  int64((12 - i) * 150_000),
			Currency:    w.Currency,
		})
	}
	return out, nil
}

func (m *MockReader) TopProducts(_ context.Context, w domain.AnalyticsWindow, limit int) ([]domain.TopProduct, error) {
	if err := m.takeFailure(); err != nil {
		return nil, err
	}
	out := make([]domain.TopProduct, 0, limit)
	for i := 0; i < limit; i++ {
		out = append(out, domain.TopProduct{
			ProductID:  fmt.Sprintf("00000000-0000-0000-0000-%012d", i+100),
			SKU:        fmt.Sprintf("SKU-%03d", i+1),
			Name:       fmt.Sprintf("Product %d", i+1),
			Units:      int64(50 - i),
			GrossMinor: int64((50 - i) * 4_000),
			Currency:   w.Currency,
		})
	}
	return out, nil
}

func (m *MockReader) DataAsOf(context.Context) (time.Time, error) {
	if err := m.takeFailure(); err != nil {
		return time.Time{}, err
	}
	return mockAsOf, nil
}

var _ domain.AnalyticsReader = (*MockReader)(nil)
