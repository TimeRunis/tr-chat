package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"text/tabwriter"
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
	return runWithOutput(ctx, args, os.Stdout)
}

func runWithOutput(ctx context.Context, args []string, out io.Writer) error {
	action := "serve"
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		action, args = args[0], args[1:]
	}
	flags := flag.NewFlagSet("tr-chat "+action, flag.ContinueOnError)
	dir := flags.String("data", setting("TR_CHAT_DATA", "data"), "SQLite 数据目录")
	var addr, account, name, registration string
	var uses, inviteID int64
	var ttl time.Duration
	switch action {
	case "serve":
		flags.StringVar(&addr, "addr", setting("TR_CHAT_ADDR", "127.0.0.1:8080"), "HTTP 监听地址")
		flags.StringVar(&registration, "registration", setting("TR_CHAT_REGISTRATION", string(chat.RegistrationInvite)), "自主注册模式（open、invite、closed）")
	case "add-user":
		flags.StringVar(&account, "account", "", "登录账号")
		flags.StringVar(&name, "name", "", "显示名称，默认使用账号")
	case "invite-create":
		flags.Int64Var(&uses, "uses", 1, "允许注册的账号数")
		flags.DurationVar(&ttl, "ttl", 7*24*time.Hour, "有效期，如 30m、24h、168h")
	case "invite-list":
		// Only the common data directory flag applies.
	case "invite-revoke":
		flags.Int64Var(&inviteID, "id", 0, "要撤销的邀请码编号")
	default:
		return errors.New("可用命令为 serve、add-user、invite-create、invite-list 和 invite-revoke")
	}
	flags.Usage = func() {
		fmt.Fprintln(flags.Output(), "用法: tr-chat [serve | add-user | invite-create | invite-list | invite-revoke] [选项]")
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
	mode := chat.RegistrationMode(registration)
	if action == "serve" && !mode.Valid() {
		return errors.New("注册模式仅支持 open、invite、closed")
	}
	if action == "invite-create" && (uses < 1 || ttl < time.Second) {
		return errors.New("-uses 必须为正整数，-ttl 至少为 1s")
	}
	if action == "invite-revoke" && inviteID < 1 {
		return errors.New("请使用 -id 指定有效的邀请码编号")
	}
	db, err := store.Open(ctx, *dir)
	if err != nil {
		return err
	}
	defer db.Close()
	switch action {
	case "invite-create":
		invite, err := chat.New(db).CreateInvite(ctx, uses, ttl)
		if err != nil {
			return err
		}
		_, err = fmt.Fprintf(out, "ID=%d  USES=%d  EXPIRES=%s\nCODE=%s\n", invite.ID, uses, invite.ExpiresAt.Format(time.RFC3339Nano), invite.Code)
		return err
	case "invite-list":
		return listInvites(ctx, db, out)
	case "invite-revoke":
		if err := chat.New(db).RevokeInvite(ctx, inviteID); err != nil {
			return err
		}
		_, err = fmt.Fprintf(out, "已撤销邀请码 #%d\n", inviteID)
		return err
	case "add-user":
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
	return serve(ctx, ln, db, mode)
}

func listInvites(ctx context.Context, db *store.DB, out io.Writer) error {
	rows, err := db.Read.ListInvites(ctx)
	if err != nil {
		return err
	}
	now := time.Now().UnixMilli()
	w := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "ID\tSTATUS\tUSED/MAX\tEXPIRES (UTC)")
	for _, row := range rows {
		status := "active"
		switch {
		case row.RevokedAt.Valid:
			status = "revoked"
		case row.ExpiresAt <= now:
			status = "expired"
		case row.UsedCount >= row.MaxUses:
			status = "exhausted"
		}
		fmt.Fprintf(w, "%d\t%s\t%d/%d\t%s\n", row.ID, status, row.UsedCount, row.MaxUses, time.UnixMilli(row.ExpiresAt).UTC().Format(time.RFC3339Nano))
	}
	return w.Flush()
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

func serve(ctx context.Context, ln net.Listener, db *store.DB, mode chat.RegistrationMode) error {
	api := httpapi.New(db, mode)
	defer api.Close()
	server := &http.Server{Handler: api, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 15 * time.Second, WriteTimeout: 20 * time.Second, IdleTimeout: 60 * time.Second, MaxHeaderBytes: 32 << 10}
	result := make(chan error, 1)
	go func() { result <- server.Serve(ln) }()
	slog.Info("TR Chat light", "addr", ln.Addr().String(), "registration", mode)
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
