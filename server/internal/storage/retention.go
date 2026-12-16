package storage

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"time"
)

type RetentionConfig struct {
	CheckMissing bool   `json:"checkMissing"`
	KeepDays     int    `json:"keepDays"`
	RunAt        string `json:"runAt"`
	BatchSize    int    `json:"batchSize"`
}

func (c RetentionConfig) validate() error {
	if c == (RetentionConfig{}) {
		return nil
	}
	if c.KeepDays < 0 || c.KeepDays > int(math.MaxInt64/(24*time.Hour)) {
		return errors.New("files.retention.keepDays 超出范围，0 关闭自动删除，正整数指定保留天数")
	}
	if c.BatchSize < 1 || c.BatchSize > 1000 {
		return errors.New("files.retention.batchSize 必须在 1 到 1000 之间")
	}
	if _, err := time.Parse("15:04", c.RunAt); err != nil || len(c.RunAt) != 5 {
		return errors.New("files.retention.runAt 需使用 24 小时制 HH:mm")
	}
	return nil
}

func (s *Stores) NextRetention(now time.Time) time.Time {
	hm, _ := time.Parse("15:04", s.Retention.RunAt) // validated at startup
	localNow := now.In(s.paths.zone)
	y, m, d := localNow.Date()
	next := time.Date(y, m, d, hm.Hour(), hm.Minute(), 0, 0, s.paths.zone)
	if !next.After(now) {
		next = time.Date(y, m, d+1, hm.Hour(), hm.Minute(), 0, 0, s.paths.zone)
	}
	return next
}

// Exists reports false with a nil error only for confirmed missing objects.
// The check never opens a content stream or uses a temporary download URL.
type ExistenceDriver interface {
	Exists(context.Context, Ref) (bool, error)
}

func (l local) Exists(ctx context.Context, ref Ref) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	if !validKey(ref.Key) {
		return false, os.ErrInvalid
	}
	root, err := os.OpenRoot(l.dir)
	if err != nil {
		return false, err
	}
	defer root.Close()
	info, err := root.Stat(filepath.FromSlash(ref.Key))
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !info.Mode().IsRegular() {
		return false, os.ErrInvalid
	}
	return true, nil
}

func (g *graph) Exists(ctx context.Context, ref Ref) (bool, error) {
	if ref.Item == "" || !validGraphKey(ref.Key) {
		return false, os.ErrInvalid
	}
	res, err := g.request(ctx, http.MethodGet, g.item(ref)+"?$select=id", true, nil, 0, 0, 0)
	if err != nil {
		return false, err
	}
	if res.StatusCode == http.StatusNotFound {
		res.Body.Close()
		// Graph can hide a whole library behind a 404 when access changes.
		return false, g.checkFolder(ctx)
	}
	defer res.Body.Close()
	var item struct{ ID string }
	if res.StatusCode != http.StatusOK || decodeResponse(res, &item) != nil || item.ID != ref.Item {
		return false, fmt.Errorf("SharePoint 无法核实附件 (HTTP %d)", res.StatusCode)
	}
	return true, nil
}
