package app_test

import (
	"context"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"go.yaml.in/yaml/v3"

	"github.com/cypherfox/knot-demux/internal/app"
	"github.com/cypherfox/knot-demux/internal/testidp"
)

type apiToken struct {
	ID, Name, Token string
	CreatedBy       string `json:"created_by"`
}

func (p *person) createToken(tn tenant, name string) apiToken {
	p.d.t.Helper()
	return decode[apiToken](p.d.t, p.call(201, "POST", "/tenants/"+tn.ID+"/tokens", fmt.Sprintf(`{"name": %q}`, name)))
}

// tokens describes the tokens that p sees as "name of creator".
func (p *person) tokens(tn tenant) string {
	p.d.t.Helper()
	var all []string
	for _, tok := range decode[[]apiToken](p.d.t, p.call(200, "GET", "/tenants/"+tn.ID+"/tokens", "")) {
		all = append(all, tok.Name+" of "+tok.CreatedBy)
	}
	return strings.Join(all, ", ")
}

// script makes an API request as a script does: with a token, but without
// cookies or a CSRF token.
func (d *demux) script(token, method, path, body string) (int, string) {
	d.t.Helper()
	req, err := http.NewRequest(method, d.url+"/api"+path, strings.NewReader(body))
	if err != nil {
		d.t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		d.t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	got, err := io.ReadAll(res.Body)
	if err != nil {
		d.t.Fatal(err)
	}
	return res.StatusCode, string(got)
}

func (d *demux) wantScript(want int, token, method, path, body string) string {
	d.t.Helper()
	status, got := d.script(token, method, path, body)
	if status != want {
		d.t.Fatalf("script: %s %s %s = %d, want %d; body: %s", method, path, body, status, want, got)
	}
	return got
}

func TestScriptsManageSinks(t *testing.T) {
	t.Parallel()
	d := startWithLogin(t, nil)
	d.showPages()
	alice := d.logInAs("alice")
	alice.useKey(aliceKey)
	docs := alice.createTenant("docs")
	token := alice.createToken(docs, " CI ").Token
	if !strings.HasPrefix(token, "demux_") || len(token) < 32 {
		t.Errorf("token = %q", token)
	}

	sinks := "/tenants/" + docs.ID + "/sinks"
	s := decode[sink](t, d.wantScript(201, token, "POST", sinks, hook))
	if got := decode[[]sink](t, d.wantScript(200, token, "GET", sinks, "")); len(got) != 1 || got[0] != s {
		t.Errorf("sinks = %+v, want %+v", got, s)
	}
	one := sinks + "/" + s.ID
	d.wantScript(200, token, "PATCH", one, `{"name": "Renamed"}`)
	d.wantScript(200, token, "GET", one, "")
	d.wantScript(200, token, "PATCH", one+"/subscriptions", set(handbook, true))
	alice.wantSubscriptions(one+"/subscriptions", "shown, Handbook subtree alice")
	d.wantScript(200, token, "GET", one+"/subscriptions", "")
	d.wantScript(204, token, "DELETE", one, "")
	if got := alice.sinks(docs); len(got) != 0 {
		t.Errorf("sinks = %+v, want none", got)
	}
}

func TestAnAPITokenIsShownOnceAndStoredAsAHash(t *testing.T) {
	t.Parallel()
	d := startWithLogin(t, nil)
	alice := d.logInAs("alice")
	docs := alice.createTenant("docs")
	token := alice.createToken(docs, "CI").Token
	if got := alice.call(200, "GET", "/tenants/"+docs.ID+"/tokens", ""); !strings.Contains(got, `"CI"`) || strings.Contains(got, token) || strings.Contains(got, "hash") {
		t.Errorf("tokens = %s", got)
	}
	conn, err := pgx.Connect(t.Context(), d.dbURL)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close(context.Background()) }()
	if _, err := conn.Exec(t.Context(), "SELECT set_config('demux.tenant_ids', $1, false)", "{"+docs.ID+"}"); err != nil {
		t.Fatal(err)
	}
	var row string
	if err := conn.QueryRow(t.Context(), "SELECT api_tokens::text FROM api_tokens").Scan(&row); err != nil {
		t.Fatal(err)
	}
	secret := strings.TrimPrefix(token, "demux_")
	if strings.Contains(row, secret) || strings.Contains(row, hex.EncodeToString([]byte(secret))) {
		t.Errorf("stored in the clear: %s", row)
	}
	for _, body := range []string{`{}`, `{"name": " "}`, `{"name": "` + strings.Repeat("a", 101) + `"}`, `{"name": "two\nlines"}`} {
		alice.call(400, "POST", "/tenants/"+docs.ID+"/tokens", body)
	}
}

