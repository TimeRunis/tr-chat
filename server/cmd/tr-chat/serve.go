package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"path/filepath"
	"time"

	"github.com/TimeRunis/tr-chat/server/internal/app"
	"github.com/TimeRunis/tr-chat/server/internal/auth"
	"github.com/TimeRunis/tr-chat/server/internal/config"
	"github.com/TimeRunis/tr-chat/server/internal/storage"
	"github.com/TimeRunis/tr-chat/server/internal/store"
	"github.com/gofrs/flock"
)

func runServer(ctx context.Context, db *store.DB, file string, cfg config.Config) error {
	slog.Info("已加载配置", "config", file, "data", db.DataDir(), "defaultStorage", cfg.Files.Default)
	lock := flock.New(filepath.Join(cfg.DataDir, "server.lock"))
	ok, err := lock.TryLock()
	if err != nil {
		return err
	}
	if !ok {
		return errors.New("此数据目录已有服务在运行")
	}
	defer lock.Close()
	files, err := storage.New(cfg.Files, db.DataDir())
	if err != nil {
		return fmt.Errorf("附件配置错误: %w", err)
	}
	ln, err := listen(cfg.Addr)
	if err != nil {
		return err
	}
	return serve(ctx, ln, db, auth.RegistrationMode(cfg.Registration), files)
}

func listen(addr string) (net.Listener, error) {
	// Go may otherwise open a dual-stack socket even for the IPv4 wildcard.
	if host, _, _ := net.SplitHostPort(addr); host == net.IPv4zero.String() {
		return net.Listen("tcp4", addr)
	}
	return net.Listen("tcp", addr)
}

func serve(ctx context.Context, ln net.Listener, db *store.DB, mode auth.RegistrationMode, files *storage.Stores) error {
	api := app.New(db, mode, files)
	defer api.Close()
	server := &http.Server{Handler: api, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 15 * time.Second, WriteTimeout: 20 * time.Second, IdleTimeout: 60 * time.Second, MaxHeaderBytes: 32 << 10}
	result := make(chan error, 1)
	go func() { result <- server.Serve(ln) }()
	slog.Info("TR Chat Light", "version", version, "addr", ln.Addr().String(), "registration", mode)
	select {
	case err := <-result:
		return err
	case <-ctx.Done():
		shutdown, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := server.Shutdown(shutdown); err != nil {
			server.Close()
			return err
		}
		if err := <-result; !errors.Is(err, http.ErrServerClosed) {
			return err
		}
		return nil
	}
}
