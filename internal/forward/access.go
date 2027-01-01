package forward

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/cypherfox/knot-demux/internal/knot"
)

const (
	// Knot sends no event when permissions change, so events can go on for
	// this long after a member has lost access to a page.
	refreshEvery = 5 * time.Minute
	retryEvery   = 30 * time.Second
	// trustFor is how long the last list of pages counts while Knot is down.
	trustFor    = time.Hour
	refreshJobs = 8
)

// access is what one member can see in Knot.
type access struct {
	key string

	refreshing sync.Mutex // one request at a time

	mu      sync.Mutex
	pages   map[uuid.UUID]struct{}
	asked   time.Time // when the last request began
	failed  bool      // whether it got no answer
	trusted time.Time // when the last answered request began
}

func (a *access) sees(page uuid.UUID, now time.Time) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	_, ok := a.pages[page]
	return ok && now.Sub(a.trusted) < trustFor
}

func (a *access) due(now time.Time) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	wait := refreshEvery
	if a.failed {
		wait = retryEvery
	}
	return now.Sub(a.asked) >= wait
}

// refresh asks Knot for the visible pages, unless a request has already begun
// at or after the given time.
func (f *Forwarder) refresh(ctx context.Context, stale []*access, since time.Time) {
	var wg sync.WaitGroup
	slots := make(chan struct{}, refreshJobs)
	seen := map[*access]bool{}
	for _, a := range stale {
		if seen[a] {
			continue
		}
		seen[a] = true
		slots <- struct{}{}
		wg.Go(func() {
			defer func() { <-slots }()
			f.refreshOne(ctx, a, since)
		})
	}
	wg.Wait()
}

func (f *Forwarder) refreshOne(ctx context.Context, a *access, since time.Time) {
	a.refreshing.Lock()
	defer a.refreshing.Unlock()
	a.mu.Lock()
	fresh := !a.asked.IsZero() && !a.asked.Before(since)
	a.mu.Unlock()
	if fresh {
		return
	}
	began := f.Now()
	list, err := f.Knot.Pages(ctx, a.key)
	if errors.Is(ctx.Err(), context.Canceled) {
		return // that says nothing about Knot
	}
	// A key that Knot rejects shows nothing. Without an answer, the last list
	// counts for a while.
	rejected := errors.Is(err, knot.ErrKeyRejected) || errors.Is(err, knot.ErrNoReadScope)
	if err != nil && !rejected {
		f.Log.Warn("cannot read the visible pages from Knot", "error", err)
	}
	pages := make(map[uuid.UUID]struct{}, len(list))
	for _, p := range list {
		pages[p.ID] = struct{}{}
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.asked, a.failed = began, err != nil && !rejected
	if !a.failed {
		a.pages, a.trusted = pages, began
	}
}

// keepAccess asks Knot regularly what the members can see.
func (f *Forwarder) keepAccess(ctx context.Context) {
	ticker := time.NewTicker(tick)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		now := f.Now()
		var stale []*access
		for _, a := range f.routes.Load().access {
			if a.due(now) {
				stale = append(stale, a)
			}
		}
		f.refresh(ctx, stale, now)
	}
}
