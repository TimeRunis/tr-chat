package storage

import (
	"errors"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

func pathSettings() PathConfig {
	return PathConfig{
		TimeZone: "Asia/Shanghai", Avatar: "avatars/{userId}", GroupAvatar: "group-avatars/{conversationId}",
		Sticker: "表情包/{year}/{month}/{userId}",
		Image:   "images/{year}/{month}/{day}", Video: "视频 库/{date}/{hour}-{minute}-{second}",
		File: "{category}/{conversationId}/user-{userId}",
	}
}

func TestPathExpansion(t *testing.T) {
	p, err := newObjectPaths(pathSettings())
	if err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 12, 31, 16, 2, 3, 0, time.UTC)
	for _, kind := range []string{"local", "sharepoint"} {
		s := Stores{Default: Target{Kind: kind}, paths: p}
		for _, tc := range []struct{ media, dir, suffix string }{
			{"image/jpeg", "images/2027/01/01", ".jpg"},
			{"video/mp4", "视频 库/2027-01-01/00-02-03", ".mp4"},
			{"application/pdf", "file/45/user-12", ""},
			{"avatar", "avatars/12", ".png"},
			{"groupAvatar", "group-avatars/45", ".png"},
			{"sticker", "表情包/2027/01/12", ".gif"},
		} {
			var key string
			var err error
			switch tc.media {
			case "avatar":
				key, err = s.AvatarKey(12, 0, "image/png", at)
			case "groupAvatar":
				key, err = s.AvatarKey(12, 45, "image/png", at)
			case "sticker":
				key, err = s.StickerKey("image/gif", 12, at)
			default:
				key, err = s.AttachmentKey(tc.media, 12, 45, at)
			}
			if err != nil || path.Dir(key) != tc.dir {
				t.Fatal(key, err)
			}
			if kind == "local" && !validKey(key) || kind == "sharepoint" && (!validGraphKey(key) || path.Ext(key) != tc.suffix) {
				t.Fatal(key)
			}
		}
	}
	if dir, err := p.directory("image", 12, 45, at.Add(-3*time.Minute)); err != nil || dir != "images/2026/12/31" {
		t.Fatal(dir, err)
	}
}

func TestRejectInvalidPaths(t *testing.T) {
	for _, bad := range []string{"", "/dir", "C:/dir", "..", "x/../y", "dir/./x", "dir//x", "x/", `x\dir`, "{%}", "CON.txt", "x/ NUL", "x/dir.", "x/COM1", "a?b", "{unknown}", "{year", "{conversationId}", strings.Repeat("x", 201), strings.Repeat("a/", 16) + "z"} {
		cfg := pathSettings()
		cfg.Avatar = bad
		if _, err := newObjectPaths(cfg); err == nil || !strings.Contains(err.Error(), "files.paths.avatar") {
			t.Errorf("accepted avatar directory %q: %v", bad, err)
		}
		key := bad + "/" + uuid.NewString()
		if validKey(key) || validGraphKey(key+".png") {
			t.Errorf("accepted invalid key %q", key)
		}
	}
	cfg := pathSettings()
	cfg.TimeZone = "Asia/Invalid"
	if _, err := newObjectPaths(cfg); err == nil {
		t.Fatal("accepted invalid time zone")
	}
}

func TestStoredKeysIndependentOfTemplate(t *testing.T) {
	dir := t.TempDir()
	cfg := Config{Default: "disk", MaxBytes: 1000, UserQuotaBytes: 2000, MaxTransfers: 1, ReadyTTL: "1h", Timeout: "1m",
		Paths: pathSettings(), Avatars: AvatarConfig{MaxBytes: 1000, MaxPixels: 10000, MaxEdge: 64, MaxConcurrent: 1},
		Backends: map[string]Backend{"disk": {Type: "local", Directory: "disk"}}}
	s, err := New(cfg, dir)
	if err != nil {
		t.Fatal(err)
	}
	key, err := s.AttachmentKey("video/mp4", 7, 21, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	for _, name := range []string{uuid.NewString(), key} {
		ref, err := s.Default.Driver.Put(ctx, name, strings.NewReader("hello"), 5)
		if err != nil || ref.Key != name {
			t.Fatal(ref, err)
		}
		cfg.Paths.Video = "other"
		next, err := New(cfg, dir)
		if err != nil || next.Default.ID != s.Default.ID {
			t.Fatal(err)
		}
		driver := next.Targets[s.Default.ID].Driver
		body, err := driver.Open(ctx, ref, 5)
		if err != nil {
			t.Fatal(err)
		}
		data, err := io.ReadAll(body)
		body.Close()
		if err != nil || string(data) != "hello" {
			t.Fatal(err)
		}
		if err := driver.Delete(ctx, ref); err != nil {
			t.Fatal(err)
		}
		if _, err = os.Stat(filepath.Join(dir, "disk", name)); !errors.Is(err, os.ErrNotExist) {
			t.Fatal(err)
		}
	}
}
