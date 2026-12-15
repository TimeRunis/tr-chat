package media

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/TimeRunis/tr-chat/server/internal/auth"
	"github.com/TimeRunis/tr-chat/server/internal/conversation"
	"github.com/TimeRunis/tr-chat/server/internal/core"
	"github.com/TimeRunis/tr-chat/server/internal/group"
	"github.com/TimeRunis/tr-chat/server/internal/store"
	"github.com/TimeRunis/tr-chat/server/internal/store/query"
	"github.com/TimeRunis/tr-chat/server/internal/user"
)

type avatarOwner struct {
	group      sql.NullInt64
	membership string
}

func (owner avatarOwner) authorize(ctx context.Context, q *query.Queries, session auth.Session) error {
	_, err := q.ActiveDevice(ctx, query.ActiveDeviceParams{ID: session.DeviceID, UserID: session.ID, ExpiresAt: time.Now().UnixMilli()})
	if errors.Is(err, sql.ErrNoRows) {
		return auth.ErrExpired
	}
	if err == nil && owner.group.Valid {
		err = group.AuthorizeAvatar(ctx, q, session.ID, owner.group.Int64, owner.membership)
	}
	return err
}

// Only the first reservation receives a new object key.
func (s *Service) reserveAvatar(ctx context.Context, session auth.Session, owner avatarOwner, in UploadRequest) (query.Avatar, error) {
	var a query.Avatar
	target := s.stores.Default
	clientID := store.Present(in.ClientID)
	err := s.db.Write(ctx, func(q *query.Queries) error {
		if err := owner.authorize(ctx, q, session); err != nil {
			return err
		}
		var err error

		a, err = q.FindAvatarUpload(ctx, query.FindAvatarUploadParams{UserID: session.ID, ClientUploadID: clientID})
		if err == nil {
			if a.ConversationID != owner.group || a.MembershipID.String != owner.membership || a.DeviceID.Int64 != session.DeviceID || a.MediaType != in.MediaType || a.ByteSize != in.Size {
				return core.ErrConflict
			}
			return nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if err = s.checkQuota(ctx, q, session.ID, in.Size); err != nil {
			return err
		}
		now := time.Now()
		key, err := s.stores.AvatarKey(session.ID, owner.group.Int64, in.MediaType, now)
		if err != nil {
			return err
		}
		raw := reservation(target, key, in.Size)
		a, err = q.StartAvatar(ctx, query.StartAvatarParams{
			UserID: session.ID, ConversationID: owner.group, StorageConfigID: target.ID, Provider: target.Kind, ObjectRef: raw,
			ByteSize: in.Size, MediaType: in.MediaType, CreatedAt: now.UnixMilli(), LeaseUntil: s.reservationExpiry(now, in.Size),
			ClientUploadID: clientID, MembershipID: sql.NullString{String: owner.membership, Valid: owner.group.Valid}, DeviceID: sql.NullInt64{Int64: session.DeviceID, Valid: true},
		})
		return err
	})
	return a, err
}

func (s *Service) DeleteAvatar(ctx context.Context, session auth.Session) (user.User, error) {
	if err := s.changeAvatar(ctx, session, avatarOwner{}, 0, ""); err != nil {
		return user.User{}, err
	}
	return s.users.Profile(ctx, session.ID)
}

func (s *Service) DeleteGroupAvatar(ctx context.Context, session auth.Session, cid int64, membership string) (conversation.Summary, error) {
	owner := avatarOwner{group: sql.NullInt64{Int64: cid, Valid: true}, membership: membership}
	if err := s.changeAvatar(ctx, session, owner, 0, ""); err != nil {
		return conversation.Summary{}, err
	}
	return s.conversations.Summary(ctx, session.ID, cid)
}

// Release the old object and activate its replacement in the same transaction.
// A revoked session cannot overwrite a newer login's avatar after a slow upload.
func (s *Service) changeAvatar(ctx context.Context, session auth.Session, owner avatarOwner, id int64, ref string) error {
	return s.db.WriteEvent(ctx, func(q *query.Queries) error {
		if err := owner.authorize(ctx, q, session); err != nil {
			return err
		}
		var retired int64
		var err error
		if owner.group.Valid {
			retired, err = q.RetireGroupAvatar(ctx, owner.group)
		} else {
			retired, err = q.RetireAvatar(ctx, session.ID)
		}
		if err != nil || retired == 0 && id == 0 {
			return err
		}
		if id != 0 {
			n, err := q.PublishAvatar(ctx, query.PublishAvatarParams{ID: id, UserID: session.ID, ConversationID: owner.group, ObjectRef: ref})
			if err != nil {
				return err
			}
			if n != 1 {
				return ErrStorage
			}
		}
		if owner.group.Valid {
			return conversation.Changed(ctx, q, owner.group.Int64)
		}
		return user.NotifyProfile(ctx, q, session.ID)
	})
}

func (s *Service) Avatar(ctx context.Context, uid, version int64) (Content, error) {
	a, err := s.db.Read.CurrentAvatar(ctx, uid)
	return s.openAvatar(ctx, version, a, err)
}

func (s *Service) GroupAvatar(ctx context.Context, uid, cid, version int64) (Content, error) {
	a, err := s.db.Read.CurrentGroupAvatar(ctx, query.CurrentGroupAvatarParams{ID: cid, UserID: uid})
	return s.openAvatar(ctx, version, a, err)
}

func (s *Service) openAvatar(ctx context.Context, version int64, a query.Avatar, err error) (Content, error) {
	if errors.Is(err, sql.ErrNoRows) || err == nil && version != 0 && a.ID != version {
		return Content{}, core.ErrNotFound
	}
	if err != nil {
		return Content{}, err
	}
	return s.openContent(ctx, a.StorageConfigID, a.Provider, a.ObjectRef, a.ByteSize, a.MediaType, "", false, nil)
}
