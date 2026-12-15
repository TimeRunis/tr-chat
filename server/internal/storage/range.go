package storage

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
)

// RangeDriver avoids fetching and discarding bytes before the resume offset.
type RangeDriver interface {
	OpenRange(context.Context, Ref, int64, int64, int64) (io.ReadCloser, error)
}

func (l local) OpenRange(_ context.Context, ref Ref, size, start, length int64) (io.ReadCloser, error) {
	if start < 0 || length <= 0 || length > size-start {
		return nil, os.ErrInvalid
	}
	f, err := l.open(ref, size)
	if err != nil {
		return nil, err
	}
	return struct {
		io.Reader
		io.Closer
	}{io.NewSectionReader(f, start, length), f}, nil
}

func (g *graph) OpenRange(ctx context.Context, ref Ref, size, start, length int64) (io.ReadCloser, error) {
	if start < 0 || length <= 0 || length > size-start {
		return nil, os.ErrInvalid
	}
	res, err := g.readContent(ctx, ref, "/content", start, length)
	if err != nil {
		return nil, err
	}
	expected := fmt.Sprintf("bytes %d-%d/%d", start, start+length-1, size)
	if res.StatusCode != http.StatusPartialContent || res.Header.Get("Content-Range") != expected || res.ContentLength >= 0 && res.ContentLength != length {
		res.Body.Close()
		return nil, errors.New("SharePoint returned an unexpected byte range")
	}
	return res.Body, nil
}
