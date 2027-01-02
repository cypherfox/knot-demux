package app_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"go.yaml.in/yaml/v3"

	"github.com/cypherfox/knot-demux/internal/app"
	"github.com/cypherfox/knot-demux/internal/testdb"
	"github.com/cypherfox/knot-demux/internal/testidp"
)

// person is a logged-in user.
type person struct {
	*browser
	session
}

// logInAs logs in a user whose subject and address derive from the name.
func (d *demux) logInAs(name string) *person {
	d.t.Helper()
	return d.logInWith(name, map[string]any{
		"name": name, "email": name + "@example.com", "email_verified": true,
	})
}

func (d *demux) logInWith(subject string, claims map[string]any) *person {
	d.t.Helper()
	d.idp.Set(func(o *testidp.Options) { o.User = testidp.User{Subject: subject, UserInfo: claims} })
	b := d.browser()
	b.wantLogIn("/")
	return &person{b, b.session()}
}

// send makes an API request and returns its status and body.
func (p *person) send(method, path, body string) (int, string, error) {
	req, err := http.NewRequest(method, p.d.url+"/api"+path, strings.NewReader(body))
	if err != nil {
		return 0, "", err
	}
	req.Header.Set("X-CSRF-Token", p.CSRFToken)
	req.Header.Set("Content-Type", "application/json")
	res, err := p.Do(req)
	if err != nil {
		return 0, "", err
	}
	defer func() { _ = res.Body.Close() }()
	got, err := io.ReadAll(res.Body)
	return res.StatusCode, string(got), err
}

// call makes an API request that must answer with the given status.
func (p *person) call(want int, method, path, body string) string {
	p.d.t.Helper()
	status, got, err := p.send(method, path, body)
	if err != nil {
		p.d.t.Fatal(err)
	}
	if status != want {
		p.d.t.Fatalf("%s: %s %s %s = %d, want %d; body: %s", p.User.Name, method, path, body, status, want, got)
	}
	if status >= 400 && !strings.Contains(got, `"error"`) {
		p.d.t.Errorf("%s %s: body %q, want a JSON error", method, path, got)
	}
	return got
}

func decode[T any](t *testing.T, body string) (v T) {
	t.Helper()
	if err := json.Unmarshal([]byte(body), &v); err != nil {
		t.Fatalf("%v in %s", err, body)
	}
	return v
}

type tenant struct{ ID, Name, Role string }

type invitation struct {
	ID, Email  string
	TenantName string    `json:"tenant_name"`
	ExpiresAt  time.Time `json:"expires_at"`
}

func (p *person) createTenant(name string) tenant {
	p.d.t.Helper()
	return decode[tenant](p.d.t, p.call(201, "POST", "/tenants", fmt.Sprintf(`{"name": %q}`, name)))
}

func (p *person) tenants() []tenant {
	p.d.t.Helper()
	return decode[[]tenant](p.d.t, p.call(200, "GET", "/tenants", ""))
}

func (p *person) invite(tn tenant, email string) invitation {
	p.d.t.Helper()
	return decode[invitation](p.d.t, p.call(201, "POST", "/tenants/"+tn.ID+"/invitations", fmt.Sprintf(`{"email": %q}`, email)))
}

func (p *person) invitations() []invitation {
	p.d.t.Helper()
	return decode[[]invitation](p.d.t, p.call(200, "GET", "/invitations", ""))
}

// members describes the members as "name role" in the order of the API.
func (p *person) members(tn tenant) string {
	p.d.t.Helper()
	var all []string
	for _, m := range decode[[]struct{ Name, Role string }](p.d.t, p.call(200, "GET", "/tenants/"+tn.ID+"/members", "")) {
		all = append(all, m.Name+" "+m.Role)
	}
	return strings.Join(all, ", ")
}

// join makes p a member of the admin's tenant.
func (p *person) join(admin *person, tn tenant) {
	p.d.t.Helper()
	inv := admin.invite(tn, p.User.Email)
	p.call(200, "POST", "/invitations/"+inv.ID+"/accept", "")
}

