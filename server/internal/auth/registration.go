package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/TimeRunis/tr-chat/server/internal/core"
	"github.com/TimeRunis/tr-chat/server/internal/store"
	"github.com/TimeRunis/tr-chat/server/internal/store/query"
	"github.com/TimeRunis/tr-chat/server/internal/user"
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
func (s *Service) Register(ctx context.Context, mode RegistrationMode, in Registration) (user.User, error) {
	var codeDigest string
	switch mode {
	case RegistrationOpen:
	// Open registration never consumes a code, even if a stale form supplied one.
	case RegistrationInvite:
		var err error
		_, codeDigest, err = s.checkInvite(ctx, in.InviteCode)
		if err != nil {
			return user.User{}, err
		}
	default:
		return user.User{}, ErrRegistrationClosed
	}
	return s.createAccount(ctx, in.Account, in.DisplayName, in.Password, codeDigest)
}

// CreateUser is reserved for the local add-user command. HTTP uses Register.
func (s *Service) CreateUser(ctx context.Context, account, name, password string) (int64, error) {
	u, err := s.createAccount(ctx, account, name, password, "")
	return u.ID, err
}

func (s *Service) createAccount(ctx context.Context, account, name, password, inviteDigest string) (user.User, error) {
	key := user.AccountKey(account)
	name = strings.TrimSpace(name)
	if name == "" {
		name = key
	}
	if key == "" || len(account) > 128 || len(key) > 128 || len(name) > 256 ||
		strings.IndexFunc(key, unicode.IsControl) >= 0 || strings.IndexFunc(name, unicode.IsControl) >= 0 ||
		utf8.RuneCountInString(password) < 8 || len(password) > 1024 {
		return user.User{}, core.ErrInvalid
	}
	// Share the memory budget for Argon2 with login requests.
	select {
	case s.hashing <- struct{}{}:
		defer func() { <-s.hashing }()
	default:
		return user.User{}, store.ErrBusy
	}
	salt := make([]byte, 16)
	rand.Read(salt)
	hash := passwordHash(password, salt)
	var id int64
	err := s.db.Write(ctx, func(q *query.Queries) error {
		now := time.Now().UnixMilli()
		if inviteDigest != "" {
			n, err := q.ConsumeInvite(ctx, query.ConsumeInviteParams{CodeDigest: inviteDigest, ExpiresAt: now})
			if err != nil {
				return err
			}
			if n != 1 {
				return ErrInvalidInvite
			}
		}
		var err error
		id, err = q.CreateUser(ctx, query.CreateUserParams{AccountKey: key, DisplayName: name, PasswordHash: hash, CreatedAt: now})
		if errors.Is(err, sql.ErrNoRows) {
			return ErrDuplicate
		}
		return err
	})
	if err != nil {
		return user.User{}, err
	}
	return user.User{ID: id, Name: name}, nil
}
