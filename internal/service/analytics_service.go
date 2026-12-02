package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/benkivuva/storefront-backend/internal/domain"
	"github.com/benkivuva/storefront-backend/internal/pkg/breaker"
)

var (
	ErrAnalyticsRangeInvalid = errors.New("analytics: invalid range")
	ErrAnalyticsLimitInvalid = errors.New("analytics: invalid limit")
	ErrAnalyticsUnavailable  = errors.New("analytics: unavailable")
)

const (
	defaultAnalyticsLimit = 10
	maxAnalyticsLimit     = 50
)

// AnalyticsCache is the read-through cache for query results. A cache error is
// never fatal: the service falls through to the warehouse.
type AnalyticsCache interface {
	Get(ctx context.Context, key string) ([]byte, bool, error)
	Set(ctx context.Context, key string, value []byte, ttl time.Duration) error
}

// AnalyticsObserver receives analytics metrics. It is optional.
type AnalyticsObserver interface {
	Query(endpoint, outcome string, d time.Duration, bytes int64)
	CacheHit(endpoint string)
	Circuit(endpoint string, state int)
	DataAsOf(at time.Time)
}

type AnalyticsConfig struct {
	Currency        string
	CacheTTL        time.Duration
	Timeout         time.Duration
	CircuitFailures int
	CircuitCooldown time.Duration
	MaxBytesBilled  int64
}

type AnalyticsService struct {
	reader   domain.AnalyticsReader
	cache    AnalyticsCache
	clock    domain.Clock
	cfg      AnalyticsConfig
	observer AnalyticsObserver

	mu       sync.Mutex
	breakers map[string]*breaker.Breaker
}

func NewAnalyticsService(reader domain.AnalyticsReader, cache AnalyticsCache, clock domain.Clock, cfg AnalyticsConfig) *AnalyticsService {
	if cfg.Currency == "" {
		cfg.Currency = "KES"
	}
	if cfg.CacheTTL <= 0 {
		cfg.CacheTTL = 5 * time.Minute
	}
	if cfg.Timeout <= 0 {
		cfg.Timeout = 5 * time.Second
	}
	if cfg.CircuitFailures <= 0 {
		cfg.CircuitFailures = 5
	}
	if cfg.CircuitCooldown <= 0 {
		cfg.CircuitCooldown = 30 * time.Second
	}
	return &AnalyticsService{
		reader: reader, cache: cache, clock: clock, cfg: cfg,
		breakers: map[string]*breaker.Breaker{},
	}
}

func (s *AnalyticsService) SetObserver(o AnalyticsObserver) { s.observer = o }

// Window validates a range and returns the date window used for the partition
// predicate. An empty range defaults to 7d.
func (s *AnalyticsService) Window(rangeRaw string) (domain.AnalyticsWindow, error) {
	if rangeRaw == "" {
		rangeRaw = "7d"
	}
	days, ok := domain.AnalyticsRangeDays(rangeRaw)
	if !ok {
		return domain.AnalyticsWindow{}, fmt.Errorf("%w: %q", ErrAnalyticsRangeInvalid, rangeRaw)
	}
	now := s.clock.Now().UTC()
	end := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
	return domain.AnalyticsWindow{
		Range:    rangeRaw,
		Start:    end.AddDate(0, 0, -(days - 1)),
		End:      end,
		Currency: s.cfg.Currency,
	}, nil
}

func (s *AnalyticsService) Sales(ctx context.Context, rangeRaw string) (*domain.SalesResult, error) {
	window, err := s.Window(rangeRaw)
	if err != nil {
		return nil, err
	}
	const endpoint = "sales"
	key := s.cacheKey(endpoint, window.Range, 0)
	if cached, ok := s.readCache(ctx, endpoint, key); ok {
		var out domain.SalesResult
		if err := json.Unmarshal(cached, &out); err == nil {
			out.Cached = true
			return &out, nil
		}
	}

	started := time.Now()
	if err := s.allow(endpoint); err != nil {
		return nil, err
	}
	queryCtx, cancel := context.WithTimeout(ctx, s.cfg.Timeout)
	defer cancel()
	points, err := s.reader.Sales(queryCtx, window)
	if err != nil {
		return nil, s.failure(endpoint, started, err)
	}
	out := &domain.SalesResult{
		Range: window.Range, Currency: window.Currency,
		DataAsOf: s.dataAsOf(queryCtx), GeneratedAt: s.clock.Now().UTC(),
		Points: points,
	}
	s.success(ctx, endpoint, started, key, out)
	return out, nil
}

