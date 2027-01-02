package app_test

import (
	"context"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/jackc/pgx/v5"

	"github.com/cypherfox/knot-demux/internal/testknot"
)

const (
	draft  = "0f5f3a52-0000-4000-8000-00000000000a" // below the guide
	recent = "0f5f3a52-0000-4000-8000-00000000000b"
)

// aliceSees sets alice's view of Knot: pairs of a page and its parent.
func (d *demux) aliceSees(pages ...[2]string) {
	var list []testknot.Page
	for _, p := range pages {
		page := testknot.Page{ID: p[0], Title: p[0]}
		if p[1] != "" {
			page.ParentID = ptr(p[1])
		}
		list = append(list, page)
	}
	d.knot.Show(aliceKey, list...)
}

var tree = [][2]string{{handbook, ""}, {guide, handbook}, {draft, guide}, {area, ""}, {plan, area}}

// saved counts the saved pages, which only the forwarder can read.
func (d *demux) saved(column, page string) (n int) {
	d.t.Helper()
	conn, err := pgx.Connect(d.t.Context(), d.dbURL)
	if err != nil {
		d.t.Fatal(err)
	}
	defer func() { _ = conn.Close(context.Background()) }()
	if _, err := conn.Exec(d.t.Context(), "SELECT set_config('demux.forwarder', 'on', false)"); err != nil {
		d.t.Fatal(err)
	}
	if err := conn.QueryRow(d.t.Context(), "SELECT count(*) FROM followed_pages WHERE "+column+" = $1", page).Scan(&n); err != nil {
		d.t.Fatal(err)
	}
	return n
}

// startSubtree has a sink of alice that follows the handbook with its subpages.
// Another one follows a single page, which shows when demux is done.
func startSubtree(t *testing.T) (d *demux, alice *person, r, other *wsReceiver, sink string, conn *websocket.Conn) {
	t.Helper()
	d, alice, _, docs := startForwarding(t)
	d.aliceSees(tree...)
	r, other = newReceiver(t), newReceiver(t)
	sink = "/tenants/" + docs.ID + "/sinks/" + alice.follow(docs, r.url, "")
	alice.call(200, "PATCH", sink+"/subscriptions", set(handbook, true))
	alice.follow(docs, other.url, "", area)
	conn, _ = upstream(t, d.url, hookToken)
	d.settle(conn, r, draft)
	d.settle(conn, other, area)
	return d, alice, r, other, sink, conn
}

// wantOnly sends events and checks which of them arrive.
func (r *wsReceiver) wantOnly(conn *websocket.Conn, other *wsReceiver, sent []string, want ...string) {
	r.t.Helper()
	r.mu.Lock()
	r.got = nil
	r.mu.Unlock()
	n := len(other.events())
	// Events are handled in order, so the last one shows that demux is done.
	send(r.t, conn, append(slices.Clone(sent), event(area, "content", "done"))...)
	eventually(r.t, func() string {
		if len(other.events()) == n {
			return "demux does not finish"
		}
		return ""
	})
	r.want(want...)
	time.Sleep(50 * time.Millisecond)
	r.want(want...)
}

func TestSubpagesAreForwarded(t *testing.T) {
	t.Parallel()
	d, _, r, other, _, conn := startSubtree(t)
	sent := []string{
		event(handbook, "content", ""), event(guide, "renamed", ""), event(draft, "content", ""),
		event(plan, "content", ""), // below a page that is followed alone
	}
	r.wantOnly(conn, other, sent, sent[:3]...)
	if slices.Contains(other.events(), sent[3]) {
		t.Error("a page followed alone brings its subpages")
	}

	d.aliceSees(append(slices.Clone(tree), [2]string{recent, draft})...)
	sent = []string{event(recent, "created", ""), event(recent, "content", "")}
	r.wantOnly(conn, other, sent, sent...)

	// Knot does not list a restricted page for alice.
	const restricted = "0f5f3a52-0000-4000-8000-00000000000c"
	r.wantOnly(conn, other, []string{
		event(restricted, "created", ""), event(restricted, "content", ""), event(restricted, "moved", ""),
		event(restricted, "archived", ""), event(restricted, "restored", ""), event(restricted, "purged", ""),
	})
}

