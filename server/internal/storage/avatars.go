package storage

import (
	"errors"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"io"

	_ "golang.org/x/image/webp"
)

type AvatarConfig struct {
	MaxBytes      Size `json:"maxBytes"`
	MaxConcurrent int  `json:"maxConcurrent"`
	// Older templates included resize settings. Dimensions are now fixed.
	MaxPixels int `json:"maxPixels,omitempty"`
	MaxEdge   int `json:"maxEdge,omitempty"`
}

const AvatarEdge = 512

var (
	ErrAvatarFormat     = errors.New("invalid avatar image")
	ErrAvatarSize       = errors.New("avatar too large")
	ErrAvatarDimensions = errors.New("expected a 512x512 avatar")
	ErrAvatarBusy       = errors.New("avatar validation busy")
)

func AvatarType(mediaType string) bool {
	return mediaType == "image/png" || mediaType == "image/jpeg" || mediaType == "image/webp"
}

// Check the header before decoding. Decode only to reject broken images;
// the caller writes the original bytes, including the original image format.
func (s *Stores) ValidateAvatar(src io.ReaderAt, size int64) (string, error) {
	if size < 1 || size > int64(s.Avatars.MaxBytes) {
		return "", ErrAvatarSize
	}
	select {
	case s.avatarSlots <- struct{}{}:
		defer func() { <-s.avatarSlots }()
	default:
		return "", ErrAvatarBusy
	}
	cfg, format, err := image.DecodeConfig(io.NewSectionReader(src, 0, size))
	if err != nil || !AvatarType("image/"+format) {
		return "", ErrAvatarFormat
	}
	if cfg.Width != AvatarEdge || cfg.Height != AvatarEdge {
		return "", ErrAvatarDimensions
	}
	img, _, err := image.Decode(io.NewSectionReader(src, 0, size))
	if err != nil || img.Bounds().Size() != image.Pt(AvatarEdge, AvatarEdge) {
		return "", ErrAvatarFormat
	}
	return "image/" + format, nil
}
