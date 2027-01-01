package app

import (
	"log/slog"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/cypherfox/knot-demux/internal/db"
	"github.com/cypherfox/knot-demux/internal/forward"
	"github.com/cypherfox/knot-demux/internal/testdb"
)

// Replicas ask Knot at different times, and the answers can be saved in any
// order. That cannot be provoked from outside.
func TestLatePageListsChangeNothing(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	dbURL, _ := testdb.New(t)
	pool, err := pgxpool.New(ctx, dbURL)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	if err := migrate(ctx, pool); err != nil {
		t.Fatal(err)
	}
	user, root, page := uuid.New(), uuid.New(), uuid.New()
	for _, sql := range []string{
		"INSERT INTO users (id, issuer, subject) VALUES ($1, 'issuer', 'subject')",
		"WITH me AS (SELECT set_config('demux.user_id', $1::uuid::text, true)) INSERT INTO knot_keys (user_id, key) SELECT $1, 'x' FROM me",
	} {
		if _, err := pool.Exec(ctx, sql, user); err != nil {
			t.Fatal(err)
		}
	}

	s := &routeStore{pool: pool, queries: db.New(pool), log: slog.New(slog.DiscardHandler)}
	at := func(minute int) time.Time { return time.Date(2027, 1, 1, 12, minute, 0, 0, time.UTC) }
	both := []forward.Covered{{Root: root, Page: root}, {Root: root, Page: page}}
	save := func(minute int, covered []forward.Covered) {
		t.Helper()
		if err := s.SavePages(ctx, user, at(minute), covered); err != nil {
			t.Fatal(err)
		}
	}
	recall := func(kind string, minute int, want ...forward.Follower) {
		t.Helper()
		got, err := s.Recall(ctx, kind, page, at(minute), at(minute-1))
		if err != nil || !slices.Equal(got, want) {
			t.Errorf("%s at minute %d = %v, %v, want %v", kind, minute, got, err, want)
		}
	}
	follower := forward.Follower{UserID: user, RootID: root}

	save(0, both)
	save(10, both[:1])
	save(5, both) // requested while the page was still there
	recall("moved", 20)

	save(30, both)
	recall("archived", 32, follower)
	save(31, both) // requested before the page was archived
	save(40, both[:1])
	recall("purged", 50, follower)
	recall("purged", 50)
}
