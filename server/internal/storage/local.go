package storage

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
)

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
	// A crash during the final copy may leave this private key's staging file.
	if err := root.Remove(tmp); err != nil && !errors.Is(err, os.ErrNotExist) {
		return Ref{}, err
	}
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
