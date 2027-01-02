package app

import (
	"context"
	"crypto/rand"
	"errors"
	"net/http"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/cypherfox/knot-demux/internal/api"
	"github.com/cypherfox/knot-demux/internal/db"
)

// tokenPrefix lets people and secret scanners recognize an API token.
const tokenPrefix = "demux_"

var (
	errNoToken  = &apiError{http.StatusNotFound, "there is no such API token"}
	errBadToken = &apiError{http.StatusUnauthorized, "the API token is not valid, or no longer"}
	errNotByAPI = &apiError{http.StatusForbidden, "an API token can only manage sinks and their subscriptions"}
)

// forTokens has the operations that accept API tokens, as api/openapi.yaml
// says. All others refuse them, so a new operation is not open by mistake.
var forTokens = map[string]bool{
	"ListSinks": true, "CreateSink": true, "GetSink": true, "ChangeSink": true, "DeleteSink": true,
	"ListSubscriptions": true, "ChangeSubscriptions": true,
}

func limitTokens(next api.StrictHandlerFunc, operation string) api.StrictHandlerFunc {
	return func(ctx context.Context, w http.ResponseWriter, r *http.Request, request any) (any, error) {
		if callerFrom(ctx).byToken() && !forTokens[operation] {
			return nil, errNotByAPI
		}
		return next(ctx, w, r, request)
	}
}

// bearerToken returns the token of the Authorization header. Browsers never
// send one by themselves, so such requests need no CSRF token.
func bearerToken(r *http.Request) (token string, ok bool) {
	scheme, token, _ := strings.Cut(r.Header.Get("Authorization"), " ")
	return strings.TrimSpace(token), strings.EqualFold(scheme, "Bearer")
}

// tokenCaller returns the member for whom an API token acts.
func (s *apiServer) tokenCaller(ctx context.Context, token string) (caller, error) {
	var row db.GetTokenUserRow
	hash := hashToken(token)
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) (err error) {
		q := s.queries.WithTx(tx)
		if err := q.EnterToken(ctx, hash); err != nil {
			return err
		}
		row, err = q.GetTokenUser(ctx, hash)
		return err
	})
	if errors.Is(err, pgx.ErrNoRows) {
		err = errBadToken
	}
	return caller{
		user:       db.GetSessionUserRow{ID: row.ID, Name: row.Name, Email: row.Email, EmailVerified: row.EmailVerified},
		onlyTenant: row.TenantID,
		tokenName:  row.TokenName,
	}, err
}

// ListApiTokens implements api.StrictServerInterface.
func (s *apiServer) ListApiTokens(ctx context.Context, r api.ListApiTokensRequestObject) (api.ListApiTokensResponseObject, error) {
	out := api.ListApiTokens200JSONResponse{}
	err := s.asMember(ctx, r.TenantId, func(q *db.Queries, me caller, tenant db.GetTenantRow) error {
		rows, err := q.ListApiTokens(ctx, db.ListApiTokensParams{
			TenantID: r.TenantId, UserID: me.user.ID, OfAll: tenant.Role == string(api.RoleAdmin),
		})
		for _, row := range rows {
			out = append(out, api.ApiToken{Id: row.ID, Name: row.Name, CreatedBy: row.CreatedBy, CreatedAt: row.CreatedAt})
		}
		return err
	})
	return out, err
}

// CreateApiToken implements api.StrictServerInterface.
func (s *apiServer) CreateApiToken(ctx context.Context, r api.CreateApiTokenRequestObject) (api.CreateApiTokenResponseObject, error) {
	token := tokenPrefix + rand.Text()
	var id uuid.UUID
	err := s.asMember(ctx, r.TenantId, func(q *db.Queries, me caller, _ db.GetTenantRow) error {
		name, err := checkName(r.Body.Name)
		if err != nil {
			return err
		}
		id, err = q.CreateApiToken(ctx, db.CreateApiTokenParams{
			TenantID: r.TenantId, UserID: me.user.ID, Name: name, TokenHash: hashToken(token),
		})
		if err != nil {
			return err
		}
		return s.record(ctx, q, r.TenantId, api.TokenCreated, db.RecordParams{Object: text(name)})
	})
	return api.CreateApiToken201JSONResponse{Id: id, Token: token}, err
}

// RevokeApiToken implements api.StrictServerInterface.
func (s *apiServer) RevokeApiToken(ctx context.Context, r api.RevokeApiTokenRequestObject) (api.RevokeApiTokenResponseObject, error) {
	err := s.asMember(ctx, r.TenantId, func(q *db.Queries, me caller, tenant db.GetTenantRow) error {
		name, err := q.RevokeApiToken(ctx, db.RevokeApiTokenParams{
			TenantID: r.TenantId, ID: r.TokenId, UserID: me.user.ID, OfAll: tenant.Role == string(api.RoleAdmin),
		})
		if errors.Is(err, pgx.ErrNoRows) {
			return errNoToken
		}
		if err != nil {
			return err
		}
		return s.record(ctx, q, r.TenantId, api.TokenRevoked, db.RecordParams{Object: text(name)})
	})
	return api.RevokeApiToken204Response{}, err
}