func (p *person) in(tn tenant) string { return "/tenants/" + tn.ID + "/members/" + p.User.ID }

func TestTheCreatorOfATenantIsItsAdmin(t *testing.T) {
	d := startWithLogin(t, nil)
	alice := d.logInAs("alice")
	if got := alice.call(200, "GET", "/tenants", ""); strings.TrimSpace(got) != "[]" {
		t.Errorf("tenants = %s, want an empty list", got)
	}
	docs := alice.createTenant("  docs team ")
	if docs.Name != "docs team" || docs.Role != "admin" {
		t.Errorf("tenant = %+v", docs)
	}
	search := alice.createTenant("Search")
	if got := alice.tenants(); len(got) != 2 || got[0] != docs || got[1] != search {
		t.Errorf("tenants = %+v, want both by name", got)
	}
	if got := decode[tenant](t, alice.call(200, "GET", "/tenants/"+docs.ID, "")); got != docs {
		t.Errorf("tenant = %+v, want %+v", got, docs)
	}
	if got := alice.members(docs); got != "alice admin" {
		t.Errorf("members = %s", got)
	}
}

func TestTenantNamesAreChecked(t *testing.T) {
	alice := startWithLogin(t, nil).logInAs("alice")
	for _, body := range []string{
		`{}`, `{"name": ""}`, `{"name": "  "}`, `{"name": "` + strings.Repeat("ä", 101) + `"}`, `nonsense`,
		`{"name": "a\u0000b"}`, `{"name": "two\nlines"}`,
	} {
		alice.call(400, "POST", "/tenants", body)
	}
	alice.createTenant(strings.Repeat("ä", 100))
}

func TestMalformedIDsAreRefused(t *testing.T) {
	startWithLogin(t, nil).logInAs("alice").call(400, "GET", "/tenants/42", "")
}

func TestAcceptingAnInvitation(t *testing.T) {
	d := startWithLogin(t, nil)
	alice, bob := d.logInAs("alice"), d.logInAs("bob")
	docs := alice.createTenant("docs")
	inv := alice.invite(docs, " Bob@Example.com ")
	if inv.Email != "bob@example.com" {
		t.Errorf("invited %q, want the address in lower case", inv.Email)
	}
	if got := bob.invitations(); len(got) != 1 || got[0].ID != inv.ID || got[0].TenantName != "docs" {
		t.Fatalf("bob's invitations = %+v", got)
	}
	bob.call(404, "GET", "/tenants/"+docs.ID, "") // an invitation is no access

	got := decode[tenant](t, bob.call(200, "POST", "/invitations/"+inv.ID+"/accept", ""))
	if got.ID != docs.ID || got.Role != "member" {
		t.Errorf("joined %+v, want docs as a member", got)
	}
	if got := bob.members(docs); got != "alice admin, bob member" {
		t.Errorf("members = %s", got)
	}
	if got := bob.invitations(); len(got) != 0 {
		t.Errorf("bob's invitations = %+v, want none left", got)
	}
	bob.call(404, "POST", "/invitations/"+inv.ID+"/accept", "")
}

func TestOnlyTheHolderOfTheVerifiedAddressCanAnswerAnInvitation(t *testing.T) {
	d := startWithLogin(t, nil)
	alice := d.logInAs("alice")
	docs := alice.createTenant("docs")
	inv := alice.invite(docs, "bob@example.com")
	for name, claims := range map[string]map[string]any{
		"another address":          {"name": "x", "email": "mallory@example.com", "email_verified": true},
		"unverified address":       {"name": "x", "email": "bob@example.com", "email_verified": false},
		"verification not claimed": {"name": "x", "email": "bob@example.com"},
		"no address":               {"name": "x", "email_verified": true},
	} {
		x := d.logInWith("x "+name, claims)
		if got := x.invitations(); len(got) != 0 {
			t.Errorf("%s: sees %+v", name, got)
		}
		x.call(404, "POST", "/invitations/"+inv.ID+"/accept", "")
		x.call(404, "DELETE", "/invitations/"+inv.ID, "")
		if x.User.EmailVerified && x.User.Email == "bob@example.com" {
			t.Errorf("%s: session says the address is verified", name)
		}
	}
	// Some providers send the flag as a string.
	bob := d.logInWith("bob", map[string]any{"name": "bob", "email": "BOB@example.com", "email_verified": "true"})
	bob.call(200, "POST", "/invitations/"+inv.ID+"/accept", "")
}

