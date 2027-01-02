package app_test

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/cypherfox/knot-demux/internal/app"
	"github.com/cypherfox/knot-demux/internal/testknot"
)

// Pages in Knot. The plan lies below the secret area, which only alice sees.
const (
	handbook = "10000000-0000-4000-8000-000000000001"
	guide    = "10000000-0000-4000-8000-000000000002"
	area     = "10000000-0000-4000-8000-000000000003"
	plan     = "10000000-0000-4000-8000-000000000004"
)

const aliceKey, bobKey = "knot_alice-key-0123456789", "knot_bob-key-0123456789"

func ptr(s string) *string { return &s }

// showPages gives alice and bob their views of Knot.
func (d *demux) showPages() {
	common := []testknot.Page{{ID: handbook, Title: "Handbook", Icon: ptr("📘")}, {ID: guide, ParentID: ptr(handbook), Title: "Guide"}}
	d.knot.Show(aliceKey, append(common[:2:2], testknot.Page{ID: area, Title: "Secret area"},
		testknot.Page{ID: plan, ParentID: ptr(area), Title: "Secret plan"})...)
	d.knot.Show(bobKey, append(common[:2:2], testknot.Page{ID: plan, ParentHidden: true, Title: "Secret plan"})...)
}

func (p *person) useKey(key string) {
	p.d.t.Helper()
	p.call(200, "PUT", "/knot-key", fmt.Sprintf(`{"key": %q, "never_expires": true}`, key))
}

type subscriptions struct {
	Titles        string
	Subscriptions []struct {
		PageID  string `json:"page_id"`
		Subtree bool
		AddedBy string `json:"added_by"`
		Title   *string
		Icon    *string
		Paused  string
	}
}

// String lists "title or ID, scope, member" per subscription.
func (s subscriptions) String() string {
	out := []string{s.Titles}
	for _, x := range s.Subscriptions {
		name, scope := x.PageID, "alone"
		if x.Title != nil {
			name = *x.Title
		}
		if x.Subtree {
			scope = "subtree"
		}
		out = append(out, name+" "+scope+" "+x.AddedBy)
	}
	return strings.Join(out, ", ")
}

func (p *person) wantSubscriptions(path, want string) {
	p.d.t.Helper()
	if got := decode[subscriptions](p.d.t, p.call(200, "GET", path, "")).String(); got != want {
		p.d.t.Errorf("%s sees %q, want %q", p.User.Name, got, want)
	}
}

func set(page string, subtree bool) string {
	return fmt.Sprintf(`{"set": [{"page_id": %q, "subtree": %t}]}`, page, subtree)
}

func remove(page string) string { return fmt.Sprintf(`{"remove": [%q]}`, page) }

// team is alice and bob in one tenant with one sink, both with a key.
func team(t *testing.T, change func(*app.Config)) (d *demux, alice, bob *person, path string) {
	t.Helper()
	d = startWithLogin(t, change)
	d.showPages()
	alice, bob = d.logInAs("alice"), d.logInAs("bob")
	docs := alice.createTenant("docs")
	bob.join(alice, docs)
	alice.useKey(aliceKey)
	bob.useKey(bobKey)
	return d, alice, bob, "/tenants/" + docs.ID + "/sinks/" + alice.addSink(docs, hook).ID + "/subscriptions"
}

func TestAKeyIsStoredEncryptedAndNeverShown(t *testing.T) {
	d := startWithLogin(t, nil)
	d.showPages()
	alice := d.logInAs("alice")
	if got := strings.TrimSpace(alice.call(200, "GET", "/knot-key", "")); got != `{"stored":false}` {
		t.Errorf("key = %s", got)
	}
	day := time.Now().UTC().AddDate(0, 0, 30).Format(time.DateOnly)
	want := `{"expires_on":"` + day + `","stored":true}`
	for _, got := range []string{
		alice.call(200, "PUT", "/knot-key", `{"key": " `+aliceKey+`\n", "expires_on": "`+day+`"}`),
		alice.call(200, "GET", "/knot-key", ""),
	} {
		if strings.TrimSpace(got) != want {
			t.Errorf("key = %s, want %s", got, want)
		}
	}
	if got := strings.TrimSpace(d.logInAs("bob").call(200, "GET", "/knot-key", "")); got != `{"stored":false}` {
		t.Errorf("bob sees %s", got)
	}

	conn, err := pgx.Connect(t.Context(), d.dbURL)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close(context.Background()) }()
	var stored []byte
	if _, err := conn.Exec(t.Context(), "SELECT set_config('demux.user_id', $1, false)", alice.User.ID); err != nil {
		t.Fatal(err)
	}
	if err := conn.QueryRow(t.Context(), "SELECT key FROM knot_keys").Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(stored), "alice-key") {
		t.Error("the key is stored in the clear")
	}
	if _, err := conn.Exec(t.Context(), "SELECT set_config('demux.user_id', '', false)"); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := conn.QueryRow(t.Context(), "SELECT count(*) FROM knot_keys").Scan(&n); err != nil || n != 0 {
		t.Errorf("%d keys visible without a user, %v", n, err)
	}

	alice.call(200, "PUT", "/knot-key", `{"key": "`+bobKey+`", "never_expires": true}`) // replaces
	if got := strings.TrimSpace(alice.call(200, "GET", "/knot-key", "")); got != `{"stored":true}` {
		t.Errorf("key = %s", got)
	}
	alice.call(204, "DELETE", "/knot-key", "")
	alice.call(204, "DELETE", "/knot-key", "")
	alice.call(409, "GET", "/pages", "")
}

