// Package bigquery adapts the warehouse to the domain analytics ports. The
// mock loader is the local/CI default; the live loader is selected only when
// DATASYNC_MODE is sandbox or live.
package bigquery

import (
	"context"
	"fmt"
	"sync"

	"github.com/benkivuva/storefront-backend/internal/domain"
)

// MockLoader records batches in memory and returns a synthetic job result. It
// never contacts Google Cloud.
type MockLoader struct {
	mu       sync.Mutex
	batches  [][]domain.AnalyticsEvent
	loaded   int
	failNext error
	jobSeq   int
}

func NewMockLoader() *MockLoader { return &MockLoader{} }

// FailNext scripts a failure for the next Load call.
func (m *MockLoader) FailNext(err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.failNext = err
}

func (m *MockLoader) Load(_ context.Context, batch []domain.AnalyticsEvent) (domain.LoadResult, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.failNext != nil {
		err := m.failNext
		m.failNext = nil
		return domain.LoadResult{}, err
	}
	if len(batch) == 0 {
		return domain.LoadResult{}, nil
	}
	copied := make([]domain.AnalyticsEvent, len(batch))
	copy(copied, batch)
	m.batches = append(m.batches, copied)
	m.loaded += len(batch)
	m.jobSeq++
	return domain.LoadResult{
		JobID: fmt.Sprintf("mock-job-%d", m.jobSeq),
		Bytes: int64(len(batch) * 256),
		Rows:  len(batch),
	}, nil
}

// Batches returns a copy of every successfully loaded batch.
func (m *MockLoader) Batches() [][]domain.AnalyticsEvent {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([][]domain.AnalyticsEvent, len(m.batches))
	for i, b := range m.batches {
		out[i] = append([]domain.AnalyticsEvent(nil), b...)
	}
	return out
}

func (m *MockLoader) Loaded() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.loaded
}
