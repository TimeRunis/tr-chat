package storage

import (
	"bytes"
	"container/list"
	"context"
	"errors"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"log/slog"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
)

var ErrNoThumbnail = errors.New("thumbnail unavailable")

type ThumbnailConfig struct {
	Enabled       bool   `json:"enabled"`
	MaxEdge       int    `json:"maxEdge"`
	MaxBytes      int    `json:"maxBytes"`
	CacheBytes    int64  `json:"cacheBytes"`
	MaxConcurrent int    `json:"maxConcurrent"`
	Timeout       string `json:"timeout"`
	FFmpegPath    string `json:"ffmpegPath"`
	MaxPixels     int    `json:"maxPixels"`
	JPEGQScale    int    `json:"jpegQScale"`
}

// Only server-detected media can select a demuxer or a SharePoint suffix.
var formats = map[string]struct{ suffix, demuxer string }{
	"image/jpeg":      {".jpg", "jpeg_pipe"},
	"image/png":       {".png", "png_pipe"},
	"image/gif":       {".gif", "gif"},
	"image/webp":      {".webp", "webp_pipe"},
	"image/bmp":       {".bmp", "bmp_pipe"},
	"video/mp4":       {".mp4", "mov"},
	"video/quicktime": {".mov", "mov"},
	"video/webm":      {".webm", "matroska"},
	"video/avi":       {".avi", "avi"},
}

// SharePoint uses the extension to select native preview handlers. Keep
// the same generated key for initial registration, upload and cleanup.
func (t Target) NewKey(mediaType string) string {
	key := uuid.NewString()
	if t.Kind == "sharepoint" {
		key += formats[mediaType].suffix
	}
	return key
}

// A storage driver may implement thumbnails without exposing original content.
type thumbnailer interface {
	thumbnail(context.Context, Ref, int64, string, ThumbnailConfig) ([]byte, error)
}

type thumbnailEntry struct {
	ref    Ref
	done   chan struct{}
	data   []byte
	err    error
	recent *list.Element
}

type thumbnailCache struct {
	cfg     ThumbnailConfig
	timeout time.Duration
	slots   chan struct{}
	mu      sync.Mutex
	entries map[Ref]*thumbnailEntry
	lru     list.List
	used    int64
}

func newThumbnailCache(cfg ThumbnailConfig) (*thumbnailCache, error) {
	timeout, err := time.ParseDuration(cfg.Timeout)
	if err != nil || timeout <= 0 || timeout > time.Minute || cfg.MaxEdge < 1 || cfg.MaxEdge > 2048 ||
		cfg.MaxBytes < 1 || cfg.MaxBytes > 8<<20 || cfg.CacheBytes < 0 || cfg.MaxConcurrent < 1 || cfg.MaxConcurrent > 128 {
		return nil, errors.New("请检查 files.thumbnails 的尺寸、大小、缓存、并发和超时配置")
	}
	cfg.FFmpegPath = strings.TrimSpace(cfg.FFmpegPath)
	if cfg.FFmpegPath != "" {
		if cfg.MaxPixels < 1 || cfg.MaxPixels > 1<<30 || cfg.JPEGQScale < 2 || cfg.JPEGQScale > 31 {
			return nil, errors.New("请检查 files.thumbnails 的 maxPixels 和 jpegQScale")
		}
		if !filepath.IsAbs(cfg.FFmpegPath) {
			slog.Warn("ffmpegPath 需要绝对路径，本地缩略图已停用")
			cfg.FFmpegPath = ""
		} else if _, err := exec.LookPath(cfg.FFmpegPath); err != nil {
			slog.Warn("ffmpegPath 未指向可执行文件的绝对路径，本地缩略图已停用")
			cfg.FFmpegPath = ""
		}
	}
	return &thumbnailCache{cfg: cfg, timeout: timeout, slots: make(chan struct{}, cfg.MaxConcurrent), entries: make(map[Ref]*thumbnailEntry)}, nil
}

// Thumbnail must only be called after authorizing a bound attachment.
// Each upload gets its own immutable random object key. Results are read-only.
func (s *Stores) Thumbnail(ctx context.Context, driver Driver, ref Ref, size int64, mediaType string) ([]byte, error) {
	c := s.thumbnails
	provider, ok := driver.(thumbnailer)
	if c == nil || !ok || formats[mediaType].demuxer == "" {
		return nil, ErrNoThumbnail
	}
	ctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()

	c.mu.Lock()
	if e := c.entries[ref]; e != nil {
		if e.recent != nil {
			c.lru.MoveToFront(e.recent)
		}
		c.mu.Unlock()
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-e.done:
			return e.data, e.err
		}
	}
	e := &thumbnailEntry{ref: ref, done: make(chan struct{})}
	c.entries[ref] = e
	c.mu.Unlock()

	select {
	case c.slots <- struct{}{}:
		e.data, e.err = provider.thumbnail(ctx, ref, size, mediaType, c.cfg)
		<-c.slots
	case <-ctx.Done():
		e.err = ctx.Err()
	}
	if e.err == nil {
		// Graph can return an existing rendition slightly larger than requested.
		// Reject non-image responses and oversized dimensions without decoding pixels.
		dimensions, format, err := image.DecodeConfig(bytes.NewReader(e.data))
		if err != nil || (format != "jpeg" && format != "png") ||
			dimensions.Width > 2048 || dimensions.Height > 2048 || len(e.data) > c.cfg.MaxBytes {
			e.err = ErrNoThumbnail
		}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if e.err != nil {
		e.data = nil
		delete(c.entries, ref)
	} else {
		e.recent = c.lru.PushFront(e)
		c.used += int64(len(e.data))
		for c.used > c.cfg.CacheBytes {
			old := c.lru.Remove(c.lru.Back()).(*thumbnailEntry)
			c.used -= int64(len(old.data))
			delete(c.entries, old.ref)
		}
	}
	close(e.done)
	return e.data, e.err
}
