package app_test

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/cypherfox/knot-demux/internal/app"
	"github.com/cypherfox/knot-demux/internal/testidp"
)

type auditLog struct {
	Entries []struct {
		ID      int64
		At      time.Time
		User    string
		Token   string `json:"api_token"`
		Action  string
		Object  string
		OldName string `json:"old_name"`
		Changed []string
		Page    *struct {
			ID    string `json:"page_id"`
			Title *string
		}
		Subtree *bool
		Role    string
	}
	More   bool
	Titles string
}

func (p *person) auditLog(tn tenant, query string) auditLog {
	p.d.t.Helper()
	return decode[auditLog](p.d.t, p.call(200, "GET", "/tenants/"+tn.ID+"/audit-log"+query, ""))
}

// lines describes the entries, the oldest first.
func (l auditLog) lines() (out []string) {
	for _, e := range l.Entries {
		line := e.User
		if e.Token != "" {
			line += " by " + e.Token
		}
		line += ": " + e.Action
		for _, part := range []string{e.Object, e.Role} {
			if part != "" {
				line += " " + part
			}
		}
		if e.OldName != "" {
			line += " was " + e.OldName
		}
		if len(e.Changed) > 0 {
			line += " " + strings.Join(e.Changed, "+")
		}
		if e.Page != nil {
			name := e.Page.ID
			if e.Page.Title != nil {
				name = *e.Page.Title
			}
			line += " / " + name
		}
		if e.Subtree != nil {
			line += fmt.Sprintf(" subtree=%t", *e.Subtree)
		}
		out = append(out, line)
	}
	slices.Reverse(out)
	return out
}

func (l auditLog) want(t *testing.T, want ...string) {
	t.Helper()
	if got := l.lines(); !slices.Equal(got, want) {
		t.Errorf("audit log:\n  %s\nwant:\n  %s", strings.Join(got, "\n  "), strings.Join(want, "\n  "))
	}
}

func TestTheAuditLogTellsWhoChangedWhat(t *testing.T) {
	t.Parallel()
	d, alice, bob, docs := startForwarding(t)
	at := "/tenants/" + docs.ID
	bob.join(alice, docs)
	carol := d.logInAs("carol")
	gone := alice.invite(docs, "dave@example.com")
	alice.call(204, "DELETE", at+"/invitations/"+gone.ID, "")
	no := alice.invite(docs, "carol@example.com")
	carol.call(204, "DELETE", "/invitations/"+no.ID, "")
	alice.call(200, "PATCH", bob.in(docs), `{"role": "admin"}`)
	alice.call(200, "PATCH", bob.in(docs), `{"role": "admin"}`) // changes nothing

	s := alice.addSink(docs, `{"name": "search", "type": "knot-websocket", "url": "wss://hooks.example.com/one", "token": "s3cret-1"}`)
	sink := at + "/sinks/" + s.ID
	bob.call(200, "PATCH", sink, `{"name": "index", "url": "wss://hooks.example.com/two", "token": "s3cret-2"}`)
	bob.call(200, "PATCH", sink, `{"name": "index", "url": "wss://hooks.example.com/two"}`) // changes nothing
	alice.call(200, "PATCH", sink+"/subscriptions", set(area, false))
	alice.call(200, "PATCH", sink+"/subscriptions", set(handbook, false))
	alice.call(200, "PATCH", sink+"/subscriptions", set(handbook, true))
	alice.call(200, "PATCH", sink+"/subscriptions", set(handbook, true)) // changes nothing
	bob.call(200, "PATCH", sink+"/subscriptions", set(handbook, true))
	bob.call(200, "PATCH", sink+"/subscriptions", remove(handbook))
	bob.call(200, "PATCH", sink+"/subscriptions", remove(handbook)) // changes nothing

	ci := alice.createToken(docs, "CI")
	d.wantScript(204, ci.Token, "DELETE", "/tenants/"+docs.ID+"/sinks/"+s.ID, "")
	bob.call(204, "DELETE", at+"/tokens/"+ci.ID, "")
	alice.call(204, "DELETE", bob.in(docs), "")
	bob.join(alice, docs)
	bob.call(204, "DELETE", bob.in(docs), "")

	want := []string{
		"alice: tenant_created docs",
		"alice: member_invited bob@example.com",
		"bob: member_joined",
		"alice: member_invited dave@example.com",
		"alice: invitation_withdrawn dave@example.com",
		"alice: member_invited carol@example.com",
		"carol: invitation_declined carol@example.com",
		"alice: role_changed bob admin",
		"alice: sink_created search",
		"bob: sink_changed index was search name+url+token",
		"alice: page_followed index / Secret area subtree=false",
		"alice: page_followed index / Handbook subtree=false",
		"alice: page_changed index / Handbook subtree=true",
		"bob: page_taken_over index / Handbook subtree=true",
		"bob: page_removed index / Handbook",
		"alice: token_created CI",
		"alice by CI: sink_deleted index",
		"bob: token_revoked CI",
		"alice: member_removed bob",
		"alice: member_invited bob@example.com",
		"bob: member_joined",
		"bob: member_left",
	}
	log := alice.auditLog(docs, "")
	log.want(t, want...)
	if log.Titles != "shown" || log.More || time.Since(log.Entries[0].At).Abs() > time.Minute {
		t.Errorf("titles %q, more %t, last entry at %s", log.Titles, log.More, log.Entries[0].At)
	}

	// No secrets, and no URLs, as they can contain some.
	raw, err := json.Marshal(d.auditRows())
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{"s3cret", "hooks.example", ci.Token, "Handbook", "Secret area"} {
		if strings.Contains(string(raw), secret) {
			t.Errorf("the stored log contains %q", secret)
		}
	}
}