// Runs every operation of the API spec, so new ones are covered too.
func TestAPITokensWorkOnlyWhereTheSpecSaysSo(t *testing.T) {
	t.Parallel()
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
	alice, bob := d.logInAs("alice"), d.logInAs("bob")
	docs := alice.createTenant("docs") // alice is an admin, but her token is not
	bob.join(alice, docs)
	token := alice.createToken(docs, "CI")
	inv := alice.invite(docs, "carol@example.com")
	ids := strings.NewReplacer("{tenant_id}", docs.ID, "{user_id}", bob.User.ID, "{invitation_id}", inv.ID,
		"{sink_id}", alice.addSink(docs, hook).ID, "{token_id}", token.ID)
	allowed := map[string]bool{}
	for path, item := range doc.Paths {
		for method, node := range item {
			if method == "parameters" {
				continue
			}
			var op struct {
				OperationID string `yaml:"operationId"`
				Security    []map[string][]string
			}
			if err := node.Decode(&op); err != nil {
				t.Fatal(err)
			}
			accepts := false
			for _, scheme := range op.Security {
				if _, ok := scheme["apiToken"]; ok {
					accepts, allowed[op.OperationID] = true, true
				}
			}
			real := ids.Replace(path)
			if strings.Contains(real, "{") {
				t.Errorf("%s: add a value for its parameters to this test", path)
				continue
			}
			status, got := d.script(token.Token, strings.ToUpper(method), real, "{}")
			if refused := status == 401 || status == 403; refused == accepts {
				t.Errorf("%s: a token gets %d %s, but accepted in the spec = %v", op.OperationID, status, got, accepts)
			}
		}
	}
	if len(allowed) != 7 {
		t.Errorf("the spec accepts tokens for %v, want only the seven operations on sinks and subscriptions", allowed)
	}
	if got := alice.members(docs); got != "alice admin, bob member" {
		t.Errorf("members = %s", got)
	}
	d.wantScript(404, token.Token, "GET", "/missing", "")
}

func TestAnAPITokenWorksOnlyInItsTenant(t *testing.T) {
	t.Parallel()
	d := startWithLogin(t, nil)
	alice := d.logInAs("alice")
	docs, search := alice.createTenant("docs"), alice.createTenant("search")
	token := alice.createToken(docs, "CI")
	other := "/tenants/" + search.ID + "/sinks"
	s := alice.addSink(search, hook)
	d.wantScript(404, token.Token, "GET", other, "")
	d.wantScript(404, token.Token, "POST", other, hook)
	d.wantScript(404, token.Token, "PATCH", other+"/"+s.ID, `{"name": "x"}`)
	d.wantScript(404, token.Token, "GET", "/tenants/"+docs.ID+"/sinks/"+s.ID, "")
	d.wantScript(404, token.Token, "DELETE", other+"/"+s.ID, "")
	alice.call(404, "DELETE", "/tenants/"+search.ID+"/tokens/"+token.ID, "")
	d.wantScript(200, token.Token, "GET", "/tenants/"+docs.ID+"/sinks", "")
}

func TestSubscriptionsOfAScriptDependOnTheCreatorOfItsToken(t *testing.T) {
	t.Parallel()
	d, alice, bob, path := team(t, nil)
	docs := alice.tenants()[0]
	d.wantScript(400, bob.createToken(docs, "bob's").Token, "PATCH", path, set(area, false)) // he cannot see it
	token := alice.createToken(docs, "CI").Token
	d.wantScript(200, token, "PATCH", path, set(area, false))
	alice.call(204, "DELETE", "/knot-key", "")
	d.wantScript(409, token, "PATCH", path, set(handbook, false))
	d.wantScript(200, token, "PATCH", path, remove(area))
}

