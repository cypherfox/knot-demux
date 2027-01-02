// Package forward receives page events from Knot and passes them on to the
// targets of matching sinks.
package forward

import (
	"context"
	"crypto/x509"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
	"github.com/prometheus/client_golang/prometheus"

	"github.com/cypherfox/knot-demux/internal/knot"
	"github.com/cypherfox/knot-demux/internal/receiver"
)

const (
	tick = 250 * time.Millisecond
	// Routes are read again when they change. This only covers lost notices.
	reloadEvery = time.Minute
	storeLimit  = 30 * time.Second
	aliveEvery  = 10 * time.Second
	drainLimit  = 3 * time.Second
)

// Target is where events are delivered. Sinks with equal targets share one
// delivery, even across tenants.
type Target struct{ Type, URL, Token string }

// Sink is what the forwarder needs to know of a sink.
type Sink struct {
	ID     uuid.UUID
	Target Target
	// Problem says why the sink cannot be used. It is shown to users.
	Problem string
}

// Subscription is a page that a sink follows with a member's access to Knot,
// alone or with the pages below it.
type Subscription struct {
	Sink, Page, User uuid.UUID
	Subtree          bool
}

// Covered is a page that is followed, or is below one that is (the root).
type Covered struct{ Root, Page uuid.UUID }

// Follower is a user with a followed page that covers the page in question.
type Follower struct{ UserID, RootID uuid.UUID }

// Routes decide where events go.
type Routes struct {
	Sinks         []Sink
	Subscriptions []Subscription
	Keys          map[uuid.UUID]string // Knot keys by user
}

// Status is news about one sink, seen from one replica. Zero fields are no news.
type Status struct {
	Sink        uuid.UUID
	Connected   *bool
	Error       string
	ErrorAt     time.Time
	DeliveredAt time.Time
}

// Store holds the routes and the status of sinks, shared by all replicas.
type Store interface {
	Load(ctx context.Context) (Routes, error)
	// Watch calls changed whenever the routes may have changed, until ctx ends.
	Watch(ctx context.Context, changed func())
	// KeepAlive registers a replica. It returns true if its reports are missing.
	KeepAlive(ctx context.Context, replica uuid.UUID) (bool, error)
	Report(ctx context.Context, replica uuid.UUID, news []Status) error
	Leave(ctx context.Context, replica uuid.UUID) error

	// SavePages keeps all covered pages that a user sees, as requested from
	// Knot at the given time. Earlier pages that are missing count as gone.
	SavePages(ctx context.Context, user uuid.UUID, asked time.Time, covered []Covered) error
	// SaveRejection keeps that Knot did not accept the user's key at that time.
	SaveRejection(ctx context.Context, user uuid.UUID, asked time.Time) error
	// Recall notes what a change of this kind means for the saved pages. It
	// returns who saw the page after recent, or when it was archived.
	Recall(ctx context.Context, kind string, page uuid.UUID, at, recent time.Time) ([]Follower, error)
	// Forget removes saved pages that are of no more use.
	Forget(ctx context.Context, recent time.Time) error
}

// PageSource lists the pages that the owner of a key can see.
type PageSource interface {
	Pages(ctx context.Context, key string) ([]knot.Page, error)
}

// Config holds what a forwarder needs.
type Config struct {
	Store     Store
	Knot      PageSource
	Receivers receiver.Rules
	CAs       *x509.CertPool // nil for those of the system
	HookToken string
	Now       func() time.Time
	Log       *slog.Logger
	Metrics   prometheus.Registerer // nil for none
}

// Forwarder is the forwarding part of one replica.
type Forwarder struct {
	Config
	replica uuid.UUID
	routes  atomic.Pointer[routes]
	ready   chan struct{} // closed once the first routes can be used
	closing chan struct{} // closed when the replica shuts down

	mu      sync.Mutex
	closed  bool
	knots   sync.WaitGroup // connections of Knot
	targets map[Target]*running
	status  map[uuid.UUID]*sinkStatus
	count   counters
}

// routes is a consistent view that is replaced as a whole.
type routes struct {
	byUser map[uuid.UUID]map[uuid.UUID][]Subscription // then by page
	target map[uuid.UUID]*running                     // by sink
	access map[uuid.UUID]*access                      // by user
}

