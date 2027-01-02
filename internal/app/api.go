package app

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/cypherfox/knot-demux/internal/api"
	"github.com/cypherfox/knot-demux/internal/db"
	"github.com/cypherfox/knot-demux/internal/receiver"
	"github.com/cypherfox/knot-demux/internal/secret"
)

// apiServer implements the operations of api/openapi.yaml.
type apiServer struct {
	login   *login
	queries *db.Queries
	pool    *pgxpool.Pool
	log     *slog.Logger
	// maxTenants limits how many existing tenants one user has created.
	maxTenants       int
	maxSinks         int // per tenant
	receivers        receiver.Rules
	secrets          *secret.Box
	maxSubscriptions int // per sink
	knot             pageSource
}

// apiError is an error that the caller may see.
type apiError struct {
	status  int
	message string
}

func (e *apiError) Error() string { return e.message }

const maxRequestBody = 1 << 20

// caller is the user of an API request, who is logged in or has created the API
// token that it presents.
type caller struct {
	user      db.GetSessionUserRow
	tokenHash []byte // of the session
	csrfToken string
	// onlyTenant is the tenant of the API token, or zero for a session.
	onlyTenant uuid.UUID
	tokenName  string // of the API token
}

func (c caller) byToken() bool { return c.onlyTenant != uuid.Nil }

type callerKey struct{}

func callerFrom(ctx context.Context) caller {
	return ctx.Value(callerKey{}).(caller)
}

func (s *apiServer) handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, _ *http.Request) {
		writeError(w, http.StatusNotFound, "not found")
	})
	strict := api.NewStrictHandlerWithOptions(s, []api.StrictMiddlewareFunc{limitTokens}, api.StrictHTTPServerOptions{
		RequestErrorHandlerFunc: badRequest,
		ResponseErrorHandlerFunc: func(w http.ResponseWriter, _ *http.Request, err error) {
			var known *apiError
			if errors.As(err, &known) {
				writeError(w, known.status, known.message)
				return
			}
			s.internalError(w, err)
		},
	})
	return s.authenticate(api.HandlerWithOptions(strict, api.StdHTTPServerOptions{
		BaseURL: "/api", BaseRouter: mux, ErrorHandlerFunc: badRequest,
	}))
}

func badRequest(w http.ResponseWriter, _ *http.Request, err error) {
	writeError(w, http.StatusBadRequest, err.Error())
}

// authenticate guards the whole API, including paths that do not exist, so a
// new operation cannot be left open by mistake.
func (s *apiServer) authenticate(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		if token, ok := bearerToken(r); ok {
			c, err := s.tokenCaller(r.Context(), token)
			if errors.Is(err, errBadToken) {
				writeError(w, errBadToken.status, errBadToken.message)
				return
			}
			if err != nil {
				s.internalError(w, err)
				return
			}
			serveAs(next, w, r, c)
			return
		}
		cookie, err := r.Cookie(s.login.cookieName("session"))
		if err != nil {
			writeError(w, http.StatusUnauthorized, "log in first")
			return
		}
		c := caller{tokenHash: hashToken(cookie.Value), csrfToken: csrfToken(cookie.Value)}
		c.user, err = s.queries.GetSessionUser(r.Context(), db.GetSessionUserParams{
			TokenHash: c.tokenHash, Now: s.login.now(),
		})
		if errors.Is(err, pgx.ErrNoRows) {
			writeError(w, http.StatusUnauthorized, "log in first")
			return
		}
		if err != nil {
			s.internalError(w, err)
			return
		}
		if r.Method != http.MethodGet && r.Method != http.MethodHead &&
			!hmac.Equal([]byte(r.Header.Get("X-CSRF-Token")), []byte(c.csrfToken)) {
			writeError(w, http.StatusForbidden, "the X-CSRF-Token header is missing or wrong")
			return
		}
		serveAs(next, w, r, c)
	})
}

func serveAs(next http.Handler, w http.ResponseWriter, r *http.Request, c caller) {
	r.Body = http.MaxBytesReader(w, r.Body, maxRequestBody)
	next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), callerKey{}, c)))
}

// csrfToken derives the token from the session's, so it needs no storage, and
// knowing it does not reveal the session.
func csrfToken(sessionToken string) string {
	mac := hmac.New(sha256.New, []byte(sessionToken))
	mac.Write([]byte("csrf"))
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

func (s *apiServer) internalError(w http.ResponseWriter, err error) {
	s.log.Error("API request failed", "error", err)
	writeError(w, http.StatusInternalServerError, "internal error")
}

func writeError(w http.ResponseWriter, status int, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(api.Error{Error: message})
}

// GetSession implements api.StrictServerInterface.
func (s *apiServer) GetSession(ctx context.Context, _ api.GetSessionRequestObject) (api.GetSessionResponseObject, error) {
	c := callerFrom(ctx)
	return api.GetSession200JSONResponse{
		User: api.User{
			Id: c.user.ID, Name: c.user.Name, Email: c.user.Email, EmailVerified: c.verifiedEmail() != "",
		},
		CsrfToken: c.csrfToken,
	}, nil
}

// DeleteSession implements api.StrictServerInterface.
func (s *apiServer) DeleteSession(ctx context.Context, _ api.DeleteSessionRequestObject) (api.DeleteSessionResponseObject, error) {
	if err := s.queries.DeleteSession(ctx, callerFrom(ctx).tokenHash); err != nil {
		return nil, err
	}
	return loggedOut{
		DeleteSession200JSONResponse: api.DeleteSession200JSONResponse{RedirectUrl: s.login.logoutURL(ctx)},
		login:                        s.login,
	}, nil
}

// loggedOut also removes the session cookie.
type loggedOut struct {
	api.DeleteSession200JSONResponse
	login *login
}

func (o loggedOut) VisitDeleteSessionResponse(w http.ResponseWriter) error {
	o.login.clearCookie(w, "session")
	return o.DeleteSession200JSONResponse.VisitDeleteSessionResponse(w)
}
