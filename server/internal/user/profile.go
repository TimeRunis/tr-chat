package user

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode"

	"github.com/TimeRunis/tr-chat/server/internal/core"
	"github.com/TimeRunis/tr-chat/server/internal/store"
	"github.com/TimeRunis/tr-chat/server/internal/store/query"
	"golang.org/x/text/unicode/norm"
)

type Service struct {
	db *store.DB
}

func New(db *store.DB) *Service {
	return &Service{db: db}
}

type User struct {
	ID        int64  `json:"userId,string"`
	Name      string `json:"displayName"`
	AvatarURL string `json:"avatarUrl,omitempty"`
	Online    *bool  `json:"online,omitempty"`
}

func AccountKey(a string) string {
	return strings.Map(func(r rune) rune {
		if r >= 'A' && r <= 'Z' {
			return r + 'a' - 'A'
		}
		return r
	}, norm.NFC.String(strings.TrimSpace(a)))
}

func AvatarURL(uid int64, id sql.NullInt64) string {
	if !id.Valid {
		return ""
	}
	return fmt.Sprintf("/api/v1/users/%d/avatar?v=%d", uid, id.Int64)
}

func FromRow(uid int64, name string, avatar sql.NullInt64) User {
	return User{ID: uid, Name: name, AvatarURL: AvatarURL(uid, avatar)}
}

func (s *Service) Lookup(ctx context.Context, account string) (User, error) {
	if AccountKey(account) == "" || len(account) > 128 {
		return User{}, core.ErrInvalid
	}
	row, err := s.db.Read.UserByAccount(ctx, AccountKey(account))
	if errors.Is(err, sql.ErrNoRows) {
		return User{}, core.ErrNotFound
	}
	return FromRow(row.ID, row.DisplayName, row.AvatarID), err
}

func (s *Service) CanSeePresence(ctx context.Context, viewer, uid int64) (bool, error) {
	if viewer == uid {
		return true, nil
	}
	_, err := s.db.Read.SharedConversation(ctx, query.SharedConversationParams{ViewerID: viewer, PeerID: uid})
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

func (s *Service) PresencePeers(ctx context.Context, uid int64) ([]int64, error) {
	return s.db.Read.PresencePeers(ctx, uid)
}

func NotifyProfile(ctx context.Context, q *query.Queries, uid int64) error {
	now := time.Now().UnixMilli()
	if err := q.NotifyProfile(ctx, query.NotifyProfileParams{Uid: uid, Ts: now}); err != nil {
		return err
	}
	return q.NotifyRosterChange(ctx, query.NotifyRosterChangeParams{Uid: uid, Ts: now})
}

func (s *Service) Profile(ctx context.Context, uid int64) (User, error) {
	row, err := s.db.Read.Profile(ctx, uid)
	if errors.Is(err, sql.ErrNoRows) {
		return User{}, core.ErrNotFound
	}
	return FromRow(row.ID, row.DisplayName, row.AvatarID), err
}

func (s *Service) RenameSelf(ctx context.Context, uid int64, name string) (User, error) {
	name = strings.TrimSpace(name)
	if name == "" || len(name) > 256 || strings.IndexFunc(name, unicode.IsControl) >= 0 {
		return User{}, core.ErrInvalid
	}
	err := s.db.WriteEvent(ctx, func(q *query.Queries) error {
		old, err := q.DisplayName(ctx, uid)
		if err != nil || old == name {
			return err
		}
		if err = q.SetDisplayName(ctx, query.SetDisplayNameParams{ID: uid, DisplayName: name}); err != nil {
			return err
		}
		return NotifyProfile(ctx, q, uid)
	})
	if err != nil {
		return User{}, err
	}
	return s.Profile(ctx, uid)
}
