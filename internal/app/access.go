package app

import (
	"context"
	"errors"
	"sync"

	"github.com/google/uuid"

	"github.com/cypherfox/knot-demux/internal/api"
	"github.com/cypherfox/knot-demux/internal/db"
	"github.com/cypherfox/knot-demux/internal/knot"
)

// accessJobs is how many members are checked at once.
const accessJobs = 4

// CheckAccess implements api.StrictServerInterface.
func (s *apiServer) CheckAccess(ctx context.Context, r api.CheckAccessRequestObject) (api.CheckAccessResponseObject, error) {
	var followed []uuid.UUID
	var members []db.ListMemberKeysRow
	err := s.asAdmin(ctx, r.TenantId, func(q *db.Queries) (err error) {
		if followed, err = q.ListFollowedPages(ctx, r.TenantId); err != nil || len(followed) == 0 {
			return err
		}
		if err := q.EnterAccessCheck(ctx, r.TenantId); err != nil {
			return err
		}
		members, err = q.ListMemberKeys(ctx, r.TenantId)
		return err
	})
	if err != nil {
		return nil, err
	}

	me := callerFrom(ctx).user.ID
	out := api.AccessReport{Members: make([]api.MemberAccess, len(members)), Titles: api.TitlesShown}
	hidden := make([][]uuid.UUID, len(members))
	var mine map[uuid.UUID]knot.Page
	var wg sync.WaitGroup
	slots := make(chan struct{}, accessJobs)
	for i, m := range members {
		wg.Go(func() {
			slots <- struct{}{}
			defer func() { <-slots }()
			pages, err := s.memberPages(ctx, m)
			out.Members[i] = api.MemberAccess{UserId: m.ID, Name: m.Name, State: memberState(err), HiddenPages: []api.PageRef{}}
			visible := byID(pages)
			if m.ID == me {
				mine, out.Titles = visible, titles(err)
			}
			for _, page := range followed {
				if _, ok := visible[page]; !ok && err == nil {
					hidden[i] = append(hidden[i], page)
				}
			}
		})
	}
	wg.Wait()
	for i, pages := range hidden {
		for _, page := range pages {
			out.Members[i].HiddenPages = append(out.Members[i].HiddenPages, pageRef(page, mine))
		}
	}
	return api.CheckAccess200JSONResponse(out), nil
}

// memberPages asks Knot what a member can see.
func (s *apiServer) memberPages(ctx context.Context, m db.ListMemberKeysRow) ([]knot.Page, error) {
	if m.Key == nil {
		return nil, errNoKey
	}
	key, err := s.openKey(m.Key, m.ID)
	if err != nil {
		return nil, err
	}
	return s.pages(ctx, key)
}

func memberState(err error) api.MemberAccessState {
	switch {
	case err == nil:
		return api.MemberAccessStateChecked
	case errors.Is(err, errNoKey):
		return api.MemberAccessStateNoKey
	case errors.Is(err, errKeyRejected):
		return api.MemberAccessStateKeyRejected
	}
	return api.MemberAccessStateUnavailable
}