type running struct {
	deliverer
	stop context.CancelFunc
	done chan struct{}
}

type sinkStatus struct {
	target *running
	news   Status
}

// New returns a forwarder that does nothing before Run.
func New(cfg Config) *Forwarder {
	f := &Forwarder{
		Config: cfg, replica: uuid.New(), ready: make(chan struct{}), closing: make(chan struct{}),
		targets: map[Target]*running{}, status: map[uuid.UUID]*sinkStatus{},
	}
	f.routes.Store(&routes{})
	f.count = f.newCounters()
	return f
}

// Run forwards until ctx ends, then delivers what it has already received.
func (f *Forwarder) Run(ctx context.Context) {
	changed := make(chan struct{}, 1)
	changed <- struct{}{}
	var wg sync.WaitGroup
	wg.Go(func() {
		f.Store.Watch(ctx, func() {
			select {
			case changed <- struct{}{}:
			default:
			}
		})
	})
	wg.Go(func() { f.keepRoutes(ctx, changed) })
	wg.Go(func() { f.keepAccess(ctx) })
	wg.Go(func() { f.reportStatus(ctx) })
	<-ctx.Done()
	wg.Wait()

	// First Knot's connections end, then what they have brought is delivered.
	f.mu.Lock()
	f.closed = true
	f.mu.Unlock()
	close(f.closing)
	f.knots.Wait()
	for _, t := range f.targets {
		t.drain()
	}
	limit := time.After(drainLimit)
	for _, t := range f.targets {
		select {
		case <-t.done:
		case <-limit:
			limit = time.After(0)
		}
		t.stop()
		<-t.done
	}
	// Otherwise the replica counts as running for a while.
	bye, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
	defer cancel()
	if err := f.Store.Leave(bye, f.replica); err != nil {
		f.Log.Warn("cannot sign off", "error", err)
	}
}

// keepRoutes loads the routes at the start and after each change.
func (f *Forwarder) keepRoutes(ctx context.Context, changed <-chan struct{}) {
	retry := time.NewTimer(reloadEvery)
	defer retry.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-changed:
		case <-retry.C:
		}
		if err := f.load(ctx); err != nil {
			if ctx.Err() == nil {
				f.Log.Error("cannot load the routes", "error", err)
			}
			retry.Reset(time.Second)
			continue
		}
		retry.Reset(reloadEvery)
	}
}

func (f *Forwarder) load(ctx context.Context) error {
	limited, cancel := context.WithTimeout(ctx, storeLimit)
	defer cancel()
	data, err := f.Store.Load(limited)
	if err != nil {
		return err
	}
	old := f.routes.Load()
	next := &routes{
		byUser: map[uuid.UUID]map[uuid.UUID][]Subscription{},
		target: f.startTargets(data.Sinks),
		access: map[uuid.UUID]*access{},
	}
	for user, key := range data.Keys {
		if a := old.access[user]; a != nil && a.key == key {
			next.access[user] = a
		} else {
			next.access[user] = &access{user: user, key: key}
		}
	}
	known := map[Subscription]bool{}
	for _, byPage := range old.byUser {
		for _, subs := range byPage {
			for _, s := range subs {
				known[s] = true
			}
		}
	}
	var stale []*access
	for _, s := range data.Subscriptions {
		if next.byUser[s.User] == nil {
			next.byUser[s.User] = map[uuid.UUID][]Subscription{}
		}
		next.byUser[s.User][s.Page] = append(next.byUser[s.User][s.Page], s)
		// The page can be newer than the last list, and the pages that it
		// covers must be saved.
		if a := next.access[s.User]; a != nil && !known[s] {
			stale = append(stale, a)
		}
	}
	now := f.Now()
	f.routes.Store(next)
	// Later changes of the routes must not wait for Knot much longer.
	f.refresh(limited, stale, now)
	select {
	case <-f.ready:
	default:
		close(f.ready)
	}
	return nil
}