func TestInvitationsCanBeDeclinedOrWithdrawn(t *testing.T) {
	d := startWithLogin(t, nil)
	alice, bob := d.logInAs("alice"), d.logInAs("bob")
	docs := alice.createTenant("docs")
	open := "/tenants/" + docs.ID + "/invitations"

	declined := alice.invite(docs, "bob@example.com")
	bob.call(204, "DELETE", "/invitations/"+declined.ID, "")
	if got := alice.call(200, "GET", open, ""); strings.TrimSpace(got) != "[]" {
		t.Errorf("open invitations = %s, want none", got)
	}

	withdrawn := alice.invite(docs, "bob@example.com")
	alice.call(204, "DELETE", open+"/"+withdrawn.ID, "")
	alice.call(404, "DELETE", open+"/"+withdrawn.ID, "")
	bob.call(404, "POST", "/invitations/"+withdrawn.ID+"/accept", "")
	if got := bob.tenants(); len(got) != 0 {
		t.Errorf("bob's tenants = %+v, want none", got)
	}
}

func TestInvitationsExpireAfterFourteenDays(t *testing.T) {
	const day = 24 * time.Hour
	d := startWithLogin(t, nil)
	alice := d.logInAs("alice")
	docs := alice.createTenant("docs")
	inv := alice.invite(docs, "bob@example.com")
	alice.invite(docs, "carol@example.com")

	d.ahead.Store(int64(14*day - time.Minute))
	if got := d.logInAs("bob").invitations(); len(got) != 1 {
		t.Errorf("just before expiry: invitations = %+v, want one", got)
	}
	d.ahead.Store(int64(14*day + time.Minute))
	alice, bob := d.logInAs("alice"), d.logInAs("bob")
	if got := bob.invitations(); len(got) != 0 {
		t.Errorf("after expiry: invitations = %+v, want none", got)
	}
	bob.call(404, "POST", "/invitations/"+inv.ID+"/accept", "")
	if got := alice.call(200, "GET", "/tenants/"+docs.ID+"/invitations", ""); strings.TrimSpace(got) != "[]" {
		t.Errorf("after expiry: alice sees %s, want none", got)
	}

	// Inviting again renews it.
	bob.join(alice, docs)
}

func TestInvitationAddressesAreChecked(t *testing.T) {
	d := startWithLogin(t, nil)
	alice := d.logInAs("alice")
	docs := alice.createTenant("docs")
	path := "/tenants/" + docs.ID + "/invitations"
	for _, email := range []string{"", "bob", "Bob <bob@example.com>", "a@example.com, b@example.com", strings.Repeat("a", 250) + "@example.com"} {
		alice.call(400, "POST", path, fmt.Sprintf(`{"email": %q}`, email))
	}
	alice.call(409, "POST", path, `{"email": "Alice@example.com"}`) // already a member
}

