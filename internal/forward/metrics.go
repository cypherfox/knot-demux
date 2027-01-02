package forward

import (
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
)

// Reasons for dropping an event.
const (
	notConnected   = "not_connected"
	queueFull      = "queue_full"
	connectionLost = "connection_lost"
)

// counters must not reveal anything about tenants, so no label may tell
// targets or pages apart.
type counters struct {
	knots     prometheus.Gauge
	received  *prometheus.CounterVec
	forwarded prometheus.Counter
	dropped   *prometheus.CounterVec
}

func (f *Forwarder) newCounters() counters {
	create := promauto.With(f.Metrics)
	c := counters{
		knots: create.NewGauge(prometheus.GaugeOpts{
			Name: "demux_knot_connections", Help: "Open connections of Knot to this replica.",
		}),
		received: create.NewCounterVec(prometheus.CounterOpts{
			Name: "demux_events_received_total", Help: "Page events received from Knot.",
		}, []string{"kind"}),
		forwarded: create.NewCounter(prometheus.CounterOpts{
			Name: "demux_events_forwarded_total", Help: "Events sent to targets. One received event can go to none or to many.",
		}),
		dropped: create.NewCounterVec(prometheus.CounterOpts{
			Name: "demux_events_dropped_total", Help: "Events that a target should have received but did not.",
		}, []string{"reason"}),
	}
	// All series exist from the start, so that alerts see the first event.
	for kind := range kinds {
		c.received.WithLabelValues(kind)
	}
	for _, reason := range []string{notConnected, queueFull, connectionLost} {
		c.dropped.WithLabelValues(reason)
	}
	for state, connected := range map[string]bool{"connected": true, "disconnected": false} {
		create.NewGaugeFunc(prometheus.GaugeOpts{
			Name: "demux_targets", Help: "Targets by the state of this replica's connection.",
			ConstLabels: prometheus.Labels{"state": state},
		}, func() float64 { return float64(f.countTargets(connected)) })
	}
	return c
}

func (f *Forwarder) countTargets(connected bool) (n int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, t := range f.targets {
		if state := t.connected(); (state != nil && *state) == connected {
			n++
		}
	}
	return n
}
