package app

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"golang.org/x/oauth2"

	"github.com/cypherfox/knot-demux/internal/api"
	"github.com/cypherfox/knot-demux/internal/db"
)

const (
	// sessionLifetime also limits how long someone who lost the required
	// group or role at the identity provider can go on in the browser. Their
	// API tokens work until a login is refused or an admin removes them.
	sessionLifetime = 8 * time.Hour
	loginLifetime   = 10 * time.Minute
	idpTimeout      = 10 * time.Second
)

// Reasons for a failed login. The frontend explains them to the user.
const (
	errNotAllowed  = "not_allowed"
	errLoginFailed = "login_failed"
	errUnavailable = "unavailable"
)

// login runs the OIDC authorization code flow and owns the browser sessions.
type login struct {
	cfg      OIDCConfig
	home     string // public URL with a trailing slash
	secure   bool
	now      func() time.Time
	pool     *pgxpool.Pool
	queries  *db.Queries
	log      *slog.Logger
	client   *http.Client
	provider atomic.Pointer[provider]
}

// provider is what discovery found out about the identity provider.
type provider struct {
	*oidc.Provider
	oauth      oauth2.Config
	endSession string // empty if the provider has no logout
}

// attempt ties a login to the browser that started it. It is kept in a cookie,
// so any replica can finish the login.
type attempt struct {
	State    string
	Nonce    string
	Verifier string
}

func newLogin(cfg Config, pool *pgxpool.Pool, queries *db.Queries, log *slog.Logger) *login {
	now := cfg.Now
	if now == nil {
		now = time.Now
	}
	return &login{
		cfg:     cfg.OIDC,
		home:    cfg.PublicURL + "/",
		secure:  strings.HasPrefix(cfg.PublicURL, "https://"),
		now:     now,
		pool:    pool,
		queries: queries,
		log:     log,
		client:  &http.Client{Timeout: idpTimeout},
	}
}

// discover asks the identity provider for its endpoints and remembers them.
// It runs at the first login rather than at startup, so that demux keeps
// working while the provider is down.
func (l *login) discover(ctx context.Context) (*provider, error) {
	if p := l.provider.Load(); p != nil {
		return p, nil
	}
	found, err := oidc.NewProvider(oidc.ClientContext(ctx, l.client), l.cfg.Issuer)
	if err != nil {
		return nil, err
	}
	var extra struct {
		EndSession string `json:"end_session_endpoint"`
	}
	if err := found.Claims(&extra); err != nil {
		return nil, err
	}
	p := &provider{
		Provider: found,
		oauth: oauth2.Config{
			ClientID:     l.cfg.ClientID,
			ClientSecret: l.cfg.ClientSecret,
			Endpoint:     found.Endpoint(),
			RedirectURL:  l.home + "auth/callback",
			Scopes:       l.cfg.Scopes,
		},
		endSession: extra.EndSession,
	}
	l.provider.Store(p)
	return p, nil
}

// start sends the browser to the identity provider.
func (l *login) start(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	p, err := l.discover(r.Context())
	if err != nil {
		l.fail(w, r, errUnavailable, err)
		return
	}
	a := attempt{State: rand.Text(), Nonce: rand.Text(), Verifier: oauth2.GenerateVerifier()}
	value, err := json.Marshal(a)
	if err != nil {
		l.fail(w, r, errLoginFailed, err)
		return
	}
	l.setCookie(w, "login", base64.RawURLEncoding.EncodeToString(value), loginLifetime)
	opts := []oauth2.AuthCodeOption{oidc.Nonce(a.Nonce), oauth2.S256ChallengeOption(a.Verifier)}
	if r.URL.Query().Has("switch_account") {
		opts = append(opts, oauth2.SetAuthURLParam("prompt", "select_account"))
	}
	http.Redirect(w, r, p.oauth.AuthCodeURL(a.State, opts...), http.StatusSeeOther)
}

