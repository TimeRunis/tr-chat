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
	"runtime"
	"strings"
	"syscall"

	"github.com/TimeRunis/tr-chat/server/internal/auth"
	"github.com/TimeRunis/tr-chat/server/internal/store"
	"golang.org/x/term"
)

const version = "v1.0.5"

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, os.Args[1:]); err != nil && !errors.Is(err, flag.ErrHelp) {
		slog.Error("tr-chat", "error", err)
		// Keep a Windows console opened by a double click visible on startup failure.
		if runtime.GOOS == "windows" && len(os.Args) == 1 && term.IsTerminal(int(os.Stdin.Fd())) && term.IsTerminal(int(os.Stderr.Fd())) {
			stop()
			fmt.Fprintln(os.Stderr, "启动失败，按回车键退出。")
			_, _ = fmt.Scanln()
		}
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string) error {
	return runWithOutput(ctx, args, os.Stdout)
}

func runWithOutput(ctx context.Context, args []string, out io.Writer) error {
	if len(args) == 1 && (args[0] == "version" || args[0] == "--version") {
		_, err := fmt.Fprintln(out, "TR Chat Light", version)
		return err
	}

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
