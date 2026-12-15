package media

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"time"

	"github.com/TimeRunis/tr-chat/server/internal/auth"
	"github.com/TimeRunis/tr-chat/server/internal/conversation"
	"github.com/TimeRunis/tr-chat/server/internal/core"
	"github.com/TimeRunis/tr-chat/server/internal/message"
	"github.com/TimeRunis/tr-chat/server/internal/storage"
	"github.com/TimeRunis/tr-chat/server/internal/store"
	"github.com/TimeRunis/tr-chat/server/internal/store/query"
)

func (s *Service) proxyTarget(config, provider, raw, ticket string, until int64) (storage.Driver, storage.Ref, error) {
	if until <= time.Now().UnixMilli() {
		return nil, storage.Ref{}, message.ErrFile
	}
	driver, ref, err := locateObject(s.stores, config, provider, raw)
	if err != nil {
		return nil, ref, err
	}
	if ref.ProxyID != ticket {
		return nil, ref, message.ErrFile
	}
	return driver, ref, nil
}

func detect(src io.ReaderAt, size int64) (string, string, error) {
	var header [512]byte
	n, err := src.ReadAt(header[:], 0)
	if err != nil && err != io.EOF {
		return "", "", ErrStorage
	}
	typ := http.DetectContentType(header[:n])
	if n >= 12 && bytes.Equal(header[4:12], []byte("ftypqt  ")) {
		typ = "video/quicktime"
	}
	hash := sha256.New()
	if _, err := io.CopyN(hash, io.NewSectionReader(src, 0, size), size); err != nil {
		return "", "", ErrStorage
	}
	return typ, hex.EncodeToString(hash.Sum(nil)), nil
}

// Keep a provider's private upload URL in the pending row only, never in the
// proxy response. Retrying completion can reuse the entire local spool.
func storePart(ctx context.Context, driver storage.Driver, ref storage.Ref, src io.ReaderAt, size int64, expires time.Time, save progressWriter) (storage.Ref, error) {
	if d, ok := driver.(storage.ResumableDriver); ok {
		return d.PutResumable(ctx, ref, src, size, func(session storage.UploadSession) error {
			ref.Session = &session
			return save(ref, expires)
		})
	}
	return driver.Put(ctx, ref.Key, src, size)
}

func (s *Service) fileProgress(ctx context.Context, a query.Attachment) progressWriter {
	return s.checkpoint(ctx, a.ObjectRef, func(q *query.Queries, prior, raw string, now, until sql.NullInt64) (int64, error) {
		if err := conversation.VerifyMember(ctx, q, a.UploaderID, a.ConversationID, a.MembershipID); err != nil {
			return 0, err
		}
		return q.SaveFileProgress(ctx, query.SaveFileProgressParams{ID: a.ID, Reserved: prior, Progress: raw, NowMs: now, Until: until})
	})
}

func (s *Service) avatarProgress(ctx context.Context, a query.Avatar, owner avatarOwner, session auth.Session) progressWriter {
	return s.checkpoint(ctx, a.ObjectRef, func(q *query.Queries, prior, raw string, now, until sql.NullInt64) (int64, error) {
		if err := owner.authorize(ctx, q, session); err != nil {
			return 0, err
		}
		return q.SaveAvatarProgress(ctx, query.SaveAvatarProgressParams{ID: a.ID, Reserved: prior, Progress: raw, NowMs: now, Until: until})
	})
}

func (s *Service) PutFile(ctx context.Context, uid, cid int64, clientID, ticket string, chunk Chunk) (Upload, error) {
	if err := s.lockUpload(ticket); err != nil {
		return Upload{}, err
	}
	defer s.uploads.Delete(ticket)
	a, err := s.findUpload(ctx, uid, cid, clientID, "")
	if err != nil {
		return Upload{}, err
	}
	if a.State != "uploading" {
		return Upload{}, message.ErrFile
	}
	driver, reserved, err := s.proxyTarget(a.StorageConfigID, a.Provider, a.ObjectRef, ticket, a.LeaseUntil.Int64)
	if err != nil {
		return Upload{}, err
	}
	size := a.ByteSize.Int64
	if size > s.stores.MaxBytes {
		return Upload{}, ErrTooLarge
	}
	save := s.fileProgress(ctx, a)
	src, next, err := s.stage(ctx, &reserved, size, chunk, save)
	if err != nil {
		return Upload{}, err
	}
	if src == nil {
		u := uploadInfo(a)
		u.Destination = next
		return u, nil
	}
	published := false
	defer func() {
		src.Close()
		if published {
			_ = s.removePart(ticket)
		}
	}()
	typ, checksum, err := detect(src, size)
	if err != nil {
		return Upload{}, err
	}
	if typ != a.MediaType && reserved.DetectedType == "" && a.StorageConfigID == s.stores.Default.ID {
		reserved.Key, err = s.stores.AttachmentKey(typ, uid, cid, time.UnixMilli(a.CreatedAt))
		if err != nil {
			return Upload{}, err
		}
		reserved.DetectedType = typ
		if err = save(reserved, next.ExpiresAt); err != nil {
			return Upload{}, err
		}
	}
	a.MediaType = typ
	a.Sha256 = store.Present(checksum)
	a.IsAnimated = animated(src, size, typ)
	ref, err := storePart(ctx, driver, reserved, src, size, next.ExpiresAt, save)
	if err != nil {
		return Upload{}, ErrStorage
	}
	u, err := s.publishUpload(ctx, a, ref)
	if err == nil {
		published = true
	} else if errors.Is(err, core.ErrMember) || errors.Is(err, core.ErrReadOnly) {
		s.failUpload(a)
	}
	return u, err
}

func (s *Service) PutAvatar(ctx context.Context, session auth.Session, cid int64, clientID, ticket string, chunk Chunk) (Destination, error) {
	if err := s.lockUpload(ticket); err != nil {
		return Destination{}, err
	}
	defer s.uploads.Delete(ticket)
	a, owner, err := s.findAvatar(ctx, session, cid, clientID)
	if err != nil {
		return Destination{}, err
	}
	if a.State != "uploading" {
		return Destination{}, message.ErrFile
	}
	driver, reserved, err := s.proxyTarget(a.StorageConfigID, a.Provider, a.ObjectRef, ticket, a.LeaseUntil.Int64)
	if err != nil {
		return Destination{}, err
	}
	if a.ByteSize > int64(s.stores.Avatars.MaxBytes) {
		return Destination{}, ErrTooLarge
	}
	save := s.avatarProgress(ctx, a, owner, session)
	src, next, err := s.stage(ctx, &reserved, a.ByteSize, chunk, save)
	if err != nil || src == nil {
		return next, err
	}
	published := false
	defer func() {
		src.Close()
		if published {
			_ = s.removePart(ticket)
		}
	}()
	typ, err := s.stores.ValidateAvatar(src, a.ByteSize)
	if errors.Is(err, storage.ErrAvatarBusy) {
		return Destination{}, store.ErrBusy
	}
	if err == nil && (typ != a.MediaType || animated(src, a.ByteSize, typ)) {
		err = storage.ErrAvatarFormat
	}
	if err != nil {
		s.failAvatar(a.ID)
		return Destination{}, err
	}
	ref, err := storePart(ctx, driver, reserved, src, a.ByteSize, next.ExpiresAt, save)
	if err != nil {
		return Destination{}, ErrStorage
	}
	encoded, _ := json.Marshal(ref)
	err = s.changeAvatar(ctx, session, owner, a.ID, string(encoded))
	if err == nil {
		published = true
	} else if ctx.Err() == nil {
		s.failAvatar(a.ID)
	}
	return Destination{}, err
}
