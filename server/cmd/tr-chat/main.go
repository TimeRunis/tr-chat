package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"github.com/TimeRunis/tr-chat/server/internal/auth"
	"github.com/TimeRunis/tr-chat/server/internal/store"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, os.Args[1:]); err != nil && !errors.Is(err, flag.ErrHelp) {
		slog.Error("tr-chat", "error", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string) error {
	return runWithOutput(ctx, args, os.Stdout)
}

func runWithOutput(ctx context.Context, args []string, out io.Writer) error {
	action := "serve"
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		action, args = args[0], args[1:]
	}

	cmd := command{action: action}
	if err := cmd.parse(args); err != nil {
		return err
	}
	file, err := configPath(cmd.config)
	if err != nil {
		return fmt.Errorf("定位或创建配置文件失败: %w", err)
	}
	cfg, err := readConfig(file)
	if err != nil {
		return err
	}
	if err := cfg.Resolve(cmd.flags); err != nil {
		return fmt.Errorf("配置错误 (%s): %w", file, err)
	}
	db, err := store.Open(ctx, cfg.DataDir)
	if err != nil {
		return err
	}
	defer db.Close()

	if action == "serve" {
		return runServer(ctx, db, file, cfg)
	}
	return cmd.manage(ctx, auth.New(db), cfg, out)
}
