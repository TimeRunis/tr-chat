package main

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"strings"
)

type command struct {
	flags                         *flag.FlagSet
	action, config, account, name string
	inviteID                      int64
}

func (cmd *command) parse(args []string) error {
	flags := flag.NewFlagSet("tr-chat "+cmd.action, flag.ContinueOnError)
	cmd.flags = flags
	flags.StringVar(&cmd.config, "config", os.Getenv("TR_CHAT_CONFIG"), "配置文件路径，默认使用程序旁的 config.json")
	flags.String("data", "", "覆盖配置中的 SQLite 数据目录")

	switch cmd.action {
	case "serve":
		flags.String("addr", "", "HTTP 和 WebSocket 监听地址")
		flags.String("registration", "", "自主注册模式（open、invite、closed）")
	case "add-user":
		flags.StringVar(&cmd.account, "account", "", "登录账号")
		flags.StringVar(&cmd.name, "name", "", "显示名称，默认使用账号")
	case "invite-create":
		flags.Int64("uses", 0, "允许注册的账号数")
		flags.String("ttl", "", "有效期，如 30m、24h、168h")
	case "invite-list", "invite-check":
		// Only common flags apply.
	case "invite-revoke":
		flags.Int64Var(&cmd.inviteID, "id", 0, "要撤销的邀请码编号")
	default:
		return errors.New("可用命令为 serve、add-user、invite-create、invite-check、invite-list、invite-revoke 和 version")
	}
	flags.Usage = func() {
		fmt.Fprintln(flags.Output(), "用法: tr-chat [serve | add-user | invite-create | invite-check | invite-list | invite-revoke] [选项]")
		fmt.Fprintln(flags.Output(), "查看版本: tr-chat version 或 tr-chat --version")
		flags.PrintDefaults()
	}
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 {
		return errors.New("存在未识别的参数")
	}
	if cmd.action == "add-user" && strings.TrimSpace(cmd.account) == "" {
		return errors.New("请通过 -account 指定账号")
	}
	if cmd.action == "invite-revoke" && cmd.inviteID < 1 {
		return errors.New("请使用 -id 指定有效的邀请码编号")
	}

	return nil
}