func TestOnlyAdminsManageATenant(t *testing.T) {
	d := startWithLogin(t, nil)
	alice, bob, carol := d.logInAs("alice"), d.logInAs("bob"), d.logInAs("carol")
	docs := alice.createTenant("docs")
	bob.join(alice, docs)
	carol.join(alice, docs)
	inv := alice.invite(docs, "dave@example.com")
	path := "/tenants/" + docs.ID

	for _, r := range [][3]string{
		{"DELETE", path, ""},
		{"GET", path + "/invitations", ""},
		{"POST", path + "/invitations", `{"email": "eve@example.com"}`},
		{"DELETE", path + "/invitations/" + inv.ID, ""},
		{"PATCH", bob.in(docs), `{"role": "admin"}`},
		{"PATCH", alice.in(docs), `{"role": "member"}`},
		{"DELETE", alice.in(docs), ""},
		{"DELETE", carol.in(docs), ""},
	} {
		bob.call(403, r[0], r[1], r[2])
	}
	bob.call(204, "DELETE", bob.in(docs), "") // leaving needs no permission
	bob.call(404, "GET", path, "")

	alice.call(400, "PATCH", carol.in(docs), `{"role": "owner"}`)
	alice.call(200, "PATCH", carol.in(docs), `{"role": "admin"}`)
	carol.call(200, "GET", path+"/invitations", "")
	carol.call(204, "DELETE", alice.in(docs), "")
	alice.call(404, "GET", path, "")
	carol.call(404, "DELETE", alice.in(docs), "")
	carol.call(404, "PATCH", alice.in(docs), `{"role": "admin"}`)
}

func TestATenantKeepsAnAdmin(t *testing.T) {
	d := startWithLogin(t, nil)
	alice, bob := d.logInAs("alice"), d.logInAs("bob")
	docs := alice.createTenant("docs")
	bob.join(alice, docs)
	alice.call(409, "DELETE", alice.in(docs), "")
	alice.call(409, "PATCH", alice.in(docs), `{"role": "member"}`)
	alice.call(200, "PATCH", alice.in(docs), `{"role": "admin"}`) // no change

	alice.call(200, "PATCH", bob.in(docs), `{"role": "admin"}`)
	alice.call(200, "PATCH", alice.in(docs), `{"role": "member"}`)
	bob.call(409, "DELETE", bob.in(docs), "")
	alice.call(204, "DELETE", alice.in(docs), "")
}

func TestTwoAdminsCannotBothLeaveAtOnce(t *testing.T) {
	d := startWithLogin(t, func(c *app.Config) { c.MaxTenantsPerUser = 20 })
	alice, bob := d.logInAs("alice"), d.logInAs("bob")
	for i := range 15 {
		tn := alice.createTenant(fmt.Sprint("tenant ", i))
		bob.join(alice, tn)
		alice.call(200, "PATCH", bob.in(tn), `{"role": "admin"}`)
		statuses := together(t, 2, func(n int) (int, string, error) {
			p := []*person{alice, bob}[n]
			return p.send("DELETE", p.in(tn), "")
		})
		if statuses[204] != 1 || statuses[409] != 1 {
			t.Fatalf("statuses %v, want one 204 and one 409", statuses)
		}
	}
}

// together runs requests at the same time and counts their statuses.
func together(t *testing.T, n int, request func(int) (int, string, error)) map[int]int {
	t.Helper()
	var (
		wg       sync.WaitGroup
		mu       sync.Mutex
		statuses = map[int]int{}
		start    = make(chan struct{})
	)
	for i := range n {
		wg.Go(func() {
			<-start
			status, _, err := request(i)
			if err != nil {
				t.Error(err)
			}
			mu.Lock()
			defer mu.Unlock()
			statuses[status]++
		})
	}
	close(start)
	wg.Wait()
	return statuses
}

func TestDeletingATenantLeavesNothingBehind(t *testing.T) {
	d := startWithLogin(t, nil)
	alice, bob, carol := d.logInAs("alice"), d.logInAs("bob"), d.logInAs("carol")
	docs := alice.createTenant("docs")
	bob.join(alice, docs)
	alice.invite(docs, "carol@example.com")
	alice.call(204, "DELETE", "/tenants/"+docs.ID, "")
	alice.call(404, "GET", "/tenants/"+docs.ID, "")
	if len(alice.tenants())+len(bob.tenants())+len(carol.invitations()) != 0 {
		t.Error("the tenant is still visible")
	}
}

