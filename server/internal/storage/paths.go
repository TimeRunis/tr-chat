package storage

import (
	"fmt"
	"math"
	"path"
	"strconv"
	"strings"
	"time"
	_ "time/tzdata"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"
)

// Templates describe subdirectories only. The server always chooses the object name.
type PathConfig struct {
	TimeZone    string `json:"timeZone"`
	Avatar      string `json:"avatar"`
	GroupAvatar string `json:"groupAvatar"`
	Sticker     string `json:"sticker"`
	Image       string `json:"image"`
	Video       string `json:"video"`
	File        string `json:"file"`
}

type objectPaths struct {
	PathConfig
	zone *time.Location
}

// Validate lets the CLI reject bad templates before opening or migrating the database.
func (cfg PathConfig) Validate() error {
	_, err := newObjectPaths(cfg)
	return err
}

func newObjectPaths(cfg PathConfig) (objectPaths, error) {
	zone, err := time.LoadLocation(cfg.TimeZone)
	if err != nil || cfg.TimeZone == "" {
		return objectPaths{}, fmt.Errorf("files.paths.timeZone 无效 %q", cfg.TimeZone)
	}
	if cfg.Sticker == "" {
		cfg.Sticker = "stickers"
	}
	p := objectPaths{cfg, zone}
	// Check even unused categories at startup, including space for 64-bit IDs.
	for _, kind := range []string{"avatar", "groupAvatar", "sticker", "image", "video", "file"} {
		if _, err := p.directory(kind, math.MaxInt64, math.MaxInt64, time.Now()); err != nil {
			return objectPaths{}, err
		}
	}
	return p, nil
}

func (p objectPaths) directory(kind string, uid, cid int64, at time.Time) (string, error) {
	var pattern string
	switch kind {
	case "avatar":
		pattern = p.Avatar
	case "groupAvatar":
		pattern = p.GroupAvatar
	case "sticker":
		pattern = p.Sticker
	case "image":
		pattern = p.Image
	case "video":
		pattern = p.Video
	case "file":
		pattern = p.File
	}
	t := at.In(p.zone)
	vars := []string{
		"{year}", t.Format("2006"), "{month}", t.Format("01"), "{day}", t.Format("02"),
		"{hour}", t.Format("15"), "{minute}", t.Format("04"), "{second}", t.Format("05"),
		"{date}", t.Format("2006-01-02"), "{category}", kind, "{userId}", strconv.FormatInt(uid, 10),
	}
	if kind != "avatar" && kind != "sticker" {
		vars = append(vars, "{conversationId}", strconv.FormatInt(cid, 10))
	}
	dir := strings.NewReplacer(vars...).Replace(pattern)
	if !validDirectory(dir) {
		return "", fmt.Errorf("files.paths.%s 目录或变量无效 %q", kind, pattern)
	}
	return dir, nil
}

// Use the same relative, slash-separated key on Windows, Unix and Graph.
// Recheck keys read from the database independently of the current templates.
func validDirectory(dir string) bool {
	if len(dir) > 200 || strings.Count(dir, "/") >= 16 || !utf8.ValidString(dir) ||
		strings.ContainsAny(dir, "{}\\:\"*?<>|%#") || strings.IndexFunc(dir, unicode.IsControl) >= 0 {
		return false
	}
	for part := range strings.SplitSeq(dir, "/") {
		if part == "" || strings.TrimSpace(part) != part || strings.HasSuffix(part, ".") {
			return false
		}
		base, _, _ := strings.Cut(part, ".")
		base = strings.ToUpper(strings.TrimSpace(base))
		switch base {
		case "CON", "PRN", "AUX", "NUL", "CONIN$", "CONOUT$":
			return false
		}
		if len(base) == 4 && (strings.HasPrefix(base, "COM") || strings.HasPrefix(base, "LPT")) && base[3] >= '0' && base[3] <= '9' {
			return false
		}
	}
	return true
}

func (s *Stores) AvatarKey(uid, cid int64, mediaType string, at time.Time) (string, error) {
	if cid > 0 {
		return s.objectKey("groupAvatar", mediaType, uid, cid, at)
	}
	return s.objectKey("avatar", mediaType, uid, 0, at)
}

func (s *Stores) StickerKey(mediaType string, uid int64, at time.Time) (string, error) {
	return s.objectKey("sticker", mediaType, uid, 0, at)
}

func (s *Stores) AttachmentKey(mediaType string, uid, cid int64, at time.Time) (string, error) {
	kind := "file"
	switch {
	case strings.HasPrefix(mediaType, "image/"):
		kind = "image"
	case strings.HasPrefix(mediaType, "video/"):
		kind = "video"
	}
	return s.objectKey(kind, mediaType, uid, cid, at)
}

func (s *Stores) objectKey(kind, mediaType string, uid, cid int64, at time.Time) (string, error) {
	dir, err := s.paths.directory(kind, uid, cid, at)
	if err != nil {
		return "", err
	}
	name := uuid.NewString()
	if s.Default.Kind == "sharepoint" {
		// SharePoint uses the suffix to select a native preview handler.
		name += formats[mediaType].suffix
	}
	return dir + "/" + name, nil
}

func validKey(key string) bool {
	dir, name := path.Split(key)
	if dir != "" && !validDirectory(strings.TrimSuffix(dir, "/")) {
		return false
	}
	// Bare UUIDs remain valid for objects stored before directory templates.
	id, err := uuid.Parse(name)
	return err == nil && id.String() == name
}
