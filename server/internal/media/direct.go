package media

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/TimeRunis/tr-chat/server/internal/core"
	"github.com/TimeRunis/tr-chat/server/internal/message"
	"github.com/TimeRunis/tr-chat/server/internal/storage"
	"github.com/TimeRunis/tr-chat/server/internal/store"
	"github.com/google/uuid"
)

// Destination describes one upload. The HTTP layer builds same-origin URLs.
type Destination struct {
	Offset    int64
	Ticket    string
	Session   *storage.UploadSession
	ExpiresAt time.Time
}

func (s *Service) reservationExpiry(now time.Time, size int64) sql.NullInt64 {
	if s.stores.Default.Upload.UsesDirect(size) {
		return store.Millis(now.Add(s.stores.Timeout + time.Minute))
	}
	return store.Millis(now.Add(s.stores.ResumeTTL))
}

func reservation(target storage.Target, key string, size int64) string {
	ref := storage.Ref{Key: key}
	if !target.Upload.UsesDirect(size) {
		ref.ProxyID = uuid.NewString()
	}
	raw, _ := json.Marshal(ref)
	return string(raw)
}

// Beginning and resuming use the same operation. Never expose the private
// session of a proxied upload, even when all bytes have reached this server.
func (s *Service) destination(ctx context.Context, config, provider, raw string, size int64, until sql.NullInt64, save progressWriter) (Destination, error) {
	d, ref, err := locateObject(s.stores, config, provider, raw)
	if err != nil {
		return Destination{}, err
	}
	expires := time.UnixMilli(until.Int64).UTC()
	if !expires.After(time.Now()) {
		return Destination{}, message.ErrFile
	}
	if ref.ProxyID != "" {
		return Destination{Offset: ref.Offset, Ticket: ref.ProxyID, ExpiresAt: expires}, nil
	}
	driver, ok := d.(storage.DirectDriver)
	if !ok || ref.Key == "" {
		return Destination{}, ErrStorage
	}
	lock := "direct:" + ref.Key
	if _, loaded := s.uploads.LoadOrStore(lock, struct{}{}); loaded {
		return Destination{}, store.ErrBusy
	}
	defer s.uploads.Delete(lock)
	if ref.Session != nil {
		pos, expiry, err := driver.Progress(ctx, *ref.Session, size)
		switch {
		case err == nil:
			if !expiry.Equal(ref.Session.ExpiresAt) {
				ref.Session.ExpiresAt = expiry
				if err = save(ref, s.directLease(expiry)); err != nil {
					return Destination{}, err
				}
			}
			return Destination{Offset: pos, Session: ref.Session, ExpiresAt: expiry}, nil
		case errors.Is(err, storage.ErrSessionGone):
			// The provider may have accepted the last PUT before the client
			// disconnected. Only completion may publish the object.
			if _, err = driver.Inspect(ctx, ref.Key, size); err == nil || errors.Is(err, storage.ErrMismatch) {
				return Destination{Offset: size, Session: ref.Session, ExpiresAt: expires}, nil
			}
			if !errors.Is(err, storage.ErrPending) {
				return Destination{}, ErrStorage
			}
		default:
			return Destination{}, ErrStorage
		}
	}
	// Also covers a crash between reserving quota and persisting the URL.
	session, err := driver.Begin(ctx, ref.Key)
	if err != nil {
		return Destination{}, ErrStorage
	}
	ref.Session = &session
	if err = save(ref, s.directLease(session.ExpiresAt)); err != nil {
		driver.Cancel(session)
		return Destination{}, err
	}
	return Destination{Session: &session, ExpiresAt: session.ExpiresAt}, nil
}

func (s *Service) directLease(expiry time.Time) time.Time {
	// Keep the reservation after the upload URL expires so a client can
	// still confirm a completed object, or request a replacement session.
	return expiry.Add(s.stores.ResumeTTL)
}

func (s *Service) inspect(ctx context.Context, config, provider, raw string, size int64) (storage.Metadata, error) {
	d, ref, err := locateObject(s.stores, config, provider, raw)
	if err != nil {
		return storage.Metadata{}, err
	}
	driver, ok := d.(storage.DirectDriver)
	if !ok || ref.Session == nil || ref.ProxyID != "" {
		return storage.Metadata{}, message.ErrFile
	}
	m, err := driver.Inspect(ctx, ref.Key, size)
	switch {
	case errors.Is(err, storage.ErrPending):
		return storage.Metadata{}, storage.ErrPending
	case errors.Is(err, storage.ErrMismatch):
		return storage.Metadata{}, storage.ErrMismatch
	case err != nil:
		return storage.Metadata{}, ErrStorage
	}
	return m, nil
}

func (s *Service) CompleteFile(ctx context.Context, uid, cid int64, clientID string) (Upload, error) {
	a, err := s.findUpload(ctx, uid, cid, clientID, "")
	if err != nil {
		return Upload{}, err
	}
	if a.State == "ready" || a.State == "bound" {
		return uploadInfo(a), nil
	}
	if a.State != "uploading" || a.LeaseUntil.Int64 <= time.Now().UnixMilli() {
		return Upload{}, message.ErrFile
	}
	var ref storage.Ref
	if json.Unmarshal([]byte(a.ObjectRef), &ref) != nil {
		return Upload{}, ErrStorage
	}
	if ref.ProxyID != "" {
		return s.PutFile(ctx, uid, cid, clientID, ref.ProxyID, Chunk{Commit: true})
	}
	m, err := s.inspect(ctx, a.StorageConfigID, a.Provider, a.ObjectRef, a.ByteSize.Int64)
	if errors.Is(err, storage.ErrMismatch) {
		s.failUpload(a)
		return Upload{}, message.ErrFile
	}
	if err != nil {
		return Upload{}, err
	}
	// Generic objects have extensionless keys. Only media types used for inline
	// previews require a matching, provider-reported MIME type.
	if (strings.HasPrefix(a.MediaType, "image/") || strings.HasPrefix(a.MediaType, "video/")) && m.MediaType != a.MediaType {
		s.failUpload(a)
		return Upload{}, message.ErrFile
	}
	u, err := s.publishUpload(ctx, a, m.Ref)
	if errors.Is(err, core.ErrMember) || errors.Is(err, core.ErrReadOnly) {
		s.failUpload(a)
	}
	return u, err
}
