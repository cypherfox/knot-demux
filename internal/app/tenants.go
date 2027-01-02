package app

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/mail"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/cypherfox/knot-demux/internal/api"
	"github.com/cypherfox/knot-demux/internal/db"
)

const invitationLifetime = 14 * 24 * time.Hour

var (
	errNoTenant     = &apiError{http.StatusNotFound, "there is no such tenant"}
	errNoMember     = &apiError{http.StatusNotFound, "there is no such member"}
	errNoInvitation = &apiError{http.StatusNotFound, "there is no such invitation"}
	errNotAdmin     = &apiError{http.StatusForbidden, "only admins of the tenant can do this"}
	errLastAdmin    = &apiError{http.StatusConflict, "a tenant needs an admin: make another member admin first, or delete the tenant"}
)

// asUser runs queries on tenant data. Row-level security limits them to the
// tenants the caller belongs to and the invitations to the caller. Nothing is
// saved if do returns an error.
func (s *apiServer) asUser(ctx context.Context, do func(q *db.Queries, me caller) error) error {
	me := callerFrom(ctx)
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		q := s.queries.WithTx(tx)
		if err := q.EnterUser(ctx, db.EnterUserParams{UserID: me.user.ID, VerifiedEmail: me.verifiedEmail()}); err != nil {
			return err
		}
		if me.byToken() {
			if err := q.EnterOneTenant(ctx, db.EnterOneTenantParams{UserID: me.user.ID, TenantID: me.onlyTenant}); err != nil {
				return err
			}
		} else if err := q.EnterOwnTenants(ctx, me.user.ID); err != nil {
			return err
		}
		return do(q, me)
	})
}

// asMember is asUser for one tenant. Callers who don't belong to it get the
// same answer as for a tenant that doesn't exist.
func (s *apiServer) asMember(ctx context.Context, id uuid.UUID, do func(q *db.Queries, me caller, tenant db.GetTenantRow) error) error {
	return s.asUser(ctx, func(q *db.Queries, me caller) error {
		if me.byToken() && id != me.onlyTenant {
			return errNoTenant
		}
		tenant, err := q.GetTenant(ctx, db.GetTenantParams{ID: id, UserID: me.user.ID})
		if errors.Is(err, pgx.ErrNoRows) {
			return errNoTenant
		}
		if err != nil {
			return err
		}
		return do(q, me, tenant)
	})
}

// checkMember refuses callers who don't belong to the tenant.
func (s *apiServer) checkMember(ctx context.Context, id uuid.UUID) error {
	return s.asMember(ctx, id, func(*db.Queries, caller, db.GetTenantRow) error { return nil })
}

// changeMembers is asMember for changes that depend on who is an admin. They
// take turns, so that two admins can't remove each other at the same time.
func (s *apiServer) changeMembers(ctx context.Context, id uuid.UUID, do func(q *db.Queries, me caller, tenant db.GetTenantRow) error) error {
	return s.asMember(ctx, id, func(q *db.Queries, me caller, _ db.GetTenantRow) error {
		if err := q.LockTenant(ctx, id); err != nil {
			return err
		}
		// The caller's role may have changed while waiting for the lock.
		tenant, err := q.GetTenant(ctx, db.GetTenantParams{ID: id, UserID: me.user.ID})
		if errors.Is(err, pgx.ErrNoRows) {
			return errNoTenant
		}
		if err != nil {
			return err
		}
		return do(q, me, tenant)
	})
}

// asAdmin is changeMembers for admins only.
func (s *apiServer) asAdmin(ctx context.Context, id uuid.UUID, do func(q *db.Queries) error) error {
	return s.changeMembers(ctx, id, func(q *db.Queries, _ caller, tenant db.GetTenantRow) error {
		if tenant.Role != string(api.RoleAdmin) {
			return errNotAdmin
		}
		return do(q)
	})
}

// verifiedEmail is the address that invitations to the caller are sent to, or
// empty if the identity provider has not verified it.
func (c caller) verifiedEmail() string {
	if !c.user.EmailVerified {
		return ""
	}
	return normalizeEmail(c.user.Email)
}

func normalizeEmail(email string) string {
	return strings.ToLower(strings.TrimSpace(email))
}

