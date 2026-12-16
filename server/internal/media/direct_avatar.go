package media

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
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
	if err := checkDirectAvatar(ctx, s.stores.Targets[a.StorageConfigID].Driver, meta, a.ByteSize, a.MediaType); err != nil {
		if errors.Is(err, storage.ErrAvatarFormat) || errors.Is(err, storage.ErrAvatarDimensions) {
			s.failAvatar(a.ID)
		}
		return err
	}
	raw, _ := json.Marshal(meta.Ref)
	return s.changeAvatar(ctx, session, owner, a.ID, string(raw))
}

var ErrAvatarHeaderRead = fmt.Errorf("avatar header read failed: %w", ErrStorage)

// A committed SharePoint item may have no image dimensions.
// Only inspect the header of the item verified by Inspect, never the upload URL.
func checkDirectAvatar(ctx context.Context, driver storage.Driver, meta storage.Metadata, size int64, typ string) error {
	generic := meta.MediaType == "" || meta.MediaType == "application/octet-stream"
	if !storage.AvatarType(typ) || !generic && meta.MediaType != typ {
		return storage.ErrAvatarFormat
	}
	if (meta.Width != 0 && meta.Width != storage.AvatarEdge) || (meta.Height != 0 && meta.Height != storage.AvatarEdge) {
		return storage.ErrAvatarDimensions
	}
	if !generic && meta.Width != 0 && meta.Height != 0 {
		return nil
	}
	ranged, ok := driver.(storage.RangeDriver)
	if !ok {
		return storage.ErrPending
	}
	header, err := readAvatarHeader(ctx, ranged, meta.Ref, size, typ)
	if err != nil {
		return err
	}
	got, err := storage.AvatarHeader(bytes.NewReader(header))
	if err != nil {
		return err
	}
	if got != typ {
		return storage.ErrAvatarFormat
	}
	// A short prefix cannot contain both frames. Check the VP8X animation flag.
	if typ == "image/webp" && len(header) >= 30 && string(header[12:16]) == "VP8X" && header[20]&2 != 0 {
		return storage.ErrAvatarFormat
	}
	if typ == "image/png" && animatedPNG(bytes.NewReader(header), int64(len(header))) {
		return storage.ErrAvatarFormat
	}
	return nil
}

func readAvatarHeader(ctx context.Context, ranged storage.RangeDriver, ref storage.Ref, size int64, typ string) ([]byte, error) {
	// JPEG and PNG may need application or palette data. VP8, VP8L and
	// VP8X carry dimensions in their first 30 bytes.
	n := min(size, 64<<10)
	if typ == "image/webp" {
		n = min(size, 64)
	}
	body, err := ranged.OpenRange(ctx, ref, size, 0, n)
	if err != nil {
		return nil, ErrAvatarHeaderRead
	}
	defer body.Close()
	header := make([]byte, n)
	if _, err := io.ReadFull(body, header); err != nil {
		return nil, ErrAvatarHeaderRead
	}
	return header, nil
}