// startTargets starts and stops deliverers as needed. It returns them by sink.
func (f *Forwarder) startTargets(sinks []Sink) map[uuid.UUID]*running {
	f.mu.Lock()
	defer f.mu.Unlock()
	bySink := map[uuid.UUID]*running{}
	used := map[*running]bool{}
	status := map[uuid.UUID]*sinkStatus{}
	for _, sink := range sinks {
		var t *running
		if sink.Problem == "" {
			if t = f.targets[sink.Target]; t == nil {
				t = f.start(sink.Target)
			}
			if t == nil {
				sink.Problem = "this version of demux does not support the type of the sink"
			} else {
				bySink[sink.ID] = t
				used[t] = true
			}
		}
		st := f.status[sink.ID]
		if st == nil || st.target != t {
			st = &sinkStatus{target: t, news: Status{Sink: sink.ID}}
			if t != nil {
				st.news.Connected = t.connected()
			} else {
				no := false
				st.news.Connected, st.news.Error, st.news.ErrorAt = &no, sink.Problem, f.Now()
			}
		}
		status[sink.ID] = st
	}
	f.status = status
	for target, t := range f.targets {
		if !used[t] {
			t.stop()
			delete(f.targets, target)
		}
	}
	return bySink
}

func (f *Forwarder) start(target Target) *running {
	create := deliverers[target.Type]
	if create == nil {
		return nil
	}
	t := &running{done: make(chan struct{})}
	t.deliverer = create(f, target, observer{
		state: func(connected bool, problem string) {
			f.update(t, nil, func(s *Status) {
				s.Connected = &connected
				if problem != "" {
					s.Error, s.ErrorAt = problem, f.Now()
				}
			})
		},
		dropped: func(reason string, events int) { f.count.dropped.WithLabelValues(reason).Add(float64(events)) },
		delivered: func(sinks []uuid.UUID) {
			f.count.forwarded.Inc()
			f.update(t, sinks, func(s *Status) { s.DeliveredAt = f.Now() })
		},
	})
	var ctx context.Context
	ctx, t.stop = context.WithCancel(context.Background())
	go func() {
		defer close(t.done)
		t.run(ctx)
	}()
	f.targets[target] = t
	return t
}

// update notes news about some sinks of a target, or about all with nil.
func (f *Forwarder) update(t *running, sinks []uuid.UUID, change func(*Status)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if sinks == nil {
		for _, st := range f.status {
			if st.target == t {
				change(&st.news)
			}
		}
		return
	}
	for _, id := range sinks {
		if st := f.status[id]; st != nil && st.target == t {
			change(&st.news)
		}
	}
}

// reportStatus passes news on to the store.
func (f *Forwarder) reportStatus(ctx context.Context) {
	ticker := time.NewTicker(tick)
	defer ticker.Stop()
	var alive time.Time
	for {
		if err := f.report(ctx, &alive); err != nil && ctx.Err() == nil {
			f.Log.Warn("cannot save the status of sinks", "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (f *Forwarder) report(ctx context.Context, alive *time.Time) error {
	ctx, cancel := context.WithTimeout(ctx, storeLimit)
	defer cancel()
	if time.Since(*alive) > aliveEvery {
		unknown, err := f.Store.KeepAlive(ctx, f.replica)
		if err != nil {
			return err
		}
		*alive = time.Now()
		if unknown {
			f.mu.Lock()
			for _, st := range f.status {
				if st.target != nil && st.news.Connected == nil {
					st.news.Connected = st.target.connected()
				}
			}
			f.mu.Unlock()
		}
	}
	var news []Status
	f.mu.Lock()
	for _, st := range f.status {
		if st.news != (Status{Sink: st.news.Sink}) {
			news = append(news, st.news)
			st.news = Status{Sink: st.news.Sink}
		}
	}
	f.mu.Unlock()
	if len(news) == 0 {
		return nil
	}
	err := f.Store.Report(ctx, f.replica, news)
	if err != nil {
		// Report everything again once the store works.
		*alive = time.Time{}
		f.mu.Lock()
		for _, n := range news {
			if st := f.status[n.Sink]; st != nil {
				st.news = merge(n, st.news)
			}
		}
		f.mu.Unlock()
	}
	return err
}

// merge adds newer news to older.
func merge(older, newer Status) Status {
	if newer.Connected != nil {
		older.Connected = newer.Connected
	}
	if newer.Error != "" {
		older.Error, older.ErrorAt = newer.Error, newer.ErrorAt
	}
	if !newer.DeliveredAt.IsZero() {
		older.DeliveredAt = newer.DeliveredAt
	}
	return older
}