func TestKeysAreCheckedBeforeSaving(t *testing.T) {
	d := startWithLogin(t, nil)
	d.showPages()
	alice := d.logInAs("alice")
	today := time.Now().UTC().Format(time.DateOnly)
	yesterday := time.Now().UTC().AddDate(0, 0, -1).Format(time.DateOnly)
	for body, reason := range map[string]string{
		`{"key": "knot_typo-0123456789", "never_expires": true}`:                            "does not accept",
		`{"key": "` + testknot.WithoutReadScope + `", "never_expires": true}`:               "read",
		`{"key": "my password", "never_expires": true}`:                                     "knot_",
		`{"key": "knot_schlüssel", "never_expires": true}`:                                  "knot_",
		`{"key": "` + aliceKey + `"}`:                                                       "expires",
		`{"key": "` + aliceKey + `", "expires_on": "` + yesterday + `"}`:                    "past",
		`{"key": "` + aliceKey + `", "expires_on": "soon"}`:                                 "",
		`{"key": "` + aliceKey + `", "expires_on": "` + today + `", "never_expires": true}`: "expires",
	} {
		if got := alice.call(400, "PUT", "/knot-key", body); !strings.Contains(got, reason) {
			t.Errorf("%s: reason %s, want one with %q", body, got, reason)
		}
	}
	d.knot.SetDown(true)
	alice.call(502, "PUT", "/knot-key", `{"key": "`+aliceKey+`", "never_expires": true}`)
	if got := strings.TrimSpace(alice.call(200, "GET", "/knot-key", "")); got != `{"stored":false}` {
		t.Errorf("key = %s, want none stored", got)
	}
}

func TestPagesAreThoseTheUserCanSee(t *testing.T) {
	d := startWithLogin(t, nil)
	d.showPages()
	bob := d.logInAs("bob")
	bob.call(409, "GET", "/pages", "")
	bob.useKey(bobKey)
	got := strings.TrimSpace(bob.call(200, "GET", "/pages", ""))
	want := `[{"icon":"📘","id":"` + handbook + `","parent_hidden":false,"title":"Handbook"},` +
		`{"id":"` + guide + `","parent_hidden":false,"parent_id":"` + handbook + `","title":"Guide"},` +
		`{"id":"` + plan + `","parent_hidden":true,"title":"Secret plan"}]`
	if got != want {
		t.Errorf("pages = %s\nwant    %s", got, want)
	}
	d.knot.SetDown(true)
	bob.call(502, "GET", "/pages", "")
	d.knot.SetDown(false)
	d.knot.Revoke(bobKey)
	bob.call(409, "GET", "/pages", "")
}

func TestSubscribing(t *testing.T) {
	_, alice, bob, path := team(t, nil)
	alice.wantSubscriptions(path, "shown")
	got := decode[subscriptions](t, alice.call(200, "PATCH", path,
		`{"set": [{"page_id": "`+handbook+`", "subtree": true}, {"page_id": "`+plan+`", "subtree": false}]}`)).String()
	if want := "shown, Handbook subtree alice, Secret plan alone alice"; got != want {
		t.Errorf("answer = %q, want %q", got, want)
	}

	// Whoever changes a subscription answers for it with their own access.
	bob.call(200, "PATCH", path, set(handbook, false))
	alice.wantSubscriptions(path, "shown, Handbook alone bob, Secret plan alone alice")

	// Changes are made together or not at all.
	bob.call(400, "PATCH", path, `{"remove": ["`+handbook+`"], "set": [{"page_id": "`+area+`", "subtree": true}]}`)
	bob.wantSubscriptions(path, "shown, Handbook alone bob, Secret plan alone alice")
	bob.call(200, "PATCH", path, `{"remove": ["`+handbook+`"], "set": [{"page_id": "`+guide+`", "subtree": true}]}`)
	bob.wantSubscriptions(path, "shown, Secret plan alone alice, Guide subtree bob")

	bob.call(400, "PATCH", path, `{"remove": ["`+guide+`"], "set": [{"page_id": "`+guide+`", "subtree": true}]}`)
	bob.call(200, "PATCH", path, `{}`)
}

