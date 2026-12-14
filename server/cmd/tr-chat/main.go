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
	"github.com/TimeRunis/tr-chat/server/internal/storage"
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
	path := flags.String("config", os.Getenv("TR_CHAT_CONFIG"), "配置文件路径，默认使用程序旁的 config.json")
	flags.String("data", "", "覆盖配置中的 SQLite 数据目录")
	var account, name string
	var inviteID int64
	switch action {
	case "serve":
		flags.String("addr", "", "HTTP 和 WebSocket 监听地址")
		flags.String("registration", "", "自主注册模式（open、invite、closed）")
	case "add-user":
		flags.StringVar(&account, "account", "", "登录账号")
		flags.StringVar(&name, "name", "", "显示名称，默认使用账号")
	case "invite-create":
		flags.Int64("uses", 0, "允许注册的账号数")
		flags.String("ttl", "", "有效期，如 30m、24h、168h")
	case "invite-list", "invite-check":
		// Only common flags apply.
	case "invite-revoke":
		flags.Int64Var(&inviteID, "id", 0, "要撤销的邀请码编号")
	default:
		return errors.New("可用命令为 serve、add-user、invite-create、invite-check、invite-list 和 invite-revoke")
	}
	flags.Usage = func() {
		fmt.Fprintln(flags.Output(), "用法: tr-chat [serve | add-user | invite-create | invite-check | invite-list | invite-revoke] [选项]")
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
	if action == "invite-revoke" && inviteID < 1 {
		return errors.New("请使用 -id 指定有效的邀请码编号")
	}
	file, err := configPath(*path)
	if err != nil {
		return fmt.Errorf("定位或创建配置文件失败: %w", err)
	}
	cfg, err := readConfig(file)
	if err != nil {
		return err
	}
	if err := cfg.resolve(flags); err != nil {
		return fmt.Errorf("配置错误 (%s): %w", file, err)
	}
	db, err := store.Open(ctx, cfg.DataDir)
	if err != nil {
		return err
	}
	defer db.Close()
	switch action {
	case "invite-create":
		invite, err := chat.New(db).CreateInvite(ctx, cfg.Invite.Uses, cfg.inviteTTL)
		if err != nil {
			return err
		}
		_, err = fmt.Fprintf(out, "ID=%d  USES=%d  EXPIRES=%s\nCODE=%s\n", invite.ID, cfg.Invite.Uses, invite.ExpiresAt.Format(time.RFC3339Nano), invite.Code)
		return err
	case "invite-list":
		return listInvites(ctx, db, out)
	case "invite-check":
		raw, err := readSecret("邀请码（CODE= 后的 26 位字符）")
		if err != nil {
			return err
		}
		return checkInvite(ctx, db, raw, out)
	case "invite-revoke":
		if err := chat.New(db).RevokeInvite(ctx, inviteID); err != nil {
			return err
		}
		_, err = fmt.Fprintf(out, "已撤销邀请码 #%d\n", inviteID)
		return err
	case "add-user":
		password, err := readSecret("密码（至少 8 个字符）")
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
	slog.Info("已加载配置", "config", file, "data", cfg.DataDir)
	return serve(ctx, ln, db, chat.RegistrationMode(cfg.Registration), files)
}

func listen(addr string) (net.Listener, error) {
	// Go may otherwise open a dual-stack socket even for the IPv4 wildcard.
	if host, _, _ := net.SplitHostPort(addr); host == net.IPv4zero.String() {
		return net.Listen("tcp4", addr)
	}
	return net.Listen("tcp", addr)
}

func listInvites(ctx context.Context, db *store.DB, out io.Writer) error {
	rows, err := chat.New(db).ListInvites(ctx)
	if err != nil {
		return err
	}
	w := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "ID\tCODE\tSTATUS\tUSED/MAX\tEXPIRES (UTC)")
	for _, row := range rows {
		fmt.Fprintf(w, "%d\t%s\t%s\t%d/%d\t%s\n", row.ID, row.Code, row.Status, row.UsedCount, row.MaxUses, row.ExpiresAt.Format(time.RFC3339Nano))
	}
	return w.Flush()
}

func checkInvite(ctx context.Context, db *store.DB, raw string, out io.Writer) error {
	id, err := chat.New(db).ActiveInviteID(ctx, raw)
	switch {
	case errors.Is(err, chat.ErrInviteDigest):
		return errors.New("输入的是 64 位摘要，请使用创建时 CODE= 后的 26 位原码")
	case errors.Is(err, chat.ErrInviteRequired):
		return errors.New("请输入邀请码")
	case errors.Is(err, chat.ErrInvalidInvite):
		return errors.New("当前数据库中没有匹配的有效邀请码，请检查原码和 invite-list")
	case err != nil:
		return err
	}
	_, err = fmt.Fprintf(out, "ID=%d  STATUS=active  未扣除使用次数\n", id)
	return err
}

func readSecret(prompt string) (string, error) {
	fd := int(os.Stdin.Fd())
	if term.IsTerminal(fd) {
		fmt.Fprint(os.Stderr, prompt, " ")
		pw, err := term.ReadPassword(fd)
		fmt.Fprintln(os.Stderr)
		return string(pw), err
	}
	scanner := bufio.NewScanner(os.Stdin)
	if scanner.Scan() {
		return scanner.Text(), nil
	}
	if err := scanner.Err(); err != nil {
		return "", err
	}
	return "", errors.New("请从标准输入提供一行" + prompt)
}

func serve(ctx context.Context, ln net.Listener, db *store.DB, mode chat.RegistrationMode, files *storage.Stores) error {
	api := httpapi.WithFiles(db, mode, files)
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
