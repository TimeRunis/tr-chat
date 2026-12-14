package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/TimeRunis/tr-chat/server/internal/chat"
	"github.com/TimeRunis/tr-chat/server/internal/httpapi"
	"github.com/TimeRunis/tr-chat/server/internal/store"
	"github.com/gofrs/flock"
	"golang.org/x/term"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, os.Args[1:]); err != nil && !errors.Is(err, flag.ErrHelp) {
		slog.Error("tr-chat", "error", err)
		os.Exit(1)
	}
}

func setting(name, fallback string) string {
	if v := os.Getenv(name); v != "" {
		return v
	}
	return fallback
}

func run(ctx context.Context, args []string) error {
	action := "serve"
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		action, args = args[0], args[1:]
	}
	flags := flag.NewFlagSet("tr-chat "+action, flag.ContinueOnError)
	dir := flags.String("data", setting("TR_CHAT_DATA", "data"), "SQLite 数据目录")
	var addr, account, name string
	switch action {
	case "serve":
		flags.StringVar(&addr, "addr", setting("TR_CHAT_ADDR", "127.0.0.1:8080"), "HTTP 监听地址")
	case "add-user":
		flags.StringVar(&account, "account", "", "登录账号")
		flags.StringVar(&name, "name", "", "显示名称，默认使用账号")
	default:
		return errors.New("可用命令为 serve 和 add-user")
	}
	flags.Usage = func() {
		fmt.Fprintln(flags.Output(), "用法: tr-chat [serve | add-user] [选项]")
		flags.PrintDefaults()
	}
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 {
		return errors.New("存在未识别的参数")
	}
	if action == "add-user" && strings.TrimSpace(account) == "" {
		return errors.New("请通过 -account 指定账号")
	}
	db, err := store.Open(ctx, *dir)
	if err != nil {
		return err
	}
	defer db.Close()
	if action == "add-user" {
		password, err := readPassword()
		if err != nil {
			return err
		}
		id, err := chat.New(db).CreateUser(ctx, account, name, password)
		if err != nil {
			return fmt.Errorf("创建账号失败（密码至少 8 个字符）: %w", err)
		}
		slog.Info("账号已创建", "userId", id)
		return nil
	}
	lock := flock.New(filepath.Join(*dir, "server.lock"))
	ok, err := lock.TryLock()
	if err != nil {
		return err
	}
	if !ok {
		return errors.New("此数据目录已有服务在运行")
	}
	defer lock.Close()
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}
	return serve(ctx, ln, db)
}

func readPassword() (string, error) {
	fd := int(os.Stdin.Fd())
	if term.IsTerminal(fd) {
		fmt.Fprint(os.Stderr, "密码（至少 8 个字符） ")
		pw, err := term.ReadPassword(fd)
		fmt.Fprintln(os.Stderr)
		return string(pw), err
	}
	scanner := bufio.NewScanner(os.Stdin)
	if scanner.Scan() {
		return scanner.Text(), nil
	}
	return "", errors.New("请从标准输入提供一行密码")
}

func serve(ctx context.Context, ln net.Listener, db *store.DB) error {
	api := httpapi.New(db)
	defer api.Close()
	server := &http.Server{Handler: api, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 15 * time.Second, WriteTimeout: 20 * time.Second, IdleTimeout: 60 * time.Second, MaxHeaderBytes: 32 << 10}
	result := make(chan error, 1)
	go func() { result <- server.Serve(ln) }()
	slog.Info("TR Chat light", "addr", ln.Addr().String())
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