// auditRows returns the whole stored log as text.
func (d *demux) auditRows() (rows []string) {
	d.t.Helper()
	conn, err := pgx.Connect(d.t.Context(), d.dbURL)
	if err != nil {
		d.t.Fatal(err)
	}
	defer func() { _ = conn.Close(context.Background()) }()
	if _, err := conn.Exec(d.t.Context(), "SELECT set_config('demux.forwarder', 'on', false)"); err != nil {
		d.t.Fatal(err)
	}
	found, err := conn.Query(d.t.Context(), "SELECT audit_log::text FROM audit_log")
	if err != nil {
		d.t.Fatal(err)
	}
	rows, err = pgx.CollectRows(found, pgx.RowTo[string])
	if err != nil {
		d.t.Fatal(err)
	}
	return rows
}

func TestTheAuditLogIsForAdminsAndHidesTitles(t *testing.T) {
	t.Parallel()
	d, alice, bob, docs := startForwarding(t)
	bob.join(alice, docs)
	sink := alice.addSink(docs, `{"name": "s", "type": "knot-websocket", "url": "wss://hooks.example.com"}`)
	alice.call(200, "PATCH", "/tenants/"+docs.ID+"/sinks/"+sink.ID+"/subscriptions", set(area, false))
	bob.call(403, "GET", "/tenants/"+docs.ID+"/audit-log", "")

	alice.call(200, "PATCH", bob.in(docs), `{"role": "admin"}`)
	last := func(p *person) (string, string) {
		log := p.auditLog(docs, "")
		lines := log.lines()
		return log.Titles, lines[len(lines)-2]
	}
	if titles, line := last(bob); titles != "shown" || line != "alice: page_followed s / "+area+" subtree=false" {
		t.Errorf("bob, who cannot see the page, sees %q with titles %q", line, titles)
	}
	d.knot.Revoke(bobKey)
	if titles, _ := last(bob); titles != "key_rejected" {
		t.Errorf("titles = %q with a rejected key", titles)
	}
	d.knot.SetDown(true)
	if titles, line := last(alice); titles != "unavailable" || !strings.Contains(line, area) {
		t.Errorf("alice sees %q with titles %q while Knot is down", line, titles)
	}
}

func TestTheAuditLogIsReadInParts(t *testing.T) {
	t.Parallel()
	d := startWithLogin(t, nil)
	alice := d.logInAs("alice")
	docs := alice.createTenant("docs")
	for i := range 104 {
		alice.invite(docs, fmt.Sprintf("user%d@example.com", i))
	}
	first := alice.auditLog(docs, "")
	if len(first.Entries) != 100 || !first.More || first.Entries[0].Object != "user103@example.com" {
		t.Fatalf("%d entries, more %t, first about %q", len(first.Entries), first.More, first.Entries[0].Object)
	}
	rest := alice.auditLog(docs, fmt.Sprintf("?before=%d", first.Entries[99].ID))
	if rest.More || rest.Titles != "shown" {
		t.Errorf("more %t, titles %q at the end", rest.More, rest.Titles)
	}
	rest.want(t, "alice: tenant_created docs", "alice: member_invited user0@example.com", "alice: member_invited user1@example.com",
		"alice: member_invited user2@example.com", "alice: member_invited user3@example.com")
}

