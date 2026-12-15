package auth

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"database/sql"
	"encoding/base32"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/TimeRunis/tr-chat/server/internal/core"
	"github.com/TimeRunis/tr-chat/server/internal/store/query"
)

// The key is only needed by local create/list commands. Registration always
// checks the digest and works independently of access to the key file.
func (s *Service) inviteCipher(create bool) (cipher.AEAD, error) {
	path := filepath.Join(s.db.DataDir(), "invite.key")
	key, err := os.ReadFile(path)
	if create && errors.Is(err, os.ErrNotExist) {
		// Called inside the serialized SQLite write transaction. Never replace
		// an existing key, even if another process created it in the meantime.
		file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if err != nil {
			return nil, err
		}
		key = make([]byte, 32)
		rand.Read(key)
		_, err = file.Write(key)
		if err == nil {
			err = file.Sync()
		}
		if err = errors.Join(err, file.Close()); err != nil {
			return nil, err
		}
	} else if err != nil {
		return nil, err
	}
	if len(key) != 32 {
		return nil, fmt.Errorf("邀请码密钥格式错误，请检查 %s", path)
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCMWithRandomNonce(block)
}

type ListedInvite struct {
	ID, UsedCount, MaxUses int64
	ExpiresAt              time.Time
	Status, Code           string
}

// ListInvites is reserved for the local administrator. Missing or incorrect
// keys must not hide the status of existing invitations.
func (s *Service) ListInvites(ctx context.Context) ([]ListedInvite, error) {
	rows, err := s.db.Read.ListInvites(ctx)
	if err != nil {
		return nil, err
	}
	now := time.Now().UnixMilli()
	aead, keyErr := s.inviteCipher(false)
	items := make([]ListedInvite, 0, len(rows))
	for _, row := range rows {
		status := "active"
		switch {
		case row.RevokedAt.Valid:
			status = "revoked"
		case row.ExpiresAt <= now:
			status = "expired"
		case row.UsedCount >= row.MaxUses:
			status = "exhausted"
		}
		code := "[unavailable]"
		if row.CodeCiphertext == nil {
			code = "[legacy]"
		} else if keyErr == nil {
			plain, err := aead.Open(nil, nil, row.CodeCiphertext, []byte(row.CodeDigest))
			if err == nil && digest(string(plain)) == row.CodeDigest {
				code = string(plain)
			}
		}
		items = append(items, ListedInvite{
			ID: row.ID, UsedCount: row.UsedCount, MaxUses: row.MaxUses,
			ExpiresAt: time.UnixMilli(row.ExpiresAt).UTC(), Status: status, Code: code,
		})
	}
	return items, nil
}

type IssuedInvite struct {
	ID        int64
	Code      string
	ExpiresAt time.Time
}

func (s *Service) CreateInvite(ctx context.Context, uses int64, ttl time.Duration) (IssuedInvite, error) {
	if uses < 1 || ttl < time.Second {
		return IssuedInvite{}, core.ErrInvalid
	}
	var raw [16]byte
	rand.Read(raw[:])
	code := base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(raw[:])
	var invite IssuedInvite
	err := s.db.Write(ctx, func(q *query.Queries) error {
		aead, err := s.inviteCipher(true)
		if err != nil {
			return err
		}
		codeDigest := digest(code)
		sealed := aead.Seal(nil, nil, []byte(code), []byte(codeDigest))
		now := time.Now().UTC().Truncate(time.Millisecond)
		expires := now.Add(ttl)
		id, err := q.CreateInvite(ctx, query.CreateInviteParams{
			CodeDigest: codeDigest, CodeCiphertext: sealed, MaxUses: uses,
			CreatedAt: now.UnixMilli(), ExpiresAt: expires.UnixMilli(),
		})
		if err != nil {
			return err
		}
		invite = IssuedInvite{ID: id, Code: code, ExpiresAt: expires}
		return nil
	})
	if err != nil {
		return IssuedInvite{}, err
	}
	return invite, nil
}

func (s *Service) RevokeInvite(ctx context.Context, id int64) error {
	if id < 1 {
		return core.ErrInvalid
	}
	return s.db.Write(ctx, func(q *query.Queries) error {
		n, err := q.RevokeInvite(ctx, query.RevokeInviteParams{ID: id, RevokedAt: sql.NullInt64{Int64: time.Now().UnixMilli(), Valid: true}})
		if err != nil {
			return err
		}
		if n == 0 {
			return core.ErrNotFound
		}
		return nil
	})
}
