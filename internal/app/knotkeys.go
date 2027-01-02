package app

import (
	"context"
	"errors"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/oapi-codegen/runtime/types"

	"github.com/cypherfox/knot-demux/internal/api"
	"github.com/cypherfox/knot-demux/internal/db"
	"github.com/cypherfox/knot-demux/internal/knot"
)

// pageSource reads pages with the permissions of a key's owner. Knot accepts
// no tokens of the identity provider yet; see ADR 0001.
type pageSource interface {
	Pages(ctx context.Context, key string) ([]knot.Page, error)
}

var (
	errNoKey          = &apiError{http.StatusConflict, "add your Knot key first"}
	errKeyRejected    = &apiError{http.StatusConflict, "Knot no longer accepts your key: add a new one"}
	errKnotNoAnswer   = &apiError{http.StatusBadGateway, "Knot is not responding: try again in a moment"}
	knotKeyCharacters = regexp.MustCompile(`^knot_[A-Za-z0-9_-]+$`)
)

// warnDays is how many days before its expiry date a key causes a warning.
const warnDays = 14

// loadKey returns the caller's Knot key, errNoKey or errKeyRejected.
func (s *apiServer) loadKey(ctx context.Context, q *db.Queries, me caller) (string, error) {
	row, err := q.GetKnotKey(ctx, me.user.ID)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", errNoKey
	}
	if err != nil {
		return "", err
	}
	return s.openKey(row.Key, me.user.ID)
}

// openKey decrypts a user's Knot key, or returns errKeyRejected.
func (s *apiServer) openKey(sealed []byte, user uuid.UUID) (string, error) {
	key, err := s.secrets.Open(sealed, keyOwner(user))
	if err != nil {
		// The user can solve this by entering the key again.
		s.log.Error("cannot decrypt a Knot key", "user", user, "error", err)
		return "", errKeyRejected
	}
	return key, nil
}

// usableKey is loadKey with what users may know about their key in keyErr.
func (s *apiServer) usableKey(ctx context.Context, q *db.Queries, me caller) (key string, keyErr, err error) {
	key, err = s.loadKey(ctx, q, me)
	if errors.Is(err, errNoKey) || errors.Is(err, errKeyRejected) {
		return "", err, nil
	}
	return key, nil, err
}

func keyOwner(user uuid.UUID) string { return "knot key of user " + user.String() }

// pages asks Knot what the owner of a stored key can see. All errors may be
// shown to the user.
func (s *apiServer) pages(ctx context.Context, key string) ([]knot.Page, error) {
	pages, err := s.knot.Pages(ctx, key)
	if errors.Is(err, knot.ErrKeyRejected) || errors.Is(err, knot.ErrNoReadScope) {
		return nil, errKeyRejected
	}
	if err != nil {
		s.log.Warn("cannot read pages from Knot", "error", err)
		return nil, errKnotNoAnswer
	}
	return pages, nil
}

// GetKnotKey implements api.StrictServerInterface.
func (s *apiServer) GetKnotKey(ctx context.Context, _ api.GetKnotKeyRequestObject) (api.GetKnotKeyResponseObject, error) {
	var out api.KnotKey
	err := s.asUser(ctx, func(q *db.Queries, me caller) error {
		row, err := q.GetKnotKey(ctx, me.user.ID)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		out = s.apiKnotKey(row.ExpiresOn)
		return err
	})
	return api.GetKnotKey200JSONResponse(out), err
}

// SetKnotKey implements api.StrictServerInterface.
func (s *apiServer) SetKnotKey(ctx context.Context, r api.SetKnotKeyRequestObject) (api.SetKnotKeyResponseObject, error) {
	refuse := func(reason string) (api.SetKnotKeyResponseObject, error) {
		return nil, &apiError{http.StatusBadRequest, reason}
	}
	key := strings.TrimSpace(r.Body.Key)
	// Keeps passwords and other secrets that are pasted here from being sent.
	if len(key) > 512 || !knotKeyCharacters.MatchString(key) {
		return refuse("this is not a Knot key: it must start with knot_")
	}
	never := r.Body.NeverExpires != nil && *r.Body.NeverExpires
	if never == (r.Body.ExpiresOn != nil) {
		return refuse("enter the date on which the key expires, or that it never expires")
	}
	var expires pgtype.Date
	if !never {
		if r.Body.ExpiresOn.Before(s.today()) {
			return refuse("the expiry date is in the past")
		}
		expires = pgtype.Date{Time: r.Body.ExpiresOn.Time, Valid: true}
	}
	asked := s.login.now()
	switch _, err := s.knot.Pages(ctx, key); {
	case errors.Is(err, knot.ErrKeyRejected):
		return refuse("Knot does not accept this key")
	case errors.Is(err, knot.ErrNoReadScope):
		return refuse("the key needs the read scope: create one with that scope only")
	case err != nil:
		s.log.Warn("cannot check a key with Knot", "error", err)
		return nil, errKnotNoAnswer
	}
	err := s.asUser(ctx, func(q *db.Queries, me caller) error {
		if err := q.SaveKnotKey(ctx, db.SaveKnotKeyParams{
			UserID: me.user.ID, Key: s.secrets.Seal(key, keyOwner(me.user.ID)), ExpiresOn: expires,
		}); err != nil {
			return err
		}
		// A rejection of the previous key no longer counts.
		_, err := q.SavePageList(ctx, db.SavePageListParams{UserID: me.user.ID, AskedAt: asked})
		return err
	})
	return api.SetKnotKey200JSONResponse(s.apiKnotKey(expires)), err
}

// DeleteKnotKey implements api.StrictServerInterface.
func (s *apiServer) DeleteKnotKey(ctx context.Context, _ api.DeleteKnotKeyRequestObject) (api.DeleteKnotKeyResponseObject, error) {
	err := s.asUser(ctx, func(q *db.Queries, me caller) error { return q.DeleteKnotKey(ctx, me.user.ID) })
	return api.DeleteKnotKey204Response{}, err
}

// ListPages implements api.StrictServerInterface.
func (s *apiServer) ListPages(ctx context.Context, _ api.ListPagesRequestObject) (api.ListPagesResponseObject, error) {
	var key string
	err := s.asUser(ctx, func(q *db.Queries, me caller) (err error) {
		key, err = s.loadKey(ctx, q, me)
		return err
	})
	if err != nil {
		return nil, err
	}
	pages, err := s.pages(ctx, key)
	out := api.ListPages200JSONResponse{}
	for _, p := range pages {
		out = append(out, api.Page{
			Id: p.ID, ParentId: p.ParentID, ParentHidden: p.ParentHidden, Title: p.Title, Icon: optional(p.Icon),
		})
	}
	return out, err
}

func (s *apiServer) today() time.Time { return s.login.now().UTC().Truncate(24 * time.Hour) }

func (s *apiServer) apiKnotKey(expires pgtype.Date) api.KnotKey {
	out := api.KnotKey{Stored: true}
	if expires.Valid {
		out.ExpiresOn = &types.Date{Time: expires.Time}
		warning := api.Soon
		switch today := s.today(); {
		case expires.Time.Before(today):
			warning = api.Expired
			fallthrough
		case !expires.Time.After(today.AddDate(0, 0, warnDays)):
			out.ExpiryWarning = &warning
		}
	}
	return out
}

// optional leaves out empty strings.
func optional(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}