func TestTitlesStayHiddenFromMembersWhoCannotSeeThePage(t *testing.T) {
	d, alice, bob, path := team(t, nil)
	alice.call(200, "PATCH", path, set(area, true))
	if got := bob.call(200, "GET", path, ""); strings.Contains(got, "Secret") {
		t.Errorf("bob learns the title: %s", got)
	}
	bob.wantSubscriptions(path, "shown, "+area+" subtree alice")

	d.knot.SetDown(true)
	alice.wantSubscriptions(path, "unavailable, "+area+" subtree alice")
	d.knot.SetDown(false)
	d.knot.Revoke(aliceKey)
	alice.wantSubscriptions(path, "key_rejected, "+area+" subtree alice")
	alice.call(204, "DELETE", "/knot-key", "")
	alice.wantSubscriptions(path, "no_key, "+area+" subtree alice")
}

func TestOnlyVisiblePagesCanBeSubscribedTo(t *testing.T) {
	d, alice, bob, path := team(t, nil)
	alice.call(200, "PATCH", path, set(area, false))
	// Not even changing alice's subscription works, as it would use her access.
	bob.call(400, "PATCH", path, set(area, true))
	bob.call(400, "PATCH", path, set("10000000-0000-4000-8000-00000000ffff", true))
	d.knot.SetDown(true)
	bob.call(502, "PATCH", path, set(handbook, true))
	d.knot.SetDown(false)
	d.knot.Revoke(bobKey)
	bob.call(409, "PATCH", path, set(handbook, true))
	alice.wantSubscriptions(path, "shown, Secret area alone alice")
}

func TestRemovingASubscriptionNeedsNoKey(t *testing.T) {
	d, alice, bob, path := team(t, nil)
	alice.call(200, "PATCH", path, set(area, true))
	bob.call(204, "DELETE", "/knot-key", "")
	bob.call(409, "PATCH", path, set(handbook, true))
	d.knot.SetDown(true)
	bob.call(200, "PATCH", path, remove(area))
	bob.wantSubscriptions(path, "no_key")
}

func TestTheNumberOfSubscriptionsIsLimited(t *testing.T) {
	_, alice, _, path := team(t, func(c *app.Config) { c.MaxSubscriptionsPerSink = 2 })
	alice.call(200, "PATCH", path, set(handbook, true))
	for range 10 {
		pages := []string{guide, area, plan}
		statuses := together(t, 3, func(i int) (int, string, error) { return alice.send("PATCH", path, set(pages[i], false)) })
		if statuses[200] != 1 || statuses[409] != 2 {
			t.Fatalf("statuses %v, want one 200 and two 409", statuses)
		}
		alice.call(200, "PATCH", path, `{"remove": ["`+strings.Join(pages, `", "`)+`"]}`)
	}
	alice.call(200, "PATCH", path, set(guide, false))
	alice.call(200, "PATCH", path, set(guide, true)) // changing one needs no room
	alice.call(200, "PATCH", path, `{"remove": ["`+guide+`"], "set": [{"page_id": "`+plan+`", "subtree": false}]}`)
}

func TestSubscriptionsBelongToOneSink(t *testing.T) {
	_, alice, _, path := team(t, nil)
	alice.call(200, "PATCH", path, set(handbook, true))
	own := alice.createTenant("own")
	sink := alice.addSink(own, hook) // the same URL
	alice.wantSubscriptions("/tenants/"+own.ID+"/sinks/"+sink.ID+"/subscriptions", "shown")
	wrong := strings.Replace(path, strings.Split(path, "/")[2], own.ID, 1)
	alice.call(404, "GET", wrong, "")
	alice.call(404, "PATCH", wrong, remove(handbook))
	alice.call(204, "DELETE", strings.TrimSuffix(path, "/subscriptions"), "") // takes its subscriptions along
	alice.call(404, "GET", path, "")
}

// This happens if the operator replaces the encryption key.
func TestAnUnreadableKeyCountsAsRejected(t *testing.T) {
	d, alice, _, path := team(t, nil)
	conn, err := pgx.Connect(t.Context(), d.dbURL)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close(context.Background()) }()
	if _, err := conn.Exec(t.Context(), "SELECT set_config('demux.user_id', $1, false)", alice.User.ID); err != nil {
		t.Fatal(err)
	}
	if tag, err := conn.Exec(t.Context(), `UPDATE knot_keys SET key = '\x0102'`); err != nil || tag.RowsAffected() != 1 {
		t.Fatal(tag, err)
	}
	alice.wantSubscriptions(path, "key_rejected")
	alice.call(409, "GET", "/pages", "")
	alice.useKey(aliceKey)
	alice.wantSubscriptions(path, "shown")
}
