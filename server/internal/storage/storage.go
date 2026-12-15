// Package storage owns private object I/O. The calling service grants access.
package storage

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)

type Config struct {
	Default        string             `json:"default"`
	MaxBytes       int64              `json:"maxBytes"`
	UserQuotaBytes int64              `json:"userQuotaBytes"`
	MaxTransfers   int                `json:"maxTransfers"`
	ReadyTTL       string             `json:"readyTTL"`
	Timeout        string             `json:"timeout"`
	Paths          PathConfig         `json:"paths"`
	Avatars        AvatarConfig       `json:"avatars"`
	Thumbnails     ThumbnailConfig    `json:"thumbnails"`
	Backends       map[string]Backend `json:"backends"`
}

type Backend struct {
	Type      string `json:"type"`
	Directory string `json:"directory,omitempty"`
	Tenant    string `json:"tenantId,omitempty"`
	Client    string `json:"clientId,omitempty"`
	Secret    string `json:"clientSecret,omitempty"`
	SecretEnv string `json:"clientSecretEnv,omitempty"`
	Drive     string `json:"driveId,omitempty"`
	Folder    string `json:"folderId,omitempty"`
}

// Ref is persisted in private object_ref columns. Key is always generated
// before a write, even when the remote item ID isn't known yet.
type Ref struct {
	Key  string `json:"key"`
	Item string `json:"item,omitempty"`
	ETag string `json:"etag,omitempty"`
}

type Driver interface {
	Put(context.Context, string, io.ReaderAt, int64) (Ref, error)
	Open(context.Context, Ref, int64) (io.ReadCloser, error)
	Delete(context.Context, Ref) error
}

type Target struct {
	ID, Name, Kind string
	Driver         Driver
	configErr      error
}

type Stores struct {
	Default         Target
	Targets         map[string]Target
	MaxBytes, Quota int64
	TTL, Timeout    time.Duration
	slots           chan struct{}
	Avatars         AvatarConfig
	avatarSlots     chan struct{}
	paths           objectPaths
	thumbnails      *thumbnailCache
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

func New(cfg Config, dir string) (*Stores, error) {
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
	s := &Stores{Targets: map[string]Target{}, MaxBytes: cfg.MaxBytes, Quota: cfg.UserQuotaBytes, TTL: ttl, Timeout: timeout, slots: make(chan struct{}, cfg.MaxTransfers), paths: paths}
	a := cfg.Avatars
	if a.MaxBytes < 1 || a.MaxBytes > 32<<20 || a.MaxPixels < 1 || a.MaxPixels > 64_000_000 || a.MaxEdge < 1 || a.MaxEdge > 1024 || a.MaxConcurrent < 1 || a.MaxConcurrent > 16 {
		return nil, errors.New("请检查 files.avatars 的大小、像素、尺寸和并发配置")
	}
	s.Avatars = a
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
		t := Target{Name: id, Kind: b.Type}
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
