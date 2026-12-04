package metrics

import (
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
)

func TestStatusClass(t *testing.T) {
	cases := map[int]string{
		100: "1xx", 199: "1xx",
		200: "2xx", 204: "2xx", 299: "2xx",
		301: "3xx", 304: "3xx",
		400: "4xx", 404: "4xx", 429: "4xx",
		500: "5xx", 503: "5xx",
	}
	for code, want := range cases {
		if got := StatusClass(code); got != want {
			t.Errorf("StatusClass(%d) = %q, want %q", code, got, want)
		}
	}
}

func TestDBPoolCollector_ExportsRoleAndStates(t *testing.T) {
	reg := prometheus.NewPedanticRegistry()
	collector := NewDBPoolCollector("relay", func() DBPoolSnapshot {
		return DBPoolSnapshot{
			Total: 7, Idle: 3, Acquired: 4, Max: 10, Constructing: 0,
			NewConnections: 12, AcquireCount: 90, EmptyAcquireCount: 4,
			CanceledAcquireCount: 1, AcquireDuration: 1500 * time.Millisecond,
		}
	})
	if err := reg.Register(collector); err != nil {
		t.Fatalf("register: %v", err)
	}

	cases := []struct {
		name   string
		labels map[string]string
		want   float64
	}{
		{"db_pool_connections", map[string]string{"role": "relay", "state": "max"}, 10},
		{"db_pool_connections", map[string]string{"role": "relay", "state": "acquired"}, 4},
		{"db_pool_connections", map[string]string{"role": "relay", "state": "idle"}, 3},
		{"db_pool_acquires_total", map[string]string{"role": "relay"}, 90},
		{"db_pool_acquire_duration_seconds_total", map[string]string{"role": "relay"}, 1.5},
		{"db_pool_empty_acquires_total", map[string]string{"role": "relay"}, 4},
		{"db_pool_canceled_acquires_total", map[string]string{"role": "relay"}, 1},
		{"db_pool_new_connections_total", map[string]string{"role": "relay"}, 12},
	}
	for _, tc := range cases {
		if got := metricValue(t, reg, tc.name, tc.labels); got != tc.want {
			t.Errorf("%s%v = %v, want %v", tc.name, tc.labels, got, tc.want)
		}
	}
}

func metricValue(t *testing.T, reg *prometheus.Registry, name string, labels map[string]string) float64 {
	t.Helper()
	families, err := reg.Gather()
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range families {
		if f.GetName() != name {
			continue
		}
		for _, m := range f.GetMetric() {
			if len(m.GetLabel()) != len(labels) {
				continue
			}
			match := true
			for _, l := range m.GetLabel() {
				if labels[l.GetName()] != l.GetValue() {
					match = false
				}
			}
			if !match {
				continue
			}
			switch {
			case m.GetGauge() != nil:
				return m.GetGauge().GetValue()
			case m.GetCounter() != nil:
				return m.GetCounter().GetValue()
			}
		}
	}
	t.Fatalf("%s%v not found", name, labels)
	return 0
}