// finish receives the browser from the identity provider.
func (l *login) finish(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	a, err := l.readAttempt(r)
	l.clearCookie(w, "login")
	if err != nil {
		l.fail(w, r, errLoginFailed, err)
		return
	}
	q := r.URL.Query()
	if subtle.ConstantTimeCompare([]byte(q.Get("state")), []byte(a.State)) != 1 {
		l.fail(w, r, errLoginFailed, errors.New("state does not match"))
		return
	}
	if code := q.Get("error"); code != "" {
		l.fail(w, r, errLoginFailed, fmt.Errorf("identity provider answered %q", code))
		return
	}
	p, err := l.discover(r.Context())
	if err != nil {
		l.fail(w, r, errUnavailable, err)
		return
	}
	who, err := l.identify(oidc.ClientContext(r.Context(), l.client), p, q.Get("code"), a)
	if err != nil {
		l.fail(w, r, errLoginFailed, err)
		return
	}
	if !l.allowed(who) {
		if err := l.endAccess(r.Context(), who); err != nil {
			l.fail(w, r, errUnavailable, err)
			return
		}
		l.fail(w, r, errNotAllowed, errors.New("required claim is missing"))
		return
	}
	token, err := l.createSession(r.Context(), who)
	if err != nil {
		l.fail(w, r, errUnavailable, err)
		return
	}
	l.setCookie(w, "session", token, sessionLifetime)
	http.Redirect(w, r, l.home, http.StatusSeeOther)
}

// identity is what the provider says about a user.
type identity struct {
	issuer, subject string
	claims          map[string]any
}

func (l *login) identify(ctx context.Context, p *provider, code string, a attempt) (identity, error) {
	tokens, err := p.oauth.Exchange(ctx, code, oauth2.VerifierOption(a.Verifier))
	if err != nil {
		return identity{}, err
	}
	raw, ok := tokens.Extra("id_token").(string)
	if !ok {
		return identity{}, errors.New("identity provider sent no ID token")
	}
	idToken, err := p.VerifierContext(ctx, &oidc.Config{ClientID: l.cfg.ClientID, Now: l.now}).Verify(ctx, raw)
	if err != nil {
		return identity{}, err
	}
	if subtle.ConstantTimeCompare([]byte(idToken.Nonce), []byte(a.Nonce)) != 1 {
		return identity{}, errors.New("nonce does not match")
	}
	who := identity{issuer: idToken.Issuer, subject: idToken.Subject}
	if err := idToken.Claims(&who.claims); err != nil {
		return identity{}, err
	}
	if p.UserInfoEndpoint() == "" {
		return who, nil
	}
	// Many providers put names and groups only here.
	info, err := p.UserInfo(ctx, oauth2.StaticTokenSource(tokens))
	if err != nil {
		return identity{}, err
	}
	if info.Subject != who.subject {
		return identity{}, errors.New("userinfo is about another user")
	}
	var more map[string]any
	if err := info.Claims(&more); err != nil {
		return identity{}, err
	}
	for name, value := range more {
		if _, signed := who.claims[name]; !signed {
			who.claims[name] = value
		}
	}
	return who, nil
}

// allowed checks the required claim. Providers send groups and roles as one
// string, a list or, like Zitadel, an object with a key per role.
func (l *login) allowed(who identity) bool {
	if l.cfg.RequiredClaim == "" {
		return true
	}
	switch claim := who.claims[l.cfg.RequiredClaim].(type) {
	case string:
		return claim == l.cfg.RequiredValue
	case []any:
		return slices.Contains(claim, any(l.cfg.RequiredValue))
	case map[string]any:
		_, ok := claim[l.cfg.RequiredValue]
		return ok
	}
	return false
}

func (who identity) text(claim string) string {
	s, _ := who.claims[claim].(string)
	return strings.TrimSpace(s)
}

// emailVerified accepts a string too, as some providers send one.
func (who identity) emailVerified() bool {
	verified, _ := who.claims["email_verified"].(bool)
	return verified || who.text("email_verified") == "true"
}

