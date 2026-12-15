package auth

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

	"github.com/TimeRunis/tr-chat/server/internal/core"
	"github.com/TimeRunis/tr-chat/server/internal/store"
	"github.com/TimeRunis/tr-chat/server/internal/store/query"
	"github.com/TimeRunis/tr-chat/server/internal/user"
	"golang.org/x/crypto/argon2"
)

var (
	ErrLogin     = errors.New("invalid credentials")
	ErrExpired   = errors.New("session expired")
	ErrDuplicate = errors.New("account already exists")
)

type Service struct {
	db      *store.DB
	hashing chan struct{}
}

func New(db *store.DB) *Service {
	return &Service{db: db, hashing: make(chan struct{}, 2)}
}

type Device struct {
	Name    string `json:"deviceName"`
	Type    string `json:"deviceType"`
	Version string `json:"clientVersion"`
}

type Session struct {
	user.User
	DeviceID      int64     `json:"deviceSessionId,string"`
	DeviceType    string    `json:"deviceType"`
	ClientVersion string    `json:"clientVersion,omitempty"`
	ReplacedID    int64     `json:"-"`
	ExpiresAt     time.Time `json:"expiresAt"`
	Token         string    `json:"token,omitempty"`
	CSRF          string    `json:"csrfToken,omitempty"`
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

func (s *Service) Login(ctx context.Context, account, password string, device Device) (Session, error) {
	var session Session
	switch device.Type {
	case "mobile", "desktop", "tablet", "web":
	default:
		return session, core.ErrInvalid
	}
	if len(password) > 1024 || len(account) > 128 || len(device.Name) > 200 || strings.TrimSpace(device.Name) == "" ||
		len(device.Version) > 64 || strings.IndexFunc(device.Version, unicode.IsControl) >= 0 {
		return session, core.ErrInvalid
	}
	select {
	case s.hashing <- struct{}{}:
		defer func() { <-s.hashing }()
	default:
		return session, store.ErrBusy
	}
	u, err := s.db.Read.Credentials(ctx, user.AccountKey(account))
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
	session = Session{User: user.FromRow(u.ID, u.DisplayName, u.AvatarID), Token: token, ExpiresAt: now.Add(7 * 24 * time.Hour), DeviceType: device.Type, ClientVersion: device.Version}
	err = s.db.Write(ctx, func(q *query.Queries) error {
		// Replace only this build's device type. Failed inserts roll back revocation.
		old, err := q.ReplaceDevice(ctx, query.ReplaceDeviceParams{UserID: u.ID, DeviceType: store.Present(device.Type), RevokedAt: store.Millis(now)})
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		session.ReplacedID = old
		session.DeviceID, err = q.NewSession(ctx, query.NewSessionParams{UserID: u.ID, TokenDigest: digest(token), DeviceName: device.Name,
			DeviceType: store.Present(device.Type), ClientVersion: device.Version, CreatedAt: now.UnixMilli(), ExpiresAt: session.ExpiresAt.UnixMilli()})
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
	return Session{User: user.FromRow(row.UserID, row.DisplayName, row.AvatarID), DeviceID: row.ID,
		DeviceType: row.DeviceType.String, ClientVersion: row.ClientVersion, ExpiresAt: time.UnixMilli(row.ExpiresAt).UTC()}, err
}

func (s *Service) Logout(ctx context.Context, id int64) error {
	return s.db.Write(ctx, func(q *query.Queries) error {
		return q.Revoke(ctx, query.RevokeParams{ID: id, RevokedAt: sql.NullInt64{Int64: time.Now().UnixMilli(), Valid: true}})
	})
}
