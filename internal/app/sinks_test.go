package app_test

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/cypherfox/knot-demux/internal/app"
	"github.com/cypherfox/knot-demux/internal/receiver"
)

// lookup stands in for DNS.
func lookup(_ context.Context, host string) ([]netip.Addr, error) {
	switch host {
	case "hooks.example.com", "other.example.com":
		return []netip.Addr{netip.MustParseAddr("93.184.216.34")}, nil
	case "receiver.internal":
		return []netip.Addr{netip.MustParseAddr("10.0.0.7")}, nil
	}
	return nil, errors.New("no such host")
}

type sink struct {
	ID, Name, Type, URL string
	HasToken            bool `json:"has_token"`
}

func (p *person) addSink(tn tenant, body string) sink {
	p.d.t.Helper()
	return decode[sink](p.d.t, p.call(201, "POST", "/tenants/"+tn.ID+"/sinks", body))
}

func (p *person) sinks(tn tenant) []sink {
	p.d.t.Helper()
	return decode[[]sink](p.d.t, p.call(200, "GET", "/tenants/"+tn.ID+"/sinks", ""))
}

const hook = `{"name": "Search index", "type": "knot-websocket", "url": "wss://hooks.example.com/knot", "token": "s3cret-token"}`

// storedToken returns the token column as Postgres has it.
func (d *demux) storedToken(id string) (token []byte) {
	d.t.Helper()
	conn, err := pgx.Connect(d.t.Context(), d.dbURL)
	if err != nil {
		d.t.Fatal(err)
	}
	defer func() { _ = conn.Close(context.Background()) }()
	err = pgx.BeginFunc(d.t.Context(), conn, func(tx pgx.Tx) error {
		if _, err := tx.Exec(d.t.Context(), "ALTER TABLE sinks NO FORCE ROW LEVEL SECURITY"); err != nil {
			return err
		}
		if err := tx.QueryRow(d.t.Context(), "SELECT token FROM sinks WHERE id = $1", id).Scan(&token); err != nil {
			return err
		}
		_, err := tx.Exec(d.t.Context(), "ALTER TABLE sinks FORCE ROW LEVEL SECURITY")
		return err
	})
	if err != nil {
		d.t.Fatal(err)
	}
	return token
}

func TestMembersManageSinks(t *testing.T) {
	d := startWithLogin(t, nil)
	alice, bob := d.logInAs("alice"), d.logInAs("bob")
	docs := alice.createTenant("docs")
	bob.join(alice, docs) // a plain member may do all of this
	if got := bob.call(200, "GET", "/tenants/"+docs.ID+"/sinks", ""); strings.TrimSpace(got) != "[]" {
		t.Errorf("sinks = %s, want an empty list", got)
	}

	s := bob.addSink(docs, hook)
	if s.Name != "Search index" || s.Type != "knot-websocket" || s.URL != "wss://hooks.example.com/knot" || !s.HasToken {
		t.Errorf("sink = %+v", s)
	}
	path := "/tenants/" + docs.ID + "/sinks/" + s.ID
	if got := decode[sink](t, bob.call(200, "GET", path, "")); got != s {
		t.Errorf("sink = %+v, want %+v", got, s)
	}
	plain := bob.addSink(docs, `{"name": " another ", "type": "knot-websocket", "url": "WSS://hooks.example.com:443"}`)
	if plain.Name != "another" || plain.URL != "wss://hooks.example.com/" || plain.HasToken {
		t.Errorf("sink = %+v", plain)
	}
	if got := alice.sinks(docs); len(got) != 2 || got[0] != plain || got[1] != s {
		t.Errorf("sinks = %+v, want both by name", got)
	}

	s.Name = "Renamed"
	if got := decode[sink](t, bob.call(200, "PATCH", path, `{"name": "Renamed"}`)); got != s {
		t.Errorf("after renaming: %+v, want %+v", got, s)
	}
	bob.call(204, "DELETE", path, "")
	bob.call(404, "GET", path, "")
	bob.call(404, "PATCH", path, `{"name": "x"}`)
	bob.call(404, "DELETE", path, "")
}