func (l *login) createSession(ctx context.Context, who identity) (token string, err error) {
	email := who.text("email")
	name := who.subject
	for _, candidate := range []string{who.text("name"), who.text("preferred_username"), email} {
		if candidate != "" {
			name = candidate
			break
		}
	}
	if err := l.queries.DeleteExpiredSessions(ctx, l.now()); err != nil {
		return "", err
	}
	user, err := l.queries.SaveUser(ctx, db.SaveUserParams{
		Issuer: who.issuer, Subject: who.subject, Name: name, Email: email, EmailVerified: who.emailVerified(),
	})
	if err != nil {
		return "", err
	}
	token = rand.Text()
	return token, l.queries.CreateSession(ctx, db.CreateSessionParams{
		TokenHash: hashToken(token), UserID: user, ExpiresAt: l.now().Add(sessionLifetime),
	})
}

// endAccess ends all sessions of a user and deletes their API tokens.
func (l *login) endAccess(ctx context.Context, who identity) error {
	return pgx.BeginFunc(ctx, l.pool, func(tx pgx.Tx) error {
		q := l.queries.WithTx(tx)
		if err := q.DeleteUserSessions(ctx, db.DeleteUserSessionsParams{Issuer: who.issuer, Subject: who.subject}); err != nil {
			return err
		}
		user, err := q.FindUser(ctx, db.FindUserParams{Issuer: who.issuer, Subject: who.subject})
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		if err := q.EnterUser(ctx, db.EnterUserParams{UserID: user}); err != nil {
			return err
		}
		if err := q.EnterOwnTenants(ctx, user); err != nil {
			return err
		}
		tokens, err := q.DeleteUserTokens(ctx, user)
		if err != nil {
			return err
		}
		for _, token := range tokens {
			if err := q.Record(ctx, db.RecordParams{
				TenantID: token.TenantID, At: l.now(), UserID: user, Action: string(api.TokenRevokedAtLogin), Object: text(token.Name),
			}); err != nil {
				return err
			}
		}
		return nil
	})
}

// fail sends the browser to the start page, which explains the reason.
func (l *login) fail(w http.ResponseWriter, r *http.Request, reason string, err error) {
	l.log.Warn("login failed", "reason", reason, "error", err)
	http.Redirect(w, r, l.home+"?error="+reason, http.StatusSeeOther)
}

// logoutURL is where a browser goes after its session here has ended. Without
// a logout at the provider, the next click on "Log in" would need no password.
func (l *login) logoutURL(ctx context.Context) string {
	p, err := l.discover(ctx)
	if err != nil {
		l.log.Warn("cannot log out at the identity provider", "error", err)
		return l.home
	}
	u, err := url.Parse(p.endSession)
	if err != nil || p.endSession == "" {
		return l.home
	}
	q := u.Query()
	q.Set("client_id", l.cfg.ClientID)
	q.Set("post_logout_redirect_uri", l.home)
	u.RawQuery = q.Encode()
	return u.String()
}

func (l *login) readAttempt(r *http.Request) (attempt, error) {
	var a attempt
	cookie, err := r.Cookie(l.cookieName("login"))
	if err != nil {
		return a, errors.New("this browser has not started a login")
	}
	value, err := base64.RawURLEncoding.DecodeString(cookie.Value)
	if err != nil {
		return a, err
	}
	if err := json.Unmarshal(value, &a); err != nil {
		return a, err
	}
	if a.State == "" || a.Nonce == "" || a.Verifier == "" {
		return a, errors.New("login cookie is incomplete")
	}
	return a, nil
}

// cookieName adds the prefix with which browsers reject cookies that were set
// by another host or without TLS.
func (l *login) cookieName(name string) string {
	if l.secure {
		return "__Host-demux_" + name
	}
	return "demux_" + name
}

func (l *login) setCookie(w http.ResponseWriter, name, value string, lifetime time.Duration) {
	http.SetCookie(w, &http.Cookie{
		Name:     l.cookieName(name),
		Value:    value,
		Path:     "/",
		MaxAge:   int(lifetime.Seconds()),
		Secure:   l.secure,
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
	})
}

func (l *login) clearCookie(w http.ResponseWriter, name string) {
	l.setCookie(w, name, "", -time.Second)
}

func hashToken(token string) []byte {
	sum := sha256.Sum256([]byte(token))
	return sum[:]
}