// ListTenants implements api.StrictServerInterface.
func (s *apiServer) ListTenants(ctx context.Context, _ api.ListTenantsRequestObject) (api.ListTenantsResponseObject, error) {
	out := api.ListTenants200JSONResponse{}
	err := s.asUser(ctx, func(q *db.Queries, me caller) error {
		rows, err := q.ListTenants(ctx, me.user.ID)
		for _, row := range rows {
			out = append(out, apiTenant(db.GetTenantRow(row)))
		}
		return err
	})
	return out, err
}

// CreateTenant implements api.StrictServerInterface.
func (s *apiServer) CreateTenant(ctx context.Context, r api.CreateTenantRequestObject) (api.CreateTenantResponseObject, error) {
	name, err := checkName(r.Body.Name)
	if err != nil {
		return nil, err
	}
	tenant := db.GetTenantRow{ID: uuid.New(), Name: name, Role: string(api.RoleAdmin)}
	err = s.asUser(ctx, func(q *db.Queries, me caller) error {
		// Requests of the same user take turns, so the limit holds.
		if err := q.LockUser(ctx, me.user.ID); err != nil {
			return err
		}
		created, err := q.CountCreatedTenants(ctx, me.user.ID)
		if err != nil {
			return err
		}
		if created >= int64(s.maxTenants) {
			return &apiError{http.StatusConflict, fmt.Sprintf("you have reached the limit of %d created tenants", s.maxTenants)}
		}
		if err := q.EnterTenant(ctx, tenant.ID); err != nil {
			return err
		}
		if err := q.CreateTenant(ctx, db.CreateTenantParams{ID: tenant.ID, Name: name}); err != nil {
			return err
		}
		if err := q.RecordTenantCreation(ctx, db.RecordTenantCreationParams{TenantID: tenant.ID, UserID: me.user.ID}); err != nil {
			return err
		}
		if err := q.AddMember(ctx, db.AddMemberParams{TenantID: tenant.ID, UserID: me.user.ID, Role: tenant.Role}); err != nil {
			return err
		}
		return s.record(ctx, q, tenant.ID, api.TenantCreated, db.RecordParams{Object: text(name)})
	})
	return api.CreateTenant201JSONResponse(apiTenant(tenant)), err
}

// GetTenant implements api.StrictServerInterface.
func (s *apiServer) GetTenant(ctx context.Context, r api.GetTenantRequestObject) (api.GetTenantResponseObject, error) {
	var out api.Tenant
	err := s.asMember(ctx, r.TenantId, func(_ *db.Queries, _ caller, tenant db.GetTenantRow) error {
		out = apiTenant(tenant)
		return nil
	})
	return api.GetTenant200JSONResponse(out), err
}

// DeleteTenant implements api.StrictServerInterface.
func (s *apiServer) DeleteTenant(ctx context.Context, r api.DeleteTenantRequestObject) (api.DeleteTenantResponseObject, error) {
	err := s.asAdmin(ctx, r.TenantId, func(q *db.Queries) error {
		return q.DeleteTenant(ctx, r.TenantId)
	})
	return api.DeleteTenant204Response{}, err
}

// ListMembers implements api.StrictServerInterface.
func (s *apiServer) ListMembers(ctx context.Context, r api.ListMembersRequestObject) (api.ListMembersResponseObject, error) {
	out := api.ListMembers200JSONResponse{}
	err := s.asMember(ctx, r.TenantId, func(q *db.Queries, _ caller, _ db.GetTenantRow) error {
		rows, err := q.ListMembers(ctx, r.TenantId)
		for _, row := range rows {
			out = append(out, apiMember(db.GetMemberRow(row)))
		}
		return err
	})
	return out, err
}

// ChangeMember implements api.StrictServerInterface.
func (s *apiServer) ChangeMember(ctx context.Context, r api.ChangeMemberRequestObject) (api.ChangeMemberResponseObject, error) {
	var member db.GetMemberRow
	err := s.asAdmin(ctx, r.TenantId, func(q *db.Queries) (err error) {
		if !r.Body.Role.Valid() {
			return &apiError{http.StatusBadRequest, "the role must be admin or member"}
		}
		if member, err = getMember(ctx, q, r.TenantId, r.UserId); err != nil {
			return err
		}
		if r.Body.Role != api.RoleAdmin {
			if err := keepAdmin(ctx, q, r.TenantId, member); err != nil {
				return err
			}
		}
		if member.Role == string(r.Body.Role) {
			return nil
		}
		member.Role = string(r.Body.Role)
		if err := q.ChangeRole(ctx, db.ChangeRoleParams{TenantID: r.TenantId, UserID: r.UserId, Role: member.Role}); err != nil {
			return err
		}
		return s.record(ctx, q, r.TenantId, api.RoleChanged, db.RecordParams{Object: text(member.Name), Role: text(member.Role)})
	})
	return api.ChangeMember200JSONResponse(apiMember(member)), err
}

