package app

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/cypherfox/knot-demux/internal/api"
	"github.com/cypherfox/knot-demux/internal/db"
)

const maxTokenLength = 4096

var errNoSink = &apiError{http.StatusNotFound, "there is no such sink"}

// checkName returns the name of a tenant or sink without surrounding spaces.
func checkName(name string) (string, error) {
	name = strings.TrimSpace(name)
	if n := utf8.RuneCountInString(name); n < 1 || n > 100 || strings.ContainsFunc(name, unicode.IsControl) {
		return "", &apiError{http.StatusBadRequest, "the name must have 1 to 100 characters, all on one line"}
	}
	return name, nil
}

func (s *apiServer) checkURL(ctx context.Context, raw string) (string, error) {
	url, err := s.receivers.Check(ctx, raw)
	if err != nil {
		return "", &apiError{http.StatusBadRequest, err.Error()}
	}
	return url, nil
}

// checkToken accepts what fits into an HTTP header.
func checkToken(token string) (string, error) {
	token = strings.TrimSpace(token)
	if len(token) > maxTokenLength || strings.ContainsFunc(token, func(r rune) bool { return r < ' ' || r > '~' }) {
		return "", &apiError{http.StatusBadRequest, fmt.Sprintf("the token must be printable ASCII with at most %d characters", maxTokenLength)}
	}
	return token, nil
}

// seal encrypts the token of a sink. No token is stored as NULL.
func (s *apiServer) seal(token string, sink uuid.UUID) []byte {
	if token == "" {
		return nil
	}
	return s.secrets.Seal(token, tokenOwner(sink))
}

func tokenOwner(sink uuid.UUID) string { return "sink " + sink.String() }

// ListSinks implements api.StrictServerInterface.
func (s *apiServer) ListSinks(ctx context.Context, r api.ListSinksRequestObject) (api.ListSinksResponseObject, error) {
	out := api.ListSinks200JSONResponse{}
	err := s.asMember(ctx, r.TenantId, func(q *db.Queries, _ caller, _ db.GetTenantRow) error {
		rows, err := q.ListSinks(ctx, db.ListSinksParams{TenantID: r.TenantId, Outage: s.outage()})
		for _, row := range rows {
			out = append(out, apiSink(db.GetSinkRow(row)))
		}
		return err
	})
	return out, err
}

// CreateSink implements api.StrictServerInterface.
func (s *apiServer) CreateSink(ctx context.Context, r api.CreateSinkRequestObject) (api.CreateSinkResponseObject, error) {
	// First of all, so that outsiders learn nothing and trigger no DNS lookups.
	if err := s.checkMember(ctx, r.TenantId); err != nil {
		return nil, err
	}
	sink := db.GetSinkRow{ID: uuid.New(), Type: string(r.Body.Type)}
	var token string
	var err error
	if sink.Name, err = checkName(r.Body.Name); err != nil {
		return nil, err
	}
	if !r.Body.Type.Valid() {
		return nil, &apiError{http.StatusBadRequest, "the type must be knot-websocket"}
	}
	if r.Body.Token != nil {
		if token, err = checkToken(*r.Body.Token); err != nil {
			return nil, err
		}
	}
	if sink.Url, err = s.checkURL(ctx, r.Body.Url); err != nil {
		return nil, err
	}
	sink.HasToken = token != ""
	err = s.asMember(ctx, r.TenantId, func(q *db.Queries, _ caller, _ db.GetTenantRow) error {
		// Requests for the same tenant take turns, so the limit holds.
		if err := q.LockTenant(ctx, r.TenantId); err != nil {
			return err
		}
		n, err := q.CountSinks(ctx, r.TenantId)
		if err != nil {
			return err
		}
		if n >= int64(s.maxSinks) {
			return &apiError{http.StatusConflict, fmt.Sprintf("the tenant has reached the limit of %d sinks", s.maxSinks)}
		}
		if err := q.CreateSink(ctx, db.CreateSinkParams{
			ID: sink.ID, TenantID: r.TenantId, Name: sink.Name, Type: sink.Type, Url: sink.Url,
			Token: s.seal(token, sink.ID),
		}); err != nil {
			return err
		}
		return s.record(ctx, q, r.TenantId, api.SinkCreated, db.RecordParams{Object: text(sink.Name)})
	})
	return api.CreateSink201JSONResponse(apiSink(sink)), err
}

// GetSink implements api.StrictServerInterface.
func (s *apiServer) GetSink(ctx context.Context, r api.GetSinkRequestObject) (api.GetSinkResponseObject, error) {
	var sink db.GetSinkRow
	err := s.asMember(ctx, r.TenantId, func(q *db.Queries, _ caller, _ db.GetTenantRow) (err error) {
		sink, err = q.GetSink(ctx, db.GetSinkParams{TenantID: r.TenantId, ID: r.SinkId, Outage: s.outage()})
		if errors.Is(err, pgx.ErrNoRows) {
			err = errNoSink
		}
		return err
	})
	return api.GetSink200JSONResponse(apiSink(sink)), err
}

