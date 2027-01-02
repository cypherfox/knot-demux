package app_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/cypherfox/knot-demux/internal/app"
	"github.com/cypherfox/knot-demux/internal/testdb"
	"github.com/cypherfox/knot-demux/internal/testidp"
	"github.com/cypherfox/knot-demux/internal/testknot"
)

var alice = testidp.User{
	Subject:  "alice-1",
	UserInfo: map[string]any{"name": "Alice Allowed", "email": "alice@example.com"},
}

// demux is a server with an identity provider and a clock to move.
type demux struct {
	t     *testing.T
	url   string
	dbURL string
	idp   *testidp.IdP
	knot  *testknot.Knot
	cfg   app.Config
	ahead atomic.Int64 // how far the clock is ahead, in nanoseconds
	stop  func()       // stops the first server
	use   func(server string)
}

func startWithLogin(t *testing.T, change func(*app.Config)) *demux {
	t.Helper()
	d := &demux{t: t, idp: testidp.New(t), knot: testknot.New(t)}
	d.dbURL, _ = testdb.New(t)

	// Demux must know its public address before it has a port, so a proxy
	// that gets its port first stands in front of it.
	var target atomic.Pointer[url.URL]
	front := httptest.NewServer(&httputil.ReverseProxy{Rewrite: func(r *httputil.ProxyRequest) {
		r.SetURL(target.Load())
	}})
	t.Cleanup(front.Close)
	d.url = front.URL
	d.idp.Set(func(o *testidp.Options) {
		o.User = alice
		o.RedirectURI = front.URL + "/auth/callback"
	})

	d.idp.Now = func() time.Time { return time.Now().Add(time.Duration(d.ahead.Load())) }
	cfg := app.Config{
		Addr:                    "127.0.0.1:0",
		DatabaseURL:             d.dbURL,
		MaxTenantsPerUser:       10,
		MaxSinksPerTenant:       50,
		MaxSubscriptionsPerSink: 500,
		KnotURL:                 d.knot.URL,
		HookToken:               hookToken,
		EncryptionKey:           key,
		LookupHost:              lookup,
		ConnectReceiver:         connectLocally,
		PublicURL:               front.URL,
		OIDC: app.OIDCConfig{
			Issuer:       d.idp.URL,
			ClientID:     testidp.ClientID,
			ClientSecret: testidp.ClientSecret,
			Scopes:       []string{"openid", "profile", "email"},
		},
		Now: d.idp.Now,
	}
	if change != nil {
		change(&cfg)
	}
	d.cfg = cfg
	d.use = func(server string) {
		addr, err := url.Parse(server)
		if err != nil {
			t.Fatal(err)
		}
		target.Store(addr)
	}
	var server string
	server, d.stop = serveUntil(t, cfg, builtFrontend)
	d.use(server)
	return d
}

// browser keeps cookies and follows redirects.
type browser struct {
	d *demux
	*http.Client
}

func (d *demux) browser() *browser {
	jar, err := cookiejar.New(nil)
	if err != nil {
		d.t.Fatal(err)
	}
	return &browser{d, &http.Client{Jar: jar, Timeout: 10 * time.Second}}
}

