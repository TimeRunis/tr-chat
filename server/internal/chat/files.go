package chat

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"math"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/TimeRunis/tr-chat/server/internal/storage"
	"github.com/TimeRunis/tr-chat/server/internal/store/query"
	"github.com/google/uuid"
)

var (
	ErrFile    = errors.New("attachment not ready or already used")
	ErrStorage = errors.New("storage unavailable")
	ErrQuota   = errors.New("file quota exceeded")
)

type File struct {
	ID        int64  `json:"fileId,string"`
	Name      string `json:"name"`
	Size      int64  `json:"size,string"`
	MediaType string `json:"mediaType"`
}

type GroupFile struct {
	ConversationID int64     `json:"conversationId,string"`
	MessageID      int64     `json:"messageId,string"`
	Seq            int64     `json:"seq,string"`
	SenderID       int64     `json:"senderId,string"`
	SenderName     string    `json:"senderName"`
	CreatedAt      time.Time `json:"createdAt"`
	Category       string    `json:"category"`
	File           File      `json:"file"`
}

func (s *Service) GroupFiles(ctx context.Context, uid, cid int64, category string, cursor, limit int64) (Page[GroupFile], error) {
	var page Page[GroupFile]
	if cid < 1 || cursor < 0 || limit < 1 || limit > 100 {
		return page, ErrInvalid
	}
	switch category {
	case "":
		category = "all"
	case "all", "image", "video", "file":
	default:
		return page, ErrInvalid
	}
	if cursor == 0 {
		cursor = math.MaxInt64
	}
	member, err := s.db.Read.GroupActor(ctx, query.GroupActorParams{ConversationID: cid, UserID: uid})
	if errors.Is(err, sql.ErrNoRows) {
		return page, ErrNotFound
	}
	if err != nil {
		return page, err
	}
	rows, err := s.db.Read.GroupFiles(ctx, query.GroupFilesParams{
		Cid: cid, ViewerMembership: member.MembershipID, StartSeq: member.VisibleFromSeq,
		BeforeSeq: cursor, Filter: category, PageSize: limit + 1,
	})
	if err != nil {
		return page, err
	}
	if int64(len(rows)) > limit {
		rows = rows[:limit]
		next := strconv.FormatInt(rows[limit-1].Seq, 10)
		page.Next, page.More = &next, true
	}
	page.Items = make([]GroupFile, len(rows))
	for i, r := range rows {
		page.Items[i] = GroupFile{
			ConversationID: cid, MessageID: r.MessageID, Seq: r.Seq, SenderID: r.SenderID,
			SenderName: r.DisplayName, CreatedAt: time.UnixMilli(r.CreatedAt).UTC(), Category: r.Category,
			File: File{ID: r.FileID, Name: r.OriginalName, Size: r.ByteSize.Int64, MediaType: r.MediaType},
		}
	}
	return page, nil
}

type Upload struct {
	File
	State     string     `json:"state"`
	ExpiresAt *time.Time `json:"expiresAt"`
}
type IncomingFile struct {
	Membership, ClientID, Name, MediaType, Checksum string
	Size                                            int64
	Source                                          io.ReaderAt
}

func millis(t time.Time) sql.NullInt64 { return sql.NullInt64{Int64: t.UnixMilli(), Valid: true} }

func present(s string) sql.NullString { return sql.NullString{String: s, Valid: true} }

func uploadInfo(a query.Attachment) Upload {
	info := Upload{File: File{a.ID, a.OriginalName, a.ByteSize.Int64, a.MediaType}, State: a.State}
	if a.ExpiresAt.Valid {
		at := time.UnixMilli(a.ExpiresAt.Int64).UTC()
		info.ExpiresAt = &at
		if a.State == "ready" && !at.After(time.Now()) {
			info.State = "deleting"
		}
	}
	return info
}

func verifyMember(ctx context.Context, q *query.Queries, uid, cid int64, membership string) error {
	m, err := q.Member(ctx, query.MemberParams{ConversationID: cid, UserID: uid})
	if errors.Is(err, sql.ErrNoRows) || err == nil && membership != "" && m.MembershipID != membership {
		return ErrMember
	}
	return err
}

func (s *Service) CanUpload(ctx context.Context, uid, cid int64) error {
	if cid <= 0 {
		return ErrInvalid
	}
	return verifyMember(ctx, s.db.Read, uid, cid, "")
}