// ChangeSink implements api.StrictServerInterface.
func (s *apiServer) ChangeSink(ctx context.Context, r api.ChangeSinkRequestObject) (api.ChangeSinkResponseObject, error) {
	if err := s.checkMember(ctx, r.TenantId); err != nil {
		return nil, err
	}
	var name, url, token string
	var err error
	if r.Body.Name != nil {
		if name, err = checkName(*r.Body.Name); err != nil {
			return nil, err
		}
	}
	if r.Body.Token != nil {
		if token, err = checkToken(*r.Body.Token); err != nil {
			return nil, err
		}
	}
	if r.Body.Url != nil {
		if url, err = s.checkURL(ctx, *r.Body.Url); err != nil {
			return nil, err
		}
	}
	var out api.Sink
	err = s.asMember(ctx, r.TenantId, func(q *db.Queries, _ caller, _ db.GetTenantRow) error {
		sink, err := q.LockSink(ctx, db.LockSinkParams{TenantID: r.TenantId, ID: r.SinkId})
		if errors.Is(err, pgx.ErrNoRows) {
			return errNoSink
		}
		if err != nil {
			return err
		}
		var oldName string
		var changed []string
		if r.Body.Name != nil && name != sink.Name {
			oldName, sink.Name = sink.Name, name
			changed = append(changed, string(api.Name))
		}
		moved := r.Body.Token != nil || (r.Body.Url != nil && url != sink.Url)
		if r.Body.Url != nil && url != sink.Url {
			// Otherwise a member could read the stored token by having it
			// sent to a receiver of their own.
			if sink.Token != nil && r.Body.Token == nil {
				return &apiError{http.StatusBadRequest, "a new URL needs the token again: enter it, or remove the stored one"}
			}
			sink.Url = url
			changed = append(changed, string(api.Url))
		}
		if r.Body.Token != nil {
			if token != "" || sink.Token != nil {
				changed = append(changed, string(api.Token))
			}
			sink.Token = s.seal(token, sink.ID)
		}
		if err := q.ChangeSink(ctx, db.ChangeSinkParams{
			TenantID: r.TenantId, ID: sink.ID, Name: sink.Name, Url: sink.Url, Token: sink.Token,
		}); err != nil {
			return err
		}
		if len(changed) > 0 {
			if err := s.record(ctx, q, r.TenantId, api.SinkChanged, db.RecordParams{
				Object: text(sink.Name), OldName: text(oldName), Changed: changed,
			}); err != nil {
				return err
			}
		}
		if moved {
			// The status was about another receiver.
			if err := q.ForgetSinkConnections(ctx, db.ForgetSinkConnectionsParams{TenantID: r.TenantId, SinkID: sink.ID}); err != nil {
				return err
			}
			if err := q.ForgetSinkActivity(ctx, db.ForgetSinkActivityParams{TenantID: r.TenantId, SinkID: sink.ID}); err != nil {
				return err
			}
		}
		row, err := q.GetSink(ctx, db.GetSinkParams{TenantID: r.TenantId, ID: sink.ID, Outage: s.outage()})
		out = apiSink(row)
		return err
	})
	return api.ChangeSink200JSONResponse(out), err
}

// DeleteSink implements api.StrictServerInterface.
func (s *apiServer) DeleteSink(ctx context.Context, r api.DeleteSinkRequestObject) (api.DeleteSinkResponseObject, error) {
	err := s.asMember(ctx, r.TenantId, func(q *db.Queries, _ caller, _ db.GetTenantRow) error {
		name, err := q.DeleteSink(ctx, db.DeleteSinkParams{TenantID: r.TenantId, ID: r.SinkId})
		if errors.Is(err, pgx.ErrNoRows) {
			return errNoSink
		}
		if err != nil {
			return err
		}
		return s.record(ctx, q, r.TenantId, api.SinkDeleted, db.RecordParams{Object: text(name)})
	})
	return api.DeleteSink204Response{}, err
}

func apiSink(s db.GetSinkRow) api.Sink {
	status := api.SinkStatus{State: api.Disconnected, LastError: textPtr(s.LastError)}
	switch {
	case s.Reports == 0:
		status.State = api.Connecting
	case s.Connections == s.Reports:
		status.State = api.Connected
	case s.Connections > 0:
		status.State = api.Partly
	}
	if s.LastErrorAt.Valid {
		status.LastErrorAt = &s.LastErrorAt.Time
	}
	if s.LastDeliveryAt.Valid {
		status.LastDeliveryAt = &s.LastDeliveryAt.Time
	}
	return api.Sink{Id: s.ID, Name: s.Name, Type: api.SinkType(s.Type), Url: s.Url, HasToken: s.HasToken, Status: status, PausedPages: int(s.PausedPages)}
}

func textPtr(t pgtype.Text) *string {
	if !t.Valid {
		return nil
	}
	return &t.String
}
