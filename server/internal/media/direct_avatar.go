package media

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/TimeRunis/tr-chat/server/internal/auth"
	"github.com/TimeRunis/tr-chat/server/internal/core"
	"github.com/TimeRunis/tr-chat/server/internal/message"
	"github.com/TimeRunis/tr-chat/server/internal/storage"
	"github.com/TimeRunis/tr-chat/server/internal/store"
	"github.com/TimeRunis/tr-chat/server/internal/store/query"
)

type AvatarUpload struct {
	State       string      `json:"state"`
	Destination Destination `json:"-"`
}

func uploadOwner(cid int64, membership string) (avatarOwner, error) {
	if cid < 0 || cid == 0 && membership != "" || cid > 0 && !core.ValidUUID(membership) {
		return avatarOwner{}, core.ErrInvalid
	}
	return avatarOwner{group: sql.NullInt64{Int64: cid, Valid: cid > 0}, membership: membership}, nil
}

func (s *Service) BeginAvatar(ctx context.Context, session auth.Session, cid int64, in UploadRequest) (AvatarUpload, error) {
	owner, err := uploadOwner(cid, in.Membership)
	if err != nil {
		return AvatarUpload{}, err
	}
	if err := s.checkRequest(in, int64(s.stores.Avatars.MaxBytes)); err != nil {
		return AvatarUpload{}, err
	}
	if !storage.AvatarType(in.MediaType) || in.IsAnimated {
		return AvatarUpload{}, storage.ErrAvatarFormat
	}
	a, err := s.reserveAvatar(ctx, session, owner, in)
	if err != nil {
		return AvatarUpload{}, err
	}
	u := AvatarUpload{State: a.State}
	if a.State != "uploading" {
		return u, nil
	}
	u.Destination, err = s.destination(ctx, a.StorageConfigID, a.Provider, a.ObjectRef, a.ByteSize, a.LeaseUntil, s.avatarProgress(ctx, a, owner, session))
	return u, err
}

func (s *Service) failAvatar(id int64) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = s.db.Write(ctx, func(q *query.Queries) error { return q.FailAvatar(ctx, id) })
}

func (s *Service) findAvatar(ctx context.Context, session auth.Session, cid int64, clientID string) (query.Avatar, avatarOwner, error) {
	var owner avatarOwner
	var a query.Avatar
	if !core.ValidUUID(clientID) {
		return a, owner, core.ErrInvalid
	}
	a, err := s.db.Read.FindAvatarUpload(ctx, query.FindAvatarUploadParams{UserID: session.ID, ClientUploadID: store.Present(clientID)})
	if errors.Is(err, sql.ErrNoRows) {
		return a, owner, core.ErrNotFound
	}
	if err != nil {
		return a, owner, err
	}
	if a.DeviceID.Int64 != session.DeviceID || a.ConversationID.Int64 != cid {
		return a, owner, core.ErrNotFound
	}
	owner, err = uploadOwner(cid, a.MembershipID.String)
	if err != nil {
		return a, owner, err
	}
	return a, owner, owner.authorize(ctx, s.db.Read, session)
}

func (s *Service) CompleteAvatar(ctx context.Context, session auth.Session, cid int64, clientID string) error {
	a, owner, err := s.findAvatar(ctx, session, cid, clientID)
	if err != nil {
		return err
	}
	if a.State == "current" {
		return nil
	}
	if a.State != "uploading" || a.LeaseUntil.Int64 <= time.Now().UnixMilli() {
		return message.ErrFile
	}
	var ref storage.Ref
	if json.Unmarshal([]byte(a.ObjectRef), &ref) != nil {
		return ErrStorage
	}
	if ref.ProxyID != "" {
		_, err = s.PutAvatar(ctx, session, cid, clientID, ref.ProxyID, Chunk{Commit: true})
		return err
	}
	meta, err := s.inspect(ctx, a.StorageConfigID, a.Provider, a.ObjectRef, a.ByteSize)
	if errors.Is(err, storage.ErrMismatch) {
		s.failAvatar(a.ID)
		return message.ErrFile
	}
	if err != nil {
		return err
	}
	if meta.MediaType != a.MediaType || !storage.AvatarType(meta.MediaType) {
		s.failAvatar(a.ID)
		return storage.ErrAvatarFormat
	}
	// SharePoint can publish the image facet later than the drive item.
	if meta.Width == 0 || meta.Height == 0 {
		return storage.ErrPending
	}
	if meta.Width != storage.AvatarEdge || meta.Height != storage.AvatarEdge {
		s.failAvatar(a.ID)
		return storage.ErrAvatarDimensions
	}
	raw, _ := json.Marshal(meta.Ref)
	return s.changeAvatar(ctx, session, owner, a.ID, string(raw))
}