func TestTheNumberOfCreatedTenantsIsLimited(t *testing.T) {
	d := startWithLogin(t, func(c *app.Config) { c.MaxTenantsPerUser = 2 })
	alice, bob := d.logInAs("alice"), d.logInAs("bob")
	first := alice.createTenant("first")
	// Several rounds, because one rarely hits the critical moment.
	for range 10 {
		statuses := together(t, 6, func(int) (int, string, error) {
			return alice.send("POST", "/tenants", `{"name": "second"}`)
		})
		if statuses[201] != 1 || statuses[409] != 5 {
			t.Fatalf("statuses %v, want one 201 and five 409", statuses)
		}
		alice.call(204, "DELETE", "/tenants/"+alice.tenants()[1].ID, "") // after "first"
	}
	alice.createTenant("second")

	// Handing over a tenant does not make room, deleting it does.
	bob.join(alice, first)
	alice.call(200, "PATCH", bob.in(first), `{"role": "admin"}`)
	alice.call(204, "DELETE", alice.in(first), "")
	alice.call(409, "POST", "/tenants", `{"name": "third"}`)
	bob.createTenant("bob's own") // joining does not count
	bob.call(204, "DELETE", "/tenants/"+first.ID, "")
	alice.createTenant("third")
}

// Runs every operation of the API spec that names a tenant, so new ones are
// covered without changing this test. The body is empty on purpose: outsiders
// must get 404 before anything else is checked.
func TestOutsidersGet404ForEverythingInATenant(t *testing.T) {
	spec, err := os.ReadFile("../../api/openapi.yaml")
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Paths map[string]map[string]yaml.Node
	}
	if err := yaml.Unmarshal(spec, &doc); err != nil {
		t.Fatal(err)
	}
	d := startWithLogin(t, nil)
	alice, mallory := d.logInAs("alice"), d.logInAs("mallory")
	docs := alice.createTenant("docs")
	inv := alice.invite(docs, "bob@example.com")
	sink := alice.addSink(docs, `{"name": "s", "type": "knot-websocket", "url": "wss://hooks.example.com"}`)
	mallory.createTenant("own")
	ids := strings.NewReplacer("{tenant_id}", docs.ID, "{user_id}", alice.User.ID, "{invitation_id}", inv.ID, "{sink_id}", sink.ID,
		"{token_id}", alice.createToken(docs, "CI").ID)

	tested := 0
	for path, item := range doc.Paths {
		if !strings.Contains(path, "{tenant_id}") {
			continue
		}
		for method := range item {
			if method == "parameters" {
				continue
			}
			real := ids.Replace(path)
			if strings.Contains(real, "{") {
				t.Errorf("%s: add a value for its parameters to this test", path)
				continue
			}
			mallory.call(404, strings.ToUpper(method), real, "{}")
			tested++
		}
	}
	if tested < 15 {
		t.Errorf("only %d operations tested", tested)
	}
	if got := alice.members(docs); got != "alice admin" {
		t.Errorf("members = %s", got)
	}
}

