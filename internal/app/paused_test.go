package app_test

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

// startPausing has bob as an admin next to alice. Her sink follows the area, and
// the handbook with its subpages.
func startPausing(t *testing.T) (d *demux, alice, bob *person, r *wsReceiver, docs tenant, sink string) {
	t.Helper()
	d, alice, bob, docs = startForwarding(t)
	bob.join(alice, docs)
	alice.call(200, "PATCH", "/tenants/"+docs.ID+"/members/"+bob.User.ID, `{"role": "admin"}`)
	r = newReceiver(t)
	sink = "/tenants/" + docs.ID + "/sinks/" + alice.follow(docs, r.url, "")
	alice.call(200, "PATCH", sink+"/subscriptions", set(area, false))
	alice.call(200, "PATCH", sink+"/subscriptions", set(handbook, true))
	return d, alice, bob, r, docs, sink
}

// wantPaused waits until the subscriptions to the area and the handbook are
// paused for these reasons, and checks that the sink shows how many are.
func (p *person) wantPaused(sink, areaReason, handbookReason string) {
	p.d.t.Helper()
	eventually(p.d.t, func() string {
		got := map[string]string{}
		for _, s := range decode[subscriptions](p.d.t, p.call(200, "GET", sink+"/subscriptions", "")).Subscriptions {
			got[s.PageID] = s.Paused
		}
		if got[area] != areaReason || got[handbook] != handbookReason || len(got) != 2 {
			return fmt.Sprintf("%s sees %v, want area %q and handbook %q", p.User.Name, got, areaReason, handbookReason)
		}
		want := 0
		for _, reason := range got {
			if reason != "" {
				want++
			}
		}
		if n := decode[struct {
			Paused int `json:"paused_pages"`
		}](p.d.t, p.call(200, "GET", sink, "")).Paused; n != want {
			return fmt.Sprintf("the sink shows %d paused pages, want %d", n, want)
		}
		return ""
	})
}

func TestSubscriptionsPauseAndResume(t *testing.T) {
	t.Parallel()
	d, alice, bob, r, docs, sink := startPausing(t)
	// At once, without waiting for the forwarder.
	if got := decode[subscriptions](t, bob.call(200, "GET", sink+"/subscriptions", "")); got.Subscriptions[0].Paused != "" {
		t.Errorf("paused from the start: %+v", got)
	}
	conn, _ := upstream(t, d.url, hookToken)
	d.settle(conn, r, guide)
	bob.wantPaused(sink, "", "")

	d.aliceSees([2]string{handbook, ""}, [2]string{guide, handbook})
	if got := decode[subscriptions](t, alice.call(200, "GET", sink+"/subscriptions", "")); got.Subscriptions[0].Paused != "page_not_visible" {
		t.Errorf("alice does not see at once that her access is gone: %+v", got)
	}
	d.ahead.Add(int64(6 * time.Minute))
	bob.wantPaused(sink, "page_not_visible", "")
	// The reason outlasts the removal of old pages, which soon follows.
	d.ahead.Add(int64(6 * time.Minute))
	time.Sleep(time.Second)
	bob.wantPaused(sink, "page_not_visible", "")
	d.showPages()
	d.ahead.Add(int64(6 * time.Minute))
	bob.wantPaused(sink, "", "")
	d.settle(conn, r, area)

	d.knot.Revoke(aliceKey)
	d.ahead.Add(int64(6 * time.Minute))
	bob.wantPaused(sink, "key_rejected", "key_rejected")
	alice.wantPaused(sink, "key_rejected", "key_rejected")
	r.wantSilence(conn, guide)
	const newKey = "knot_alice-new-key-0123456789"
	d.knot.Show(newKey, d.knot.Seen(bobKey)...) // not the area
	alice.useKey(newKey)
	bob.wantPaused(sink, "page_not_visible", "")
	d.settle(conn, r, guide)

	alice.call(204, "DELETE", "/knot-key", "")
	bob.wantPaused(sink, "no_key", "no_key")
	alice.wantPaused(sink, "no_key", "no_key")
	// The new key has never shown the area, and demux notices that too.
	alice.useKey(newKey)
	bob.wantPaused(sink, "page_not_visible", "")
	d.settle(conn, r, guide)

	alice.call(204, "DELETE", "/tenants/"+docs.ID+"/members/"+alice.User.ID, "")
	bob.wantPaused(sink, "left_tenant", "left_tenant")
	r.wantSilence(conn, guide)
}

func TestTakingOverASubscription(t *testing.T) {
	t.Parallel()
	d, alice, bob, r, docs, sink := startPausing(t)
	conn, _ := upstream(t, d.url, hookToken)
	d.settle(conn, r, guide)
	alice.call(204, "DELETE", "/tenants/"+docs.ID+"/members/"+alice.User.ID, "")
	r.wantSilence(conn, guide)
	bob.wantPaused(sink, "left_tenant", "left_tenant")

	bob.call(400, "PATCH", sink+"/subscriptions", set(area, false)) // he cannot see it
	bob.call(200, "PATCH", sink+"/subscriptions", set(handbook, true))
	bob.wantPaused(sink, "left_tenant", "")
	bob.wantSubscriptions(sink+"/subscriptions", "shown, "+area+" alone alice, Handbook subtree bob")
	d.settle(conn, r, guide)
}