func TestMovedPagesFollowTheirNewLocation(t *testing.T) {
	t.Parallel()
	d, _, r, other, _, conn := startSubtree(t)
	moved, later := event(guide, "moved", ""), []string{event(guide, "content", ""), event(draft, "content", "")}

	d.aliceSees([2]string{handbook, ""}, [2]string{guide, area}, [2]string{draft, guide}, [2]string{area, ""})
	r.wantOnly(conn, other, append([]string{moved}, later...), moved)
	r.wantOnly(conn, other, []string{event(guide, "archived", ""), event(draft, "purged", "")},
		event(guide, "archived", ""), event(draft, "purged", "")) // it has only just left

	d.aliceSees(tree...)
	all := append([]string{moved}, later...)
	r.wantOnly(conn, other, all, all...)

	// Out again, but demux notices before Knot's event arrives.
	d.aliceSees([2]string{handbook, ""}, [2]string{guide, area}, [2]string{draft, guide}, [2]string{area, ""})
	d.ahead.Add(int64(6 * time.Minute))
	d.wantStops(conn, r, guide, handbook)
	r.wantOnly(conn, other, []string{moved}, moved)

	// Long after that, moves elsewhere are none of the sink's business.
	d.ahead.Add(int64(2 * time.Minute))
	r.wantOnly(conn, other, []string{moved, event(guide, "archived", ""), event(guide, "purged", "")})
}

func TestArchivedPagesAreRememberedUntilTheyArePurged(t *testing.T) {
	t.Parallel()
	d, alice, r, other, sink, conn := startSubtree(t)
	alice.call(200, "PATCH", sink+"/subscriptions", set(plan, false))
	d.settle(conn, r, plan)

	d.aliceSees([2]string{handbook, ""}, [2]string{area, ""})
	all := func(kind string) []string {
		return []string{event(guide, kind, ""), event(draft, kind, ""), event(plan, kind, "")}
	}
	r.wantOnly(conn, other, all("archived"), all("archived")...)
	d.ahead.Add(int64(24 * time.Hour))

	// A replica that starts now has never seen these pages.
	second, _ := upstream(t, serve(t, d.cfg, builtFrontend), hookToken)
	d.settle(second, r, handbook)
	d.aliceSees(tree...)
	r.wantOnly(second, other, all("restored"), all("restored")...)
	r.wantOnly(second, other, all("content"), all("content")...)

	d.aliceSees([2]string{handbook, ""}, [2]string{area, ""})
	r.wantOnly(second, other, all("archived"), all("archived")...)
	d.ahead.Add(int64(24 * time.Hour))
	d.settle(conn, r, handbook)
	third, _ := upstream(t, serve(t, d.cfg, builtFrontend), hookToken)
	d.settle(third, r, handbook)
	r.wantOnly(third, other, all("purged"), all("purged")...)
	r.wantOnly(third, other, all("purged")) // forgotten
	if n := d.saved("page_id", guide); n != 0 {
		t.Errorf("%d rows left of a purged page", n)
	}
}

func TestAPageArchivedAgainAtOnceStaysKnown(t *testing.T) {
	t.Parallel()
	d, _, r, other, _, conn := startSubtree(t)
	d.aliceSees([2]string{handbook, ""}, [2]string{area, ""})
	r.wantOnly(conn, other, []string{event(guide, "archived", "")}, event(guide, "archived", ""))
	d.ahead.Add(int64(time.Hour / 2))
	d.settle(conn, r, handbook)
	// When these arrive, Knot does not list the page any more.
	r.wantOnly(conn, other, []string{event(guide, "restored", ""), event(guide, "archived", "2")}, event(guide, "archived", "2"))
	r.wantOnly(conn, other, []string{event(guide, "purged", "")}, event(guide, "purged", ""))
}

func TestLostPagesAreNotRemembered(t *testing.T) {
	t.Parallel()
	d, _, r, other, _, conn := startSubtree(t)
	gone := []string{event(guide, "moved", ""), event(guide, "archived", ""), event(guide, "restored", ""), event(guide, "purged", "")}

	// Access to the guide ends without any event, and it is archived later.
	d.aliceSees([2]string{handbook, ""}, [2]string{area, ""})
	d.ahead.Add(int64(6 * time.Minute))
	d.wantStops(conn, r, guide, handbook)
	d.ahead.Add(int64(2 * time.Minute))
	r.wantOnly(conn, other, gone)
}