func (s *Service) UploadStatus(ctx context.Context, uid, cid int64, clientID, membership string) (Upload, error) {
	if !validUUID(clientID) || !validUUID(membership) || cid < 1 {
		return Upload{}, ErrInvalid
	}
	a, err := s.db.Read.FindUpload(ctx, query.FindUploadParams{UploaderID: uid, ClientUploadID: clientID})
	if errors.Is(err, sql.ErrNoRows) {
		return Upload{}, ErrNotFound
	}
	if err != nil {
		return Upload{}, err
	}
	if a.ConversationID != cid || a.MembershipID != membership {
		return Upload{}, ErrNotFound
	}
	if err := verifyMember(ctx, s.db.Read, uid, cid, membership); err != nil {
		return Upload{}, err
	}
	return uploadInfo(a), nil
}

// Reserve quota and the idempotency key before remote I/O. Membership is
// checked again when publishing the result after a potentially long upload.
func (s *Service) Upload(ctx context.Context, stores *storage.Stores, uid, cid int64, in IncomingFile) (Upload, error) {
	in.Name = strings.TrimSpace(in.Name)
	if !validUUID(in.Membership) || !validUUID(in.ClientID) || in.Size < 1 || in.Size > stores.MaxBytes ||
		!utf8.ValidString(in.Name) || len(in.Name) > 255 || in.Name == "" || in.Name == "." || in.Name == ".." ||
		strings.ContainsAny(in.Name, "/\\") || strings.IndexFunc(in.Name, unicode.IsControl) >= 0 {
		return Upload{}, ErrInvalid
	}
	target := stores.Default
	var a query.Attachment
	var key string
	lease := present(uuid.NewString())
	err := s.db.Write(ctx, func(q *query.Queries) error {
		if err := verifyMember(ctx, q, uid, cid, in.Membership); err != nil {
			return err
		}
		var err error
		a, err = q.FindUpload(ctx, query.FindUploadParams{UploaderID: uid, ClientUploadID: in.ClientID})
		if err == nil {
			if a.ConversationID != cid || a.MembershipID != in.Membership || a.OriginalName != in.Name || a.Sha256.String != in.Checksum || a.ByteSize.Int64 != in.Size {
				return ErrConflict
			}
			return nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		used, err := q.StorageUsage(ctx, uid)
		if err != nil {
			return err
		}
		if used > stores.Quota-in.Size {
			return ErrQuota
		}
		now := time.Now()
		key, err = stores.AttachmentKey(in.MediaType, uid, cid, now)
		if err != nil {
			return err
		}
		ref, _ := json.Marshal(storage.Ref{Key: key})
		a, err = q.StartUpload(ctx, query.StartUploadParams{
			UploaderID: uid, ConversationID: cid, MembershipID: in.Membership, ClientUploadID: in.ClientID,
			StorageConfigID: target.ID, Provider: target.Kind, ObjectRef: string(ref),
			OriginalName: in.Name, MediaType: in.MediaType, ByteSize: sql.NullInt64{Int64: in.Size, Valid: true}, Sha256: present(in.Checksum),
			LeaseToken: lease, LeaseUntil: millis(now.Add(stores.Timeout + time.Minute)), CreatedAt: now.UnixMilli(),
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
			if err := verifyMember(ctx, q, uid, cid, in.Membership); err != nil {
				return err
			}
			var err error
			ready, err = q.FinishUpload(ctx, query.FinishUploadParams{ID: a.ID, LeaseToken: lease, ObjectRef: string(encoded), ExpiresAt: millis(time.Now().Add(stores.TTL))})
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

func locate(stores *storage.Stores, a query.Attachment) (storage.Driver, storage.Ref, error) {
	return locateObject(stores, a.StorageConfigID, a.Provider, a.ObjectRef)
}

func locateObject(stores *storage.Stores, configID, provider, objectRef string) (storage.Driver, storage.Ref, error) {
	target, ok := stores.Targets[configID]
	var ref storage.Ref
	if !ok || target.Kind != provider || json.Unmarshal([]byte(objectRef), &ref) != nil {
		return nil, ref, ErrStorage
	}
	return target.Driver, ref, nil
}

func (s *Service) visibleFile(ctx context.Context, uid, id int64) (query.Attachment, error) {
	a, err := s.db.Read.DownloadFile(ctx, query.DownloadFileParams{ID: id, UserID: uid})
	if errors.Is(err, sql.ErrNoRows) {
		return a, ErrNotFound
	}
	return a, err
}

func (s *Service) Thumbnail(ctx context.Context, stores *storage.Stores, uid, id int64) ([]byte, error) {
	// Always check message visibility, including on a cache hit.
	a, err := s.visibleFile(ctx, uid, id)
	if err != nil {
		return nil, err
	}
	driver, ref, err := locate(stores, a)
	if err != nil {
		return nil, err
	}
	data, err := stores.Thumbnail(ctx, driver, ref, a.ByteSize.Int64, a.MediaType)
	if errors.Is(err, storage.ErrNoThumbnail) {
		return nil, ErrNotFound
	}
	if err != nil {
		if ctx.Err() == nil {
			slog.Warn("缩略图获取失败", "fileId", id, "provider", a.Provider, "error", err)
		}
		return nil, ErrStorage
	}
	return data, nil
}

func (s *Service) Download(ctx context.Context, stores *storage.Stores, uid, id int64) (File, io.ReadCloser, error) {
	a, err := s.visibleFile(ctx, uid, id)
	if err != nil {
		return File{}, nil, err
	}
	driver, ref, err := locate(stores, a)
	if err != nil {
		return File{}, nil, err
	}
	stream, err := driver.Open(ctx, ref, a.ByteSize.Int64)
	if err != nil {
		slog.Warn("附件下载失败", "fileId", id, "provider", a.Provider, "error", err)
		return File{}, nil, ErrStorage
	}
	return uploadInfo(a).File, stream, nil
}

func (s *Service) CleanFiles(ctx context.Context, stores *storage.Stores) {
	tick := time.NewTicker(time.Minute)
	defer tick.Stop()
	for ctx.Err() == nil {
		for range 32 {
			if !stores.Acquire() {
				break
			}
			more, err := s.cleanOne(ctx, stores)
			avatars, avatarErr := s.cleanAvatar(ctx, stores)
			stores.Release()
			if avatarErr != nil && ctx.Err() == nil {
				slog.Warn("清理头像失败", "error", avatarErr)
			}
			if err != nil && ctx.Err() == nil {
				slog.Warn("清理附件失败", "error", err)
			}
			if (!more && !avatars) || ctx.Err() != nil {
				break
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

func (s *Service) cleanOne(ctx context.Context, stores *storage.Stores) (bool, error) {
	lease := present(uuid.NewString())
	var a query.Attachment
	err := s.db.Write(ctx, func(q *query.Queries) error {
		var err error
		now := time.Now()
		a, err = q.ClaimExpiredFile(ctx, query.ClaimExpiredFileParams{Until: millis(now.Add(stores.Timeout + time.Minute)), Token: lease, NowMs: millis(now)})
		return err
	})
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	driver, ref, err := locate(stores, a)
	if err != nil {
		return true, err
	}
	timeout, cancel := context.WithTimeout(ctx, stores.Timeout)
	defer cancel()
	if err := driver.Delete(timeout, ref); err != nil {
		return true, err
	}
	return true, s.db.Write(ctx, func(q *query.Queries) error {
		return q.DeleteFileRecord(ctx, query.DeleteFileRecordParams{ID: a.ID, LeaseToken: lease})
	})
}

// Load all attachment metadata for a history or conversation page together.
func (s *Service) populateFiles(ctx context.Context, messages []*Message) error {
	ids := make([]int64, 0, len(messages))
	for _, m := range messages {
		if m.File != nil {
			ids = append(ids, m.File.ID)
		}
	}
	if len(ids) == 0 {
		return nil
	}
	rows, err := s.db.Read.FileDetails(ctx, ids)
	if err != nil {
		return err
	}
	files := map[int64]*File{}
	for _, r := range rows {
		files[r.ID] = &File{r.ID, r.OriginalName, r.ByteSize.Int64, r.MediaType}
	}
	for _, m := range messages {
		if m.File != nil {
			m.File = files[m.File.ID]
			if m.File == nil {
				return ErrFile
			}
		}
	}
	return nil
}