func TestTokensAreEncryptedAndNeverReturned(t *testing.T) {
	d := startWithLogin(t, nil)
	alice := d.logInAs("alice")
	docs := alice.createTenant("docs")
	path := "/tenants/" + docs.ID + "/sinks"
	created := alice.call(201, "POST", path, hook)
	id := decode[sink](t, created).ID
	for what, body := range map[string]string{
		"creating": created,
		"listing":  alice.call(200, "GET", path, ""),
		"showing":  alice.call(200, "GET", path+"/"+id, ""),
		"changing": alice.call(200, "PATCH", path+"/"+id, `{"token": "n3w-token"}`),
		"database": string(d.storedToken(id)),
	} {
		if strings.Contains(body, "s3cret") || strings.Contains(body, "n3w") {
			t.Errorf("%s reveals the token: %s", what, body)
		}
	}
	if len(d.storedToken(id)) == 0 {
		t.Error("no token is stored")
	}
}

func TestChangingATokenIsExplicit(t *testing.T) {
	d := startWithLogin(t, nil)
	alice := d.logInAs("alice")
	docs := alice.createTenant("docs")
	s := alice.addSink(docs, hook)
	path := "/tenants/" + docs.ID + "/sinks/" + s.ID
	before := string(d.storedToken(s.ID))

	alice.call(200, "PATCH", path, `{"name": "x", "url": "WSS://hooks.example.com/knot"}`) // the same URL
	if string(d.storedToken(s.ID)) != before {
		t.Error("the token changed although it was not mentioned")
	}
	if got := decode[sink](t, alice.call(200, "PATCH", path, `{"token": ""}`)); got.HasToken {
		t.Error("the token was not removed")
	}
	if got := decode[sink](t, alice.call(200, "PATCH", path, `{"token": "other"}`)); !got.HasToken {
		t.Error("the token was not set")
	}
}

// Otherwise a member could read a stored token by sending it to themselves.
func TestAStoredTokenIsNotSentToANewURL(t *testing.T) {
	d := startWithLogin(t, nil)
	alice := d.logInAs("alice")
	docs := alice.createTenant("docs")
	s := alice.addSink(docs, hook)
	path := "/tenants/" + docs.ID + "/sinks/" + s.ID
	if got := alice.call(400, "PATCH", path, `{"url": "wss://other.example.com/"}`); !strings.Contains(got, "token") {
		t.Errorf("reason = %s, want one about the token", got)
	}
	if got := alice.sinks(docs)[0]; got != s {
		t.Errorf("sink = %+v, want it unchanged", got)
	}
	got := decode[sink](t, alice.call(200, "PATCH", path, `{"url": "wss://other.example.com/", "token": ""}`))
	if got.URL != "wss://other.example.com/" || got.HasToken {
		t.Errorf("sink = %+v", got)
	}
	alice.call(200, "PATCH", path, `{"url": "wss://hooks.example.com/"}`) // no token to protect
}

