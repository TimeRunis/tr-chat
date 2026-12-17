package media

import (
	"context"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"mime"
	"strings"
	"sync"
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
	uploads       sync.Map
	db            *store.DB
	stores        *storage.Stores
	users         *user.Service
	conversations *conversation.Service
}

func New(db *store.DB, stores *storage.Stores, users *user.Service, conversations *conversation.Service) *Service {
	return &Service{db: db, stores: stores, users: users, conversations: conversations}
}

var (
	ErrStorage  = errors.New("storage unavailable")
	ErrQuota    = errors.New("file quota exceeded")
	ErrTooLarge = errors.New("file too large")
)

type UploadRequest struct {
	ClientID   string `json:"clientUploadId"`
	Membership string `json:"membershipId"`
	Name       string `json:"name"`
	Size       int64  `json:"size,string"`
	MediaType  string `json:"mediaType"`
	IsAnimated bool   `json:"isAnimated"`
	SHA256     string `json:"sha256"`
}

func (s *Service) checkRequest(in UploadRequest, maxSize int64) error {
	if !core.ValidUUID(in.ClientID) || in.Size < 1 {
		return core.ErrInvalid
	}
	if in.Size > maxSize {
		return ErrTooLarge
	}
	if s.stores.Default.Driver == nil {
		return ErrStorage
	}
	return nil
}

type Upload struct {
	message.File
	State       string      `json:"state"`
	ExpiresAt   *time.Time  `json:"expiresAt"`
	Destination Destination `json:"-"`
}

// Both attachment and avatar reservations check the shared quota in the write transaction.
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
	info := Upload{File: message.File{ID: a.ID, Name: a.OriginalName, Size: a.ByteSize.Int64, MediaType: a.MediaType, IsAnimated: a.IsAnimated}, State: a.State}
	info.File.SetDigest(a.Sha256, a.ClientSha256)
	if a.ExpiresAt.Valid {
		at := time.UnixMilli(a.ExpiresAt.Int64).UTC()
		info.ExpiresAt = &at
		if a.State == "ready" && !at.After(time.Now()) {
			info.State = "deleting"
		}
	}
	return info
}

func (s *Service) UploadStatus(ctx context.Context, uid, cid int64, clientID, membership string) (Upload, error) {
	if !core.ValidUUID(membership) {
		return Upload{}, core.ErrInvalid
	}
	a, err := s.findUpload(ctx, uid, cid, clientID, membership)
	if err != nil {
		return Upload{}, err
	}
	return uploadInfo(a), nil
}

func (s *Service) findUpload(ctx context.Context, uid, cid int64, clientID, membership string) (query.Attachment, error) {
	if !core.ValidUUID(clientID) || cid < 1 {
		return query.Attachment{}, core.ErrInvalid
	}
	a, err := s.db.Read.FindUpload(ctx, query.FindUploadParams{UploaderID: uid, ClientUploadID: clientID})
	if errors.Is(err, sql.ErrNoRows) {
		return query.Attachment{}, core.ErrNotFound
	}
	if err != nil {
		return query.Attachment{}, err
	}
	if a.ConversationID != cid || membership != "" && a.MembershipID != membership {
		return query.Attachment{}, core.ErrNotFound
	}
	if err = conversation.VerifyMember(ctx, s.db.Read, uid, cid, a.MembershipID); err != nil {
		return query.Attachment{}, err
	}
	return a, nil
}

