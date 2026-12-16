package message

import (
	"context"
	"database/sql"
	"errors"
	"math"
	"slices"
	"strconv"

	"github.com/TimeRunis/tr-chat/server/internal/core"
	"github.com/TimeRunis/tr-chat/server/internal/store/query"
)

func (s *Service) History(ctx context.Context, uid, cid, before, after, limit int64) (core.Page[Message], error) {
	var out core.Page[Message]
	if !core.ValidLimit(limit) || before < 0 || after < -1 || before > 0 && after >= 0 {
		return out, core.ErrInvalid
	}
	member, err := s.db.Read.Member(ctx, query.MemberParams{ConversationID: cid, UserID: uid})
	if errors.Is(err, sql.ErrNoRows) {
		return out, core.ErrNotFound
	}
	if err != nil {
		return out, err
	}
	var rows []query.Message
	if after >= 0 {
		rows, err = s.db.Read.Newer(ctx, query.NewerParams{ConversationID: cid, StartSeq: member.VisibleFromSeq, AfterSeq: after, ViewerMembership: member.MembershipID, PageSize: limit + 1})
	} else {
		if before == 0 {
			before = math.MaxInt64
		}
		rows, err = s.db.Read.Older(ctx, query.OlderParams{ConversationID: cid, StartSeq: member.VisibleFromSeq, BeforeSeq: before, ViewerMembership: member.MembershipID, PageSize: limit + 1})
	}
	if err != nil {
		return out, err
	}
	items := make([]Message, len(rows))
	for i, row := range rows {
		items[i] = FromRow(row)
	}
	out = core.TrimPage(items, limit, func(m Message) string { return strconv.FormatInt(m.Seq, 10) })
	if after < 0 {
		slices.Reverse(out.Items)
	}
	return out, s.populatePage(ctx, out.Items)
}

func (s *Service) populatePage(ctx context.Context, items []Message) error {
	var files []*Message
	for i := range items {
		if items[i].File != nil {
			files = append(files, &items[i])
		}
	}
	return s.PopulateFiles(ctx, files)
}

// Changes returns only the current version of a changed message, never old content.
func (s *Service) Changes(ctx context.Context, uid, cid, after, limit int64) (core.Page[Message], error) {
	var out core.Page[Message]
	if cid < 1 || after < 0 || !core.ValidLimit(limit) {
		return out, core.ErrInvalid
	}
	member, err := s.db.Read.Member(ctx, query.MemberParams{ConversationID: cid, UserID: uid})
	if errors.Is(err, sql.ErrNoRows) {
		return out, core.ErrNotFound
	}
	if err != nil {
		return out, err
	}
	rows, err := s.db.Read.MessageChanges(ctx, query.MessageChangesParams{
		Cid: cid, StartSeq: member.VisibleFromSeq, ViewerMembership: member.MembershipID,
		AfterChange: after, PageSize: limit + 1,
	})
	if err != nil {
		return out, err
	}
	items := make([]Message, len(rows))
	for i, row := range rows {
		items[i] = FromRow(row)
	}
	out = core.TrimPage(items, limit, func(m Message) string { return strconv.FormatInt(m.ChangeSeq, 10) })
	return out, s.populatePage(ctx, out.Items)
}
