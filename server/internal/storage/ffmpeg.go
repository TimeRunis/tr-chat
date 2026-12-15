package storage

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"strconv"
)

func (l local) thumbnail(ctx context.Context, ref Ref, size int64, mediaType string, cfg ThumbnailConfig) ([]byte, error) {
	if cfg.FFmpegPath == "" {
		return nil, ErrNoThumbnail
	}
	f, err := l.open(ref, size)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	// fd: keeps the file seekable for MP4 with trailing metadata. Give the
	// demuxer only the already-open descriptor, no file or network protocols.
	scale := fmt.Sprintf("scale=w='min(%d,iw)':h='min(%d,ih)':force_original_aspect_ratio=decrease,setsar=1", cfg.MaxEdge, cfg.MaxEdge)
	cmd := exec.CommandContext(ctx, cfg.FFmpegPath,
		"-nostdin", "-loglevel", "error", "-threads", "1", "-filter_threads", "1",
		"-max_pixels", strconv.Itoa(cfg.MaxPixels), "-protocol_whitelist", "fd",
		"-f", formats[mediaType].demuxer, "-i", "fd:",
		"-map", "0:v:0", "-an", "-sn", "-dn", "-vf", scale, "-frames:v", "1",
		"-map_metadata", "-1", "-c:v", "mjpeg", "-threads", "1", "-q:v", strconv.Itoa(cfg.JPEGQScale),
		"-f", "image2pipe", "pipe:1")
	cmd.Stdin = f
	out, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err = cmd.Start(); err != nil {
		return nil, err
	}
	data, err := io.ReadAll(io.LimitReader(out, int64(cfg.MaxBytes)+1))
	if err != nil || Size(len(data)) > cfg.MaxBytes {
		_ = cmd.Process.Kill()
	}
	waitErr := cmd.Wait()
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if err != nil {
		return nil, err
	}
	var exit *exec.ExitError
	if errors.As(waitErr, &exit) || Size(len(data)) > cfg.MaxBytes || !bytes.HasSuffix(data, []byte{0xff, 0xd9}) {
		return nil, ErrNoThumbnail
	}
	return data, waitErr
}
