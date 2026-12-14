package chat

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base32"
	"encoding/hex"
	"errors"
	"strings"
	"time"
	"unicode"

	"github.com/TimeRunis/tr-chat/server/internal/store/query"
)

type RegistrationMode string

const (
	RegistrationOpen   RegistrationMode = "open"
	RegistrationInvite RegistrationMode = "invite"
	RegistrationClosed RegistrationMode = "closed"
)

var (
	ErrRegistrationClosed = errors.New("registration closed")
	ErrInviteRequired     = errors.New("invitation required")
	ErrInviteDigest       = errors.New("invitation digest supplied instead of code")
	ErrInvalidInvite      = errors.New("invalid invitation")
)

func (m RegistrationMode) Valid() bool {
	return m == RegistrationOpen || m == RegistrationInvite || m == RegistrationClosed
}

type Registration struct {
	Account     string `json:"account"`
	DisplayName string `json:"displayName"`
	Password    string `json:"password"`
	InviteCode  string `json:"inviteCode"`
}

// Base32 codes contain no whitespace or formatting marks. Copying from chat
// or a terminal can insert these characters even inside the visible code.
func normalizeInviteCode(raw string) string {
	code := strings.Map(func(r rune) rune {
		switch {
		case unicode.IsSpace(r), r == '\u200b', r == '\u200c', r == '\u200d', r == '\u2060', r == '\ufeff':
			return -1
		case r >= 'a' && r <= 'z':
			return r - 'a' + 'A'
		}
		return r
	}, raw)
	return strings.TrimPrefix(code, "CODE=")
}

// checkInvite never consumes a use. The conditional UPDATE in createAccount
// rechecks availability inside the same transaction as account creation.
func (s *Service) checkInvite(ctx context.Context, raw string) (int64, string, error) {
	code := normalizeInviteCode(raw)
	if code == "" {
		return 0, "", ErrInviteRequired
	}
	if len(code) == hex.EncodedLen(sha256.Size) {
		if _, err := hex.DecodeString(code); err == nil {
			return 0, "", ErrInviteDigest
		}
	}
	codeDigest := digest(code)
	id, err := s.db.Read.CheckInvite(ctx, query.CheckInviteParams{CodeDigest: codeDigest, ExpiresAt: time.Now().UnixMilli()})
	if errors.Is(err, sql.ErrNoRows) {
		return 0, "", ErrInvalidInvite
	}
	return id, codeDigest, err
}

// ActiveInviteID is for local diagnostics only.
func (s *Service) ActiveInviteID(ctx context.Context, raw string) (int64, error) {
	id, _, err := s.checkInvite(ctx, raw)
	return id, err
}

// Register accepts the server's policy separately from the untrusted body.
func (s *Service) Register(ctx context.Context, mode RegistrationMode, in Registration) (User, error) {
	var codeDigest string
	switch mode {
	case RegistrationOpen:
	// Open registration never consumes a code, even if a stale form supplied one.
	case RegistrationInvite:
		var err error
		_, codeDigest, err = s.checkInvite(ctx, in.InviteCode)
		if err != nil {
			return User{}, err
		}
	default:
		return User{}, ErrRegistrationClosed
	}
	return s.createAccount(ctx, in.Account, in.DisplayName, in.Password, codeDigest)
}

type IssuedInvite struct {
	ID        int64
	Code      string
	ExpiresAt time.Time
}

func (s *Service) CreateInvite(ctx context.Context, uses int64, ttl time.Duration) (IssuedInvite, error) {
	if uses < 1 || ttl < time.Second {
		return IssuedInvite{}, ErrInvalid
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
		return ErrInvalid
	}
	return s.db.Write(ctx, func(q *query.Queries) error {
		n, err := q.RevokeInvite(ctx, query.RevokeInviteParams{ID: id, RevokedAt: sql.NullInt64{Int64: time.Now().UnixMilli(), Valid: true}})
		if err != nil {
			return err
		}
		if n == 0 {
			return ErrNotFound
		}
		return nil
	})
}
