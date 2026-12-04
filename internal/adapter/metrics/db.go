package metrics

import (
	"log/slog"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/prometheus/client_golang/prometheus"
)

// DBPoolSnapshot is the subset of pgxpool.Stat that the collector exports.
// Keeping it a plain struct lets the collector be tested without a database.
type DBPoolSnapshot struct {
	Total                int64
	Idle                 int64
	Acquired             int64
	Max                  int64
	Constructing         int64
	NewConnections       int64
	AcquireCount         int64
	EmptyAcquireCount    int64
	CanceledAcquireCount int64
	AcquireDuration      time.Duration
}

// DBPoolSnapshotFromStat copies the fields we export. pgxpool.Stat is a
// point-in-time snapshot already; this is the only place that knows its
// concrete shape.
func DBPoolSnapshotFromStat(s *pgxpool.Stat) DBPoolSnapshot {
	if s == nil {
		return DBPoolSnapshot{}
	}
	return DBPoolSnapshot{
		Total:                int64(s.TotalConns()),
		Idle:                 int64(s.IdleConns()),
		Acquired:             int64(s.AcquiredConns()),
		Max:                  int64(s.MaxConns()),
		Constructing:         int64(s.ConstructingConns()),
		NewConnections:       s.NewConnsCount(),
		AcquireCount:         s.AcquireCount(),
		EmptyAcquireCount:    s.EmptyAcquireCount(),
		CanceledAcquireCount: s.CanceledAcquireCount(),
		AcquireDuration:      s.AcquireDuration(),
	}
}

// DBPoolCollector exports pool saturation and acquisition pressure with a
// role label. It never exports a DSN or database name.
type DBPoolCollector struct {
	role     string
	snapshot func() DBPoolSnapshot

	connections     *prometheus.Desc
	acquires        *prometheus.Desc
	acquireDuration *prometheus.Desc
	emptyAcquires   *prometheus.Desc
	canceledAcquire *prometheus.Desc
	newConnections  *prometheus.Desc
}

// NewDBPoolCollector builds a collector from a snapshot function. Pass
// DBPoolSnapshotFromStat for production, or a literal for tests.
func NewDBPoolCollector(role string, snapshot func() DBPoolSnapshot) *DBPoolCollector {
	return &DBPoolCollector{
		role:     role,
		snapshot: snapshot,
		connections: prometheus.NewDesc(
			"db_pool_connections",
			"Postgres pool connections by state",
			[]string{"role", "state"}, nil,
		),
		acquires: prometheus.NewDesc(
			"db_pool_acquires_total",
			"Successful pool acquisitions",
			[]string{"role"}, nil,
		),
		acquireDuration: prometheus.NewDesc(
			"db_pool_acquire_duration_seconds_total",
			"Total time spent acquiring pool connections",
			[]string{"role"}, nil,
		),
		emptyAcquires: prometheus.NewDesc(
			"db_pool_empty_acquires_total",
			"Acquisitions that had to wait for a new connection",
			[]string{"role"}, nil,
		),
		canceledAcquire: prometheus.NewDesc(
			"db_pool_canceled_acquires_total",
			"Acquisitions canceled while waiting for a connection",
			[]string{"role"}, nil,
		),
		newConnections: prometheus.NewDesc(
			"db_pool_new_connections_total",
			"Connections opened by the pool",
			[]string{"role"}, nil,
		),
	}
}

var dbPoolOnce sync.Map

// RegisterDBPool registers one collector per process role. Roles are unique
// within a process, so a second call for the same role is a no-op instead of
// a panic.
func RegisterDBPool(role string, pool *pgxpool.Pool) {
	if pool == nil {
		return
	}
	if _, loaded := dbPoolOnce.LoadOrStore(role, struct{}{}); loaded {
		return
	}
	collector := NewDBPoolCollector(role, func() DBPoolSnapshot {
		return DBPoolSnapshotFromStat(pool.Stat())
	})
	if err := prometheus.Register(collector); err != nil {
		if _, ok := err.(prometheus.AlreadyRegisteredError); !ok {
			slog.Warn("db pool metric registration failed", "role", role, "error", err)
		}
	}
}

func (c *DBPoolCollector) Describe(ch chan<- *prometheus.Desc) {
	ch <- c.connections
	ch <- c.acquires
	ch <- c.acquireDuration
	ch <- c.emptyAcquires
	ch <- c.canceledAcquire
	ch <- c.newConnections
}

func (c *DBPoolCollector) Collect(ch chan<- prometheus.Metric) {
	s := c.snapshot()
	for state, value := range map[string]int64{
		"total":        s.Total,
		"idle":         s.Idle,
		"acquired":     s.Acquired,
		"max":          s.Max,
		"constructing": s.Constructing,
	} {
		ch <- prometheus.MustNewConstMetric(c.connections, prometheus.GaugeValue, float64(value), c.role, state)
	}
	ch <- prometheus.MustNewConstMetric(c.acquires, prometheus.CounterValue, float64(s.AcquireCount), c.role)
	ch <- prometheus.MustNewConstMetric(c.acquireDuration, prometheus.CounterValue, s.AcquireDuration.Seconds(), c.role)
	ch <- prometheus.MustNewConstMetric(c.emptyAcquires, prometheus.CounterValue, float64(s.EmptyAcquireCount), c.role)
	ch <- prometheus.MustNewConstMetric(c.canceledAcquire, prometheus.CounterValue, float64(s.CanceledAcquireCount), c.role)
	ch <- prometheus.MustNewConstMetric(c.newConnections, prometheus.CounterValue, float64(s.NewConnections), c.role)
}
