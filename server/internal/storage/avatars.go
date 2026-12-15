package storage

import (
	"bytes"
	"errors"
	"image"
	_ "image/jpeg"
	"image/png"
	"io"

	"golang.org/x/image/draw"
	_ "golang.org/x/image/webp"
)

type AvatarConfig struct {
	MaxBytes      int64 `json:"maxBytes"`
	MaxPixels     int   `json:"maxPixels"`
	MaxEdge       int   `json:"maxEdge"`
	MaxConcurrent int   `json:"maxConcurrent"`
}

var (
	ErrAvatarFormat = errors.New("invalid avatar image")
	ErrAvatarSize   = errors.New("avatar too large")
	ErrAvatarBusy   = errors.New("avatar processing busy")
)

// PrepareAvatar stores only the rendered square, discarding original metadata.
func (s *Stores) PrepareAvatar(src io.ReaderAt, size int64) ([]byte, error) {
	if size > s.Avatars.MaxBytes {
		return nil, ErrAvatarSize
	}
	select {
	case s.avatarSlots <- struct{}{}:
		defer func() { <-s.avatarSlots }()
	default:
		return nil, ErrAvatarBusy
	}
	cfg, format, err := image.DecodeConfig(io.NewSectionReader(src, 0, size))
	if err != nil || (format != "png" && format != "jpeg" && format != "webp") || cfg.Width < 1 || cfg.Height < 1 {
		return nil, ErrAvatarFormat
	}
	if cfg.Width > s.Avatars.MaxPixels/cfg.Height {
		return nil, ErrAvatarSize
	}
	img, _, err := image.Decode(io.NewSectionReader(src, 0, size))
	if err != nil || img.Bounds().Size() != image.Pt(cfg.Width, cfg.Height) {
		return nil, ErrAvatarFormat
	}
	side := min(cfg.Width, cfg.Height)
	corner := img.Bounds().Min.Add(image.Pt((cfg.Width-side)/2, (cfg.Height-side)/2))
	square := image.Rect(0, 0, side, side).Add(corner)
	edge := min(side, s.Avatars.MaxEdge)
	dst := image.NewNRGBA(image.Rect(0, 0, edge, edge))
	draw.ApproxBiLinear.Scale(dst, dst.Bounds(), img, square, draw.Src, nil)
	var out bytes.Buffer
	if err := png.Encode(&out, dst); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}
