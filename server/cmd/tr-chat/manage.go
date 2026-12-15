package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"text/tabwriter"
	"time"

	"github.com/TimeRunis/tr-chat/server/internal/auth"
	"github.com/TimeRunis/tr-chat/server/internal/config"
	"golang.org/x/term"
)

func (cmd *command) manage(ctx context.Context, accounts *auth.Service, cfg config.Config, out io.Writer) error {
	switch cmd.action {
	case "invite-create":
		invite, err := accounts.CreateInvite(ctx, cfg.Invite.Uses, cfg.InviteTTL)
		if err != nil {
			return err
		}
		_, err = fmt.Fprintf(out, "ID=%d  USES=%d  EXPIRES=%s\nCODE=%s\n", invite.ID, cfg.Invite.Uses, invite.ExpiresAt.Format(time.RFC3339Nano), invite.Code)
		return err
	case "invite-list":
		return listInvites(ctx, accounts, out)
	case "invite-check":
		raw, err := readSecret("邀请码（CODE= 后的 26 位字符）")
		if err != nil {
			return err
		}
		return checkInvite(ctx, accounts, raw, out)
	case "invite-revoke":
		if err := accounts.RevokeInvite(ctx, cmd.inviteID); err != nil {
			return err
		}
		_, err := fmt.Fprintf(out, "已撤销邀请码 #%d\n", cmd.inviteID)
		return err
	case "add-user":
		password, err := readSecret("密码（至少 8 个字符）")
		if err != nil {
			return err
		}
		id, err := accounts.CreateUser(ctx, cmd.account, cmd.name, password)
		if err != nil {
			return fmt.Errorf("创建账号失败（密码至少 8 个字符）: %w", err)
		}
		slog.Info("账号已创建", "userId", id)
		return nil
	}

	return errors.New("unknown command")
}

func listInvites(ctx context.Context, accounts *auth.Service, out io.Writer) error {
	rows, err := accounts.ListInvites(ctx)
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

func checkInvite(ctx context.Context, accounts *auth.Service, raw string, out io.Writer) error {
	id, err := accounts.ActiveInviteID(ctx, raw)
	switch {
	case errors.Is(err, auth.ErrInviteDigest):
		return errors.New("输入的是 64 位摘要，请使用创建时 CODE= 后的 26 位原码")
	case errors.Is(err, auth.ErrInviteRequired):
		return errors.New("请输入邀请码")
	case errors.Is(err, auth.ErrInvalidInvite):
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
