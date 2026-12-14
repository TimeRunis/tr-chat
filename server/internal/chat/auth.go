package chat

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/TimeRunis/tr-chat/server/internal/store"
	"github.com/TimeRunis/tr-chat/server/internal/store/query"
	"golang.org/x/crypto/argon2"
	"golang.org/x/text/unicode/norm"
)

var (
	ErrInvalid   = errors.New("invalid request")
	ErrLogin     = errors.New("invalid credentials")
	ErrExpired   = errors.New("session expired")
	ErrNotFound  = errors.New("resource not found")
	ErrMember    = errors.New("invalid membership")
	ErrConflict  = errors.New("idempotency conflict")
	ErrDuplicate = errors.New("account already exists")
)

type Service struct {
	db      *store.DB
	hashing chan struct{}
	wake    chan struct{}
}

func New(db *store.DB) *Service {
	return &Service{db: db, hashing: make(chan struct{}, 2), wake: make(chan struct{}, 1)}
}

type User struct {
	ID   int64  `json:"userId,string"`
	Name string `json:"displayName"`
}

type Session struct {
	User
	DeviceID  int64     `json:"deviceSessionId,string"`
	ExpiresAt time.Time `json:"expiresAt"`
	Token     string    `json:"token,omitempty"`
	CSRF      string    `json:"csrfToken,omitempty"`
}

func accountKey(a string) string {
	return strings.Map(func(r rune) rune {
		if r >= 'A' && r <= 'Z' {
			return r + 'a' - 'A'
		}
		return r
	}, norm.NFC.String(strings.TrimSpace(a)))
}

func digest(v string) string {
	h := sha256.Sum256([]byte(v))
	return hex.EncodeToString(h[:])
}

const phc = "$argon2id$v=19$m=65536,t=3,p=1$"

func passwordHash(password string, salt []byte) string {
	key := argon2.IDKey([]byte(password), salt, 3, 64*1024, 1, 32)
	return phc + base64.RawStdEncoding.EncodeToString(salt) + "$" + base64.RawStdEncoding.EncodeToString(key)
}

func verifyPassword(password, encoded string) bool {
	salt64, _, _ := strings.Cut(strings.TrimPrefix(encoded, phc), "$")
	salt, err := base64.RawStdEncoding.DecodeString(salt64)
	if err != nil || len(salt) != 16 {
		salt = make([]byte, 16)
	}
	got := passwordHash(password, salt)
	return subtle.ConstantTimeCompare([]byte(got), []byte(encoded)) == 1
}

// CreateUser is reserved for the local add-user command. HTTP uses Register.
func (s *Service) CreateUser(ctx context.Context, account, name, password string) (int64, error) {
	u, err := s.createAccount(ctx, account, name, password, "")
	return u.ID, err
}

func (s *Service) createAccount(ctx context.Context, account, name, password, inviteDigest string) (User, error) {
	key := accountKey(account)
	name = strings.TrimSpace(name)
	if name == "" {
		name = key
	}
	if key == "" || len(account) > 128 || len(key) > 128 || len(name) > 256 ||
		strings.IndexFunc(key, unicode.IsControl) >= 0 || strings.IndexFunc(name, unicode.IsControl) >= 0 ||
		utf8.RuneCountInString(password) < 8 || len(password) > 1024 {
		return User{}, ErrInvalid
	}
	// Share the memory budget for Argon2 with login requests.
	select {
	case s.hashing <- struct{}{}:
		defer func() { <-s.hashing }()
	default:
		return User{}, store.ErrBusy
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
		return User{}, err
	}
	return User{ID: id, Name: name}, nil
}

func (s *Service) Login(ctx context.Context, account, password, device string) (Session, error) {
	var session Session
	if len(password) > 1024 || len(account) > 128 || len(device) > 200 || strings.TrimSpace(device) == "" {
		return session, ErrInvalid
	}
	select {
	case s.hashing <- struct{}{}:
		defer func() { <-s.hashing }()
	default:
		return session, store.ErrBusy
	}
	u, err := s.db.Read.Credentials(ctx, accountKey(account))
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return session, err
	}
	if !verifyPassword(password, u.PasswordHash) || err != nil {
		return session, ErrLogin
	}
	raw := make([]byte, 32)
	rand.Read(raw)
	token := base64.RawURLEncoding.EncodeToString(raw)
	now := time.Now().UTC().Truncate(time.Millisecond)
	session = Session{User: User{u.ID, u.DisplayName}, Token: token, ExpiresAt: now.Add(7 * 24 * time.Hour)}
	err = s.db.Write(ctx, func(q *query.Queries) error {
		var err error
		session.DeviceID, err = q.NewSession(ctx, query.NewSessionParams{UserID: u.ID, TokenDigest: digest(token), DeviceName: device, CreatedAt: now.UnixMilli(), ExpiresAt: session.ExpiresAt.UnixMilli()})
		return err
	})
	return session, err
}

func (s *Service) Authenticate(ctx context.Context, token string) (Session, error) {
	if token == "" {
		return Session{}, ErrExpired
	}
	row, err := s.db.Read.CurrentSession(ctx, query.CurrentSessionParams{TokenDigest: digest(token), ExpiresAt: time.Now().UnixMilli()})
	if errors.Is(err, sql.ErrNoRows) {
		return Session{}, ErrExpired
	}
	return Session{User: User{row.UserID, row.DisplayName}, DeviceID: row.ID, ExpiresAt: time.UnixMilli(row.ExpiresAt).UTC()}, err
}

func (s *Service) Logout(ctx context.Context, id int64) error {
	return s.db.Write(ctx, func(q *query.Queries) error {
		return q.Revoke(ctx, query.RevokeParams{ID: id, RevokedAt: sql.NullInt64{Int64: time.Now().UnixMilli(), Valid: true}})
	})
}

func (s *Service) Lookup(ctx context.Context, account string) (User, error) {
	if accountKey(account) == "" || len(account) > 128 {
		return User{}, ErrInvalid
	}
	row, err := s.db.Read.UserByAccount(ctx, accountKey(account))
	if errors.Is(err, sql.ErrNoRows) {
		return User{}, ErrNotFound
	}
	return User{row.ID, row.DisplayName}, err
}

func (s *Service) RenameSelf(ctx context.Context, uid int64, name string) (User, error) {
	name = strings.TrimSpace(name)
	if name == "" || len(name) > 256 || strings.IndexFunc(name, unicode.IsControl) >= 0 {
		return User{}, ErrInvalid
	}
	err := s.db.Write(ctx, func(q *query.Queries) error {
		old, err := q.DisplayName(ctx, uid)
		if err != nil || old == name {
			return err
		}
		if err = q.SetDisplayName(ctx, query.SetDisplayNameParams{ID: uid, DisplayName: name}); err != nil {
			return err
		}
		now := time.Now().UnixMilli()
		if err = q.NotifyProfile(ctx, query.NotifyProfileParams{Uid: uid, Ts: now}); err != nil {
			return err
		}
		return q.NotifyRosterChange(ctx, query.NotifyRosterChangeParams{Uid: uid, Ts: now})
	})
	if err == nil {
		s.signal()
	}
	return User{ID: uid, Name: name}, err
}
