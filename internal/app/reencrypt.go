package app

import (
	"context"
	"log/slog"
	"time"

	"github.com/cypherfox/knot-demux/internal/db"
)

// reencryptEvery is how often a replica looks whether the others have the new
// key too.
const reencryptEvery = 2 * time.Second

// reencrypt replaces everything that was encrypted with the previous key, and
// then returns. It waits for replicas that encrypt with another key, as they
// may be unable to read the new values.
func reencrypt(ctx context.Context, store *routeStore, log *slog.Logger) {
	ticker := time.NewTicker(reencryptEvery)
	defer ticker.Stop()
	for {
		done, unreadable, err := store.reencrypt(ctx)
		switch {
		case ctx.Err() != nil:
			return
		case err != nil:
			log.Warn("cannot encrypt the stored secrets with the new key", "error", err)
		case done && unreadable > 0:
			log.Error("some stored secrets fit neither the new nor the previous encryption key: users must enter them again", "count", unreadable)
			return
		case done:
			log.Info("all stored secrets use the new encryption key: the previous one is no longer needed")
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// reencrypt returns false if it has to wait for other replicas.
func (s *routeStore) reencrypt(ctx context.Context) (done bool, unreadable int, err error) {
	err = s.write(ctx, func(q *db.Queries) error {
		others, err := q.CountReplicasWithOtherKeys(ctx, s.secrets.KeyID())
		if err != nil || others > 0 {
			return err
		}
		if err := q.EnterReencryption(ctx); err != nil {
			return err
		}
		sinks, err := q.ListSinkTokens(ctx)
		if err != nil {
			return err
		}
		for _, row := range sinks {
			renewed, changed, err := s.secrets.Renew(row.Token, tokenOwner(row.ID))
			if err != nil {
				unreadable++
			} else if changed {
				if err := q.ReplaceSinkToken(ctx, db.ReplaceSinkTokenParams{ID: row.ID, Token: row.Token, Renewed: renewed}); err != nil {
					return err
				}
			}
		}
		keys, err := q.ListKnotKeys(ctx)
		if err != nil {
			return err
		}
		for _, row := range keys {
			renewed, changed, err := s.secrets.Renew(row.Key, keyOwner(row.UserID))
			if err != nil {
				unreadable++
			} else if changed {
				if err := q.ReplaceKnotKey(ctx, db.ReplaceKnotKeyParams{UserID: row.UserID, Key: row.Key, Renewed: renewed}); err != nil {
					return err
				}
			}
		}
		done = true
		return nil
	})
	return done && err == nil, unreadable, err
}