func TestRememberedPagesNeedAWorkingKey(t *testing.T) {
	t.Parallel()
	d, alice, bob, docs := startForwarding(t)
	bob.join(alice, docs)
	d.aliceSees(tree...)
	r, other := newReceiver(t), newReceiver(t)
	sink := "/tenants/" + docs.ID + "/sinks/" + alice.follow(docs, r.url, "")
	alice.call(200, "PATCH", sink+"/subscriptions", set(handbook, true))
	d.knot.Show(bobKey, testknot.Page{ID: area, Title: "Area"})
	otherSink := "/tenants/" + docs.ID + "/sinks/" + bob.follow(docs, other.url, "", area)
	bob.call(200, "PATCH", otherSink+"/subscriptions", set(area, false))
	conn, _ := upstream(t, d.url, hookToken)
	d.settle(conn, r, guide)
	d.settle(conn, other, area)
	d.aliceSees([2]string{handbook, ""}, [2]string{area, ""})
	archived := []string{event(guide, "archived", ""), event(draft, "archived", "")}
	r.wantOnly(conn, other, archived, archived...)
	if n := d.saved("page_id", draft); n != 1 {
		t.Errorf("%d rows of an archived page, want 1", n)
	}

	d.knot.Revoke(aliceKey)
	d.ahead.Add(int64(6 * time.Minute))
	r.wantSilence(conn, handbook)
	r.wantOnly(conn, other, []string{event(guide, "purged", "")})

	alice.call(204, "DELETE", "/knot-key", "")
	if n := d.saved("page_id", draft); n != 0 {
		t.Errorf("%d rows left of a deleted key", n)
	}
}

func TestPagesNobodyFollowsAreForgotten(t *testing.T) {
	t.Parallel()
	d, alice, r, _, sink, conn := startSubtree(t)
	rows := func() int { return d.saved("root_id", handbook) }
	if n := rows(); n != 3 {
		t.Errorf("%d rows, want one for each page in the subtree", n)
	}
	alice.call(200, "PATCH", sink+"/subscriptions", remove(handbook))
	r.wantSilence(conn, handbook)
	d.ahead.Add(int64(6 * time.Minute))
	eventually(t, func() string {
		if rows() != 0 {
			return "pages are kept that nobody follows"
		}
		return ""
	})
}

// Not parallel, because other tests would slow down what it measures.
func TestLargeTreesAreSavedQuickly(t *testing.T) {
	d, alice, _, docs := startForwarding(t)
	pages := [][2]string{{handbook, ""}, {area, ""}}
	id := func(i int) string { return fmt.Sprintf("20000000-0000-4000-8000-%012d", i) }
	for i := range 20_000 {
		parent := handbook
		if i >= 10 {
			parent = id(i / 10)
		}
		pages = append(pages, [2]string{id(i), parent})
	}
	r := newReceiver(t)
	sink := "/tenants/" + docs.ID + "/sinks/" + alice.follow(docs, r.url, "")
	conn, _ := upstream(t, d.url, hookToken)
	alice.call(200, "PATCH", sink+"/subscriptions", set(handbook, true))
	d.settle(conn, r, guide)
	d.aliceSees(pages...)
	// After some saves, Postgres may reuse a plan that expects few pages. Without
	// statistics, it is the worst one.
	db, err := pgx.Connect(t.Context(), d.dbURL)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close(context.Background()) }()
	for _, sql := range []string{"ALTER TABLE followed_pages SET (autovacuum_enabled = off)", "SELECT set_config('demux.forwarder', 'on', false)"} {
		if _, err := db.Exec(t.Context(), sql); err != nil {
			t.Fatal(err)
		}
	}
	for range 8 {
		d.ahead.Add(int64(6 * time.Minute))
		due := d.idp.Now()
		eventually(t, func() string {
			var saved bool
			if err := db.QueryRow(t.Context(), "SELECT asked_at >= $1 FROM page_lists WHERE user_id = $2", due, alice.User.ID).Scan(&saved); err != nil {
				return err.Error()
			}
			if !saved {
				return "the pages are not saved in time"
			}
			return ""
		})
	}
	d.settle(conn, r, id(19_999))
	began := time.Now()
	send(t, conn, event(handbook, "created", ""))
	r.want(event(handbook, "created", ""))
	took := time.Since(began)
	t.Logf("a refresh took %v", took)
	if took > 4*time.Second {
		t.Errorf("a refresh took %v, which is more than events wait", took)
	}
}

func TestPagesRestoredOutOfSightAreForgotten(t *testing.T) {
	t.Parallel()
	d, _, r, other, _, conn := startSubtree(t)
	d.aliceSees([2]string{handbook, ""}, [2]string{area, ""})
	r.wantOnly(conn, other, []string{event(guide, "archived", "")}, event(guide, "archived", ""))
	// It comes back where alice cannot see it.
	r.wantOnly(conn, other, []string{event(guide, "restored", "")})
	d.ahead.Add(int64(2 * time.Minute))
	r.wantOnly(conn, other, []string{event(guide, "archived", ""), event(guide, "purged", "")})
}
