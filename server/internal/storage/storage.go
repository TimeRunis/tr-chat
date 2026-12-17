// Package storage owns private object I/O. The calling service grants access.
package storage

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"strings"
	"time"
)

type Config struct {
	Default        string             `json:"default"`
	MaxBytes       Size               `json:"maxBytes"`
	UserQuotaBytes Size               `json:"userQuotaBytes"`
	MaxTransfers   int                `json:"maxTransfers"`
	ResumeTTL      string             `json:"resumeTTL"`
	ReadyTTL       string             `json:"readyTTL"`
	Retention      RetentionConfig    `json:"retention"`
	Timeout        string             `json:"timeout"`
	Paths          PathConfig         `json:"paths"`
	Avatars        AvatarConfig       `json:"avatars"`
	Stickers       StickerConfig      `json:"stickers"`
	Thumbnails     ThumbnailConfig    `json:"thumbnails"`
	Backends       map[string]Backend `json:"backends"`
}

type StickerConfig struct {
	MaxBytes Size  `json:"maxBytes"`
	MaxCount int64 `json:"maxCount"`
	KeepDays int   `json:"keepDays"`
}

func (c StickerConfig) validate() error {
	if c.MaxBytes < 1 || c.MaxBytes > 1<<20 {
		return errors.New("files.stickers.maxBytes 必须大于 0 且不超过 1MB")
	}
	if c.MaxCount < 1 {
		return errors.New("files.stickers.maxCount 必须为正整数")
	}
	if c.KeepDays < 0 || c.KeepDays > int(math.MaxInt64/(24*time.Hour)) {
		return errors.New("files.stickers.keepDays 超出有效范围")
	}
	return nil
}

type Backend struct {
	Type      string         `json:"type"`
	Upload    TransferPolicy `json:"upload"`
	Download  TransferPolicy `json:"download"`
	Directory string         `json:"directory,omitempty"`
	Tenant    string         `json:"tenantId,omitempty"`
	Client    string         `json:"clientId,omitempty"`
	Secret    string         `json:"clientSecret,omitempty"`
	SecretEnv string         `json:"clientSecretEnv,omitempty"`
	Drive     string         `json:"driveId,omitempty"`
	Folder    string         `json:"folderId,omitempty"`
}

// Ref is persisted in private object_ref columns. Key is always generated
// before a write, even when the remote item ID isn't known yet.
type Ref struct {
	Key  string `json:"key"`
	Item string `json:"item,omitempty"`
	ETag string `json:"etag,omitempty"`
	// These fields exist only while an upload is pending.
	ProxyID      string         `json:"proxyId,omitempty"`
	Offset       int64          `json:"offset,omitempty"`
	DetectedType string         `json:"detectedType,omitempty"`
	Session      *UploadSession `json:"session,omitempty"`
}

type Driver interface {
	Put(context.Context, string, io.ReaderAt, int64) (Ref, error)
	Open(context.Context, Ref, int64) (io.ReadCloser, error)
	Delete(context.Context, Ref) error
}

type Target struct {
	ID, Name, Kind   string
	Upload, Download TransferPolicy
	Driver           Driver
	configErr        error
}

type Stores struct {
	Default                 Target
	Targets                 map[string]Target
	MaxBytes, Quota         int64
	TTL, Timeout, ResumeTTL time.Duration
	Retention               RetentionConfig
	slots                   chan struct{}
	Avatars                 AvatarConfig
	Stickers                StickerConfig
	avatarSlots             chan struct{}
	paths                   objectPaths
	thumbnails              *thumbnailCache
}

func (s *Stores) Acquire() bool {
	select {
	case s.slots <- struct{}{}:
		return true
	default:
		return false
	}
}

func (s *Stores) Release() { <-s.slots }

func (b Backend) policies(id string) (Target, error) {
	t := Target{Name: id, Kind: b.Type, Upload: b.Upload, Download: b.Download}
	if err := t.Upload.resolve(b.Type); err != nil {
		return Target{}, fmt.Errorf("files.backends.%s.upload: %w", id, err)
	}
	if err := t.Download.resolve(b.Type); err != nil {
		return Target{}, fmt.Errorf("files.backends.%s.download: %w", id, err)
	}
	return t, nil
}

