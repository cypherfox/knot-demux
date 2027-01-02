package app

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/cypherfox/knot-demux/internal/api"
	"github.com/cypherfox/knot-demux/internal/db"
	"github.com/cypherfox/knot-demux/internal/forward"
	"github.com/cypherfox/knot-demux/internal/knot"
)

// openSink checks that a sink exists in a tenant of the caller. It returns the
// caller's Knot key, or keyErr if that cannot be used.
func (s *apiServer) openSink(ctx context.Context, tenant, sink uuid.UUID, do func(*db.Queries) error) (key string, keyErr, err error) {
	err = s.asMember(ctx, tenant, func(q *db.Queries, me caller, _ db.GetTenantRow) error {
		_, err := q.GetSink(ctx, db.GetSinkParams{TenantID: tenant, ID: sink})
		if errors.Is(err, pgx.ErrNoRows) {
			return errNoSink
		}
		if err != nil {
			return err
		}
		if key, keyErr, err = s.usableKey(ctx, q, me); err != nil {
			return err
		}
		return do(q)
	})
	return key, keyErr, err
}

// outage is since when Knot must not have answered for subscriptions to pause.
func (s *apiServer) outage() time.Time { return s.login.now().Add(-forward.TrustFor) }

// ListSubscriptions implements api.StrictServerInterface.
func (s *apiServer) ListSubscriptions(ctx context.Context, r api.ListSubscriptionsRequestObject) (api.ListSubscriptionsResponseObject, error) {
	var rows []db.ListSubscriptionsRow
	key, err, failure := s.openSink(ctx, r.TenantId, r.SinkId, func(q *db.Queries) (err error) {
		rows, err = q.ListSubscriptions(ctx, db.ListSubscriptionsParams{TenantID: r.TenantId, SinkID: r.SinkId, Outage: s.outage()})
		return err
	})
	if failure != nil {
		return nil, failure
	}
	var pages []knot.Page
	if err == nil {
		pages, err = s.pages(ctx, key)
	}
	return api.ListSubscriptions200JSONResponse(apiSubscriptions(rows, pages, err)), nil
}

// ChangeSubscriptions implements api.StrictServerInterface.
func (s *apiServer) ChangeSubscriptions(ctx context.Context, r api.ChangeSubscriptionsRequestObject) (api.ChangeSubscriptionsResponseObject, error) {
	key, err, failure := s.openSink(ctx, r.TenantId, r.SinkId, func(*db.Queries) error { return nil })
	if failure != nil {
		return nil, failure
	}
	var pages []knot.Page
	asked := s.login.now()
	if err == nil {
		pages, err = s.pages(ctx, key)
	}
	var remove []uuid.UUID
	if r.Body.Remove != nil {
		remove = *r.Body.Remove
	}
	adds := r.Body.Set != nil && len(*r.Body.Set) > 0
	if adds {
		// Only adding needs access to Knot.
		if err != nil {
			return nil, err
		}
		visible := make(map[uuid.UUID]bool, len(pages))
		for _, p := range pages {
			visible[p.ID] = true
		}
		for _, page := range *r.Body.Set {
			if !visible[page.PageId] {
				return nil, &apiError{http.StatusBadRequest, fmt.Sprintf("you can't see the page %s in Knot", page.PageId)}
			}
			if slices.Contains(remove, page.PageId) {
				return nil, &apiError{http.StatusBadRequest, fmt.Sprintf("the page %s is both set and removed", page.PageId)}
			}
		}
	}

	var rows []db.ListSubscriptionsRow
	failure = s.asMember(ctx, r.TenantId, func(q *db.Queries, me caller, _ db.GetTenantRow) error {
		// Changes to the same sink take turns, so the limit holds.
		sink, err := q.LockSink(ctx, db.LockSinkParams{TenantID: r.TenantId, ID: r.SinkId})
		if errors.Is(err, pgx.ErrNoRows) {
			return errNoSink
		}
		if err != nil {
			return err
		}
		if err := s.recordSubscriptions(ctx, q, r.TenantId, sink, *r.Body); err != nil {
			return err
		}
		if len(remove) > 0 {
			if err := q.DeleteSubscriptions(ctx, db.DeleteSubscriptionsParams{TenantID: r.TenantId, SinkID: r.SinkId, PageIds: remove}); err != nil {
				return err
			}
		}
		if adds {
			// Until the forwarder has asked Knot too, colleagues would be told
			// that the subscriptions are paused.
			if _, err := q.SavePageList(ctx, db.SavePageListParams{UserID: me.user.ID, AskedAt: asked}); err != nil {
				return err
			}
			for _, page := range *r.Body.Set {
				// The caller answers for the subscription from now on, even
				// if a colleague added it. Otherwise it could be widened to
				// pages that only the colleague can see.
				if err := q.SaveSubscription(ctx, db.SaveSubscriptionParams{
					SinkID: r.SinkId, TenantID: r.TenantId, PageID: page.PageId, Subtree: page.Subtree, UserID: me.user.ID,
				}); err != nil {
					return err
				}
			}
			n, err := q.CountSubscriptions(ctx, db.CountSubscriptionsParams{TenantID: r.TenantId, SinkID: r.SinkId})
			if err != nil {
				return err
			}
			if n > int64(s.maxSubscriptions) {
				return &apiError{http.StatusConflict, fmt.Sprintf("a sink can follow at most %d pages: include subpages instead of selecting each page", s.maxSubscriptions)}
			}
		}
		rows, err = q.ListSubscriptions(ctx, db.ListSubscriptionsParams{TenantID: r.TenantId, SinkID: r.SinkId, Outage: s.outage()})
		return err
	})
	return api.ChangeSubscriptions200JSONResponse(apiSubscriptions(rows, pages, err)), failure
}

