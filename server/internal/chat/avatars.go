package chat

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/TimeRunis/tr-chat/server/internal/storage"
	"github.com/TimeRunis/tr-chat/server/internal/store"
	"github.com/TimeRunis/tr-chat/server/internal/store/query"
)

func avatarURL(uid int64, id sql.NullInt64) string {
	if !id.Valid {
		return ""
	}
	return fmt.Sprintf("/api/v1/users/%d/avatar?v=%d", uid, id.Int64)
}

func groupAvatarURL(cid int64, id sql.NullInt64) string {
	if !id.Valid {
		return ""
	}
	return fmt.Sprintf("/api/v1/conversations/%d/avatar?v=%d", cid, id.Int64)
}

func profile(uid int64, name string, avatar sql.NullInt64) User {
	return User{ID: uid, Name: name, AvatarURL: avatarURL(uid, avatar)}
}

type avatarOwner struct {
	group      sql.NullInt64
	membership string
}

func (owner avatarOwner) authorize(ctx context.Context, q *query.Queries, session Session) error {
	_, err := q.ActiveDevice(ctx, query.ActiveDeviceParams{ID: session.DeviceID, UserID: session.ID, ExpiresAt: time.Now().UnixMilli()})
	if errors.Is(err, sql.ErrNoRows) {
		return ErrExpired
	}
	if err == nil && owner.group.Valid {
		_, err = authorizedActor(ctx, q, session.ID, owner.group.Int64, owner.membership, setGroupAvatar)
	}
	return err
}

func (s *Service) UploadAvatar(ctx context.Context, stores *storage.Stores, session Session, src io.ReaderAt, size int64) (User, error) {
	if err := s.uploadAvatar(ctx, stores, session, avatarOwner{}, src, size); err != nil {
		return User{}, err
	}
	return s.Profile(ctx, session.ID)
}

func (s *Service) UploadGroupAvatar(ctx context.Context, stores *storage.Stores, session Session, cid int64, membership string, src io.ReaderAt, size int64) (Summary, error) {
	owner := avatarOwner{group: sql.NullInt64{Int64: cid, Valid: true}, membership: membership}
	if _, err := authorizedActor(ctx, s.db.Read, session.ID, cid, membership, setGroupAvatar); err != nil {
		return Summary{}, err
	}
	if err := s.uploadAvatar(ctx, stores, session, owner, src, size); err != nil {
		return Summary{}, err
	}
	return s.summary(ctx, session.ID, cid)
}

func (s *Service) uploadAvatar(ctx context.Context, stores *storage.Stores, session Session, owner avatarOwner, src io.ReaderAt, size int64) error {
	data, err := stores.PrepareAvatar(src, size)
	if errors.Is(err, storage.ErrAvatarBusy) {
		return store.ErrBusy
	}
	if err != nil {
		return err
	}
	target := stores.Default
	var key string
	// Record the key before I/O. The cleanup worker can reclaim interrupted uploads.
	var id int64
	err = s.db.Write(ctx, func(q *query.Queries) error {
		if err := owner.authorize(ctx, q, session); err != nil {
			return err
		}
		used, err := q.StorageUsage(ctx, session.ID)
		if err != nil {
			return err
		}
		if used > stores.Quota-int64(len(data)) {
			return ErrQuota
		}
		now := time.Now()
		key, err = stores.AvatarKey(session.ID, owner.group.Int64, now)
		if err != nil {
			return err
		}
		raw, _ := json.Marshal(storage.Ref{Key: key})
		id, err = q.StartAvatar(ctx, query.StartAvatarParams{
			UserID: session.ID, ConversationID: owner.group, StorageConfigID: target.ID, Provider: target.Kind, ObjectRef: string(raw),
			ByteSize: int64(len(data)), CreatedAt: now.UnixMilli(), LeaseUntil: millis(now.Add(stores.Timeout + time.Minute)),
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

func (s *Service) DeleteAvatar(ctx context.Context, session Session) (User, error) {
	if err := s.changeAvatar(ctx, session, avatarOwner{}, 0, ""); err != nil {
		return User{}, err
	}
	return s.Profile(ctx, session.ID)
}

func (s *Service) DeleteGroupAvatar(ctx context.Context, session Session, cid int64, membership string) (Summary, error) {
	owner := avatarOwner{group: sql.NullInt64{Int64: cid, Valid: true}, membership: membership}
	if err := s.changeAvatar(ctx, session, owner, 0, ""); err != nil {
		return Summary{}, err
	}
	return s.summary(ctx, session.ID, cid)
}

// Release the old object and activate its replacement in the same transaction.
// A revoked session cannot overwrite a newer login's avatar after a slow upload.
func (s *Service) changeAvatar(ctx context.Context, session Session, owner avatarOwner, id int64, ref string) error {
	err := s.db.Write(ctx, func(q *query.Queries) error {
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
			return changed(ctx, q, owner.group.Int64)
		}
		return notifyProfile(ctx, q, session.ID)
	})
	if err == nil {
		s.signal()
	}
	return err
}

func (s *Service) Avatar(ctx context.Context, stores *storage.Stores, uid, version int64) (io.ReadCloser, int64, error) {
	a, err := s.db.Read.CurrentAvatar(ctx, uid)
	return openAvatar(ctx, stores, version, a, err)
}

func (s *Service) GroupAvatar(ctx context.Context, stores *storage.Stores, uid, cid, version int64) (io.ReadCloser, int64, error) {
	a, err := s.db.Read.CurrentGroupAvatar(ctx, query.CurrentGroupAvatarParams{ID: cid, UserID: uid})
	return openAvatar(ctx, stores, version, a, err)
}

func openAvatar(ctx context.Context, stores *storage.Stores, version int64, a query.Avatar, err error) (io.ReadCloser, int64, error) {
	if errors.Is(err, sql.ErrNoRows) || err == nil && version != 0 && a.ID != version {
		return nil, 0, ErrNotFound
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

func (s *Service) cleanAvatar(ctx context.Context, stores *storage.Stores) (bool, error) {
	var a query.Avatar
	err := s.db.Write(ctx, func(q *query.Queries) error {
		var err error
		now := time.Now()
		a, err = q.ClaimExpiredAvatar(ctx, query.ClaimExpiredAvatarParams{NowMs: millis(now), Until: millis(now.Add(stores.Timeout + time.Minute))})
		return err
	})
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	driver, ref, err := locateObject(stores, a.StorageConfigID, a.Provider, a.ObjectRef)
	if err != nil {
		return true, err
	}
	timeout, cancel := context.WithTimeout(ctx, stores.Timeout)
	defer cancel()
	if err := driver.Delete(timeout, ref); err != nil {
		return true, err
	}
	return true, s.db.Write(ctx, func(q *query.Queries) error { return q.DeleteAvatarRecord(ctx, a.ID) })
}
