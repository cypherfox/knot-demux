package app

import (
	"context"
	"log/slog"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/cypherfox/knot-demux/internal/db"
	"github.com/cypherfox/knot-demux/internal/forward"
	"github.com/cypherfox/knot-demux/internal/secret"
)

// routeStore gives the forwarder access to the sinks of all tenants.
type routeStore struct {
	pool    *pgxpool.Pool
	queries *db.Queries
	secrets *secret.Box
	log     *slog.Logger
}

func (s *routeStore) asForwarder(ctx context.Context, do func(q *db.Queries) error) error {
	// The queries of one transaction must fit together.
	return pgx.BeginTxFunc(ctx, s.pool, pgx.TxOptions{IsoLevel: pgx.RepeatableRead}, func(tx pgx.Tx) error {
		q := s.queries.WithTx(tx)
		if err := q.EnterForwarder(ctx); err != nil {
			return err
		}
		return do(q)
	})
}

// write differs from asForwarder in that replicas can change the same rows at
// once: the later one waits.
func (s *routeStore) write(ctx context.Context, do func(q *db.Queries) error) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		q := s.queries.WithTx(tx)
		if err := q.EnterForwarder(ctx); err != nil {
			return err
		}
		return do(q)
	})
}

// Load implements forward.Store.
func (s *routeStore) Load(ctx context.Context) (forward.Routes, error) {
	out := forward.Routes{Keys: map[uuid.UUID]string{}}
	err := s.asForwarder(ctx, func(q *db.Queries) error {
		sinks, err := q.ListAllSinks(ctx)
		if err != nil {
			return err
		}
		for _, row := range sinks {
			sink := forward.Sink{ID: row.ID, Target: forward.Target{Type: row.Type, URL: row.Url}}
			if row.Token != nil {
				if sink.Target.Token, err = s.secrets.Open(row.Token, tokenOwner(row.ID)); err != nil {
					s.log.Error("cannot decrypt the token of a sink", "sink", row.ID, "error", err)
					sink.Problem = "demux cannot read the stored token: enter it again"
				}
			}
			out.Sinks = append(out.Sinks, sink)
		}
		subs, err := q.ListAllSubscriptions(ctx)
		if err != nil {
			return err
		}
		for _, row := range subs {
			out.Subscriptions = append(out.Subscriptions, forward.Subscription{Sink: row.SinkID, Page: row.PageID, Subtree: row.Subtree, User: row.UserID})
		}
		keys, err := q.ListUsedKnotKeys(ctx)
		if err != nil {
			return err
		}
		for _, row := range keys {
			key, err := s.secrets.Open(row.Key, keyOwner(row.UserID))
			if err != nil {
				s.log.Error("cannot decrypt a Knot key", "user", row.UserID, "error", err)
				continue
			}
			out.Keys[row.UserID] = key
		}
		return nil
	})
	return out, err
}

// Watch implements forward.Store.
func (s *routeStore) Watch(ctx context.Context, changed func()) {
	for ctx.Err() == nil {
		if err := s.listen(ctx, changed); ctx.Err() == nil {
			s.log.Warn("not notified of changed routes, trying again", "error", err)
			select {
			case <-ctx.Done():
			case <-time.After(time.Second):
			}
		}
	}
}

func (s *routeStore) listen(ctx context.Context, changed func()) error {
	// Not from the pool, as it stays open.
	conn, err := pgx.ConnectConfig(ctx, s.pool.Config().ConnConfig)
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close(context.WithoutCancel(ctx)) }()
	if _, err := conn.Exec(ctx, "LISTEN demux_routes"); err != nil {
		return err
	}
	for {
		changed() // also at first, for what was missed before
		if _, err := conn.WaitForNotification(ctx); err != nil {
			return err
		}
	}
}

// KeepAlive implements forward.Store.
func (s *routeStore) KeepAlive(ctx context.Context, replica uuid.UUID) (bool, error) {
	if err := s.queries.DeleteStaleReplicas(ctx); err != nil {
		return false, err
	}
	return s.queries.KeepReplica(ctx, db.KeepReplicaParams{ID: replica, KeyID: s.secrets.KeyID()})
}