// RemoveMember implements api.StrictServerInterface.
func (s *apiServer) RemoveMember(ctx context.Context, r api.RemoveMemberRequestObject) (api.RemoveMemberResponseObject, error) {
	err := s.changeMembers(ctx, r.TenantId, func(q *db.Queries, me caller, tenant db.GetTenantRow) error {
		if r.UserId != me.user.ID && tenant.Role != string(api.RoleAdmin) {
			return errNotAdmin
		}
		member, err := getMember(ctx, q, r.TenantId, r.UserId)
		if err != nil {
			return err
		}
		if err := keepAdmin(ctx, q, r.TenantId, member); err != nil {
			return err
		}
		if err := q.RemoveMember(ctx, db.RemoveMemberParams{TenantID: r.TenantId, UserID: r.UserId}); err != nil {
			return err
		}
		if r.UserId == me.user.ID {
			return s.record(ctx, q, r.TenantId, api.MemberLeft, db.RecordParams{})
		}
		return s.record(ctx, q, r.TenantId, api.MemberRemoved, db.RecordParams{Object: text(member.Name)})
	})
	return api.RemoveMember204Response{}, err
}

func getMember(ctx context.Context, q *db.Queries, tenant, user uuid.UUID) (db.GetMemberRow, error) {
	member, err := q.GetMember(ctx, db.GetMemberParams{TenantID: tenant, UserID: user})
	if errors.Is(err, pgx.ErrNoRows) {
		err = errNoMember
	}
	return member, err
}

// keepAdmin refuses to go on if the tenant has no admin besides member.
func keepAdmin(ctx context.Context, q *db.Queries, tenant uuid.UUID, member db.GetMemberRow) error {
	if member.Role != string(api.RoleAdmin) {
		return nil
	}
	others, err := q.CountOtherAdmins(ctx, db.CountOtherAdminsParams{TenantID: tenant, UserID: member.ID})
	if err == nil && others == 0 {
		err = errLastAdmin
	}
	return err
}

// ListTenantInvitations implements api.StrictServerInterface.
func (s *apiServer) ListTenantInvitations(ctx context.Context, r api.ListTenantInvitationsRequestObject) (api.ListTenantInvitationsResponseObject, error) {
	out := api.ListTenantInvitations200JSONResponse{}
	err := s.asAdmin(ctx, r.TenantId, func(q *db.Queries) error {
		rows, err := q.ListTenantInvitations(ctx, db.ListTenantInvitationsParams{TenantID: r.TenantId, Now: s.login.now()})
		for _, row := range rows {
			out = append(out, api.TenantInvitation{Id: row.ID, Email: row.Email, ExpiresAt: row.ExpiresAt})
		}
		return err
	})
	return out, err
}

// CreateInvitation implements api.StrictServerInterface.
func (s *apiServer) CreateInvitation(ctx context.Context, r api.CreateInvitationRequestObject) (api.CreateInvitationResponseObject, error) {
	var out api.CreateInvitation201JSONResponse
	err := s.asAdmin(ctx, r.TenantId, func(q *db.Queries) error {
		email := normalizeEmail(r.Body.Email)
		// The comparison rules out forms like "Bob <bob@example.com>".
		if parsed, err := mail.ParseAddress(email); err != nil || parsed.Address != email || len(email) > 254 {
			return &apiError{http.StatusBadRequest, "enter one email address, such as name@example.com"}
		}
		member, err := q.IsMemberEmail(ctx, db.IsMemberEmailParams{TenantID: r.TenantId, Email: email})
		if err != nil {
			return err
		}
		if member {
			return &apiError{http.StatusConflict, "the holder of this address is already a member"}
		}
		row, err := q.SaveInvitation(ctx, db.SaveInvitationParams{
			TenantID: r.TenantId, Email: email, ExpiresAt: s.login.now().Add(invitationLifetime),
		})
		if err != nil {
			return err
		}
		out = api.CreateInvitation201JSONResponse{Id: row.ID, Email: row.Email, ExpiresAt: row.ExpiresAt}
		return s.record(ctx, q, r.TenantId, api.MemberInvited, db.RecordParams{Object: text(row.Email)})
	})
	return out, err
}

