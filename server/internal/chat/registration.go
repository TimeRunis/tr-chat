package chat

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/base32"
	"errors"
	"strings"
	"time"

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

// Register accepts the server's policy separately from the untrusted body.
func (s *Service) Register(ctx context.Context, mode RegistrationMode, in Registration) (User, error) {
	var codeDigest string
	switch mode {
	case RegistrationOpen:
	// Open registration never consumes a code, even if a stale form supplied one.
	case RegistrationInvite:
		code := strings.ToUpper(strings.TrimSpace(in.InviteCode))
		if code == "" {
			return User{}, ErrInviteRequired
		}
		codeDigest = digest(code)
		// Reject invalid codes before hashing passwords. Only the conditional UPDATE
		// inside the account creation transaction actually reserves a use.
		_, err := s.db.Read.CheckInvite(ctx, query.CheckInviteParams{CodeDigest: codeDigest, ExpiresAt: time.Now().UnixMilli()})
		if errors.Is(err, sql.ErrNoRows) {
			return User{}, ErrInvalidInvite
		}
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
		now := time.Now().UTC().Truncate(time.Millisecond)
		expires := now.Add(ttl)
		id, err := q.CreateInvite(ctx, query.CreateInviteParams{CodeDigest: digest(code), MaxUses: uses, CreatedAt: now.UnixMilli(), ExpiresAt: expires.UnixMilli()})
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
