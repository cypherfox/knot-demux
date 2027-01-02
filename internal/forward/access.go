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
	// TrustFor is how long the last list of pages counts while Knot is down.
	TrustFor    = time.Hour
	refreshJobs = 8
	// justLeft is how long a page still counts where it was before, until the
	// event arrives that says why it left.
	justLeft = time.Minute
	// maxDepth only guards against a loop in Knot's list.
	maxDepth = 1000
)

// access is what one member can see in Knot.
type access struct {
	user uuid.UUID
	key  string

	refreshing sync.Mutex // one request at a time

	mu       sync.Mutex
	parents  map[uuid.UUID]uuid.UUID // of each visible page, uuid.Nil at the top
	asked    time.Time               // when the last request began
	failed   bool                    // whether it got no answer
	rejected bool                    // whether Knot did not accept the key
	trusted  time.Time               // when the last answered request began
}

// works tells whether the member's access to Knot still counts.
func (a *access) works(now time.Time) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return !a.rejected && now.Sub(a.trusted) < TrustFor
}

// path returns a page and the pages above it, as far as the member sees them.
// It is empty if the member does not see the page.
func (a *access) path(page uuid.UUID, now time.Time) []uuid.UUID {
	if !a.works(now) {
		return nil
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	return path(a.parents, page)
}

func path(parents map[uuid.UUID]uuid.UUID, page uuid.UUID) (path []uuid.UUID) {
	for len(path) < maxDepth {
		parent, ok := parents[page]
		if !ok {
			break
		}
		path = append(path, page)
		page = parent
	}
	return path
}

// covering returns the subscriptions that cover the first page of a path.
func covering(byPage map[uuid.UUID][]Subscription, path []uuid.UUID) (found []Subscription) {
	for i, page := range path {
		for _, s := range byPage[page] {
			if i == 0 || s.Subtree {
				found = append(found, s)
			}
		}
	}
	return found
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
	parents := make(map[uuid.UUID]uuid.UUID, len(list))
	for _, p := range list {
		parents[p.ID] = uuid.Nil
		if p.ParentID != nil {
			parents[p.ID] = *p.ParentID
		}
	}
	if err == nil {
		// Before events use the list, so that none finds pages that are not
		// saved yet.
		f.savePages(ctx, a.user, began, parents)
	}
	if rejected {
		f.saveRejection(ctx, a.user, began)
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.asked, a.failed = began, err != nil && !rejected
	if !a.failed {
		a.parents, a.trusted, a.rejected = parents, began, rejected
	}
}

// savePages keeps which of the visible pages are covered by followed ones.
func (f *Forwarder) savePages(ctx context.Context, user uuid.UUID, asked time.Time, parents map[uuid.UUID]uuid.UUID) {
	byPage := f.routes.Load().byUser[user]
	var covered []Covered
	for page := range parents {
		roots := map[uuid.UUID]bool{}
		for _, s := range covering(byPage, path(parents, page)) {
			if !roots[s.Page] {
				roots[s.Page] = true
				covered = append(covered, Covered{s.Page, page})
			}
		}
	}
	limited, cancel := context.WithTimeout(ctx, storeLimit)
	defer cancel()
	if err := f.Store.SavePages(limited, user, asked, covered); err != nil && !errors.Is(ctx.Err(), context.Canceled) {
		f.Log.Warn("cannot save which pages are followed", "error", err)
	}
}

// saveRejection lets members see why their subscriptions are paused.
func (f *Forwarder) saveRejection(ctx context.Context, user uuid.UUID, asked time.Time) {
	limited, cancel := context.WithTimeout(ctx, storeLimit)
	defer cancel()
	if err := f.Store.SaveRejection(limited, user, asked); err != nil && !errors.Is(ctx.Err(), context.Canceled) {
		f.Log.Warn("cannot save that a Knot key was rejected", "error", err)
	}
}

// keepAccess asks Knot regularly what the members can see.
func (f *Forwarder) keepAccess(ctx context.Context) {
	ticker := time.NewTicker(tick)
	defer ticker.Stop()
	tidied := f.Now()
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
		if now.Sub(tidied) >= refreshEvery {
			tidied = now
			if err := f.Store.Forget(ctx, now.Add(-justLeft)); err != nil && ctx.Err() == nil {
				f.Log.Warn("cannot remove pages that are not followed any more", "error", err)
			}
		}
	}
}