// Validate transfer settings before opening the database or creating directories.
func (cfg Config) ValidateTransfers() error {
	if err := cfg.Stickers.validate(); err != nil {
		return err
	}
	if err := cfg.Retention.validate(); err != nil {
		return err
	}
	if cfg.ResumeTTL != "" {
		if ttl, err := time.ParseDuration(cfg.ResumeTTL); err != nil || ttl < time.Second {
			return errors.New("files.resumeTTL 至少 1 秒")
		}
	}
	for id, b := range cfg.Backends {
		if _, err := b.policies(id); err != nil {
			return err
		}
	}
	return nil
}

func New(cfg Config, dir string) (*Stores, error) {
	if cfg.Stickers == (StickerConfig{}) {
		cfg.Stickers = StickerConfig{MaxBytes: 1 << 20, MaxCount: 100, KeepDays: 30}
	}
	if err := cfg.Stickers.validate(); err != nil {
		return nil, err
	}
	if err := cfg.Retention.validate(); err != nil {
		return nil, err
	}
	ttl, e1 := time.ParseDuration(cfg.ReadyTTL)
	timeout, e2 := time.ParseDuration(cfg.Timeout)
	if e1 != nil || e2 != nil || ttl < time.Second || timeout < time.Second || timeout > 24*time.Hour ||
		cfg.MaxBytes < 1 || cfg.MaxBytes > 250<<30 || cfg.UserQuotaBytes < cfg.MaxBytes ||
		cfg.MaxTransfers < 1 || cfg.MaxTransfers > 1024 {
		return nil, errors.New("请检查 files 的文件大小、用户配额、传输并发、有效期和超时配置")
	}
	paths, err := newObjectPaths(cfg.Paths)
	if err != nil {
		return nil, err
	}
	s := &Stores{Targets: map[string]Target{}, MaxBytes: int64(cfg.MaxBytes), Quota: int64(cfg.UserQuotaBytes), TTL: ttl, Timeout: timeout, slots: make(chan struct{}, cfg.MaxTransfers), paths: paths}
	s.Retention = cfg.Retention
	s.ResumeTTL = ttl
	if cfg.ResumeTTL != "" {
		s.ResumeTTL, err = time.ParseDuration(cfg.ResumeTTL)
		if err != nil || s.ResumeTTL < time.Second {
			return nil, errors.New("files.resumeTTL 至少 1 秒")
		}
	}
	a := cfg.Avatars
	if a.MaxBytes < 1 || a.MaxBytes > 32<<20 || a.MaxConcurrent < 1 || a.MaxConcurrent > 16 {
		return nil, errors.New("请检查 files.avatars 的大小和并发配置")
	}
	s.Avatars = a
	s.Stickers = cfg.Stickers
	s.avatarSlots = make(chan struct{}, a.MaxConcurrent)
	if cfg.Thumbnails.Enabled {
		cache, err := newThumbnailCache(cfg.Thumbnails)
		if err != nil {
			return nil, err
		}
		s.thumbnails = cache
	}
	for id, b := range cfg.Backends {
		if strings.TrimSpace(id) == "" {
			return nil, errors.New("存储配置名不能为空")
		}
		t, err := b.policies(id)
		if err != nil {
			return nil, err
		}
		var location string
		switch b.Type {
		case "local":
			if b.Directory == "" {
				return nil, errors.New("本地存储缺少 directory")
			}
			path := b.Directory
			if !filepath.IsAbs(path) {
				path = filepath.Join(dir, path)
			}
			abs, err := filepath.Abs(path)
			if err != nil {
				return nil, err
			}
			if err = os.MkdirAll(abs, 0700); err != nil {
				return nil, err
			}
			t.Driver = local{abs}
			location = filepath.Clean(b.Directory)
		case "sharepoint":
			sp, err := newGraph(b)
			if err != nil {
				// Keep the configured target for diagnostics. Never redirect uploads to disk.
				t.configErr = err
			} else {
				t.Driver = sp
			}
			location = strings.Join([]string{b.Tenant, b.Drive, b.Folder}, "/")
		default:
			return nil, fmt.Errorf("未知存储类型 %q", b.Type)
		}
		// Changing a destination cannot redirect previously stored attachments.
		t.ID = fmt.Sprintf("%s:%x", id, sha256.Sum256([]byte(b.Type+"/"+location)))
		s.Targets[t.ID] = t
		if id == cfg.Default {
			s.Default = t
		}
	}
	if s.Default.Name == "" {
		return nil, errors.New("files.default 未选择有效的存储配置")
	}
	return s, nil
}
