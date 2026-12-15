package storage

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/jpeg"
	"image/png"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/google/uuid"
)

func thumbnailOptions() ThumbnailConfig {
	return ThumbnailConfig{Enabled: true, MaxEdge: 120, MaxBytes: 4096, CacheBytes: 65536, MaxConcurrent: 2, Timeout: "5s", MaxPixels: 1000000, JPEGQScale: 4}
}

func thumbnailStores(t *testing.T, cfg ThumbnailConfig) *Stores {
	t.Helper()
	c, err := newThumbnailCache(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return &Stores{thumbnails: c}
}

func previewPNG(t *testing.T) []byte {
	t.Helper()
	var b bytes.Buffer
	if err := png.Encode(&b, image.NewRGBA(image.Rect(0, 0, 12, 10))); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func TestSharePointNativeThumbnail(t *testing.T) {
	data := previewPNG(t)
	// No locally configured executable. Native results must be returned unchanged.
	s := thumbnailStores(t, thumbnailOptions())
	key := uuid.NewString() + ".mp4"
	if !strings.HasSuffix(key, ".mp4") || !validGraphKey(key) || validKey(key) || validGraphKey(key+".mp4") || validGraphKey("../"+key) || validGraphKey(uuid.NewString()+".exe") {
		t.Fatal("unexpected object key", key)
	}
	calls := 0
	g := mockGraph(t, func(r *http.Request) (*http.Response, error) {
		switch r.Method + " " + r.URL.Path {
		case "POST /tenant/oauth2/v2.0/token":
			return reply(200, `{"access_token":"mock","expires_in":3600}`), nil
		case "PUT /v1.0/drives/drive/items/folder:/" + key + ":/content":
			return reply(201, `{"id":"stored","size":5}`), nil
		case "GET /v1.0/drives/drive/items/stored/thumbnails/0/c120x120/content":
			calls++
			switch calls {
			case 1:
				return reply(404, ""), nil
			case 2:
				return reply(202, ""), nil
			case 3:
				return reply(200, "<html>not a thumbnail</html>"), nil
			case 4:
				r := reply(200, string(data)+strings.Repeat("x", 4096))
				r.ContentLength = -1
				return r, nil
			}
			redirect := reply(302, "")
			redirect.Header.Set("Location", "https://tenant.sharepoint.com/native")
			return redirect, nil
		case "GET /native":
			return reply(200, string(data)), nil
		case "DELETE /v1.0/drives/drive/items/stored":
			return reply(204, ""), nil
		default:
			t.Fatalf("unexpected request %s %s", r.Method, r.URL.Path)
		}
		return nil, nil
	})
	ref, err := g.Put(t.Context(), key, strings.NewReader("video"), 5)
	if err != nil {
		t.Fatal(err)
	}
	for range 4 {
		if _, err := s.Thumbnail(t.Context(), g, ref, 5, "video/mp4"); !errors.Is(err, ErrNoThumbnail) {
			t.Fatal(err)
		}
	}
	for range 2 {
		got, err := s.Thumbnail(t.Context(), g, ref, 5, "video/mp4")
		if err != nil || !bytes.Equal(data, got) || calls != 5 {
			t.Fatal(err, calls)
		}
	}
	if err := g.Delete(t.Context(), ref); err != nil {
		t.Fatal(err)
	}
}

type waitingProvider struct {
	Driver
	calls   atomic.Int32
	release chan struct{}
	data    []byte
}

func (p *waitingProvider) thumbnail(ctx context.Context, _ Ref, _ int64, _ string, _ ThumbnailConfig) ([]byte, error) {
	p.calls.Add(1)
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-p.release:
		return p.data, nil
	}
}

func TestThumbnailCache(t *testing.T) {
	p := &waitingProvider{release: make(chan struct{}), data: previewPNG(t)}
	cfg := thumbnailOptions()
	cfg.CacheBytes = int64(len(p.data) * 2)
	s := thumbnailStores(t, cfg)
	load := func(ctx context.Context, key string) error {
		_, err := s.Thumbnail(ctx, p, Ref{Key: key}, 10, "image/png")
		return err
	}
	done := make(chan error, 16)
	for range cap(done) {
		go func() { done <- load(t.Context(), "one") }()
	}
	close(p.release)
	for range cap(done) {
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
	if p.calls.Load() != 1 {
		t.Fatal("duplicate requests", p.calls.Load())
	}
	for _, key := range []string{"two", "one", "three", "one", "two"} {
		if err := load(t.Context(), key); err != nil {
			t.Fatal(err)
		}
	}
	if p.calls.Load() != 4 || len(s.thumbnails.entries) != 2 {
		t.Fatal("unexpected eviction", p.calls.Load())
	}
	for _, driver := range []Driver{p.Driver, local{t.TempDir()}} {
		if _, err := s.Thumbnail(t.Context(), driver, Ref{Key: uuid.NewString()}, 1, "image/png"); !errors.Is(err, ErrNoThumbnail) {
			t.Fatal(err)
		}
	}
}

func TestThumbnailSettings(t *testing.T) {
	p := &waitingProvider{release: make(chan struct{}), data: previewPNG(t)}
	close(p.release)
	cfg := thumbnailOptions()
	cfg.Enabled = false
	settings := Config{
		Default: "disk", MaxBytes: 1000, UserQuotaBytes: 2000, ReadyTTL: "1h", Timeout: "1m", MaxTransfers: 2,
		Avatars:  AvatarConfig{MaxBytes: 1000, MaxPixels: 1000000, MaxEdge: 120, MaxConcurrent: 1},
		Paths:    PathConfig{GroupAvatar: "group-avatars/{conversationId}", TimeZone: "UTC", Avatar: "avatars", Image: "images", Video: "videos", File: "files"},
		Backends: map[string]Backend{"disk": {Type: "local", Directory: "files"}}, Thumbnails: cfg,
	}
	s, err := New(settings, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Thumbnail(t.Context(), p, Ref{Key: "test"}, 5, "image/jpeg"); !errors.Is(err, ErrNoThumbnail) || p.calls.Load() != 0 {
		t.Fatal("disabled thumbnail provider called", err)
	}
	cfg.Enabled = true
	cfg.CacheBytes = 0
	cfg.FFmpegPath = "ffmpeg"
	s = thumbnailStores(t, cfg)
	if s.thumbnails.cfg.FFmpegPath != "" {
		t.Fatal("relative executable allowed")
	}
	for range 2 {
		if _, err := s.Thumbnail(t.Context(), p, Ref{Key: "test"}, 5, "image/jpeg"); err != nil {
			t.Fatal(err)
		}
	}
	if p.calls.Load() != 2 || len(s.thumbnails.entries) != 0 {
		t.Fatal("results cached with cacheBytes=0")
	}
	cfg.MaxConcurrent = 0
	if _, err := newThumbnailCache(cfg); err == nil {
		t.Fatal("accepted invalid concurrency")
	}
}

func TestLocalVideoThumbnail(t *testing.T) {
	exe, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("optional ffmpeg integration")
	}
	// A real, very short video ensures frame zero works and seeking is supported.
	l := local{dir: t.TempDir()}
	ref := Ref{Key: uuid.NewString()}
	cmd := exec.CommandContext(t.Context(), exe, "-nostdin", "-loglevel", "error", "-f", "lavfi", "-i", "testsrc2=s=160x320:r=10", "-frames:v", "2", "-c:v", "mpeg4", "-f", "mp4", ref.Key)
	cmd.Dir = l.dir
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatal(err, string(output))
	}
	f, err := os.Stat(filepath.Join(l.dir, ref.Key))
	if err != nil {
		t.Fatal(err)
	}
	cfg := thumbnailOptions()
	cfg.FFmpegPath = exe
	cfg.MaxBytes = 1 << 20
	got, err := thumbnailStores(t, cfg).Thumbnail(t.Context(), l, ref, f.Size(), "video/mp4")
	if err != nil {
		t.Fatal(err)
	}
	img, err := jpeg.Decode(bytes.NewReader(got))
	if err != nil || img.Bounds().Size() != image.Pt(60, 120) {
		t.Fatal("invalid portrait thumbnail", err)
	}
	cfg.MaxBytes = 16
	if _, err := thumbnailStores(t, cfg).Thumbnail(t.Context(), l, ref, f.Size(), "video/mp4"); !errors.Is(err, ErrNoThumbnail) {
		t.Fatal(err)
	}
	cfg.FFmpegPath = filepath.Join(t.TempDir(), "missing")
	if _, err := thumbnailStores(t, cfg).Thumbnail(t.Context(), l, ref, f.Size(), "video/mp4"); !errors.Is(err, ErrNoThumbnail) {
		t.Fatal(err)
	}
}