func TestAnAPITokenStopsWorkingWhenItsCreatorLeaves(t *testing.T) {
	t.Parallel()
	d := startWithLogin(t, nil)
	alice, bob := d.logInAs("alice"), d.logInAs("bob")
	docs := alice.createTenant("docs")
	bob.join(alice, docs)
	sinks := "/tenants/" + docs.ID + "/sinks"
	token, kept := bob.createToken(docs, "CI").Token, alice.createToken(docs, "CI").Token
	d.wantScript(200, token, "GET", sinks, "")
	alice.call(204, "DELETE", bob.in(docs), "")
	d.wantScript(401, token, "GET", sinks, "")
	bob.join(alice, docs)
	d.wantScript(401, token, "GET", sinks, "") // rejoining does not revive it
	d.wantScript(200, kept, "GET", sinks, "")
	alice.call(204, "DELETE", "/tenants/"+docs.ID, "")
	d.wantScript(401, kept, "GET", sinks, "")
}

func TestAPITokensCanBeRevoked(t *testing.T) {
	t.Parallel()
	d := startWithLogin(t, nil)
	alice, bob := d.logInAs("alice"), d.logInAs("bob")
	docs := alice.createTenant("docs")
	bob.join(alice, docs)
	sinks, tokens := "/tenants/"+docs.ID+"/sinks", "/tenants/"+docs.ID+"/tokens/"
	a, b, b2 := alice.createToken(docs, "a"), bob.createToken(docs, "b"), bob.createToken(docs, "c")
	if got := alice.tokens(docs); got != "a of alice, b of bob, c of bob" {
		t.Errorf("an admin sees %s", got)
	}
	if got := bob.tokens(docs); got != "b of bob, c of bob" {
		t.Errorf("a member sees %s", got)
	}
	bob.call(404, "DELETE", tokens+a.ID, "")
	d.wantScript(200, a.Token, "GET", sinks, "")
	bob.call(204, "DELETE", tokens+b.ID, "")
	d.wantScript(401, b.Token, "GET", sinks, "")
	bob.call(404, "DELETE", tokens+b.ID, "")
	alice.call(204, "DELETE", tokens+b2.ID, "")
	d.wantScript(401, b2.Token, "GET", sinks, "")
}

func TestInvalidAPITokensAreRefused(t *testing.T) {
	t.Parallel()
	d := startWithLogin(t, nil)
	alice := d.logInAs("alice")
	docs := alice.createTenant("docs")
	token := alice.createToken(docs, "CI").Token
	sinks := "/tenants/" + docs.ID + "/sinks"
	for _, wrong := range []string{"", "x", "demux_", token + "x", strings.ToLower(token), strings.TrimPrefix(token, "demux_")} {
		d.wantScript(401, wrong, "GET", sinks, "")
	}
	for name, change := range map[string]func(*http.Request){
		"a wrong token next to a session": func(r *http.Request) {
			for _, c := range alice.Jar.Cookies(r.URL) {
				r.AddCookie(c)
			}
			r.Header.Set("Authorization", "Bearer demux_wrong")
		},
		"a token as a session": func(r *http.Request) {
			for _, c := range alice.Jar.Cookies(r.URL) {
				r.AddCookie(&http.Cookie{Name: c.Name, Value: token})
			}
		},
	} {
		req, err := http.NewRequest("GET", d.url+"/api"+sinks, nil)
		if err != nil {
			t.Fatal(err)
		}
		change(req)
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = res.Body.Close()
		if res.StatusCode != 401 {
			t.Errorf("%s = %d, want 401", name, res.StatusCode)
		}
	}
}

func TestLosingTheRequiredClaimRevokesAllTokensAtTheNextLogin(t *testing.T) {
	t.Parallel()
	d := startWithLogin(t, func(c *app.Config) {
		c.OIDC.RequiredClaim, c.OIDC.RequiredValue = "groups", "demux"
	})
	join := func(name string) (*person, string, string) {
		p := d.logInWith(name, map[string]any{"name": name, "groups": "demux"})
		docs := p.createTenant("docs")
		return p, p.createToken(docs, "CI").Token, "/tenants/" + docs.ID + "/sinks"
	}
	_, other, othersSinks := join("alice")
	bob, token, sinks := join("bob")
	d.wantScript(200, token, "GET", sinks, "")
	d.idp.Set(func(o *testidp.Options) { o.User = testidp.User{Subject: "bob"} })
	bob.wantLogIn("/?error=not_allowed")
	d.wantScript(401, token, "GET", sinks, "")
	d.wantScript(200, other, "GET", othersSinks, "")
}