func TestInvalidSinksAreRefused(t *testing.T) {
	d := startWithLogin(t, nil)
	alice := d.logInAs("alice")
	docs := alice.createTenant("docs")
	s := alice.addSink(docs, hook)
	path := "/tenants/" + docs.ID + "/sinks"
	for name, body := range map[string]string{
		"nothing":           `{}`,
		"no name":           `{"name": " ", "type": "knot-websocket", "url": "wss://hooks.example.com"}`,
		"long name":         `{"name": "` + strings.Repeat("x", 101) + `", "type": "knot-websocket", "url": "wss://hooks.example.com"}`,
		"unknown type":      `{"name": "x", "type": "http", "url": "wss://hooks.example.com"}`,
		"no TLS":            `{"name": "x", "type": "knot-websocket", "url": "ws://hooks.example.com"}`,
		"private address":   `{"name": "x", "type": "knot-websocket", "url": "wss://receiver.internal"}`,
		"token not ASCII":   `{"name": "x", "type": "knot-websocket", "url": "wss://hooks.example.com", "token": "schlüssel"}`,
		"header in token":   `{"name": "x", "type": "knot-websocket", "url": "wss://hooks.example.com", "token": "a\r\nX-Evil: 1"}`,
		"token is too long": `{"name": "x", "type": "knot-websocket", "url": "wss://hooks.example.com", "token": "` + strings.Repeat("x", 4097) + `"}`,
	} {
		t.Run(name, func(t *testing.T) { alice.call(400, "POST", path, body) })
	}
	alice.call(400, "PATCH", path+"/"+s.ID, `{"name": ""}`)
	alice.call(400, "PATCH", path+"/"+s.ID, `{"url": "wss://receiver.internal", "token": ""}`)
	alice.call(400, "PATCH", path+"/"+s.ID, `{"token": "schlüssel"}`)
	if got := alice.sinks(docs); len(got) != 1 || got[0] != s {
		t.Errorf("sinks = %+v, want only the first, unchanged", got)
	}
}

func TestOperatorsCanAllowInternalReceivers(t *testing.T) {
	d := startWithLogin(t, func(c *app.Config) {
		var err error
		if c.AllowedReceivers, err = receiver.ParseExceptions("receiver.internal"); err != nil {
			t.Fatal(err)
		}
	})
	alice := d.logInAs("alice")
	alice.addSink(alice.createTenant("docs"), `{"name": "x", "type": "knot-websocket", "url": "ws://receiver.internal:9000"}`)
}

func TestOneURLCanBeUsedInManySinks(t *testing.T) {
	d := startWithLogin(t, nil)
	alice, mallory := d.logInAs("alice"), d.logInAs("mallory")
	docs, own := alice.createTenant("docs"), mallory.createTenant("own")
	alice.addSink(docs, hook)
	alice.addSink(docs, hook)
	got := mallory.addSink(own, hook)
	got.ID = ""
	if want := (sink{Name: "Search index", Type: "knot-websocket", URL: "wss://hooks.example.com/knot", HasToken: true}); got != want {
		t.Errorf("sink = %+v, want %+v, as if nobody else used the URL", got, want)
	}
	if n := len(mallory.sinks(own)); n != 1 {
		t.Errorf("mallory sees %d sinks, want 1", n)
	}
}

func TestASinkBelongsToItsTenantOnly(t *testing.T) {
	alice := startWithLogin(t, nil).logInAs("alice")
	docs, search := alice.createTenant("docs"), alice.createTenant("search")
	s := alice.addSink(docs, hook)
	for _, method := range []string{"GET", "PATCH", "DELETE"} {
		alice.call(404, method, "/tenants/"+search.ID+"/sinks/"+s.ID, `{"name": "x"}`)
	}
}

func TestTheNumberOfSinksIsLimited(t *testing.T) {
	d := startWithLogin(t, func(c *app.Config) { c.MaxSinksPerTenant = 2 })
	alice := d.logInAs("alice")
	docs, other := alice.createTenant("docs"), alice.createTenant("other")
	path := "/tenants/" + docs.ID + "/sinks"
	alice.addSink(docs, hook)
	for range 10 {
		statuses := together(t, 6, func(int) (int, string, error) { return alice.send("POST", path, hook) })
		if statuses[201] != 1 || statuses[409] != 5 {
			t.Fatalf("statuses %v, want one 201 and five 409", statuses)
		}
		alice.call(204, "DELETE", fmt.Sprint(path, "/", alice.sinks(docs)[0].ID), "")
	}
	alice.addSink(other, hook) // the limit is per tenant
}