func (s *AnalyticsService) TopCustomers(ctx context.Context, rangeRaw string, limit int) (*domain.TopCustomersResult, error) {
	window, err := s.Window(rangeRaw)
	if err != nil {
		return nil, err
	}
	if limit == 0 {
		limit = defaultAnalyticsLimit
	}
	if limit < 1 || limit > maxAnalyticsLimit {
		return nil, fmt.Errorf("%w: %d", ErrAnalyticsLimitInvalid, limit)
	}
	const endpoint = "customers_top"
	key := s.cacheKey(endpoint, window.Range, limit)
	if cached, ok := s.readCache(ctx, endpoint, key); ok {
		var out domain.TopCustomersResult
		if err := json.Unmarshal(cached, &out); err == nil {
			out.Cached = true
			return &out, nil
		}
	}

	started := time.Now()
	if err := s.allow(endpoint); err != nil {
		return nil, err
	}
	queryCtx, cancel := context.WithTimeout(ctx, s.cfg.Timeout)
	defer cancel()
	customers, err := s.reader.TopCustomers(queryCtx, window, limit)
	if err != nil {
		return nil, s.failure(endpoint, started, err)
	}
	out := &domain.TopCustomersResult{
		Range: window.Range, Currency: window.Currency, Limit: limit,
		DataAsOf: s.dataAsOf(queryCtx), GeneratedAt: s.clock.Now().UTC(),
		Customers: customers,
	}
	s.success(ctx, endpoint, started, key, out)
	return out, nil
}

func (s *AnalyticsService) TopProducts(ctx context.Context, rangeRaw string, limit int) (*domain.TopProductsResult, error) {
	window, err := s.Window(rangeRaw)
	if err != nil {
		return nil, err
	}
	if limit == 0 {
		limit = defaultAnalyticsLimit
	}
	if limit < 1 || limit > maxAnalyticsLimit {
		return nil, fmt.Errorf("%w: %d", ErrAnalyticsLimitInvalid, limit)
	}
	const endpoint = "products_top"
	key := s.cacheKey(endpoint, window.Range, limit)
	if cached, ok := s.readCache(ctx, endpoint, key); ok {
		var out domain.TopProductsResult
		if err := json.Unmarshal(cached, &out); err == nil {
			out.Cached = true
			return &out, nil
		}
	}

	started := time.Now()
	if err := s.allow(endpoint); err != nil {
		return nil, err
	}
	queryCtx, cancel := context.WithTimeout(ctx, s.cfg.Timeout)
	defer cancel()
	products, err := s.reader.TopProducts(queryCtx, window, limit)
	if err != nil {
		return nil, s.failure(endpoint, started, err)
	}
	out := &domain.TopProductsResult{
		Range: window.Range, Currency: window.Currency, Limit: limit,
		DataAsOf: s.dataAsOf(queryCtx), GeneratedAt: s.clock.Now().UTC(),
		Products: products,
	}
	s.success(ctx, endpoint, started, key, out)
	return out, nil
}

func (s *AnalyticsService) cacheKey(endpoint, rangeRaw string, limit int) string {
	return fmt.Sprintf("analytics:%s:%s:%d:%s", endpoint, rangeRaw, limit, s.cfg.Currency)
}

func (s *AnalyticsService) readCache(ctx context.Context, endpoint, key string) ([]byte, bool) {
	if s.cache == nil {
		return nil, false
	}
	value, ok, err := s.cache.Get(ctx, key)
	if err != nil || !ok {
		return nil, false
	}
	if s.observer != nil {
		s.observer.CacheHit(endpoint)
	}
	return value, true
}

func (s *AnalyticsService) writeCache(ctx context.Context, key string, value any) {
	if s.cache == nil {
		return
	}
	encoded, err := json.Marshal(value)
	if err != nil {
		return
	}
	_ = s.cache.Set(ctx, key, encoded, s.cfg.CacheTTL)
}

func (s *AnalyticsService) dataAsOf(ctx context.Context) time.Time {
	at, err := s.reader.DataAsOf(ctx)
	if err != nil {
		return time.Time{}
	}
	if s.observer != nil {
		s.observer.DataAsOf(at)
	}
	return at
}

func (s *AnalyticsService) breakerFor(endpoint string) *breaker.Breaker {
	s.mu.Lock()
	defer s.mu.Unlock()
	b, ok := s.breakers[endpoint]
	if !ok {
		b = breaker.New(s.cfg.CircuitFailures, s.cfg.CircuitCooldown)
		s.breakers[endpoint] = b
	}
	return b
}

func (s *AnalyticsService) allow(endpoint string) error {
	b := s.breakerFor(endpoint)
	if err := b.Allow(); err != nil {
		if s.observer != nil {
			s.observer.Query(endpoint, "circuit_open", 0, 0)
			s.observer.Circuit(endpoint, int(b.State()))
		}
		return fmt.Errorf("%w: circuit open", ErrAnalyticsUnavailable)
	}
	return nil
}

func (s *AnalyticsService) failure(endpoint string, started time.Time, err error) error {
	b := s.breakerFor(endpoint)
	b.Failure()
	if s.observer != nil {
		s.observer.Query(endpoint, "error", time.Since(started), 0)
		s.observer.Circuit(endpoint, int(b.State()))
	}
	return fmt.Errorf("%w: %v", ErrAnalyticsUnavailable, err)
}

func (s *AnalyticsService) success(ctx context.Context, endpoint string, started time.Time, key string, value any) {
	b := s.breakerFor(endpoint)
	b.Success()
	if s.observer != nil {
		s.observer.Query(endpoint, "ok", time.Since(started), 0)
		s.observer.Circuit(endpoint, int(b.State()))
	}
	s.writeCache(ctx, key, value)
}