func (b *browser) do(method, path, csrf string) (*http.Response, string) {
	b.d.t.Helper()
	req, err := http.NewRequest(method, b.d.url+path, nil)
	if err != nil {
		b.d.t.Fatal(err)
	}
	if csrf != "" {
		req.Header.Set("X-CSRF-Token", csrf)
	}
	res, err := b.Do(req)
	if err != nil {
		b.d.t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	body, err := io.ReadAll(res.Body)
	if err != nil {
		b.d.t.Fatal(err)
	}
	return res, string(body)
}

// logIn goes through the login and returns the page it ends on.
func (b *browser) logIn() string {
	b.d.t.Helper()
	res, body := b.do("GET", "/auth/login", "")
	if res.StatusCode != http.StatusOK {
		b.d.t.Fatalf("login ended with %d at %s: %s", res.StatusCode, res.Request.URL, body)
	}
	return strings.TrimPrefix(res.Request.URL.String(), b.d.url)
}

func (b *browser) wantLogIn(landing string) {
	b.d.t.Helper()
	if got := b.logIn(); got != landing {
		b.d.t.Fatalf("login ended at %q, want %q", got, landing)
	}
}

type session struct {
	User struct {
		ID, Name, Email string
		EmailVerified   bool `json:"email_verified"`
	}
	CSRFToken string `json:"csrf_token"`
}

func (b *browser) session() session {
	b.d.t.Helper()
	res, body := b.do("GET", "/api/session", "")
	if res.StatusCode != http.StatusOK {
		b.d.t.Fatalf("GET /api/session = %d, want a session; body: %s", res.StatusCode, body)
	}
	var s session
	if err := json.Unmarshal([]byte(body), &s); err != nil {
		b.d.t.Fatal(err)
	}
	return s
}

func (b *browser) wantLoggedOut() {
	b.d.t.Helper()
	if res, body := b.do("GET", "/api/session", ""); res.StatusCode != http.StatusUnauthorized {
		b.d.t.Errorf("GET /api/session = %d, want 401; body: %s", res.StatusCode, body)
	}
}

func TestLogInShowsTheUser(t *testing.T) {
	b := startWithLogin(t, nil).browser()
	b.wantLoggedOut()
	b.wantLogIn("/")
	s := b.session()
	if s.User.Name != "Alice Allowed" || s.User.Email != "alice@example.com" || s.CSRFToken == "" {
		t.Errorf("session = %+v", s)
	}
}

func TestAUserWithoutANameIsStillShown(t *testing.T) {
	d := startWithLogin(t, nil)
	for _, tc := range []struct {
		claims map[string]any
		want   string
	}{
		{map[string]any{"preferred_username": "al", "email": "a@example.com"}, "al"},
		{map[string]any{"email": "a@example.com"}, "a@example.com"},
		{nil, "nameless-1"},
	} {
		d.idp.Set(func(o *testidp.Options) { o.User = testidp.User{Subject: "nameless-1", UserInfo: tc.claims} })
		b := d.browser()
		b.wantLogIn("/")
		if got := b.session().User.Name; got != tc.want {
			t.Errorf("claims %v: name = %q, want %q", tc.claims, got, tc.want)
		}
	}
}

func TestAPIRequestsWithoutASessionAreRefused(t *testing.T) {
	b := startWithLogin(t, nil).browser()
	for _, r := range [][2]string{{"GET", "/api/session"}, {"DELETE", "/api/session"}, {"GET", "/api/nope"}} {
		res, body := b.do(r[0], r[1], "")
		if res.StatusCode != http.StatusUnauthorized || !strings.Contains(body, `"error"`) {
			t.Errorf("%s %s = %d %s, want 401 with a JSON error", r[0], r[1], res.StatusCode, body)
		}
		if got := res.Header.Get("Cache-Control"); got != "no-store" {
			t.Errorf("%s %s: Cache-Control = %q, want no-store", r[0], r[1], got)
		}
	}
}

func TestUnknownAPIPathIsNotFoundWhenLoggedIn(t *testing.T) {
	b := startWithLogin(t, nil).browser()
	b.wantLogIn("/")
	if res, body := b.do("GET", "/api/nope", ""); res.StatusCode != http.StatusNotFound || !strings.Contains(body, `"error"`) {
		t.Errorf("GET /api/nope = %d %s, want 404 with a JSON error", res.StatusCode, body)
	}
}

func TestChangesNeedTheSessionsCSRFToken(t *testing.T) {
	d := startWithLogin(t, nil)
	b, other := d.browser(), d.browser()
	b.wantLogIn("/")
	other.wantLogIn("/")
	for name, token := range map[string]string{
		"missing": "", "wrong": "nonsense", "from another session": other.session().CSRFToken,
	} {
		if res, body := b.do("DELETE", "/api/session", token); res.StatusCode != http.StatusForbidden {
			t.Errorf("%s token: status %d, want 403; body: %s", name, res.StatusCode, body)
		}
	}
	b.session() // still logged in
}

func TestLogOutEndsTheSessionHereAndAtTheProvider(t *testing.T) {
	d := startWithLogin(t, nil)
	b := d.browser()
	b.wantLogIn("/")
	u, _ := url.Parse(d.url)
	before := b.Jar.Cookies(u)

	res, body := b.do("DELETE", "/api/session", b.session().CSRFToken)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("log out = %d: %s", res.StatusCode, body)
	}
	var out struct {
		RedirectURL string `json:"redirect_url"`
	}
	if err := json.Unmarshal([]byte(body), &out); err != nil {
		t.Fatal(err)
	}
	next, err := url.Parse(out.RedirectURL)
	if err != nil {
		t.Fatal(err)
	}
	if got := next.Query(); !strings.HasPrefix(out.RedirectURL, d.idp.URL+"/logout?") ||
		got.Get("client_id") != testidp.ClientID || got.Get("post_logout_redirect_uri") != d.url+"/" {
		t.Errorf("redirect_url = %q, want the provider's logout, leading back to demux", out.RedirectURL)
	}
	if left := b.Jar.Cookies(u); len(left) != 0 {
		t.Errorf("cookies left after logging out: %v", left)
	}
	b.Jar.SetCookies(u, before)
	b.wantLoggedOut() // a copy of the cookie is useless too
}

