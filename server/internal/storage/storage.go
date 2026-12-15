// Package storage owns private object I/O. Only the chat service grants access.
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
	ID, Kind string
	Driver   Driver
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
	if e1 != nil || e2 != nil || ttl < time.Second || timeout < time.Second || timeout > 24*time.Hour || cfg.MaxBytes < 1 || cfg.MaxBytes > 250<<30 || cfg.UserQuotaBytes < cfg.MaxBytes || cfg.MaxTransfers < 1 || cfg.MaxTransfers > 1024 {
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
		t := Target{Kind: b.Type}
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
				return nil, fmt.Errorf("SharePoint 配置 %s: %w", id, err)
			}
			t.Driver = sp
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
	if s.Default.Driver == nil {
		return nil, errors.New("files.default 未选择有效的存储配置")
	}
	return s, nil
}

type local struct{ dir string }

func (l local) Put(ctx context.Context, key string, src io.ReaderAt, size int64) (Ref, error) {
	if !validKey(key) {
		return Ref{}, os.ErrInvalid
	}
	root, err := os.OpenRoot(l.dir)
	if err != nil {
		return Ref{}, err
	}
	defer root.Close()
	name := filepath.FromSlash(key)
	if err := root.MkdirAll(filepath.Dir(name), 0700); err != nil {
		return Ref{}, err
	}
	tmp := name + ".part"
	f, err := root.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return Ref{}, err
	}
	defer root.Remove(tmp)
	n, err := io.Copy(f, contextReader{ctx, io.NewSectionReader(src, 0, size)})
	if err == nil && n != size {
		err = io.ErrUnexpectedEOF
	}
	if err == nil {
		err = f.Sync()
	}
	if err = errors.Join(err, f.Close(), ctx.Err()); err != nil {
		return Ref{}, err
	}
	return Ref{Key: key}, root.Rename(tmp, name)
}

type contextReader struct {
	ctx context.Context
	r   io.Reader
}

func (r contextReader) Read(b []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.r.Read(b)
}
func (l local) Open(ctx context.Context, ref Ref, size int64) (io.ReadCloser, error) {
	return l.open(ref, size)
}
func (l local) open(ref Ref, size int64) (*os.File, error) {
	if !validKey(ref.Key) {
		return nil, os.ErrInvalid
	}
	f, err := os.OpenInRoot(l.dir, filepath.FromSlash(ref.Key))
	if err != nil {
		return nil, err
	}
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() || st.Size() != size {
		f.Close()
		return nil, errors.New("附件大小不匹配")
	}
	return f, nil
}
func (l local) Delete(ctx context.Context, ref Ref) error {
	if !validKey(ref.Key) {
		return os.ErrInvalid
	}
	root, err := os.OpenRoot(l.dir)
	if err != nil {
		return err
	}
	defer root.Close()
	for _, suffix := range []string{".part", ""} {
		if err := root.Remove(filepath.FromSlash(ref.Key + suffix)); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return nil
}
