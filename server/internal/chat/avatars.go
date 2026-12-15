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

func profile(uid int64, name string, avatar sql.NullInt64) User {
	return User{ID: uid, Name: name, AvatarURL: avatarURL(uid, avatar)}
}

func (s *Service) UploadAvatar(ctx context.Context, stores *storage.Stores, session Session, src io.ReaderAt, size int64) (User, error) {
	data, err := stores.PrepareAvatar(src, size)
	if errors.Is(err, storage.ErrAvatarBusy) {
		return User{}, store.ErrBusy
	}
	if err != nil {
		return User{}, err
	}
	target := stores.Default
	key := target.NewKey("image/png")
	raw, _ := json.Marshal(storage.Ref{Key: key})
	// Record the key before I/O. The cleanup worker can reclaim interrupted uploads.
	var id int64
	err = s.db.Write(ctx, func(q *query.Queries) error {
		used, err := q.StorageUsage(ctx, session.ID)
		if err != nil {
			return err
		}
		if used > stores.Quota-int64(len(data)) {
			return ErrQuota
		}
		now := time.Now()
		id, err = q.StartAvatar(ctx, query.StartAvatarParams{
			UserID: session.ID, StorageConfigID: target.ID, Provider: target.Kind, ObjectRef: string(raw),
			ByteSize: int64(len(data)), CreatedAt: now.UnixMilli(), LeaseUntil: millis(now.Add(stores.Timeout + time.Minute)),
		})
		return err
	})
	if err != nil {
		return User{}, err
	}
	ref, err := target.Driver.Put(ctx, key, bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return User{}, ErrStorage
	}
	encoded, _ := json.Marshal(ref)
	return s.changeAvatar(ctx, session, id, string(encoded))
}

func (s *Service) DeleteAvatar(ctx context.Context, session Session) (User, error) {
	return s.changeAvatar(ctx, session, 0, "")
}

// Release the old object and activate its replacement in the same transaction.
// A revoked session cannot overwrite a newer login's avatar after a slow upload.
func (s *Service) changeAvatar(ctx context.Context, session Session, id int64, ref string) (User, error) {
	err := s.db.Write(ctx, func(q *query.Queries) error {
		_, err := q.ActiveDevice(ctx, query.ActiveDeviceParams{ID: session.DeviceID, UserID: session.ID, ExpiresAt: time.Now().UnixMilli()})
		if errors.Is(err, sql.ErrNoRows) {
			return ErrExpired
		}
		if err != nil {
			return err
		}
		retired, err := q.RetireAvatar(ctx, session.ID)
		if err != nil || retired == 0 && id == 0 {
			return err
		}
		if id != 0 {
			n, err := q.PublishAvatar(ctx, query.PublishAvatarParams{ID: id, UserID: session.ID, ObjectRef: ref})
			if err != nil {
				return err
			}
			if n != 1 {
				return ErrStorage
			}
		}
		return notifyProfile(ctx, q, session.ID)
	})
	if err != nil {
		return User{}, err
	}
	s.signal()
	return s.Profile(ctx, session.ID)
}

func (s *Service) Avatar(ctx context.Context, stores *storage.Stores, uid, version int64) (io.ReadCloser, int64, error) {
	a, err := s.db.Read.CurrentAvatar(ctx, uid)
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
	var a query.UserAvatar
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