func TestTheAuditLogIsKeptFor90Days(t *testing.T) {
	t.Parallel()
	d := startWithLogin(t, nil)
	docs := d.logInAs("alice").createTenant("docs")
	d.ahead.Store(int64(89 * 24 * time.Hour))
	alice := d.logInAs("alice")
	alice.auditLog(docs, "").want(t, "alice: tenant_created docs")
	alice.invite(docs, "bob@example.com")
	d.ahead.Store(int64(90*24*time.Hour + time.Minute))
	alice = d.logInAs("alice")
	alice.auditLog(docs, "").want(t, "alice: member_invited bob@example.com")
	// Entries are not only hidden. Every replica removes them when it starts.
	serve(t, d.cfg, builtFrontend)
	eventually(t, func() string {
		if rows := d.auditRows(); len(rows) != 1 || !strings.Contains(rows[0], "bob@example.com") {
			return fmt.Sprintf("stored: %q", rows)
		}
		return ""
	})
}

func TestTokensThatARefusedLoginRevokesAreInTheAuditLog(t *testing.T) {
	t.Parallel()
	d := startWithLogin(t, func(c *app.Config) {
		c.OIDC.RequiredClaim, c.OIDC.RequiredValue = "groups", "demux"
	})
	claims := func(name string) map[string]any {
		return map[string]any{"name": name, "email": name + "@example.com", "email_verified": true, "groups": "demux"}
	}
	alice, bob := d.logInWith("alice", claims("alice")), d.logInWith("bob", claims("bob"))
	docs := alice.createTenant("docs")
	bob.join(alice, docs)
	bob.createToken(docs, "CI")
	d.idp.Set(func(o *testidp.Options) { o.User = testidp.User{Subject: "bob"} })
	bob.wantLogIn("/?error=not_allowed")
	lines := alice.auditLog(docs, "").lines()
	if got := lines[len(lines)-1]; got != "bob: token_revoked_at_login CI" {
		t.Errorf("last entry = %q", got)
	}
}

func TestTheDatabaseProtectsTheAuditLog(t *testing.T) {
	t.Parallel()
	d := startWithLogin(t, nil)
	alice, bob, mallory := d.logInAs("alice"), d.logInAs("bob"), d.logInAs("mallory")
	docs := alice.createTenant("docs")
	bob.join(alice, docs)
	mallory.createTenant("own")

	conn, err := pgx.Connect(t.Context(), d.dbURL)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close(context.Background()) }()
	as := func(p *person, query string) (int64, error) {
		tx, err := conn.Begin(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = tx.Rollback(t.Context()) }()
		if _, err := tx.Exec(t.Context(), `SELECT set_config('demux.user_id', $1, true), set_config('demux.tenant_ids', $2, true)`,
			p.User.ID, "{"+p.tenants()[0].ID+"}"); err != nil {
			t.Fatal(err)
		}
		tag, err := tx.Exec(t.Context(), query)
		return tag.RowsAffected(), err
	}
	for _, c := range []struct {
		who   *person
		query string
		want  int64
	}{
		{alice, "SELECT * FROM audit_log", 3},
		{bob, "SELECT * FROM audit_log", 0}, // not an admin
		{mallory, "SELECT * FROM audit_log", 1},
		{alice, "DELETE FROM audit_log", 0},
		{alice, "UPDATE audit_log SET action = 'x'", 0},
	} {
		if n, err := as(c.who, c.query); err != nil || n != c.want {
			t.Errorf("%s: %s reached %d rows, want %d (%v)", c.who.User.Name, c.query, n, c.want, err)
		}
	}
	insert := "INSERT INTO audit_log (tenant_id, at, user_id, action) VALUES ('" + docs.ID + "', now(), '%s', 'x')"
	if _, err := as(bob, fmt.Sprintf(insert, bob.User.ID)); err != nil {
		t.Errorf("bob cannot record what he did: %v", err)
	}
	for who, query := range map[*person]string{bob: fmt.Sprintf(insert, alice.User.ID), mallory: fmt.Sprintf(insert, mallory.User.ID)} {
		if _, err := as(who, query); err == nil || !strings.Contains(err.Error(), "row-level security") {
			t.Errorf("%s can forge an entry: %v", who.User.Name, err)
		}
	}
}