// The queries below have no condition of their own, like a query whose author
// forgot it.
func TestRowLevelSecurityHidesOtherTenants(t *testing.T) {
	d := startWithLogin(t, nil)
	alice, mallory := d.logInAs("alice"), d.logInAs("mallory")
	docs := alice.createTenant("docs")
	alice.invite(docs, "bob@example.com")
	own := mallory.createTenant("own")
	d.showPages()
	for p, tn := range map[*person]tenant{alice: docs, mallory: own} {
		s := p.addSink(tn, `{"name": "s", "type": "knot-websocket", "url": "wss://hooks.example.com"}`)
		p.createToken(tn, "CI")
		p.useKey(aliceKey)
		p.call(200, "PATCH", "/tenants/"+tn.ID+"/sinks/"+s.ID+"/subscriptions", set(handbook, true))
	}
	mallory.invite(own, "bob@example.com")

	conn, err := pgx.Connect(t.Context(), d.dbURL)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close(context.Background()) }()

	for _, table := range []string{"tenants", "memberships", "invitations", "tenant_creations", "sinks", "subscriptions", "api_tokens"} {
		for who, want := range map[string]int64{"": 0, mallory.User.ID: 1} {
			scope := "{}"
			if who != "" {
				scope = "{" + own.ID + "}"
			}
			for _, query := range []string{"SELECT * FROM " + table, "DELETE FROM " + table} {
				tx, err := conn.Begin(t.Context())
				if err != nil {
					t.Fatal(err)
				}
				if _, err := tx.Exec(t.Context(), `SELECT set_config('demux.user_id', $1, true),
					set_config('demux.email', 'mallory@example.com', true), set_config('demux.tenant_ids', $2, true)`, who, scope); err != nil {
					t.Fatal(err)
				}
				tag, err := tx.Exec(t.Context(), query)
				if err != nil {
					t.Fatalf("%s: %v", query, err)
				}
				if tag.RowsAffected() != want {
					t.Errorf("user %q: %s reached %d rows, want %d", who, query, tag.RowsAffected(), want)
				}
				_ = tx.Rollback(t.Context())
			}
		}
	}

	// Nor can mallory write into the other tenant.
	for _, query := range []string{
		"INSERT INTO memberships (tenant_id, user_id, role) VALUES ('" + docs.ID + "', '" + mallory.User.ID + "', 'admin')",
		"INSERT INTO invitations (tenant_id, email, expires_at) VALUES ('" + docs.ID + "', 'mallory@example.com', now())",
		"INSERT INTO sinks (id, tenant_id, name, type, url) VALUES (gen_random_uuid(), '" + docs.ID + "', 'x', 'knot-websocket', 'wss://x/')",
		"INSERT INTO api_tokens (tenant_id, user_id, name, token_hash) VALUES ('" + docs.ID + "', '" + alice.User.ID + "', 'x', 'x')",
		"UPDATE memberships SET tenant_id = '" + docs.ID + "'",
	} {
		tx, err := conn.Begin(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if _, err := tx.Exec(t.Context(), `SELECT set_config('demux.user_id', $1, true), set_config('demux.tenant_ids', $2, true)`,
			mallory.User.ID, "{"+own.ID+"}"); err != nil {
			t.Fatal(err)
		}
		if _, err := tx.Exec(t.Context(), query); err == nil || !strings.Contains(err.Error(), "row-level security") {
			t.Errorf("%s: error = %v, want a row-level security violation", query, err)
		}
		_ = tx.Rollback(t.Context())
	}
}

// Fails if a later migration adds a table with tenant data and forgets this.
func TestEveryTenantTableHasRowLevelSecurity(t *testing.T) {
	d := startWithLogin(t, nil)
	const tenantTables = `FROM pg_class c WHERE c.relkind = 'r' AND c.relnamespace = 'public'::regnamespace
		AND (c.relname = 'tenants' OR EXISTS (SELECT 1 FROM pg_attribute a
			WHERE a.attrelid = c.oid AND a.attname = 'tenant_id' AND NOT a.attisdropped))`
	if n := d.count("SELECT count(*) " + tenantTables); n < 4 {
		t.Fatalf("found only %d tables with tenant data", n)
	}
	if n := d.count("SELECT count(*) " + tenantTables + " AND NOT (c.relrowsecurity AND c.relforcerowsecurity)"); n != 0 {
		t.Errorf("%d tables with tenant data lack forced row-level security", n)
	}
}

func TestStartFailsWithARoleThatIgnoresRowLevelSecurity(t *testing.T) {
	srv, err := app.New(t.Context(), app.Config{Addr: "127.0.0.1:0", DatabaseURL: testdb.Superuser(t), EncryptionKey: key},
		builtFrontend, slog.New(slog.DiscardHandler))
	if err == nil {
		_ = srv.Close()
		t.Fatal("server started as a superuser")
	}
	if !strings.Contains(err.Error(), "superuser") {
		t.Errorf("error does not give the reason: %v", err)
	}
}
