package media

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/TimeRunis/tr-chat/server/internal/conversation"
	"github.com/TimeRunis/tr-chat/server/internal/core"
	"github.com/TimeRunis/tr-chat/server/internal/message"
	"github.com/TimeRunis/tr-chat/server/internal/storage"
	"github.com/TimeRunis/tr-chat/server/internal/store"
	"github.com/TimeRunis/tr-chat/server/internal/store/query"
	"github.com/TimeRunis/tr-chat/server/internal/user"
	"github.com/google/uuid"
)

type Service struct {
	db            *store.DB
	stores        *storage.Stores
	users         *user.Service
	conversations *conversation.Service
}

func New(db *store.DB, stores *storage.Stores, users *user.Service, conversations *conversation.Service) *Service {
	return &Service{db: db, stores: stores, users: users, conversations: conversations}
}

var (
	ErrStorage = errors.New("storage unavailable")
	ErrQuota   = errors.New("file quota exceeded")
)

type Upload struct {
	message.File
	State     string     `json:"state"`
	ExpiresAt *time.Time `json:"expiresAt"`
}

type IncomingFile struct {
	Membership, ClientID, Name, MediaType, Checksum string
	Size                                            int64
	Source                                          io.ReaderAt
}

// Both attachment and avatar reservations must check this shared quota in the write transaction.
func (s *Service) checkQuota(ctx context.Context, q *query.Queries, uid, size int64) error {
	used, err := q.StorageUsage(ctx, uid)
	if err != nil {
		return err
	}
	if used > s.stores.Quota-size {
		return ErrQuota
	}
	return nil
}

func uploadInfo(a query.Attachment) Upload {
	info := Upload{File: message.File{ID: a.ID, Name: a.OriginalName, Size: a.ByteSize.Int64, MediaType: a.MediaType}, State: a.State}
	if a.ExpiresAt.Valid {
		at := time.UnixMilli(a.ExpiresAt.Int64).UTC()
		info.ExpiresAt = &at
		if a.State == "ready" && !at.After(time.Now()) {
			info.State = "deleting"
		}
	}
	return info
}

func (s *Service) CanUpload(ctx context.Context, uid, cid int64) error {
	if cid <= 0 {
		return core.ErrInvalid
	}
	if err := conversation.VerifyMember(ctx, s.db.Read, uid, cid, ""); err != nil {
		return err
	}
	if s.stores.Default.Driver == nil {
		return ErrStorage
	}
	return nil
}

func (s *Service) UploadStatus(ctx context.Context, uid, cid int64, clientID, membership string) (Upload, error) {
	if !core.ValidUUID(clientID) || !core.ValidUUID(membership) || cid < 1 {
		return Upload{}, core.ErrInvalid
	}
	a, err := s.db.Read.FindUpload(ctx, query.FindUploadParams{UploaderID: uid, ClientUploadID: clientID})
	if errors.Is(err, sql.ErrNoRows) {
		return Upload{}, core.ErrNotFound
	}
	if err != nil {
		return Upload{}, err
	}
	if a.ConversationID != cid || a.MembershipID != membership {
		return Upload{}, core.ErrNotFound
	}
	if err := conversation.VerifyMember(ctx, s.db.Read, uid, cid, membership); err != nil {
		return Upload{}, err
	}
	return uploadInfo(a), nil
}

// Reserve quota and the idempotency key before remote I/O. Membership is
// checked again when publishing the result after a potentially long upload.
func (s *Service) Upload(ctx context.Context, uid, cid int64, in IncomingFile) (Upload, error) {
	in.Name = strings.TrimSpace(in.Name)
	if !core.ValidUUID(in.Membership) || !core.ValidUUID(in.ClientID) || in.Size < 1 || in.Size > s.stores.MaxBytes ||
		!utf8.ValidString(in.Name) || len(in.Name) > 255 || in.Name == "" || in.Name == "." || in.Name == ".." ||
		strings.ContainsAny(in.Name, "/\\") || strings.IndexFunc(in.Name, unicode.IsControl) >= 0 {
		return Upload{}, core.ErrInvalid
	}
	target := s.stores.Default
	if target.Driver == nil {
		return Upload{}, ErrStorage
	}
	var a query.Attachment
	var key string
	lease := store.Present(uuid.NewString())
	err := s.db.Write(ctx, func(q *query.Queries) error {
		if err := conversation.VerifyMember(ctx, q, uid, cid, in.Membership); err != nil {
			return err
		}
		var err error
		a, err = q.FindUpload(ctx, query.FindUploadParams{UploaderID: uid, ClientUploadID: in.ClientID})
		if err == nil {
			if a.ConversationID != cid || a.MembershipID != in.Membership || a.OriginalName != in.Name || a.Sha256.String != in.Checksum || a.ByteSize.Int64 != in.Size {
				return core.ErrConflict
			}
			return nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if err := s.checkQuota(ctx, q, uid, in.Size); err != nil {
			return err
		}
		now := time.Now()
		key, err = s.stores.AttachmentKey(in.MediaType, uid, cid, now)
		if err != nil {
			return err
		}
		ref, _ := json.Marshal(storage.Ref{Key: key})
		a, err = q.StartUpload(ctx, query.StartUploadParams{
			UploaderID: uid, ConversationID: cid, MembershipID: in.Membership, ClientUploadID: in.ClientID,
			StorageConfigID: target.ID, Provider: target.Kind, ObjectRef: string(ref),
			OriginalName: in.Name, MediaType: in.MediaType, ByteSize: sql.NullInt64{Int64: in.Size, Valid: true}, Sha256: store.Present(in.Checksum),
			LeaseToken: lease, LeaseUntil: store.Millis(now.Add(s.stores.Timeout + time.Minute)), CreatedAt: now.UnixMilli(),
		})
		return err
	})
	if err != nil {
		return Upload{}, err
	}
	if a.LeaseToken != lease {
		return uploadInfo(a), nil
	}
	ref, err := target.Driver.Put(ctx, key, in.Source, in.Size)
	var ready query.Attachment
	if err == nil {
		encoded, _ := json.Marshal(ref)
		err = s.db.Write(ctx, func(q *query.Queries) error {
			if err := conversation.VerifyMember(ctx, q, uid, cid, in.Membership); err != nil {
				return err
			}
			var err error
			ready, err = q.FinishUpload(ctx, query.FinishUploadParams{ID: a.ID, LeaseToken: lease, ObjectRef: string(encoded), ExpiresAt: store.Millis(time.Now().Add(s.stores.TTL))})
			return err
		})
	} else {
		slog.Warn("附件上传失败", "fileId", a.ID, "provider", target.Kind, "error", err)
		err = ErrStorage
	}
	if err != nil {
		// A crash here is also covered by the upload lease.
		clean, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = s.db.Write(clean, func(q *query.Queries) error {
			return q.FailUpload(clean, query.FailUploadParams{ID: a.ID, LeaseToken: lease})
		})
		return Upload{}, err
	}
	return uploadInfo(ready), nil
}