func TestLogOutWorksWithoutProviderSupport(t *testing.T) {
	d := startWithLogin(t, nil)
	d.idp.Set(func(o *testidp.Options) { o.NoEndSession = true })
	b := d.browser()
	b.wantLogIn("/")
	if _, body := b.do("DELETE", "/api/session", b.session().CSRFToken); !strings.Contains(body, `"`+d.url+`/"`) {
		t.Errorf("body = %s, want a redirect to the start page", body)
	}
	b.wantLoggedOut()
}

func TestSessionsExpireAfterEightHours(t *testing.T) {
	d := startWithLogin(t, nil)
	b := d.browser()
	b.wantLogIn("/")
	d.ahead.Store(int64(8*time.Hour - time.Minute))
	b.session()
	d.ahead.Store(int64(8*time.Hour + time.Minute))
	b.wantLoggedOut()
}

func TestRequiredClaim(t *testing.T) {
	d := startWithLogin(t, func(c *app.Config) {
		c.OIDC.RequiredClaim, c.OIDC.RequiredValue = "groups", "demux"
	})
	for name, tc := range map[string]struct {
		user testidp.User
		want string
	}{
		"list":               {testidp.User{IDToken: map[string]any{"groups": []string{"staff", "demux"}}}, "/"},
		"single value":       {testidp.User{IDToken: map[string]any{"groups": "demux"}}, "/"},
		"Zitadel role map":   {testidp.User{IDToken: map[string]any{"groups": map[string]any{"demux": map[string]any{"1": "org"}}}}, "/"},
		"only in userinfo":   {testidp.User{UserInfo: map[string]any{"groups": []string{"demux"}}}, "/"},
		"claim missing":      {testidp.User{}, "/?error=not_allowed"},
		"other groups":       {testidp.User{IDToken: map[string]any{"groups": []string{"staff"}}}, "/?error=not_allowed"},
		"similar group":      {testidp.User{IDToken: map[string]any{"groups": "demux-guests"}}, "/?error=not_allowed"},
		"ID token overrules": {testidp.User{IDToken: map[string]any{"groups": "staff"}, UserInfo: map[string]any{"groups": "demux"}}, "/?error=not_allowed"},
	} {
		t.Run(name, func(t *testing.T) {
			tc.user.Subject = name
			d.idp.Set(func(o *testidp.Options) { o.User = tc.user })
			b := d.browser()
			b.wantLogIn(tc.want)
			if tc.want == "/" {
				b.session()
			} else {
				b.wantLoggedOut()
			}
		})
	}
}

func TestLosingTheRequiredClaimEndsAllSessionsAtTheNextLogin(t *testing.T) {
	d := startWithLogin(t, func(c *app.Config) {
		c.OIDC.RequiredClaim, c.OIDC.RequiredValue = "groups", "demux"
	})
	d.idp.Set(func(o *testidp.Options) {
		o.User = testidp.User{Subject: "bob-1", IDToken: map[string]any{"groups": "demux"}}
	})
	laptop, phone := d.browser(), d.browser()
	laptop.wantLogIn("/")
	phone.wantLogIn("/")
	d.idp.Set(func(o *testidp.Options) { o.User = testidp.User{Subject: "bob-1"} })
	laptop.wantLogIn("/?error=not_allowed")
	laptop.wantLoggedOut()
	phone.wantLoggedOut()
}

func TestAChangedEmailAddressKeepsTheUser(t *testing.T) {
	d := startWithLogin(t, nil)
	b := d.browser()
	b.wantLogIn("/")
	d.idp.Set(func(o *testidp.Options) {
		o.User.UserInfo = map[string]any{"name": "Alice Married", "email": "new@example.com"}
	})
	b.wantLogIn("/")
	if got := b.session().User; got.Name != "Alice Married" || got.Email != "new@example.com" {
		t.Errorf("user = %+v, want the new details", got)
	}
	if n := d.count("SELECT count(*) FROM users"); n != 1 {
		t.Errorf("%d users, want 1", n)
	}
}

