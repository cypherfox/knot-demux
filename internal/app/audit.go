package app

import (
	"context"
	"log/slog"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/cypherfox/knot-demux/internal/api"
	"github.com/cypherfox/knot-demux/internal/db"
	"github.com/cypherfox/knot-demux/internal/knot"
)

const (
	auditLifetime  = 90 * 24 * time.Hour
	auditTidyEvery = time.Hour
	auditPage      = 100 // entries per answer
)

// record adds to the audit log what the caller changes in this transaction.
// The entry needs an action and what that is about.
func (s *apiServer) record(ctx context.Context, q *db.Queries, tenant uuid.UUID, action api.AuditEntryAction, e db.RecordParams) error {
	me := callerFrom(ctx)
	e.TenantID, e.At, e.UserID, e.TokenName, e.Action = tenant, s.login.now(), me.user.ID, text(me.tokenName), string(action)
	return q.Record(ctx, e)
}

// text stores an empty string as NULL.
func text(s string) pgtype.Text { return pgtype.Text{String: s, Valid: s != ""} }

// ListAuditLog implements api.StrictServerInterface.
func (s *apiServer) ListAuditLog(ctx context.Context, r api.ListAuditLogRequestObject) (api.ListAuditLogResponseObject, error) {
	var rows []db.ListAuditLogRow
	var key string
	var keyErr error
	err := s.asAdmin(ctx, r.TenantId, func(q *db.Queries) (err error) {
		p := db.ListAuditLogParams{TenantID: r.TenantId, Since: s.login.now().Add(-auditLifetime), AtMost: auditPage + 1}
		if r.Params.Before != nil {
			p.Before = pgtype.Int8{Int64: *r.Params.Before, Valid: true}
		}
		if rows, err = q.ListAuditLog(ctx, p); err != nil {
			return err
		}
		key, keyErr, err = s.usableKey(ctx, q, callerFrom(ctx))
		return err
	})
	if err != nil {
		return nil, err
	}
	out := api.ListAuditLog200JSONResponse{Entries: []api.AuditEntry{}, More: len(rows) > auditPage, Titles: api.TitlesShown}
	rows = rows[:min(len(rows), auditPage)]
	var visible map[uuid.UUID]knot.Page
	for _, row := range rows {
		if row.PageID.Valid && visible == nil {
			var pages []knot.Page
			if keyErr == nil {
				pages, keyErr = s.pages(ctx, key)
			}
			visible, out.Titles = byID(pages), titles(keyErr)
		}
		out.Entries = append(out.Entries, apiAuditEntry(row, visible))
	}
	return out, nil
}

func apiAuditEntry(row db.ListAuditLogRow, visible map[uuid.UUID]knot.Page) api.AuditEntry {
	e := api.AuditEntry{
		Id: row.ID, At: row.At, User: row.UserName, ApiToken: textPtr(row.TokenName),
		Action: api.AuditEntryAction(row.Action), Object: textPtr(row.Object), OldName: textPtr(row.OldName),
	}
	if len(row.Changed) > 0 {
		var changed []api.AuditEntryChanged
		for _, c := range row.Changed {
			changed = append(changed, api.AuditEntryChanged(c))
		}
		e.Changed = &changed
	}
	if row.PageID.Valid {
		page := pageRef(row.PageID.Bytes, visible)
		e.Page = &page
	}
	if row.Subtree.Valid {
		e.Subtree = &row.Subtree.Bool
	}
	if row.Role.Valid {
		role := api.Role(row.Role.String)
		e.Role = &role
	}
	return e
}

// pageRef names a page, with its title only if it is visible.
func pageRef(id uuid.UUID, visible map[uuid.UUID]knot.Page) api.PageRef {
	ref := api.PageRef{PageId: id}
	if p, ok := visible[id]; ok {
		ref.Title, ref.Icon = &p.Title, optional(p.Icon)
	}
	return ref
}

func byID(pages []knot.Page) map[uuid.UUID]knot.Page {
	out := make(map[uuid.UUID]knot.Page, len(pages))
	for _, p := range pages {
		out[p.ID] = p
	}
	return out
}

// tidyAuditLog removes old entries at once and then regularly, until ctx ends.
func tidyAuditLog(ctx context.Context, store *routeStore, now func() time.Time, log *slog.Logger) {
	ticker := time.NewTicker(auditTidyEvery)
	defer ticker.Stop()
	for {
		err := store.write(ctx, func(q *db.Queries) error { return q.DeleteOldRecords(ctx, now().Add(-auditLifetime)) })
		if err != nil && ctx.Err() == nil {
			log.Warn("cannot remove old entries of the audit log", "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}