// Reserve quota and a single destination before doing any provider I/O.
func (s *Service) BeginFile(ctx context.Context, uid, cid int64, in UploadRequest) (Upload, error) {
	if in.SHA256 != "" {
		if len(in.SHA256) != 64 {
			return Upload{}, core.ErrInvalid
		}
		if _, err := hex.DecodeString(in.SHA256); err != nil {
			return Upload{}, core.ErrInvalid
		}
		in.SHA256 = strings.ToLower(in.SHA256)
	}
	if err := s.checkRequest(in, s.stores.MaxBytes); err != nil {
		return Upload{}, err
	}
	in.Name = strings.TrimSpace(in.Name)
	if cid < 1 || !core.ValidUUID(in.Membership) || !utf8.ValidString(in.Name) || len(in.Name) > 255 || in.Name == "" || in.Name == "." || in.Name == ".." ||
		strings.ContainsAny(in.Name, "/\\") || strings.IndexFunc(in.Name, unicode.IsControl) >= 0 {
		return Upload{}, core.ErrInvalid
	}
	if in.MediaType == "" {
		in.MediaType = "application/octet-stream"
	}
	typ, _, err := mime.ParseMediaType(in.MediaType)
	if err != nil || len(typ) > 127 || !strings.Contains(typ, "/") {
		return Upload{}, core.ErrInvalid
	}
	if typ == "image/apng" {
		typ = "image/png"
	}
	if in.IsAnimated && typ != "image/gif" && typ != "image/webp" && typ != "image/png" {
		return Upload{}, core.ErrInvalid
	}
	target := s.stores.Default
	var a query.Attachment
	err = s.db.Write(ctx, func(q *query.Queries) error {
		if err := conversation.VerifyMember(ctx, q, uid, cid, in.Membership); err != nil {
			return err
		}
		var err error
		a, err = q.FindUpload(ctx, query.FindUploadParams{UploaderID: uid, ClientUploadID: in.ClientID})
		if err == nil {
			if a.ConversationID != cid || a.MembershipID != in.Membership || a.OriginalName != in.Name || a.ByteSize.Int64 != in.Size ||
				a.ClientSha256.String != in.SHA256 || !a.Sha256.Valid && (a.MediaType != typ || a.IsAnimated != in.IsAnimated) {
				return core.ErrConflict
			}
			return nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if err = s.checkQuota(ctx, q, uid, in.Size); err != nil {
			return err
		}
		now := time.Now()
		key, err := s.stores.AttachmentKey(typ, uid, cid, now)
		if err != nil {
			return err
		}
		a, err = q.StartUpload(ctx, query.StartUploadParams{
			UploaderID: uid, ConversationID: cid, MembershipID: in.Membership, ClientUploadID: in.ClientID,
			StorageConfigID: target.ID, Provider: target.Kind, ObjectRef: reservation(target, key, in.Size),
			OriginalName: in.Name, MediaType: typ, IsAnimated: in.IsAnimated, ByteSize: sql.NullInt64{Int64: in.Size, Valid: true},
			ClientSha256: sql.NullString{String: in.SHA256, Valid: in.SHA256 != ""},
			LeaseToken:   store.Present(uuid.NewString()), LeaseUntil: s.reservationExpiry(now, in.Size), CreatedAt: now.UnixMilli(),
		})
		return err
	})
	if err != nil {
		return Upload{}, err
	}
	u := uploadInfo(a)
	if a.State != "uploading" {
		return u, nil
	}
	u.Destination, err = s.destination(ctx, a.StorageConfigID, a.Provider, a.ObjectRef, a.ByteSize.Int64, a.LeaseUntil, s.fileProgress(ctx, a))
	return u, err
}

func (s *Service) publishUpload(ctx context.Context, a query.Attachment, ref storage.Ref) (Upload, error) {
	encoded, _ := json.Marshal(ref)
	var ready query.Attachment
	err := s.db.Write(ctx, func(q *query.Queries) error {
		if err := conversation.VerifyMember(ctx, q, a.UploaderID, a.ConversationID, a.MembershipID); err != nil {
			return err
		}
		var err error
		ready, err = q.FinishUpload(ctx, query.FinishUploadParams{ID: a.ID, LeaseToken: a.LeaseToken, ObjectRef: string(encoded), ExpiresAt: store.Millis(time.Now().Add(s.stores.TTL)), MediaType: a.MediaType, IsAnimated: a.IsAnimated, Sha256: a.Sha256})
		if errors.Is(err, sql.ErrNoRows) {
			return message.ErrFile
		}
		return err
	})
	return uploadInfo(ready), err
}

func (s *Service) failUpload(a query.Attachment) {
	clean, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = s.db.Write(clean, func(q *query.Queries) error {
		return q.FailUpload(clean, query.FailUploadParams{ID: a.ID, LeaseToken: a.LeaseToken})
	})
}