// apiSubscriptions adds the titles of the pages that the caller can see. err
// says why Knot showed none.
func apiSubscriptions(rows []db.ListSubscriptionsRow, pages []knot.Page, err error) api.Subscriptions {
	out := api.Subscriptions{Subscriptions: []api.Subscription{}, Titles: titles(err)}
	visible := byID(pages)
	for _, row := range rows {
		sub := api.Subscription{PageId: row.PageID, Subtree: row.Subtree, AddedBy: row.AddedBy}
		if p, ok := visible[row.PageID]; ok {
			sub.Title, sub.Icon = &p.Title, optional(p.Icon)
		}
		if reason := pauseReason(row, sub.Title != nil, err); reason != "" {
			sub.Paused = &reason
		}
		out.Subscriptions = append(out.Subscriptions, sub)
	}
	return out
}

// titles tells why Knot showed no titles, if there was an error.
func titles(err error) api.Titles {
	switch {
	case err == nil:
		return api.TitlesShown
	case errors.Is(err, errNoKey):
		return api.TitlesNoKey
	case errors.Is(err, errKeyRejected):
		return api.TitlesKeyRejected
	}
	return api.TitlesUnavailable
}

// recordSubscriptions compares changes that are about to be made with what the
// sink follows now, and adds the difference to the audit log.
func (s *apiServer) recordSubscriptions(ctx context.Context, q *db.Queries, tenant uuid.UUID, sink db.LockSinkRow, changes api.SubscriptionChanges) error {
	rows, err := q.GetSubscriptions(ctx, db.GetSubscriptionsParams{TenantID: tenant, SinkID: sink.ID})
	if err != nil {
		return err
	}
	now := make(map[uuid.UUID]db.GetSubscriptionsRow, len(rows))
	for _, row := range rows {
		now[row.PageID] = row
	}
	record := func(action api.AuditEntryAction, page uuid.UUID, subtree pgtype.Bool) error {
		return s.record(ctx, q, tenant, action, db.RecordParams{
			Object: text(sink.Name), PageID: pgtype.UUID{Bytes: page, Valid: true}, Subtree: subtree,
		})
	}
	if changes.Remove != nil {
		for _, page := range *changes.Remove {
			if _, ok := now[page]; !ok {
				continue
			}
			delete(now, page)
			if err := record(api.PageRemoved, page, pgtype.Bool{}); err != nil {
				return err
			}
		}
	}
	if changes.Set == nil {
		return nil
	}
	me := callerFrom(ctx).user.ID
	for _, page := range *changes.Set {
		next := db.GetSubscriptionsRow{PageID: page.PageId, Subtree: page.Subtree, UserID: me}
		old, known := now[page.PageId]
		now[page.PageId] = next
		action := api.PageChanged
		switch {
		case !known:
			action = api.PageFollowed
		case old == next:
			continue
		case old.UserID != me:
			action = api.PageTakenOver
		}
		if err := record(action, page.PageId, pgtype.Bool{Bool: page.Subtree, Valid: true}); err != nil {
			return err
		}
	}
	return nil
}

// pauseReason corrects what the forwarder has noted with what Knot has just said
// about the caller, which is more recent. It is empty for a working subscription.
func pauseReason(row db.ListSubscriptionsRow, visible bool, err error) api.PauseReason {
	noted := api.PauseReason(row.Paused)
	switch {
	case !row.Mine:
		return noted
	case errors.Is(err, errNoKey):
		return api.PauseReasonNoKey
	case errors.Is(err, errKeyRejected):
		return api.PauseReasonKeyRejected
	case err != nil:
		return noted
	case visible:
		return ""
	case noted == api.PauseReasonPageArchived:
		return noted
	}
	return api.PauseReasonPageNotVisible
}