// Report implements forward.Store.
func (s *routeStore) Report(ctx context.Context, replica uuid.UUID, news []forward.Status) error {
	return s.write(ctx, func(q *db.Queries) error {
		for _, n := range news {
			if n.Connected != nil {
				if err := q.SaveSinkConnection(ctx, db.SaveSinkConnectionParams{SinkID: n.Sink, ReplicaID: replica, Connected: *n.Connected}); err != nil {
					return err
				}
			}
			if n.Error != "" {
				if err := q.SaveSinkError(ctx, db.SaveSinkErrorParams{SinkID: n.Sink, Error: n.Error, At: n.ErrorAt}); err != nil {
					return err
				}
			}
			if !n.DeliveredAt.IsZero() {
				if err := q.SaveSinkDelivery(ctx, db.SaveSinkDeliveryParams{SinkID: n.Sink, At: n.DeliveredAt}); err != nil {
					return err
				}
			}
		}
		return nil
	})
}

// Leave implements forward.Store.
func (s *routeStore) Leave(ctx context.Context, replica uuid.UUID) error {
	return s.queries.DeleteReplica(ctx, replica)
}

// SavePages implements forward.Store.
func (s *routeStore) SavePages(ctx context.Context, user uuid.UUID, asked time.Time, covered []forward.Covered) error {
	roots, pages := make([]uuid.UUID, len(covered)), make([]uuid.UUID, len(covered))
	for i, c := range covered {
		roots[i], pages[i] = c.Root, c.Page
	}
	return s.write(ctx, func(q *db.Queries) error {
		// This also keeps other replicas from saving for the user meanwhile.
		n, err := q.SavePageList(ctx, db.SavePageListParams{UserID: user, AskedAt: asked})
		if err != nil || n == 0 {
			return err
		}
		if err := q.SaveFollowedPages(ctx, db.SaveFollowedPagesParams{UserID: user, Roots: roots, Pages: pages, AskedAt: asked}); err != nil {
			return err
		}
		if err := q.MarkGonePages(ctx, db.MarkGonePagesParams{UserID: user, Roots: roots, Pages: pages, AskedAt: asked}); err != nil {
			return err
		}
		return q.SaveUnseenPages(ctx, user)
	})
}

// SaveRejection implements forward.Store.
func (s *routeStore) SaveRejection(ctx context.Context, user uuid.UUID, asked time.Time) error {
	return s.write(ctx, func(q *db.Queries) error {
		_, err := q.SavePageList(ctx, db.SavePageListParams{UserID: user, AskedAt: asked, Rejected: true})
		return err
	})
}

// Recall implements forward.Store.
func (s *routeStore) Recall(ctx context.Context, kind string, page uuid.UUID, at, recent time.Time) (found []forward.Follower, err error) {
	err = s.write(ctx, func(q *db.Queries) error {
		switch kind {
		case "moved":
			rows, err := q.FindMovedPage(ctx, db.FindMovedPageParams{PageID: page, Recent: recent})
			for _, row := range rows {
				found = append(found, forward.Follower(row))
			}
			return err
		case "archived":
			rows, err := q.ArchivePage(ctx, db.ArchivePageParams{PageID: page, At: at, Recent: recent})
			for _, row := range rows {
				found = append(found, forward.Follower(row))
			}
			return err
		case "restored":
			return q.RestorePage(ctx, db.RestorePageParams{PageID: page, At: at})
		case "purged":
			followed, err := q.PurgeFollowedPage(ctx, db.PurgeFollowedPageParams{PageID: page, Recent: recent})
			if err != nil {
				return err
			}
			for _, row := range followed {
				found = append(found, forward.Follower(row))
			}
			rows, err := q.PurgePage(ctx, db.PurgePageParams{PageID: page, Recent: recent})
			for _, row := range rows {
				found = append(found, forward.Follower(row))
			}
			return err
		}
		return nil
	})
	return found, err
}

// Forget implements forward.Store.
func (s *routeStore) Forget(ctx context.Context, recent time.Time) error {
	return s.write(ctx, func(q *db.Queries) error { return q.ForgetPages(ctx, recent) })
}