func TestAShortOutagePausesNothing(t *testing.T) {
	t.Parallel()
	d, alice, bob, r, _, sink := startPausing(t)
	conn, _ := upstream(t, d.url, hookToken)
	d.settle(conn, r, guide)
	d.knot.SetDown(true)
	d.ahead.Add(int64(50 * time.Minute))
	time.Sleep(time.Second) // demux asks Knot again and fails
	alice.wantPaused(sink, "", "")
	bob.wantPaused(sink, "", "")
	d.settle(conn, r, guide)
	d.ahead.Add(int64(11 * time.Minute))
	alice.wantPaused(sink, "knot_unavailable", "knot_unavailable")
	bob.wantPaused(sink, "knot_unavailable", "knot_unavailable")
	r.wantSilence(conn, guide)
	d.knot.SetDown(false)
	d.ahead.Add(int64(time.Minute))
	bob.wantPaused(sink, "", "")
	d.settle(conn, r, guide)
}

func TestArchivedPagesPauseTheirSubscriptions(t *testing.T) {
	t.Parallel()
	d, alice, bob, r, _, sink := startPausing(t)
	conn, _ := upstream(t, d.url, hookToken)
	d.settle(conn, r, area)
	d.aliceSees([2]string{handbook, ""}, [2]string{guide, handbook})
	send(t, conn, event(area, "archived", ""))
	d.ahead.Add(int64(6 * time.Minute))
	bob.wantPaused(sink, "page_archived", "")
	alice.wantPaused(sink, "page_archived", "")
	d.showPages()
	send(t, conn, event(area, "restored", ""))
	bob.wantPaused(sink, "", "")

	d.aliceSees([2]string{handbook, ""}, [2]string{guide, handbook})
	send(t, conn, event(area, "archived", ""))
	d.ahead.Add(int64(6 * time.Minute))
	bob.wantPaused(sink, "page_archived", "")
	d.wantStops(conn, r, area, guide) // demux has asked Knot again
	send(t, conn, event(area, "purged", ""), event(area, "purged", "again"), event(guide, "content", ""))
	r.want(event(area, "purged", ""), event(guide, "content", ""))
	bob.wantPaused(sink, "page_not_visible", "")
	d.ahead.Add(int64(6 * time.Minute))
	d.settle(conn, r, guide)
	bob.wantPaused(sink, "page_not_visible", "")
}

func TestExpiringKeysCauseAWarning(t *testing.T) {
	t.Parallel()
	d := startWithLogin(t, nil)
	d.showPages()
	alice := d.logInAs("alice")
	day := time.Now().UTC().AddDate(0, 0, 15).Format(time.DateOnly)
	warning := func(want string) {
		t.Helper()
		got := alice.call(200, "GET", "/knot-key", "")
		if want == "" && strings.Contains(got, "expiry_warning") || want != "" && !strings.Contains(got, `"expiry_warning":"`+want+`"`) {
			t.Errorf("key = %s, want warning %q", got, want)
		}
	}
	if got := alice.call(200, "PUT", "/knot-key", `{"key": "`+aliceKey+`", "expires_on": "`+day+`"}`); strings.Contains(got, "warning") {
		t.Errorf("key = %s", got)
	}
	warning("")
	pass := func(days int) {
		d.ahead.Add(int64(days) * int64(24*time.Hour))
		alice = d.logInAs("alice") // the session has ended
	}
	pass(1)
	warning("soon")
	pass(14)
	warning("soon") // it expires in the course of this day, or after it
	pass(1)
	warning("expired")
	// The date can be wrong, so the key is used as long as Knot accepts it.
	alice.call(200, "GET", "/pages", "")
	alice.useKey(aliceKey)
	warning("")
}

// What demux knows about the access of colleagues is protected like other data
// of a tenant, and limited to the followed pages themselves.
func TestTheStateOfSubscriptionsStaysInTheTenant(t *testing.T) {
	t.Parallel()
	d, _, bob, r, docs, _ := startPausing(t)
	conn, _ := upstream(t, d.url, hookToken)
	d.settle(conn, r, guide)
	db, err := pgx.Connect(t.Context(), d.dbURL)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close(context.Background()) }()
	for tenants, want := range map[string][2]int{"{" + docs.ID + "}": {1, 2}, "{}": {0, 0}} {
		var lists, pages int
		if _, err := db.Exec(t.Context(), "SELECT set_config('demux.user_id', $1, false), set_config('demux.tenant_ids', $2, false)", bob.User.ID, tenants); err != nil {
			t.Fatal(err)
		}
		// Bob's own list does not count here.
		if err := db.QueryRow(t.Context(), "SELECT (SELECT count(*) FROM page_lists WHERE user_id <> $1), (SELECT count(*) FROM followed_pages)", bob.User.ID).Scan(&lists, &pages); err != nil {
			t.Fatal(err)
		}
		if got := [2]int{lists, pages}; got != want {
			t.Errorf("tenants %s: %v lists and pages visible, want %v", tenants, got, want)
		}
		if tag, err := db.Exec(t.Context(), "DELETE FROM followed_pages"); err != nil || tag.RowsAffected() != 0 {
			t.Errorf("a member can delete %d rows, %v", tag.RowsAffected(), err)
		}
	}
}
