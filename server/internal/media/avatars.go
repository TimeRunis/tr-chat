package media

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"time"

	"github.com/TimeRunis/tr-chat/server/internal/auth"
	"github.com/TimeRunis/tr-chat/server/internal/conversation"
	"github.com/TimeRunis/tr-chat/server/internal/core"
	"github.com/TimeRunis/tr-chat/server/internal/group"
	"github.com/TimeRunis/tr-chat/server/internal/storage"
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

func (s *Service) UploadAvatar(ctx context.Context, session auth.Session, src io.ReaderAt, size int64) (user.User, error) {
	if err := s.uploadAvatar(ctx, session, avatarOwner{}, src, size); err != nil {
		return user.User{}, err
	}
	return s.users.Profile(ctx, session.ID)
}

func (s *Service) UploadGroupAvatar(ctx context.Context, session auth.Session, cid int64, membership string, src io.ReaderAt, size int64) (conversation.Summary, error) {
	owner := avatarOwner{group: sql.NullInt64{Int64: cid, Valid: true}, membership: membership}
	if err := group.AuthorizeAvatar(ctx, s.db.Read, session.ID, cid, membership); err != nil {
		return conversation.Summary{}, err
	}
	if err := s.uploadAvatar(ctx, session, owner, src, size); err != nil {
		return conversation.Summary{}, err
	}
	return s.conversations.Summary(ctx, session.ID, cid)
}

func (s *Service) uploadAvatar(ctx context.Context, session auth.Session, owner avatarOwner, src io.ReaderAt, size int64) error {
	target := s.stores.Default
	if target.Driver == nil {
		return ErrStorage
	}
	data, err := s.stores.PrepareAvatar(src, size)
	if errors.Is(err, storage.ErrAvatarBusy) {
		return store.ErrBusy
	}
	if err != nil {
		return err
	}
	var key string
	// Record the key before I/O. The cleanup worker can reclaim interrupted uploads.
	var id int64
	err = s.db.Write(ctx, func(q *query.Queries) error {
		if err := owner.authorize(ctx, q, session); err != nil {
			return err
		}
		if err := s.checkQuota(ctx, q, session.ID, int64(len(data))); err != nil {
			return err
		}
		now := time.Now()
		var err error
		key, err = s.stores.AvatarKey(session.ID, owner.group.Int64, now)
		if err != nil {
			return err
		}
		raw, _ := json.Marshal(storage.Ref{Key: key})
		id, err = q.StartAvatar(ctx, query.StartAvatarParams{
			UserID: session.ID, ConversationID: owner.group, StorageConfigID: target.ID, Provider: target.Kind, ObjectRef: string(raw),
			ByteSize: int64(len(data)), CreatedAt: now.UnixMilli(), LeaseUntil: store.Millis(now.Add(s.stores.Timeout + time.Minute)),
		})
		return err
	})
	if err != nil {
		return err
	}
	ref, err := target.Driver.Put(ctx, key, bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return ErrStorage
	}
	encoded, _ := json.Marshal(ref)
	return s.changeAvatar(ctx, session, owner, id, string(encoded))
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

func (s *Service) Avatar(ctx context.Context, uid, version int64) (io.ReadCloser, int64, error) {
	a, err := s.db.Read.CurrentAvatar(ctx, uid)
	return openAvatar(ctx, s.stores, version, a, err)
}

func (s *Service) GroupAvatar(ctx context.Context, uid, cid, version int64) (io.ReadCloser, int64, error) {
	a, err := s.db.Read.CurrentGroupAvatar(ctx, query.CurrentGroupAvatarParams{ID: cid, UserID: uid})
	return openAvatar(ctx, s.stores, version, a, err)
}

func openAvatar(ctx context.Context, stores *storage.Stores, version int64, a query.Avatar, err error) (io.ReadCloser, int64, error) {
	if errors.Is(err, sql.ErrNoRows) || err == nil && version != 0 && a.ID != version {
		return nil, 0, core.ErrNotFound
	}
	if err != nil {
		return nil, 0, err
	}
	driver, ref, err := locateObject(stores, a.StorageConfigID, a.Provider, a.ObjectRef)
	if err != nil {
		return nil, 0, err
	}
	body, err := driver.Open(ctx, ref, a.ByteSize)
	if err != nil {
		return nil, 0, ErrStorage
	}
	return body, a.ByteSize, nil
}
