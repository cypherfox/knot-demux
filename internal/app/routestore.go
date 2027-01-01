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
			out.Subscriptions = append(out.Subscriptions, forward.Subscription{Sink: row.SinkID, Page: row.PageID, User: row.UserID})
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
	return s.queries.KeepReplica(ctx, replica)
}

// Report implements forward.Store.
func (s *routeStore) Report(ctx context.Context, replica uuid.UUID, news []forward.Status) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		q := s.queries.WithTx(tx)
		if err := q.EnterForwarder(ctx); err != nil {
			return err
		}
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
