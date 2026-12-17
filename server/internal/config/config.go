package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/TimeRunis/tr-chat/server/internal/auth"
	"github.com/TimeRunis/tr-chat/server/internal/storage"
)

type Config struct {
	Files        storage.Config `json:"files"`
	Addr         string         `json:"addr"`
	DataDir      string         `json:"dataDir"`
	Registration string         `json:"registration"`
	Invite       struct {
		Uses int64  `json:"uses"`
		TTL  string `json:"ttl"`
	} `json:"invite"`
	InviteTTL time.Duration `json:"-"`
}

func Read(path string, configTemplate []byte) (Config, error) {
	var cfg Config
	// Existing installations inherit directory templates and image limits.
	// Local generation still requires an explicit ffmpegPath.
	var defaults Config
	if err := json.Unmarshal(withoutComments(configTemplate), &defaults); err != nil {
		return cfg, err
	}
	cfg.Files.Thumbnails = defaults.Files.Thumbnails
	cfg.Files.Avatars = defaults.Files.Avatars
	cfg.Files.Stickers = defaults.Files.Stickers
	cfg.Files.Paths = defaults.Files.Paths
	cfg.Files.Retention = defaults.Files.Retention
	data, err := os.ReadFile(path)
	if err != nil {
		return cfg, err
	}
	// Windows editors may produce a UTF-8 BOM.
	data = bytes.TrimPrefix(data, []byte("\xef\xbb\xbf"))
	dec := json.NewDecoder(bytes.NewReader(withoutComments(data)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&cfg); err != nil {
		var syntax *json.SyntaxError
		if errors.As(err, &syntax) || errors.Is(err, io.ErrUnexpectedEOF) {
			pos := len(data)
			if syntax != nil && syntax.Offset > 0 {
				pos = int(syntax.Offset) - 1
			}
			prefix := data[:pos]
			line := bytes.Count(prefix, []byte("\n")) + 1
			column := utf8.RuneCount(prefix[bytes.LastIndexByte(prefix, '\n')+1:]) + 1
			return cfg, fmt.Errorf("配置文件 %s 第 %d 行第 %d 列附近 JSON 格式错误，请检查逗号、双引号和括号", path, line, column)
		}
		if err.Error() == `json: unknown field "office"` {
			return cfg, fmt.Errorf("配置文件 %s 中 office 应与 disk 并列放在 files.backends 内", path)
		}
		return cfg, fmt.Errorf("配置文件 %s 无法解析: %w", path, err)
	}
	if dec.Decode(new(any)) != io.EOF {
		return cfg, fmt.Errorf("配置文件 %s 只能包含一个 JSON 对象", path)
	}
	if strings.TrimSpace(cfg.DataDir) != "" && !filepath.IsAbs(cfg.DataDir) {
		cfg.DataDir = filepath.Join(filepath.Dir(path), cfg.DataDir)
	}
	return cfg, nil
}

// File paths in flags and environment variables keep their working-directory
// semantics. A dataDir from the JSON file is relative to that file instead.
func (cfg *Config) Resolve(flags *flag.FlagSet) error {
	cfg.DataDir = setting("TR_CHAT_DATA", cfg.DataDir)
	cfg.Addr = setting("TR_CHAT_ADDR", cfg.Addr)
	cfg.Registration = setting("TR_CHAT_REGISTRATION", cfg.Registration)
	cfg.Invite.TTL = setting("TR_CHAT_INVITE_TTL", cfg.Invite.TTL)
	uses := os.Getenv("TR_CHAT_INVITE_USES")
	flags.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "data":
			cfg.DataDir = f.Value.String()
		case "addr":
			cfg.Addr = f.Value.String()
		case "registration":
			cfg.Registration = f.Value.String()
		case "uses":
			uses = f.Value.String()
		case "ttl":
			cfg.Invite.TTL = f.Value.String()
		}
	})
	if !auth.RegistrationMode(cfg.Registration).Valid() {
		return errors.New("registration 注册模式仅支持 open、invite、closed")
	}
	_, port, err := net.SplitHostPort(cfg.Addr)
	if err != nil {
		return fmt.Errorf("addr 监听地址格式错误: %w", err)
	}
	if _, err := strconv.ParseUint(port, 10, 16); err != nil {
		return errors.New("addr 端口必须在 0 到 65535 之间")
	}
	if strings.TrimSpace(cfg.DataDir) == "" {
		return errors.New("dataDir 不能为空")
	}
	if uses != "" {
		cfg.Invite.Uses, err = strconv.ParseInt(uses, 10, 64)
		if err != nil {
			return errors.New("invite.uses 必须为正整数")
		}
	}
	if cfg.Invite.Uses < 1 {
		return errors.New("invite.uses 必须为正整数")
	}
	cfg.InviteTTL, err = time.ParseDuration(cfg.Invite.TTL)
	if err != nil || cfg.InviteTTL < time.Second {
		return errors.New("invite.ttl 必须是至少 1 秒的时长")
	}
	if err := cfg.Files.Paths.Validate(); err != nil {
		return err
	}
	return cfg.Files.ValidateTransfers()
}

func setting(name, fallback string) string {
	if v := os.Getenv(name); v != "" {
		return v
	}
	return fallback
}
