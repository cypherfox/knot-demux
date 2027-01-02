package app_test

import (
	"context"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
)

// access describes what an admin learns as "name state: pages".
func (p *person) access(tn tenant) string {
	p.d.t.Helper()
	got := decode[struct {
		Titles  string
		Members []struct {
			Name, State string
			Hidden      []struct {
				ID    string `json:"page_id"`
				Title *string
			} `json:"hidden_pages"`
		}
	}](p.d.t, p.call(200, "GET", "/tenants/"+tn.ID+"/access", ""))
	out := []string{got.Titles}
	for _, m := range got.Members {
		line := m.Name + " " + m.State
		for _, page := range m.Hidden {
			if page.Title != nil {
				line += " " + *page.Title
			} else {
				line += " " + page.ID
			}
		}
		out = append(out, line)
	}
	return strings.Join(out, ", ")
}

func TestAdminsSeeWhichMembersCannotSeeFollowedPages(t *testing.T) {
	t.Parallel()
	d, alice, bob, docs := startForwarding(t)
	carol, dave := d.logInAs("carol"), d.logInAs("dave")
	for _, p := range []*person{bob, carol, dave} {
		p.join(alice, docs)
	}
	const daveKey = "knot_dave-key-0123456789"
	d.knot.Show(daveKey)
	dave.useKey(daveKey)
	d.knot.Revoke(daveKey)
	if got := alice.access(docs); got != "shown" {
		t.Errorf("access = %s although no pages are followed", got)
	}
	for _, name := range []string{"one", "two"} {
		sink := alice.addSink(docs, `{"name": "`+name+`", "type": "knot-websocket", "url": "wss://hooks.example.com"}`)
		path := "/tenants/" + docs.ID + "/sinks/" + sink.ID + "/subscriptions"
		alice.call(200, "PATCH", path, set(area, true))
		alice.call(200, "PATCH", path, set(handbook, true))
	}
	// Only the followed page counts. That bob sees the plan below it does not.
	if got, want := alice.access(docs), "shown, alice checked, bob checked Secret area, carol no_key, dave key_rejected"; got != want {
		t.Errorf("access = %s, want %s", got, want)
	}
	bob.call(403, "GET", "/tenants/"+docs.ID+"/access", "")
	alice.call(200, "PATCH", bob.in(docs), `{"role": "admin"}`)
	if got, want := bob.access(docs), "shown, alice checked, bob checked "+area+", carol no_key, dave key_rejected"; got != want {
		t.Errorf("bob sees %s, want %s", got, want)
	}
	alice.call(200, "PATCH", carol.in(docs), `{"role": "admin"}`)
	if got, want := carol.access(docs), "no_key, alice checked, bob checked "+area+", carol no_key, dave key_rejected"; got != want {
		t.Errorf("carol sees %s, want %s", got, want)
	}
	d.knot.SetDown(true)
	if got, want := alice.access(docs), "unavailable, alice unavailable, bob unavailable, carol no_key, dave unavailable"; got != want {
		t.Errorf("while Knot is down: %s, want %s", got, want)
	}
}

func TestArchivedPagesAreNotReportedAsHidden(t *testing.T) {
	t.Parallel()
	d, alice, bob, r, docs, _ := startPausing(t)
	conn, _ := upstream(t, d.url, hookToken)
	d.settle(conn, r, guide)
	if got, want := alice.access(docs), "shown, alice checked, bob checked Secret area"; got != want {
		t.Errorf("access = %s, want %s", got, want)
	}
	d.aliceSees([2]string{handbook, ""}, [2]string{guide, handbook})
	send(t, conn, event(area, "archived", ""))
	eventually(t, func() string {
		if got, want := bob.access(docs), "shown, alice checked, bob checked"; got != want {
			return "access = " + got + ", want " + want
		}
		return ""
	})
}

func TestTheDatabaseProtectsTheKeysOfMembers(t *testing.T) {
	t.Parallel()
	d, alice, bob, docs := startForwarding(t)
	bob.join(alice, docs)
	mallory := d.logInAs("mallory")
	mallory.useKey(aliceKey)
	own := mallory.createTenant("own")
	conn, err := pgx.Connect(t.Context(), d.dbURL)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close(context.Background()) }()
	for _, c := range []struct {
		name   string
		who    *person
		in     tenant
		checks string
		want   int64
	}{
		{"an admin who checks", alice, docs, docs.ID, 2},
		{"an admin who does not check", alice, docs, "", 1},
		{"a member", bob, docs, docs.ID, 1},
		{"the admin of another tenant", mallory, own, docs.ID, 1},
	} {
		tx, err := conn.Begin(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if _, err := tx.Exec(t.Context(), `SELECT set_config('demux.user_id', $1, true), set_config('demux.tenant_ids', $2, true),
			set_config('demux.access_check', $3, true)`, c.who.User.ID, "{"+c.in.ID+"}", c.checks); err != nil {
			t.Fatal(err)
		}
		tag, err := tx.Exec(t.Context(), "SELECT * FROM knot_keys")
		if err != nil || tag.RowsAffected() != c.want {
			t.Errorf("%s reads %d keys, want %d (%v)", c.name, tag.RowsAffected(), c.want, err)
		}
		_ = tx.Rollback(t.Context())
	}
}