// WithdrawInvitation implements api.StrictServerInterface.
func (s *apiServer) WithdrawInvitation(ctx context.Context, r api.WithdrawInvitationRequestObject) (api.WithdrawInvitationResponseObject, error) {
	err := s.asAdmin(ctx, r.TenantId, func(q *db.Queries) error {
		email, err := q.WithdrawInvitation(ctx, db.WithdrawInvitationParams{TenantID: r.TenantId, ID: r.InvitationId})
		if errors.Is(err, pgx.ErrNoRows) {
			return errNoInvitation
		}
		if err != nil {
			return err
		}
		return s.record(ctx, q, r.TenantId, api.InvitationWithdrawn, db.RecordParams{Object: text(email)})
	})
	return api.WithdrawInvitation204Response{}, err
}

// ListMyInvitations implements api.StrictServerInterface.
func (s *apiServer) ListMyInvitations(ctx context.Context, _ api.ListMyInvitationsRequestObject) (api.ListMyInvitationsResponseObject, error) {
	out := api.ListMyInvitations200JSONResponse{}
	err := s.asUser(ctx, func(q *db.Queries, me caller) error {
		if me.verifiedEmail() == "" {
			return nil
		}
		rows, err := q.ListInvitationsTo(ctx, db.ListInvitationsToParams{Email: me.verifiedEmail(), Now: s.login.now()})
		for _, row := range rows {
			out = append(out, api.MyInvitation{Id: row.ID, TenantName: row.TenantName, ExpiresAt: row.ExpiresAt})
		}
		return err
	})
	return out, err
}

// AcceptInvitation implements api.StrictServerInterface.
func (s *apiServer) AcceptInvitation(ctx context.Context, r api.AcceptInvitationRequestObject) (api.AcceptInvitationResponseObject, error) {
	var out api.Tenant
	err := s.asUser(ctx, func(q *db.Queries, me caller) error {
		id, err := s.takeInvitation(ctx, q, me, r.InvitationId)
		if err != nil {
			return err
		}
		if err := q.AddMember(ctx, db.AddMemberParams{TenantID: id, UserID: me.user.ID, Role: string(api.RoleMember)}); err != nil {
			return err
		}
		if err := s.record(ctx, q, id, api.MemberJoined, db.RecordParams{}); err != nil {
			return err
		}
		tenant, err := q.GetTenant(ctx, db.GetTenantParams{ID: id, UserID: me.user.ID})
		out = apiTenant(tenant)
		return err
	})
	return api.AcceptInvitation200JSONResponse(out), err
}

// DeclineInvitation implements api.StrictServerInterface.
func (s *apiServer) DeclineInvitation(ctx context.Context, r api.DeclineInvitationRequestObject) (api.DeclineInvitationResponseObject, error) {
	err := s.asUser(ctx, func(q *db.Queries, me caller) error {
		id, err := s.takeInvitation(ctx, q, me, r.InvitationId)
		if err != nil {
			return err
		}
		return s.record(ctx, q, id, api.InvitationDeclined, db.RecordParams{Object: text(me.verifiedEmail())})
	})
	return api.DeclineInvitation204Response{}, err
}

// takeInvitation deletes an open invitation to the caller, and enters and
// returns its tenant.
func (s *apiServer) takeInvitation(ctx context.Context, q *db.Queries, me caller, id uuid.UUID) (uuid.UUID, error) {
	if me.verifiedEmail() == "" {
		return uuid.Nil, errNoInvitation
	}
	tenant, err := q.TakeInvitation(ctx, db.TakeInvitationParams{ID: id, Email: me.verifiedEmail(), Now: s.login.now()})
	if errors.Is(err, pgx.ErrNoRows) {
		return uuid.Nil, errNoInvitation
	}
	if err != nil {
		return uuid.Nil, err
	}
	return tenant, q.EnterTenant(ctx, tenant)
}

func apiTenant(t db.GetTenantRow) api.Tenant {
	return api.Tenant{Id: t.ID, Name: t.Name, Role: api.Role(t.Role)}
}

func apiMember(m db.GetMemberRow) api.Member {
	return api.Member{UserId: m.ID, Name: m.Name, Email: m.Email, Role: api.Role(m.Role)}
}