func TestAReusedEmailAddressIsAnotherUser(t *testing.T) {
	d := startWithLogin(t, nil)
	d.browser().wantLogIn("/")
	d.idp.Set(func(o *testidp.Options) { o.User.Subject = "successor-2" })
	d.browser().wantLogIn("/")
	if n := d.count("SELECT count(*) FROM users"); n != 2 {
		t.Errorf("%d users, want 2", n)
	}
}

func (d *demux) count(query string) (n int) {
	d.t.Helper()
	conn, err := pgx.Connect(d.t.Context(), d.dbURL)
	if err != nil {
		d.t.Fatal(err)
	}
	defer func() { _ = conn.Close(context.Background()) }()
	if err := conn.QueryRow(d.t.Context(), query).Scan(&n); err != nil {
		d.t.Fatal(err)
	}
	return n
}

func TestFailedLogins(t *testing.T) {
	for name, tc := range map[string]struct {
		set  func(*testidp.Options)
		want string
	}{
		"refused at the provider":     {func(o *testidp.Options) { o.RefuseConsent = true }, "/?error=login_failed"},
		"ID token for another login":  {func(o *testidp.Options) { o.Nonce = "other" }, "/?error=login_failed"},
		"userinfo about someone else": {func(o *testidp.Options) { o.UserInfoSub = "mallory" }, "/?error=login_failed"},
		"provider down":               {func(o *testidp.Options) { o.Down = true }, "/?error=unavailable"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			d := startWithLogin(t, nil)
			d.idp.Set(tc.set)
			b := d.browser()
			b.wantLogIn(tc.want)
			b.wantLoggedOut()

			d.idp.Set(func(o *testidp.Options) {
				*o = testidp.Options{User: alice, RedirectURI: o.RedirectURI}
			})
			b.wantLogIn("/") // the next attempt works
		})
	}
}

// Otherwise an attacker could log a victim in to the attacker's account.
func TestALoginCanOnlyBeFinishedByTheBrowserThatStartedIt(t *testing.T) {
	d := startWithLogin(t, nil)
	attacker, victim := d.browser(), d.browser()
	var callback string
	attacker.CheckRedirect = func(r *http.Request, _ []*http.Request) error {
		if r.URL.Path == "/auth/callback" {
			callback = r.URL.RequestURI()
			return http.ErrUseLastResponse
		}
		return nil
	}
	attacker.do("GET", "/auth/login", "")
	if callback == "" {
		t.Fatal("the login did not reach the callback")
	}
	res, _ := victim.do("GET", callback, "")
	if got := res.Request.URL.RequestURI(); got != "/?error=login_failed" {
		t.Errorf("ended at %q", got)
	}
	victim.wantLoggedOut()
}

func TestTheUserCanSwitchAccounts(t *testing.T) {
	b := startWithLogin(t, nil).browser()
	b.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	res, _ := b.do("GET", "/auth/login?switch_account", "")
	if got := res.Header.Get("Location"); !strings.Contains(got, "prompt=select_account") {
		t.Errorf("Location = %q, want prompt=select_account", got)
	}
}

func TestCookiesAreLockedDownOverHTTPS(t *testing.T) {
	d := startWithLogin(t, func(c *app.Config) { c.PublicURL = "https://demux.example.com" })
	b := d.browser()
	b.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	res, _ := b.do("GET", "/auth/login", "")
	cookies := res.Cookies()
	if len(cookies) != 1 {
		t.Fatalf("cookies = %v", cookies)
	}
	if c := cookies[0]; !strings.HasPrefix(c.Name, "__Host-") || !c.Secure || !c.HttpOnly ||
		c.SameSite != http.SameSiteLaxMode || c.Path != "/" {
		t.Errorf("cookie = %v", c)
	}
}

func TestSessionTokensAreNotStoredInTheClear(t *testing.T) {
	d := startWithLogin(t, nil)
	b := d.browser()
	b.wantLogIn("/")
	u, _ := url.Parse(d.url)
	for _, c := range b.Jar.Cookies(u) {
		if n := d.count("SELECT count(*) FROM sessions WHERE token_hash = '" + c.Value + "'::bytea"); n != 0 {
			t.Error("the sessions table holds the token itself")
		}
	}
	if n := d.count("SELECT count(*) FROM sessions"); n != 1 {
		t.Errorf("%d sessions, want 1", n)
	}
}
