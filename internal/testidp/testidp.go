// Package testidp is a stand-in OIDC identity provider for tests. Whoever is
// set as the current user is logged in without being asked.
package testidp

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync"
	"testing"
	"time"

	"github.com/go-jose/go-jose/v4"
	"github.com/go-jose/go-jose/v4/jwt"
)

// The client that the provider knows.
const (
	ClientID     = "demux"
	ClientSecret = "idp-client-secret"
)

// User is a person at the provider.
type User struct {
	Subject  string
	IDToken  map[string]any // extra claims in the ID token
	UserInfo map[string]any // extra claims only the userinfo endpoint returns
}

// IdP is a running provider. Change its fields only through Set.
type IdP struct {
	URL string
	// Now is the clock for ID tokens. Set it before the first login.
	Now func() time.Time

	mu     sync.Mutex
	opts   Options
	key    *rsa.PrivateKey
	grants map[string]grant
}

// Options control how the provider behaves.
type Options struct {
	User          User
	RedirectURI   string // the only one accepted
	Down          bool   // answer every request with 503
	Nonce         string // put this in ID tokens instead of the client's nonce
	UserInfoSub   string // claim to be this user at the userinfo endpoint
	NoEndSession  bool   // do not offer logout
	RefuseConsent bool   // send the browser back with access_denied
}

type grant struct {
	user             User
	nonce, challenge string
}

// New starts a provider that stops when the test ends.
func New(t *testing.T) *IdP {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	p := &IdP{Now: time.Now, key: key, grants: map[string]grant{}}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /.well-known/openid-configuration", p.discovery)
	mux.HandleFunc("GET /keys", p.keys)
	mux.HandleFunc("GET /authorize", p.authorize)
	mux.HandleFunc("POST /token", p.token)
	mux.HandleFunc("GET /userinfo", p.userinfo)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if p.options().Down {
			http.Error(w, "down", http.StatusServiceUnavailable)
			return
		}
		mux.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	p.URL = srv.URL
	return p
}

// Set changes the provider's behaviour.
func (p *IdP) Set(change func(*Options)) {
	p.mu.Lock()
	defer p.mu.Unlock()
	change(&p.opts)
}

func (p *IdP) options() Options {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.opts
}

func (p *IdP) discovery(w http.ResponseWriter, _ *http.Request) {
	doc := map[string]any{
		"issuer":                                p.URL,
		"authorization_endpoint":                p.URL + "/authorize",
		"token_endpoint":                        p.URL + "/token",
		"jwks_uri":                              p.URL + "/keys",
		"userinfo_endpoint":                     p.URL + "/userinfo",
		"id_token_signing_alg_values_supported": []string{"RS256"},
	}
	if !p.options().NoEndSession {
		doc["end_session_endpoint"] = p.URL + "/logout"
	}
	respond(w, doc)
}

func (p *IdP) keys(w http.ResponseWriter, _ *http.Request) {
	respond(w, jose.JSONWebKeySet{Keys: []jose.JSONWebKey{
		{Key: p.key.Public(), KeyID: "test", Algorithm: "RS256", Use: "sig"},
	}})
}

func (p *IdP) authorize(w http.ResponseWriter, r *http.Request) {
	q, opts := r.URL.Query(), p.options()
	if q.Get("client_id") != ClientID || q.Get("redirect_uri") != opts.RedirectURI ||
		q.Get("response_type") != "code" || q.Get("code_challenge_method") != "S256" {
		http.Error(w, "invalid authorization request: "+r.URL.RawQuery, http.StatusBadRequest)
		return
	}
	answer := url.Values{"state": {q.Get("state")}}
	if opts.RefuseConsent {
		answer.Set("error", "access_denied")
	} else {
		code := rand.Text()
		p.mu.Lock()
		p.grants[code] = grant{user: opts.User, nonce: q.Get("nonce"), challenge: q.Get("code_challenge")}
		p.mu.Unlock()
		answer.Set("code", code)
	}
	http.Redirect(w, r, opts.RedirectURI+"?"+answer.Encode(), http.StatusFound)
}

func (p *IdP) token(w http.ResponseWriter, r *http.Request) {
	id, secret, _ := r.BasicAuth()
	if id == "" {
		id, secret = r.FormValue("client_id"), r.FormValue("client_secret")
	}
	code := r.FormValue("code")
	p.mu.Lock()
	g, known := p.grants[code]
	delete(p.grants, code)
	p.grants["token-"+code] = g
	p.mu.Unlock()
	sum := sha256.Sum256([]byte(r.FormValue("code_verifier")))
	if id != ClientID || secret != ClientSecret || !known ||
		base64.RawURLEncoding.EncodeToString(sum[:]) != g.challenge {
		http.Error(w, `{"error":"invalid_grant"}`, http.StatusBadRequest)
		return
	}
	nonce := g.nonce
	if other := p.options().Nonce; other != "" {
		nonce = other
	}
	claims := map[string]any{
		"iss": p.URL, "aud": ClientID, "sub": g.user.Subject, "nonce": nonce,
		"iat": p.Now().Unix(), "exp": p.Now().Add(time.Hour).Unix(),
	}
	maps.Copy(claims, g.user.IDToken)
	signer, err := jose.NewSigner(jose.SigningKey{Algorithm: jose.RS256, Key: p.key},
		(&jose.SignerOptions{}).WithHeader("kid", "test"))
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	idToken, err := jwt.Signed(signer).Claims(claims).Serialize()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	respond(w, map[string]any{
		"access_token": "token-" + code, "token_type": "Bearer", "expires_in": 3600, "id_token": idToken,
	})
}

func (p *IdP) userinfo(w http.ResponseWriter, r *http.Request) {
	const scheme = "Bearer "
	auth := r.Header.Get("Authorization")
	p.mu.Lock()
	g, known := grant{}, false
	if len(auth) > len(scheme) {
		g, known = p.grants[auth[len(scheme):]]
	}
	p.mu.Unlock()
	if !known {
		http.Error(w, "unknown token", http.StatusUnauthorized)
		return
	}
	claims := map[string]any{"sub": g.user.Subject}
	maps.Copy(claims, g.user.UserInfo)
	if other := p.options().UserInfoSub; other != "" {
		claims["sub"] = other
	}
	respond(w, claims)
}

func respond(w http.ResponseWriter, body any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(body)
}
